"""The blipwatch page: a live map of blips, the odd ones flagged by rules you set in the browser.

Usage:
    uv run blipwatch                  # http://127.0.0.1:8377

Settings (environment): BLIPWATCH_PORT, BLIPWATCH_HOST, BLIPWATCH_RULES, BLIPWATCH_FLOW and BLIPWATCH_DB (file paths),
BLIPWATCH_PLANES=0 to leave aircraft out,
BARENTSWATCH_CLIENT_ID and BARENTSWATCH_CLIENT_SECRET to add Norwegian ships (README), and
BLIPWATCH_SHOW_MILITARY=1, which lets military vessels into the picture (off by default; an admin can also
switch it in the page).
Without accounts anyone who can open the page can change the rules: keep it on 127.0.0.1, or make an account
with `uv run blipwatch-user add NAME`, after which only signed-in people can change anything.
"""

from __future__ import annotations

import html
import os
import re
import sys
import threading
import time
from pathlib import Path

import uvicorn
from fastapi import FastAPI, HTTPException, Request
from pydantic import BaseModel, ConfigDict, Field
from fastapi.middleware.gzip import GZipMiddleware
from fastapi.responses import FileResponse, HTMLResponse, Response
from fastapi.staticfiles import StaticFiles

from blipwatch import barents, destinations, feed, live, planes, shared
from blipwatch.accounts import Accounts, Throttle
from blipwatch.encounters import Tracker, nearest_helicopter
from blipwatch.flow import GROUPS, FlowGrid
from blipwatch.picture import CATEGORIES, DOMAINS, Picture
from blipwatch.reader import (Reader, ReaderUnavailable, assessment, blip_facts, blip_verdict, chat_from_environment,
                              encounter_facts, encounter_verdict)
from blipwatch.region import NORDICS, Region
from blipwatch.rules import RuleSet, RuleStore
from blipwatch.store import EventStore, SQLiteStore
from blipwatch.weather import ATTRIBUTION as WEATHER_ATTRIBUTION
from blipwatch.weather import OpenMeteo, Weather
from blipwatch.web.paddling_routes import add_paddling_routes
from blipwatch.web.account_routes import SIGN_IN_FIRST, CookieRules, add_account_routes, client_of, rules_of

STATIC = shared.page()
DEFAULT_PORT = 8377
FLOW_SAVE_SECONDS = 300
ENCOUNTER_CHECK_SECONDS = 15
SHOWN_AFTER_MINUTES = 2.0  # shorter than this is usually one ship passing another
READINGS_PER_MINUTE = 20  # per visitor: each one is a model call
ON = {"1", "true", "yes", "on"}


ORIGIN = re.compile(r"^https://[a-z0-9.-]+(:\d{1,5})?$|^http://(localhost|127\.0\.0\.1)(:\d{1,5})?$")


def framing_policy(setting: str | None = None) -> str:
    """Who may show this page inside a frame: nobody but the app itself, plus the sites named in
    BLIPWATCH_FRAME_ANCESTORS (space-separated origins, https only except on this machine)."""
    wanted = (os.getenv("BLIPWATCH_FRAME_ANCESTORS", "") if setting is None else setting).split()
    refused = [origin for origin in wanted if not ORIGIN.match(origin)]
    if refused:
        print(f"BLIPWATCH_FRAME_ANCESTORS: ignored {len(refused)} value(s) that are not an origin", file=sys.stderr)
    allowed = [origin for origin in wanted if ORIGIN.match(origin)]
    return "frame-ancestors " + " ".join(["'self'", *allowed])


def content_policy(setting: str | None = None) -> str:
    """Sent with every answer: the page may load and run only its own files, and be framed only as allowed."""
    return "default-src 'self'; script-src 'self'; object-src 'none'; base-uri 'none'; " + framing_policy(setting)


PUBLIC_ADDRESS = re.compile(r"^https://[A-Za-z0-9.-]+(:\d{1,5})?(/[A-Za-z0-9._~/%-]*)?$")
SHARE_TITLE = "blipwatch"
SHARE_TEXT = "Live ships and aircraft over the Nordics. Pirates, UFOs and my granny: probably none of them."


def share_tags(environ=os.environ) -> str:
    """Link-preview tags for the page's head, so a link pasted on a social site shows a title, a line of
    text and a picture instead of looking dead. Only when the public address is set (BLIPWATCH_PUBLIC_URL);
    the picture is BLIPWATCH_SHARE_IMAGE, an https address of an image about 1200 by 630."""
    url, image = environ.get("BLIPWATCH_PUBLIC_URL", "").strip(), environ.get("BLIPWATCH_SHARE_IMAGE", "").strip()
    for name, value in (("BLIPWATCH_PUBLIC_URL", url), ("BLIPWATCH_SHARE_IMAGE", image)):
        if value and not PUBLIC_ADDRESS.match(value):
            raise ValueError(f"{name} must be an https address")
    if not url:
        return ""
    pairs = [("og:type", "website"), ("og:site_name", SHARE_TITLE), ("og:title", SHARE_TITLE),
             ("og:description", SHARE_TEXT), ("og:url", url),
             *([("og:image", image)] if image else [])]
    named = [("description", SHARE_TEXT), ("twitter:card", "summary_large_image" if image else "summary"),
             *([("twitter:image", image)] if image else [])]
    return "".join([*(f'<meta property="{k}" content="{html.escape(v, quote=True)}">\n' for k, v in pairs),
                    *(f'<meta name="{k}" content="{html.escape(v, quote=True)}">\n' for k, v in named),
                    f'<link rel="canonical" href="{html.escape(url, quote=True)}">\n'])


COOKIE_PATH = re.compile(r"^/[A-Za-z0-9._~/-]*$")


def cookie_rules(environ=os.environ) -> CookieRules:
    path = environ.get("BLIPWATCH_COOKIE_PATH", "/")
    if not COOKIE_PATH.match(path):
        raise ValueError('BLIPWATCH_COOKIE_PATH must be a path such as "/" or "/blipwatch-live/"')
    return CookieRules(secure=environ.get("BLIPWATCH_COOKIE_SECURE", "").strip().lower() in ON, path=path)


class FreshStatic(StaticFiles):
    """The page's scripts, always checked with the server before use: after an update a browser would
    otherwise mix old scripts with a new page."""

    def file_response(self, *args, **kwargs):
        response = super().file_response(*args, **kwargs)
        response.headers["Cache-Control"] = "no-cache"
        return response


class ExplainRequest(BaseModel):
    """Either one blip, or the two blips of an encounter and when it started."""
    model_config = ConfigDict(extra="forbid")
    blip: str | None = Field(default=None, max_length=40)
    a: str | None = Field(default=None, max_length=40)
    b: str | None = Field(default=None, max_length=40)
    started: float | None = None


def create_app(picture: Picture, rules: RuleStore, clock=time.time, flow: FlowGrid | None = None,
               region: Region = NORDICS, with_planes: bool = False, tracker: Tracker | None = None,
               events: EventStore | None = None, reader: Reader | None = None,
               accounts: Accounts | None = None, more_sources: tuple[str, ...] = (),
               weather: Weather | None = None, weather_members_only: bool = False,
               require_accounts: bool = False, cookie: CookieRules = CookieRules(),
               head_tags: str = "") -> FastAPI:
    app = FastAPI(title="blipwatch", docs_url=None, redoc_url=None)
    app.add_middleware(GZipMiddleware, minimum_size=2000)
    flow = flow or FlowGrid()
    tracker = tracker or Tracker()
    reader = reader or Reader(None)
    viewer = add_account_routes(app, accounts, picture, clock, require_accounts=require_accounts, cookie=cookie)
    policy = content_policy()

    @app.middleware("http")
    async def safe_headers(request: Request, call_next):
        response = await call_next(request)
        response.headers["Content-Security-Policy"] = policy
        response.headers["X-Content-Type-Options"] = "nosniff"
        return response

    def sees_weather(request: Request) -> bool:
        """Paddling weather: for everyone, or (BLIPWATCH_WEATHER=private) only for people who are signed in."""
        return weather is not None and (not weather_members_only or viewer(request).user is not None)

    add_paddling_routes(app, weather, client_of, clock, allowed=sees_weather)
    readings = Throttle(READINGS_PER_MINUTE, 60.0)

    def find_encounter(a: str, b: str, started: float | None) -> dict | None:
        listed = [e.as_dict() for e in tracker.ongoing()] + (events.recent(200) if events else [])
        same = [e for e in listed if e["a"]["id"] == a and e["b"]["id"] == b]
        exact = [e for e in same if started is not None and abs(e["started"] - started) < 1]
        return (exact or same or [None])[0]

    @app.post("/api/explain")
    def explain(body: ExplainRequest, request: Request) -> dict:
        now, who = clock(), viewer(request)
        if readings.full(client_of(request), now):
            raise HTTPException(status_code=429, detail="That is a lot of questions. Try again in a minute.")
        readings.add(client_of(request), now)
        by_id = {blip.id: blip for blip in who.visible(picture.snapshot(now))}
        if body.blip:
            blip = by_id.get(body.blip)
            if blip is None:
                raise HTTPException(status_code=404, detail="That blip is no longer on the map.")
            current = rules_of(accounts, who, rules.get())
            matched = [r for r in current.rules if r.id in current.flags(blip, now, tracker.minutes_together())]
            key = f"{blip.id}|{','.join(r.id for r in matched)}|{round(blip.time / 600)}|{round(now / 600)}"
            others = list(by_id.values())
            verdict = blip_verdict(blip, matched, now, others)
            facts = blip_facts(blip, matched, flow, now, others) + assessment(verdict)
        elif body.a and body.b:
            found = find_encounter(body.a, body.b, body.started)
            if found is not None and not who.sees_military and "military" in (found["a"]["category"], found["b"]["category"]):
                found = None
            if found is None:
                raise HTTPException(status_code=404, detail="That encounter is no longer listed.")
            key = f"{body.a}|{body.b}|{found['started']}|{round(found['minutes'] / 10)}"
            verdict = encounter_verdict(found)
            facts = encounter_facts(found, by_id.get(body.a), by_id.get(body.b), flow, now) + assessment(verdict)
        else:
            raise HTTPException(status_code=422, detail="Give either 'blip' or both 'a' and 'b'.")
        try:
            return {"text": reader.read(key, facts), "verdict": verdict, "model": reader.model, "facts": facts}
        except ReaderUnavailable as exc:
            print(f"reader: {exc}", file=sys.stderr)
            raise HTTPException(status_code=503, detail="The AI reader is not connected. Start a local model "
                                "(see the README) and try again.") from exc

    @app.get("/api/encounters")
    def encounters(request: Request) -> dict:
        now, who = clock(), viewer(request)

        def shown(e: dict) -> bool:
            return who.sees_military or "military" not in (e["a"]["category"], e["b"]["category"])

        ongoing = [e.as_dict() for e in tracker.ongoing() if e.minutes >= SHOWN_AFTER_MINUTES]
        return {"ongoing": [e for e in ongoing if shown(e)],
                "recent": [e for e in (events.recent() if events else []) if shown(e)],
                "nearest_helicopter": nearest_helicopter(who.visible(picture.snapshot(now)), now)}

    @app.get("/api/destinations")
    def get_destinations(request: Request) -> dict:
        return destinations.summary(viewer(request).visible(picture.snapshot(clock())))

    @app.get("/api/flow")
    def get_flow(group: str = "all") -> dict:
        if group != "all" and group not in GROUPS:
            raise HTTPException(status_code=422, detail=f"group must be 'all' or one of {', '.join(GROUPS)}")
        return flow.view(None if group == "all" else group)

    @app.get("/api/blips")
    def blips(request: Request) -> dict:
        now, who, together = clock(), viewer(request), tracker.minutes_together()
        current = rules_of(accounts, who, rules.get())
        rows = [{**blip.as_dict(), "flags": current.flags(blip, now, together),
                 "bound_for": destinations.bound_for(blip.destination) if blip.destination else None}
                for blip in who.visible(picture.snapshot(now))]
        return {"time": now, "blips": rows}

    @app.get("/api/rules")
    def get_rules(request: Request) -> dict:
        current = rules_of(accounts, viewer(request), rules.get())
        return {"rules": current.model_dump()["rules"], "domains": list(DOMAINS), "categories": list(CATEGORIES)}

    @app.put("/api/rules")
    def put_rules(body: RuleSet, request: Request) -> dict:
        who = viewer(request)
        if who.open_mode:  # no accounts: one shared set, as on a fresh clone
            return {"rules": rules.replace(body).model_dump()["rules"]}
        if who.user is None:
            raise HTTPException(status_code=401, detail=SIGN_IN_FIRST)
        accounts.save(who.user.id, "rules", body.model_dump())
        return {"rules": body.model_dump()["rules"]}

    @app.get("/api/about")
    def about(request: Request) -> dict:
        sources = [feed.ATTRIBUTION, *more_sources, *([planes.ATTRIBUTION] if with_planes else []),
                   *([WEATHER_ATTRIBUTION] if sees_weather(request) else [])]
        military = picture.show_military and viewer(request).sees_military
        return {"attribution": " · ".join(sources), "show_military": military, "reader": reader.model,
                "paddling": sees_weather(request),
                "region": {"name": region.name, "lon": region.home_lon, "lat": region.home_lat, "span": region.home_span}}

    @app.get("/api/coastline")
    def coastline() -> Response:
        text = shared.coastline_text()
        return Response(text, media_type="application/json", headers={"Cache-Control": "max-age=86400"})

    @app.get("/")
    def index() -> Response:
        """The page. "/?embed=1" is the same page as a bare map, for a frame on another site."""
        if not head_tags:
            return FileResponse(STATIC / "index.html", headers={"Cache-Control": "no-cache"})
        page = (STATIC / "index.html").read_text(encoding="utf-8").replace("</head>", head_tags + "</head>", 1)
        return HTMLResponse(page, headers={"Cache-Control": "no-cache"})

    app.mount("/static", FreshStatic(directory=STATIC), name="static")
    return app


def save_flow(flow: FlowGrid, path: Path) -> None:
    try:
        flow.save(path)
    except OSError as exc:
        print(f"could not save the flow grid to {path}: {exc}", file=sys.stderr)


def save_flow_regularly(flow: FlowGrid, path: Path, stop: threading.Event) -> None:
    while not stop.wait(FLOW_SAVE_SECONDS):
        save_flow(flow, path)


def watch_encounters(picture: Picture, tracker: Tracker, events: EventStore, stop: threading.Event) -> None:
    """Check the picture for close pairs every few seconds and keep the encounters that have ended."""
    while not stop.wait(ENCOUNTER_CHECK_SECONDS):
        now = time.time()
        for encounter in tracker.update(picture.snapshot(now), now):
            try:
                events.add(encounter)
            except Exception as exc:  # a full disk must not stop the map
                print(f"could not save an encounter: {exc}", file=sys.stderr)


def main() -> int:
    host = os.getenv("BLIPWATCH_HOST", "127.0.0.1")
    try:
        port = int(os.getenv("BLIPWATCH_PORT", str(DEFAULT_PORT)))
    except ValueError:
        print("BLIPWATCH_PORT must be a number", file=sys.stderr)
        return 1
    require_accounts = os.getenv("BLIPWATCH_REQUIRE_ACCOUNTS", "").strip().lower() in ON
    try:
        cookie = cookie_rules()
        head_tags = share_tags()
    except ValueError as error:
        print(error, file=sys.stderr)
        return 1
    weather_mode = os.getenv("BLIPWATCH_WEATHER", "on")
    if weather_mode not in ("on", "off", "private"):
        print('BLIPWATCH_WEATHER must be "on", "off" or "private"', file=sys.stderr)
        return 1
    db_path = os.getenv("BLIPWATCH_DB", "data/blipwatch.db")
    accounts = Accounts(db_path)
    military = os.getenv("BLIPWATCH_SHOW_MILITARY", "").strip().lower() in ON or accounts.app_setting("show_military") == "1"
    picture = Picture(show_military=military)
    try:
        vessels, positions = live.seed(picture)
        print(f"starting picture: {vessels} vessels, {positions} positions", file=sys.stderr)
    except RuntimeError as exc:  # the stream alone still fills the map, only slower
        print(f"{exc}\ncontinuing with the live stream only", file=sys.stderr)
    flow_path = Path(os.getenv("BLIPWATCH_FLOW", "data/flow.json"))
    flow = FlowGrid.load(flow_path)
    stream = live.start_stream(picture, flow)
    stop_norway = barents.start(picture, flow)
    if stop_norway is not None:
        print(f"Norwegian ships: on. {barents.ATTRIBUTION}", file=sys.stderr)
    stop = threading.Event()
    threading.Thread(target=save_flow_regularly, args=(flow, flow_path, stop), daemon=True).start()
    tracker, events = Tracker(), SQLiteStore(db_path)
    threading.Thread(target=watch_encounters, args=(picture, tracker, events, stop), daemon=True).start()
    with_planes = os.getenv("BLIPWATCH_PLANES", "1").strip().lower() in ON
    stop_planes = planes.start(picture, NORDICS) if with_planes else threading.Event()
    rules = RuleStore(Path(os.getenv("BLIPWATCH_RULES", "data/rules.json")))
    print(f"blipwatch: http://{host}:{port}   {feed.ATTRIBUTION}", file=sys.stderr)
    try:
        uvicorn.run(create_app(picture, rules, flow=flow, with_planes=with_planes, tracker=tracker, events=events,
                               reader=Reader(chat_from_environment()), accounts=accounts,
                               more_sources=(barents.ATTRIBUTION,) if stop_norway is not None else (),
                               weather=None if weather_mode == "off" else Weather(OpenMeteo()),
                               weather_members_only=weather_mode == "private",
                               require_accounts=require_accounts, cookie=cookie, head_tags=head_tags),
                    host=host, port=port, log_level="warning",
                    # Behind a proxy, visitors are told apart by the address the proxy passes on. Only the
                    # proxies named here are believed; the default believes this machine alone.
                    forwarded_allow_ips=os.getenv("BLIPWATCH_TRUSTED_PROXIES", "127.0.0.1"))
    finally:
        stream.loop_stop()
        stream.disconnect()
        stop.set()
        stop_planes.set()
        if stop_norway is not None:
            stop_norway.set()
        save_flow(flow, flow_path)
        events.close()
        accounts.close()
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
