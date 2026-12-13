"""The flow grid: where blips travel and where they wait, added up over time.

The map is cut into small cells. For each cell the grid keeps, per group of vessels:
- passages per compass sector (8 of them), with the summed velocity, so two-way lanes do not cancel out;
- minutes spent nearly still (ports, anchorages).

It is built from a recording (`blipwatch-flow data/raw`) and keeps growing from the live stream while the
app runs. Only these sums are stored, no tracks (docs/DECISIONS.md D13).

Usage:
    uv run blipwatch-flow data/raw            # writes data/flow.json
"""

from __future__ import annotations

import argparse
import json
import math
import os
import sys
import threading
from pathlib import Path

from blipwatch import feed
from blipwatch.picture import MILITARY_SHIP_TYPE, Position, ship_category, ship_position
from blipwatch.summary import read_records

CELL_LAT = 0.02  # about 2.2 km
CELL_LON = 0.04  # about 2.2 km at 60 degrees north
SECTORS = 8
MOVING_KMH = 2.0  # slower than this counts as waiting
DWELL_SECONDS = 60  # one waiting minute per vessel and cell, counted once it has waited that long there
SHOWN_DWELL_MINUTES = 5  # a cell with fewer waiting minutes in all is not drawn as a waiting place
GROUPS = ("cargo", "tanker", "passenger", "other")
VERSION = 1


def group_of(category: str) -> int:
    if category == "fast ferry":
        return GROUPS.index("passenger")
    return GROUPS.index(category) if category in GROUPS else GROUPS.index("other")


def cell_index(lat: float, lon: float) -> tuple[int, int]:
    return math.floor(lat / CELL_LAT), math.floor(lon / CELL_LON)


def sector_of(course: float) -> int:
    """0 = north, 2 = east, 4 = south, 6 = west; each sector is 45 degrees wide, centred on its direction."""
    return int(((course % 360) + 22.5) // 45) % SECTORS


def velocity(speed_kmh: float, course: float) -> tuple[float, float]:
    """(east, north) components in km/h. Course is degrees clockwise from north."""
    angle = math.radians(course)
    return speed_kmh * math.sin(angle), speed_kmh * math.cos(angle)


class FlowGrid:
    """Thread-safe sums. `add` is called for every accepted position, in time order per vessel."""

    def __init__(self) -> None:
        self._lock = threading.Lock()
        self._moving: dict[tuple[int, int, int, int], list[float]] = {}  # (group, i, j, sector) -> [n, vx, vy]
        self._dwell: dict[tuple[int, int, int], int] = {}  # (group, i, j) -> minutes
        self._last: dict[str, tuple[int, int, int, float]] = {}  # blip id -> (i, j, sector or -1, time)
        self.positions = 0
        self.since: float | None = None
        self.until: float | None = None
        self._loaded_until: float | None = None  # positions up to here were counted before a restart

    def add(self, blip_id: str, category: str, position: Position) -> None:
        with self._lock:
            if self._loaded_until is not None and position.time <= self._loaded_until:
                return  # already counted in the file this grid was loaded from
            self.positions += 1
            self.since = position.time if self.since is None else min(self.since, position.time)
            self.until = position.time if self.until is None else max(self.until, position.time)
            group = group_of(category)
            i, j = cell_index(position.lat, position.lon)
            if position.speed_kmh is None:
                return  # speed not reported: neither moving nor waiting can be said (D64)
            moving = position.speed_kmh >= MOVING_KMH
            if moving and position.course is None:
                return  # moving, but which way is not reported
            sector = sector_of(position.course) if moving else -1
            last = self._last.get(blip_id)
            if moving:
                if last is None or last[:3] != (i, j, sector):  # a passage: entered the cell or turned
                    vx, vy = velocity(position.speed_kmh, position.course)
                    sums = self._moving.setdefault((group, i, j, sector), [0, 0.0, 0.0])
                    sums[0] += 1
                    sums[1] += vx
                    sums[2] += vy
                    self._last[blip_id] = (i, j, sector, position.time)
            elif last is None or last[:3] != (i, j, -1):
                self._last[blip_id] = (i, j, -1, position.time)  # starts waiting here; nothing counted yet
            elif position.time - last[3] >= DWELL_SECONDS:  # still slow in the same cell a minute later
                self._dwell[(group, i, j)] = self._dwell.get((group, i, j), 0) + 1
                self._last[blip_id] = (i, j, -1, position.time)

    def view(self, group: str | None = None) -> dict:
        """What the page draws: mean velocity per cell and sector, waiting minutes per cell; one group or all."""
        wanted = None if group is None else GROUPS.index(group)
        with self._lock:
            moving: dict[tuple[int, int, int], list[float]] = {}
            for (g, i, j, s), (n, vx, vy) in self._moving.items():
                if wanted is None or g == wanted:
                    sums = moving.setdefault((i, j, s), [0, 0.0, 0.0, 0, g])  # ..., most passages by one group, that group
                    sums[0] += n
                    sums[1] += vx
                    sums[2] += vy
                    if n > sums[3]:
                        sums[3], sums[4] = n, g
            dwell: dict[tuple[int, int], int] = {}
            for (g, i, j), minutes in self._dwell.items():
                if wanted is None or g == wanted:
                    dwell[(i, j)] = dwell.get((i, j), 0) + minutes
            meta = {"positions": self.positions, "since": self.since, "until": self.until}
        return {**meta, "cell": [CELL_LAT, CELL_LON], "groups": list(GROUPS),
                "moving": [[i, j, s, n, round(vx / n, 1), round(vy / n, 1), g]  # g: the group seen most there
                           for (i, j, s), (n, vx, vy, _, g) in moving.items()],
                "dwell": [[i, j, minutes] for (i, j), minutes in dwell.items() if minutes >= SHOWN_DWELL_MINUTES]}

    def around(self, lat: float, lon: float) -> dict:
        """How busy a spot has been: passages and waiting minutes in its cell and the eight around it."""
        ci, cj = cell_index(lat, lon)
        near = {(ci + di, cj + dj) for di in (-1, 0, 1) for dj in (-1, 0, 1)}
        with self._lock:
            passages = sum(n for (_, i, j, _), (n, _, _) in self._moving.items() if (i, j) in near)
            waiting = sum(m for (_, i, j), m in self._dwell.items() if (i, j) in near)
            hours = ((self.until or 0) - (self.since or 0)) / 3600
        return {"passages": int(passages), "waiting_minutes": int(waiting), "hours": hours}

    def dump(self) -> dict:
        with self._lock:
            return {"version": VERSION, "cell": [CELL_LAT, CELL_LON], "positions": self.positions,
                    "since": self.since, "until": self.until,
                    "moving": [[*key, n, round(vx, 1), round(vy, 1)] for key, (n, vx, vy) in self._moving.items()],
                    "dwell": [[*key, minutes] for key, minutes in self._dwell.items()]}

    def save(self, path: Path) -> None:
        path.parent.mkdir(parents=True, exist_ok=True)
        temporary = path.with_suffix(".tmp")
        temporary.write_text(json.dumps(self.dump(), separators=(",", ":")), encoding="utf-8")
        os.replace(temporary, path)

    @classmethod
    def load(cls, path: Path) -> "FlowGrid":
        """The saved grid, or an empty one when the file is missing, from another cell size, or broken."""
        grid = cls()
        try:
            data = json.loads(path.read_text(encoding="utf-8"))
            if data["version"] != VERSION or data["cell"] != [CELL_LAT, CELL_LON]:
                raise ValueError("made with another grid")
            grid._moving = {(g, i, j, s): [n, vx, vy] for g, i, j, s, n, vx, vy in data["moving"]}
            grid._dwell = {(g, i, j): minutes for g, i, j, minutes in data["dwell"]}
            grid.positions, grid.since, grid.until = data["positions"], data["since"], data["until"]
            grid._loaded_until = grid.until
        except FileNotFoundError:
            pass
        except (OSError, ValueError, KeyError, TypeError) as exc:
            print(f"{path}: starting an empty flow grid ({exc})", file=sys.stderr)
            return cls()
        return grid


def ship_types(directory: Path) -> dict[int, int]:
    """Ship type per MMSI from a recording's metadata lines (a quick first pass)."""
    types: dict[int, int] = {}
    for record in read_records(directory.glob("ais-*.jsonl.gz")):
        if record.get("k") == feed.METADATA and isinstance(record.get("m"), int):
            kind = (record.get("d") or {}).get("type")
            if isinstance(kind, int):
                types[record["m"]] = kind
    return types


def build(directory: Path, show_military: bool = False) -> FlowGrid:
    """A grid from a recording. Vessels without a known type, and military ones, are left out."""
    types = ship_types(directory)
    grid = FlowGrid()
    for record in read_records(directory.glob("ais-*.jsonl.gz")):
        mmsi = record.get("m")
        if record.get("k") != feed.LOCATION or mmsi not in types:
            continue
        if types[mmsi] == MILITARY_SHIP_TYPE and not show_military:
            continue
        position = ship_position(record.get("d") or {})
        if position is not None:
            grid.add(f"ship:{mmsi}", ship_category(types[mmsi]), position)
    return grid


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    parser.add_argument("directory", type=Path, help="a recording made by blipwatch-record")
    parser.add_argument("--out", type=Path, default=Path("data/flow.json"))
    args = parser.parse_args(argv)
    if not list(args.directory.glob("ais-*.jsonl.gz")):
        print(f"no ais-*.jsonl.gz files in {args.directory}", file=sys.stderr)
        return 1
    grid = build(args.directory, os.getenv("BLIPWATCH_SHOW_MILITARY", "").strip().lower() in {"1", "true", "yes", "on"})
    try:
        grid.save(args.out)
    except OSError as exc:
        print(f"could not write {args.out}: {exc}", file=sys.stderr)
        return 1
    seen = grid.view()
    hours = ((grid.until or 0) - (grid.since or 0)) / 3600
    print(f"{grid.positions:,} positions over {hours:.1f} h -> {len(seen['moving']):,} lane cells, "
          f"{len(seen['dwell']):,} waiting cells in {args.out}")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
