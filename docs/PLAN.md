# blipwatch: plan (draft, 2026-12-11)

*Pirates, UFOs and my granny: probably none of them.*

**Name.** `blipwatch`: a blip is the dot on a radar screen, for ships and aircraft alike, so the name
fits both and survives adding planes. "Pirates" is the sea view and "UFOs" the sky view inside it; the odd
blips are what it flags. No repository or account with this name existed on GitHub on 2026-12-11.
Rejected: `oddblips` (same meaning and also free, but harder to say), `pirate-tracker` (accuses real ships,
and does not fit aircraft), "bogey" (loaded).

**Scope.** The Baltic Sea, seen from Sweden.

A working open-source demo: clone, `docker compose up`, and within minutes see live ships on a map with
flagged oddities and plain-language explanations. The method is measure, calibrate, refuse when unsure,
on public data, so nobody needs to bring private data to see it work.

Status 2026-12-11: live ships with rules (D10–D12), the flow view (D13), aircraft (D15), encounters (D16), the AI reader (D17) and a first benchmark (D18)
are built. Helicopter meetings are in (D19). Accounts are in (D20). The Norwegian ship feed is optional, with one's own credentials (D22). Destinations (D23, D24) and tail settings (D25) are in. Ideas not yet planned are in [IDEAS.md](IDEAS.md).
Sections 2–4 and 6 are the first draft; where they differ, sections 7 and 10 and the decision log win.
Decisions are logged in [DECISIONS.md](DECISIONS.md).

## 0. Where things stand

Two versions exist and give the same answers: the Python one came first, the Go one followed
([GO_PLAN.md](GO_PLAN.md)). What exists is listed in the README; what was decided, in `DECISIONS.md`;
what is wished for, in `IDEAS.md`.

- **Feeds:** Finnish ships (open), Norwegian ships (with one's own BarentsWatch client), aircraft
  (adsb.lol), paddling weather (Open-Meteo).
- **Open points:** D30 (whether a public showcase counts as non-commercial use of Open-Meteo); D34 (no
  Danish or Swedish ships: there is no open live feed, and the sharing networks want a receiver of one's
  own); memory use of the Go version over many days.

## 1. What it shows

| Theme | What it really detects | Why it is interesting |
|---|---|---|
| Submarines | A ship stops transmitting inside good coverage and reappears elsewhere ("went dark") | Real field: dark-vessel detection |
| Ghost ships | Physically implausible movement: position jumps, impossible speed, identity conflicts | In practice sensor faults and spoofing |
| My granny | A watchlist entry that must never match | Negative control: every hit is a false alarm |
| UFOs (later) | The same detectors on aircraft | Second data source, same pipeline |

Rules for the public face:

- Label the behaviour ("silent for 6 h"), never the ship ("pirate"). The verdict is an obvious joke
  (a parrot rating), and the most likely dull explanation is shown beside it.
- Vessel names are hidden by default ("Cargo vessel #4821").
- No feature for following a named person's vessel or aircraft.
- The measured false-alarm rate is published on the page.

## 2. Data feeds (checked 2026-12-11)

| Feed                              | Licence                          | Access                                                                                                                               | Content and limits                                                                                                                                                                                                     | Verdict                                              |
| --------------------------------- | -------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------ | ---------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- | ---------------------------------------------------- |
| Digitraffic (Fintraffic, Finland) | CC BY 4.0                        | No key, no registration. MQTT over WebSocket at `wss://meri.digitraffic.fi:443/mqtt`; REST at `/api/ais/v1/locations` and `/vessels` | Decoded JSON. Class A only; all fishing vessels filtered out. Without a `Digitraffic-User` header: 5 MQTT connections and 60 requests per minute per IP. gzip mandatory on REST. Coverage area not stated on the page. | **Primary**                                          |
| Kystverket (Norway)               | NLOD 2.0                         | No registration. TCP `153.44.253.27:5631`                                                                                            | Norwegian economic zone, Svalbard, Jan Mayen. Excludes fishing vessels under 15 m and recreational craft under 45 m. Format of the open stream not stated (raw AIS sentences expected, needs a decoder).               | Second source, later                                 |
| aisstream.io                      | None stated                      | Key needed; new keys disabled                                                                                                        | **Shuts down 2026-12-31.**                                                                                                                                                                                             | Ruled out                                            |
| adsb.lol (aircraft)               | ODbL 1.0                         | Free; 500 requests a day per address without a key, more with a free one (checked 2026-12-16)                                                   | Global aircraft positions                                                                                                                                                                                              | Candidate for the UFO phase                          |
| OpenSky (aircraft)                | Research and non-commercial only | Credit-based limits                                                                                                                  |                                                                                                                                                                                                                        | Poor fit for a project that is also a sales showcase |

Required attribution on every page that shows Digitraffic data:
"Source: Fintraffic / digitraffic.fi, license CC 4.0 BY", with a note that the data has been processed.

**Phase 0 so far (2026-12-11):**

- Confirmed live: the topic is `vessels-v2/<mmsi>/location` (singular), plus `…/metadata` and a
  `vessels-v2/status` heartbeat. No key needed.
- First 72 seconds: about 128,000 positions per hour from 388 vessels, between lat 58.25–66.0 and
  lon 18.25–29.75. These are placeholders until the 24-hour recording is summarised.
- Open: real coverage, in particular how much of the Swedish side of the Baltic the Finnish receivers
  see. If it is thin, the options are the Norwegian feed (west coast only), an open Swedish feed if one
  exists (not checked), or an own receiver.
- Open: whether the Kystverket port serves the open feed, and in what format.

## 3. Consequences of the feed for the detectors

- **Leaving coverage looks like going dark.** A ship sailing out of range of Finnish receivers goes
  silent for a dull reason. The gap detector therefore needs a coverage model: a grid learned from where
  positions are normally received, and a gap only counts when it starts and ends inside well-covered cells.
- **Fishing vessels and small craft are already absent**, which removes the most common innocent reason
  for switching AIS off. What is left is mostly commercial traffic.
- **Ships in port switch off legitimately.** Gaps that start at a berth or anchorage are excluded or
  scored low.

## 4. Architecture

```
MQTT feed → ingester → Postgres + PostGIS (positions, vessels)
                          ↓
                     track builder → detectors (gap, kinematics, identity) → events (score, evidence)
                          ↓                                                     ↓
                     web map (live tracks, flagged events)          LLM summary per event
                                                                         ↓
                                                    question answering over events (pgvector, abstention)
```

| Part | Choice | Reason |
|---|---|---|
| Language, tooling | Python, `uv`, pytest | Same as faq-rag |
| Store | Postgres + PostGIS, pgvector for the text layer | One database; matches the customer stack |
| Ingest | MQTT client with reconnect and the status topic | The feed's own recommendation |
| Web | FastAPI + MapLibre GL | Open-source map, no API key |
| LLM | Local model through the faq-rag backends (Ollama or vLLM) | Model-agnostic, runs offline |
| Packaging | `docker compose up` starts everything | The whole point of the project |

A recorded sample of the feed ships with the repo, so the demo and the tests also run without network.

## 5. Reused from faq-rag

- Swappable model backends (embedder, chat).
- The abstention idea and its calibration tool: here a precision–recall curve for the alert threshold.
- The benchmark harness pattern: a labelled battery, a judged run, numbers stored per run.
- The decision log (`docs/DECISIONS.md`): every threshold and rejected alternative gets an entry.
- The scan gate before publishing.

Not reused: chunking, hybrid search and reranking are text techniques. Embeddings appear only in the last
phase, over generated event summaries.

## 6. How it is measured

Real anomalies are rare and unlabelled, so the test set is built:

- **Injected positives:** take recorded real tracks and insert known faults (a silent stretch inside
  coverage, a position jump, a cloned identity). Ground truth is exact.
- **Hard negatives:** real tracks that leave coverage, stop in port, or have ordinary reception holes.
- **Granny:** a watchlist entry with a made-up identity that exists in no feed. Any hit is a bug.

Reported per detector: precision, recall, false alarms per day on live data, and the threshold chosen from
the curve. Stated limit: injected faults are cleaner than real ones, so live precision will be lower.

## 7. Phases (revised 2026-12-11, D7–D9)

Simple and fun first: each step ends with something to look at.

| Step | Delivers | Proof it works |
|---|---|---|
| 0. Feed check (done) | Recorder, summary, coverage plot with coastline | 20 minutes recorded, numbers in D8 |
| 1. Live map, ships (done) | `uv run blipwatch`: ships moving in the northern Baltic, odd ones flagged by rules set in the page (D10); military hidden unless the admin switch is on (D11) | Checked in a browser 2026-12-11; not yet tried on a clean machine |
| 1b. Flow view (done) | Lanes, drifting particles and waiting places from summed positions, as switchable layers (D13) | Checked in a browser 2026-12-11 on 0.7 h of data |
| 2. Live map, aircraft (done) | Aircraft over the Nordics on the same map, with their own categories and rules (D15) | Checked in a browser 2026-12-11 |
| 2b. Encounters (done) | Close pairs at sea, live, with a first guess at the dull explanation; ended ones kept in SQLite (D16) | Checked live 2026-12-11: 9 pairs, see D16 |
| 3. Measured oddness | Beyond the user's rules: a coverage model so "gone quiet" can tell silence from out of range; needs stored history | Injected battery: precision and recall; granny never matches |
| 4. Calibration | Alert threshold from the curve; false-alarm rate on the page | Numbers stored per run; decision entry |
| 5. Explanations | LLM summary per flag with the likely dull cause; questions with abstention | Judged sample; trap questions refused |
| 6. Release | README tutorial, scan gate, names decision (D4), public repo | A stranger gets it running from the README alone |

Storage is chosen at step 3, when history is first needed; steps 1–2 can keep the current picture in memory.

## 8. Risks

| Risk | Handling |
|---|---|
| A feed changes or closes (as aisstream.io did) | Feed adapter behind an interface; recorded sample keeps the demo alive |
| False accusation of a real ship | Behaviour labels, hidden names, joke rating, published false-alarm rate |
| Too many alerts from coverage holes | Coverage model first, before any detector is tuned |
| Volume grows without bound | Retention and downsampling decided from the phase 0 numbers |
| The LLM layer adds little | It is phase 5 and optional; the demo stands without it |

## 9. Open decisions

None here; the open points are in section 0.

## 10. What this is for, and what it is not (D7)

- A learning project: how to build a tracking app with AI. The same three questions apply to a bag, a car
  or a container: where is it, has it gone silent, did it move in a way it cannot.
- Pirates and UFOs are the bait. Nothing is accused of anything.
- Not for military use, and no military vessels or aircraft: they are dropped for regular users but admin can see them out of curiosity.
- Not for following a named person.
