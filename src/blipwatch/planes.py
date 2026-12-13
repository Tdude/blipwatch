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

import httpx

from blipwatch.picture import KNOT_KMH, Blip, Picture
from blipwatch.region import Region

API = "https://api.adsb.lol/v2/point"
ATTRIBUTION = "Aircraft: adsb.lol contributors, ODbL"
PAUSE_SECONDS = 6.0  # between two requests: seven circles are refreshed about every 40 s (3 s drew "429")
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


def fetch_circle(client: httpx.Client, lat: float, lon: float, radius_nm: int) -> object:
    return client.get(f"{API}/{lat}/{lon}/{radius_nm}").raise_for_status().json()


def follow(picture: Picture, region: Region, stop: threading.Event, pause: float = PAUSE_SECONDS) -> None:
    """Ask circle after circle until stopped. Errors slow the loop down; they never end it."""
    delay = pause
    headers = {"User-Agent": os.getenv("BLIPWATCH_USER_AGENT", "flight-map/0.1")}
    with httpx.Client(headers=headers, timeout=TIMEOUT_SECONDS) as client:
        while not stop.is_set():
            for lat, lon in region.plane_circles:
                try:
                    picture.set_planes(parse_response(fetch_circle(client, lat, lon, region.plane_radius_nm),
                                                      picture.show_military))
                    delay = pause
                except (httpx.HTTPError, ValueError) as exc:
                    delay = min(max(delay * 2, FIRST_BACKOFF_SECONDS), MAX_BACKOFF_SECONDS)
                    print(f"aircraft feed: {exc}; trying again in {delay:.0f} s", file=sys.stderr, flush=True)
                if stop.wait(delay):
                    return


def start(picture: Picture, region: Region) -> threading.Event:
    """Follow the aircraft feed in a background thread; set the returned event to stop it."""
    stop = threading.Event()
    threading.Thread(target=follow, args=(picture, region, stop), daemon=True, name="planes").start()
    return stop
