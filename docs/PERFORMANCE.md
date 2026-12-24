# Performance

What the CLI costs, measured on the code of `779f0eb6` against v1.69.0
(`5c620089`). A development reference: no number here is a promise.

## How it is measured

[`scripts/bench.py`](../scripts/bench.py) builds both revisions with the
release flags and takes every sample of one next to a sample of the other, so
that drift of the machine lands on both. Each figure is a median, and the spread is
half the interquartile range over it. The agent is a shell script that prints a
fixed file; no model runs. The commands are in
[CONTRIBUTING.md](../CONTRIBUTING.md#measuring), and the last one draws charts and
flame graphs from the saved results.

| | |
|---|---|
| CPU | Intel(R) Xeon(R) Processor, 4 cores, virtual machine |
| Kernel | Linux 6.12.120+ |
| Go | go1.27.5 |
| Build | `CGO_ENABLED=0`, tag `sqlite`, `-trimpath -ldflags "-s -w"` |

Two builds of equal code differ by up to 5% in a single benchmark, and in a loop of
a few nanoseconds by up to 27%, because the linker places functions elsewhere. Read
smaller differences as none.

## One command

`gauntlet --version`:

|  |  | before | after | change |
|---|---:|---:|---:|---:|
| startup | wall time | 13.2 ms | 4.18 ms | -68.3% |
| startup | CPU time | 18 ms | 4.58 ms | -74.6% |
| startup | peak memory | 20.4 MB | 11.9 MB | -41.3% |
| startup | page faults | 3.19 kfaults | 796 faults | -75.1% |
| startup | context switches | 240 switches | 74 switches | -69.2% |

## By input size

M is measured. P is a projection, a straight line through the measured sizes, and
is given only where such a line meets the largest one within 25%. Peak memory is
before / after.

### A review whose agent prints N lines

One in-place review, start to exit, with a shell script as the agent.

| N |  | before | after | change | peak memory | samples | spread |
|---|---:|---:|---:|---:|---:|---:|---:|
| 10^0 | M | 49.3 ms | 24.8 ms | -49.6% | 23 MB / 19 MB | 10 | ±1.9% / ±2.1% |
| 10^1 | M | 47.8 ms | 25.3 ms | -47.1% | 23.4 MB / 18.9 MB | 10 | ±2.7% / ±3.3% |
| 10^2 | M | 50.1 ms | 26.4 ms | -47.3% | 23.1 MB / 19 MB | 10 | ±3.3% / ±1.3% |
| 10^3 | M | 51.8 ms | 28.5 ms | -45.0% | 23.3 MB / 19.3 MB | 10 | ±1.9% / ±1.1% |
| 10^4 | M | 57.3 ms | 31.7 ms | -44.6% | 23.9 MB / 19.7 MB | 10 | ±3.8% / ±1.7% |
| 10^5 | M | 96.8 ms | 55.4 ms | -42.8% | 26.2 MB / 21.6 MB | 10 | ±1.0% / ±1.1% |
| 10^6 | M | 499 ms | 291 ms | -41.7% | 27.9 MB / 22 MB | 10 | ±0.6% / ±0.7% |
| 10^7 | M | 4.54 s | 2.88 s | -36.6% | 28.8 MB / 22.8 MB | 3 | ±7.0% / ±7.1% |
| 10^8 | P | 45.2 s | 27.8 s |  |  |  |  |
| 10^9 | P | 7.53 min | 4.62 min |  |  |  |  |

N/A from 10^10: past the default 30 minute review timeout.

### `gauntlet show` of a run with N events

| N |  | before | after | change | peak memory | samples | spread |
|---|---:|---:|---:|---:|---:|---:|---:|
| 10^0 | M | 12.6 ms | 3.95 ms | -68.6% | 21.1 MB / 12.1 MB | 10 | ±3.1% / ±5.2% |
| 10^1 | M | 12.5 ms | 3.73 ms | -70.2% | 20.4 MB / 12.1 MB | 10 | ±5.0% / ±4.2% |
| 10^2 | M | 13.1 ms | 4.02 ms | -69.2% | 20.3 MB / 12.2 MB | 10 | ±3.1% / ±2.3% |
| 10^3 | M | 20.7 ms | 6.93 ms | -66.5% | 20.6 MB / 12.7 MB | 10 | ±4.4% / ±2.9% |
| 10^4 | M | 84.4 ms | 36.3 ms | -57.0% | 21.5 MB / 16.5 MB | 10 | ±0.7% / ±2.3% |
| 10^5 | M | 729 ms | 316 ms | -56.6% | 22 MB / 18.4 MB | 10 | ±0.5% / ±0.3% |
| 10^6 | M | 7.16 s | 3.11 s | -56.5% | 22.7 MB / 19.3 MB | 3 | ±1.3% / ±0.9% |
| 10^7 | P | 72 s | 31.5 s |  |  |  |  |
| 10^8 | P | 12 min | 5.25 min |  |  |  |  |
| 10^9 | P | 2 h | 52.5 min |  |  |  |  |
| 10^10 | P | 20 h | 8.75 h |  |  |  |  |
| 10^11 | P | 8.33 days | 3.65 days |  |  |  |  |

### `gauntlet runs` over N runs, index whole

| N |  | before | after | change | peak memory | samples | spread |
|---|---:|---:|---:|---:|---:|---:|---:|
| 10^0 | M | 12.5 ms | 3.88 ms | -68.9% | 20 MB / 12.4 MB | 10 | ±3.9% / ±2.9% |
| 10^1 | M | 11.7 ms | 3.86 ms | -66.9% | 21.2 MB / 12.5 MB | 10 | ±4.4% / ±2.7% |
| 10^2 | M | 13.1 ms | 4.28 ms | -67.2% | 20.3 MB / 12.5 MB | 10 | ±1.5% / ±1.7% |
| 10^3 | M | 26 ms | 8.46 ms | -67.5% | 21.1 MB / 13.5 MB | 10 | ±2.0% / ±0.8% |
| 10^4 | M | 159 ms | 51.2 ms | -67.8% | 25.9 MB / 18 MB | 10 | ±0.6% / ±1.9% |
| 10^5 | M | 1.8 s | 567 ms | -68.5% | 72.7 MB / 40.3 MB | 3 | ±0.2% / ±0.8% |
| 10^6 | P | 15.8 s | 5.07 s |  |  |  |  |
| 10^7 | P | 2.63 min | 50.6 s |  |  |  |  |
| 10^8 | P | 26.3 min | 8.44 min |  |  |  |  |
| 10^9 | P | 4.39 h | 84.4 min |  |  |  |  |

N/A from 10^10: one file for each run; ext4 stops at 2^32 inodes.

### `gauntlet runs` over N runs, index missing

| N |  | before | after | change | peak memory | samples | spread |
|---|---:|---:|---:|---:|---:|---:|---:|
| 10^0 | M | 13 ms | 4.25 ms | -67.5% | 20.5 MB / 12.5 MB | 10 | ±5.4% / ±2.8% |
| 10^1 | M | 12.6 ms | 4.42 ms | -64.8% | 20.5 MB / 12.5 MB | 10 | ±3.2% / ±2.3% |
| 10^2 | M | 15.1 ms | 6.66 ms | -55.9% | 20 MB / 13.1 MB | 10 | ±4.6% / ±1.3% |
| 10^3 | M | 39.2 ms | 28.7 ms | -26.8% | 21 MB / 16.9 MB | 10 | ±1.4% / ±1.0% |
| 10^4 | M | 306 ms | 258 ms | -15.8% | 30.8 MB / 18.9 MB | 10 | ±3.8% / ±3.4% |
| 10^5 | M | 3.31 s | 2.81 s | -15.0% | 132 MB / 40.6 MB | 3 | ±0.5% / ±1.5% |
| 10^6 | P | 30 s | 25.9 s |  |  |  |  |
| 10^7 | P | 4.99 min | 4.32 min |  |  |  |  |
| 10^8 | P | 49.9 min | 43.2 min |  |  |  |  |
| 10^9 | P | 8.32 h | 7.2 h |  |  |  |  |

N/A from 10^10: one file for each run; ext4 stops at 2^32 inodes.

### `gauntlet --list` in a repository with N prompt files

| N |  | before | after | change | peak memory | samples | spread |
|---|---:|---:|---:|---:|---:|---:|---:|
| 10^0 | M | 17.1 ms | 6.94 ms | -59.4% | 22.3 MB / 14.5 MB | 10 | ±3.6% / ±2.2% |
| 10^1 | M | 20.3 ms | 8.14 ms | -60.0% | 22.3 MB / 14.7 MB | 10 | ±2.0% / ±5.3% |
| 10^2 | M | 20 ms | 8.19 ms | -59.0% | 22.4 MB / 15 MB | 10 | ±9.2% / ±12.6% |
| 10^3 | M | 42.6 ms | 18.6 ms | -56.2% | 23 MB / 18.1 MB | 10 | ±3.3% / ±5.5% |
| 10^4 | M | 1.22 s | 113 ms | -90.7% | 29.7 MB / 25.3 MB | 8 | ±3.0% / ±4.7% |
| 10^5 | M | 11.2 s | 1.15 s | -89.8% | 89.3 MB / 84.5 MB | 3 | ±0.2% / ±2.3% |

N/A from 10^6: a line through the smaller sizes misses 10^5 by 68%.

N/A from 10^10: one file for each prompt; ext4 stops at 2^32 inodes.

### File signals of a repository with N source files

| N |  | before | after | change | peak memory | samples | spread |
|---|---:|---:|---:|---:|---:|---:|---:|
| 10^0 | M | 23.8 ms | 13.1 ms | -44.9% | 22.5 MB / 17 MB | 10 | ±3.1% / ±2.8% |
| 10^1 | M | 23.9 ms | 13.2 ms | -44.9% | 22.1 MB / 17.4 MB | 10 | ±3.4% / ±1.3% |
| 10^2 | M | 24.1 ms | 14.6 ms | -39.5% | 22.3 MB / 17.6 MB | 10 | ±1.6% / ±3.8% |
| 10^3 | M | 33.5 ms | 23.1 ms | -31.0% | 23.9 MB / 19.1 MB | 10 | ±2.8% / ±1.2% |
| 10^4 | M | 60.2 ms | 51.1 ms | -15.1% | 26.2 MB / 22.4 MB | 10 | ±2.4% / ±4.5% |
| 10^5 | M | 287 ms | 267 ms | -7.1% | 41.7 MB / 38.5 MB | 10 | ±2.7% / ±2.3% |

N/A from 10^6: a line through the smaller sizes misses 10^5 by 54%.

N/A from 10^10: one file for each source; ext4 stops at 2^32 inodes.

## Idle

A screen or a run left alone, for each second. Context switches count how often the
process wakes. Watts were not measured: the machine exposes no power counters.

|  |  | before | after | change |
|---|---:|---:|---:|---:|
| plain-run | context switches | 2.7 switches/s | 2.67 switches/s | -1.2% |
| plain-run | CPU time | 24 µs/s | 23.5 µs/s | -2.3% |
| plain-run | disk writes | 50 mwrites/s | 50 mwrites/s | +0.0% |
| dashboard | context switches | 381 switches/s | 165 switches/s | -56.8% |
| dashboard | CPU time | 3.41 ms/s | 1.9 ms/s | -44.4% |
| dashboard | disk writes | 37.9 writes/s | 9.28 writes/s | -75.5% |
| dashboard-still | context switches | 339 switches/s | 113 switches/s | -66.6% |
| dashboard-still | CPU time | 2.37 ms/s | 885 µs/s | -62.6% |
| dashboard-still | disk writes | 42.4 writes/s | 14 writes/s | -66.9% |
| launcher | context switches | 297 switches/s | 99 switches/s | -66.6% |
| launcher | CPU time | 2.07 ms/s | 769 µs/s | -62.8% |
| launcher | disk writes | 0 writes/s | 0 writes/s |  |
| web | context switches | 0 switches/s | 0 switches/s |  |
| web | CPU time | 0 s/s | 0 s/s |  |
| web | disk writes | 0 writes/s | 0 writes/s |  |

`dashboard` runs with a silent agent, `dashboard-still` with
`GAUNTLET_NO_ANIMATION=1`. What is left is the timer of the terminal library,
which polls 20 times a second on each screen, and the sampling of the working tree.
A `gauntlet web` with no page open does not wake.

## Go benchmarks

Of 60 benchmarks both revisions have, 32 are more than 5%
faster and 3 more than 5% slower. The slower ones:

| benchmark | before | after | change |
|---|---:|---:|---:|
| report: PaintPlainNoColor | 3.56 ns | 11.5 ns | +224.6% |
| fuzzy: SearchFold/unchanged | 9.08 ns | 10.4 ns | +14.4% |
| fuzzy: Fold/unchanged | 9.57 ns | 10.7 ns | +11.9% |

`PaintPlainNoColor` now times the write of the line to the output buffer too, which
v1.69.0's benchmark left out. The other two are within what placement does to a loop
that short.

## What made the difference

- **Startup.** Regular expressions, search tables, and the collator are built when
  a command first needs them, and no command asks the terminal for its color.
- **A review.** The runner starts fewer git processes: it reads the checked-out
  branch and the kind of checkout from files, and one measurement of the working
  tree ends a review and opens the next.
- **Agent output.** A line is split, cleaned, and searched for error words in one
  pass each without a copy, and the clock is read once for each read of the pipe.
- **`--list`.** Discovery asks git once instead of once for each prompt file.
- **`runs` and `show`.** An index row is checked without decoding all of it, a
  whole history is inspected once, and a replay formats the recorded JSON without
  decoding it.
- **Idle.** The renderer runs 20 times a second instead of 60, a burst of events is
  drawn once, timed settings sleep until they are due, and memory pressure is read
  every five seconds.

## Accepted costs

Slower on purpose. v1.69.0 has no such benchmark, so these compare commits of the
same development cycle:

| Benchmark | Change | For |
|---|---:|---|
| `prompt: ParseSuggestions` (one suggest answer) | +21%, 1.1 µs | names with spaces, and accents encoded another way |
| `normalize: RedactHome/hit` | +13%, 10 ns | a home of `/root` left alone inside a relative path |

## Tried and left out

Measured, slower, and not kept (medians, base to candidate):

| Part | Tried | Result |
|---|---|---|
| `fuzzy` | search fold from the standard library and NFD | `SearchFold/nonascii` 38 to 502 ns |
| `fuzzy` | one rune edit distance for every name | `Closest` +31 to 129% |
| `fuzzy` | a pooled collator in `Comparator` | +7% |
| `streamjson` | one key list by length, results returned as a struct | `Parse` +46 to 50% |
| `streamjson` | the read position kept in the scanner | +15 to 25% |
| `streamjson` | `strings.Contains` for the reasoning words | `Parse/thinking` +6% |
| `evidence` | folding inside the marker automaton | `MarkFoundBucketed` +62 to 74% |
| `evidence` | the automaton built in 32-bit cells, packed after | `ScanFiles/small` +40% memory |
| `normalize` | one word table for every line class | `Push/plain` 199 to 470 ns |

The rewrites that took their place are shorter and faster than v1.69.0.

## What remains

Shares of the processor time in the profile of the largest measured input:

- **Agent output.** Cleaning and classifying the text of plain lines takes 54%,
  splitting them most of the rest.
- **`show`.** Rewriting each event's JSON with its keys in order takes 37%.
- **`runs`, index whole.** Reading the last byte of every journal, which tells one
  cut short from a whole one, takes 47%: one file is opened for each run.
- **`runs`, index missing.** Reading each journal to rebuild its row takes 51%.
- **`--list`.** Reading each prompt for its summary takes 40%.
- **File signals.** Time grows with the number of files git lists; reading their
  contents stops at a fixed amount.
