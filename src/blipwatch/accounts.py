"""Accounts: who may change things, and what each person has saved.

With no accounts the app is open, as on a fresh clone: anyone who can reach the page changes the shared rules.
The first account switches that off: from then on visitors only look, and each signed-in person has their
own rules and layers. Accounts are made on the command line (`blipwatch-user add NAME`), never from the page.
(docs/DECISIONS.md D20.)

Passwords are stored as scrypt hashes with a salt each; a session is a random token in a cookie, of which
only a hash is stored.
"""

from __future__ import annotations

import argparse
import getpass
import hashlib
import hmac
import json
import os
import re
import secrets
import sqlite3
import sys
import threading
import time
from dataclasses import dataclass
from pathlib import Path

NAME = re.compile(r"^[a-z0-9][a-z0-9_-]{1,31}$")
BAD_NAME = "a name is 2–32 characters: letters a–z, digits, '-' and '_' (capitals are fine)"


def normal_name(text: str) -> str:
    """The one spelling of an account name: "Granny " and "granny" are the same person, everywhere."""
    return text.strip().lower()


def checked_name(text: str) -> str:
    name = normal_name(text)
    if not NAME.match(name):
        raise ValueError(BAD_NAME)
    return name
MIN_PASSWORD = 10
MAX_PASSWORD = 200
SESSION_SECONDS = 30 * 24 * 3600
SCRYPT_LOG_N = 17  # N = 2^17, the current OWASP figure for scrypt with r=8, p=1
SCRYPT_R, SCRYPT_P = 8, 1
OLD_LOG_N, MIN_LOG_N, MAX_LOG_N = 14, 14, 20

SCHEMA = """
CREATE TABLE IF NOT EXISTS users (
    id INTEGER PRIMARY KEY,
    name TEXT NOT NULL UNIQUE,
    password TEXT NOT NULL,          -- see hash_password
    admin INTEGER NOT NULL DEFAULT 0,
    saved TEXT NOT NULL DEFAULT '{}' -- this person's rules and layers, JSON
);
CREATE TABLE IF NOT EXISTS sessions (
    token_hash TEXT PRIMARY KEY,
    user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    expires REAL NOT NULL
);
CREATE TABLE IF NOT EXISTS app_settings (key TEXT PRIMARY KEY, value TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS invites (
    token_hash TEXT PRIMARY KEY,     -- the invite itself is shown once and never stored
    expires REAL NOT NULL,
    made_by INTEGER                  -- the admin who made it; NULL from the command line
);
"""


@dataclass(frozen=True)
class User:
    id: int
    name: str
    admin: bool


def _scrypt(password: str, salt: bytes, log_n: int) -> str:
    # 2^17 needs about 134 MB while it runs, so one at a time: several at once could exhaust a small container.
    with _HASHING:
        return hashlib.scrypt(password.encode(), salt=salt, n=2**log_n, r=SCRYPT_R, p=SCRYPT_P, dklen=32,
                              maxmem=2**28).hex()


def hash_password(password: str, salt: bytes | None = None, log_n: int | None = None) -> str:
    """"scrypt$<log2 N>$<salt hex>$<hash hex>": the cost is stored with the hash, so it can be raised later."""
    salt = salt or secrets.token_bytes(16)
    log_n = SCRYPT_LOG_N if log_n is None else log_n
    return f"scrypt${log_n}${salt.hex()}${_scrypt(password, salt, log_n)}"


def _parts(stored: str) -> tuple[int, bytes, str] | None:
    """(log2 N, salt, hash) of a stored password; the first format, "<salt>$<hash>", was always 2^14."""
    fields = stored.split("$")
    try:
        if len(fields) == 4 and fields[0] == "scrypt" and MIN_LOG_N <= int(fields[1]) <= MAX_LOG_N:
            return int(fields[1]), bytes.fromhex(fields[2]), fields[3]
        if len(fields) == 2:
            return OLD_LOG_N, bytes.fromhex(fields[0]), fields[1]
    except ValueError:
        pass
    return None


def password_matches(password: str, stored: str) -> bool:
    parts = _parts(stored)
    if parts is None:
        return False
    log_n, salt, wanted = parts
    return hmac.compare_digest(_scrypt(password, salt, log_n), wanted)


def is_outdated(stored: str) -> bool:
    """True when a stored password was hashed more cheaply than today's setting."""
    parts = _parts(stored)
    return parts is not None and parts[0] < SCRYPT_LOG_N


_HASHING = threading.Lock()
_NOBODY = hash_password("no such user")  # checked when the name is unknown, so both cases take as long


def _token_hash(token: str) -> str:
    return hashlib.sha256(token.encode()).hexdigest()


INVITE_SECONDS = 7 * 24 * 3600
MAX_OPEN_INVITES = 50
INVITE_GONE = "This invite has been used or has run out. Ask for a new one."
NAME_UNUSABLE = "that name can't be used; try another"  # says no more: it must not confirm who has an account


class InviteGone(Exception):
    """The invite does not exist, was used, or is too old."""


MAX_THROTTLE_KEYS = 10_000


class Throttle:
    """At most `limit` events per key within `window` seconds. Kept in memory: a restart forgets."""

    def __init__(self, limit: int, window: float) -> None:
        self._limit, self._window = limit, window
        self._lock = threading.Lock()
        self._events: dict[str, list[float]] = {}

    def full(self, key: str, now: float) -> bool:
        with self._lock:
            recent = [t for t in self._events.get(key, ()) if now - t < self._window]
            self._events[key] = recent
            return len(recent) >= self._limit

    def add(self, key: str, now: float) -> None:
        with self._lock:
            kept = {k: v for k, v in self._events.items() if k != key}
            if len(kept) >= MAX_THROTTLE_KEYS:  # someone is cycling through keys: forget the oldest, keep the rest
                kept = dict(list(kept.items())[len(kept) - MAX_THROTTLE_KEYS + 1:])
            # Re-inserted last, so the order of the dict is the order of last use.
            self._events = {**kept, key: [*self._events.get(key, ()), now]}


class Accounts:
    def __init__(self, path: Path | str) -> None:
        if str(path) != ":memory:":
            Path(path).parent.mkdir(parents=True, exist_ok=True)
        self._lock = threading.Lock()
        self._db = sqlite3.connect(str(path), check_same_thread=False)
        with self._lock, self._db:
            self._db.execute("PRAGMA foreign_keys = ON")
            self._db.executescript(SCHEMA)

    # ---- people ----
    def count(self) -> int:
        with self._lock:
            return self._db.execute("SELECT COUNT(*) FROM users").fetchone()[0]

    def add(self, name: str, password: str, admin: bool = False) -> None:
        name = checked_name(name)
        if not MIN_PASSWORD <= len(password) <= MAX_PASSWORD:
            raise ValueError(f"a password is {MIN_PASSWORD}–{MAX_PASSWORD} characters")
        try:
            with self._lock, self._db:
                self._db.execute("INSERT INTO users (name, password, admin) VALUES (?, ?, ?)",
                                 (name, hash_password(password), int(admin)))
        except sqlite3.IntegrityError as exc:
            raise ValueError(f"there is already an account called {name}") from exc

    def set_password(self, name: str, password: str) -> bool:
        """A new password for an account, and everyone signed in as it is signed out. False if no such account."""
        if not MIN_PASSWORD <= len(password) <= MAX_PASSWORD:
            raise ValueError(f"a password is {MIN_PASSWORD}–{MAX_PASSWORD} characters")
        stored = hash_password(password)
        with self._lock, self._db:
            row = self._db.execute("SELECT id FROM users WHERE name = ?", (name,)).fetchone()
            if row is None:
                return False
            self._db.execute("UPDATE users SET password = ? WHERE id = ?", (stored, row[0]))
            self._db.execute("DELETE FROM sessions WHERE user_id = ?", (row[0],))
        return True

    def has(self, name: str) -> bool:
        with self._lock:
            return self._db.execute("SELECT 1 FROM users WHERE name = ?", (name,)).fetchone() is not None

    def remove(self, name: str) -> bool:
        with self._lock, self._db:
            # Their unused invites go with them: an invite must not outlive the admin who made it.
            self._db.execute("DELETE FROM invites WHERE made_by = (SELECT id FROM users WHERE name = ?)", (name,))
            return self._db.execute("DELETE FROM users WHERE name = ?", (name,)).rowcount > 0

    def people(self) -> list[User]:
        with self._lock:
            rows = self._db.execute("SELECT id, name, admin FROM users ORDER BY name").fetchall()
        return [User(i, n, bool(a)) for i, n, a in rows]

    # ---- sessions ----
    def sign_in(self, name: str, password: str, now: float) -> str | None:
        """A new session token when the name and password are right, otherwise None."""
        with self._lock:
            row = self._db.execute("SELECT id, password FROM users WHERE name = ?", (name,)).fetchone()
        if not password_matches(password, row[1] if row else _NOBODY) or row is None:
            return None
        fresh = hash_password(password) if is_outdated(row[1]) else None  # the password is known only now
        with self._lock, self._db:
            if fresh is not None:
                self._db.execute("UPDATE users SET password = ? WHERE id = ?", (fresh, row[0]))
            return self._new_session(row[0], now)

    def _new_session(self, user_id: int, now: float) -> str:
        """Call with the lock held, inside a transaction."""
        token = secrets.token_urlsafe(32)
        self._db.execute("DELETE FROM sessions WHERE expires < ?", (now,))
        self._db.execute("INSERT INTO sessions (token_hash, user_id, expires) VALUES (?, ?, ?)",
                         (_token_hash(token), user_id, now + SESSION_SECONDS))
        return token

    # ---- invites: how a friend gets an account without the command line ----
    def invite(self, now: float, made_by: int | None = None) -> str:
        """A new invite: good once, for a week. Returned here and nowhere else."""
        token = secrets.token_urlsafe(32)
        with self._lock, self._db:
            self._db.execute("DELETE FROM invites WHERE expires < ?", (now,))
            if self._db.execute("SELECT COUNT(*) FROM invites").fetchone()[0] >= MAX_OPEN_INVITES:
                raise ValueError(f"there are already {MAX_OPEN_INVITES} unused invites; they run out after a week")
            self._db.execute("INSERT INTO invites (token_hash, expires, made_by) VALUES (?, ?, ?)",
                             (_token_hash(token), now + INVITE_SECONDS, made_by))
        return token

    def invite_open(self, token: str, now: float) -> bool:
        with self._lock:
            return self._db.execute("SELECT 1 FROM invites WHERE token_hash = ? AND expires > ?",
                                    (_token_hash(token), now)).fetchone() is not None

    def join(self, token: str, name: str, password: str, now: float) -> str:
        """Uses an invite to make an ordinary account and signs it in: returns the session token.
        InviteGone if the invite is no good; ValueError if the name or password is."""
        if not self.invite_open(token, now):  # before the costly hashing, so a guessed invite costs nothing
            raise InviteGone
        name = checked_name(name)
        if not MIN_PASSWORD <= len(password) <= MAX_PASSWORD:
            raise ValueError(f"a password is {MIN_PASSWORD}–{MAX_PASSWORD} characters")
        if self.has(name):  # before the costly hashing: a taken name must not cost a hash each try
            raise ValueError(NAME_UNUSABLE)
        stored = hash_password(password)
        with self._lock, self._db:  # one transaction: the invite is spent only if the account is made
            spent = self._db.execute("DELETE FROM invites WHERE token_hash = ? AND expires > ?",
                                     (_token_hash(token), now)).rowcount
            if spent != 1:
                raise InviteGone
            try:
                user_id = self._db.execute("INSERT INTO users (name, password, admin) VALUES (?, ?, 0)",
                                           (name, stored)).lastrowid
            except sqlite3.IntegrityError as exc:  # taken between the check above and here
                raise ValueError(NAME_UNUSABLE) from exc
            return self._new_session(user_id, now)

    def open_invites(self, now: float) -> list[tuple[float, str | None]]:
        """(when it runs out, who made it) for each unused invite; None means the command line."""
        with self._lock:
            return self._db.execute(
                "SELECT i.expires, u.name FROM invites i LEFT JOIN users u ON u.id = i.made_by "
                "WHERE i.expires > ? ORDER BY i.expires", (now,)).fetchall()

    def revoke_invites(self) -> int:
        """Makes every unused invite worthless. Returns how many there were."""
        with self._lock, self._db:
            return self._db.execute("DELETE FROM invites").rowcount

    def user_for(self, token: str | None, now: float) -> User | None:
        if not token:
            return None
        with self._lock:
            row = self._db.execute(
                "SELECT u.id, u.name, u.admin FROM sessions s JOIN users u ON u.id = s.user_id "
                "WHERE s.token_hash = ? AND s.expires > ?", (_token_hash(token), now)).fetchone()
        return User(row[0], row[1], bool(row[2])) if row else None

    def sign_out(self, token: str | None) -> None:
        if token:
            with self._lock, self._db:
                self._db.execute("DELETE FROM sessions WHERE token_hash = ?", (_token_hash(token),))

    # ---- what a person has saved ----
    def saved(self, user_id: int) -> dict:
        with self._lock:
            row = self._db.execute("SELECT saved FROM users WHERE id = ?", (user_id,)).fetchone()
        try:
            data = json.loads(row[0]) if row else {}
        except ValueError:
            return {}
        return data if isinstance(data, dict) else {}

    def save(self, user_id: int, key: str, value: object) -> None:
        merged = {**self.saved(user_id), key: value}
        with self._lock, self._db:
            self._db.execute("UPDATE users SET saved = ? WHERE id = ?", (json.dumps(merged), user_id))

    # ---- settings for the whole installation ----
    def app_setting(self, key: str) -> str | None:
        with self._lock:
            row = self._db.execute("SELECT value FROM app_settings WHERE key = ?", (key,)).fetchone()
        return row[0] if row else None

    def set_app_setting(self, key: str, value: str) -> None:
        with self._lock, self._db:
            self._db.execute("INSERT INTO app_settings (key, value) VALUES (?, ?) "
                             "ON CONFLICT(key) DO UPDATE SET value = excluded.value", (key, value))

    def close(self) -> None:
        with self._lock:
            self._db.close()


def _read_password(path: Path | None) -> str:
    if path is not None:
        return path.read_text(encoding="utf-8").strip()
    first = getpass.getpass("Password: ")
    if first != getpass.getpass("Again: "):
        raise ValueError("the two passwords differ")
    return first


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(description="Accounts for the blipwatch page.")
    parser.add_argument("--db", default=os.getenv("BLIPWATCH_DB", "data/blipwatch.db"))
    commands = parser.add_subparsers(dest="command", required=True)
    add = commands.add_parser("add", help="make an account (asks for a password)")
    add.add_argument("name")
    add.add_argument("--admin", action="store_true", help="may switch military blips on")
    add.add_argument("--password-file", type=Path, help="read the password from this file instead of asking")
    passwd = commands.add_parser("passwd", help="give an account a new password (asks for it)")
    passwd.add_argument("name")
    passwd.add_argument("--password-file", type=Path, help="read the password from this file instead of asking")
    commands.add_parser("invite", help="make an invite link: one friend, one week")
    invites = commands.add_parser("invites", help="show the unused invites")
    invites.add_argument("--revoke-all", action="store_true", help="make every unused invite worthless")
    commands.add_parser("list", help="show the accounts")
    remove = commands.add_parser("remove", help="delete an account and what it saved")
    remove.add_argument("name")
    args = parser.parse_args(argv)
    accounts = Accounts(args.db)
    try:
        if args.command == "add":
            name = checked_name(args.name)  # before asking for a password: a bad name should cost nothing
            accounts.add(name, _read_password(args.password_file), args.admin)
            print(f"account {name} made" + (" (admin)" if args.admin else "")
                  + ". The page now asks people to sign in before they change anything.")
        elif args.command == "invite":
            base = os.getenv("BLIPWATCH_PUBLIC_URL", "").strip() or "http://127.0.0.1:8377/"
            print(f"{base}#invite={accounts.invite(time.time())}")
            print("Send it to one person. It works once and runs out in a week.", file=sys.stderr)
        elif args.command == "invites":
            if args.revoke_all:
                print(f"{accounts.revoke_invites()} unused invite(s) revoked.")
            else:
                found = accounts.open_invites(time.time())
                print("\n".join(f"runs out {time.strftime('%Y-%m-%d %H:%M', time.localtime(expires))}, made by "
                                f"{maker or 'the command line'}" for expires, maker in found) or "no unused invites")
        elif args.command == "passwd":
            name = checked_name(args.name)
            if not accounts.has(name):  # before asking: a wrong name should cost nothing
                print(f"no account called {name}", file=sys.stderr)
                return 1
            accounts.set_password(name, _read_password(args.password_file))
            print(f"new password set for {name}. Anyone signed in as {name} has been signed out.")
        elif args.command == "remove":
            if not accounts.remove(normal_name(args.name)):
                print(f"no account called {args.name}", file=sys.stderr)
                return 1
            left = accounts.count()
            print(f"account {args.name} removed." + ("" if left else " No accounts left: the page is open again."))
        else:
            people = accounts.people()
            print("\n".join(f"{p.name}{' (admin)' if p.admin else ''}" for p in people) or "no accounts: the page is open")
    except (ValueError, OSError) as exc:
        print(str(exc), file=sys.stderr)
        return 1
    finally:
        accounts.close()
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
