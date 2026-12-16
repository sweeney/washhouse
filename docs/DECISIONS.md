# washhouse: decisions and where they came from

What washhouse does, and why each rule must hold, is in the code's
comments and in [HOW-IT-WORKS.md](HOW-IT-WORKS.md). This file keeps the
provenance: what was measured, when, and who asked. The house's own
measurements (its cylinders, probes, plumbing and their history) are in
[HOT-WATER-SYSTEM.md](HOT-WATER-SYSTEM.md); the wire contract's history
is WIRE.md's Changes.

Each entry gives the decision, the evidence, and its source: the owner,
a review by another service's session (tanktemp, statehouse,
greenhouse), or an issue or pull request in this repo. "Left" and
"right" are the house's two cylinders. Dates are 2026.

## Scope and shape

### 13 Nov: the domain briefing

tanktemp's session briefed washhouse on the cylinders. It is committed
as HOT-WATER-SYSTEM.md, edited: the house's usual draw times and
programme windows are removed (an occupancy pattern) and later changes
are marked as updates.

### 20 Nov: one hot-water tree, one owner per subtree

`water/hot/` is the hot-water tree. tanktemp publishes under
`water/hot/tanktemp/` and owns the raw facts (probes, the meter);
washhouse publishes beside it and owns the interpretation (draws, kind,
attribution, heating, availability). washhouse never publishes inside
`water/hot/tanktemp/`, where statehouse's tanktemp adapter would parse
its messages. Agreed with tanktemp's session; neither session edits the
other's repo.

### 22 Nov: stateless, with Influx for history

State is in memory; history is what went out on the wire, written to
Influx. No local database. The owner's choice at bootstrap, with the
repo public (so every committed file is checked for house details) and
fixtures shifted to a fake epoch (draw times are an occupancy pattern).

### 22 Nov: the decoders start here and move to common

The tanktemp and boiler decoders were written in washhouse, tested
against tanktemp's goldens, and moved to `common/wire` once stable (23
Nov), with washhouse's own contract beside them. The other extractions
were re-scoped with the owner against what common already had.

## The meter is the truth for volume

### 21–22 Nov: draws come from metered litres

About 40 hours of live recordings with the new meter, against the probe
heat balance: a large draw from a layered tank came within 8% (46 L
against 50 L); 1–6 L draws read 3–5 times too high (the inlet probe
dips for any draw); a 15 L draw straight after a 50 L shower read as
4 L (its cold layer sat in the 71 L gap between the 400 mm and 825 mm
probes); a reheat masked a 72 L bath the meter counted exactly; and
three draw-like dips at night came with no litres. So draws are
segmented from the meter's litres, and the probes only attribute them
and give a cross-check.

### 21–22 Nov: what makes a bath, a shower or a tap

Measured hot flows: taps 3.5–5 L/min; showers 4–6.4 L/min at 34–51 L;
baths 12–31 L/min at 72–87 L. The lines between them are the owner's,
in the behaviour document's `draw_kinds`. A slow steady run is a draw
however slow, so the shower's minimum flow keeps a dribbling tap from
reading as a long shower.

### 21–22 Nov: one rule ends a draw

A draw ends 60 s after its last litre. The plan's first 36 s join gap
split a real bath at a 40.7 s pause. tanktemp's `meter_audit.py` uses
the same single rule, and the meter's fixtures are checked against it.
Later (tanktemp's review, 13 Dec): the slowest real flows from 21 Nov to 12 Dec
were about 1.4 L/min, a litre every 43 s, so they stay one draw.

### 21 Nov: litres from count only

Only `count` measures litres; a change in `last_pulse_at` alone is
never one (tanktemp's output can print one closing 1 ms apart in two
messages). A count jump is skipped messages, not lost litres. Messages
are de-duplicated on `(counting_since, seq)`. tanktemp's WIRE.md is
normative.

### 21 Nov, revised 29 Nov: drip

On 21 Nov lone litres came about every 14 min with the reed closed for
minutes, about 0.07 L/min. First rule: two long-closed lone litres
within 45 min are a continuous flow, never a draw. tanktemp's
eight-day replay (issue #22) then found 36 litres classed as drip that
were all real one-litre draws, all in the day: a long closure is the
pointer resting on the magnet after a small draw (about one in four
stop there). Now a lone litre is a one-litre draw, and only a regular
run of five long-closed lone litres (gaps within ±30% of their median,
each within 45 min) is a continuous flow. The replay then gave 165
draws instead of 129 and no continuous flow. A long closure needs no
litre to follow within 60 s: a slow-opening tap held a 5 L draw's
first litre closed for 13.7 s, and the next came 23 s later. The 10 s
closure leaves a wide margin: a tap's litres close for 2.3–2.6 s at
6 L/min (tanktemp's review, 13 Dec).

## Attribution: which tank, and the cross-check

### 22 Nov: the system, never one tank

The tanks are in parallel on one outlet, and one meter counts both. A
draw is the system's: both tanks are `drawing` during every draw, and
`low_hot_water` is judged for the system.

### 22 Nov: the balance sweep, 8 minutes after the last litre

In the 50 L layered shower the right tank's 400 mm probe kept falling
for ten minutes after the last litre (54 to 20 °C), so the total heat
lost read short at first: the balance was −26% at one minute, −12% at
5, −4% at 8 and −2% at 10. The left tank's inlet probe warmed back as
its fitting recovered. Both are the picture completing, not heat
moving. So the shares come from the sweep whose total closes: at 8
minutes the right's share is 0.89, against 0.76 at one minute
(tanktemp's review of PR #2; the bulk probes alone at one minute also
give 0.89). The earlier "0.75" came from the one-minute reading.

### 22 Nov: draw_ended, then draw_balanced

statehouse's review of PR #2: `draw_ended` goes out about a minute
after the last litre with litres and kind; `draw_balanced` follows at
the balance sweep with the attribution. Both carry the same `ended_at`,
the last litre's closing, which statehouse clears its signal with.

### 22 Nov: when the cross-check is unreliable

- A reheat masks a draw: the cold inlet sits in the coil zone. Its
  shares are withheld, since the split would measure the coil (the
  87 L bath "split" 0.57 left).
- HW unknown counts as a possible reheat: on the 87 L bath the only
  sign of its reheat was HW on; its bulk energy still fell.
- Under 20 L: the inlet probe's dip dominates.
- A cold layer between the lower and middle probes (the 15 L draw
  after the shower). The upper/top pair isn't checked: the top probe is
  the heat-sunk outlet, and the right tank's upper probe is the return
  fitting.

### 24 Nov, from the owner: the usable water is the tanks' summed

A 40 L run with the left tank at 62 °C and the right at 40 °C was too
hot to hold, where a fixed 0.89 from the right would have given 43 °C:
the split moves with the tanks' temperatures, and the hot tank's water
reaches the tap. This replaced a draw simulated at a fixed split, which
had called a morning out of hot water with the left tank at 63 °C. The
fixed split stays only as the attribution's fallback.

### 24 Nov, from the owner: the outlet draws from the dome top

The hot outlet has an internal pipe to the top of the dome, so the
drawable band runs from the cold inlet to the top of the water (281 to
1412 mm on these cylinders), replacing a band that ended at the outlet
fitting (1237 mm).

### 24 Nov: the outlet probe's resting under-read

The outlet probe is heat-sunk by its pipe and reads low at rest; a draw
brings the true top past it. Live, the left read 8.5 °C low at 62 °C
and the right 6 at 46, both 0.16–0.17 of the way down to the cold
feed. So each tank keeps that fraction, learned from a rested draw's
outlet peak against the reading just before it. tanktemp's review of
#12 (four days of rested draws): a tank learns only from a draw it gave
2 L or more of itself (a cool tank the other supplies showed 1.1 and
1.5 °C), and keeps the median of the last five, the starting value
counting as one until then.

## Heating, cooling and heat loss

### 22 Nov: power leaves out the inlet and outlet probes

Those probes sit on fittings and answer to flow, sub-litre draws
included, more than to the water's heat. With them in, a CH-only spell
that heated nothing showed +1.5–2 kW on the right tank after small
draws; without them it showed none.

### 22 Nov: power is unknown for 12 minutes after a draw

After the 50 L shower the bulk energy kept falling for 10–12 minutes
with no flow: the inlet plume settling and the probes' lag, not heat
lost. Power returns about 17–18 minutes after a draw. tanktemp noted
that 12 minutes doesn't always cover the tail; it reads only as
cooling, and the loss fit waits an hour anyway.

### 22 Nov: heating is judged only on a window clear of draws

After a 4 L tap the right tank's bulk energy recovered at up to 0.8 kW
with no heat put in (its return-fitting probe re-warming).

### 24 Nov, from the owner: heating 1.5 kW after a draw

"Not fit for purpose": a reheat 12 minutes after a tap showed as
heating only 9 minutes after the HW timer came on. With HW on now, the
sweeps since the draw say heating at 1.5 kW or more: a draw's settling
showed at most 0.72 kW with no heat going in, reheats 2–9 kW. It calls
a reheat about 6 minutes after a draw rather than 17 (tanktemp's
reviews of #15: CH heats neither tank, and the coil's afterglow
reached 1.5–1.6 kW, so neither counts).

### 19 Nov: CH heats neither tank; the source is never assumed

The right tank heated on CH-only calls until its coil valve was
replaced on 19 Nov; since then CH-only spells put about 0 kW in. So a
source is given only to a tank judged heating. The coil's heat keeps
reaching the probes for a while after a channel switches off (17
minutes after CH off on 8 Nov), hence the 30-minute source hold.

### 22 Nov: the loss fit is against the boiler room

The briefing's linear energy-loss fit had a negative intercept, so the
loss is fitted per tank as W/K against the boiler room's sensor. With
the right tank's gravity return loop running, its loss fitted 18 W/K ×
(T − 14 °C), reading 33–39 W/K against the boiler room: the loop sheds
heat into the house's pipework. That was the loop's signature, not a
fault. The return valve has been shut since 6 Dec; both tanks now fit
about 4–5 W/K, and the owner set both starting values to 4 W/K (9 Dec).

### 6 Dec: the room for cold is smoothed

`cold` compares the warmest tank with the boiler room smoothed over
12 hours in event time (issue #25). tanktemp's review: a reading after a
long gap moves it at most 63% of the way. statehouse's review: weighted
by time, not by reading, as the sensor reports on change; and judged
only while every tank is cooling and settled, since a tank's mean dips
during a draw and recovers after.

## Faults, freshness and time

### 28 Nov: a blind cylinder (issue #17)

A loose lead took the right tank's probe bus out for 46 hours. washhouse
showed it `unknown` but left the house's figure `null`, called its
state heating for 9 minutes, logged every sweep (7,439 lines) and kept
`/healthz` ok. Now the tank has a fault from its first unreadable
sweep, the other tank's figures are a partial lower bound,
`tank_lost` comes after 5 minutes and `tank_restored` after 2 minutes
of good sweeps, with one log line each.

### 28 Nov: the room reading comes from statehouse (issue #19)

zigbee2mqtt's topic isn't retained and reports only on change (gaps up
to 48 minutes), so after a restart the room was unknown until its next
report. washhouse reads statehouse's retained device message instead,
dated by its last report, unknown after 60 minutes. A retained reading
can be half an hour old at a start, so it never starts the engine's
clock: tanktemp's first dated input does (tanktemp's review of #21).

### 23 Nov: freshness and silence

An input its publisher dates more than 90 s ahead of the clock, or a
retained cylinder sweep more than 90 s old, is refused, as statehouse does; 90 s
is three of tanktemp's 30 s sweeps. Event time moves by the clock only
after 2 minutes with no dated tanktemp input; the room reports more
often than that and would hide tanktemp's silence (review of PR #5).
If tanktemp's sweep interval goes above about 60 s, these must grow
first (tanktemp's review, 13 Dec).

### 24 Nov: a sweep's hold is bounded

State waits for the rest of a sweep, but at most 2 minutes, and any
input that is no sweep's ends the wait, so a sweep that never completes
can't hold State (tanktemp's review of #14).

### 9 Dec: three fixes from the first fortnight live

- A tanktemp status is time passing: what comes due by it is returned
  (issue #33; tanktemp's review of #36).
- The first sweep after an outage waits for every tank heard from, so
  State goes out once, complete (issue #34).
- Any input settles a tank whose sweeps have gone stale, so it is never
  blind and still heating (issue #35).

### 24 Nov, from the owner: State once per sweep

State goes out once per tanktemp sweep, not once per tank in it.

### Programmer inputs

boiler-sensor dates its last will at connect time, so a will older than
the last applied input is ignored, and a dropout is caught by the
silence rule: 2.5 missed heartbeats. A retained message after a
reconnect can be a RECONNECTED event, which carries no switch states.

## Outputs

### 23–24 Nov: Influx holds what went out

Points come from the published messages. greenhouse's review: booleans
as 0 and 1, so a mean is a fraction. statehouse's review: field types
never change within a series, and writes are queued, never waited on
(review of #8). tanktemp's review of #8: a row is written once with its
final content, since Influx keeps fields a later write at the same time
leaves out (65 tank rows had kept a stale heat source).

### 24 Nov: a release is a build and its config together

tanktemp's review of #9: checking a new config with the installed build,
and a new build with the installed config, deadlocks a change that adds
a required key. So each release holds both, and the new build checks
the new config before the switch.

### 23 Nov: the API's audience check starts at warn

The draws list is an occupancy record (statehouse's review of #7): once
the log shows every caller's tokens name washhouse, enforce it.

## The simplification (13 Dec)

The owner's decisions, from the simplification plan (its deploy is in
PLAN.md):

- The behaviour document holds the house's facts and the owner's
  choices; algorithm tuning is in code, as named values beside the logic
  they tune, shown by `/api/v1/model`. 49 keys moved; their values were
  the live ones.
- No reload: a new behaviour document is a restart. The reload's
  carry-overs (the learned outlet under-read, low_hot_water's hold, a
  drip run, blind-spell timing, cold's smoothing) are lost at a document
  change; with the slim document that is rare. tanktemp suggests
  restarting only while no draw is running.
- The engine is wiring; each tracker is its own type with its own tests.
- Names say what things are: drip, heat loss, room, cylinder. The wire's
  names don't change.

### 14 Dec: a new shape is a new namespace

The slim behaviour document and the build that reads it each refuse the
other's partner. Writing it over `washhouse` would tie the namespace
write and the deploy together, with the old document saved by hand for
a rollback. In a new namespace (`washhouse_behaviour`, the name
statehouse's `statehouse_behaviour` follows) both documents live at
once: the release's config names which one it reads, the new build
checks the new one before the switch, and a rollback takes the name
back with the build. The owner chose it after the review of #40 asked
what tested the write-then-deploy sequence.

### 16 Dec: deployed after a day's shadow

Before the deploy, every tuning value in code equalled the live
namespace's (durations to the second). The new build then ran beside the
old for 23½ hours, reading `washhouse_behaviour` and publishing under
`test/water/hot`, on the deploy host as a second process (the owner's
choice: always on, beside the broker). Over 18 draws (327 litres: taps,
showers, a bath) all 222 events matched field for field. In 11,464
paired state and tank messages, only what restarts with the service
differed: the loss fit, the outlet probe's learned under-read (up to
1 °C on one tank's `top_c`, about 2 L of usable water), state for its
first minutes, and the litres counted since start. Deployed 16 Dec
15:27Z with no draw running; the restart took a second.
