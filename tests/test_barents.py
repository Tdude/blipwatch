import httpx
import pytest

from blipwatch import barents
from blipwatch.flow import FlowGrid
from blipwatch.picture import Picture

ROW = {"mmsi": 257000001, "msgtime": "2026-12-11T18:00:00+00:00", "latitude": 60.4, "longitude": 5.3,
       "speedOverGround": 10.0, "courseOverGround": 180.0, "navigationalStatus": 0, "name": "FJORD", "shipType": 60}


def test_rows_become_ships_and_bad_ones_are_skipped():
    picture, flow = Picture(), FlowGrid()
    rows = [ROW, {**ROW, "mmsi": 2, "latitude": None}, {**ROW, "mmsi": 3, "msgtime": "yesterday"}, "junk",
            {**ROW, "mmsi": 4, "name": "GREY", "shipType": 35}, {**ROW, "mmsi": 5, "name": None, "speedOverGround": 102.3, "shipType": None}]
    assert barents.apply_rows(picture, rows, flow) == 3 and barents.apply_rows(picture, {"not": "a list"}) == 0
    when = barents.parse_time(ROW["msgtime"])
    ships = {b.name: b for b in picture.snapshot(when + 5)}
    assert sorted(ships) == ["FJORD", "MMSI 5"]  # the military one is refused, as for the other feed
    assert (ships["FJORD"].category, ships["FJORD"].speed_kmh, ships["FJORD"].status) == ("passenger", 18.5, "under way")
    assert ships["MMSI 5"].speed_kmh is None and ships["MMSI 5"].category == "other"
    assert barents.parse_time("2026-12-11T18:00:00Z") == when == barents.parse_time("2026-12-11T18:00:00")


def client(handler, clock=lambda: 1000.0):
    return barents.Client("me@example.com:test", "made-up-secret", httpx.Client(transport=httpx.MockTransport(handler)), clock)


def test_signs_in_once_then_asks_with_since():
    seen = []

    def handler(request):
        seen.append(request)
        if request.url.host == "id.barentswatch.no":
            form = dict(pair.split("=") for pair in request.content.decode().split("&"))
            assert form["scope"] == "ais" and form["grant_type"] == "client_credentials"
            assert form["client_id"] == "me%40example.com%3Atest"
            return httpx.Response(200, json={"access_token": "tok", "expires_in": 3600})
        assert request.headers["authorization"] == "Bearer tok"
        return httpx.Response(200, json=[ROW])

    c = client(handler)
    assert c.latest() == [ROW] and c.latest(since=0) == [ROW]
    assert [r.url.host for r in seen].count("id.barentswatch.no") == 1
    assert "since" not in seen[1].url.params and seen[2].url.params["since"] == "1970-01-01T00:00:00Z"
    assert seen[2].url.params["modelType"] == "Full"


def test_refused_credentials_and_outages_are_told_apart():
    with pytest.raises(barents.BarentsError) as refused:
        client(lambda request: httpx.Response(400, json={"error": "invalid_client"})).latest()
    assert not isinstance(refused.value, barents.BarentsWatchDown) and "made-up-secret" not in str(refused.value)
    with pytest.raises(barents.BarentsWatchDown):
        client(lambda request: httpx.Response(503)).latest()

    def broken(request):
        raise httpx.ConnectError("no route")

    with pytest.raises(barents.BarentsWatchDown):
        client(broken).latest()


def test_off_without_credentials(monkeypatch):
    monkeypatch.delenv(barents.ID_VARIABLE, raising=False)
    monkeypatch.delenv(barents.SECRET_VARIABLE, raising=False)
    assert barents.credentials() is None and barents.start(Picture()) is None and barents.main() == 2
