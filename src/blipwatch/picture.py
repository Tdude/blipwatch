"""The live picture: the latest known position of every blip, kept in memory.

A blip is anything that reports a position (ships today, aircraft next). Each has a category, and rules
(rules.py) are written against categories, so the same picture works for a bike or a bag later.

Military vessels (AIS ship type 35) are dropped here unless the admin switch is on (docs/DECISIONS.md D7,
D10): their positions are not stored, shown or scored. A vessel is shown only once its type is known.
"""

from __future__ import annotations

import threading
from dataclasses import dataclass

KNOT_KMH = 1.852
MAX_AGE_SECONDS = 3 * 3600  # a ship silent for longer than this leaves the picture
PLANE_MAX_AGE_SECONDS = 24 * 3600  # aircraft stay until their feed stops showing them; when it is silent, this long
FORGET_SECONDS = 24 * 3600  # a ship neither seen nor heard of for this long is forgotten altogether
MILITARY_SHIP_TYPE = 35
SPEED_NOT_AVAILABLE = 102.2  # knots: AIS sends 102.3 for "not available" and 102.2 for "that or more"
COURSE_NOT_AVAILABLE = 360.0

# AIS ship type -> category. Tens digit decides unless the exact type is listed.
_EXACT = {30: "fishing", 31: "tug", 32: "tug", 33: "work boat", 34: "work boat", 35: "military", 36: "sailing",
          37: "pleasure", 50: "pilot", 51: "rescue", 52: "tug", 53: "work boat", 54: "work boat",
          55: "police", 58: "rescue"}
_TENS = {4: "fast ferry", 6: "passenger", 7: "cargo", 8: "tanker"}
SHIP_CATEGORIES = ("cargo", "tanker", "passenger", "fast ferry", "tug", "pilot", "rescue", "police", "work boat",
                   "fishing", "sailing", "pleasure", "other")
PLANE_CATEGORIES = ("airliner", "light aircraft", "helicopter", "fast jet", "glider", "balloon", "drone", "aircraft")
DOMAINS = ("ship", "plane")
CATEGORIES = (*SHIP_CATEGORIES, *PLANE_CATEGORIES, "military")


def ship_category(ship_type: int | None) -> str:
    if ship_type is None:
        return "other"
    return _EXACT.get(ship_type) or _TENS.get(ship_type // 10, "other")


@dataclass(frozen=True)
class Blip:
    id: str  # "ship:230151360"
    domain: str  # "ship" (later "plane")
    name: str
    category: str
    lat: float
    lon: float
    speed_kmh: float | None
    course: float | None
    time: float  # epoch seconds of the last position
    altitude_m: float | None = None
    note: str = ""  # e.g. aircraft type and registration
    status: str = ""  # ships: "moored", "anchored" or "under way", as the crew has set it
    destination: str = ""  # ships: free text typed by the crew

    def as_dict(self) -> dict:
        return {"id": self.id, "domain": self.domain, "name": self.name, "category": self.category,
                "lat": self.lat, "lon": self.lon, "speed": self.speed_kmh, "course": self.course, "time": self.time,
                "altitude": self.altitude_m, "note": self.note, "status": self.status,
                "destination": self.destination}


@dataclass(frozen=True)
class Position:
    lat: float
    lon: float
    speed_kmh: float | None
    course: float | None
    time: float
    status: str = ""


_NAV_STATUS = {1: "anchored", 5: "moored"}  # AIS navigational status; everything else is some form of under way


def ship_position(data: dict) -> Position | None:
    """A position from an AIS location payload (`lat, lon, sog, cog, time`), or None when unusable."""
    lat, lon, when = data.get("lat"), data.get("lon"), data.get("time")
    numbers = all(isinstance(v, (int, float)) and not isinstance(v, bool) for v in (lat, lon, when))
    if not numbers or not (-90 <= lat <= 90 and -180 <= lon <= 180):
        return None
    sog, cog = data.get("sog"), data.get("cog")
    speed = round(sog * KNOT_KMH, 1) if isinstance(sog, (int, float)) and 0 <= sog < SPEED_NOT_AVAILABLE else None
    course = float(cog) if isinstance(cog, (int, float)) and 0 <= cog < COURSE_NOT_AVAILABLE else None
    nav = data.get("navStat")
    status = _NAV_STATUS.get(nav, "under way") if isinstance(nav, int) and 0 <= nav <= 14 else ""
    return Position(float(lat), float(lon), speed, course, float(when), status)


class Picture:
    """Thread-safe store: the feed thread writes, web requests read snapshots."""

    def __init__(self, show_military: bool = False) -> None:
        self.show_military = show_military
        self._lock = threading.Lock()
        self._positions: dict[int, Position] = {}
        self._info: dict[int, tuple[str, int | None]] = {}  # mmsi -> (name, ship type)
        self._blocked: set[int] = set()
        self._destinations: dict[int, str] = {}
        self._unseen_since: dict[int, float] = {}  # known by name or hidden, with no position: since when
        self._planes: dict[str, Blip] = {}

    def set_ship_info(self, mmsi: int, name: object, ship_type: object, destination: object = None) -> None:
        kind = ship_type if isinstance(ship_type, int) and not isinstance(ship_type, bool) else None
        with self._lock:
            self._unseen_since.pop(mmsi, None)  # heard of just now: the wait before it is forgotten starts again
            if kind == MILITARY_SHIP_TYPE and not self.show_military:
                self._blocked.add(mmsi)
                self._positions.pop(mmsi, None)
                self._info.pop(mmsi, None)
                self._destinations.pop(mmsi, None)
                return
            if isinstance(destination, str):
                self._destinations[mmsi] = destination.strip()[:40]
            self._blocked.discard(mmsi)
            self._info[mmsi] = (str(name or "").strip()[:60], kind)

    def set_show_military(self, on: bool) -> None:
        """The admin switch, while running. Off forgets every military blip at once; on lets them in as they report."""
        with self._lock:
            self.show_military = on
            if on:
                self._blocked.clear()
                return
            hidden = [m for m, (_, kind) in self._info.items() if kind == MILITARY_SHIP_TYPE]
            for mmsi in hidden:
                self._info.pop(mmsi, None)
                self._positions.pop(mmsi, None)
                self._destinations.pop(mmsi, None)
                self._blocked.add(mmsi)
            self._planes = {k: p for k, p in self._planes.items() if p.category != "military"}

    def set_ship_position(self, mmsi: int, position: Position) -> None:
        with self._lock:
            if mmsi in self._blocked:
                return
            known = self._positions.get(mmsi)
            if known is None or position.time >= known.time:
                self._positions[mmsi] = position

    def category_of_ship(self, mmsi: int) -> str | None:
        """The category of a vessel that may be shown, or None while its type is unknown or it is hidden."""
        with self._lock:
            info = self._info.get(mmsi)
        return ship_category(info[1]) if info else None

    def set_planes(self, planes: list[Blip]) -> None:
        """Aircraft arrive complete (planes.py), so each one simply replaces what was known about it."""
        with self._lock:
            for plane in planes:
                known = self._planes.get(plane.id)
                if known is None or plane.time >= known.time:
                    self._planes[plane.id] = plane

    def forget_planes_before(self, when: float) -> None:
        """Drop aircraft last seen before when: the feed has been asked everywhere since and no longer shows them.

        While it does not answer nothing is dropped, so the last known aircraft stay on the map (D68).
        """
        with self._lock:
            self._planes = {k: p for k, p in self._planes.items() if p.time >= when}

    def _forget_unheard(self, now: float) -> None:
        """Drop what is known of a ship with no position that has not been heard of for FORGET_SECONDS (D63).

        Without it every ship ever heard stays in memory for as long as the program runs. The lock must be held.
        """
        gone = []
        for mmsi in [*self._info, *self._blocked]:
            if mmsi in self._positions:
                self._unseen_since.pop(mmsi, None)
            elif now - self._unseen_since.setdefault(mmsi, now) > FORGET_SECONDS:
                gone.append(mmsi)
        for mmsi in gone:
            self._info.pop(mmsi, None)
            self._destinations.pop(mmsi, None)
            self._blocked.discard(mmsi)
            del self._unseen_since[mmsi]

    def snapshot(self, now: float) -> list[Blip]:
        """Ships with a known type and a fresh position, and the last known aircraft; older ones are forgotten."""
        with self._lock:
            self._planes = {k: p for k, p in self._planes.items() if now - p.time <= PLANE_MAX_AGE_SECONDS}
            planes = list(self._planes.values())
            stale = [m for m, p in self._positions.items() if now - p.time > MAX_AGE_SECONDS]
            for mmsi in stale:
                del self._positions[mmsi]
            self._forget_unheard(now)
            pairs = [(m, p, self._info[m]) for m, p in self._positions.items() if m in self._info]
            wanted = {m: self._destinations.get(m, "") for m, _, _ in pairs}
        ships = [Blip(f"ship:{m}", "ship", name or f"MMSI {m}", ship_category(kind), p.lat, p.lon,
                      p.speed_kmh, p.course, p.time, status=p.status, destination=wanted[m])
                 for m, p, (name, kind) in pairs]
        return ships + planes
