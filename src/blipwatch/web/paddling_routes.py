"""Paddling weather for the page: the preset spots, and one place picked on the map."""

from __future__ import annotations

from typing import Annotated, Callable

from fastapi import FastAPI, HTTPException, Query, Request

from blipwatch.accounts import Throttle
from blipwatch.weather import ATTRIBUTION, Limits, Weather, WeatherDown, in_region, outlook

LOOKUPS_PER_MINUTE = 20  # per visitor: each new place costs the weather source two requests

Wind = Annotated[float, Query(ge=0, le=40)]
Wave = Annotated[float, Query(ge=0, le=10)]
Water = Annotated[float, Query(ge=-2, le=30)]


def add_paddling_routes(app: FastAPI, weather: Weather | None, client_of: Callable[[Request], str],
                        clock: Callable[[], float], allowed: Callable[[Request], bool] = lambda request: True) -> None:
    """`allowed` says whether this visitor may see the weather: everyone, or only people who are signed in."""
    lookups = Throttle(LOOKUPS_PER_MINUTE, 60.0)

    def source(request: Request) -> Weather:
        if weather is None:
            raise HTTPException(503, "Paddling weather is switched off on this installation.")
        if not allowed(request):
            raise HTTPException(401, "Sign in to see the paddling weather.")
        return weather

    def judged(name: str, lat: float, lon: float, hours: list, limits: Limits) -> dict:
        return {"name": name, "lat": lat, "lon": lon, **outlook(hours, limits)}

    @app.get("/api/paddling")
    def spots(request: Request, wind: Wind = Limits.wind, gust: Wind = Limits.gust, wave: Wave = Limits.wave,
              water: Water = Limits.water) -> dict:
        limits = Limits(wind, gust, wave, water)
        try:
            fetched, places = source(request).spots()
        except WeatherDown as exc:
            raise HTTPException(503, f"No weather right now: {exc}.") from exc
        return {"fetched": fetched, "attribution": ATTRIBUTION,
                "spots": [judged(name, lat, lon, hours, limits) for name, lat, lon, hours in places]}

    @app.get("/api/paddling/point")
    def point(request: Request, lat: Annotated[float, Query(ge=-90, le=90)],
              lon: Annotated[float, Query(ge=-180, le=180)], wind: Wind = Limits.wind, gust: Wind = Limits.gust,
              wave: Wave = Limits.wave, water: Water = Limits.water) -> dict:
        if not in_region(lat, lon):
            raise HTTPException(422, "That place is outside the area this map covers.")
        weather_for_them = source(request)
        who, now = client_of(request), clock()
        if lookups.full(who, now):
            raise HTTPException(429, "Too many places at once. Try again in a minute.")
        lookups.add(who, now)
        try:
            at_lat, at_lon, hours = weather_for_them.point(lat, lon)
        except WeatherDown as exc:
            raise HTTPException(503, f"No weather right now: {exc}.") from exc
        return {**judged("", at_lat, at_lon, hours, Limits(wind, gust, wave, water)), "attribution": ATTRIBUTION}
