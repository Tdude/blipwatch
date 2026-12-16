"""Aircraft from adsb.lol (community receivers, ODbL, no key today): the sky half of the picture.

The feed answers per circle of at most 250 nautical miles, so a region is covered by a handful of circles,
asked one at a time with a pause between them. Aircraft on the ground are left out. Aircraft the feed marks
as military are dropped unless the admin switch is on (docs/DECISIONS.md D11, D15).
"""

from __future__ import annotations

import os
import sys
import threading
import time
from collections.abc import Mapping
from dataclasses import dataclass

import httpx

from blipwatch.picture import KNOT_KMH, Blip, Picture
from blipwatch.region import Region

API = "https://api.adsb.lol/v2/point"
ATTRIBUTION = "Aircraft: adsb.lol contributors, ODbL"
PAUSE_SECONDS = 6.0  # the shortest wait between two requests (3 s drew "429"); most are longer, see Budget
DEFAULT_PER_DAY = 500  # what the feed allows one address without a key; a key allows more
DAY_SECONDS = 24 * 3600
# The UTC day in stretches (end, weight): most requests go to 05-21 UTC, which covers 07-22 in Sweden. The last one
# ends a second late, so that neither rounding nor a slightly fast clock asks too early.
STRETCHES = ((5 * 3600, 0.25), (21 * 3600, 1.0), (DAY_SECONDS + 1, 0.25))
SAME_WINDOW_SECONDS = 15 * 60  # the feed's own count is the day's when it ends this near midnight
MISSING_AFTER_SECONDS = 15 * 60  # an aircraft this much older than the oldest circle's last answer has left
FIRST_BACKOFF_SECONDS = 30.0
MAX_BACKOFF_SECONDS = 120.0
TIMEOUT_SECONDS = 15
MAX_POSITION_AGE = 60  # seconds: older positions are not worth showing
FOOT_M = 0.3048
MILITARY_FLAG = 1

# ADS-B emitter category -> category. Surface vehicles and obstacles (C…) are left out.
_CATEGORIES = {"A1": "light aircraft", "A2": "light aircraft", "A3": "airliner", "A4": "airliner", "A5": "airliner",
               "A6": "fast jet", "A7": "helicopter", "B1": "glider", "B2": "balloon", "B4": "light aircraft",
               "B6": "drone"}


def _number(value: object) -> float | None:
    return float(value) if isinstance(value, (int, float)) and not isinstance(value, bool) else None


HELICOPTER = "A7"  # the feed's emitter category for rotorcraft


def parse_aircraft(ac: object, now: float, show_military: bool = False) -> Blip | None:
    """One aircraft from the feed as a blip, or None when it is a landed aeroplane, hidden, stale or malformed."""
    if not isinstance(ac, dict):
        return None
    ident, lat, lon = ac.get("hex"), _number(ac.get("lat")), _number(ac.get("lon"))
    emitter = ac.get("category")
    if not isinstance(ident, str) or not ident or lat is None or lon is None:
        return None
    landed = ac.get("alt_baro") == "ground"
    if not (-90 <= lat <= 90 and -180 <= lon <= 180) or (landed and emitter != HELICOPTER):
        return None  # only a helicopter is kept when it has landed: it may be standing on a ship
    if isinstance(emitter, str) and emitter.startswith("C"):
        return None
    age = _number(ac.get("seen_pos")) or 0.0
    if age > MAX_POSITION_AGE:
        return None
    flags = ac.get("dbFlags")
    military = isinstance(flags, int) and bool(flags & MILITARY_FLAG)
    if military and not show_military:
        return None
    speed, course, feet = _number(ac.get("gs")), _number(ac.get("track")), _number(ac.get("alt_baro"))
    callsign = str(ac.get("flight") or "").strip()
    registration, model = str(ac.get("r") or "").strip(), str(ac.get("t") or "").strip()
    return Blip(
        id=f"plane:{ident.strip().lower()[:12]}", domain="plane",
        name=(callsign or registration or ident.upper())[:60],
        category="military" if military else _CATEGORIES.get(emitter, "aircraft"),
        lat=lat, lon=lon,
        speed_kmh=None if speed is None else round(speed * KNOT_KMH, 1),
        course=course if course is not None and 0 <= course < 360 else None,
        time=now - age,
        altitude_m=0 if landed else None if feet is None else round(feet * FOOT_M),
        note=" · ".join(part for part in (model, registration if callsign else "") if part)[:60],
        status="landed" if landed else "",
    )


def parse_response(body: object, show_military: bool = False) -> list[Blip]:
    if not isinstance(body, dict) or not isinstance(body.get("ac"), list):
        return []
    stamp = _number(body.get("now"))
    now = stamp / 1000 if stamp else time.time()
    blips = (parse_aircraft(ac, now, show_military) for ac in body["ac"])
    return [blip for blip in blips if blip is not None]


def _header_number(headers: Mapping[str, str], name: str) -> int | None:
    text = headers.get(name, "").strip()
    return int(text) if text.isascii() and text.isdigit() else None


def _weight_left(at: float) -> float:
    """The rest of the day in weighted seconds, at so many seconds into it."""
    starts = (0, *(end for end, _ in STRETCHES))
    return sum(max(end - max(at, start), 0) * weight for start, (end, weight) in zip(starts, STRETCHES, strict=False))


@dataclass(frozen=True)
class Budget:
    """Spreads the requests allowed in a UTC day (the feed's window too) over what is left of it.

    What the feed's answers say is left counts as well, so a restart does not start from a full budget.
    """

    per_day: int
    day: int = -1
    asked: int = 0
    feed_pause: float = 0.0  # the pause by the feed's own count; 0 when it did not say

    def after(self, now: float, headers: Mapping[str, str]) -> Budget:
        """The budget once one more request has been made, answered with these headers."""
        day = int(now // DAY_SECONDS)
        left = _header_number(headers, "x-ratelimit-remaining")
        reset = _header_number(headers, "x-ratelimit-reset")
        asked = self.asked + 1 if day == self.day else 1
        if left is None or reset is None:
            return Budget(self.per_day, day, asked)
        if abs(reset - (DAY_SECONDS - now % DAY_SECONDS)) <= SAME_WINDOW_SECONDS:
            return Budget(self.per_day, day, max(asked, self.per_day - left))
        return Budget(self.per_day, day, asked, min(reset, DAY_SECONDS) / max(left, 1))

    def pause(self, now: float) -> float:
        """The wait that makes what is left last until the day is over."""
        start = now % DAY_SECONDS
        share = _weight_left(start) / max(self.per_day - self.asked, 1)
        at = start
        for end, weight in STRETCHES:
            here = max(end - at, 0) * weight
            if share <= here:
                at += share / weight
                break
            share, at = share - here, max(at, end)
        return max(at - start, self.feed_pause)


def per_day_setting() -> int:
    text = os.getenv("BLIPWATCH_PLANES_PER_DAY", "").strip() or str(DEFAULT_PER_DAY)
    if not (text.isascii() and text.isdigit() and 1 <= int(text) <= 1_000_000):
        raise SystemExit("BLIPWATCH_PLANES_PER_DAY must be a number from 1 to 1000000")
    return int(text)


def fetch_circle(client: httpx.Client, lat: float, lon: float, radius_nm: int) -> httpx.Response:
    return client.get(f"{API}/{lat}/{lon}/{radius_nm}")


def _request_headers() -> dict[str, str]:
    key = os.getenv("BLIPWATCH_ADSB_KEY", "").strip()
    return {"User-Agent": os.getenv("BLIPWATCH_USER_AGENT", "flight-map/0.1"), **({"X-Api-Key": key} if key else {})}


def follow(picture: Picture, region: Region, stop: threading.Event, pause: float = PAUSE_SECONDS,
           per_day: int = DEFAULT_PER_DAY) -> None:
    """Ask circle after circle until stopped, within the day's budget. Errors slow the loop; they never end it."""
    backoff, budget = pause, Budget(per_day)
    headers = _request_headers()
    answered_at: dict[tuple[float, float], float] = {}
    with httpx.Client(headers=headers, timeout=TIMEOUT_SECONDS) as client:
        while not stop.is_set():
            for lat, lon in region.plane_circles:
                answered: Mapping[str, str] = {}
                try:
                    response = fetch_circle(client, lat, lon, region.plane_radius_nm)
                    answered = response.headers
                    body = response.raise_for_status().json()
                    picture.set_planes(parse_response(body, picture.show_military))
                    answered_at = {**answered_at, (lat, lon): time.time()}
                    if len(answered_at) == len(region.plane_circles):
                        picture.forget_planes_before(min(answered_at.values()) - MISSING_AFTER_SECONDS)
                    budget, backoff = budget.after(time.time(), answered), pause
                    delay = max(pause, budget.pause(time.time()))
                except (httpx.HTTPError, ValueError) as exc:
                    budget = budget.after(time.time(), answered)
                    backoff = min(max(backoff * 2, FIRST_BACKOFF_SECONDS), MAX_BACKOFF_SECONDS)
                    asked_to_wait = min(_header_number(answered, "retry-after") or 0, DAY_SECONDS)
                    delay = max(backoff, asked_to_wait, budget.pause(time.time()))
                    print(f"aircraft feed: {exc}; trying again in {delay:.0f} s", file=sys.stderr, flush=True)
                if stop.wait(delay):
                    return


def start(picture: Picture, region: Region) -> threading.Event:
    """Follow the aircraft feed in a background thread; set the returned event to stop it."""
    stop = threading.Event()
    threading.Thread(target=follow, args=(picture, region, stop, PAUSE_SECONDS, per_day_setting()), daemon=True, name="planes").start()
    return stop
