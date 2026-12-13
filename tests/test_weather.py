import httpx
import pytest

from blipwatch.weather import (SPOTS, Hour, Limits, OpenMeteo, Weather, WeatherDown, in_region, outlook, parse_place,
                               verdict)

CALM = Hour(time=0, wind=3.0, gust=5.0, wave=0.3, water=12.0)


def test_verdict_judges_each_value_against_its_limit():
    limits = Limits(wind=8, gust=12, wave=1.0, water=3)
    assert verdict(CALM, limits) == ("go", [])
    level, reasons = verdict(Hour(time=0, wind=9.5, gust=11.0, wave=0.3, water=12), limits)
    assert level == "no" and reasons == ["wind 9.5 m/s, over your limit of 8"]  # the near-limit gusts are not the reason
    level, reasons = verdict(Hour(time=0, wind=7.0, gust=5.0, wave=0.3, water=12), limits)
    assert level == "careful" and "close to your limit" in reasons[0]
    assert verdict(Hour(time=0, wind=2, gust=3, wave=0.2, water=2.0), limits)[0] == "no"
    assert verdict(Hour(time=0, wind=2, gust=3, wave=0.2, water=4.5), limits)[0] == "careful"
    assert verdict(Hour(time=0, wind=2, gust=3, wave=1.4, water=12), limits)[0] == "no"


def test_missing_values_are_said_not_guessed():
    assert verdict(Hour(time=0), Limits())[0] == "unknown"
    level, reasons = verdict(Hour(time=0, wind=2.0, gust=3.0), Limits())
    assert level == "go" and reasons == ["no wave forecast here (too close to land for the model)"]


def test_outlook_finds_the_worst_hour_ahead():
    hours = [CALM, CALM, Hour(time=7200, wind=14.0, gust=20.0, wave=0.3, water=12), CALM]
    out = outlook(hours, Limits())
    assert out["level"] == "go" and out["later"]["level"] == "no" and out["later"]["time"] == 7200
    assert outlook([], Limits())["level"] == "unknown"


def answer(n, fields, value=1.5):
    place = {"hourly": {"time": [1000, 4600], **{f: [value, value + 1] for f in fields}}}
    return [place] * n if n > 1 else place


def fake(sea_status=200):
    asked = []

    def handler(request: httpx.Request) -> httpx.Response:
        asked.append(request)
        n = len(request.url.params["latitude"].split(","))
        fields = request.url.params["hourly"].split(",")
        if "marine" in request.url.host:
            return httpx.Response(sea_status, json=answer(n, fields, 0.5))
        return httpx.Response(200, json=answer(n, fields, 6.0))

    return OpenMeteo(httpx.Client(transport=httpx.MockTransport(handler))), asked


def test_open_meteo_reads_several_places_in_two_requests():
    source, asked = fake()
    hours = source.hours([(59.0, 18.0), (60.0, 5.0)])
    assert len(asked) == 2 and asked[0].url.params["wind_speed_unit"] == "ms"
    assert len(hours) == 2 and hours[0][0] == Hour(time=1000.0, wind=6.0, gust=6.0, wind_from=6.0, air=6.0, wave=0.5,
                                                   wave_period=0.5, wave_from=0.5, water=0.5, sea_level=0.5)
    assert source.hours([(59.0, 18.0)])[0][1].wind == 7.0  # one place comes back bare


def test_wind_survives_a_failed_sea_answer_and_bad_data_is_refused():
    source, _ = fake(sea_status=500)
    (hours,) = source.hours([(59.0, 18.0)])
    assert hours[0].wind == 6.0 and hours[0].wave is None
    assert parse_place(None, {"hourly": {"time": "soon"}}) == []
    assert parse_place({"hourly": {"time": [1], "wave_height": ["high"]}},
                       {"hourly": {"time": [1], "wind_speed_10m": [True]}}) == [Hour(time=1.0)]
    down = OpenMeteo(httpx.Client(transport=httpx.MockTransport(lambda r: httpx.Response(429))))
    with pytest.raises(WeatherDown):
        down.hours([(59.0, 18.0)])


def test_answers_are_kept_and_an_old_one_beats_none():
    calls = []

    class Source:
        fail = False

        def hours(self, points):
            if self.fail:
                raise WeatherDown("down")
            calls.append(len(points))
            return [[CALM] for _ in points]

    now = [0.0]
    source = Source()
    weather = Weather(source, clock=lambda: now[0])
    fetched, spots = weather.spots()
    weather.spots()
    assert calls == [len(SPOTS)] and fetched == 0.0 and spots[0][0] == SPOTS[0][0]
    assert weather.point(59.012, 18.021)[:2] == (59.0, 18.0)
    weather.point(59.02, 18.01)
    assert calls == [len(SPOTS), 1]  # nearby clicks share one answer
    now[0], source.fail = 5000.0, True
    assert weather.spots()[0] == 0.0  # the source is down: the old answer is still shown
    with pytest.raises(WeatherDown):
        weather.point(65.0, 22.0)


def test_region_keeps_lookups_to_northern_europe():
    assert in_region(59.3, 18.1) and not in_region(35.0, 18.0) and not in_region(59.0, -40.0)
    assert all(in_region(lat, lon) for _, lat, lon in SPOTS)


def test_paddling_endpoints(tmp_path):
    from fastapi.testclient import TestClient

    from blipwatch.picture import Picture
    from blipwatch.rules import RuleStore
    from blipwatch.web.app import create_app

    class Source:
        def hours(self, points):
            return [[Hour(time=0, wind=7.0, gust=9.0, wave=0.4, water=10.0)] for _ in points]

    web = TestClient(create_app(Picture(), RuleStore(tmp_path / "r.json"), weather=Weather(Source())))
    body = web.get("/api/paddling").json()
    assert len(body["spots"]) == len(SPOTS) and body["spots"][0]["level"] == "careful"
    assert "Open-Meteo" in body["attribution"] and "Open-Meteo" in web.get("/api/about").json()["attribution"]
    assert web.get("/api/paddling?wind=5").json()["spots"][0]["level"] == "no"  # the paddler's own limit decides
    here = web.get("/api/paddling/point?lat=59.01&lon=18.02&wind=20").json()
    assert (here["lat"], here["lon"], here["level"], here["now"]["wind"]) == (59.0, 18.0, "go", 7.0)
    assert web.get("/api/paddling/point?lat=10&lon=18").status_code == 422
    assert web.get("/api/paddling?wind=900").status_code == 422
    for _ in range(25):
        last = web.get("/api/paddling/point?lat=59&lon=18")
    assert last.status_code == 429
    off = TestClient(create_app(Picture(), RuleStore(tmp_path / "r2.json")))
    assert off.get("/api/paddling").status_code == 503 and off.get("/api/about").json()["paddling"] is False


def test_private_weather_is_for_signed_in_people_only(tmp_path):
    from fastapi.testclient import TestClient

    from blipwatch.accounts import Accounts
    from blipwatch.picture import Picture
    from blipwatch.rules import RuleStore
    from blipwatch.web.app import create_app

    class Source:
        def hours(self, points):
            return [[CALM] for _ in points]

    accounts = Accounts(tmp_path / "a.db")
    accounts.add("friend", "paddle-paddle-1")
    app = create_app(Picture(), RuleStore(tmp_path / "r.json"), accounts=accounts, weather=Weather(Source()),
                     weather_members_only=True)
    visitor, friend = TestClient(app), TestClient(app)
    about = visitor.get("/api/about").json()
    assert about["paddling"] is False and "Open-Meteo" not in about["attribution"]
    assert visitor.get("/api/paddling").status_code == 401
    assert visitor.get("/api/paddling/point?lat=59&lon=18").status_code == 401
    assert friend.post("/api/login", json={"name": "friend", "password": "paddle-paddle-1"}).status_code == 200
    assert friend.get("/api/about").json()["paddling"] is True
    assert friend.get("/api/paddling").status_code == 200
    assert friend.get("/api/paddling/point?lat=59&lon=18").json()["level"] == "go"
