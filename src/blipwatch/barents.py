"""Norwegian ships from BarentsWatch: an optional second ship feed, used only when credentials are set.

BarentsWatch is the Norwegian authorities' open data service. Its live ship positions are free but need a
self-registered API client (README, "Norwegian ships"). Set BARENTSWATCH_CLIENT_ID and
BARENTSWATCH_CLIENT_SECRET and the app adds every ship in the Norwegian economic zone to the same picture.
Without them nothing here runs. `uv run blipwatch-barents` checks that the credentials work.

The app asks for "the latest position of every ship that has reported since my last question" twice a
minute: one request at a time, as their guidelines ask. Licence NLOD; credit "Data delivered by BarentsWatch".
(docs/DECISIONS.md D22.)
"""

from __future__ import annotations

import os
import sys
import threading
import time
from datetime import datetime, timezone

import httpx

from blipwatch.flow import FlowGrid
from blipwatch.picture import Picture, Position, ship_position

TOKEN_URL = "https://id.barentswatch.no/connect/token"
LATEST_URL = "https://live.ais.barentswatch.no/live/v1/latest/combined"
ATTRIBUTION = "Data delivered by BarentsWatch (barentswatch.no), NLOD"
ID_VARIABLE, SECRET_VARIABLE = "BARENTSWATCH_CLIENT_ID", "BARENTSWATCH_CLIENT_SECRET"
PAUSE_SECONDS = 30.0
OVERLAP_SECONDS = 10.0  # ask a little further back than the last question, so nothing falls between two
TOKEN_MARGIN_SECONDS = 120.0
MAX_BACKOFF_SECONDS = 300.0
TIMEOUT_SECONDS = 60.0


class BarentsError(RuntimeError):
    """The service refused or did not answer. The message is safe to print: it never holds the secret."""


class BarentsWatchDown(BarentsError):
    """Worth trying again later, unlike refused credentials."""


def credentials() -> tuple[str, str] | None:
    ident, secret = os.getenv(ID_VARIABLE, "").strip(), os.getenv(SECRET_VARIABLE, "").strip()
    return (ident, secret) if ident and secret else None


def parse_time(text: object) -> float | None:
    if not isinstance(text, str):
        return None
    try:
        when = datetime.fromisoformat(text.replace("Z", "+00:00"))
    except ValueError:
        return None
    return (when if when.tzinfo else when.replace(tzinfo=timezone.utc)).timestamp()


def parse_row(row: object) -> tuple[int, str, int | None, Position, str | None] | None:
    """One ship from the "combined" answer: its number, name, type, position and destination. None when unusable."""
    if not isinstance(row, dict) or not isinstance(row.get("mmsi"), int):
        return None
    when = parse_time(row.get("msgtime"))
    if when is None:
        return None
    position = ship_position({"lat": row.get("latitude"), "lon": row.get("longitude"), "time": when,
                              "sog": row.get("speedOverGround"), "cog": row.get("courseOverGround"),
                              "navStat": row.get("navigationalStatus")})
    if position is None:
        return None
    kind = row.get("shipType")
    wanted = row.get("destination")
    return (row["mmsi"], str(row.get("name") or ""), kind if isinstance(kind, int) else None, position,
            wanted if isinstance(wanted, str) else None)


def apply_rows(picture: Picture, rows: object, flow: FlowGrid | None = None) -> int:
    """Puts the ships of one answer into the picture (and the flow grid). Returns how many were usable."""
    count = 0
    for row in rows if isinstance(rows, list) else []:
        parsed = parse_row(row)
        if parsed is None:
            continue
        mmsi, name, kind, position, wanted = parsed
        picture.set_ship_info(mmsi, name, kind, wanted)  # military vessels are refused here, as for the other feed
        picture.set_ship_position(mmsi, position)
        category = picture.category_of_ship(mmsi)
        if flow is not None and category is not None:
            flow.add(f"ship:{mmsi}", category, position)
        count += 1
    return count


class Client:
    """Fetches a token when needed and asks for the latest positions."""

    def __init__(self, ident: str, secret: str, http: httpx.Client | None = None, clock=time.time) -> None:
        self._ident, self._secret = ident, secret
        self._http = http or httpx.Client(timeout=TIMEOUT_SECONDS, headers={"User-Agent": "ship-map/0.1"})
        self._clock = clock
        self._token, self._expires = "", 0.0

    def _fresh_token(self) -> str:
        if self._token and self._clock() < self._expires - TOKEN_MARGIN_SECONDS:
            return self._token
        form = {"client_id": self._ident, "client_secret": self._secret, "scope": "ais",
                "grant_type": "client_credentials"}
        try:
            response = self._http.post(TOKEN_URL, data=form)
        except httpx.HTTPError as exc:
            raise BarentsWatchDown(f"sign-in did not answer ({type(exc).__name__})") from exc
        if response.status_code in (400, 401):
            raise BarentsError(f"sign-in refused: check {ID_VARIABLE} and {SECRET_VARIABLE} (the client must be an AIS client)")
        if response.status_code != 200:
            raise BarentsWatchDown(f"sign-in answered {response.status_code}")
        try:
            body = response.json()
            self._token = str(body["access_token"])
            self._expires = self._clock() + float(body.get("expires_in", 3600))
        except (ValueError, KeyError, TypeError) as exc:
            raise BarentsWatchDown("sign-in gave an answer that could not be read") from exc
        return self._token

    def latest(self, since: float | None = None) -> list:
        """The latest position of every ship that has reported since `since` (all within 24 hours when None)."""
        params = {"modelType": "Full", "modelFormat": "Json"}  # "Full" carries the destination
        if since is not None:
            params["since"] = datetime.fromtimestamp(since, tz=timezone.utc).strftime("%Y-%m-%dT%H:%M:%SZ")
        try:
            response = self._http.get(LATEST_URL, params=params, headers={"Authorization": f"Bearer {self._fresh_token()}"})
        except httpx.HTTPError as exc:
            raise BarentsWatchDown(f"the position service did not answer ({type(exc).__name__})") from exc
        if response.status_code == 401:
            self._token = ""  # the next round signs in again
        if response.status_code != 200:
            raise BarentsWatchDown(f"the position service answered {response.status_code}")
        try:
            rows = response.json()
        except ValueError as exc:
            raise BarentsWatchDown("the position service gave an answer that could not be read") from exc
        return rows if isinstance(rows, list) else []


def follow(picture: Picture, client: Client, stop: threading.Event, flow: FlowGrid | None = None,
           pause: float = PAUSE_SECONDS) -> None:
    since, delay = None, pause
    while not stop.is_set():
        asked = time.time()
        try:
            apply_rows(picture, client.latest(since), flow)
            since, delay = asked - OVERLAP_SECONDS, pause
        except BarentsWatchDown as exc:
            delay = min(max(delay * 2, pause * 2), MAX_BACKOFF_SECONDS)
            print(f"Norwegian ship feed: {exc}; trying again in {delay:.0f} s", file=sys.stderr)
        except BarentsError as exc:
            print(f"Norwegian ship feed stopped: {exc}", file=sys.stderr)
            return
        stop.wait(delay)


def start(picture: Picture, flow: FlowGrid | None = None) -> threading.Event | None:
    """Starts the feed in the background when credentials are set. Returns its stop switch, or None."""
    found = credentials()
    if found is None:
        return None
    stop = threading.Event()
    threading.Thread(target=follow, args=(picture, Client(*found), stop, flow), daemon=True).start()
    return stop


def main() -> int:
    """Checks the credentials: signs in, asks once, says how many ships came back."""
    found = credentials()
    if found is None:
        print(f"Set {ID_VARIABLE} and {SECRET_VARIABLE} first (see the README, 'Norwegian ships').", file=sys.stderr)
        return 2
    picture = Picture()
    try:
        rows = Client(*found).latest(time.time() - 600)
    except BarentsError as exc:
        print(str(exc), file=sys.stderr)
        return 1
    usable = apply_rows(picture, rows)
    shown = [b for b in picture.snapshot(time.time()) if b.domain == "ship"]
    print(f"It works: {len(rows)} ships reported in the last ten minutes, {usable} with a usable position, "
          f"{len(shown)} would be shown. {ATTRIBUTION}.")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
