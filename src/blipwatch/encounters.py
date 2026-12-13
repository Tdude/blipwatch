"""Encounters: two blips that stay close to each other away from the coast.

Plain geometry, checked every few seconds on the live picture. An encounter is not an accusation: most are
pilot boats, tugs and refuelling, and each one carries a first guess at the dull explanation, taken from
which two kinds of blip met. What moved between them, if anything, cannot be seen in position data.
(docs/DECISIONS.md D16.)
"""

from __future__ import annotations

import math
import threading
from collections.abc import Callable
from dataclasses import dataclass, replace

from blipwatch.coast import KM_PER_DEGREE, coast_km
from blipwatch.picture import Blip

CLOSE_METERS = 500.0
OPEN_WATER_KM = 2.0  # nearer the coast than this is a port, a quay or a narrow channel
LOG_MINUTES = 10.0  # shorter meetings are not kept
SHIP_FRESH_SECONDS = 400  # an anchored ship reports every three minutes
PLANE_FRESH_SECONDS = 120  # the aircraft feed comes round about every 40 s
PLANE_MAX_ALTITUDE_M = 300.0  # an aircraft counts only when it is this low over a ship
GRACE_SECONDS = 120  # a pair is over when it has not been seen close for this long
SERVICE_CRAFT = frozenset({"pilot", "tug", "rescue", "police", "work boat"})  # two of these together: their base
BUCKET_DEGREES = 0.02


@dataclass(frozen=True)
class Encounter:
    a: Blip
    b: Blip
    started: float
    last: float
    lat: float
    lon: float
    closest_m: float
    coast_km: float

    @property
    def minutes(self) -> float:
        return (self.last - self.started) / 60

    @property
    def likely(self) -> str:
        return likely_reason(self.a, self.b)

    def as_dict(self) -> dict:
        return {"a": {"id": self.a.id, "name": self.a.name, "category": self.a.category},
                "b": {"id": self.b.id, "name": self.b.name, "category": self.b.category},
                "started": self.started, "last": self.last, "minutes": round(self.minutes, 1),
                "lat": round(self.lat, 4), "lon": round(self.lon, 4), "closest_m": round(self.closest_m),
                "coast_km": round(self.coast_km, 1), "likely": self.likely}


_REASONS = (  # first match wins; "" means no dull explanation comes to mind
    ("helicopter", "A helicopter visit: crew change, pilot transfer or a rescue exercise"),
    ("pilot", "A pilot going aboard or leaving"),
    ("tug", "A tug towing or assisting"),
    ("rescue", "A rescue boat: an exercise or someone needing help"),
    ("police", "An inspection"),
    ("work boat", "Work at sea: dredging, diving or cable laying"),
    ("fishing", "Fishing boats working together"),
)


def likely_reason(a: Blip, b: Blip) -> str:
    kinds = {a.category, b.category}
    for category, reason in _REASONS:
        if category in kinds:
            return reason
    if kinds == {"tanker"} or kinds == {"tanker", "cargo"}:
        return "Refuelling or moving cargo between ships"
    if "other" in kinds:
        return "One of them is of an unlisted kind: often an icebreaker or a service vessel"
    return ""


def meters_between(a: Blip, b: Blip) -> float:
    """Flat-map distance: exact enough for blips a few hundred metres apart, rough across hundreds of km."""
    kx = KM_PER_DEGREE * math.cos(math.radians((a.lat + b.lat) / 2))
    return math.hypot((a.lon - b.lon) * kx, (a.lat - b.lat) * KM_PER_DEGREE) * 1000


def eligible(blip: Blip, now: float) -> bool:
    if blip.domain == "plane":
        return (now - blip.time <= PLANE_FRESH_SECONDS and blip.altitude_m is not None
                and blip.altitude_m <= PLANE_MAX_ALTITUDE_M)
    return blip.status != "moored" and now - blip.time <= SHIP_FRESH_SECONDS  # moored means tied up at a quay


def close_pairs(blips: list[Blip]) -> list[tuple[Blip, Blip, float]]:
    """Pairs within CLOSE_METERS with at least one ship, found through a coarse grid instead of all-against-all.

    Two service craft together (pilot boats, tugs…) are left out: that is where they wait between jobs.
    """
    buckets: dict[tuple[int, int], list[Blip]] = {}
    for blip in blips:
        key = (math.floor(blip.lat / BUCKET_DEGREES), math.floor(blip.lon / BUCKET_DEGREES))
        buckets.setdefault(key, []).append(blip)
    pairs = []
    for (i, j), here in buckets.items():
        around = [o for di in (-1, 0, 1) for dj in (-1, 0, 1) for o in buckets.get((i + di, j + dj), ())]
        for a in here:
            for b in around:
                if a.id >= b.id or "ship" not in (a.domain, b.domain):
                    continue
                if a.category in SERVICE_CRAFT and b.category in SERVICE_CRAFT:
                    continue
                if (d := meters_between(a, b)) <= CLOSE_METERS:
                    pairs.append((a, b, d))
    return pairs


def nearest_helicopter(blips: list[Blip], now: float) -> dict | None:
    """The helicopter closest to any ship right now, and how far: the near miss shown when nothing has met."""
    ships = [b for b in blips if b.domain == "ship" and now - b.time <= SHIP_FRESH_SECONDS]
    helicopters = [b for b in blips if b.category == "helicopter" and now - b.time <= PLANE_FRESH_SECONDS]
    pairs = [(meters_between(h, s), h, s) for h in helicopters for s in ships]
    if not pairs:
        return None
    meters, helicopter, ship = min(pairs, key=lambda pair: pair[0])
    return {"helicopter": {"id": helicopter.id, "name": helicopter.name, "altitude": helicopter.altitude_m},
            "ship": {"id": ship.id, "name": ship.name}, "km": round(meters / 1000, 1),
            "helicopters": len(helicopters)}


class Tracker:
    """Remembers which pairs are close right now and for how long. `update` returns the ones that just ended."""

    def __init__(self, coast: Callable[[float, float], float] = coast_km) -> None:
        self._coast = coast
        self._lock = threading.Lock()
        self._open: dict[tuple[str, str], Encounter] = {}
        self._ashore: dict[tuple[str, str], float] = {}  # pairs first seen near the coast -> last seen

    def update(self, blips: list[Blip], now: float) -> list[Encounter]:
        pairs = close_pairs([b for b in blips if eligible(b, now)])
        with self._lock:
            for a, b, meters in pairs:
                key = (a.id, b.id)
                known = self._open.get(key)
                if known is not None:
                    self._open[key] = replace(known, a=a, b=b, last=now, closest_m=min(known.closest_m, meters))
                elif key in self._ashore:
                    self._ashore[key] = now
                else:
                    lat, lon = (a.lat + b.lat) / 2, (a.lon + b.lon) / 2
                    coast = self._coast(lat, lon)
                    if coast < OPEN_WATER_KM:
                        self._ashore[key] = now
                    else:
                        self._open[key] = Encounter(a, b, now, now, lat, lon, meters, coast)
            self._ashore = {k: t for k, t in self._ashore.items() if now - t <= GRACE_SECONDS}
            ended = [e for e in self._open.values() if now - e.last > GRACE_SECONDS]
            self._open = {k: e for k, e in self._open.items() if now - e.last <= GRACE_SECONDS}
        return [e for e in ended if e.minutes >= LOG_MINUTES]

    def ongoing(self) -> list[Encounter]:
        with self._lock:
            return sorted(self._open.values(), key=lambda e: e.started)

    def minutes_together(self) -> dict[str, float]:
        """For each blip in an encounter right now: its longest one, in minutes (what the rules check)."""
        together: dict[str, float] = {}
        for encounter in self.ongoing():
            for blip in (encounter.a, encounter.b):
                together[blip.id] = max(together.get(blip.id, 0.0), encounter.minutes)
        return together
