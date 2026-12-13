import pytest
from fastapi.testclient import TestClient

from blipwatch import live
from blipwatch.destinations import read, summary
from blipwatch.picture import Blip, Picture
from blipwatch.rules import RuleStore
from blipwatch.web.app import create_app


@pytest.mark.parametrize("text, country, kind", [
    ("DEHAM", "DE", "place"), ("RU LED", "RU", "place"), ("ru.led", "RU", "place"), ("HAMBURG", "DE", "place"),
    ("FI HEL>DE TRV", "DE", "place"), ("NO MON>FI PRV", "FI", "place"), ("FIHEL<>FIMHQ<>SESTO", "SE", "place"),
    ("FI SKV > LT KLJ", "LT", "place"), ("UST-LUGA", "RU", "place"), ("ST PETERSBURG", "RU", "place"),
    ("RU LED FOR ORDER", "RU", "place"), ("TALLINN OPL", "EE", "place"), ("KANTASATAMA - FIKTK", "FI", "place"),
    ("PL SWI", "PL", "place"), ("FITKU-FILAN-SESTO", "SE", "place"), ("EG ALY", "EG", "place"), ("GDANSK", "PL", "place"), ("KOKKOLA PILOT CH67", "FI", "place"),
    # five-letter names that only look like port codes
    ("INKOO", "FI", "place"), ("VALKO", "FI", "place"), ("MUUGA", "EE", "place"), ("TOFTO", None, "unclear"),
    ("FOR ORDERS", None, "working"), ("FISHFARMS CH16", None, "working"), ("CH 16 FOR INFO", None, "working"),
    ("AALESUND", "NO", "place"), ("HARBOUR ASSISTANCE", None, "working"), ("FAIRWAY WORKS", None, "working"),
    ("ML R  O", None, "unclear"), ("ORRENGRUND", None, "unclear"), ("", None, "none"), ("  ..  ", None, "none"),
])
def test_reading_a_destination(text, country, kind):
    assert (read(text).country, read(text).kind) == (country, kind)


def ship(i, destination, domain="ship"):
    return Blip(f"{domain}:{i}", domain, f"S{i}", "cargo", 60.0, 25.0, 10.0, 0.0, 0.0, destination=destination)


def test_summary_counts_by_country():
    blips = [ship(1, "DEHAM"), ship(2, "KIEL"), ship(3, "GDYNIA"), ship(4, "FOR ORDERS"), ship(5, ""), ship(6, "XYZZY"),
             ship(7, "DEHAM", domain="plane")]
    s = summary(blips)
    assert [(r["country"], r["name"], r["ships"]) for r in s["countries"]] == [("DE", "Germany", 2), ("PL", "Poland", 1)]
    assert (s["ships"], s["working"], s["none"], s["unclear"]) == (6, 1, 1, 1)
    assert s["countries"][0]["lat"] == 54.2


def test_destination_travels_from_the_feed_to_the_page(tmp_path):
    picture = Picture()
    live.apply_vessels(picture, [{"mmsi": 1, "name": "BALTIC", "shipType": 70, "destination": "DE TRV"}])
    live.apply_message(picture, "vessels-v2/1/location", b'{"lat": 60.0, "lon": 25.0, "sog": 5, "time": 990}')
    web = TestClient(create_app(picture, RuleStore(tmp_path / "r.json"), clock=lambda: 1000.0))
    (blip,) = web.get("/api/blips").json()["blips"]
    assert (blip["destination"], blip["bound_for"]) == ("DE TRV", "DE")
    assert web.get("/api/destinations").json()["countries"][0]["name"] == "Germany"
    live.apply_message(picture, "vessels-v2/1/metadata", b'{"name": "BALTIC", "type": 70, "destination": "GDANSK"}')
    assert web.get("/api/blips").json()["blips"][0]["bound_for"] == "PL"
