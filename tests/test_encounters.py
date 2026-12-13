from fastapi.testclient import TestClient

from blipwatch import coast
from blipwatch.encounters import GRACE_SECONDS, Tracker, close_pairs, likely_reason, meters_between
from blipwatch.picture import Blip, Picture
from blipwatch.rules import DEFAULTS, RuleStore
from blipwatch.store import SQLiteStore
from blipwatch.web.app import create_app


def ship(ident, lat=60.0, lon=25.0, category="cargo", when=0.0):
    return Blip(f"ship:{ident}", "ship", f"S{ident}", category, lat, lon, 1.0, 0.0, when)


def heli(lat=60.0, lon=25.0, altitude=50.0, when=0.0):
    return Blip("plane:h1", "plane", "HELI", "helicopter", lat, lon, 10.0, 0.0, when, altitude_m=altitude)


AT_SEA = lambda lat, lon: 10.0  # noqa: E731
IN_PORT = lambda lat, lon: 0.5  # noqa: E731


def test_coast_distance():
    buckets = coast.index_segments([[[25.0, 60.0], [25.1, 60.0]]])  # a short east-west shore
    assert round(coast.distance_km(60.01, 25.05, buckets), 1) == 1.1
    assert round(coast.distance_km(60.0, 25.2, buckets), 1) == 5.6  # beyond the end of the segment
    assert coast.distance_km(65.0, 5.0, buckets) == coast.FAR_KM
    assert coast.coast_km(60.17, 24.95) < 3  # Helsinki harbour
    assert coast.coast_km(58.9, 20.5) == coast.FAR_KM  # middle of the northern Baltic


def test_close_pairs_need_a_ship_and_500_metres():
    a, near, far = ship(1), ship(2, lat=60.003), ship(3, lat=60.006)  # 334 m and 667 m north
    assert round(meters_between(a, near)) == 334
    assert [(x.id, y.id) for x, y, _ in close_pairs([a, near, far])] == [("ship:1", "ship:2"), ("ship:2", "ship:3")]
    assert close_pairs([heli(), heli(lat=60.001)]) == []  # two aircraft are not an encounter


def test_an_encounter_grows_then_is_kept_when_it_ends():
    tracker = Tracker(coast=AT_SEA)
    for now in range(0, 721, 60):  # twelve minutes side by side
        assert tracker.update([ship(1, when=now), ship(2, lat=60.002, when=now)], now) == []
    (ongoing,) = tracker.ongoing()
    assert ongoing.minutes == 12 and round(ongoing.closest_m) == 222 and ongoing.coast_km == 10.0
    assert tracker.minutes_together() == {"ship:1": 12.0, "ship:2": 12.0}
    apart = [ship(1, when=900), ship(2, lat=60.5, when=900)]
    assert tracker.update(apart, 720 + GRACE_SECONDS) == []  # still within the grace period
    (ended,) = tracker.update(apart, 720 + GRACE_SECONDS + 1)
    assert ended.minutes == 12 and tracker.ongoing() == []


def test_short_meetings_and_meetings_in_port_are_not_kept():
    tracker = Tracker(coast=AT_SEA)
    tracker.update([ship(1), ship(2, lat=60.002)], 0)
    tracker.update([ship(1, when=300), ship(2, lat=60.002, when=300)], 300)
    assert tracker.update([], 300 + GRACE_SECONDS + 1) == []  # five minutes: too short
    harbour = Tracker(coast=IN_PORT)
    for now in (0, 600, 1200):
        harbour.update([ship(1, when=now), ship(2, lat=60.002, when=now)], now)
    assert harbour.ongoing() == [] and harbour.minutes_together() == {}


def test_stale_ships_and_high_aircraft_do_not_count():
    tracker = Tracker(coast=AT_SEA)
    tracker.update([ship(1, when=0), ship(2, lat=60.002, when=0)], 1000)  # positions 1000 s old
    tracker.update([ship(1, when=1000), heli(altitude=3000, when=1000)], 1000)
    assert tracker.ongoing() == []
    tracker.update([ship(1, when=1000), heli(altitude=40, when=1000)], 1000)
    assert [e.likely for e in tracker.ongoing()] == ["A helicopter visit: crew change, pilot transfer or a rescue exercise"]


def test_moored_ships_and_service_craft_at_their_base_do_not_count():
    from dataclasses import replace
    moored = replace(ship(2, lat=60.002), status="moored")
    tracker = Tracker(coast=AT_SEA)
    tracker.update([ship(1), moored], 0)
    assert tracker.ongoing() == []
    assert close_pairs([ship(1, category="pilot"), ship(2, lat=60.001, category="tug")]) == []
    assert len(close_pairs([ship(1, category="pilot"), ship(2, lat=60.001, category="cargo")])) == 1


def test_likely_reason_by_kinds():
    assert likely_reason(ship(1, category="pilot"), ship(2)) == "A pilot going aboard or leaving"
    assert likely_reason(ship(1, category="tanker"), ship(2, category="tanker")).startswith("Refuelling")
    assert likely_reason(ship(1), ship(2, category="passenger")) == ""  # nothing dull comes to mind


def test_rule_store_and_page(tmp_path):
    tracker, events = Tracker(coast=AT_SEA), SQLiteStore(tmp_path / "db" / "b.db")
    picture = Picture()
    for now in range(0, 661, 60):
        tracker.update([ship(1, when=now), ship(2, lat=60.002, when=now)], now)
    assert DEFAULTS.flags(ship(1, when=660), 660, tracker.minutes_together()) == ["met-at-sea"]
    assert DEFAULTS.flags(ship(3, when=660), 660, tracker.minutes_together()) == []
    assert DEFAULTS.flags(ship(1, when=660), 660) == []  # without encounter data the rule cannot match
    for ended in tracker.update([], 660 + GRACE_SECONDS + 1):
        events.add(ended)
    web = TestClient(create_app(picture, RuleStore(tmp_path / "r.json"), tracker=tracker, events=events))
    data = web.get("/api/encounters").json()
    assert data["ongoing"] == [] and [e["minutes"] for e in data["recent"]] == [11.0]
    assert data["recent"][0]["a"]["name"] == "S1" and data["recent"][0]["coast_km"] == 10.0
    events.close()
    assert [e["b"]["id"] for e in SQLiteStore(tmp_path / "db" / "b.db").recent()] == ["ship:2"]  # survives a restart


def test_a_helicopter_visit_is_tracked_flagged_and_explained():
    from blipwatch.encounters import nearest_helicopter
    from blipwatch.planes import parse_aircraft
    from blipwatch.reader import encounter_verdict
    tracker = Tracker(coast=AT_SEA)
    for now in range(0, 241, 40):  # four minutes: hovering, then standing on the deck
        tracker.update([ship(1, when=now), heli(lat=60.001, altitude=30 if now < 120 else 0, when=now)], now)
    (visit,) = tracker.ongoing()
    assert visit.minutes == 4 and visit.likely.startswith("A helicopter visit")
    assert encounter_verdict(visit.as_dict()) == "routine"
    together = tracker.minutes_together()
    assert DEFAULTS.flags(heli(when=240), 240, together) == ["helicopter-visit"]
    assert "helicopter-visit" not in DEFAULTS.flags(ship(1, when=240), 240, together)
    near = nearest_helicopter([ship(1, when=240), ship(2, lat=61.0, when=240), heli(lat=60.001, when=240)], 240)
    assert near["ship"]["name"] == "S1" and near["km"] == 0.1 and near["helicopters"] == 1
    assert nearest_helicopter([ship(1, when=240)], 240) is None
    landed = {"hex": "abc123", "lat": 60.0, "lon": 25.0, "alt_baro": "ground", "category": "A7", "seen_pos": 1}
    blip = parse_aircraft(landed, 1000.0)
    assert blip.altitude_m == 0 and blip.status == "landed" and blip.category == "helicopter"
    assert parse_aircraft({**landed, "category": "A3"}, 1000.0) is None  # a landed airliner is still left out
