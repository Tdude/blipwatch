"""Rules: what counts as an odd blip. Set in the browser, checked on the server, kept in one JSON file.

A rule says "a blip of this category that <does something> is odd, and here is what that probably means".
The same kinds cover a ship, a bike ("faster than 60 km/h: it is on a car") or a bag ("inside Germany:
it took the wrong flight").
"""

from __future__ import annotations

import json
import os
import threading
from pathlib import Path
from typing import Literal

from pydantic import BaseModel, ConfigDict, Field, ValidationError, model_validator

from blipwatch.picture import CATEGORIES, DOMAINS, Blip

MAX_RULES = 50
ALL = "all"


class Area(BaseModel):
    model_config = ConfigDict(frozen=True, extra="forbid")
    south: float = Field(ge=-90, le=90)
    west: float = Field(ge=-180, le=180)
    north: float = Field(ge=-90, le=90)
    east: float = Field(ge=-180, le=180)

    @model_validator(mode="after")
    def _ordered(self) -> "Area":
        if self.south >= self.north or self.west >= self.east:
            raise ValueError("area must have south < north and west < east")
        return self

    def contains(self, lat: float, lon: float) -> bool:
        return self.south <= lat <= self.north and self.west <= lon <= self.east


class Rule(BaseModel):
    model_config = ConfigDict(frozen=True, extra="forbid")
    id: str = Field(min_length=1, max_length=40, pattern=r"^[a-z0-9-]+$")
    label: str = Field(min_length=1, max_length=80)  # what a match probably means
    applies_to: str = ALL  # "all", a domain ("ship", "plane") or a category
    kind: Literal["faster_than", "silent_for", "inside", "outside", "name_contains", "meets_another"]
    value: float | None = Field(default=None, ge=0, le=100000)  # km/h or minutes
    text: str | None = Field(default=None, min_length=1, max_length=40)
    area: Area | None = None
    enabled: bool = True

    @model_validator(mode="after")
    def _complete(self) -> "Rule":
        if self.applies_to != ALL and self.applies_to not in DOMAINS and self.applies_to not in CATEGORIES:
            raise ValueError(f"unknown category: {self.applies_to}")
        needs = {"faster_than": "value", "silent_for": "value", "inside": "area", "outside": "area",
                 "name_contains": "text", "meets_another": "value"}[self.kind]
        if getattr(self, needs) is None:
            raise ValueError(f"a {self.kind} rule needs '{needs}'")
        return self

    def matches(self, blip: Blip, now: float, together: dict[str, float] | None = None) -> bool:
        """`together`: minutes each blip has spent close to another at sea (encounters.py)."""
        if not self.enabled or self.applies_to not in (ALL, blip.domain, blip.category):
            return False
        if self.kind == "meets_another":
            return together is not None and together.get(blip.id, -1.0) >= self.value
        if self.kind == "faster_than":
            return blip.speed_kmh is not None and blip.speed_kmh > self.value
        if self.kind == "silent_for":
            return now - blip.time > self.value * 60
        if self.kind == "name_contains":
            return self.text.casefold() in blip.name.casefold()
        inside = self.area.contains(blip.lat, blip.lon)
        return inside if self.kind == "inside" else not inside


class RuleSet(BaseModel):
    model_config = ConfigDict(frozen=True, extra="forbid")
    rules: tuple[Rule, ...] = Field(max_length=MAX_RULES)

    @model_validator(mode="after")
    def _unique_ids(self) -> "RuleSet":
        ids = [r.id for r in self.rules]
        if len(ids) != len(set(ids)):
            raise ValueError("rule ids must be unique")
        return self

    def flags(self, blip: Blip, now: float, together: dict[str, float] | None = None) -> list[str]:
        return [r.id for r in self.rules if r.matches(blip, now, together)]


DEFAULTS = RuleSet(rules=(
    Rule(id="too-fast", label="Faster than any ship (a glitch, or pirates)", applies_to="ship", kind="faster_than",
         value=110),
    Rule(id="gone-quiet", label="Gone quiet (a submarine, or just out of range)", applies_to="ship",
         kind="silent_for", value=60),
    Rule(id="faster-than-sound", label="Faster than sound (a UFO, or a tailwind)", applies_to="plane",
         kind="faster_than", value=1300),
    Rule(id="met-at-sea", label="Met another at sea (smugglers, or a pilot boat)", applies_to="ship",
         kind="meets_another", value=10),
    Rule(id="helicopter-visit", label="Helicopter over a ship (a rescue, or a pizza delivery)",
         applies_to="helicopter", kind="meets_another", value=2),
    Rule(id="my-granny", label="My granny (should never be out here)", kind="name_contains", text="my granny"),
))


class RuleStore:
    """The current rules, saved to a JSON file on every change. A missing or broken file means the defaults."""

    def __init__(self, path: Path) -> None:
        self._path = path
        self._lock = threading.Lock()
        self._rules = self._load()

    def _load(self) -> RuleSet:
        try:
            return RuleSet.model_validate_json(self._path.read_text(encoding="utf-8"))
        except FileNotFoundError:
            return DEFAULTS
        except (OSError, ValidationError, ValueError) as exc:
            print(f"{self._path}: unreadable rules, using the defaults ({exc})")
            return DEFAULTS

    def get(self) -> RuleSet:
        with self._lock:
            return self._rules

    def replace(self, rules: RuleSet) -> RuleSet:
        with self._lock:
            self._path.parent.mkdir(parents=True, exist_ok=True)
            temporary = self._path.with_suffix(".tmp")
            temporary.write_text(json.dumps(rules.model_dump(), indent=2), encoding="utf-8")
            os.replace(temporary, self._path)  # never leaves a half-written file
            self._rules = rules
            return rules
