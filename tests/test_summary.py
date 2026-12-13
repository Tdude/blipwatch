import gzip
import json

from blipwatch import summary
from blipwatch.feed import record_line


def loc(received, mmsi, when, lat=60.1, lon=25.1):
    return json.loads(record_line(received, "location", mmsi, {"lat": lat, "lon": lon, "time": when}))


def test_cell_of_gives_south_west_corner():
    assert summary.cell_of(60.31, 25.55) == (60.25, 25.5)
    assert summary.cell_of(-0.1, -0.1) == (-0.25, -0.25)


def test_valid_position_rejects_ais_not_available():
    assert summary.valid_position(60.0, 25.0)
    assert not summary.valid_position(91, 181)
    assert not summary.valid_position(None, 25.0)


def test_summarise_counts_vessels_intervals_and_cells():
    s = summary.summarise([loc(100, 1, 95), loc(110, 1, 105), loc(120, 2, 118), loc(125, 3, 120, lat=91, lon=181)])
    assert s.kinds["location"] == 4
    assert len(s.last_seen) == 3
    assert s.intervals == {"<=15s": 1}
    assert s.invalid_positions == 1
    assert s.cells[(60.0, 25.0)][0] == 3 and s.cells[(60.0, 25.0)][1] == {1, 2}
    assert summary.median_delay(s.delays) == 5


def test_summarise_finds_own_outage_and_disconnects():
    conn = {"r": 300.0, "k": "_conn", "m": None, "d": {"event": "disconnect", "detail": "x"}}
    s = summary.summarise([loc(100, 1, 99), conn, loc(1000, 1, 999)])
    assert s.own_gaps == [(100, 300.0), (300.0, 1000)]
    assert s.disconnects == 1


def test_ship_type_from_metadata():
    meta = {"r": 1.0, "k": "metadata", "m": 7, "d": {"type": 70}}
    assert summary.summarise([meta]).ship_types == {7: 70}


def test_read_records_skips_truncated_line(tmp_path):
    path = tmp_path / "ais-19700101T00.jsonl.gz"
    with gzip.open(path, "wt") as f:
        f.write('{"r":1,"k":"status","m":null,"d":{}}\n{"r":2,"k":"sta')
    assert [r["r"] for r in summary.read_records([path])] == [1]


def test_report_and_grid(tmp_path):
    s = summary.summarise([loc(0, 1, 0), loc(3600, 1, 3590)])
    text = summary.report(s)
    assert "positions/hour:    2" in text and "vessels seen:      1" in text
    summary.write_grid(s, tmp_path / "g.csv")
    assert (tmp_path / "g.csv").read_text().splitlines() == ["lat,lon,positions,vessels", "60.0,25.0,2,1"]
    assert summary.report(summary.Summary()) == "no records"


def test_coastline_is_packaged_and_nordic():
    lines = summary.coastline()
    assert len(lines) > 100
    assert all(3 <= lon <= 33 and 53 <= lat <= 72 for line in lines for lon, lat in line)
