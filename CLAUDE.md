# blipwatch — working rules

A live map of ships and aircraft that flags the odd ones, plus paddling weather. A learning project and
an open-source showcase; nothing military, and no accusing a named ship of anything (label the behaviour).
Start with [README.md](README.md) and section 0 of [docs/PLAN.md](docs/PLAN.md).

## Audit trail — required

- Every decision gets one line in [docs/DECISIONS.md](docs/DECISIONS.md) in the same commit: its number,
  a title, and what was chosen.
- A decision that replaces an older one says so; the older line stays.
- Ideas that are not decided go in [docs/IDEAS.md](docs/IDEAS.md).

## Safety lines

- `.env` holds real credentials (the BarentsWatch client id and secret). Never print, quote or commit it.
- `/data/` (recordings, accounts, rules) is git-ignored and stays that way. `shared/` (the page and the
  coastline, used by both versions) is part of the app and is committed.
- Commit locally freely. Push or deploy only when asked.
- Feeds have terms: keep each credit line on the map, and check a new source's terms before using it.

## Workflow

- `uv run pytest` before and after a change; verify page changes in a browser.
- Run it: `uv run --env-file .env blipwatch` (port 8377), or `docker compose up -d`.
- Verdicts and thresholds are worked out in code; a language model only explains them (D18).
- Keep it simple and visible: something to look at after each step, no long measurement gates.
