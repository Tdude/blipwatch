"""Paddling weather: wind, waves, water temperature and sea level for a place, judged against a
paddler's own limits.

Source: Open-Meteo (open-meteo.com), no key, free for non-commercial use, CC BY 4.0. Two requests per
lookup, one for the sea and one for the air, each for many places at once. Forecasts come from models
that are coarse near the coast: a guide for planning, not for navigation. (docs/DECISIONS.md D29.)

The verdict is worked out here, not by a language model (D18): each value against its limit.
"""

from __future__ import annotations

import threading
import time
from dataclasses import asdict, dataclass
from typing import Callable, Protocol

import httpx

MARINE_URL = "https://marine-api.open-meteo.com/v1/marine"
AIR_URL = "https://api.open-meteo.com/v1/forecast"
ATTRIBUTION = "Weather: Open-Meteo.com, CC BY 4.0"
USER_AGENT = "ship-map/0.1"
HOURS = 12  # how far ahead a lookup reaches
LATER_HOURS = 6  # "later today" in the outlook
SPOTS_TTL_SECONDS = 1800.0
POINT_TTL_SECONDS = 900.0
POINT_STEP = 0.05  # looked-up places are rounded to this, so nearby clicks share one answer
MAX_POINTS_KEPT = 400
NEAR_LIMIT = 0.8  # from this share of a limit the verdict is "careful"
COLD_MARGIN = 3.0  # water this many degrees above the minimum is still "careful"
# The region served: the app is not a weather lookup for the whole world.
LAT_RANGE, LON_RANGE = (50.0, 75.0), (-5.0, 40.0)

SEA_FIELDS = ("wave_height", "wave_period", "wave_direction", "sea_surface_temperature", "sea_level_height_msl")
AIR_FIELDS = ("wind_speed_10m", "wind_gusts_10m", "wind_direction_10m", "temperature_2m")

# Places paddlers go, on water open enough for the wave model to have an answer. (name, lat, lon)
SPOTS: tuple[tuple[str, float, float], ...] = (
    ("Stockholm archipelago, Sandhamn", 59.28, 18.95), ("Landsort", 58.72, 17.90), ("Nynäshamn", 58.88, 17.98),
    ("Norrtälje, Kapellskär", 59.72, 19.10), ("Öregrund", 60.36, 18.50), ("Gävle bay", 60.75, 17.40),
    ("Höga kusten", 62.95, 18.60), ("Umeå, Holmön", 63.75, 20.80), ("Luleå archipelago", 65.45, 22.40),
    ("Västervik", 57.75, 16.85), ("Oskarshamn", 57.27, 16.60), ("Öland, north", 57.40, 17.20),
    ("Gotland, Visby", 57.65, 18.15), ("Gotland, Fårö", 58.00, 19.35), ("Karlskrona", 56.05, 15.60),
    ("Ystad", 55.38, 13.85), ("Öresund, Helsingborg", 56.05, 12.65), ("Gothenburg archipelago", 57.65, 11.70),
    ("Bohuslän, Smögen", 58.35, 11.15), ("Koster", 58.88, 10.95),
    ("Åland, Mariehamn", 60.05, 19.95), ("Åland, Kökar", 59.90, 20.90), ("Turku archipelago, Nagu", 60.10, 21.90),
    ("Hanko", 59.78, 22.95), ("Helsinki, Suomenlinna", 60.10, 24.98), ("Porvoo archipelago", 60.20, 25.75),
    ("Kotka", 60.38, 26.95), ("Rauma", 61.13, 21.30), ("Vaasa, Kvarken", 63.20, 21.20), ("Oulu", 65.05, 25.20),
    ("Tallinn bay", 59.50, 24.75), ("Oslofjord, Drøbak", 59.65, 10.60), ("Kristiansand", 58.05, 8.05),
    ("Stavanger", 59.00, 5.50), ("Bergen, Sotra", 60.30, 4.95), ("Ålesund", 62.45, 6.00),
    ("Trondheimsfjord", 63.50, 10.40), ("Bodø, Saltstraumen", 67.25, 14.35), ("Lofoten, Henningsvær", 68.10, 14.20),
    ("Tromsø", 69.70, 18.90), ("Copenhagen", 55.70, 12.70), ("Bornholm", 55.10, 14.65),
)


class WeatherDown(RuntimeError):
    """The weather source did not give a usable answer."""


@dataclass(frozen=True)
class Hour:
    """Conditions for one hour at one place. None where the source has no value (waves close to land)."""
    time: float
    wind: float | None = None  # m/s
    gust: float | None = None  # m/s
    wind_from: float | None = None  # degrees
    wave: float | None = None  # significant wave height, m
    wave_period: float | None = None  # s
    wave_from: float | None = None  # degrees
    water: float | None = None  # sea surface temperature, °C
    sea_level: float | None = None  # m above mean sea level, tide included
    air: float | None = None  # °C


@dataclass(frozen=True)
class Limits:
    """What one paddler will go out in."""
    wind: float = 8.0  # m/s, most
    gust: float = 12.0  # m/s, most
    wave: float = 1.0  # m, most
    water: float = 3.0  # °C, least


LEVELS = ("go", "careful", "no", "unknown")


def _over(value: float | None, limit: float, what: str, unit: str) -> tuple[str, str] | None:
    if value is None:
        return None
    if value > limit:
        return "no", f"{what} {value:g} {unit}, over your limit of {limit:g}"
    if value >= limit * NEAR_LIMIT:
        return "careful", f"{what} {value:g} {unit}, close to your limit of {limit:g}"
    return None


def verdict(hour: Hour, limits: Limits) -> tuple[str, list[str]]:
    """"go", "careful" or "no" for one hour against the limits, with the reasons. "unknown" without wind."""
    if hour.wind is None:
        return "unknown", ["no wind forecast for this place"]
    found = [_over(hour.wind, limits.wind, "wind", "m/s"), _over(hour.gust, limits.gust, "gusts", "m/s"),
             _over(hour.wave, limits.wave, "waves", "m")]
    if hour.water is not None:
        if hour.water < limits.water:
            found.append(("no", f"water {hour.water:g} °C, colder than your limit of {limits.water:g}"))
        elif hour.water < limits.water + COLD_MARGIN:
            found.append(("careful", f"water {hour.water:g} °C, close to your limit of {limits.water:g}"))
    hits = [f for f in found if f is not None]
    level = "no" if any(l == "no" for l, _ in hits) else "careful" if hits else "go"
    reasons = [text for l, text in hits if l == level] if hits else []
    if hour.wave is None:
        reasons = [*reasons, "no wave forecast here (too close to land for the model)"]
    return level, reasons


def outlook(hours: list[Hour], limits: Limits) -> dict:
    """Now, and the worst hour of the next few: a place that is fine now can be a bad idea by the time you land."""
    if not hours:
        return {"level": "unknown", "reasons": ["no forecast for this place"], "now": None, "later": None}
    level, reasons = verdict(hours[0], limits)
    rank = {name: i for i, name in enumerate(("go", "unknown", "careful", "no"))}
    worst = max(hours[1:LATER_HOURS + 1], key=lambda h: rank[verdict(h, limits)[0]], default=None)
    later = None
    if worst is not None:
        later_level, later_reasons = verdict(worst, limits)
        later = {"level": later_level, "reasons": later_reasons, "time": worst.time}
    return {"level": level, "reasons": reasons, "now": asdict(hours[0]), "later": later}


class Source(Protocol):
    def hours(self, points: list[tuple[float, float]]) -> list[list[Hour]]: ...


def _number(value: object) -> float | None:
    return float(value) if isinstance(value, (int, float)) and not isinstance(value, bool) else None


def _column(block: object, field: str, i: int) -> float | None:
    values = block.get(field) if isinstance(block, dict) else None
    return _number(values[i]) if isinstance(values, list) and i < len(values) else None


def parse_place(sea: object, air: object) -> list[Hour]:
    """One place's hours from the two answers. The air answer sets the times; the sea one may be missing."""
    air_hours = air.get("hourly") if isinstance(air, dict) else None
    sea_hours = sea.get("hourly") if isinstance(sea, dict) else None
    times = air_hours.get("time") if isinstance(air_hours, dict) else None
    if not isinstance(times, list):
        return []
    sea_times = sea_hours.get("time") if isinstance(sea_hours, dict) else None
    sea_at = {t: i for i, t in enumerate(sea_times)} if isinstance(sea_times, list) else {}
    hours = []
    for i, stamp in enumerate(times):
        if _number(stamp) is None:
            continue
        j = sea_at.get(stamp)
        sea_value = (lambda field: _column(sea_hours, field, j)) if j is not None else (lambda field: None)
        hours.append(Hour(time=float(stamp), wind=_column(air_hours, "wind_speed_10m", i),
                          gust=_column(air_hours, "wind_gusts_10m", i),
                          wind_from=_column(air_hours, "wind_direction_10m", i),
                          air=_column(air_hours, "temperature_2m", i), wave=sea_value("wave_height"),
                          wave_period=sea_value("wave_period"), wave_from=sea_value("wave_direction"),
                          water=sea_value("sea_surface_temperature"), sea_level=sea_value("sea_level_height_msl")))
    return hours


class OpenMeteo:
    """Asks Open-Meteo for the next hours at a list of places, in two requests."""

    def __init__(self, http: httpx.Client | None = None) -> None:
        self._http = http or httpx.Client(timeout=20.0, headers={"User-Agent": USER_AGENT})

    def _ask(self, url: str, points: list[tuple[float, float]], fields: tuple[str, ...], extra: dict) -> list:
        params = {"latitude": ",".join(f"{lat:.3f}" for lat, _ in points),
                  "longitude": ",".join(f"{lon:.3f}" for _, lon in points), "hourly": ",".join(fields),
                  "forecast_hours": HOURS, "timeformat": "unixtime", "timezone": "UTC", **extra}
        try:
            response = self._http.get(url, params=params)
        except httpx.HTTPError as exc:
            raise WeatherDown(f"weather source unreachable ({type(exc).__name__})") from exc
        if response.status_code != 200:
            raise WeatherDown(f"weather source answered {response.status_code}")
        try:
            data = response.json()
        except ValueError as exc:
            raise WeatherDown("weather source sent something unreadable") from exc
        places = data if isinstance(data, list) else [data]  # one place comes back bare, several as a list
        if len(places) != len(points):
            raise WeatherDown("weather source answered for a different number of places")
        return places

    def hours(self, points: list[tuple[float, float]]) -> list[list[Hour]]:
        if not points:
            return []
        air = self._ask(AIR_URL, points, AIR_FIELDS, {"wind_speed_unit": "ms"})
        try:
            sea = self._ask(MARINE_URL, points, SEA_FIELDS, {})
        except WeatherDown:
            sea = [None] * len(points)  # wind alone is still worth showing
        return [parse_place(s, a) for s, a in zip(sea, air)]


def in_region(lat: float, lon: float) -> bool:
    return LAT_RANGE[0] <= lat <= LAT_RANGE[1] and LON_RANGE[0] <= lon <= LON_RANGE[1]


class Weather:
    """Keeps recent answers, so the page's visitors together cost the source a few requests an hour."""

    def __init__(self, source: Source, clock: Callable[[], float] = time.time) -> None:
        self._source, self._clock = source, clock
        self._lock = threading.Lock()
        self._spots: tuple[float, list[list[Hour]]] | None = None
        self._points: dict[tuple[float, float], tuple[float, list[Hour]]] = {}

    def spots(self) -> tuple[float, list[tuple[str, float, float, list[Hour]]]]:
        """When the spots were fetched, and each spot with its hours."""
        now = self._clock()
        with self._lock:
            kept = self._spots
        if kept is None or now - kept[0] > SPOTS_TTL_SECONDS:
            try:
                kept = (now, self._source.hours([(lat, lon) for _, lat, lon in SPOTS]))
            except WeatherDown:
                if kept is None:
                    raise  # an old answer is better than none; without one there is nothing to show
            else:
                with self._lock:
                    self._spots = kept
        return kept[0], [(name, lat, lon, hours) for (name, lat, lon), hours in zip(SPOTS, kept[1])]

    def point(self, lat: float, lon: float) -> tuple[float, float, list[Hour]]:
        """The place actually looked up (rounded) and its hours."""
        key = (round(round(lat / POINT_STEP) * POINT_STEP, 2), round(round(lon / POINT_STEP) * POINT_STEP, 2))
        now = self._clock()
        with self._lock:
            kept = self._points.get(key)
        if kept is None or now - kept[0] > POINT_TTL_SECONDS:
            kept = (now, self._source.hours([key])[0])
            with self._lock:
                if len(self._points) >= MAX_POINTS_KEPT:
                    del self._points[min(self._points, key=lambda k: self._points[k][0])]
                self._points[key] = kept
        return key[0], key[1], kept[1]
