"""Summarise a recording: volume, vessels, reporting intervals, our own outages and a coverage grid.

Usage:
    uv run blipwatch-summary data/raw                       # text summary
    uv run blipwatch-summary data/raw --grid coverage.csv --plot coverage.png

These numbers decide the table design, the retention and the coverage model (docs/PLAN.md, phase 0).
"""

from __future__ import annotations

import argparse
import csv
import gzip
import json
import math
import sys
from collections import Counter
from collections.abc import Iterable, Iterator
from dataclasses import dataclass, field
from datetime import datetime, timezone
from pathlib import Path

from blipwatch import feed, shared

CELL_DEGREES = 0.25
OWN_GAP_SECONDS = 60  # the status topic ticks every few seconds: longer silence means we were offline
INTERVAL_BUCKETS = (15, 60, 180, 600, 3600)  # seconds between two positions of the same vessel


def read_records(paths: Iterable[Path]) -> Iterator[dict]:
    """Records from gzip JSONL files, in file order; a truncated last line (crash) is skipped."""
    for path in sorted(paths):
        try:
            with gzip.open(path, "rt", encoding="utf-8") as f:
                for line in f:
                    try:
                        yield json.loads(line)
                    except ValueError:
                        continue
        except (EOFError, OSError) as exc:
            print(f"{path.name}: stopped reading early ({exc})", file=sys.stderr)


def valid_position(lat: object, lon: object) -> bool:
    """AIS sends lat 91 / lon 181 for "not available"."""
    return (isinstance(lat, (int, float)) and isinstance(lon, (int, float))
            and -90 <= lat <= 90 and -180 <= lon <= 180)


def cell_of(lat: float, lon: float, size: float = CELL_DEGREES) -> tuple[float, float]:
    """South-west corner of the grid cell a position falls in."""
    return (round(math.floor(lat / size) * size, 6), round(math.floor(lon / size) * size, 6))


def bucket_label(seconds: float) -> str:
    for limit in INTERVAL_BUCKETS:
        if seconds <= limit:
            return f"<={limit}s"
    return f">{INTERVAL_BUCKETS[-1]}s"


@dataclass
class Summary:
    kinds: Counter = field(default_factory=Counter)
    per_hour: Counter = field(default_factory=Counter)
    ship_types: dict[int, int] = field(default_factory=dict)  # mmsi -> AIS ship type
    last_seen: dict[int, int] = field(default_factory=dict)  # mmsi -> last position time
    intervals: Counter = field(default_factory=Counter)
    cells: dict[tuple[float, float], list] = field(default_factory=dict)  # cell -> [positions, {mmsi}]
    own_gaps: list[tuple[float, float]] = field(default_factory=list)
    disconnects: int = 0
    invalid_positions: int = 0
    delays: Counter = field(default_factory=Counter)  # whole seconds between AIS time and our receipt
    first: float | None = None
    last: float | None = None

    def add(self, record: dict) -> None:
        received, kind = record.get("r"), record.get("k")
        if not isinstance(received, (int, float)) or not isinstance(kind, str):
            return
        if self.last is not None and received - self.last > OWN_GAP_SECONDS:
            self.own_gaps.append((self.last, received))
        self.first = received if self.first is None else self.first
        self.last = received
        self.kinds[kind] += 1
        data, mmsi = record.get("d") or {}, record.get("m")
        if kind == feed.CONNECTION:
            self.disconnects += data.get("event") == "disconnect"
        elif kind == feed.METADATA and isinstance(mmsi, int) and isinstance(data.get("type"), int):
            self.ship_types[mmsi] = data["type"]
        elif kind == feed.LOCATION and isinstance(mmsi, int):
            self._add_location(received, mmsi, data)

    def _add_location(self, received: float, mmsi: int, data: dict) -> None:
        hour = datetime.fromtimestamp(received, tz=timezone.utc).strftime("%Y-%m-%d %H")
        self.per_hour[hour] += 1
        when = data.get("time")
        if isinstance(when, int):
            self.delays[min(max(int(received - when), -1), 600)] += 1
            previous = self.last_seen.get(mmsi)
            if previous is not None and when > previous:
                self.intervals[bucket_label(when - previous)] += 1
            self.last_seen[mmsi] = max(when, previous or 0)
        else:
            self.last_seen.setdefault(mmsi, 0)
        lat, lon = data.get("lat"), data.get("lon")
        if not valid_position(lat, lon):
            self.invalid_positions += 1
            return
        entry = self.cells.setdefault(cell_of(lat, lon), [0, set()])
        entry[0] += 1
        entry[1].add(mmsi)


def summarise(records: Iterable[dict]) -> Summary:
    summary = Summary()
    for record in records:
        summary.add(record)
    return summary


def median_delay(delays: Counter) -> int | None:
    total, running = sum(delays.values()), 0
    for seconds in sorted(delays):
        running += delays[seconds]
        if running * 2 >= total:
            return seconds
    return None


def _iso(epoch: float) -> str:
    return datetime.fromtimestamp(epoch, tz=timezone.utc).strftime("%Y-%m-%d %H:%M:%S")


def report(s: Summary) -> str:
    if s.first is None:
        return "no records"
    hours = max((s.last - s.first) / 3600, 1e-9)
    positions = s.kinds[feed.LOCATION]
    lats = [c[0] for c in s.cells]
    lons = [c[1] for c in s.cells]
    lines = [
        f"period (UTC):      {_iso(s.first)} to {_iso(s.last)} ({hours:.2f} h)",
        f"messages:          {dict(s.kinds)}",
        f"positions/hour:    {positions / hours:,.0f} (projected {positions / hours * 24:,.0f} per day)",
        f"vessels seen:      {len(s.last_seen)} with positions, {len(s.ship_types)} with a ship type",
        f"invalid positions: {s.invalid_positions}",
        f"feed delay:        median {median_delay(s.delays)} s between AIS time and receipt",
        f"own outages:       {len(s.own_gaps)} longer than {OWN_GAP_SECONDS} s, {s.disconnects} disconnects",
    ]
    lines += [f"  offline {_iso(a)} to {_iso(b)} ({(b - a) / 60:.1f} min)" for a, b in s.own_gaps[:20]]
    if s.cells:
        size = CELL_DEGREES
        lines.append(f"area:              lat {min(lats)} to {max(lats) + size}, lon {min(lons)} to {max(lons) + size} "
                     f"({len(s.cells)} cells of {size} degrees)")
    total = sum(s.intervals.values()) or 1
    order = [f"<={b}s" for b in INTERVAL_BUCKETS] + [f">{INTERVAL_BUCKETS[-1]}s"]
    lines.append("time between a vessel's positions: "
                 + ", ".join(f"{k} {s.intervals[k] / total:.1%}" for k in order))
    types = Counter(t // 10 * 10 for t in s.ship_types.values())
    lines.append("ship types (tens): " + ", ".join(f"{t}: {n}" for t, n in sorted(types.items())))
    return "\n".join(lines)


def write_grid(s: Summary, path: Path) -> None:
    with path.open("w", newline="", encoding="utf-8") as f:
        writer = csv.writer(f)
        writer.writerow(["lat", "lon", "positions", "vessels"])
        for (lat, lon), (positions, vessels) in sorted(s.cells.items()):
            writer.writerow([lat, lon, positions, len(vessels)])


PLOT_MARGIN_DEGREES = 1.0


def coastline() -> list[list[list[float]]]:
    """Nordic coastline as lines of [lon, lat] (Natural Earth, public domain; scripts/make_coastline.py)."""
    text = shared.coastline_text()
    return json.loads(text)["lines"]


def write_plot(s: Summary, path: Path) -> None:
    """Coverage map: one square per grid cell, coloured by the number of positions (log scale)."""
    if not s.cells:
        raise RuntimeError("no valid positions to plot")
    try:
        import matplotlib
        matplotlib.use("Agg")
        import matplotlib.pyplot as plt
        from matplotlib.colors import LogNorm
    except ImportError as exc:
        raise RuntimeError("the plot needs matplotlib: uv sync --group plot") from exc
    cells = sorted(s.cells.items())
    fig, ax = plt.subplots(figsize=(11, 8))
    for line in coastline():
        ax.plot([p[0] for p in line], [p[1] for p in line], color="0.55", linewidth=0.5, zorder=1)
    points = ax.scatter([c[1] + CELL_DEGREES / 2 for c, _ in cells], [c[0] + CELL_DEGREES / 2 for c, _ in cells],
                        c=[v[0] for _, v in cells], norm=LogNorm(), marker="s", s=14, cmap="viridis", zorder=2)
    fig.colorbar(points, ax=ax, label="positions per cell")
    lats, lons, m = [c[0] for c, _ in cells], [c[1] for c, _ in cells], PLOT_MARGIN_DEGREES
    ax.set_xlim(min(lons) - 2 * m, max(lons) + CELL_DEGREES + 2 * m)
    ax.set_ylim(min(lats) - m, max(lats) + CELL_DEGREES + m)
    ax.set_xlabel("longitude")
    ax.set_ylabel("latitude")
    ax.set_title(f"Received AIS positions per {CELL_DEGREES}° cell. {feed.ATTRIBUTION}")
    ax.set_aspect(1.9)  # roughly 1/cos(58°): keeps the Baltic in shape without a map projection
    fig.savefig(path, dpi=130, bbox_inches="tight")
    plt.close(fig)


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    parser.add_argument("directory", type=Path)
    parser.add_argument("--grid", type=Path, help="write the coverage grid as CSV")
    parser.add_argument("--plot", type=Path, help="write the coverage grid as a PNG (needs matplotlib)")
    args = parser.parse_args(argv)
    files = list(args.directory.glob("ais-*.jsonl.gz"))
    if not files:
        print(f"no ais-*.jsonl.gz files in {args.directory}", file=sys.stderr)
        return 1
    summary = summarise(read_records(files))
    print(report(summary))
    try:
        if args.grid:
            write_grid(summary, args.grid)
        if args.plot:
            write_plot(summary, args.plot)
    except (OSError, RuntimeError) as exc:
        print(exc, file=sys.stderr)
        return 1
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
