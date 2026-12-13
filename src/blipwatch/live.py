"""Fill the live picture: one REST call for an instant start, then the MQTT stream.

The REST snapshot gives every vessel's name, type and latest position at once, so the map is full when the
page opens and the military filter (picture.py) knows each vessel's type before it is shown.
"""

from __future__ import annotations

import json
import ssl
import sys

import httpx
import paho.mqtt.client as mqtt

from blipwatch import feed
from blipwatch.flow import FlowGrid
from blipwatch.picture import Picture, ship_position

REST = f"https://{feed.HOST}/api/ais/v1"
TIMEOUT_SECONDS = 30


def apply_vessels(picture: Picture, vessels: list) -> int:
    """REST `/vessels` rows -> names and types. Returns how many were usable."""
    usable = [v for v in vessels if isinstance(v, dict) and isinstance(v.get("mmsi"), int)]
    for vessel in usable:
        picture.set_ship_info(vessel["mmsi"], vessel.get("name"), vessel.get("shipType"), vessel.get("destination"))
    return len(usable)


def apply_locations(picture: Picture, collection: dict) -> int:
    """REST `/locations` GeoJSON -> positions. Returns how many were usable."""
    count = 0
    for feature in collection.get("features", []) if isinstance(collection, dict) else []:
        try:
            lon, lat = feature["geometry"]["coordinates"][:2]
            props = feature["properties"]
            data = {"lat": lat, "lon": lon, "sog": props.get("sog"), "cog": props.get("cog"), "navStat": props.get("navStat"),
                    "time": props["timestampExternal"] / 1000}
            mmsi = feature["mmsi"]
        except (KeyError, TypeError, ValueError):
            continue
        position = ship_position(data)
        if position is not None and isinstance(mmsi, int):
            picture.set_ship_position(mmsi, position)
            count += 1
    return count


def seed(picture: Picture) -> tuple[int, int]:
    """Load names, types and latest positions over REST. Raises RuntimeError when the service is unreachable."""
    headers = {"Digitraffic-User": feed.user_header(), "Accept-Encoding": "gzip"}
    try:
        with httpx.Client(headers=headers, timeout=TIMEOUT_SECONDS) as client:
            vessels = client.get(f"{REST}/vessels").raise_for_status().json()
            locations = client.get(f"{REST}/locations").raise_for_status().json()
    except (httpx.HTTPError, ValueError) as exc:
        raise RuntimeError(f"Could not load the starting picture from {REST}: {exc}") from exc
    return apply_vessels(picture, vessels), apply_locations(picture, locations)


def apply_message(picture: Picture, topic: str, payload: bytes, flow: FlowGrid | None = None) -> None:
    parsed = feed.parse_topic(topic)
    if parsed is None or parsed[0] is None:
        return
    mmsi, kind = parsed
    try:
        data = json.loads(payload)
    except (ValueError, UnicodeDecodeError):
        return
    if not isinstance(data, dict):
        return
    if kind == feed.METADATA:
        picture.set_ship_info(mmsi, data.get("name"), data.get("type"), data.get("destination"))
    elif kind == feed.LOCATION and (position := ship_position(data)) is not None:
        picture.set_ship_position(mmsi, position)
        category = picture.category_of_ship(mmsi)
        if flow is not None and category is not None:
            flow.add(f"ship:{mmsi}", category, position)


def start_stream(picture: Picture, flow: FlowGrid | None = None) -> mqtt.Client:
    """Connect in a background thread; reconnects and re-subscribes by itself."""
    def on_connect(client, userdata, flags, reason_code, properties=None) -> None:
        print(f"feed: {reason_code}", file=sys.stderr, flush=True)
        if not reason_code.is_failure:
            client.subscribe(feed.SUBSCRIPTION)

    def on_disconnect(client, userdata, flags, reason_code, properties=None) -> None:
        print(f"feed lost: {reason_code}", file=sys.stderr, flush=True)

    client = mqtt.Client(mqtt.CallbackAPIVersion.VERSION2, transport="websockets")
    client.ws_set_options(path=feed.WS_PATH, headers={"Digitraffic-User": feed.user_header()})
    client.tls_set(cert_reqs=ssl.CERT_REQUIRED)
    client.reconnect_delay_set(min_delay=1, max_delay=60)
    client.on_connect, client.on_disconnect = on_connect, on_disconnect
    client.on_message = lambda c, u, message: apply_message(picture, message.topic, message.payload, flow)
    client.connect_async(feed.HOST, feed.PORT, keepalive=30)
    client.loop_start()
    return client
