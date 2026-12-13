"""The Digitraffic marine AIS feed (Fintraffic, CC BY 4.0): addresses, topics and the recorded line format.

Checked live 2026-12-11 (docs/DECISIONS.md D2): topics are `vessels-v2/<mmsi>/location`,
`vessels-v2/<mmsi>/metadata` and `vessels-v2/status` (a heartbeat every few seconds).
"""

from __future__ import annotations

import json
import os

HOST = "meri.digitraffic.fi"
PORT = 443
WS_PATH = "/mqtt"
ROOT = "vessels-v2"
SUBSCRIPTION = f"{ROOT}/#"
ATTRIBUTION = "Source: Fintraffic / digitraffic.fi, license CC 4.0 BY"

LOCATION, METADATA, STATUS = "location", "metadata", "status"
CONNECTION = "_conn"  # written by the recorder itself: its own connects and disconnects
KINDS = frozenset({LOCATION, METADATA, STATUS})


def user_header() -> str:
    """Value of the Digitraffic-User header the service asks clients to send (no personal data)."""
    return os.getenv("DIGITRAFFIC_USER", "ais-recorder/0.1")


def parse_topic(topic: str) -> tuple[int | None, str] | None:
    """`vessels-v2/230151360/location` -> (230151360, "location"); the status topic has no vessel."""
    parts = topic.split("/")
    if parts[0] != ROOT:
        return None
    if len(parts) == 2 and parts[1] == STATUS:
        return None, STATUS
    if len(parts) == 3 and parts[2] in (LOCATION, METADATA) and parts[1].isdigit():
        return int(parts[1]), parts[2]
    return None


def record_line(received: float, kind: str, mmsi: int | None, data: dict) -> str:
    """One compact JSON line: r = our receive time (epoch seconds), k = kind, m = MMSI, d = payload."""
    return json.dumps({"r": round(received, 3), "k": kind, "m": mmsi, "d": data},
                      separators=(",", ":"), ensure_ascii=False)


def message_line(received: float, topic: str, payload: bytes) -> str | None:
    """The line for one MQTT message, or None when the topic or payload is not what we expect."""
    parsed = parse_topic(topic)
    if parsed is None:
        return None
    try:
        data = json.loads(payload)
    except (ValueError, UnicodeDecodeError):
        return None
    if not isinstance(data, dict):
        return None
    mmsi, kind = parsed
    return record_line(received, kind, mmsi, data)
