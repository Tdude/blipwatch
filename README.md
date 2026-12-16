# blipwatch

*Pirates, UFOs and my granny: probably none of them.*

Funny remarks for the demo, but you get the hint? Plug in your own data and APIs, and the same rules and
AI reader can track luggage, road transports, stolen goods ("this should not move that fast") and more.
The AI does more than crack jokes: it filters and interprets data that would otherwise sit unread.

Watches live ships in the northern Baltic and aircraft over the Nordics, and flags the odd blips by rules
you set: too fast, gone quiet, in the wrong place. Each flag says what it probably means, which is usually
something dull.

One map with live ships and aircraft, rules you set in the page, a flow view of where ships travel and
wait, encounters (blips that stay close to each other at sea), paddling weather, and an AI reader that
explains a flag from stated facts and then guesses wildly.

A learning project about building tracking apps with AI. Comes in surprisingly handy when checking kayaking/boating weather around the coasts. Not for military use: military vessels and
aircraft are left out.

- Plan and phases: [docs/PLAN.md](docs/PLAN.md), and for the Go version [docs/GO_PLAN.md](docs/GO_PLAN.md)
- Why it is built this way: [docs/DECISIONS.md](docs/DECISIONS.md)

## Two versions, one app

blipwatch was written in Python first and then again in Go, as an exercise in doing the same thing twice.
Both are here, both work, and both show the same page. Pick one; you do not need the other.

| | Python | Go |
|---|---|---|
| You need | Python 3.12 and [uv](https://docs.astral.sh/uv/) | nothing to run a built program; [Go](https://go.dev/dl/) 1.27 to build one |
| What you get | a package with seven commands | one program of about 13 MB in the container, 19 MB from a plain `go build` |
| Container image | about 310 MB | 14–19 MB depending on the machine, with no shell in it |
| Memory with every feed on | 46–79 MB after a start, 125–150 MB after ten hours to a day and a half | 45–65 MB after a start, 100–160 MB after a day, not yet level |
| Where it lives | `src/`, `tests/`, `pyproject.toml`, `Dockerfile`, `compose.yaml` | `cmd/`, `internal/`, `assets.go`, `go.mod`, `go.Dockerfile`, `compose.go.yaml` |
| Only here | the coverage picture (`--plot`) | feeds asked less often when nobody is looking; the map kept across a restart |

They share the folder `shared/` (the page itself and the coastline), the documents, and their files:
the accounts database, the rules, the flow grid and recordings made by one are read by the other. The Go
tests compare its answers with answers recorded from the Python version (`testdata/golden`).
The memory figures are a handful of readings, not a study: Go starts lower, but after a day
or so the two are close, and Go was still creeping up.

Do not run both on the same `data/` folder at the same time: each saves the whole flow file, and both ask
the aircraft feed from your address, which has a limit.

## Install: Python

```bash
uv sync
uv run blipwatch                             # then open http://127.0.0.1:8377
uv run blipwatch-user add yourname --admin   # optional: an account (asks for a password)
```

With Docker: `docker compose up -d`, then open http://127.0.0.1:8377. Accounts:
`docker compose exec blipwatch blipwatch-user add NAME --admin`.

Tests: `uv run pytest`.

The page and the coastline are read from `shared/` in the clone. If you install the package somewhere else,
set `BLIPWATCH_SHARED` to that folder (the container does).

## Install: Go

```bash
go build -o blipwatch ./cmd/blipwatch
./blipwatch                                  # then open http://127.0.0.1:8377
./blipwatch user add yourname --admin        # optional: an account (asks for a password)
```

`scripts/release.sh` builds the program for Mac, Linux and Windows into `dist/`, with checksums. One of
those files is all another machine needs.

With Docker: `docker compose -f compose.go.yaml up -d --build`, then open http://127.0.0.1:8378 (its own
port and its own data, so it can run beside the Python one). To run it in place of the Python one, on the
same port and data, set `BLIPWATCH_DOCKERFILE=go.Dockerfile` and use plain `docker compose up -d --build`. Accounts:
`docker compose -f compose.go.yaml exec blipwatch /blipwatch user add NAME --admin`.

Tests: `go test ./...`.

## Clean one of them away

When you have settled on one, this removes what the other has installed or built in this folder:

```bash
scripts/clean.sh python          # shows what would go: .venv, the test and bytecode caches
scripts/clean.sh python --yes    # removes it
scripts/clean.sh go --yes        # the built program and dist/
```

Add `--docker` to also stop and remove that version's container and image. Your `data/` folder, `.env`
and Docker volumes are never touched, and neither is the source of either version.

## What it does

No key, no account, nothing else to install. Ships appear within seconds, aircraft within half a minute.
Click one for its details.

**Rules** decide what is odd. Each rule has a category, one condition and what a match probably means:
faster than a speed, silent for too long, inside or outside the area on screen, a name, or staying close
to another blip at sea. The same rules
fit other things you might track: a bike faster than 60 km/h is on a car; a bag inside the wrong country
took the wrong flight. Rules are saved in `data/rules.json`.

**Encounters** lists pairs that stay within 500 m of each other at least 2 km from the coast, with a first
guess at the dull explanation (a pilot going aboard, a tug assisting). Those with no guess are marked.
Encounters of ten minutes or more are kept in `data/blipwatch.db` (SQLite) when they end.

**What is this?** asks a language model to explain the selected blip or an encounter from a short list of
facts, which are shown under the answer. It needs a model running on your machine, for example
[Ollama](https://ollama.com) with `ollama pull gemma3:4b`; set `BLIPWATCH_LLM_MODEL` to use another (a larger
one reads noticeably better) and `BLIPWATCH_LLM_URL` for any OpenAI-compatible server. Without a model
everything else works.

The tag above the answer (data glitch, routine, worth a second look, too little to say) is decided by the
app's own rules, not by the model: in a test of 48 cases two local models did no better at that than always
answering "routine" (`docs/DECISIONS.md`, D18). The `bench` tool repeats the test on your own recording.
The text under the tag is the model's: what it states comes from the facts, and it is told to add a wild
guess or two, each as a question ("abducted by sentient seagulls?"). Small models do not always keep the two apart.

**Paddling** shows wind, waves, water temperature and sea level at spots around the Nordic coasts, or at any
place you pick, judged against limits you set ("wind at most 8 m/s"). The forecast is a model's, coarse near
the coast: a help for planning, not for navigation. Weather from Open-Meteo.com (CC BY 4.0, free for
non-commercial use). `BLIPWATCH_WEATHER=off` switches it off, and `BLIPWATCH_WEATHER=private` shows it only to
people who are signed in.

**Tail settings** (in the Layers card) change how the flow is drawn: a colour per kind of ship, tail length,
opacity, thickness and how many. They are kept in your browser, and in your account when signed in.

**Headed for** counts where crews say they are going, read from the free text they type. Pick a country
and each of its ships gets that country's flag and a short dashed pointer in its direction: intentions,
not routes. This is how
traffic to Germany, Poland and Denmark shows up although no open feed covers those waters.

**Flow** shows where ships travel (lanes with drifting particles) and where they wait (dots at ports and
anchorages). It starts empty and builds up while the app runs, saved in `data/flow.json`. To start from a
recording instead, stop the app and run the `flow` tool (see "Record and measure the feed").

## Accounts and friends

A fresh clone is open: anyone who can reach the page can change the rules. Add an account (see the install
sections; add `--admin` for the military switch) and from then on visitors only look, while each signed-in
person has their own rules and layers.

| | Python | Go |
|---|---|---|
| Add an account | `uv run blipwatch-user add NAME` | `blipwatch user add NAME` |
| New password | `blipwatch-user passwd NAME` | `blipwatch user passwd NAME` |
| Invite a friend | `blipwatch-user invite` | `blipwatch user invite` |
| List, remove | `blipwatch-user list`, `remove NAME` | `blipwatch user list`, `remove NAME` |

Signed in as an admin you can also press "Invite a friend" in the Account card and send the link to one
person. It works once, for a week.

**If others can reach it**, set `BLIPWATCH_REQUIRE_ACCOUNTS=1` (nobody may change anything until an account
exists) and, behind https, `BLIPWATCH_COOKIE_SECURE=1`; see `.env.example`.

## Norwegian ships (optional, free account)

The ship feed that needs no key covers the northern Baltic only. BarentsWatch, the Norwegian authorities'
open data service, adds every ship in Norwegian waters, but asks you to register:

1. Make a user at <https://www.barentswatch.no/minside/> and sign in.
2. Under "Developer access" open **AIS API** ("show more"), then "New client" under "My clients". Give it a
   name and choose a password: that password is the client secret. The client id is your e-mail address, a
   colon and the name, for example `you@example.com:blipwatch`. (A "BarentsWatch API" client will not work
   for ships; it is a different kind.) Do not ask for "extended AIS": the open access is what the app uses.
3. Copy `.env.example` to `.env` and fill in `BARENTSWATCH_CLIENT_ID` and `BARENTSWATCH_CLIENT_SECRET`.
4. Start with the settings: Python `uv run --env-file .env blipwatch` (check the account first with
   `uv run --env-file .env blipwatch-barents`); Go `set -a; . ./.env; set +a; ./blipwatch`. Docker reads
   `.env` by itself.

The data is free under the Norwegian Licence for Open Government Data; the page then shows the credit
"Data delivered by BarentsWatch". Their terms ask you to contact them before using it on a high-traffic
site. Fishing vessels under 15 m and leisure craft under 45 m are not included.

## Settings

Environment variables, listed with comments in `.env.example`. Both versions read the same names.

| Setting | Default | What it does |
|---|---|---|
| `BLIPWATCH_PORT`, `BLIPWATCH_HOST` | 8377, 127.0.0.1 | Where the page is served |
| `BLIPWATCH_DB`, `BLIPWATCH_RULES`, `BLIPWATCH_FLOW` | files in `data/` | Where accounts and encounters, rules and the flow grid are kept |
| `BLIPWATCH_PLANES=0` | on | Leaves aircraft out |
| `BLIPWATCH_PLANES_PER_DAY` | 500 | Questions to the aircraft feed in a day, most of them between 07 and 22 Swedish time; 500 is what adsb.lol allows without a key |
| `BLIPWATCH_ADSB_KEY` | none | A key from adsb.lol, which allows more: raise the number above to match |
| `BLIPWATCH_WEATHER` | `on` | `private` shows paddling weather to signed-in people only, `off` to nobody |
| `BLIPWATCH_SHOW_MILITARY=1` | off | Lets an admin switch military vessels and aircraft into the picture |
| `BLIPWATCH_LLM_MODEL`, `BLIPWATCH_LLM_URL` | `gemma3:4b` on Ollama | The model the AI reader asks |
| `BLIPWATCH_LLM=0`, `BLIPWATCH_LLM_KEY` | on, none | Switches the reader off; a key for a hosted model |
| `BLIPWATCH_REQUIRE_ACCOUNTS`, `BLIPWATCH_COOKIE_SECURE`, `BLIPWATCH_COOKIE_PATH`, `BLIPWATCH_TRUSTED_PROXIES` | off | For an installation others can reach |
| `BLIPWATCH_PUBLIC_URL`, `BLIPWATCH_SHARE_IMAGE`, `BLIPWATCH_FRAME_ANCESTORS` | none | Link previews, and sites that may show the page in a frame |
| `DIGITRAFFIC_USER` | `ais-recorder/0.1` | The client name sent to the Finnish ship feed (no personal data) |
| `BLIPWATCH_IDLE_PLANES_SECONDS` (Go) | 300 | With nobody looking for five minutes, one round of aircraft questions takes at least this long |
| `BLIPWATCH_IDLE_NORWAY_SECONDS` (Go) | 120 | With nobody looking, Norwegian ships are asked for this often |
| `BLIPWATCH_USER_AGENT` (Go) | `flight-map/0.1` | How the program names itself to the aircraft feed |

In Go, setting only one of the two BarentsWatch values stops the start with a message; the Python version
runs without Norwegian ships and says nothing.

## Record and measure the feed

| | Python | Go |
|---|---|---|
| Record the ship feed to hourly files in `data/raw/` | `uv run blipwatch-record --hours 24` | `blipwatch record --hours 24` |
| Volume, vessels, intervals, own outages | `uv run blipwatch-summary data/raw` | `blipwatch summary data/raw` |
| The coverage grid as a table | `... --grid coverage.csv` | `... --grid coverage.csv` |
| The coverage grid as a picture | `uv run --group plot blipwatch-summary data/raw --plot coverage.png` | not there |
| Build the flow grid from a recording | `uv run blipwatch-flow data/raw` | `blipwatch flow data/raw` |
| What each threshold would flag; how well a model reads test cases | `uv run blipwatch-bench data/raw --models gemma3:4b` | `blipwatch bench data/raw --models gemma3:4b` |

No API key or registration is needed. The recorder reconnects by itself and writes its own connects and
disconnects into the recording, so a hole in the data can be told apart from a ship that went silent.
A recording made by one version is read by the other. The two `bench` tools make test cases of the same
kinds but not the same picks, so their model scores are close, not equal.

## Data sources

Ships: Fintraffic / digitraffic.fi, license CC 4.0 BY. The data is recorded and processed by this project.
Aircraft: adsb.lol contributors, ODbL.
The feed carries class A transponders only, with fishing vessels filtered out by the provider.
The coastline in the coverage plot is from Natural Earth (public domain).

## History

This repository starts at its first public commit. Earlier history is kept privately.

## Licence

MIT, see [LICENSE](LICENSE). The licence covers the code, not the data.
