"""The recorded answers in testdata/golden are the Go version's specification (D39, D42).

If this fails, the Python app's behaviour changed: re-record with `uv run python scripts/record_answers.py`,
look at the difference, and carry the change over to the Go version.
"""

import importlib.util
from pathlib import Path

ROOT = Path(__file__).resolve().parent.parent
GOLDEN = ROOT / "testdata" / "golden"


def load_recorder():
    spec = importlib.util.spec_from_file_location("record_answers", ROOT / "scripts" / "record_answers.py")
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


def test_recorded_answers_are_up_to_date(tmp_path):
    assert load_recorder().main(["--out", str(tmp_path)]) == 0
    kept = sorted(p.name for p in GOLDEN.iterdir())
    assert kept == sorted(p.name for p in tmp_path.iterdir())
    for name in kept:
        assert (tmp_path / name).read_text(encoding="utf-8") == (GOLDEN / name).read_text(encoding="utf-8"), name


def test_the_scenario_covers_what_it_claims():
    recorder = load_recorder()
    import json
    blips = {b["id"]: b for b in json.loads((GOLDEN / "blips.json").read_text())["blips"]}
    assert "ship:990000006" not in blips  # military
    assert f"ship:{recorder.NO_METADATA}" not in blips  # never said what it is
    flagged = {flag for blip in blips.values() for flag in blip["flags"]}
    assert flagged == {"too-fast", "gone-quiet", "met-at-sea", "my-granny"}
    encounters = json.loads((GOLDEN / "encounters.json").read_text())
    assert len(encounters["ongoing"]) == 1 and len(encounters["recent"]) == 1
