"""The region the app watches. Today one is built in; making this a setting is the step towards "any region"
(docs/IDEAS.md, idea 4). The picture, the rules and the flow grid do not depend on it."""

from __future__ import annotations

from dataclasses import dataclass

NAUTICAL_MILE_KM = 1.852


@dataclass(frozen=True)
class Region:
    name: str
    home_lon: float
    home_lat: float
    home_span: float  # degrees of longitude across the screen at the start
    plane_circles: tuple[tuple[float, float], ...]  # centres (lat, lon) of the circles asked from the aircraft feed
    plane_radius_nm: int = 250  # the feed's maximum


NORDICS = Region(
    name="Nordics",
    home_lon=18.0, home_lat=62.5, home_span=34.0,
    plane_circles=((56.5, 11.5), (59.5, 18.5), (60.5, 8.0), (61.5, 26.5), (65.0, 14.0), (66.5, 25.0), (69.5, 20.0)),
)
