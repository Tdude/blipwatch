"""Where the files both versions of blipwatch share are: the page (HTML, CSS, JavaScript) and the coastline.

They live in `shared/` at the top of the repository, outside the Python package, because the Go version
builds them into its program from the same place (docs/DECISIONS.md D58). Running from a clone finds the
folder by itself. An installed package (the container) is told where with BLIPWATCH_SHARED.
"""

from __future__ import annotations

import os
from pathlib import Path

VARIABLE = "BLIPWATCH_SHARED"
PAGE = "page"
COASTLINE = "coastline_nordic.json"


def folder() -> Path:
    """The shared folder. Raises RuntimeError with what to do when it is not there."""
    named = os.getenv(VARIABLE, "").strip()
    found = Path(named) if named else Path(__file__).resolve().parents[2] / "shared"
    if not (found / PAGE / "index.html").is_file() or not (found / COASTLINE).is_file():
        raise RuntimeError(f"the page and the coastline were not found in {found}: run from a clone of the "
                           f"repository, or set {VARIABLE} to its shared/ folder")
    return found


def page() -> Path:
    return folder() / PAGE


def coastline_text() -> str:
    return (folder() / COASTLINE).read_text(encoding="utf-8")
