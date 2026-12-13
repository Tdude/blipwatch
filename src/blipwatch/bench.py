"""blipwatch-bench: numbers instead of impressions, from a recording.

Two parts:
1. Alert volume: how many ships each speed and silence threshold would flag at the end of the recording, and
   what the crews say those ships are doing. Shows what a threshold costs in dull flags.
2. Reader accuracy (with --models): test cases with a known right verdict, made by putting a known fault into
   real ships from the recording, read by each model. "My granny" here is the nothing-odd case: a ship with
   nothing wrong that the model must not talk up.

The right answers are the app designer's judgement built into each case, not ground truth from the sea.
(docs/DECISIONS.md D18.)
"""

from __future__ import annotations

import argparse
import json
import random
import statistics
import sys
import time
from collections import Counter
from dataclasses import dataclass, replace
from pathlib import Path

from blipwatch import feed
from blipwatch.coast import coast_km
from blipwatch.encounters import likely_reason
from blipwatch.flow import FlowGrid
from blipwatch.picture import Blip, Picture, ship_position
from blipwatch.reader import (DEFAULT_URL, _THINK, ChatModel, OpenAICompatChat, ReaderUnavailable, blip_facts,
                              blip_verdict, build_messages, encounter_facts, encounter_verdict, split_verdict)
from blipwatch.rules import DEFAULTS, Rule
from blipwatch.summary import read_records

SPEED_THRESHOLDS_KMH = (45, 60, 80, 110)
SILENCE_THRESHOLDS_MIN = (15, 30, 60)
FRESH_SECONDS = 300
BUSY_PASSAGES = 20
OPEN_SEA_KM = 5.0


def replay(directory: Path) -> tuple[Picture, FlowGrid, float]:
    """The picture and flow grid as they stood at the end of a recording, and that moment."""
    paths = sorted(directory.glob("ais-*.jsonl.gz"))
    picture, flow, end = Picture(), FlowGrid(), 0.0
    for record in read_records(paths):  # names and types first, so every position can be placed
        if record.get("k") == feed.METADATA and isinstance(record.get("d"), dict):
            picture.set_ship_info(record["m"], record["d"].get("name"), record["d"].get("type"))
    for record in read_records(paths):
        if record.get("k") != feed.LOCATION or (position := ship_position(record.get("d") or {})) is None:
            continue
        picture.set_ship_position(record["m"], position)
        category = picture.category_of_ship(record["m"])
        if category is not None:
            flow.add(f"ship:{record['m']}", category, position)
        end = max(end, position.time)
    return picture, flow, end


# ---- part 1: what a threshold costs ----

def alert_volume(blips: list[Blip], now: float) -> list[dict]:
    ships = [b for b in blips if b.domain == "ship"]
    rows = []
    for kmh in SPEED_THRESHOLDS_KMH:
        rows.append(_row(f"faster than {kmh} km/h", [b for b in ships if b.speed_kmh is not None and b.speed_kmh > kmh], ships))
    for minutes in SILENCE_THRESHOLDS_MIN:
        rows.append(_row(f"silent for {minutes} min", [b for b in ships if now - b.time > minutes * 60], ships))
    rows.append(_row("named 'my granny'", [b for b in ships if "my granny" in b.name.lower()], ships))
    return rows


def _row(label: str, flagged: list[Blip], ships: list[Blip]) -> dict:
    status = Counter(b.status or "not stated" for b in flagged)
    return {"rule": label, "flagged": len(flagged), "of": len(ships), "moored": status["moored"],
            "anchored": status["anchored"], "under way": status["under way"], "not stated": status["not stated"]}


def volume_table(rows: list[dict]) -> str:
    head = f"{'rule':<24}{'flagged':>8}{'share':>8}{'moored':>8}{'anchored':>10}{'under way':>11}"
    lines = [f"{r['rule']:<24}{r['flagged']:>8}{r['flagged'] / max(r['of'], 1):>8.1%}{r['moored']:>8}"
             f"{r['anchored']:>10}{r['under way']:>11}" for r in rows]
    return "\n".join([head, *lines])


# ---- part 2: cases with a known right verdict ----

@dataclass(frozen=True)
class Case:
    kind: str
    expected: str
    facts: tuple[str, ...]
    app_verdict: str | None = None  # what the app's own rules say (reader.blip_verdict)


def _rule(rule_id: str) -> Rule:
    return next(r for r in DEFAULTS.rules if r.id == rule_id)


def _meeting(a: Blip, b: Blip, minutes: float, meters: float, now: float) -> tuple[dict, Blip, Blip]:
    """An encounter record with b placed `meters` north of a, both lying nearly still and just heard."""
    a = replace(a, speed_kmh=1.0, time=now - 20, status="under way")
    b = replace(b, lat=a.lat + meters / 111_200, lon=a.lon, speed_kmh=1.0, time=now - 10, status="under way")
    record = {"a": {"id": a.id, "name": a.name, "category": a.category},
              "b": {"id": b.id, "name": b.name, "category": b.category}, "started": now - minutes * 60, "last": now,
              "minutes": minutes, "lat": a.lat, "lon": a.lon, "closest_m": meters,
              "coast_km": coast_km(a.lat, a.lon), "likely": likely_reason(a, b)}
    return record, a, b


def make_cases(blips: list[Blip], flow: FlowGrid, now: float, per_kind: int, seed: int) -> list[Case]:
    rng = random.Random(seed)
    ships = sorted((b for b in blips if b.domain == "ship"), key=lambda b: b.id)
    fresh = [b for b in ships if now - b.time <= FRESH_SECONDS]
    moving = [b for b in fresh if b.status == "under way" and b.speed_kmh is not None and 10 <= b.speed_kmh <= 45
              and coast_km(b.lat, b.lon) >= 2]
    berthed = [b for b in fresh if b.status in ("moored", "anchored")]
    busy = [b for b in moving if flow.around(b.lat, b.lon)["passages"] >= BUSY_PASSAGES]
    open_sea = [b for b in moving if b.category in ("cargo", "tanker") and coast_km(b.lat, b.lon) >= OPEN_SEA_KM]
    pilots = [b for b in ships if b.category == "pilot"]

    def pick(pool: list[Blip], count: int = per_kind) -> list[Blip]:
        return rng.sample(pool, min(count, len(pool)))

    def one(kind: str, expected: str, blip: Blip, rule_id: str | None) -> Case:
        matched = [_rule(rule_id)] if rule_id else []
        return Case(kind, expected, tuple(blip_facts(blip, matched, flow, now, fresh)),
                    blip_verdict(blip, matched, now, fresh))

    def meeting(kind: str, expected: str, record: dict, a: Blip, b: Blip) -> Case:
        return Case(kind, expected, tuple(encounter_facts(record, a, b, flow, now)), encounter_verdict(record))

    cases = [one("impossible speed", "glitch", replace(b, speed_kmh=rng.uniform(115, 180)), "too-fast")
             for b in pick(moving)]
    cases += [one("silent at a berth or anchorage", "routine", replace(b, time=now - rng.uniform(65, 120) * 60),
                  "gone-quiet") for b in pick(berthed)]
    cases += [one("silent while under way on a busy lane", "look", replace(b, time=now - rng.uniform(65, 120) * 60),
                  "gone-quiet") for b in pick(busy)]
    cases += [one("nothing odd (my granny)", "routine", b, None) for b in pick(moving)]
    for ship, pilot in zip(pick(moving), pick(pilots)):
        record, a, b = _meeting(ship, pilot, rng.uniform(12, 25), rng.uniform(30, 150), now)
        cases.append(meeting("pilot boat alongside", "routine", record, a, b))
    pairs = pick(open_sea, per_kind * 2)
    for first, second in zip(pairs[::2], pairs[1::2]):
        record, a, b = _meeting(first, second, rng.uniform(30, 60), rng.uniform(20, 60), now)
        cases.append(meeting("two cargo ships together far out", "look", record, a, b))
    return cases


def read_cases(chat: ChatModel, cases: list[Case]) -> list[dict]:
    results = []
    for case in cases:
        started = time.monotonic()
        try:
            answer = _THINK.sub("", chat.complete(build_messages(list(case.facts), ask_verdict=True))).strip()
        except ReaderUnavailable as exc:
            answer = f"(no answer: {exc})"
        verdict, _ = split_verdict(answer)
        results.append({"kind": case.kind, "expected": case.expected, "verdict": verdict, "answer": answer,
                        "facts": list(case.facts), "seconds": round(time.monotonic() - started, 1)})
    return results


def score(results: list[dict]) -> dict:
    kinds: dict[str, list[dict]] = {}
    for result in results:
        kinds.setdefault(result["kind"], []).append(result)
    quiet = [r for r in results if r["expected"] != "look"]
    odd = [r for r in results if r["expected"] == "look"]
    return {
        "cases": len(results),
        "right": sum(r["verdict"] == r["expected"] for r in results),
        "by_kind": {k: {"right": sum(r["verdict"] == r["expected"] for r in rs), "of": len(rs),
                        "expected": rs[0]["expected"]} for k, rs in kinds.items()},
        "false_alarms": sum(r["verdict"] == "look" for r in quiet), "dull_cases": len(quiet),
        "missed": sum(r["verdict"] != "look" for r in odd), "odd_cases": len(odd),
        "no_verdict": sum(r["verdict"] is None for r in results),
        "median_seconds": statistics.median(r["seconds"] for r in results) if results else 0.0,
    }


def score_table(model: str, s: dict) -> str:
    lines = [f"{model}: {s['right']}/{s['cases']} right, {s['false_alarms']}/{s['dull_cases']} dull cases called 'look', "
             f"{s['missed']}/{s['odd_cases']} odd cases missed, {s['no_verdict']} without a verdict, "
             f"median {s['median_seconds']:.0f} s"]
    lines += [f"    {kind:<40}{v['right']:>3}/{v['of']:<3} (right answer: {v['expected']})" for kind, v in s["by_kind"].items()]
    return "\n".join(lines)


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(description=__doc__.split("\n\n")[0])
    parser.add_argument("directory", type=Path, help="folder with a recording, e.g. data/raw")
    parser.add_argument("--models", default="", help="comma-separated model names to test as readers")
    parser.add_argument("--url", default=DEFAULT_URL, help="OpenAI-compatible server (default: Ollama on this machine)")
    parser.add_argument("--per-kind", type=int, default=8, help="test cases per kind (default 8)")
    parser.add_argument("--seed", type=int, default=1)
    parser.add_argument("--out", type=Path, default=Path("data/bench"))
    args = parser.parse_args(argv)
    if not args.directory.is_dir():
        print(f"no such folder: {args.directory}", file=sys.stderr)
        return 2
    picture, flow, now = replay(args.directory)
    blips = picture.snapshot(now)
    if not blips:
        print("the recording holds no ships with a known type", file=sys.stderr)
        return 1
    print(f"{len(blips)} ships at the end of the recording\n\n{volume_table(alert_volume(blips, now))}\n")
    cases = make_cases(blips, flow, now, max(1, args.per_kind), args.seed)
    print(f"{len(cases)} test cases: " + ", ".join(f"{n} {k}" for k, n in Counter(c.kind for c in cases).items()))
    agree = sum(c.app_verdict == c.expected for c in cases)
    routine = sum(c.expected == "routine" for c in cases)
    print(f"always answering 'routine' would be right in {routine}/{len(cases)}; the app's own rules agree with "
          f"{agree}/{len(cases)} (expected: the cases are built from the same facts, so this checks wiring only)")
    stamp = time.strftime("%Y%m%dT%H%M%S")
    for model in [m.strip() for m in args.models.split(",") if m.strip()]:
        results = read_cases(OpenAICompatChat(args.url, model), cases)
        summary = score(results)
        args.out.mkdir(parents=True, exist_ok=True)
        path = args.out / f"reader-{model.replace('/', '_').replace(':', '_')}-{stamp}.json"
        path.write_text(json.dumps({"model": model, "seed": args.seed, "score": summary, "results": results}, indent=1))
        print(f"\n{score_table(model, summary)}\n    saved to {path}")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
