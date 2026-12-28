#!/usr/bin/env python3
"""Draws requests per second against connection count from a run's summaries, as one SVG.

    python3 -I tests/plot.py results/<date> [output.svg]

Reads results/<date>/cpu<N>/summary.csv for every CPU size (or results/<date>/summary.csv
for a run without CPU sizes) and draws one chart per route, side by side, with one line per
CPU size. Each chart has its own scale. Writes results/<date>/throughput.svg unless an output
path is given. Python standard library only.
"""
import csv
import re
import sys
from html import escape
from pathlib import Path

ACCENT = "#257de0"                      # one hue; the CPU sizes are shades of it, in order
ROUTE_TITLES = {
    "/": "Route /: no policy, skips the policy engine",
    "/headers": "Route /headers: one header policy, in the policy engine",
}
SURFACE, GRID, AXIS, TEXT, TEXT2 = "#ffffff", "#e5e5e5", "#b3b3b3", "#191919", "#666666"
FONT = "-apple-system, BlinkMacSystemFont, 'Segoe UI', Helvetica, Arial, sans-serif"


def load(root):
    sizes = {}
    for f in sorted(root.glob("cpu*/summary.csv")) or [root / "summary.csv"]:
        m = re.match(r"cpu(\d+)$", f.parent.name)
        sizes[int(m.group(1)) if m else 0] = list(csv.DictReader(f.open()))
    return dict(sorted(sizes.items()))


def nice_max(v):
    for step in (10_000, 20_000, 25_000, 50_000, 100_000, 200_000, 250_000, 500_000):
        if v / step <= 5:
            return step * -(-v // step), step
    return v, v / 5


def compact(v):
    return "0" if v == 0 else (f"{v / 1000:g}K" if v < 1_000_000 else f"{v / 1_000_000:g}M")


def text(x, y, s, size=12, fill=TEXT, anchor="start", weight="normal"):
    return (f'<text x="{x:.1f}" y="{y:.1f}" font-size="{size}" fill="{fill}" text-anchor="{anchor}" '
            f'font-weight="{weight}">{escape(s)}</text>')


def main(root, out):
    sizes = load(root)
    routes = [p for p in ROUTE_TITLES if any(r["path"] == p for rs in sizes.values() for r in rs)]
    conns = sorted({int(r["connections"]) for rs in sizes.values() for r in rs})
    cpus = list(sizes)

    def opacity(n):
        return 1.0 if len(cpus) == 1 else 0.3 + 0.7 * cpus.index(n) / (len(cpus) - 1)

    pw, ph = 270, 230                      # one chart's plot area
    left, y0, gap, label_w = 64, 116, 70, 100
    W = left + len(routes) * (pw + label_w) + (len(routes) - 1) * gap + 10
    H = y0 + ph + 60
    svg = [f'<svg xmlns="http://www.w3.org/2000/svg" width="{W}" height="{H}" viewBox="0 0 {W} {H}" '
           f'font-family="{FONT}">',
           f'<rect width="{W}" height="{H}" fill="{SURFACE}"/>',
           text(16, 30, "WSO2 API Platform Gateway throughput by connection count", 18, weight="600"),
           text(16, 52, "Requests per second, median of the runs at each point, with the gateway pinned "
                        "to the vCPUs on each line. Each chart has its own scale.", 12, TEXT2)]

    for ri, route in enumerate(routes):
        px = left + ri * (pw + label_w + gap)
        rows = [(n, r) for n, rs in sizes.items() for r in rs if r["path"] == route]
        ymax, ystep = nice_max(max(float(r["rps_median"]) for _, r in rows))

        def xpos(c):
            return px + 10 + (pw - 20) * conns.index(c) / max(1, len(conns) - 1)

        def ypos(v):
            return y0 + ph - ph * v / ymax

        svg.append(text(px - 48, y0 - 26, ROUTE_TITLES[route], 13, weight="600"))
        v = 0
        while v <= ymax:
            y = ypos(v)
            svg.append(f'<line x1="{px}" y1="{y:.1f}" x2="{px + pw}" y2="{y:.1f}" '
                       f'stroke="{AXIS if v == 0 else GRID}" stroke-width="1"/>')
            svg.append(text(px - 8, y + 4, compact(v), 11, TEXT2, "end"))
            v += ystep
        for c in conns:
            svg.append(text(xpos(c), y0 + ph + 18, f"{c:,}", 11, TEXT2, "middle"))
        svg.append(text(px + pw / 2, y0 + ph + 42, "Concurrent connections", 11, TEXT2, "middle"))

        # One line per CPU size; its end is labelled with the size and the last value.
        for n in cpus:
            pts = sorted((int(r["connections"]), float(r["rps_median"])) for m, r in rows if m == n)
            if not pts:
                continue
            o = opacity(n)
            xy = [(xpos(c), ypos(v)) for c, v in pts]
            svg.append(f'<polyline points="{" ".join(f"{x:.1f},{y:.1f}" for x, y in xy)}" fill="none" '
                       f'stroke="{ACCENT}" stroke-opacity="{o:.2f}" stroke-width="2" '
                       f'stroke-linejoin="round" stroke-linecap="round"/>')
            for x, y in xy:
                svg.append(f'<circle cx="{x:.1f}" cy="{y:.1f}" r="4" fill="{ACCENT}" fill-opacity="{o:.2f}"/>')
            name = f"{n} vCPU" if n else "unpinned"
            svg.append(text(xy[-1][0] + 9, xy[-1][1] + 4, f"{name} · {pts[-1][1] / 1000:.0f}K", 11))
    svg.append("</svg>")
    out.write_text("\n".join(svg) + "\n")
    print(f"wrote {out}")


if __name__ == "__main__":
    if len(sys.argv) < 2:
        sys.exit(__doc__)
    root = Path(sys.argv[1])
    main(root, Path(sys.argv[2]) if len(sys.argv) > 2 else root / "throughput.svg")
