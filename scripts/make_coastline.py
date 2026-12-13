"""Build the small Nordic coastline file used by the coverage plot (run once; the result is committed).

Usage:
    uv run python scripts/make_coastline.py [path/to/ne_10m_coastline.geojson]

Source: Natural Earth 1:10m coastline (public domain, naturalearthdata.com). Lines are cut to the Nordic box
and rounded to three decimals (about 100 m), which is plenty for a plot.
"""

from __future__ import annotations

import json
import sys
import urllib.request
from pathlib import Path

SOURCE = "https://raw.githubusercontent.com/nvkelso/natural-earth-vector/master/geojson/ne_10m_coastline.geojson"
OUT = Path(__file__).resolve().parents[1] / "shared" / "coastline_nordic.json"
WEST, EAST, SOUTH, NORTH = 3.0, 33.0, 53.0, 72.0


def inside(lon: float, lat: float) -> bool:
    return WEST <= lon <= EAST and SOUTH <= lat <= NORTH


def runs_inside(line: list[list[float]]) -> list[list[list[float]]]:
    """The stretches of a line that lie inside the box, each as its own line of [lon, lat] points."""
    runs: list[list[list[float]]] = []
    current: list[list[float]] = []
    for lon, lat, *_ in line:
        if inside(lon, lat):
            current.append([round(lon, 3), round(lat, 3)])
        elif current:
            runs.append(current)
            current = []
    return [r for r in runs + ([current] if current else []) if len(r) > 1]


def lines_of(geojson: dict) -> list[list[list[float]]]:
    lines = []
    for feature in geojson["features"]:
        geometry = feature["geometry"]
        parts = [geometry["coordinates"]] if geometry["type"] == "LineString" else geometry["coordinates"]
        for part in parts:
            lines += runs_inside(part)
    return lines


def main(argv: list[str]) -> int:
    if len(argv) > 1:
        geojson = json.loads(Path(argv[1]).read_text(encoding="utf-8"))
    else:
        with urllib.request.urlopen(SOURCE, timeout=120) as response:
            geojson = json.load(response)
    lines = lines_of(geojson)
    OUT.parent.mkdir(parents=True, exist_ok=True)
    OUT.write_text(json.dumps({"source": "Natural Earth 1:10m coastline, public domain", "lines": lines},
                              separators=(",", ":")), encoding="utf-8")
    print(f"{len(lines)} lines, {sum(len(line) for line in lines)} points -> {OUT}")
    return 0


if __name__ == "__main__":
    raise SystemExit(main(sys.argv))
