import pytest
from pydantic import ValidationError

from blipwatch.picture import Blip
from blipwatch.rules import DEFAULTS, Rule, RuleSet, RuleStore


def blip(**changes):
    base = dict(id="ship:1", domain="ship", name="NOVAM", category="tanker", lat=60.0, lon=25.0,
                speed_kmh=20.0, course=90.0, time=1000.0)
    return Blip(**{**base, **changes})


def rule(**fields):
    return Rule(**{"id": "r", "label": "odd", **fields})


def test_faster_than():
    r = rule(kind="faster_than", value=60)
    assert r.matches(blip(speed_kmh=61), 1000) and not r.matches(blip(speed_kmh=60), 1000)
    assert not r.matches(blip(speed_kmh=None), 1000)


def test_silent_for_minutes():
    r = rule(kind="silent_for", value=10)
    assert r.matches(blip(time=0), 601) and not r.matches(blip(time=0), 600)


def test_inside_and_outside_area():
    area = {"south": 59, "west": 24, "north": 61, "east": 26}
    assert rule(kind="inside", area=area).matches(blip(), 0)
    assert not rule(kind="outside", area=area).matches(blip(), 0)
    assert rule(kind="outside", area=area).matches(blip(lat=62.0), 0)


def test_name_contains_ignores_case():
    assert rule(kind="name_contains", text="nova").matches(blip(), 0)
    assert not rule(kind="name_contains", text="granny").matches(blip(), 0)


def test_a_rule_can_apply_to_a_whole_domain():
    assert rule(kind="faster_than", value=1, applies_to="ship").matches(blip(), 0)
    assert not rule(kind="faster_than", value=1, applies_to="plane").matches(blip(), 0)


def test_category_and_enabled_limit_a_rule():
    assert not rule(kind="faster_than", value=1, applies_to="cargo").matches(blip(), 0)
    assert rule(kind="faster_than", value=1, applies_to="tanker").matches(blip(), 0)
    assert not rule(kind="faster_than", value=1, enabled=False).matches(blip(), 0)


@pytest.mark.parametrize("fields", [
    {"kind": "faster_than"},  # no value
    {"kind": "inside"},  # no area
    {"kind": "name_contains"},  # no text
    {"kind": "faster_than", "value": -1},
    {"kind": "faster_than", "value": 5, "applies_to": "spaceship"},
    {"kind": "inside", "area": {"south": 61, "west": 24, "north": 59, "east": 26}},
    {"kind": "teleports", "value": 1},
    {"kind": "faster_than", "value": 5, "id": "Not A Slug"},
    {"kind": "faster_than", "value": 5, "surprise": True},
])
def test_invalid_rules_are_rejected(fields):
    with pytest.raises(ValidationError):
        rule(**fields)


def test_rule_ids_must_be_unique():
    with pytest.raises(ValidationError):
        RuleSet(rules=(rule(kind="faster_than", value=1), rule(kind="silent_for", value=1)))


def test_granny_never_matches_by_default():
    assert DEFAULTS.flags(blip(), 1000) == []
    assert DEFAULTS.flags(blip(name="MY GRANNY"), 1000) == ["my-granny"]


def test_store_saves_and_reloads(tmp_path):
    path = tmp_path / "sub" / "rules.json"
    store = RuleStore(path)
    assert store.get() == DEFAULTS
    mine = RuleSet(rules=(rule(kind="faster_than", value=60),))
    store.replace(mine)
    assert RuleStore(path).get() == mine


def test_store_falls_back_to_defaults_on_a_broken_file(tmp_path):
    path = tmp_path / "rules.json"
    path.write_text("{not json")
    assert RuleStore(path).get() == DEFAULTS
