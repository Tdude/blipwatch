"""Record the live AIS feed to hourly gzip JSONL files (phase 0: learn the feed before building on it).

Usage:
    uv run blipwatch-record --hours 24            # writes data/raw/ais-YYYYMMDDTHH.jsonl.gz

The recorder's own connects and disconnects are written into the recording too, so a hole in the data
can later be told apart from a ship that went silent. Safe to stop with Ctrl-C and start again.
"""

from __future__ import annotations

import argparse
import gzip
import ssl
import sys
import time
from datetime import datetime, timezone
from pathlib import Path

import paho.mqtt.client as mqtt

from blipwatch import feed

FLUSH_SECONDS = 10
KEEPALIVE_SECONDS = 30
MAX_RECONNECT_DELAY = 60


def hour_file(directory: Path, when: float) -> Path:
    stamp = datetime.fromtimestamp(when, tz=timezone.utc).strftime("%Y%m%dT%H")
    return directory / f"ais-{stamp}.jsonl.gz"


class HourlyWriter:
    """Appends lines to the file of the current UTC hour; flushes every FLUSH_SECONDS."""

    def __init__(self, directory: Path) -> None:
        directory.mkdir(parents=True, exist_ok=True)
        self._directory = directory
        self._path: Path | None = None
        self._file = None
        self._flushed = 0.0
        self.lines = 0

    def write(self, line: str, when: float) -> None:
        path = hour_file(self._directory, when)
        if path != self._path:
            self.close()
            self._path, self._file = path, gzip.open(path, "at", encoding="utf-8")
        self._file.write(line + "\n")
        self.lines += 1
        if when - self._flushed >= FLUSH_SECONDS:
            self._file.flush()
            self._flushed = when

    def close(self) -> None:
        if self._file is not None:
            self._file.close()
            self._file = None


def make_client(writer: HourlyWriter, counts: dict[str, int]) -> mqtt.Client:
    def connection_event(event: str, detail: str) -> None:
        now = time.time()
        writer.write(feed.record_line(now, feed.CONNECTION, None, {"event": event, "detail": detail}), now)
        print(f"{datetime.now():%H:%M:%S} {event}: {detail}", file=sys.stderr, flush=True)

    def on_connect(client, userdata, flags, reason_code, properties=None) -> None:
        connection_event("connect", str(reason_code))
        if not reason_code.is_failure:
            client.subscribe(feed.SUBSCRIPTION)

    def on_disconnect(client, userdata, flags, reason_code, properties=None) -> None:
        connection_event("disconnect", str(reason_code))

    def on_message(client, userdata, message) -> None:
        now = time.time()
        line = feed.message_line(now, message.topic, message.payload)
        key = "ok" if line else "skipped"
        counts[key] = counts.get(key, 0) + 1
        if line:
            writer.write(line, now)

    client = mqtt.Client(mqtt.CallbackAPIVersion.VERSION2, transport="websockets")
    client.ws_set_options(path=feed.WS_PATH, headers={"Digitraffic-User": feed.user_header()})
    client.tls_set(cert_reqs=ssl.CERT_REQUIRED)
    client.reconnect_delay_set(min_delay=1, max_delay=MAX_RECONNECT_DELAY)
    client.on_connect, client.on_disconnect, client.on_message = on_connect, on_disconnect, on_message
    return client


def record(directory: Path, hours: float, report_every: float = 600) -> dict[str, int]:
    """Record for `hours` (or until interrupted); returns message counts."""
    writer, counts = HourlyWriter(directory), {}
    client = make_client(writer, counts)
    deadline = time.time() + hours * 3600
    try:
        client.connect(feed.HOST, feed.PORT, keepalive=KEEPALIVE_SECONDS)
    except OSError as exc:
        writer.close()
        raise RuntimeError(f"Could not reach {feed.HOST}:{feed.PORT}: {exc}") from exc
    client.loop_start()  # reconnects by itself; on_connect subscribes again
    try:
        while (left := deadline - time.time()) > 0:
            time.sleep(min(report_every, left))
            print(f"{datetime.now():%H:%M:%S} recorded {counts.get('ok', 0)} messages, "
                  f"skipped {counts.get('skipped', 0)}", file=sys.stderr, flush=True)
    except KeyboardInterrupt:
        print("stopping", file=sys.stderr)
    finally:
        client.loop_stop()
        client.disconnect()
        writer.close()
    return counts


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    parser.add_argument("--hours", type=float, default=24.0)
    parser.add_argument("--out", type=Path, default=Path("data/raw"))
    args = parser.parse_args(argv)
    if args.hours <= 0:
        parser.error("--hours must be positive")
    try:
        counts = record(args.out, args.hours)
    except RuntimeError as exc:
        print(exc, file=sys.stderr)
        return 1
    print(f"done: {counts.get('ok', 0)} messages in {args.out}. {feed.ATTRIBUTION}")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
