import pytest
from fastapi.testclient import TestClient

from blipwatch import live
import pytest

from blipwatch import accounts as accounts_module
from blipwatch.accounts import Accounts, Throttle, hash_password, is_outdated, main, password_matches
from blipwatch.picture import Blip, Picture
from blipwatch.rules import DEFAULTS, RuleStore
from blipwatch.web.app import create_app

SECRET = "correct-horse-battery"  # a made-up test value


def test_passwords_are_hashed_and_checked():
    stored = hash_password(SECRET)
    assert SECRET not in stored and password_matches(SECRET, stored)
    assert not password_matches("wrong", stored) and not password_matches(SECRET, "not-a-hash")
    assert hash_password(SECRET) != stored  # a new salt every time


def test_accounts_sessions_and_savings():
    accounts = Accounts(":memory:")
    accounts.add("anna", SECRET, admin=True)
    for name, password in (("anna", SECRET), ("A", SECRET), ("bo", "short")):
        with pytest.raises(ValueError):
            accounts.add(name, password)
    assert accounts.sign_in("anna", "wrong-password", 0) is None and accounts.sign_in("nobody", SECRET, 0) is None
    token = accounts.sign_in("anna", SECRET, 0)
    user = accounts.user_for(token, 10)
    assert (user.name, user.admin) == ("anna", True) and accounts.user_for("made-up", 10) is None
    assert accounts.user_for(token, 31 * 24 * 3600) is None  # sessions run out
    accounts.save(user.id, "layers", {"flow": False})
    accounts.save(user.id, "rules", {"rules": []})
    assert accounts.saved(user.id) == {"layers": {"flow": False}, "rules": {"rules": []}}
    accounts.sign_out(token)
    assert accounts.user_for(token, 10) is None
    assert accounts.remove("anna") and accounts.count() == 0 and not accounts.remove("anna")


def test_throttle():
    throttle = Throttle(2, 60)
    throttle.add("k", 0)
    throttle.add("k", 1)
    assert throttle.full("k", 2) and not throttle.full("other", 2) and not throttle.full("k", 62)


def site(tmp_path, accounts, picture=None):
    return TestClient(create_app(picture or Picture(), RuleStore(tmp_path / "rules.json"), clock=lambda: 1000.0,
                                 accounts=accounts))


def test_open_until_the_first_account(tmp_path):
    accounts = Accounts(":memory:")
    web = site(tmp_path, accounts)
    me = web.get("/api/me").json()
    assert me["tail_defaults"]["tanker"] == "#ee2a7b" and me.pop("tail_defaults")
    assert me == {"user": None, "login_required": False, "can_edit": True, "layers": None, "tails": None,
                  "show_military": False}
    assert web.put("/api/rules", json={"rules": []}).status_code == 200  # the shared rules, as before
    accounts.add("anna", SECRET)
    assert web.get("/api/me").json()["can_edit"] is False
    assert web.put("/api/rules", json={"rules": []}).status_code == 401
    assert web.put("/api/layers", json={}).status_code == 401


def test_each_person_has_their_own_rules_and_layers(tmp_path):
    accounts = Accounts(":memory:")
    accounts.add("anna", SECRET)
    accounts.add("bo", SECRET)
    anna, bo, visitor = site(tmp_path, accounts), site(tmp_path, accounts), site(tmp_path, accounts)
    assert anna.post("/api/login", json={"name": "anna", "password": "wrong-password"}).status_code == 401
    answer = anna.post("/api/login", json={"name": "Anna", "password": SECRET})
    cookie = answer.headers["set-cookie"].lower()
    assert answer.status_code == 200 and "httponly" in cookie and "samesite=strict" in cookie
    assert bo.post("/api/login", json={"name": "bo", "password": SECRET}).status_code == 200
    one = DEFAULTS.model_dump()["rules"][:1]
    assert anna.put("/api/rules", json={"rules": one}).status_code == 200
    assert len(anna.get("/api/rules").json()["rules"]) == 1
    assert len(bo.get("/api/rules").json()["rules"]) == len(DEFAULTS.rules) == len(visitor.get("/api/rules").json()["rules"])
    assert anna.put("/api/layers", json={"flow": False, "flow_group": "tanker"}).status_code == 200
    assert anna.get("/api/me").json()["layers"] == {"ships": True, "planes": True, "flow": False, "waiting": True,
                                                    "flow_group": "tanker"}
    assert anna.put("/api/layers", json={"flow_group": "spaceship"}).status_code == 422
    assert bo.get("/api/me").json()["layers"]["flow"] is True
    assert anna.put("/api/tails", json={"tanker": "#00ff00", "length": 0.2}).json()["tanker"] == "#00ff00"
    assert anna.get("/api/me").json()["tails"]["length"] == 0.2 and bo.get("/api/me").json()["tails"] is None
    assert anna.put("/api/tails", json={"tanker": "red"}).status_code == 422
    assert anna.put("/api/tails", json={"amount": 999999}).status_code == 422
    assert visitor.put("/api/tails", json={}).status_code == 401
    assert anna.post("/api/logout", json={}).status_code == 200 and anna.get("/api/me").json()["user"] is None


def test_login_is_throttled(tmp_path):
    accounts = Accounts(":memory:")
    accounts.add("anna", SECRET)
    web = site(tmp_path, accounts)
    codes = [web.post("/api/login", json={"name": "anna", "password": "wrong-password"}).status_code for _ in range(6)]
    assert codes == [401] * 5 + [429]
    assert web.post("/api/login", json={"name": "anna", "password": SECRET}).status_code == 429


def test_only_an_admin_switches_and_sees_military(tmp_path):
    accounts, picture = Accounts(":memory:"), Picture()
    accounts.add("boss", SECRET, admin=True)
    accounts.add("anna", SECRET)
    boss, anna, visitor = (site(tmp_path, accounts, picture) for _ in range(3))
    boss.post("/api/login", json={"name": "boss", "password": SECRET})
    anna.post("/api/login", json={"name": "anna", "password": SECRET})
    assert anna.put("/api/admin/military", json={"on": True}).status_code == 403
    assert visitor.put("/api/admin/military", json={"on": True}).status_code == 401
    assert boss.put("/api/admin/military", json={"on": True}).json() == {"show_military": True}
    assert accounts.app_setting("show_military") == "1"
    live.apply_vessels(picture, [{"mmsi": 1, "name": "GREY", "shipType": 35}, {"mmsi": 2, "name": "FERRY", "shipType": 60}])
    for mmsi in (1, 2):
        live.apply_message(picture, f"vessels-v2/{mmsi}/location", b'{"lat": 60.0, "lon": 25.0, "sog": 5, "time": 990}')
    picture.set_planes([Blip("plane:m", "plane", "JET", "military", 60.0, 25.0, 500.0, 0.0, 990.0)])
    names = lambda web: sorted(b["name"] for b in web.get("/api/blips").json()["blips"])  # noqa: E731
    assert names(boss) == ["FERRY", "GREY", "JET"] and names(anna) == ["FERRY"] == names(visitor)
    assert boss.get("/api/me").json()["show_military"] is True and anna.get("/api/me").json()["show_military"] is None
    assert visitor.get("/api/about").json()["show_military"] is False
    assert boss.put("/api/admin/military", json={"on": False}).json() == {"show_military": False}
    assert names(boss) == ["FERRY"]  # forgotten at once, not just hidden


def test_command_line(tmp_path, capsys):
    db, secret = str(tmp_path / "b.db"), tmp_path / "secret.txt"
    secret.write_text(SECRET + "\n")
    assert main(["--db", db, "add", "anna", "--admin", "--password-file", str(secret)]) == 0
    assert main(["--db", db, "add", "anna", "--password-file", str(secret)]) == 1
    assert main(["--db", db, "list"]) == 0 and "anna (admin)" in capsys.readouterr().out
    assert main(["--db", db, "remove", "anna"]) == 0 and "open again" in capsys.readouterr().out
    assert main(["--db", db, "remove", "anna"]) == 1


def test_required_accounts_lock_an_installation_that_has_none(tmp_path):
    from fastapi.testclient import TestClient

    from blipwatch.picture import Picture
    from blipwatch.rules import RuleStore
    from blipwatch.web.app import create_app

    accounts = Accounts(tmp_path / "a.db")
    rules = RuleStore(tmp_path / "r.json")
    before = rules.get().model_dump()
    picture = Picture(show_military=True)
    web = TestClient(create_app(picture, rules, accounts=accounts, require_accounts=True))
    me = web.get("/api/me").json()
    assert (me["can_edit"], me["login_required"], me["show_military"]) == (False, True, None)
    assert web.put("/api/rules", json={"rules": []}).status_code == 401
    assert rules.get().model_dump() == before
    assert web.get("/api/about").json()["show_military"] is False
    # Without the setting, a fresh installation is still open, as on a clone.
    open_web = TestClient(create_app(Picture(), RuleStore(tmp_path / "r2.json"), accounts=Accounts(tmp_path / "b.db")))
    assert open_web.get("/api/me").json()["can_edit"] is True


def test_login_limit_counts_one_spelling_of_a_name(tmp_path):
    from fastapi.testclient import TestClient

    from blipwatch.picture import Picture
    from blipwatch.rules import RuleStore
    from blipwatch.web.account_routes import LOGIN_TRIES
    from blipwatch.web.app import create_app

    accounts = Accounts(tmp_path / "a.db")
    accounts.add("anna", "right-password-1")
    web = TestClient(create_app(Picture(), RuleStore(tmp_path / "r.json"), accounts=accounts))
    spellings = ["anna", " anna", "Anna ", "  ANNA", "anna  ", " aNNa "]
    assert len(spellings) > LOGIN_TRIES
    codes = [web.post("/api/login", json={"name": name, "password": "wrong"}).status_code for name in spellings]
    assert codes[:LOGIN_TRIES] == [401] * LOGIN_TRIES and codes[LOGIN_TRIES] == 429


def test_cookie_settings_and_ipv6_clients(tmp_path):
    from types import SimpleNamespace

    import pytest
    from fastapi.testclient import TestClient

    from blipwatch.picture import Picture
    from blipwatch.rules import RuleStore
    from blipwatch.web.account_routes import CookieRules, client_of
    from blipwatch.web.app import cookie_rules, create_app

    accounts = Accounts(tmp_path / "a.db")
    accounts.add("anna", "right-password-1")
    web = TestClient(create_app(Picture(), RuleStore(tmp_path / "r.json"), accounts=accounts,
                                cookie=CookieRules(secure=True, path="/blipwatch-live/")))
    set_cookie = web.post("/api/login", json={"name": "anna", "password": "right-password-1"}).headers["set-cookie"]
    assert "Secure" in set_cookie and "Path=/blipwatch-live/" in set_cookie and "HttpOnly" in set_cookie
    assert cookie_rules({}) == CookieRules(secure=False, path="/")
    assert cookie_rules({"BLIPWATCH_COOKIE_SECURE": "1", "BLIPWATCH_COOKIE_PATH": "/x/"}) == CookieRules(True, "/x/")
    with pytest.raises(ValueError):
        cookie_rules({"BLIPWATCH_COOKIE_PATH": "/x; Domain=evil.example"})

    def host(value):
        return client_of(SimpleNamespace(client=SimpleNamespace(host=value)))

    assert host("2001:db8:1:2:aaaa::1") == host("2001:db8:1:2:bbbb::9") == "2001:db8:1:2::/64"
    assert host("2001:db8:1:3::1") != host("2001:db8:1:2::1")
    assert host("203.0.113.7") == "203.0.113.7" and host("testclient") == "testclient"


def test_throttle_forgets_the_oldest_key_not_everything():
    from blipwatch import accounts as module

    throttle = Throttle(1, 60.0)
    for n in range(module.MAX_THROTTLE_KEYS):
        throttle.add(f"k{n}", 0.0)
    throttle.add("k1", 1.0)        # used again: now the newest
    throttle.add("fresh", 2.0)     # one over: k0 goes, nothing else
    assert not throttle.full("k0", 3.0)
    assert throttle.full("k1", 3.0) and throttle.full("k2", 3.0) and throttle.full("fresh", 3.0)


def test_the_user_command_takes_capitals_and_checks_the_name_before_asking(tmp_path, capsys, monkeypatch):
    from fastapi.testclient import TestClient

    from blipwatch import accounts as module
    from blipwatch.rules import RuleStore
    from blipwatch.web.app import create_app

    db = str(tmp_path / "a.db")
    secret = tmp_path / "pw.txt"
    secret.write_text("right-password-1")
    asked = []
    monkeypatch.setattr(module, "_read_password", lambda path: asked.append(path) or secret.read_text())
    assert main(["--db", db, "add", "Bad Name!"]) == 1
    assert asked == [] and "capitals are fine" in capsys.readouterr().err
    assert main(["--db", db, "add", " Granny", "--admin"]) == 0
    assert "account granny made (admin)" in capsys.readouterr().out
    web = TestClient(create_app(Picture(), RuleStore(tmp_path / "r.json"), accounts=Accounts(db)))
    assert web.post("/api/login", json={"name": "Granny", "password": "right-password-1"}).status_code == 200
    assert main(["--db", db, "remove", "GRANNY"]) == 0


def test_old_hashes_still_work_and_are_upgraded_at_sign_in(tmp_path, monkeypatch):
    import hashlib

    salt = bytes(range(16))
    old = f"{salt.hex()}${hashlib.scrypt(SECRET.encode(), salt=salt, n=2**14, r=8, p=1, dklen=32).hex()}"
    assert password_matches(SECRET, old) and not password_matches("wrong", old)
    assert not password_matches(SECRET, "scrypt$99$00$00") and not password_matches(SECRET, "scrypt$x$00$00")
    monkeypatch.setattr(accounts_module, "SCRYPT_LOG_N", 15)
    assert hash_password(SECRET).startswith("scrypt$15$") and is_outdated(old) and not is_outdated(hash_password(SECRET))
    accounts = Accounts(tmp_path / "a.db")
    accounts.add("anna", SECRET)
    accounts._db.execute("UPDATE users SET password = ? WHERE name = 'anna'", (old,))
    assert accounts.sign_in("anna", "wrong-password", 0.0) is None
    assert accounts._db.execute("SELECT password FROM users").fetchone()[0] == old  # a wrong try changes nothing
    assert accounts.sign_in("anna", SECRET, 0.0) is not None
    upgraded = accounts._db.execute("SELECT password FROM users").fetchone()[0]
    assert upgraded.startswith("scrypt$15$") and password_matches(SECRET, upgraded)
    assert accounts.sign_in("anna", SECRET, 1.0) is not None


def test_the_real_cost_is_the_recommended_one():
    assert accounts_module.MIN_LOG_N == 14
    import importlib
    import inspect
    assert "SCRYPT_LOG_N = 17" in inspect.getsource(importlib.import_module("blipwatch.accounts"))


def test_passwd_command_changes_the_password_and_signs_people_out(tmp_path, capsys, monkeypatch):
    db = str(tmp_path / "a.db")
    asked = []
    passwords = iter(["first-password-1", "second-password-2"])
    monkeypatch.setattr(accounts_module, "_read_password", lambda path: asked.append(path) or next(passwords))
    assert main(["--db", db, "passwd", "nobody"]) == 1 and asked == []
    assert "no account called nobody" in capsys.readouterr().err
    assert main(["--db", db, "add", "Anna"]) == 0
    accounts = Accounts(db)
    token = accounts.sign_in("anna", "first-password-1", 0.0)
    assert accounts.user_for(token, 1.0) is not None
    assert main(["--db", db, "passwd", " ANNA"]) == 0 and "signed out" in capsys.readouterr().out
    assert accounts.user_for(token, 2.0) is None
    assert accounts.sign_in("anna", "first-password-1", 3.0) is None
    assert accounts.sign_in("anna", "second-password-2", 3.0) is not None
    with pytest.raises(ValueError):
        accounts.set_password("anna", "short")


def test_sign_in_and_out_take_json_only(tmp_path):
    from fastapi.testclient import TestClient

    from blipwatch.rules import RuleStore
    from blipwatch.web.app import create_app

    accounts = Accounts(tmp_path / "a.db")
    accounts.add("anna", SECRET)
    web = TestClient(create_app(Picture(), RuleStore(tmp_path / "r.json"), accounts=accounts))
    body = '{"name": "anna", "password": "%s"}' % SECRET
    for kind in ("text/plain", "application/x-www-form-urlencoded", None):
        headers = {"content-type": kind} if kind else {}
        assert web.post("/api/login", content=body, headers=headers).status_code in (415, 422)
        assert web.get("/api/me").json()["user"] is None
    assert web.post("/api/login", content=body, headers={"content-type": "application/json; charset=utf-8"}).status_code == 200
    assert web.post("/api/logout").status_code == 415 and web.get("/api/me").json()["user"]["name"] == "anna"
    assert web.post("/api/logout", json={}).status_code == 200 and web.get("/api/me").json()["user"] is None


def test_an_invite_makes_one_ordinary_account_once(tmp_path):
    from fastapi.testclient import TestClient

    from blipwatch.accounts import INVITE_SECONDS, MAX_OPEN_INVITES, InviteGone
    from blipwatch.rules import RuleStore
    from blipwatch.web.app import create_app

    now = [1000.0]
    accounts = Accounts(tmp_path / "a.db")
    accounts.add("boss", SECRET, admin=True)
    app = create_app(Picture(), RuleStore(tmp_path / "r.json"), clock=lambda: now[0], accounts=accounts)
    boss, friend, stranger = TestClient(app), TestClient(app), TestClient(app)
    assert stranger.post("/api/admin/invites", json={}).status_code == 401
    boss.post("/api/login", json={"name": "boss", "password": SECRET})
    made = boss.post("/api/admin/invites", json={}).json()
    invite = made["invite"]
    assert made["days"] == 7 and invite not in str(accounts._db.execute("SELECT * FROM invites").fetchall())

    # Honest slips keep the invite; a wrong invite does not make an account.
    assert friend.post("/api/join", json={"invite": invite, "name": "Bo", "password": "short"}).status_code == 400
    taken = friend.post("/api/join", json={"invite": invite, "name": "boss", "password": SECRET})
    assert taken.status_code == 400 and "already" not in taken.text and "can't be used" in taken.text
    assert friend.post("/api/join", json={"invite": "x" * 43, "name": "bo", "password": SECRET}).status_code == 410
    assert friend.post("/api/join", content="{}", headers={"content-type": "text/plain"}).status_code in (415, 422)
    assert accounts.count() == 1

    joined = friend.post("/api/join", json={"invite": invite, "name": " Bo ", "password": SECRET})
    assert joined.status_code == 200 and "HttpOnly" in joined.headers["set-cookie"]
    me = friend.get("/api/me").json()
    assert me["user"] == {"name": "bo", "admin": False} and me["show_military"] is None
    assert friend.post("/api/admin/invites", json={}).status_code == 403  # a friend cannot invite further
    assert stranger.post("/api/join", json={"invite": invite, "name": "eve", "password": SECRET}).status_code == 410
    assert accounts.sign_in("bo", SECRET, now[0]) is not None

    old = accounts.invite(now[0])
    now[0] += INVITE_SECONDS + 1
    with pytest.raises(InviteGone):
        accounts.join(old, "late", SECRET, now[0])
    for _ in range(MAX_OPEN_INVITES):
        accounts.invite(now[0])
    with pytest.raises(ValueError):
        accounts.invite(now[0])
    assert boss.post("/api/admin/invites", json={}).status_code in (401, 409)  # the session may have run out too


def test_wrong_invites_are_limited_and_the_command_prints_a_link(tmp_path, capsys, monkeypatch):
    from fastapi.testclient import TestClient

    from blipwatch.rules import RuleStore
    from blipwatch.web.account_routes import LOGIN_TRIES
    from blipwatch.web.app import create_app

    db = str(tmp_path / "a.db")
    accounts = Accounts(db)
    accounts.add("boss", SECRET, admin=True)
    web = TestClient(create_app(Picture(), RuleStore(tmp_path / "r.json"), accounts=accounts))
    codes = [web.post("/api/join", json={"invite": "y" * 43, "name": "eve", "password": SECRET}).status_code
             for _ in range(LOGIN_TRIES + 1)]
    assert codes == [410] * LOGIN_TRIES + [429]
    monkeypatch.setenv("BLIPWATCH_PUBLIC_URL", "https://blips.example/")
    assert main(["--db", db, "invite"]) == 0
    link = capsys.readouterr().out.strip()
    assert link.startswith("https://blips.example/#invite=")
    assert Accounts(db).invite_open(link.split("=", 1)[1], __import__("time").time())


def test_one_invite_cannot_be_hammered_and_a_taken_name_costs_no_hash(tmp_path, monkeypatch):
    from fastapi.testclient import TestClient

    from blipwatch.rules import RuleStore
    from blipwatch.web.account_routes import JOIN_SLIPS
    from blipwatch.web.app import create_app

    accounts = Accounts(tmp_path / "a.db")
    accounts.add("boss", SECRET, admin=True)
    invite = accounts.invite(0.0)
    hashed = []
    real = accounts_module.hash_password
    monkeypatch.setattr(accounts_module, "hash_password", lambda *a, **k: hashed.append(1) or real(*a, **k))
    web = TestClient(create_app(Picture(), RuleStore(tmp_path / "r.json"), clock=lambda: 1.0, accounts=accounts))
    codes = [web.post("/api/join", json={"invite": invite, "name": "boss", "password": SECRET}).status_code
             for _ in range(JOIN_SLIPS + 1)]
    assert codes == [400] * JOIN_SLIPS + [429] and hashed == []
    assert accounts.invite_open(invite, 1.0)  # still good for the friend it was meant for, later


def test_invites_go_with_their_maker_and_can_be_listed_and_revoked(tmp_path, capsys):
    db = str(tmp_path / "a.db")
    accounts = Accounts(db)
    accounts.add("boss", SECRET, admin=True)
    accounts.add("other", SECRET, admin=True)
    boss_id = accounts._db.execute("SELECT id FROM users WHERE name = 'boss'").fetchone()[0]
    now = __import__("time").time()
    from_boss, from_cli = accounts.invite(now, boss_id), accounts.invite(now)
    assert [maker for _, maker in accounts.open_invites(now)] == ["boss", None]
    assert main(["--db", db, "invites"]) == 0
    listed = capsys.readouterr().out
    assert "made by boss" in listed and "made by the command line" in listed and from_boss not in listed
    assert accounts.remove("boss")
    assert not accounts.invite_open(from_boss, now) and accounts.invite_open(from_cli, now)
    assert main(["--db", db, "invites", "--revoke-all"]) == 0 and "1 unused invite(s) revoked" in capsys.readouterr().out
    assert not accounts.invite_open(from_cli, now)
    assert main(["--db", db, "invites"]) == 0 and "no unused invites" in capsys.readouterr().out


def test_an_invited_account_changes_only_its_own_things(tmp_path):
    from fastapi.testclient import TestClient

    from blipwatch.rules import RuleStore
    from blipwatch.web.app import create_app

    accounts = Accounts(tmp_path / "a.db")
    accounts.add("boss", SECRET, admin=True)
    shared = RuleStore(tmp_path / "r.json")
    before = shared.get().model_dump()
    picture = Picture(show_military=True)
    app = create_app(picture, shared, clock=lambda: 1.0, accounts=accounts)
    friend, visitor = TestClient(app), TestClient(app)
    assert friend.post("/api/join", json={"invite": accounts.invite(0.0), "name": "bo", "password": SECRET}).status_code == 200
    assert friend.put("/api/rules", json={"rules": []}).status_code == 200
    assert friend.get("/api/rules").json()["rules"] == []                    # their own set
    assert shared.get().model_dump() == before                               # the shared set is untouched
    assert visitor.get("/api/rules").json()["rules"] == shared.get().model_dump(mode="json")["rules"]  # nor others' view
    assert friend.put("/api/admin/military", json={"on": False}).status_code == 403 and picture.show_military
    assert friend.get("/api/me").json()["show_military"] is None and friend.get("/api/about").json()["show_military"] is False
