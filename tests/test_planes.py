import threading

import httpx

from blipwatch import planes
from blipwatch.picture import PLANE_MAX_AGE_SECONDS, Picture
from blipwatch.region import NORDICS, Region
from blipwatch.rules import DEFAULTS

AC = {"hex": "4AC9E1", "flight": "SAS4040 ", "r": "LN-SAE", "t": "A20N", "category": "A3", "lat": 59.6, "lon": 17.9,
      "alt_baro": 9000, "gs": 271.1, "track": 190.3, "seen_pos": 2.0}


def test_parse_aircraft_units_and_names():
    blip = planes.parse_aircraft(AC, now=1000.0)
    assert (blip.id, blip.domain, blip.name, blip.category) == ("plane:4ac9e1", "plane", "SAS4040", "airliner")
    assert (blip.speed_kmh, blip.course, blip.altitude_m, blip.time) == (502.1, 190.3, 2743, 998.0)
    assert blip.note == "A20N · LN-SAE"
    assert blip.as_dict()["altitude"] == 2743


def test_parse_aircraft_falls_back_to_registration_then_hex():
    assert planes.parse_aircraft({**AC, "flight": "  "}, 0).name == "LN-SAE"
    assert planes.parse_aircraft({**AC, "flight": None, "r": None}, 0).name == "4AC9E1"
    assert planes.parse_aircraft({**AC, "category": None}, 0).category == "aircraft"
    assert planes.parse_aircraft({**AC, "category": "A7"}, 0).category == "helicopter"


def test_left_out_on_the_ground_stale_surface_or_malformed():
    for change in ({"alt_baro": "ground"}, {"seen_pos": 61}, {"category": "C2"}, {"lat": None}, {"lat": 95},
                   {"hex": ""}, {"hex": 7}):
        assert planes.parse_aircraft({**AC, **change}, 0) is None
    assert planes.parse_aircraft("junk", 0) is None


def test_military_follows_the_admin_switch():
    assert planes.parse_aircraft({**AC, "dbFlags": 1}, 0) is None
    assert planes.parse_aircraft({**AC, "dbFlags": 9}, 0, show_military=True).category == "military"
    assert planes.parse_aircraft({**AC, "dbFlags": 8}, 0).category == "airliner"


def test_parse_response_uses_the_feed_clock_and_tolerates_junk():
    (blip,) = planes.parse_response({"now": 2000000, "ac": [AC, {"hex": "x"}, None]})
    assert blip.time == 1998.0
    assert planes.parse_response({"ac": "no"}) == [] and planes.parse_response(None) == []


def test_picture_keeps_the_newest_plane_and_forgets_old_ones():
    picture = Picture()
    new, old = planes.parse_aircraft(AC, 1000.0), planes.parse_aircraft({**AC, "lat": 50.0}, 900.0)
    picture.set_planes([new])
    picture.set_planes([old])
    assert [b.lat for b in picture.snapshot(1000)] == [59.6]
    assert picture.snapshot(1000 + PLANE_MAX_AGE_SECONDS + 5) == []


def test_default_rules_tell_ships_from_planes():
    plane = planes.parse_aircraft(AC, 1000.0)
    assert DEFAULTS.flags(plane, 1000.0) == []  # 502 km/h is too fast for a ship, normal for a plane
    fast = planes.parse_aircraft({**AC, "gs": 800}, 1000.0)
    assert DEFAULTS.flags(fast, 1000.0) == ["faster-than-sound"]


def test_follow_survives_errors_and_stops(monkeypatch):
    picture, stop, calls = Picture(), threading.Event(), []

    def fake_fetch(client, lat, lon, radius):
        calls.append((lat, lon))
        if len(calls) == 1:
            raise httpx.ConnectError("down")
        stop.set()
        return httpx.Response(200, json={"now": 1000000, "ac": [AC]}, request=httpx.Request("GET", "https://feed.test"))

    monkeypatch.setattr(planes, "fetch_circle", fake_fetch)
    region = Region("test", 0, 0, 1, plane_circles=((1.0, 2.0), (3.0, 4.0)))
    monkeypatch.setattr(stop, "wait", lambda timeout=None: stop.is_set())  # do not really wait between requests
    planes.follow(picture, region, stop, pause=0.0)
    assert calls == [(1.0, 2.0), (3.0, 4.0)]
    assert [b.name for b in picture.snapshot(1000)] == ["SAS4040"]


def test_a_refusal_is_waited_out_and_the_key_is_sent(monkeypatch):
    stop, waits = threading.Event(), []
    refusal = httpx.Response(429, headers={"Retry-After": "90000"}, request=httpx.Request("GET", "https://feed.test"))
    monkeypatch.setenv("BLIPWATCH_ADSB_KEY", "made-up")
    sent = []
    monkeypatch.setattr(planes, "fetch_circle", lambda client, *_: sent.append(client.headers["x-api-key"]) or refusal)
    monkeypatch.setattr(stop, "wait", lambda timeout=None: waits.append(timeout) or True)
    planes.follow(Picture(), NORDICS, stop)
    assert waits == [planes.DAY_SECONDS] and sent == ["made-up"]


def test_a_day_never_costs_more_than_the_budget():
    for per_day in (1, 500, 1000):
        now, asked, budget = 0.0, 0, planes.Budget(per_day)
        while now < planes.DAY_SECONDS:
            asked, budget = asked + 1, budget.after(now, {})
            now += max(planes.PAUSE_SECONDS, budget.pause(now))
        assert per_day * 0.9 <= asked <= per_day


def test_the_feeds_own_count_is_believed():
    noon = planes.DAY_SECONDS / 2
    said = {"x-ratelimit-remaining": "10", "x-ratelimit-reset": str(planes.DAY_SECONDS // 2)}
    assert planes.Budget(500).after(noon, said).asked == 490
    shorter = {"x-ratelimit-remaining": "0", "x-ratelimit-reset": "600"}
    assert planes.Budget(500).after(noon, shorter).pause(noon) == 600
    spent = {"x-ratelimit-remaining": "0", "x-ratelimit-reset": str(planes.DAY_SECONDS // 2)}
    assert planes.Budget(500).after(noon, spent).pause(noon) == noon + 1


def test_aircraft_stay_until_newer_answers_leave_them_out():
    picture = Picture()
    picture.set_planes([planes.parse_aircraft(AC, 1000.0)])
    assert len(picture.snapshot(1000 + 20 * 3600)) == 1
    picture.forget_planes_before(2000)
    assert picture.snapshot(2000) == []


def test_nordic_circles_fit_the_feed_limit():
    assert NORDICS.plane_radius_nm <= 250 and len(NORDICS.plane_circles) >= 5
