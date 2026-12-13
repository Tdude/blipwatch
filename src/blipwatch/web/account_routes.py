"""Sign-in, sign-out and saved settings for the page, and the answer to "who is looking?"."""

from __future__ import annotations

import hashlib
import ipaddress
from collections.abc import Callable
from dataclasses import dataclass
from typing import Annotated, Literal

from fastapi import FastAPI, HTTPException, Request, Response
from pydantic import BaseModel, ConfigDict, Field, StringConstraints, ValidationError

from blipwatch.accounts import (INVITE_GONE, INVITE_SECONDS, MAX_PASSWORD, SESSION_SECONDS, Accounts, InviteGone,
                                Throttle, User, normal_name)
from blipwatch.picture import Blip, Picture
from blipwatch.rules import RuleSet

COOKIE = "blipwatch_session"
LOGIN_TRIES, LOGIN_WINDOW = 5, 300.0
JOIN_SLIPS = 10  # refused names or passwords per invite and per visitor, in the same window
SIGN_IN_FIRST = "Sign in to change this."


@dataclass(frozen=True)
class Viewer:
    user: User | None
    open_mode: bool  # no accounts exist: the page behaves as it did before accounts

    @property
    def can_edit(self) -> bool:
        return self.open_mode or self.user is not None

    @property
    def sees_military(self) -> bool:
        return self.open_mode or (self.user is not None and self.user.admin)

    def visible(self, blips: list[Blip]) -> list[Blip]:
        return blips if self.sees_military else [b for b in blips if b.category != "military"]


class Login(BaseModel):
    model_config = ConfigDict(extra="forbid")
    name: str = Field(min_length=1, max_length=64)
    password: str = Field(min_length=1, max_length=MAX_PASSWORD)


class Join(BaseModel):
    model_config = ConfigDict(extra="forbid")
    invite: str = Field(min_length=20, max_length=100, pattern=r"^[A-Za-z0-9_-]+$")
    name: str = Field(min_length=1, max_length=64)
    password: str = Field(min_length=1, max_length=MAX_PASSWORD)


class Layers(BaseModel):
    model_config = ConfigDict(extra="forbid")
    ships: bool = True
    planes: bool = True
    flow: bool = True
    waiting: bool = True
    flow_group: Literal["all", "cargo", "tanker", "passenger", "other"] = "all"


Colour = Annotated[str, StringConstraints(pattern=r"^#[0-9a-fA-F]{6}$")]


class Tails(BaseModel):
    """How the moving tails of the flow view are drawn. Sliders are 0–1; the page turns them into pixels."""
    model_config = ConfigDict(extra="forbid")
    by_class: bool = True
    cargo: Colour = "#141216"
    tanker: Colour = "#ee2a7b"
    passenger: Colour = "#1f6f8f"
    other: Colour = "#8a6a00"
    length: float = Field(default=0.7, ge=0, le=1)
    speed: float = Field(default=1.0, ge=0, le=1)
    opacity: float = Field(default=0.8, ge=0.1, le=1)
    width: float = Field(default=1.3, ge=0.5, le=4)
    amount: int = Field(default=1600, ge=200, le=4000)


class Switch(BaseModel):
    model_config = ConfigDict(extra="forbid")
    on: bool


def client_of(request: Request) -> str:
    """Who to count limits against. An IPv6 visitor owns a whole /64, so that is what gets counted."""
    host = request.client.host if request.client else "unknown"
    try:
        address = ipaddress.ip_address(host)
    except ValueError:
        return host
    if address.version == 6:
        return str(ipaddress.ip_network(f"{address}/64", strict=False).network_address) + "/64"
    return host


@dataclass(frozen=True)
class CookieRules:
    """How the session cookie is set. Behind a proxy that speaks https, the app sees http: `secure` forces
    the flag. Under a path on a shared site, `path` keeps the cookie from going to the rest of that site."""
    secure: bool = False
    path: str = "/"


def add_account_routes(app: FastAPI, accounts: Accounts | None, picture: Picture,
                       clock: Callable[[], float], require_accounts: bool = False,
                       cookie: CookieRules = CookieRules()) -> Callable[[Request], Viewer]:
    """Registers the account endpoints and returns the function that tells who sent a request.

    `require_accounts`: with no account yet, nobody may change anything (instead of everybody). For an
    installation others can reach, where "open until the first account" would be an open door."""
    tries = Throttle(LOGIN_TRIES, LOGIN_WINDOW)
    slips = Throttle(JOIN_SLIPS, LOGIN_WINDOW)

    def viewer(request: Request) -> Viewer:
        if accounts is None or accounts.count() == 0:
            return Viewer(None, not require_accounts)
        return Viewer(accounts.user_for(request.cookies.get(COOKIE), clock()), False)

    def json_only(request: Request) -> None:
        """Sign-in and sign-out take JSON only. A form on another site cannot send that without asking
        the browser's permission first, which this app never gives."""
        kind = request.headers.get("content-type", "").split(";")[0].strip().lower()
        if kind != "application/json":
            raise HTTPException(status_code=415, detail="Send this as application/json.")

    def signed_in(request: Request) -> User:
        user = viewer(request).user
        if user is None:
            raise HTTPException(status_code=401, detail=SIGN_IN_FIRST)
        return user

    def saved_layers(user: User) -> dict:
        try:
            return Layers.model_validate(accounts.saved(user.id).get("layers", {})).model_dump()
        except ValidationError:
            return Layers().model_dump()

    def saved_tails(user: User) -> dict | None:
        found = accounts.saved(user.id).get("tails")
        try:
            return Tails.model_validate(found).model_dump() if found is not None else None
        except ValidationError:
            return None

    @app.put("/api/tails")
    def put_tails(body: Tails, request: Request) -> dict:
        accounts.save(signed_in(request).id, "tails", body.model_dump())
        return body.model_dump()

    @app.get("/api/me")
    def me(request: Request) -> dict:
        who = viewer(request)
        user = who.user
        return {"user": {"name": user.name, "admin": user.admin} if user else None,
                "login_required": not who.open_mode, "can_edit": who.can_edit,
                "layers": saved_layers(user) if user else None,
                "tails": saved_tails(user) if user else None, "tail_defaults": Tails().model_dump(),
                "show_military": picture.show_military if who.sees_military else None}

    @app.post("/api/login")
    def login(body: Login, request: Request, response: Response) -> dict:
        json_only(request)
        if accounts is None:
            raise HTTPException(status_code=404, detail="This installation has no accounts.")
        name = normal_name(body.name)  # one spelling, for the limit and for the sign-in alike
        now, keys = clock(), (f"ip:{client_of(request)}", f"name:{name}")
        if any(tries.full(key, now) for key in keys):
            raise HTTPException(status_code=429, detail="Too many tries. Wait five minutes.")
        token = accounts.sign_in(name, body.password, now)
        if token is None:
            for key in keys:
                tries.add(key, now)
            raise HTTPException(status_code=401, detail="Wrong name or password.")
        remember(request, response, token)
        return {"ok": True}

    def remember(request: Request, response: Response, token: str) -> None:
        response.set_cookie(COOKIE, token, max_age=SESSION_SECONDS, httponly=True, samesite="strict",
                            secure=cookie.secure or request.url.scheme == "https", path=cookie.path)

    @app.post("/api/admin/invites")
    def new_invite(request: Request) -> dict:
        """An invite for one friend. The page turns it into a link; it is shown once and not stored."""
        json_only(request)
        admin = signed_in(request)
        if not admin.admin:
            raise HTTPException(status_code=403, detail="Only an admin may invite people.")
        try:
            return {"invite": accounts.invite(clock(), admin.id), "days": INVITE_SECONDS // 86400}
        except ValueError as error:
            raise HTTPException(status_code=409, detail=str(error)) from error

    @app.post("/api/join")
    def join(body: Join, request: Request, response: Response) -> dict:
        """Makes an ordinary account from an invite and signs it in."""
        json_only(request)
        if accounts is None:
            raise HTTPException(status_code=404, detail="This installation has no accounts.")
        now, key = clock(), f"join:{client_of(request)}"
        # A refused name or password is usually an honest slip, so it gets more room than a wrong invite,
        # but not endless room: counted per visitor and per invite, so one link cannot be hammered.
        slip_keys = (key, "invite:" + hashlib.sha256(body.invite.encode()).hexdigest())
        if tries.full(key, now) or any(slips.full(k, now) for k in slip_keys):
            raise HTTPException(status_code=429, detail="Too many tries. Wait five minutes.")
        try:
            token = accounts.join(body.invite, body.name, body.password, now)
        except InviteGone:
            tries.add(key, now)
            raise HTTPException(status_code=410, detail=INVITE_GONE) from None
        except ValueError as error:
            for k in slip_keys:
                slips.add(k, now)
            raise HTTPException(status_code=400, detail=str(error)[:1].upper() + str(error)[1:] + ".") from error
        remember(request, response, token)
        return {"ok": True}

    @app.post("/api/logout")
    def logout(request: Request, response: Response) -> dict:
        json_only(request)
        if accounts is not None:
            accounts.sign_out(request.cookies.get(COOKIE))
        response.delete_cookie(COOKIE, path=cookie.path)
        return {"ok": True}

    @app.put("/api/layers")
    def put_layers(body: Layers, request: Request) -> dict:
        accounts.save(signed_in(request).id, "layers", body.model_dump())
        return body.model_dump()

    @app.put("/api/admin/military")
    def put_military(body: Switch, request: Request) -> dict:
        if not signed_in(request).admin:
            raise HTTPException(status_code=403, detail="Only an admin may change this.")
        picture.set_show_military(body.on)
        accounts.set_app_setting("show_military", "1" if body.on else "0")
        return {"show_military": picture.show_military}

    return viewer


def rules_of(accounts: Accounts | None, who: Viewer, house: RuleSet) -> RuleSet:
    """The rules this viewer sees: their own once they have saved some, otherwise the shared ones."""
    if accounts is None or who.user is None:
        return house
    saved = accounts.saved(who.user.id).get("rules")
    if saved is None:
        return house
    try:
        return RuleSet.model_validate(saved)
    except ValidationError:
        return house
