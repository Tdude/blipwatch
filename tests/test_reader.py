import pytest
from fastapi.testclient import TestClient

from blipwatch import live
from blipwatch.encounters import GRACE_SECONDS, Tracker
from blipwatch.flow import FlowGrid
from blipwatch.picture import Blip, Picture, Position
from blipwatch.reader import Reader, ReaderUnavailable, blip_facts, build_messages, encounter_facts
from blipwatch.rules import DEFAULTS, RuleStore
from blipwatch.store import SQLiteStore
from blipwatch.web.app import create_app


class FakeChat:
    name = "fake-model"

    def __init__(self, reply="<think>hmm</think> A ship went fast. Probably a glitch. Nothing here stands out."):
        self.reply, self.calls = reply, []

    def complete(self, messages):
        self.calls.append(messages)
        return self.reply


def ship(ident=1, speed=150.0, lat=58.9, lon=20.5, name="NOVAM", when=1000.0, category="cargo"):
    return Blip(f"ship:{ident}", "ship", name, category, lat, lon, speed, 90.0, when, status="under way")


def test_blip_facts_state_what_is_known_and_the_rule():
    grid = FlowGrid()
    for when in (0, 4000):
        grid.add("ship:9", "cargo", Position(58.9, 20.5, 20.0, 90.0, when))
    facts = blip_facts(ship(), [DEFAULTS.rules[0]], grid, now=1060.0)
    text = "\n".join(facts)
    assert "NOVAM: a cargo (ship)" in text and "reported speed 150 km/h (81 knots), which is not physically possible for a ship" in text and "last heard 1 min ago" in text
    assert "at least 15 km from the mapped coast (or on land)" in text
    assert "faster than 110 km/h" in text and "is a joke" in text
    assert "1 passages by moving ships" in text


def test_facts_admit_thin_history_and_no_rule():
    text = "\n".join(blip_facts(ship(), [], FlowGrid(), now=1000.0))
    assert "Too little history" in text and "matched no rule" in text


def test_encounter_facts_for_ongoing_and_ended():
    encounter = {"a": {"id": "ship:1", "name": "A", "category": "cargo"}, "b": {"id": "ship:2", "name": "B", "category": "cargo"},
                 "started": 0.0, "last": 900.0, "minutes": 15.0, "lat": 58.9, "lon": 20.5, "closest_m": 40, "coast_km": 15.0,
                 "likely": ""}
    live_text = "\n".join(encounter_facts(encounter, ship(1, name="A"), None, FlowGrid(), now=950.0))
    assert "for 15 minutes and are still together" in live_text and "less than a minute" not in live_text and "first guess from the two kinds: none" in live_text
    assert "B: a cargo (no longer on the map)" in live_text
    assert "ending 1970-01-01 00:15 UTC" in "\n".join(encounter_facts(encounter, None, None, FlowGrid(), now=5000.0))


def test_messages_keep_the_rules_in_the_system_part():
    system, user = build_messages(["A fact."])
    assert "Never say or suggest" in system["content"] and user["content"] == "Facts:\n- A fact."
    assert "do not contradict it" in system["content"] and "@@" not in system["content"]
    asked = build_messages(["A fact."], ask_verdict=True)[0]["content"]
    assert 'Start with one line, "Verdict: "' in asked and "@@" not in asked


def test_the_apps_own_verdicts():
    from dataclasses import replace
    from blipwatch.reader import blip_verdict, encounter_verdict
    quiet = [r for r in DEFAULTS.rules if r.id == "gone-quiet"]
    near = [Blip(f"ship:n{i}", "ship", "N", "cargo", 58.9, 20.5 + i * 0.01, 10.0, 0.0, 9990.0) for i in range(3)]
    silent = replace(ship(speed=20.0), time=4000.0)
    assert blip_verdict(ship(speed=150.0), [], 1000.0) == "glitch"
    assert blip_verdict(ship(speed=20.0), [], 1000.0) == "routine"
    assert blip_verdict(silent, quiet, 10000.0, near) == "look"
    assert blip_verdict(silent, quiet, 10000.0, near[:1]) == "unclear"
    assert blip_verdict(silent, quiet, 10000.0, []) == "routine"
    assert blip_verdict(replace(silent, status="moored"), quiet, 10000.0, near) == "routine"
    assert blip_verdict(ship(speed=20.0), [r for r in DEFAULTS.rules if r.id == "my-granny"], 1000.0) is None
    base = {"likely": "", "coast_km": 12.0, "minutes": 45.0}
    assert encounter_verdict(base) == "look" and encounter_verdict({**base, "minutes": 5.0}) == "unclear"
    assert encounter_verdict({**base, "likely": "A pilot going aboard or leaving"}) == "routine"


def test_reader_strips_thinking_caches_and_reports_missing_model():
    chat = FakeChat()
    reader = Reader(chat)
    assert reader.read("k", ["f"]) == "A ship went fast. Probably a glitch. Nothing here stands out."
    reader.read("k", ["f"])
    assert len(chat.calls) == 1 and reader.model == "fake-model"
    with pytest.raises(ReaderUnavailable):
        Reader(None).read("k", ["f"])
    with pytest.raises(ReaderUnavailable):
        Reader(FakeChat(reply="<think>only thoughts</think>")).read("k2", ["f"])


def test_explain_endpoint(tmp_path):
    picture, tracker, events = Picture(), Tracker(coast=lambda lat, lon: 10.0), SQLiteStore(tmp_path / "b.db")
    live.apply_vessels(picture, [{"mmsi": 1, "name": "FAST", "shipType": 70}, {"mmsi": 2, "name": "NEAR", "shipType": 70}])
    for mmsi, lat in ((1, 58.9), (2, 58.902)):
        live.apply_message(picture, f"vessels-v2/{mmsi}/location",
                           b'{"lat": %f, "lon": 20.5, "sog": 80.0, "cog": 10, "navStat": 0, "time": 990}' % lat)
    for now in range(0, 721, 60):
        tracker.update(picture.snapshot(990), 990)
    chat = FakeChat()
    web = TestClient(create_app(picture, RuleStore(tmp_path / "r.json"), clock=lambda: 1000.0, tracker=tracker,
                                events=events, reader=Reader(chat)))
    answer = web.post("/api/explain", json={"blip": "ship:1"}).json()
    assert answer["model"] == "fake-model" and answer["text"].startswith("A ship went fast")
    assert any("faster than 110 km/h" in fact for fact in answer["facts"])
    assert answer["verdict"] == "glitch" and "own assessment from these facts: glitch" in answer["facts"][-1]
    pair = web.post("/api/explain", json={"a": "ship:1", "b": "ship:2"}).json()
    assert any("still together" in fact for fact in pair["facts"])
    assert web.post("/api/explain", json={"blip": "ship:404"}).status_code == 404
    assert web.post("/api/explain", json={"a": "ship:1", "b": "ship:9"}).status_code == 404
    assert web.post("/api/explain", json={}).status_code == 422
    assert web.get("/api/about").json()["reader"] == "fake-model"
    off = TestClient(create_app(picture, RuleStore(tmp_path / "r.json"), clock=lambda: 1000.0))
    assert off.post("/api/explain", json={"blip": "ship:1"}).status_code == 503
    assert off.get("/api/about").json()["reader"] is None
