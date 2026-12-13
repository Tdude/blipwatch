import pytest

from blipwatch import accounts


@pytest.fixture(autouse=True)
def cheap_passwords(monkeypatch):
    """The real cost (2^17) takes a third of a second per password; tests use the smallest allowed."""
    monkeypatch.setattr(accounts, "SCRYPT_LOG_N", accounts.MIN_LOG_N)
