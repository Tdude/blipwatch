from blipwatch.bench import alert_volume, make_cases, read_cases, score
from blipwatch.flow import FlowGrid
from blipwatch.picture import Blip, Position
from blipwatch.reader import split_verdict

NOW = 10_000.0


def ship(i, status="under way", speed=20.0, category="cargo", age=10.0, lat=58.9):
    return Blip(f"ship:{i}", "ship", f"S{i}", category, lat + i * 0.01, 20.5, speed, 90.0, NOW - age, status=status)


def fleet():
    moving = [ship(i) for i in range(12)]
    berthed = [ship(100 + i, status="moored", speed=0.0) for i in range(4)]
    return moving + berthed + [ship(200, category="pilot"), ship(201, category="pilot")]


def busy_grid(blips):
    grid = FlowGrid()
    for blip in blips:
        for n in range(25):
            grid.add(f"ship:x{n}", "cargo", Position(blip.lat, blip.lon, 20.0, 90.0, n * 400.0))
    return grid


def test_split_verdict():
    assert split_verdict("Verdict: glitch\n\nThe speed is wrong.") == ("glitch", "The speed is wrong.")
    assert split_verdict("**Verdict:** Look.\nTwo ships.") == ("look", "Two ships.")
    assert split_verdict("A ship went fast.") == (None, "A ship went fast.")


def test_alert_volume_counts_and_status():
    rows = {r["rule"]: r for r in alert_volume([ship(1, speed=70.0), ship(2, status="moored", age=2000.0), ship(3)], NOW)}
    assert rows["faster than 60 km/h"]["flagged"] == 1 and rows["faster than 80 km/h"]["flagged"] == 0
    assert rows["silent for 30 min"]["moored"] == 1 and rows["silent for 60 min"]["flagged"] == 0
    assert rows["named 'my granny'"]["flagged"] == 0


def test_cases_are_repeatable_and_carry_their_fault():
    blips = fleet()
    grid = busy_grid(blips[:12])
    cases = make_cases(blips, grid, NOW, per_kind=2, seed=7)
    assert cases == make_cases(blips, grid, NOW, per_kind=2, seed=7)
    by_kind = {c.kind: c for c in cases}
    assert len(cases) == 12 and len(by_kind) == 6
    assert "not physically possible" in " ".join(by_kind["impossible speed"].facts)
    assert "receivers do cover this spot" in " ".join(by_kind["silent while under way on a busy lane"].facts)
    assert "status set by the crew: moored" in " ".join(by_kind["silent at a berth or anchorage"].facts)
    assert "matched no rule" in " ".join(by_kind["nothing odd (my granny)"].facts)
    assert "A pilot going aboard or leaving" in " ".join(by_kind["pilot boat alongside"].facts)
    assert "first guess from the two kinds: none" in " ".join(by_kind["two cargo ships together far out"].facts)


class AlwaysRoutine:
    name = "always-routine"

    def complete(self, messages):
        return "Verdict: routine\nNothing here stands out."


def test_score_counts_misses_and_false_alarms():
    blips = fleet()
    results = read_cases(AlwaysRoutine(), make_cases(blips, busy_grid(blips[:12]), NOW, per_kind=2, seed=7))
    s = score(results)
    assert (s["cases"], s["right"], s["false_alarms"], s["missed"], s["odd_cases"], s["no_verdict"]) == (12, 6, 0, 4, 4, 0)
    assert s["by_kind"]["impossible speed"] == {"right": 0, "of": 2, "expected": "glitch"}
