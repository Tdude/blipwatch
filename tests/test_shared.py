import pytest

from blipwatch import shared


def test_the_shared_folder_is_found_from_a_clone_and_holds_the_page_and_the_coastline():
    assert (shared.page() / "index.html").is_file() and (shared.page() / "app.js").is_file()
    assert shared.folder().name == "shared" and '"lines"' in shared.coastline_text()[:200_000]


def test_an_installed_package_is_told_where_and_a_wrong_place_is_said_plainly(monkeypatch, tmp_path):
    monkeypatch.setenv(shared.VARIABLE, str(shared.folder()))
    assert (shared.page() / "style.css").is_file()
    monkeypatch.setenv(shared.VARIABLE, str(tmp_path))
    with pytest.raises(RuntimeError, match="BLIPWATCH_SHARED"):
        shared.folder()
