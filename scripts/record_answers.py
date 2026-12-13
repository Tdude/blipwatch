"""Record what the Python app answers for a fixed input, as the specification for the Go version (D39, D42).

The input is an invented half hour at sea: made-up ships with made-up numbers and names, written in the same
line format as a recording (feed.record_line). It is replayed through the same code the live stream uses,
with the clock taken from the lines, and the API's answers are saved as files. The Go version must give the
same answers for the same input.

Usage:
    uv run python scripts/record_answers.py                    # rewrites testdata/golden/
    uv run python scripts/record_answers.py --input data/raw/ais-20261211T16.jsonl.gz --out /some/folder
"""

from __future__ import annotations

import argparse
import gzip
import json
import sys
import tempfile
from collections.abc import Iterable, Iterator
from pathlib import Path

from fastapi.testclient import TestClient

from blipwatch import feed, live
from blipwatch.coast import coast_km
from blipwatch.encounters import OPEN_WATER_KM, Tracker
from blipwatch.flow import GROUPS, FlowGrid
from blipwatch.picture import Picture
from blipwatch.rules import RuleStore
from blipwatch.store import SQLiteStore
from blipwatch.web.app import ENCOUNTER_CHECK_SECONDS, create_app

GOLDEN = Path(__file__).resolve().parent.parent / "testdata" / "golden"
START = 1_800_000_000.0  # a fixed moment; nothing here reads the real clock
MINUTES = 30
ASK_AFTER_SECONDS = 5.0  # the answers are asked for this long after the last line
SEA_LAT, SEA_LON = 59.80, 24.60  # the middle of the Gulf of Finland
HARBOUR_LAT, HARBOUR_LON = 60.15, 24.95  # by the coast, so a pair here is "ashore"
KEPT_HEADERS = ("content-type", "cache-control", "content-security-policy", "x-content-type-options")

# mmsi, name, AIS ship type, destination. All invented; 99… is not a real country's range.
SHIPS = (
    (990000001, "TEST CARGO EAST", 70, "DEHAM"),
    (990000002, "TEST TANKER WEST", 80, "RU LED"),
    (990000003, "TEST FERRY", 60, "FI HEL>EE TLL"),
    (990000004, "TEST PILOT", 50, ""),
    (990000005, "TEST CARGO WAITING", 71, "FOR ORDERS"),
    (990000006, "TEST GREY", 35, "SE STO"),  # military: must never be answered
    (990000008, "TEST TOO FAST", 70, "XYZZY"),
    (990000009, "TEST GONE QUIET", 79, "PL GDN"),
    (990000010, "MY GRANNY", 37, "?"),
    (990000011, "TEST ANCHORED", 80, "HAMBURG"),
    (990000012, "TEST BRIEF A", 70, "DK CPH"),
    (990000013, "TEST BRIEF B", 80, "DK CPH"),
    (990000014, "TEST QUAY A", 70, "FI HEL"),
    (990000015, "TEST QUAY B", 60, "FI HEL"),
    (990000016, "", None, None),  # a name and type that are missing: shown under its number as "other"
)
NO_METADATA = 990000007  # reports positions but never says what it is: not shown


def location(minute: float, mmsi: int, lat: object, lon: float, sog: object, cog: object, nav: int = 0,
             at: float | None = None) -> tuple[float, str, int, dict]:
    received = START + minute * 60
    tidy_lat = round(lat, 6) if isinstance(lat, float) else lat
    data = {"lat": tidy_lat, "lon": round(lon, 6), "sog": sog, "cog": cog, "navStat": nav,
            "time": received if at is None else at}
    return received + 0.5, feed.LOCATION, mmsi, data


def scenario() -> list[tuple[float, str, int, dict]]:
    """Every line of the invented half hour, in the order it is received."""
    lines = [(START - 10 + n * 0.01, feed.METADATA, mmsi, {"name": name, "type": kind, "destination": wanted})
             for n, (mmsi, name, kind, wanted) in enumerate(SHIPS)]
    for minute in range(MINUTES + 1):
        lines += minute_of_positions(minute)
    lines.append(location(0, 990000009, SEA_LAT + 0.25, 24.10, 9.0, 250.0, at=START - 3000))  # then silence
    lines.append(location(MINUTES, 990000001, 91.0, SEA_LON, 12.0, 90.0))  # no such latitude: dropped
    lines.append(location(MINUTES, 990000002, "59.9", SEA_LON, 12.0, 270.0))  # text for a number: dropped
    lines.append(location(MINUTES, 990000003, SEA_LAT, SEA_LON, 10.0, 180.0, at=START))  # older than known: ignored
    return sorted(lines, key=lambda line: line[0])


def minute_of_positions(minute: int) -> list[tuple[float, str, int, dict]]:
    step = minute * 0.004  # degrees of longitude a ship at about 12 knots covers in a minute up here
    lines = [
        location(minute, 990000001, SEA_LAT + 0.10, 24.00 + step, 12.0, 90.0),
        location(minute, 990000002, SEA_LAT + 0.14, 25.20 - step, 11.5, 270.0),
        location(minute, 990000003, SEA_LAT + 0.20 - minute * 0.003, 24.80, 18.0, 180.0),
        location(minute, 990000005, SEA_LAT, SEA_LON, 0.3, 360.0, nav=1),
        location(minute, 990000006, SEA_LAT - 0.05, SEA_LON, 10.0, 45.0),
        location(minute, NO_METADATA, SEA_LAT - 0.08, SEA_LON, 10.0, 45.0),
        location(minute, 990000008, SEA_LAT - 0.10, 24.00 + step * 5, 70.0, 90.0),
        location(minute, 990000010, SEA_LAT - 0.12, 24.20, 4.0, 10.0),
        location(minute, 990000011, SEA_LAT + 0.05, 24.30, 102.3, 360.0, nav=1),  # "not available" for both
        location(minute, 990000014, HARBOUR_LAT, HARBOUR_LON, 0.0, 0.0, nav=5),
        location(minute, 990000015, HARBOUR_LAT + 0.001, HARBOUR_LON, 0.0, 0.0, nav=5),
        location(minute, 990000016, SEA_LAT - 0.15, 24.90, 6.0, 300.0),
    ]
    if minute >= 12:  # the pilot arrives at the waiting ship and stays: an encounter still going at the end
        lines.append(location(minute, 990000004, SEA_LAT + 0.002, SEA_LON, 0.5, 200.0))
    else:
        lines.append(location(minute, 990000004, SEA_LAT + 0.10 - minute * 0.008, SEA_LON, 14.0, 180.0))
    apart = 0.0 if 2 <= minute <= 15 else 0.05  # these two lie side by side for a while, then part
    lines.append(location(minute, 990000012, SEA_LAT - 0.20, 25.00, 0.4, 90.0))
    lines.append(location(minute, 990000013, SEA_LAT - 0.20 + 0.002 + apart, 25.00, 0.4, 90.0))
    return lines


def write_input(path: Path, lines: Iterable[tuple[float, str, int, dict]]) -> None:
    path.write_text("".join(feed.record_line(*line) + "\n" for line in lines), encoding="utf-8")


def read_input(paths: Iterable[Path]) -> Iterator[dict]:
    for path in paths:
        opener = gzip.open if path.suffix == ".gz" else open
        with opener(path, "rt", encoding="utf-8") as handle:
            for text in handle:
                record = json.loads(text)
                if isinstance(record, dict) and isinstance(record.get("r"), (int, float)):
                    yield record


def replay(records: Iterable[dict], picture: Picture, flow: FlowGrid, tracker: Tracker, events: SQLiteStore) -> float:
    """Feed every line to the picture as the live stream would, checking for encounters on the app's rhythm."""
    checked = last = None
    for record in records:
        received = last = float(record["r"])
        checked = received if checked is None else checked
        while received - checked >= ENCOUNTER_CHECK_SECONDS:
            checked += ENCOUNTER_CHECK_SECONDS
            for encounter in tracker.update(picture.snapshot(checked), checked):
                events.add(encounter)
        if record.get("k") in (feed.LOCATION, feed.METADATA) and isinstance(record.get("m"), int):
            topic = f"{feed.ROOT}/{record['m']}/{record['k']}"
            live.apply_message(picture, topic, json.dumps(record.get("d")).encode(), flow)
    if last is None:
        raise ValueError("the input holds no lines")
    return last + ASK_AFTER_SECONDS


def answers(web: TestClient) -> dict[str, object]:
    """File name -> what the API answers. Lists come in the app's own order; compare them by id, not position."""
    asked = {"about": "/api/about", "rules": "/api/rules", "blips": "/api/blips", "encounters": "/api/encounters",
             "destinations": "/api/destinations", "flow_all": "/api/flow",
             **{f"flow_{group}": f"/api/flow?group={group}" for group in GROUPS}}
    found: dict[str, object] = {}
    for name, address in asked.items():
        response = web.get(address)
        response.raise_for_status()
        found[name] = response.json()
    headers = {}
    for address in ("/", "/api/about", "/api/coastline", "/static/app.js"):
        response = web.get(address)
        headers[address] = {key: response.headers[key] for key in KEPT_HEADERS if key in response.headers}
    return {**found, "headers": headers}


def record(records: Iterable[dict], out: Path) -> float:
    picture, flow, tracker, events = Picture(), FlowGrid(), Tracker(), SQLiteStore(":memory:")
    now = replay(records, picture, flow, tracker, events)
    with tempfile.TemporaryDirectory() as scratch:
        app = create_app(picture, RuleStore(Path(scratch) / "rules.json"), clock=lambda: now, flow=flow,
                         tracker=tracker, events=events)
        found = answers(TestClient(app))
    events.close()
    out.mkdir(parents=True, exist_ok=True)
    for name, body in found.items():
        text = json.dumps(body, indent=1, sort_keys=True, ensure_ascii=False)
        (out / f"{name}.json").write_text(text + "\n", encoding="utf-8")
    return now


def check_scenario() -> None:
    """The invented places must be where the scenario says: open water, and a harbour."""
    if coast_km(SEA_LAT, SEA_LON) < OPEN_WATER_KM or coast_km(HARBOUR_LAT, HARBOUR_LON) >= OPEN_WATER_KM:
        raise ValueError("the scenario's sea or harbour is not where the coastline file says")


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(description=__doc__.splitlines()[0])
    parser.add_argument("--input", type=Path, nargs="*", help="recorded lines (.jsonl or .jsonl.gz) instead of the invented half hour")
    parser.add_argument("--out", type=Path, default=GOLDEN)
    args = parser.parse_args(argv)
    try:
        if args.input:
            now = record(read_input(args.input), args.out)
        else:
            check_scenario()
            args.out.mkdir(parents=True, exist_ok=True)
            write_input(args.out / "input.jsonl", scenario())
            now = record(read_input([args.out / "input.jsonl"]), args.out)
    except (OSError, ValueError) as error:
        print(f"could not record the answers: {error}", file=sys.stderr)
        return 1
    print(f"answers as of {now:.0f} written to {args.out}", file=sys.stderr)
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
