# Ideas (not yet planned)

Ideas with a first assessment of each. Nothing here is built or scheduled unless its heading says so;
an idea moves to [PLAN.md](PLAN.md) with a decision entry when it is taken up.

## The aim

Data that needs an AI to enhance and interpret it, not another off-the-shelf map. The map is where the
result is shown; the value is in what is read out of the movement.

## Example of use: yard and terminal operations

<https://terminal-industries.com/> sells a "Yard Operating System" to warehouse yards, logistics firms and
manufacturers: computer vision at the gate, in the yard and at the dock, with an AI supervisor that
reprioritises work as conditions change. It is the same pattern at a smaller scale: things that move
(trailers, containers), rules for what is normal (appointments, dwell time), and flags when something is not.
Their input is cameras; ours is position reports. The shared core is: where is it, how long has it been
there, is that expected.

## 1. Flow view (built 2026-12-11, D13; comparing flows over time is still open)

**Idea.** Show where blips move as a soft trail with a long tail, so that lanes, busy ports and import flows
are visible at a glance.

**How.** Two layers from stored positions:
- density: how many positions fell in each small cell over a period (the lanes light up);
- direction: the average speed and course per cell, drawn as particles drifting along it, like a wind map.

**Needs.** History. The recording started on 2026-12-11 already holds it for the northern Baltic; the live
picture keeps only the latest position. This is the point where a store is chosen (PLAN step 3).

**Where AI comes in.** Not in drawing the flow. In comparing it: "this lane is busier than last Tuesday",
"tankers have stopped calling at this port", written as a short summary from the numbers.

## 2. Layers, like a weather map

**Idea.** Flow, density and anomalies as layers that can be switched on and off, filtered by category
(tankers only, cargo only), for any kind of cargo.

**How.** Each layer is a grid over the same map, so they stack. Anomalies are "what differs from the usual
grid for this hour and weekday", which needs a few weeks of history to have a usual.

## 3. Encounters: two blips that meet (built 2026-12-11, D16; the AI reading of each one is still open)

**Idea.** Two ships that meet in open water, flagged "pirate?". What about smuggling and trafficking?

**How.** A sixth kind of rule, the first that involves two blips: closer than a distance, both nearly
stopped, for longer than a time, away from any port. Plain geometry over stored tracks.

**What it will mostly find.** Pilot boats boarding ships, tugs, bunkering (refuelling at sea), icebreaker
escorts, ferries passing. In these waters nearly every match has a dull explanation.

**Where AI comes in.** Exactly there: reading each encounter with its context (which two kinds of vessel,
how long, is it at a known pilot station or anchorage) and writing the likely explanation, so the handful
without one stand out.

**Limits.** The label describes what happened ("alongside another ship for 40 minutes, 30 km from port"),
never what it was for. Position data cannot show what moved between two ships, so "smuggling" stays the
joke in the tagline, not a finding. Same rule as D1.

**Also for later: helicopters to ships.** Once aircraft are on the map, an encounter can cross the two feeds:
a helicopter hovering over or landing on a vessel. In practice these are pilot transfers, offshore crew
changes and rescue exercises, which is a good story in itself. Needs the aircraft feed (PLAN step 2) and the
encounter rule; helicopters are identifiable by aircraft category in the feed (to verify).

## 4. Any region, not only the Baltic

**Idea.** The Baltic is where we start. A user should be able to point the app at the Red
Sea or Greenland instead.

**What is tied to the Baltic today.** The ship feed (Finnish receivers only), the start view of the map
(a constant in `app.js`), and the packaged coastline (cut to the Nordic box by `scripts/make_coastline.py`).
The picture, the rules and the flow grid do not care where they are.

**What a region needs.** A name, a start view, a coastline cut for its box, and a feed that covers it. The
first three are configuration. The feed is the hard part: open, keyless ship feeds are national, and none is
known for the Red Sea or Greenland (not checked). Aircraft are easier, since the aircraft feed is global.

**Fishing boats.** Interesting to watch, and the Finnish feed removes them. The Norwegian open feed includes
those of 15 metres and more. Other sources are to be checked when a region with fishing is chosen.

## 5. Where to keep data: notes on a hosted document store (Firebase)

Today the flow grid and rules are JSON files; tracks are not stored at all.

| | Hosted document store (Firebase) | A file database on the machine (SQLite) | Postgres with PostGIS |
|---|---|---|---|
| Setup for someone trying the app | A Google account, a project and keys | None | A container |
| Live updates to many browsers | Built in | We write it | We write it |
| Volume (about 3 million positions a day) | Billed per write and read: costly at this rate | Fine | Fine |
| "Near this point", "these two met" | Awkward: no native geography queries | Possible with care | Native |
| Data stays on the user's machine | No | Yes | Yes |
| Fits an open, self-hosted project | Poorly: one vendor | Yes | Yes |

A hosted store fits small shared things (rules, flagged events, the flow grid, a public demo's current
picture) and low-volume trackers such as a few bags or bikes reporting to a phone app. It does not fit raw
ship positions. First choice for tracks, when encounters need them: SQLite; Postgres when it serves several
users.

## 6. A public showcase

**Idea.** One shared instance that many people look at, linked from a site, with a small live preview.

**What that takes.** The page here runs on the visitor's own machine with no login. Before a shared one
goes up:
- where it runs (it needs a small server that stays connected to the feeds);
- rules: read-only for visitors, or kept per visitor in the browser;
- vessel names shown or hidden (D4, D28), with the military switch off;
- the aircraft feed's terms and limits for a public site, and attribution for every feed on the page;
- the preview itself: the page can be shown as a bare map in a frame (D27).

## 7. A playground behind a login (built 2026-12-11, D20; sign-up in the page is still open)

**Idea.** A place where settings can really be changed and saved, behind a login.

**Why it matters.** Today anyone who can open the page can change the rules for everyone, which is fine on
one's own machine and wrong on a shared one (idea 6). With a login: visitors look, signed-in users have their
own rules, areas and layers saved under their name, and the admin switch for military blips becomes a setting
for the administrator instead of an environment variable.

**What it takes.** Accounts and sessions, settings stored per user (this is where the database earns its
place, and where Postgres fits a shared installation), and a decision on who may sign up.

## 8. Christmas theme: Santa drops in

**Idea.** With `theme=jul`, an ugly Santa with reindeer appears about once a minute: he
starts north of the screen at full size, shrinks as he comes down to land on a vessel (any vessel, no need to
be exact), then hops on again and flies off somewhere else.

**How.** A drawing or small picture animated over the map: pick a random visible ship, fly a curved path to
it while scaling down, pause, pick another, repeat or leave. Purely decoration on the page, no data involved.
Should respect the "reduce motion" setting and be off unless the theme is on.

## 9A. More UFO fun

**Idea.** Anything supersonic makes a blink on the map. It would probably be a plane in the jet stream;
a few made-up false positives could be added for fun.

**Notes.** The "Faster than sound" rule already exists (D15); what is missing is the blink on the map. Made-up
false positives would have to be marked as jokes, since everything else on the map is real.

## 12. Record or announce suspected accidents

**Idea.** Record or announce suspected accidents. What counts as one is not worked out; distress signals may be enough.

**Notes.** Not looked into. Ships can report a status such as "not under command" or "aground", and aircraft
have emergency codes; whether the feeds pass these on is unchecked. Announcing a real accident is the one
place where the jokes must stop, and where a wrong alarm does harm.

It matters to show it only if it is true, so the work is in confirming before showing, not in
announcing fast.

## 9. The southern Baltic: Germany, Poland, Denmark (destinations built 2026-12-11, D23; a live feed is still missing)

**Idea.** A lot of traffic runs from the Gulf of Finland to northern Germany, Poland and
Denmark. The map should cover that too if possible.

**Looked for 2026-12-11.** No open live feed found. Denmark: live positions are a paid service, historical
files are free. Germany and Poland: nothing found, not confirmed absent. Community receiver networks usually
want you to contribute a receiver.

**What can be done without a feed.** Every ship in the Finnish feed states its destination. Counting those
would show where the traffic is headed ("38 ships bound for Germany") and could draw the lanes onward as
intentions rather than observations. Free text typed by crews, so it needs cleaning: a job a language model
is good at.

## 10. A kayaking app (first step built inside blipwatch 2026-12-11, D29; a separate app is still open)

**Idea.** Wind, waves, water temperature and tides for kayakers, perhaps webcams at
measuring stations. BarentsWatch has a wave forecast API and one for the Saltstraumen tidal current, both
for Norwegian waters.

**Notes.** Those need a "BarentsWatch API" client (scope "api"), a different client from the ship one. Same
pattern as blipwatch: open feeds, a map, rules ("too much wind for me"), and a model that reads the
forecast into a sentence. Not started; belongs in its own repository.

Open: whether these start as layers and rules inside blipwatch (idea 2, the weather map) or only in the
separate app. Sources still to check: the national weather services' open data, besides BarentsWatch.

## 11. Tails with settings (built 2026-12-11, D25; legend D26)

**Idea.** The long tails in the flow view should have parameters: colour per class of
ship, length by speed (faster, longer tail), opacity and so on.

**Notes.** The flow layer already knows the vessel group of every lane and the speed of every particle, so
this is mostly a settings panel plus per-group colours. With accounts in place (D20) the choices can be
saved per person. Worth doing together with a legend.

## 13. Avatars to pick: alert personas

An avatar is a ready-made set of what to be told about, for example "only calm water and sun", or a
warning about quiet beaches that tourist ships pass at regular intervals.

How it could fit: as presets over the rules and layers each account already saves (D20, D25). Some lean
on the paddling weather (D29). Regular passings need something new: how regularly ships pass a given
spot, which the flow grid does not keep today (it keeps sums, not times, D13).

## 14. Matching lifts and loads

The same pattern for people: "do you have room in your car towards X?", "can you bring my kayak to Y?".
A user writes a "from" and a "to" and gets a hit when someone says they have seats or a roof rack.

## Where AI is and is not needed

| Part | Needs AI? |
|---|---|
| Drawing positions, trails, density, flow | No: arithmetic |
| Detecting speed, silence, area, encounters | No: geometry and rules |
| Explaining a flag in context, with the likely dull cause | Yes |
| Turning a sentence into a rule ("flag tankers that stop outside a port for an hour") | Yes |
| Summarising what changed in the flows this week | Yes |
| Answering questions over past events, and refusing when the data does not say | Yes |

So the plain parts come first and must be right; the AI layer sits on top of events they produce.
