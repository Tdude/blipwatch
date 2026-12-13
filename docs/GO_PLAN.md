# blipwatch in Go: plan (draft, 2026-12-11)

Decided in D39–D66. **Every step is done** (D42–D44, D46, D47, D49–D52, D55, D56, D59). Run it: `go run ./cmd/blipwatch`.

## 1. What carries over, and what is built anew

| Carries over unchanged | Built anew |
|---|---|
| The decisions (D1 onwards) | Feed fetching and keeping (section 4) |
| The page: HTML, CSS, JavaScript, coastline file | Storage: one SQLite file (section 5) |
| The web API: same addresses, same answers | |
| The settings (`BLIPWATCH_…`, `BARENTSWATCH_…`) | |
| The accounts file, so nobody has to join again | |
| The 156 tests, as the list of what must hold | |

The specification is checked two ways:

- **The tests**, rewritten in Go file by file (16 test files today).
- **Recorded answers.** The Python app is given a fixed input (an invented half hour, D42) and its API
  answers are saved in `testdata/golden/`. The Go app must give the same answers for the same input.
  This catches what the tests never thought to ask. Re-record with
  `uv run python scripts/record_answers.py`; `internal/golden` reads the files from Go.

## 2. Shape of the program

One binary, `blipwatch`, with sub-commands instead of today's seven scripts:
`blipwatch` (the server), `blipwatch user …`, and later `record`, `summary`, `flow`, `bench`.

```
cmd/blipwatch/        the entry point and sub-commands
internal/picture/     what is on the map right now
internal/rules/       what counts as odd (D10, D11)
internal/feeds/       one package per source: digitraffic, barents, adsb, weather
internal/keep/        the timetable and the kept answers for every feed (section 4)
internal/flow/        sums per map cell (D13)
internal/encounters/  close pairs (D16, D19)
internal/destinations/
internal/reader/      the AI explanation (D17, D18)
internal/store/       SQLite
internal/identity/    accounts, sessions and invites
internal/web/         routes, headers, the page (built into the binary)
```

Libraries, as few as today (four). Each is to be checked against its current documentation before use:

| Need | Candidate | Why |
|---|---|---|
| Web server and routes | Go's standard library | No framework needed for 20 routes |
| MQTT over WebSocket | Eclipse Paho for Go | The same project as today's Python client |
| SQLite | `modernc.org/sqlite` | Pure Go, so the binary stays one static file and builds for any platform |
| scrypt | `golang.org/x/crypto` | Must read today's `scrypt$17$salt$hash` |
| Merging identical requests | `golang.org/x/sync` (singleflight) | Section 4 |

## 3. Steps

Each step ends with something to look at, as in PLAN.md section 7. No step waits on a long measurement.

| Step | Delivers | Proof it works |
|---|---|---|
| 0. Ground (done, D42) | Go installed; the module and folders; Python's answers recorded for the fixed sample; one reading of the Python app's memory after an hour | `go test` runs; the recorded answers are in the repo |
| 1. An empty map (done, D43) | The binary serves the page, the coastline and `/api/about`, with the same security headers | The page opens from the Go binary: coast, no ships |
| 2. Finnish ships (done, D44) | The snapshot and the MQTT stream fill the picture; `/api/blips` | Ships move on the map; answers match the recording |
| 3. Rules (done, D46) | Rules, flags, the military switch, `/api/rules` | The same ships are flagged as in Python, side by side |
| 4. Accounts (done, D47) | The SQLite file as it is today; sign-in, invites, limits; `blipwatch user …` | A copy of the real accounts file: an existing password signs in |
| 5. Flow, encounters, destinations (done, D49) | The three views and their saved state | Side by side with Python for an hour: same lanes, same pairs |
| 6. Aircraft, Norwegian ships, the keeper (done, D50) | Section 4 in full | Calls to each source counted in a log, watched and unwatched |
| 7. Weather and the reader (done, D51, D52) | Paddling weather; `/api/explain` | The Paddling card and one explanation, in a browser |
| 8. (taken out, D48) | Sign-in through another site is not built | |
| 9. Release (D56) | A container from an empty base image; binaries for Mac, Linux, Windows; README for the Go version | Image size and memory measured against step 0; a stranger runs it from the README |
| 10. Switch (D59) | One setting picks the version; same port, data folder and volume | Both versions stay in the repository (D57) |
| 11. The offline tools (done, D55) | `record`, `summary`, `flow`, `bench` as sub-commands | Same numbers as the Python tools on the sample |

## 4. Feeds: asking as seldom as possible

Today: Finnish ships are pushed to us (no asking). Norwegian ships are asked for every 30 s, aircraft every
6 s per circle (seven circles, so each about every 40 s), weather is kept 15 and 30 minutes. Everything is
kept in memory only.

One part, the keeper, owns every question to the outside:

- **Each feed has one timetable, and visitors never cause a question.** A thousand visitors cost the
  sources the same as one. (True today for ships and aircraft; weather asks on demand.)
- **The picture is saved** every few minutes and read at start, so a restart shows a full map at once and
  does not ask for everything again.
- **Identical questions in flight are merged**, and when a source fails the last good answer is served,
  marked with its age.
- **The map answer is built once per tick** and the same bytes go to every visitor, with a tag so a
  browser that already has it gets "unchanged".
- **Conditional questions** ("only if changed since…") where a source supports them. Not checked per source.
- **Slower when nobody watches.** After some minutes without a visitor, aircraft and Norwegian ships are
  asked for less often, not stopped.

A correction to what was said before this plan: stopping the feeds when nobody watches was called the
largest saving. It is, but it has a price. The flow view, the encounters and the helicopter meetings are
built from what arrives, watched or not. Stopping would leave holes in the lanes and miss every meeting
that happens unwatched, and a ship we simply did not ask about could look like one that went silent.
So: slower, never stopped; the silence rule counts from when we last asked, not from the clock; and how
slow is a setting. Decided (D41): aircraft every 5 minutes and Norwegian ships every 2 when idle.

## 5. Storage

One SQLite file holds accounts, sessions, invites, settings, encounters, the saved picture and the flow
grid. Today the rules and the flow grid are separate JSON files; they are read once and moved in.
The tables for accounts stay exactly as they are, so the Go version opens today's file.
Postgres stays possible behind the same small interface (D16), and is not built.

## 6. Sign-in

Own accounts and one-time invite links, as today: same password format, same cookie, same limits (built
at step 4, D47). There is no sign-in through another site (D48).

## 7. Open source and selling

- The licence is MIT (D5), which allows selling. The limits are the sources' terms, not ours:
  Open-Meteo's free service is non-commercial (D30, unanswered), BarentsWatch runs on one person's
  credentials (D22), adsb.lol is ODbL. Whoever runs it brings their own keys, as today.
- The Go code lives in this repository beside the Python version, and both stay (D57).

## 8. Risks

| Risk | Handling |
|---|---|
| The two versions drift apart while both live | Behaviour changes wait for the switch, or land in both; the recorded answers show drift |
| A small difference in rounding or ordering breaks the page | The recorded answers are compared field by field, with a stated tolerance for positions |
| Go's memory gain is smaller than hoped | Measured at step 9 against step 0, and written down either way |
| Learning Go slows everything | Steps 1–3 are small on purpose; the first three packages have the simplest tests |
