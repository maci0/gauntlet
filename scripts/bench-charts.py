# Copyright (C) 2026 Marcel W. Wysocki
# SPDX-License-Identifier: AGPL-3.0-or-later

# /// script
# requires-python = "==3.11.16"
# dependencies = []
# ///
"""Draw the results scripts/bench.py saved as one HTML page that works offline.

    uv run --isolated scripts/bench-charts.py DIR --out DIR/index.html

Reads every *.base.txt in DIR and its *.cand.txt. A sweep lists all twelve
sizes from 10^0 to 10^11: M was measured; P is a straight line fitted to the
measured sizes, shown only when a fit without the largest one predicts it
within FIT_ERROR; N/A says why there is neither. Projections are never compared.
"""

import argparse
import html
import math
import pathlib
import re
import statistics
import string
from collections import defaultdict

Samples = dict[str, dict[str, list[float]]]

SIDES = {"base": "before", "cand": "after"}
POWERS = range(12)
RAISED = str.maketrans(
    string.digits,
    "\u2070\u00b9\u00b2\u00b3\u2074\u2075\u2076\u2077\u2078\u2079",
)
FIT_ERROR = 0.25
FIT_SIZES = 4
SPREAD_SAMPLES = 3
# Where a size stops being possible, whatever the time it would take.
CEILINGS = {
    "agent-output": (1800e9, 1e99, "past the default 30 minute review timeout"),
    "runs-indexed": (1e99, 1e9, "one file for each run; ext4 stops at 2^32 inodes"),
    "runs-rebuild": (1e99, 1e9, "one file for each run; ext4 stops at 2^32 inodes"),
    "list": (1e99, 1e9, "one file for each prompt; ext4 stops at 2^32 inodes"),
    "suggest": (1e99, 1e9, "one file for each source; ext4 stops at 2^32 inodes"),
}
STYLE = """
:root{color-scheme:light;--surface:#fff;--ink:#191919;--dim:#666;--grid:#e6e6e6;
--before:#257de0;--after:#f47230}
@media(prefers-color-scheme:dark){:root{color-scheme:dark;--surface:#191919;--ink:#efefef;
--dim:#9c9c9c;--grid:#333;--before:#338ced;--after:#e76624}}
body{background:var(--surface);color:var(--ink);font:15px/1.5 system-ui,sans-serif;
max-width:1080px;margin:2rem auto;padding:0 1rem}
h2{margin-top:3rem}h3{margin:2rem 0 .3rem}p,figcaption,.dim{color:var(--dim)}
.row{display:flex;flex-wrap:wrap;gap:1.5rem}figure{margin:0;flex:1 1 320px;max-width:520px}
svg{width:100%;height:auto;overflow:visible}svg text{fill:var(--dim);font-size:11px}
.grid{stroke:var(--grid);stroke-width:1}.line{fill:none;stroke-width:2;stroke-linejoin:round}
.dash{stroke-dasharray:6 4}.before{stroke:var(--before)}.after{stroke:var(--after)}
.dot{stroke:var(--surface);stroke-width:2}.f-before{fill:var(--before)}.f-after{fill:var(--after)}
.key i{display:inline-block;width:12px;height:12px;border-radius:3px;margin:0 .4rem 0 1rem;
vertical-align:-1px}table{border-collapse:collapse;font-variant-numeric:tabular-nums;
font-size:13px;margin:.6rem 0}td,th{padding:.2rem .7rem;text-align:right;
border-bottom:1px solid var(--grid)}td:first-child,th:first-child{text-align:left}
.wide{overflow-x:auto}
"""


def read(path: pathlib.Path) -> tuple[dict[str, str], Samples]:
    """Parse Go benchmark text.

    Returns:
        The configuration keys, and each benchmark's samples by unit.

    """
    keys: dict[str, str] = {}
    found: Samples = defaultdict(lambda: defaultdict(list))
    for text in path.read_text(encoding="utf-8").splitlines():
        if pair := re.match(r"([a-z][\w-]*): +(.*)", text):
            keys[pair[1]] = pair[2]
        elif text.startswith("Benchmark"):
            name, _, *rest = text.split()
            label = re.sub(r"-\d+$", "", name.removeprefix("Benchmark"))
            if "pkg" in keys:
                label = f"{keys['pkg'].rsplit('/', 1)[-1]}: {label}"
            for value, unit in zip(rest[::2], rest[1::2], strict=True):
                found[label][unit].append(float(value))
    return keys, found


def show(value: float, unit: str) -> str:
    """Write a value the way its unit is read.

    Returns:
        The number with a prefix and its unit.

    """
    if unit.endswith("ns/op"):
        value, rest = value / 1e9, "s"
        for size, name in ((86400, "days"), (3600, "h"), (60, "min")):
            if value >= 2 * size:
                return (
                    f"{value / size:,.3g} {name}"
                    if value < 1000 * size
                    else f"{value / size:,.0f} {name}"
                )
    elif unit in {"peak-RSS-bytes", "B/op", "written-B/op", "file-bytes"}:
        rest = "B"
    elif unit == "cpu-us/s":
        value, rest = value / 1e6, "s/s"
    else:
        rest = unit.replace("/op", "")
    if value == 0:
        return f"0 {rest}"
    for scale, prefix in (
        (1e9, "G"),
        (1e6, "M"),
        (1e3, "k"),
        (1, ""),
        (1e-3, "m"),
        (1e-6, "\u00b5"),
    ):
        if abs(value) >= scale:
            return f"{value / scale:.3g} {prefix}{rest}"
    return f"{value * 1e9:.3g} n{rest}"


def spread(values: list[float]) -> str:
    """Describe the variability of samples.

    Returns:
        Half the interquartile range over the median, in percent.

    """
    if len(values) < SPREAD_SAMPLES or not (middle := statistics.median(values)):
        return ""
    low, _, high = statistics.quantiles(values, n=4)
    return f"±{(high - low) / 2 / middle:.1%}"


def change(before: float, after: float) -> str:
    """Compare two medians.

    Returns:
        The relative change, or nothing when there is no base for it.

    """
    return f"{after / before - 1:+.1%}" if before else ""


def fit(points: dict[int, float]) -> tuple[float, float]:
    """Fit value = fixed + each * size through relative least squares.

    Returns:
        The fixed cost and the cost of each item.

    """
    # Weighting by 1/value keeps the largest size from being the only one that counts.
    rows = [(1 / v, n / v) for n, v in points.items()]
    aa = sum(a * a for a, _ in rows)
    ab = sum(a * b for a, b in rows)
    bb = sum(b * b for _, b in rows)
    a1, b1 = sum(a for a, _ in rows), sum(b for _, b in rows)
    det = aa * bb - ab * ab
    return (a1 * bb - b1 * ab) / det, (b1 * aa - a1 * ab) / det


def project(case: str, unit: str, points: dict[int, float]) -> dict[int, tuple[str, float | str]]:
    """Fill the twelve sizes from the measured ones.

    Returns:
        For each size, M with the median, P with a projection, or N/A with the reason.

    """
    rows: dict[int, tuple[str, float | str]] = {n: ("M", v) for n, v in points.items()}
    sizes = sorted(points)
    why, line = "too few sizes measured to fit a line", (0.0, 0.0)
    if len(sizes) >= FIT_SIZES:
        last = sizes[-1]
        fixed, each = fit({n: points[n] for n in sizes[:-1]})
        miss = abs(fixed + each * last - points[last]) / points[last]
        why = f"a line through the smaller sizes misses 10^{round(math.log10(last))} by {miss:.0%}"
        if miss <= FIT_ERROR:
            why, line = "", fit(points)
    longest, largest, reason = CEILINGS.get(case, (1e99, 1e99, ""))
    for n in (10**p for p in POWERS):
        if n in rows:
            continue
        value = line[0] + line[1] * n
        if n > largest or (unit == "ns/op" and value > longest):
            rows[n] = ("N/A", reason)
        elif why:
            rows[n] = ("N/A", why)
        elif unit != "ns/op":
            rows[n] = ("N/A", "only elapsed time is projected")
        else:
            rows[n] = ("P", value)
    return dict(sorted(rows.items()))


def sweep_chart(title: str, unit: str, sides: dict[str, dict[int, tuple[str, float | str]]]) -> str:
    """Draw one measure of one sweep on logarithmic axes.

    Returns:
        The figure.

    """
    numbers = [v for rows in sides.values() for _, v in rows.values() if isinstance(v, float)]
    if not numbers or min(numbers) <= 0:
        return ""
    low, high = math.floor(math.log10(min(numbers))), math.ceil(math.log10(max(numbers)))
    high = max(high, low + 1)

    def at(n: int, v: float) -> tuple[float, float]:
        return (
            56 + math.log10(n) * 34,
            210 - (math.log10(v) - low) / (high - low) * 190,
        )

    out = [f'<figure><figcaption>{html.escape(title)}</figcaption><svg viewBox="0 0 460 246">']
    step = max(1, (high - low) // 6)
    for p in range(low, high + 1, step):
        y = at(1, 10.0**p)[1]
        out.extend((
            f'<path class="grid" d="M56 {y:.1f}H436"/>',
            f'<text x="50" y="{y + 4:.1f}" text-anchor="end">{show(10.0**p, unit)}</text>',
        ))
    out.extend(
        f'<text x="{56 + p * 34}" y="228" text-anchor="middle">10{str(p).translate(RAISED)}</text>'
        for p in POWERS
    )
    for side, rows in sides.items():
        for label, extra in (("M", ""), ("P", " dash")):
            drawn = [(n, v) for n, (m, v) in rows.items() if m == label and isinstance(v, float)]
            measured = [n for n, (m, _) in rows.items() if m == "M"]
            if label == "P" and drawn:
                drawn.insert(0, (measured[-1], float(rows[measured[-1]][1])))
            if len(drawn) > 1:
                path = "L".join("{:.1f} {:.1f}".format(*at(n, v)) for n, v in drawn)
                out.append(f'<path class="line {SIDES[side]}{extra}" d="M{path}"/>')
        for n, (label, v) in rows.items():
            if isinstance(v, float):
                x, y = at(n, v)
                kind = "measured" if label == "M" else "projected"
                tip = f"{SIDES[side]}, {n:,}: {show(v, unit)} ({kind})"
                radius = 4 if label == "M" else 2.5
                out.append(
                    f'<circle class="dot f-{SIDES[side]}" cx="{x:.1f}" cy="{y:.1f}" r="{radius}">'
                    f"<title>{tip}</title></circle>",
                )
    return "".join(out) + "</svg></figure>"


def table(head: list[str], rows: list[list[str]]) -> str:
    """Lay out rows.

    Returns:
        The table.

    """
    top = "".join(f"<th>{html.escape(h)}</th>" for h in head)
    body = "".join(
        "<tr>" + "".join(f"<td>{html.escape(c)}</td>" for c in row) + "</tr>" for row in rows
    )
    return f'<div class="wide"><table><tr>{top}</tr>{body}</table></div>'


def sizes_table(
    item: str,
    names: dict[int, str],
    rows: dict[str, dict[int, tuple[str, float | str]]],
    data: dict[str, Samples],
) -> str:
    """List all twelve sizes of one sweep.

    Returns:
        The table.

    """
    lines = []
    for n in (10**p for p in POWERS):
        label, before = rows["base"][n]
        _, after = rows["cand"][n]
        if isinstance(before, str) or isinstance(after, str):
            lines.append([f"{n:,}", "N/A", "", "", "", "", str(before)])
            continue
        line = [f"{n:,}", label, show(before, "ns/op"), show(after, "ns/op")]
        if label == "M":
            old, new = (data[side][names[n]] for side in SIDES)
            peak = [statistics.median(s["peak-RSS-bytes"]) for s in (old, new)]
            line += [
                change(before, after),
                f"{show(peak[0], 'B/op')} / {show(peak[1], 'B/op')}",
                f"{len(old['ns/op'])}, {spread(old['ns/op'])} / {spread(new['ns/op'])}",
            ]
        else:
            line += ["", "", "straight line through the measured sizes"]
        lines.append(line)
    head = [item, "", "before", "after", "change", "peak memory", "samples, spread"]
    return table(head, lines)


def sweeps(data: dict[str, Samples]) -> str:
    """Show every case that was measured at more than one size.

    Returns:
        The charts and tables.

    """
    sizes: dict[str, dict[int, str]] = defaultdict(dict)
    for name in data["base"]:
        if (found := re.fullmatch(r"([\w-]+/\w+)=(\d+)", name)) and name in data["cand"]:
            sizes[found[1]][int(found[2])] = name
    out = []
    for case, names in sizes.items():
        kind, item = case.split("/")
        if len(names) == 1:
            continue
        out.append(f"<h3>{kind}, by {item}</h3><div class=row>")
        rows: dict[str, dict[int, tuple[str, float | str]]] = {}
        for unit, title in (
            ("ns/op", "Elapsed time"),
            ("cpu-ns/op", "CPU time, children included"),
            ("peak-RSS-bytes", "Peak memory of the largest process"),
        ):
            sides = {
                side: project(
                    kind,
                    unit,
                    {n: statistics.median(data[side][name][unit]) for n, name in names.items()},
                )
                for side in SIDES
            }
            rows = rows or sides
            out.append(sweep_chart(title, unit, sides))
        out.extend(("</div>", sizes_table(item, names, rows, data)))
    return "".join(out)


def bars(data: dict[str, Samples], unit: str, title: str) -> str:
    """Draw one idle measure for every screen.

    Returns:
        The figure.

    """
    names = [n for n in data["base"] if n.startswith("Idle/") and n in data["cand"]]
    middle = {(s, n): statistics.median(data[s][n][unit]) for s in SIDES for n in names}
    top = max(middle.values(), default=0) or 1
    out = [f"<figure><figcaption>{html.escape(title)}</figcaption>"]
    out.append(f'<svg viewBox="0 0 460 {len(names) * 46 + 6}">')
    for row, name in enumerate(names):
        out.append(f'<text x="0" y="{row * 46 + 24}">{name.split("=")[1]}</text>')
        for slot, side in enumerate(SIDES):
            value = middle[side, name]
            y, width = row * 46 + 4 + slot * 16, max(1.0, value / top * 250)
            out.append(
                f'<path class="f-{SIDES[side]}" d="M110 {y}h{max(0, width - 4):.1f}q4 0 4 4v6'
                f'q0 4 -4 4h-{max(0, width - 4):.1f}z"><title>{SIDES[side]}: {show(value, unit)}'
                f"</title></path>"
                f'<text x="{116 + width:.1f}" y="{y + 11}">{show(value, unit)}</text>',
            )
    return "".join(out) + "</svg></figure>"


def compared(data: dict[str, Samples], pick: str, units: list[str]) -> str:
    """Tabulate the benchmarks whose name matches.

    Returns:
        One row for each benchmark and unit.

    """
    rows = []
    for name, old in data["base"].items():
        new = data["cand"].get(name)
        if new is None or not re.search(pick, name):
            continue
        for unit in units:
            if unit in old and unit in new:
                before, after = (statistics.median(s[unit]) for s in (old, new))
                rows.append([
                    name,
                    unit,
                    show(before, unit),
                    show(after, unit),
                    change(before, after),
                    f"{len(old[unit])}, {spread(old[unit])} / {spread(new[unit])}",
                ])
    head = ["benchmark", "unit", "before", "after", "change", "samples, spread"]
    return table(head, rows) if rows else ""


def main() -> None:
    """Read the results and write the page.

    Raises:
        SystemExit: If the directory holds no results.

    """
    parser = argparse.ArgumentParser(description=__doc__.splitlines()[0] if __doc__ else "")
    parser.add_argument("dir", type=pathlib.Path)
    parser.add_argument("--out", type=pathlib.Path, required=True)
    args = parser.parse_args()
    keys: dict[str, dict[str, str]] = {side: {} for side in SIDES}
    data: dict[str, Samples] = {side: {} for side in SIDES}
    machines = set()
    for base in sorted(args.dir.rglob("*.base.txt")):
        for side in SIDES:
            keys[side], found = read(base.with_name(base.name.replace(".base.", f".{side}.")))
            data[side].update(found)
        machines.add(f"{keys['base']['cpu']}, {keys['base']['cores']} cores")
    if not data["base"]:
        msg = f"no *.base.txt under {args.dir}"
        raise SystemExit(msg)
    micro = {side: {k: v for k, v in data[side].items() if ": " in k} for side in SIDES}
    whole = {side: {k: v for k, v in data[side].items() if ": " not in k} for side in SIDES}
    body = (
        f"<h1>Before and after</h1><p>Before is {keys['base']['commit'][:12]}, after is "
        f"{keys['cand']['commit'][:12]}. Linux {html.escape(keys['base']['kernel'])}, "
        f"{html.escape(keys['base']['toolchain'])}, {html.escape('; '.join(sorted(machines)))}. "
        "Values are medians; the spread is half the interquartile range. A change is not a "
        "finding until benchstat calls it significant.</p>"
        "<p class=key>Solid lines are measured, dashed lines are projected."
        '<i style="background:var(--before)"></i>before'
        '<i style="background:var(--after)"></i>after</p>'
        "<h2>Input size</h2>"
        + sweeps(whole)
        + "<h2>Startup and size</h2>"
        + compared(
            whole,
            "^(startup|Binary)",
            ["ns/op", "cpu-ns/op", "peak-RSS-bytes", "file-bytes"],
        )
        + "<h2>Left alone</h2><p>Each screen idle beside an agent that prints nothing.</p>"
        "<div class=row>"
        + bars(whole, "switches/s", "Context switches a second")
        + bars(whole, "cpu-us/s", "CPU time a second")
        + "</div>"
        + compared(whole, "^Idle", ["switches/s", "cpu-us/s", "writes/s", "written-B/s"])
        + "<h2>Go benchmarks</h2>"
        + compared(micro, "", ["ns/op", "B/op", "allocs/op"])
    )
    page = (
        '<!doctype html><html lang=en><meta charset=utf-8><meta name=viewport content="width='
        f'device-width"><title>Before and after</title><style>{STYLE}</style><body>{body}\n'
    )
    args.out.write_text(page, encoding="utf-8")
    print(args.out)


if __name__ == "__main__":
    main()
