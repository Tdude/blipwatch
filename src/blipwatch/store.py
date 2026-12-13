"""Where finished encounters are kept. SQLite by default: one file, nothing to install.

The app only uses the two methods of `EventStore`, so another database (Postgres for a shared installation)
is a second class with the same two methods. Only SQLite exists today (docs/DECISIONS.md D16).
"""

from __future__ import annotations

import json
import sqlite3
import threading
from pathlib import Path
from typing import Protocol

from blipwatch.encounters import Encounter

SCHEMA = """
CREATE TABLE IF NOT EXISTS encounters (
    id INTEGER PRIMARY KEY,
    started REAL NOT NULL,
    ended REAL NOT NULL,
    a_id TEXT NOT NULL,
    b_id TEXT NOT NULL,
    detail TEXT NOT NULL  -- the encounter as JSON, as the page shows it
);
CREATE INDEX IF NOT EXISTS encounters_ended ON encounters (ended);
"""


class EventStore(Protocol):
    def add(self, encounter: Encounter) -> None: ...

    def recent(self, limit: int = 30) -> list[dict]: ...


class SQLiteStore:
    def __init__(self, path: Path | str) -> None:
        if str(path) != ":memory:":
            Path(path).parent.mkdir(parents=True, exist_ok=True)
        self._lock = threading.Lock()  # one connection shared by the checker thread and web requests
        self._db = sqlite3.connect(str(path), check_same_thread=False)
        with self._lock, self._db:
            self._db.executescript(SCHEMA)

    def add(self, encounter: Encounter) -> None:
        row = (encounter.started, encounter.last, encounter.a.id, encounter.b.id, json.dumps(encounter.as_dict()))
        with self._lock, self._db:
            self._db.execute("INSERT INTO encounters (started, ended, a_id, b_id, detail) VALUES (?, ?, ?, ?, ?)", row)

    def recent(self, limit: int = 30) -> list[dict]:
        with self._lock:
            rows = self._db.execute("SELECT detail FROM encounters ORDER BY ended DESC LIMIT ?",
                                    (max(1, min(limit, 200)),)).fetchall()
        return [json.loads(detail) for (detail,) in rows]

    def close(self) -> None:
        with self._lock:
            self._db.close()
