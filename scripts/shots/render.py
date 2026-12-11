# Copyright (C) 2026 Marcel W. Wysocki
# SPDX-License-Identifier: AGPL-3.0-or-later

# /// script
# requires-python = "==3.11.16"
# dependencies = ["rich==15.0.0"]
# ///
"""Turn one captured terminal frame into an SVG, and report its pixel size.

rich reads the ANSI back into styled text and exports the terminal it draws,
so the picture in the README is the program's own output rather than a
redrawing of it. The webfont rich embeds is dropped: GitHub blocks it, and a
screenshot should ask no CDN for anything. The local faces named instead carry
every glyph the dashboard uses, DejaVu for the geometric shapes and Meslo for
braille.
"""

import argparse
import os
import pathlib
import re
from decimal import ROUND_CEILING, Decimal, InvalidOperation

from rich.console import Console
from rich.text import Text

FONTS = "DejaVu Sans Mono, MesloLGS Nerd Font Mono, monospace"
MAX_VIEWBOX = Decimal(1_000_000)


def main() -> None:
    """Render one captured frame to SVG and print its pixel size.

    Raises:
        SystemExit: If rich writes no readable viewBox to size the shot by.

    """
    ap = argparse.ArgumentParser(description=__doc__)
    ap.add_argument("source", type=pathlib.Path, help="captured ANSI frame")
    ap.add_argument("dest", type=pathlib.Path, help="SVG to write")
    ap.add_argument("title", help="window title for the terminal chrome")
    args = ap.parse_args()

    body = args.source.read_text(encoding="utf-8")
    text = Text.from_ansi(body)
    # An empty frame has no lines ("" splits to []), so max() raises
    # ValueError with no size to report. Default to 0, which the viewBox
    # check below then refuses by name instead of as a traceback.
    width = max((len(line) for line in text.plain.splitlines()), default=0)

    with pathlib.Path(os.devnull).open("w", encoding="utf-8") as sink:
        console = Console(
            record=True,
            width=width,
            height=body.count("\n") + 1,
            file=sink,
            force_terminal=True,
            color_system="truecolor",
        )
        console.print(text, end="")
        console.save_svg(str(args.dest), title=args.title, theme=None)

    svg = re.sub(
        r"@font-face \{.*?\}\n",
        "",
        args.dest.read_text(encoding="utf-8"),
        flags=re.DOTALL,
    )
    svg = re.sub(r"font-family:[^;\n]*", f"font-family: {FONTS}", svg)
    args.dest.write_text(svg, encoding="utf-8")

    box = re.search(r'viewBox="0 0 ([\d.]+) ([\d.]+)"', svg)
    if box is None:
        msg = f"{args.dest}: rich wrote no viewBox to size the shot by"
        raise SystemExit(msg)
    # Ceiling, not truncation: a fractional viewBox (2574.9) truncated to
    # 2574 sizes the browser window a pixel short and crops the shot's
    # edge. Parse as Decimal so a long digit string is not rounded through
    # binary float first.
    try:
        size = (Decimal(box.group(1)), Decimal(box.group(2)))
        # int() of a Decimal with thousands of digits raises ValueError
        # (the int string-conversion limit), not InvalidOperation: a
        # viewBox that long is not a terminal size, so name it the same
        # way as an unreadable one instead of a traceback.
        # Zero is no size either: an empty frame defaults its width to 0
        # above, and a 0-pixel window crops or fails in the browser instead
        # of naming the unreadable frame here.
        if size[0] <= 0 or size[1] <= 0 or size[0] > MAX_VIEWBOX or size[1] > MAX_VIEWBOX:
            msg = f"{args.dest}: rich wrote no readable viewBox to size the shot by"
            raise SystemExit(msg)
        pixels = (
            int(size[0].to_integral_value(rounding=ROUND_CEILING)),
            int(size[1].to_integral_value(rounding=ROUND_CEILING)),
        )
    except (InvalidOperation, ValueError):
        msg = f"{args.dest}: rich wrote no readable viewBox to size the shot by"
        raise SystemExit(msg) from None
    print(pixels[0], pixels[1])


if __name__ == "__main__":
    main()
