from blipwatch.coast import coast_km


def test_the_packaged_coastline_loads_and_is_in_git():
    """It was once ignored by git ("data/" matched it too), so a clone had no coastline and the map failed."""
    import json
    import shutil
    import subprocess
    from pathlib import Path

    from blipwatch import shared
    from blipwatch.coast import coast_km as km

    lines = json.loads(shared.coastline_text())["lines"]
    assert len(lines) > 100
    assert km(60.0, 19.0) < 10 and km(58.0, 20.0) == 15.0  # the Åland Sea; the open Baltic (capped)
    root = Path(__file__).parent.parent
    if (root / ".git").exists() and shutil.which("git"):
        tracked = subprocess.run(["git", "ls-files", "shared"], cwd=root, capture_output=True, text=True)
        assert "shared/coastline_nordic.json" in tracked.stdout.split()
