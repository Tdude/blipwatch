import json

from blipwatch import feed


def test_parse_topic_location_and_metadata():
    assert feed.parse_topic("vessels-v2/230151360/location") == (230151360, "location")
    assert feed.parse_topic("vessels-v2/230201420/metadata") == (230201420, "metadata")


def test_parse_topic_status_has_no_vessel():
    assert feed.parse_topic("vessels-v2/status") == (None, "status")


def test_parse_topic_rejects_unknown():
    assert feed.parse_topic("vessels-v2/abc/location") is None
    assert feed.parse_topic("vessels-v2/230151360/locations") is None
    assert feed.parse_topic("other/1/location") is None
    assert feed.parse_topic("vessels-v2") is None


def test_message_line_is_compact_json():
    line = feed.message_line(1797004896.1234, "vessels-v2/230151360/location", b'{"lat": 60.3, "lon": 25.5}')
    assert json.loads(line) == {"r": 1797004896.123, "k": "location", "m": 230151360, "d": {"lat": 60.3, "lon": 25.5}}
    assert " " not in line


def test_message_line_skips_bad_payloads():
    assert feed.message_line(1.0, "vessels-v2/1/location", b"not json") is None
    assert feed.message_line(1.0, "vessels-v2/1/location", b"[1, 2]") is None
    assert feed.message_line(1.0, "vessels-v2/1/unknown", b"{}") is None
