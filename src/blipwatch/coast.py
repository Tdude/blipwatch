"""Distance from a point to the nearest coast, from the packaged coastline. Used to tell open water from a port.

The coastline is 1:10 million: small islands are missing and shores are simplified, so treat the result as
"roughly this far", good to a kilometre or two.
"""

from __future__ import annotations

import json
import math
from functools import lru_cache

from blipwatch import shared

BUCKET_DEGREES = 0.25
FAR_KM = 15.0  # returned when no coast lies within the neighbouring buckets (at least this far away)
KM_PER_DEGREE = 111.2

Segment = tuple[float, float, float, float]  # lon1, lat1, lon2, lat2


def _bucket(lat: float, lon: float) -> tuple[int, int]:
    return math.floor(lat / BUCKET_DEGREES), math.floor(lon / BUCKET_DEGREES)


def index_segments(lines: list[list[list[float]]]) -> dict[tuple[int, int], list[Segment]]:
    """Every coastline segment, filed under each bucket its bounding box touches."""
    buckets: dict[tuple[int, int], list[Segment]] = {}
    for line in lines:
        for (lon1, lat1), (lon2, lat2) in zip(line, line[1:]):
            (i1, j1), (i2, j2) = _bucket(min(lat1, lat2), min(lon1, lon2)), _bucket(max(lat1, lat2), max(lon1, lon2))
            for i in range(i1, i2 + 1):
                for j in range(j1, j2 + 1):
                    buckets.setdefault((i, j), []).append((lon1, lat1, lon2, lat2))
    return buckets


def segment_distance_km(lat: float, lon: float, segment: Segment) -> float:
    """Distance to a short segment, on a flat map scaled for this latitude (fine at these sizes)."""
    kx = KM_PER_DEGREE * math.cos(math.radians(lat))
    ax, ay = (segment[0] - lon) * kx, (segment[1] - lat) * KM_PER_DEGREE
    bx, by = (segment[2] - lon) * kx, (segment[3] - lat) * KM_PER_DEGREE
    dx, dy = bx - ax, by - ay
    length = dx * dx + dy * dy
    t = 0.0 if length == 0 else max(0.0, min(1.0, -(ax * dx + ay * dy) / length))
    return math.hypot(ax + t * dx, ay + t * dy)


def distance_km(lat: float, lon: float, buckets: dict[tuple[int, int], list[Segment]]) -> float:
    i, j = _bucket(lat, lon)
    near = [s for di in (-1, 0, 1) for dj in (-1, 0, 1) for s in buckets.get((i + di, j + dj), ())]
    return min((segment_distance_km(lat, lon, s) for s in near), default=FAR_KM)


@lru_cache(maxsize=1)
def _packaged() -> dict[tuple[int, int], list[Segment]]:
    text = shared.coastline_text()
    return index_segments(json.loads(text)["lines"])


def coast_km(lat: float, lon: float) -> float:
    """Kilometres to the nearest packaged coastline, capped at FAR_KM."""
    return min(distance_km(lat, lon, _packaged()), FAR_KM)
