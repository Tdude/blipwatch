from blipwatch.picture import MAX_AGE_SECONDS, Picture, Position, ship_category, ship_position


def pos(when=1000.0, lat=60.0, lon=25.0):
    return Position(lat, lon, 10.0, 90.0, when)


def test_ship_position_converts_knots_and_drops_not_available():
    p = ship_position({"lat": 60.1, "lon": 25.2, "sog": 10.0, "cog": 104.4, "time": 5})
    assert (p.lat, p.lon, p.speed_kmh, p.course, p.time) == (60.1, 25.2, 18.5, 104.4, 5.0)
    na = ship_position({"lat": 60.1, "lon": 25.2, "sog": 102.3, "cog": 360, "time": 5})
    assert na.speed_kmh is None and na.course is None
    assert ship_position({"lat": 60.1, "lon": 25.2, "sog": 102.2, "time": 5}).speed_kmh is None


def test_ship_position_rejects_bad_input():
    assert ship_position({"lat": 91, "lon": 181, "time": 5}) is None
    assert ship_position({"lat": "60", "lon": 25, "time": 5}) is None
    assert ship_position({"lat": 60, "lon": 25}) is None


def test_categories():
    assert [ship_category(t) for t in (70, 79, 80, 60, 52, 35, 37, 0, None)] == [
        "cargo", "cargo", "tanker", "passenger", "tug", "military", "pleasure", "other", "other"]


def test_blip_needs_a_known_type_before_it_is_shown():
    picture = Picture()
    picture.set_ship_position(1, pos())
    assert picture.snapshot(1000) == []
    picture.set_ship_info(1, " NOVAM ", 80)
    (blip,) = picture.snapshot(1000)
    assert (blip.id, blip.name, blip.category, blip.speed_kmh) == ("ship:1", "NOVAM", "tanker", 10.0)


def test_military_is_dropped_and_its_positions_are_not_stored():
    picture = Picture()
    picture.set_ship_position(7, pos())
    picture.set_ship_info(7, "GREY SHIP", 35)
    picture.set_ship_position(7, pos(1010))
    assert picture.snapshot(1010) == []
    assert picture._positions == {} and picture._info == {}


def test_admin_switch_shows_military():
    picture = Picture(show_military=True)
    picture.set_ship_info(7, "GREY SHIP", 35)
    picture.set_ship_position(7, pos())
    assert [b.category for b in picture.snapshot(1000)] == ["military"]


def test_older_position_does_not_replace_newer_and_stale_blips_leave():
    picture = Picture()
    picture.set_ship_info(1, "A", 70)
    picture.set_ship_position(1, pos(2000, lat=61.0))
    picture.set_ship_position(1, pos(1500, lat=59.0))
    assert picture.snapshot(2000)[0].lat == 61.0
    assert picture.snapshot(2000 + MAX_AGE_SECONDS + 1) == []


def test_navigational_status():
    base = {"lat": 60.0, "lon": 25.0, "time": 5}
    assert [ship_position({**base, "navStat": n}).status for n in (5, 1, 0, 8)] == ["moored", "anchored", "under way", "under way"]
    assert ship_position(base).status == "" and ship_position({**base, "navStat": 15}).status == ""


def test_a_ship_neither_seen_nor_heard_of_for_a_day_is_forgotten_altogether():
    from blipwatch.picture import FORGET_SECONDS, MILITARY_SHIP_TYPE

    def sizes(p):
        return len(p._positions), len(p._info), len(p._destinations), len(p._blocked), len(p._unseen_since)

    picture = Picture()
    picture.set_ship_info(1, "GONE", 70, "HELSINKI")
    picture.set_ship_position(1, Position(60.0, 20.0, None, None, 0.0))
    picture.set_ship_info(2, "GREY", MILITARY_SHIP_TYPE, "HELSINKI")  # hidden: nothing is kept but its number
    picture.set_ship_info(3, "NAME ONLY", 70, "HELSINKI")
    assert sizes(picture) == (1, 2, 2, 1, 0)
    picture.snapshot(MAX_AGE_SECONDS + 1)  # the position ages out; the name is kept for a ship that comes back
    assert sizes(picture) == (0, 2, 2, 1, 3)
    picture.set_ship_position(1, Position(60.0, 20.0, None, None, MAX_AGE_SECONDS + 10))
    (back,) = picture.snapshot(MAX_AGE_SECONDS + 20)
    assert (back.name, back.destination) == ("GONE", "HELSINKI")
    later = 2 * MAX_AGE_SECONDS + 100
    picture.snapshot(later)  # ship 1 is gone from the map again; its wait starts here
    picture.set_ship_info(3, "NAME ONLY", 70)  # still heard of: its wait starts again
    picture.snapshot(later + 1)
    picture.snapshot(MAX_AGE_SECONDS + 1 + FORGET_SECONDS + 10)
    assert sizes(picture) == (0, 2, 2, 0, 2)  # the hidden ship is forgotten, the two others not yet
    picture.snapshot(later + 1 + FORGET_SECONDS + 10)
    assert sizes(picture) == (0, 0, 0, 0, 0)
