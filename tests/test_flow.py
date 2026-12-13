import gzip

from fastapi.testclient import TestClient

from blipwatch import flow, live
from blipwatch.feed import record_line
from blipwatch.flow import FlowGrid, cell_index, group_of, sector_of, velocity
from blipwatch.picture import Picture, Position
from blipwatch.rules import RuleStore
from blipwatch.web.app import create_app


def pos(when, lat=60.0, lon=25.0, speed=20.0, course=90.0):
    return Position(lat, lon, speed, course, when)


def test_sector_and_velocity():
    assert [sector_of(c) for c in (0, 22.4, 22.5, 90, 180, 270, 359)] == [0, 0, 1, 2, 4, 6, 0]
    east, north = velocity(10, 90)
    assert round(east, 6) == 10 and round(north, 6) == 0


def test_groups():
    assert [flow.GROUPS[group_of(c)] for c in ("cargo", "tanker", "fast ferry", "tug")] == [
        "cargo", "tanker", "passenger", "other"]


def test_a_passage_is_counted_once_per_cell_and_direction():
    grid = FlowGrid()
    for when in (0, 10, 20):  # three reports inside the same cell, same heading
        grid.add("ship:1", "cargo", pos(when))
    grid.add("ship:1", "cargo", pos(30, lon=25.05))  # next cell east
    grid.add("ship:2", "cargo", pos(40, course=270))  # another ship the other way through the first cell
    view = grid.view()
    i, j = cell_index(60.0, 25.0)
    assert sorted(view["moving"]) == [[i, j, 2, 1, 20.0, 0.0, 0], [i, j, 6, 1, -20.0, -0.0, 0], [i, j + 1, 2, 1, 20.0, 0.0, 0]]
    assert view["positions"] == 5 and (view["since"], view["until"]) == (0, 40)


def test_waiting_is_counted_in_minutes():
    grid = FlowGrid()
    for when in (0, 30, 59, 60, 125, 190, 255, 320):  # a minute is counted once it has passed
        grid.add("ship:1", "tanker", pos(when, speed=0.0))
    assert grid.view()["dwell"] == [[*cell_index(60.0, 25.0), 5]]
    assert grid.view("cargo")["dwell"] == [] and grid.view("tanker")["dwell"][0][2] == 5


def test_a_ship_with_no_speed_reported_is_not_waiting():
    """Counted as waiting, a ship under way with a silent speed field left a trail of waiting dots (D64)."""
    from blipwatch.flow import CELL_LON

    grid = FlowGrid()
    for step in range(20):  # under way east through twenty cells, two reports in each, speed never given
        for when in (0, 70):
            grid.add("ship:1", "cargo", pos(step * 100 + when, lon=25.0 + step * CELL_LON, speed=None))
    for _ in range(2):  # moving, direction not given: neither a passage nor waiting
        grid.add("ship:2", "cargo", pos(5000, course=None))
    view = grid.view()
    assert view["dwell"] == [] and view["moving"] == []
    assert grid.around(60.0, 25.0)["waiting_minutes"] == 0


def test_a_slow_report_in_passing_is_not_a_waiting_place():
    from blipwatch.flow import SHOWN_DWELL_MINUTES

    grid = FlowGrid()
    grid.add("ship:1", "cargo", pos(0, speed=1.0))  # one slow report, then on its way: no minute was waited
    grid.add("ship:1", "cargo", pos(30))
    grid.add("ship:1", "cargo", pos(200, speed=1.0))  # slow again: the wait starts anew
    for when in (0, 60, 120, 180, 240):  # four minutes in another cell: counted, too few to draw
        grid.add("ship:2", "cargo", pos(when, lon=26.0, speed=1.0))
    assert grid.view()["dwell"] == []
    assert grid.around(60.0, 26.0)["waiting_minutes"] == 4
    grid.add("ship:2", "cargo", pos(300, lon=26.0, speed=1.0))
    assert [row[2] for row in grid.view()["dwell"]] == [SHOWN_DWELL_MINUTES]


def test_save_load_and_no_double_counting(tmp_path):
    grid = FlowGrid()
    grid.add("ship:1", "cargo", pos(100))
    path = tmp_path / "flow.json"
    grid.save(path)
    again = FlowGrid.load(path)
    assert again.dump() == grid.dump()
    again.add("ship:1", "cargo", pos(100))  # the same position replayed after a restart
    assert again.positions == 1
    again.add("ship:1", "cargo", pos(200, lon=25.05))
    assert again.positions == 2 and len(again.view()["moving"]) == 2


def test_load_tolerates_missing_and_broken_files(tmp_path):
    assert FlowGrid.load(tmp_path / "none.json").positions == 0
    (tmp_path / "bad.json").write_text('{"version": 99}')
    assert FlowGrid.load(tmp_path / "bad.json").positions == 0


def test_build_from_a_recording_skips_unknown_and_military(tmp_path):
    lines = [record_line(1, "metadata", 1, {"type": 70}), record_line(1, "metadata", 3, {"type": 35})]
    lines += [record_line(2, "location", m, {"lat": 60.0, "lon": 25.0, "sog": 10.0, "cog": 90, "time": 2})
              for m in (1, 2, 3)]
    with gzip.open(tmp_path / "ais-19700101T00.jsonl.gz", "wt") as f:
        f.write("\n".join(lines) + "\n")
    assert flow.build(tmp_path).positions == 1
    assert flow.build(tmp_path, show_military=True).positions == 2


def test_live_positions_feed_the_grid_and_the_endpoint(tmp_path):
    picture, grid = Picture(), FlowGrid()
    live.apply_vessels(picture, [{"mmsi": 1, "name": "A", "shipType": 80}])
    payload = b'{"lat": 60, "lon": 25, "sog": 10, "cog": 0, "time": 990}'
    live.apply_message(picture, "vessels-v2/1/location", payload, grid)
    live.apply_message(picture, "vessels-v2/2/location", payload, grid)  # type unknown: not counted
    web = TestClient(create_app(picture, RuleStore(tmp_path / "r.json"), flow=grid))
    assert web.get("/api/flow").json()["positions"] == 1
    assert len(web.get("/api/flow?group=tanker").json()["moving"]) == 1
    assert web.get("/api/flow?group=cargo").json()["moving"] == []
    assert web.get("/api/flow?group=spaceship").status_code == 422
