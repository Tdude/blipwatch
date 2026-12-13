from fastapi.testclient import TestClient

from blipwatch import live
from blipwatch.picture import Picture
from blipwatch.rules import RuleStore
from blipwatch.web.app import create_app


def client(tmp_path, picture=None):
    picture = picture or Picture()
    return TestClient(create_app(picture, RuleStore(tmp_path / "rules.json"), clock=lambda: 1000.0)), picture


def test_blips_carry_flags_from_the_rules(tmp_path):
    web, picture = client(tmp_path)
    live.apply_vessels(picture, [{"mmsi": 1, "name": "FAST", "shipType": 70}, {"mmsi": 2, "name": "SLOW", "shipType": 80},
                                 {"mmsi": 3, "name": "GREY", "shipType": 35}, "junk"])
    for mmsi, sog in ((1, 80.0), (2, 5.0), (3, 5.0)):
        live.apply_message(picture, f"vessels-v2/{mmsi}/location",
                           b'{"lat": 60, "lon": 25, "sog": %f, "cog": 10, "time": 990}' % sog)
    rows = {b["name"]: b for b in web.get("/api/blips").json()["blips"]}
    assert set(rows) == {"FAST", "SLOW"}  # the military vessel is not in the picture
    assert rows["FAST"]["flags"] == ["too-fast"] and rows["SLOW"]["flags"] == []


def test_rules_round_trip_and_validation(tmp_path):
    web, _ = client(tmp_path)
    assert [r["id"] for r in web.get("/api/rules").json()["rules"]] == [
        "too-fast", "gone-quiet", "faster-than-sound", "met-at-sea", "helicopter-visit", "my-granny"]
    bike = {"id": "bike", "label": "On a car", "applies_to": "all", "kind": "faster_than", "value": 60}
    assert web.put("/api/rules", json={"rules": [bike]}).status_code == 200
    assert web.get("/api/rules").json()["rules"][0]["label"] == "On a car"
    assert web.put("/api/rules", json={"rules": [{**bike, "kind": "inside"}]}).status_code == 422
    assert web.put("/api/rules", json={"rules": [bike, bike]}).status_code == 422
    assert web.get("/api/rules").json()["rules"][0]["id"] == "bike"  # a rejected change leaves the rules alone


def test_seed_locations_and_bad_messages(tmp_path):
    web, picture = client(tmp_path)
    live.apply_vessels(picture, [{"mmsi": 5, "name": "A", "shipType": 60}])
    feature = {"mmsi": 5, "geometry": {"coordinates": [25.5, 60.5]},
               "properties": {"sog": 10.0, "cog": 90, "timestampExternal": 995000}}
    assert live.apply_locations(picture, {"features": [feature, {"mmsi": 6}, None]}) == 1
    live.apply_message(picture, "vessels-v2/5/location", b"not json")
    live.apply_message(picture, "vessels-v2/status", b"{}")
    (row,) = web.get("/api/blips").json()["blips"]
    assert (row["lat"], row["lon"], row["speed"], row["category"]) == (60.5, 25.5, 18.5, "passenger")


def test_pages_and_about(tmp_path):
    web, _ = client(tmp_path)
    assert "blipwatch" in web.get("/").text
    assert web.get("/static/app.js").status_code == 200
    assert len(web.get("/api/coastline").json()["lines"]) > 100
    about = web.get("/api/about").json()
    assert about["show_military"] is False and about["region"]["name"] == "Nordics"
    assert "plane" in web.get("/api/rules").json()["domains"]


def test_scripts_are_revalidated_after_an_update(tmp_path):
    from blipwatch.picture import Picture
    from blipwatch.rules import RuleStore
    from blipwatch.web.app import create_app
    from fastapi.testclient import TestClient
    web = TestClient(create_app(Picture(), RuleStore(tmp_path / "r.json")))
    assert web.get("/static/flow.js").headers["cache-control"] == "no-cache"


def test_only_named_sites_may_frame_the_page(tmp_path, monkeypatch):
    from blipwatch.picture import Picture
    from blipwatch.rules import RuleStore
    from blipwatch.web.app import create_app, framing_policy
    from fastapi.testclient import TestClient
    assert framing_policy("") == "frame-ancestors 'self'"
    assert framing_policy("https://idunworks.com http://localhost:5471") == \
        "frame-ancestors 'self' https://idunworks.com http://localhost:5471"
    assert framing_policy("http://evil.example *  https://ok.example;script-src") == "frame-ancestors 'self'"
    monkeypatch.setenv("BLIPWATCH_FRAME_ANCESTORS", "https://idunworks.com")
    web = TestClient(create_app(Picture(), RuleStore(tmp_path / "r.json")))
    policy = web.get("/?embed=1").headers["content-security-policy"]
    assert policy.endswith("frame-ancestors 'self' https://idunworks.com")
    assert policy.startswith("default-src 'self'; script-src 'self'; object-src 'none'; base-uri 'none'; ")
    for path in ("/api/about", "/static/app.js", "/api/nothing-here"):  # every answer, errors included
        answer = web.get(path)
        assert answer.headers["content-security-policy"] == policy
        assert answer.headers["x-content-type-options"] == "nosniff"


def test_link_preview_tags_only_when_the_public_address_is_set(tmp_path):
    import pytest
    from fastapi.testclient import TestClient

    from blipwatch.picture import Picture
    from blipwatch.rules import RuleStore
    from blipwatch.web.app import create_app, share_tags

    assert share_tags({}) == "" and share_tags({"BLIPWATCH_SHARE_IMAGE": "https://a.example/x.png"}) == ""
    tags = share_tags({"BLIPWATCH_PUBLIC_URL": "https://blips.example/", "BLIPWATCH_SHARE_IMAGE": "https://a.example/card.png"})
    for wanted in ('property="og:url" content="https://blips.example/"', 'property="og:image" content="https://a.example/card.png"',
                   'property="og:title" content="blipwatch"', 'name="twitter:card" content="summary_large_image"'):
        assert wanted in tags
    assert "og:image" not in share_tags({"BLIPWATCH_PUBLIC_URL": "https://blips.example/"})
    for bad in ("http://blips.example/", 'https://x.example/"><script>', "javascript:alert(1)"):
        with pytest.raises(ValueError):
            share_tags({"BLIPWATCH_PUBLIC_URL": bad})
    web = TestClient(create_app(Picture(), RuleStore(tmp_path / "r.json"), head_tags=tags))
    page = web.get("/")
    assert page.headers["content-type"].startswith("text/html") and page.headers["cache-control"] == "no-cache"
    assert tags in page.text and page.text.index("og:image") < page.text.index("</head>") and "<canvas" in page.text
    plain = TestClient(create_app(Picture(), RuleStore(tmp_path / "r2.json"))).get("/")
    assert "og:" not in plain.text
