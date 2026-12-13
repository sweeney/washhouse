# washhouse MQTT wire contract

This document is normative. The golden files of `sweeney/common`'s
`wire/washhouse` package (`wire/washhouse/testdata/`) pin these bytes
exactly, and a diff there is a breaking change; every example here must
equal one of those goldens (as pinned in `go.mod`) and decode and re-encode
to itself through that package (`wiredoc_test.go`). New fields are additive. Removing or renaming a field
is a major change, announced here first (Changes, below), and bumps the
`schema` version.

**Status: v1, frozen 2026-11-23** (Changes, below). No running service
publishes it yet; washhouse's service shell is phase 5.

washhouse reads tanktemp's probe states and water meter
(tanktemp's `docs/WIRE.md`, normative for those) and the boiler programmer's
HW/CH, and publishes what they mean: hot water available, each cylinder's
thermal state, and every draw.

## Conventions

- Every payload is one line of UTF-8 JSON, an object with a **fixed key
  order** (the examples here are pretty-printed).
- **Times** are UTC, RFC 3339, **to the millisecond, always three digits**
  (`2001-01-01T00:17:46.608Z`). Draw times come from the meter's
  `last_pulse_at`, which is to the millisecond, and every other time uses
  the same form so a consumer needs one parser. Go's `time.RFC3339` parses
  it.
- **An unknown value is `null`, never `0`.** Every key is always present,
  with two exceptions, both in `draw_balanced` (below): `share` and `litres`
  per tank, which are **absent** when the draw's split can't be measured.
  A key added since v1 was frozen (the state's `partial`, `state` and
  `state_since`, the tank's `fault`) is always sent, but a decoder takes
  it as `null` when it is absent (for the state's `state`, as not given),
  so a payload from an older washhouse still decodes.
- **Numbers** are rounded to at most 3 decimals, and printed without
  trailing zeros (`62`, `0.893`). Litres of a draw are whole (the meter
  counts litres). Counts are integers.
- **`timestamp` is event time**, never washhouse's wall clock: the time of
  the latest input washhouse had applied when it published (a tanktemp
  sweep's, a meter message's, the programmer's switch time). The status
  topic is the exception: it describes the daemon, so it carries the wall
  clock. washhouse runs on a host with a real-time clock, and skips
  tanktemp sweeps whose clock wasn't synced. One case moves event time
  without an input: after a silence (2 min in the plan's config) with no
  dated input from tanktemp (a sweep or meter message with a synced
  clock; the room and the programmer don't count, since they end no
  draw), washhouse moves it on by its own clock, to the latest input's time plus the time
  since that input arrived, so a running draw still ends and the tanks
  still go stale; `timestamp` is then that time. An input dated more than
  90 s (in the plan's config) past washhouse's clock is refused, since
  event time never goes back.
- **`schema`** names the payload and its major version:
  `net.swee.washhouse.{state,tank,event,status}.v1`. It is the first key.
- Enumerations are lower case, except the status `event`, which matches
  tanktemp's and boiler-sensor's (`STARTUP`…). **Closed**, so a value
  outside them is a broken publisher and a decode error: a tank `state`
  (and an event's `prev`), the system `state` (and its event's `prev`),
  `heat_source`, `volume_kind`, and the status `event`. **Open**, so a consumer accepts one it doesn't know: the event
  type (`event` on `{base}/events`, which it ignores), a draw's `kind`
  (which it treats as unknown), `reasons`, and a tank fault's `reason`. **Adding a value to a closed vocabulary is a breaking change** (a v2
  `schema`): a v1 decoder refuses the whole message, so it is announced
  here first, like a removal.
- A `device_id` matches `[a-z0-9_-]+`. Keys are exact: a key that differs
  from a known one only in case is a decode error (Go's `encoding/json`
  would otherwise let it override the known one).

## Topics

`{base}` is configured. The default is `water/hot`; test deployments use
`test/water/hot`. washhouse never publishes inside `{base}/tanktemp/`, which
is tanktemp's (statehouse's tanktemp adapter would parse it).

| Topic | Payload | When | QoS | Retained |
|---|---|---|---|---|
| `{base}/state` | State | when anything in it changes, other than `timestamp`; once per tanktemp sweep, when every tank's state for it is in | 0 | yes |
| `{base}/tank/{device_id}` | Tank | when anything in that tank's message changes, other than `timestamp` | 0 | yes |
| `{base}/events` | Event | as each is decided | 1 | no |
| `{base}/status` | Status | STARTUP, HEARTBEAT, SHUTDOWN; the last will | 1 | yes |

`device_id` is the cylinder's key in `devices_<site>` (`[a-z0-9_-]+`), the
same as tanktemp's. tanktemp sends each sweep as separate messages with one
timestamp (the meter's reading, then each tank's state); State waits until
every tank that isn't stale has sent its state for that sweep, so it goes
out once per sweep, complete, unless an input in the sweep makes an event
(below). On the first sweep after tanktemp has sent none for longer than
2 minutes (an outage, or a restart that long: a quick one is
shorter), it waits for every tank it has heard from, stale or not: they
come back together, and a tank that is stale only because of the outage
is expected in that sweep. If a tank's state for a sweep never comes (a
lost message, a tank whose clock isn't synced, a sweep cut short at
shutdown, a tank taken out of tanktemp's config during an outage), State
is held for at most 2 minutes past the sweep's time (the time a tank
with no sweep takes to go stale), so size a staleness
window on State to that, not to the 30 s sweep. tanktemp's status or a
programmer change ends a hold at once. Tank messages go out as each tank's own state
arrives. A metered litre, or any event, publishes State at once (the state
that drops `active_draw` follows `draw_ended` in the same publish), so
during a draw it goes out with every litre too. That includes an event
inside a sweep: after an outage, the first sweep's meter reading reports
any draw made during it, so State goes out then, before the tanks'
states are in, and again as they come in.

**Don't de-duplicate on `timestamp` alone.** Two publishes of State can
still share a `timestamp` with different content: a litre and a sweep in
the same second, or an event mid-sweep. A retained replay is byte-identical
to the message it repeats, and a consumer that needs to spot one compares
the payload.

## State

`{base}/state`: the whole system.

```json
{
  "schema": "net.swee.washhouse.state.v1",
  "timestamp": "2001-01-01T00:17:43.000Z",
  "stored_kwh": 21.79,
  "usable_l40": 357,
  "usable_l40_low": 303.45,
  "low_hot_water": false,
  "partial": null,
  "state": "drawing",
  "state_since": "2001-01-01T00:10:10.308Z",
  "boiler": {"hw": false, "ch": false},
  "ambient_c": 25.7,
  "active_draw": {
    "draw_id": "20001231T235443Z-76",
    "started_at": "2001-01-01T00:10:10.308Z",
    "last_litre_at": "2001-01-01T00:17:40.112Z",
    "litres": 48,
    "flow_l_min": 6.3,
    "kind": "shower"
  },
  "meter": {
    "timestamp": "2001-01-01T00:17:43.000Z",
    "counting_since": "2000-12-31T23:54:43.000Z",
    "count": 54,
    "litres_since_start": 54,
    "continuous_flow": null
  },
  "tanktemp": {"timestamp": "2001-01-01T00:09:43.000Z", "online": true, "version": "4aba4d5"},
  "tanks": [
    {"device_id": "hot_water_cylinder_left", "state": "drawing", "heat_source": null,
     "stored_kwh": 11.05, "usable_l40": 205.8, "top_c": 63.5},
    {"device_id": "hot_water_cylinder_right", "state": "drawing", "heat_source": null,
     "stored_kwh": 10.74, "usable_l40": 151.2, "top_c": 61.9}
  ]
}
```

With one cylinder blind (its probes unreadable, or no sweep from it), the
totals are `null` and `partial` gives what the others hold:

```json
{
  "schema": "net.swee.washhouse.state.v1",
  "timestamp": "2001-01-01T00:30:47.000Z",
  "stored_kwh": null,
  "usable_l40": null,
  "usable_l40_low": null,
  "low_hot_water": false,
  "partial": {
    "missing": ["hot_water_cylinder_right"],
    "stored_kwh": 11.275,
    "usable_l40": 307.311,
    "usable_l40_low": 261.214
  },
  "state": "unknown",
  "state_since": "2001-01-01T00:30:17.000Z",
  "boiler": {"hw": false, "ch": true},
  "ambient_c": 19.4,
  "active_draw": null,
  "meter": {
    "timestamp": "2001-01-01T00:30:47.000Z",
    "counting_since": "2000-12-31T23:54:43.000Z",
    "count": 54,
    "litres_since_start": 54,
    "continuous_flow": null
  },
  "tanktemp": {"timestamp": "2001-01-01T00:09:43.000Z", "online": true, "version": "4aba4d5"},
  "tanks": [
    {"device_id": "hot_water_cylinder_left", "state": "cooling", "heat_source": null,
     "stored_kwh": 11.275, "usable_l40": 307.311, "top_c": 63.875},
    {"device_id": "hot_water_cylinder_right", "state": "unknown", "heat_source": null,
     "stored_kwh": null, "usable_l40": null, "top_c": null}
  ]
}
```

| Field | Meaning |
|---|---|
| `stored_kwh` | heat stored above the cold-feed temperature, the tanks summed. `null` unless every tank's is known |
| `usable_l40` | litres of 40 °C water the taps could get now, mixing with cold: the tanks' own `usable_l40` summed. The cylinders feed one outlet in parallel, and the split between them moves with their temperatures (a hot tank supplies the tap while the other is cold), so no fixed split limits it. An upper bound. `null` unless every tank is known |
| `usable_l40_low` | `usable_l40` × a factor (0.85) for mixing in real tanks: the figure to plan on |
| `low_hot_water` | `true` when `usable_l40_low` is below a configured level (`low_hot_water_litres` in the behaviour document), with hysteresis: it clears only above that level plus a configured margin (`low_hot_water_clear_margin_litres`, 10 L), and holds in between. Judged for the system, never one tank. `null` while `usable_l40_low` is unknown, with one exception: with a cylinder blind, it is `false` when the others' `partial.usable_l40_low` alone is above the level plus the margin (the blind one can only add to it), and the held value clears. Otherwise it is `null`, even if it was `true` before the cylinder went blind: it is never `true` from a partial figure. The held value is kept, so when the total is known again it still holds inside the margin |
| `partial` | while one or more cylinders are blind (each with a `fault` and its own `stored_kwh` `null`) and at least one is known: `missing`, the blind ones' `device_id`s in config order, and `stored_kwh`, `usable_l40` and `usable_l40_low` summed over the others. **Lower bounds**: the house has at least this much, and the blind cylinders an unknown amount more. `null` when every cylinder is known (the totals are then set), when none is, and at a start before every cylinder has been heard from. When it is set, the three totals are `null`. Never mistake it for the total |
| `state` | what the system as a whole is doing: `drawing`, `heating`, `cold`, `cooling` or `unknown` (System state, below). Always set; `unknown` until first judged |
| `state_since` | when `state` last changed, in event time (System state); `null` until it first changes after washhouse starts or reloads |
| `boiler` | the programmer's `hw` and `ch`: `true` on, `false` off, `null` unknown. These are the programmer's switches only, not the stats or valves: `hw: true` means the HW timer is on, not that a tank is heating. Unknown before boiler-sensor's first heartbeat or event (its retained heartbeat gives them at once when washhouse starts), after its SHUTDOWN, and after 2.5 heartbeat intervals with nothing heard |
| `ambient_c` | the boiler room's temperature, `null` once its last reading is older than 60 minutes. Read from statehouse's retained device message for the sensor, dated by statehouse's `last_seen` for the sensor (when statehouse received its last report) (`null` while statehouse calls it stale or offline), so it is there at once after a restart |
| `active_draw` | the running draw, or `null` (Draws, below). It is also the draw the meter has just ended whose `draw_ended` isn't out yet, so `active_draw` goes to `null` in the same publish that follows `draw_ended`, never before. If the next draw starts first (a tap turned on again about a minute after the last litre), `active_draw` goes straight to the next draw, never `null`, and the last one's `draw_ended` comes in the same batch, just after the next one's `draw_started`: key on `draw_id`. Across a washhouse restart, a draw can leave `active_draw` with no `draw_ended` (Delivery). A consumer that starts mid-draw (events aren't retained) recovers it from here, with the same `draw_id` and `started_at` as its `draw_started` |
| `meter` | the hot-water meter as washhouse last heard it. `counting_since` and `count` are tanktemp's (its current counting run), `null` before the first meter message; `timestamp` is the latest message's whose clock was synced, `null` before one (an unsynced message still counts, but its time can't be trusted). `litres_since_start` is metered since **washhouse** started, across tanktemp's runs, so it resets when washhouse restarts. `continuous_flow` is the running creep (Continuous flow, below), or `null` |
| `tanktemp` | tanktemp's latest status: its `timestamp`, `online` (`false` after its SHUTDOWN or last will) and `version`. `timestamp` and `version` are `null` before a status, and after the last will (which has neither). `online` is `null` before a status |
| `tanks` | a summary of each cylinder, in config order, from its tank message (below): `device_id`, `state`, `heat_source`, `stored_kwh`, `usable_l40` (that tank's; the system's is these summed) and `top_c` |

### System state

`state` is washhouse's verdict on the whole system, so that a consumer
needn't combine `active_draw` and the tanks itself. The first that holds,
in this order:

1. `drawing` while `active_draw` is set. It comes from the meter, so it
   ends with `draw_ended`, a minute before the tanks' own `drawing` does
   (States, below). A continuous flow is not a draw (Continuous flow), so
   it never makes the system `drawing`.
2. `heating` while any tank's thermal judgement is heating. That
   judgement holds under a tank's `drawing` (States), so the minute after
   `draw_ended`, while the tanks are still `drawing`, is `heating` or
   `cooling` as it was before the draw, never `unknown`. It is the tanks'
   judgement, never the programmer's `boiler.hw` alone: `hw: true` with no
   tank yet judged heating isn't `heating`. A heating tank is a fact even
   when another is blind, so `heating` beats a partial set.
3. `cold` (below).
4. `cooling` while every tank is known (estimated, with a judgement) and
   its judgement is cooling: the resting state, the tanks losing their
   standing heat.
5. `unknown` otherwise: a tank blind or not yet judged, with no tank
   heating. After a start or a reload it is normal until each tank is
   first judged: 5 min of sweeps clear of draws. A draw before then puts
   it off to about 17 min after the draw ends (the power's settling,
   Tank), and each further draw before the first judgement again (a 7 L
   tap 1.5 min after a restart gave 19 min of `unknown`; heating is
   judged sooner, about 6 min after a draw, while HW is on). The first
   judgement is a change like any other, with its `system_state_changed`
   and `state_since`.

**Cold.** The system is `cold` when it would otherwise be `cooling` and
every tank's `mean_c` (the volume-weighted mean over its profile, not a
plain mean of its probes) is at most 3 K above the room: the tanks have reached the room, and there is nothing left
to lose (a house left empty, say). The room here is not `ambient_c` itself
but its smoothed value, an exponentially weighted mean of the boiler
room's readings with a time constant of 12 h. The boiler room is heated by the boiler and the tanks and swings
by several kelvin within hours (5 K at the 90th percentile over 3 h),
while a tank answers it over days, so against the raw reading a settled
tank would flick in and out of `cold` as the boiler cycles. Each reading moves the
smoothed value by 1 − e^(−Δt/τ) of the way to it, Δt being the time since
the previous reading, capped at τ: so the first reading after a long gap
moves it at most 63% of the way, rather than replacing it, in case it
lands on a swing's peak. The smoothed value is held across gaps in the
readings, which are common (`ambient_c` is `null` whenever the last
reading is older than its limit), so `cold` is still judged while
`ambient_c` is `null`. `ambient_c` itself stays the raw reading. A
behaviour reload carries the smoothed value and `cold`'s hysteresis on, so a reload
can't move a settled system between `cold` and `cooling`. A restart starts
the smoothing again, seeded with the first reading (Delivery), so a
restart during a long absence judges `cold` again with the tanks' first
judgement (5 minutes, with no draw),
from that one reading until more come; before the room has been read at
all since a start, the resting state is `cooling`, never `cold`. A negative difference counts as cold: mains water
is at or below the room, so after a draw from a cold tank it gains from
the room. It stays `cold` until any tank's `mean_c` is more than
5 K (3 K and a 2 K margin) above the smoothed room, or a draw or heating
takes precedence. `cold` is judged only while every tank has settled
(its `power_kw` known: about 17 min after a draw), since a tank's
`mean_c` dips while cold water comes in and recovers once the inlet plume
settles; otherwise it is held, so a draw neither sets it nor clears it,
and nor does a continuous flow (a dripping tap). For the hour after a
draw `mean_c` still reads a little low (up to about 0.5 K near room
temperature) while the outlet's correction ramps back in (Tank), so
`cold` can come that much early: hours, against the days it takes. A
heating spell clears `cold`, so the resting state after one is `cooling`
until `cold` is judged again. `cold` is the system's only: a tank's `state` never is.
Expect it days after the last heat, not hours: a tank cools towards the
boiler room with a time constant of about two days, so from a typical
25–29 K above it, 3 K takes about four or five days, and a long weekend
away may never read `cold`. The thresholds (3 K, and the 2 K margin)
are provisional: no tank has yet been seen at room temperature, and the
first long absence sets them.

**`state_since`** is when `state` last changed, the time of its
`system_state_changed` (System events, below), on the same clock as
`timestamp`. A change to `drawing` is dated at the draw's first litre
(`active_draw.started_at`, as its `draw_started` is), or at the previous
change if that is later; every other change at the input that decided
it. It is `null` until the first change, and it starts again when
washhouse restarts or reloads its behaviour (Delivery), as
`litres_since_start` does: after one it is the time of the first
judgement then, not when the system really entered that state.

## Tank

`{base}/tank/{device_id}`: one cylinder.

```json
{
  "schema": "net.swee.washhouse.tank.v1",
  "device_id": "hot_water_cylinder_right",
  "timestamp": "2001-01-01T00:36:32.000Z",
  "sweep_at": "2001-01-01T00:36:32.000Z",
  "state": "cooling",
  "heat_source": null,
  "stored_kwh": 8.315,
  "mean_c": 47.906,
  "top_c": 61.375,
  "hot_l": 140.214,
  "usable_l40": 184.331,
  "usable_l40_low": 156.681,
  "power_kw": -1.33,
  "ua_w_per_k": 17,
  "probes_ok": 5,
  "probes_total": 5,
  "fault": null
}
```

A blind cylinder (Faults, below):

```json
{
  "schema": "net.swee.washhouse.tank.v1",
  "device_id": "hot_water_cylinder_right",
  "timestamp": "2001-01-01T00:35:17.000Z",
  "sweep_at": "2001-01-01T00:35:17.000Z",
  "state": "unknown",
  "heat_source": null,
  "stored_kwh": null,
  "mean_c": null,
  "top_c": null,
  "hot_l": null,
  "usable_l40": null,
  "usable_l40_low": null,
  "power_kw": null,
  "ua_w_per_k": 17,
  "probes_ok": 0,
  "probes_total": 5,
  "fault": {"since": "2001-01-01T00:30:17.000Z", "reason": "probes", "errors": {"not_present": 5},
            "lost_at": "2001-01-01T00:35:17.000Z"}
}
```

| Field | Meaning |
|---|---|
| `timestamp` | as everywhere: the latest input's time when this was published. It can be later than `sweep_at` (a draw starting, from the meter, changes `state`) |
| `sweep_at` | the tanktemp sweep the estimate comes from, `null` before the first. **Judge the estimate's freshness on this**, not on `timestamp` |
| `state` | `heating`, `drawing`, `cooling` or `unknown` (below) |
| `heat_source` | while `heating`: `hw` or `ch`, which programmer channel is on that the gain is put down to. Inferred from the gain observed with the channel on, never assumed from the channel alone (a CH-only call heated the right tank while its coil valve was dead, and heats neither since). `null` when not heating, or when the source can't be told |
| `stored_kwh`, `mean_c`, `top_c`, `hot_l`, `usable_l40`, `usable_l40_low` | the estimate from the probe profile: heat stored above the cold feed, the mean and top temperature, litres at 40 °C or above, and this tank's usable litres of 40 °C mix (the drawable water runs to the top of the dome: the outlet has an internal pipe up to it). The hot-outlet probe reads low at rest, heat-sunk by its pipe, and true only while water flows, by a fraction of the water's height above the cold feed (about 0.16). The profile carries it that much higher: a configured starting value per tank (`starting_outlet_underread`) until washhouse learns its own, then the median of the last five learned, each from a draw that follows an hour's rest and that the tank gave two litres or more of itself (its reading just before the draw against its peak during it). None while water flows; after a draw it ramps in over the hour as the pipe cools. A reload keeps what was learned; a restart starts from the starting value. `null` before a sweep, when its sweep can't be estimated (fewer than two good probes), and once it is older than 2 minutes |
| `power_kw` | the smoothed rate of change of stored heat: positive heating, negative losing. `null` while unknown: at start until enough sweeps have come, and during a draw until about 17 min after the meter ends it (the inlet plume and the probes settle for 12 min, then the power needs fresh sweeps). The first value after a big draw can still carry some of that settling (−1.33 kW, 18 min after a 50 L shower, on a tank losing about 0.4 kW), so treat a value soon after a draw as indicative; the settle time is provisional |
| `ua_w_per_k` | the tank's heat loss per kelvin against the boiler room, fitted online over quiet stretches; the configured starting value (`starting_heat_loss_w_per_k`) until the fit has evidence. It is measured against the room, so a tank whose secondary return loop is running reads above a bare cylinder's: the loop sheds heat into the pipework |
| `probes_ok`, `probes_total` | probes the latest sweep's profile used, of those tanktemp reported. A suspect 85 °C reading is not used unless the config trusts suspects. `null` before a sweep |
| `fault` | why the cylinder is or was blind (Faults, below): `since`, when it stopped being estimated; `reason`; `errors`, tanktemp's error codes in the latest sweep, counted (`{}` when there are none); and `lost_at`, when it was declared lost (`tank_lost`), `null` until then. Set while the cylinder is blind, and while it is lost but not yet restored (its figures are back then, but `tank_restored` hasn't come), so it clears exactly at `tank_restored`. A blind spell too short to be lost clears at the first good sweep. `null` otherwise. Retained, unlike the events: a consumer that starts mid-fault reads from `lost_at` whether the cylinder was declared lost |

**Faults.** A cylinder is blind while its estimate is `null`, for one of
these `reason`s (an open vocabulary):

- `probes`: its latest sweep came, but with fewer than two usable probes.
  `since` is the first such sweep. All five probes going to `bus_low`, then
  `not_present` a few minutes later, is one whole bus failing at once (a
  connection or wiring fault), not five probes.
- `stale`: no sweep from it for 2 minutes. `since` is when
  its last sweep went stale (or when washhouse started, if it never swept).
- `tanktemp_offline`: as `stale`, while tanktemp's status says it is
  offline (its SHUTDOWN or last will).

A blind cylinder's `state` is `unknown` from the moment it is blind, not
only once its data is stale. If it was heating, that ends its heating
spell (`heating_ended`, with `state` `unknown`: the data was lost, not the
heating seen to stop). Once it has been blind for 5 minutes washhouse
sends `tank_lost`; once it has been estimated again for 2 minutes,
`tank_restored` (Tank events), and its `fault` clears then. A blind spell shorter than the
first sends neither (its `fault` clears at the first good sweep, with
`lost_at` never set), and a cylinder that is lost stays lost, `fault` and
all, until it has been good for the whole of the second, so a flickering
bus sends one pair, not many.

**States.** `drawing` from a metered draw's first litre until 60 s
after the meter ends it, so about two minutes after the last
litre: the probes lag the meter. Both tanks are `drawing` during every draw,
since both feed the merged outlet. A tank's `drawing` can outlast the
system's `active_draw`, which leaves with `draw_ended`.

`heating` or `cooling` is the last judgement of the power: `heating` once
the stored heat rises faster than a threshold, until it falls below a lower
one (hysteresis), else `cooling`. The judgement holds through a draw and the
power's settling after it, so after a draw the state goes back to what it
was with `power_kw` `null` for a while: `cooling` or `heating` with no power
is normal. One exception: in that while, a tank that starts heating (the
hot-water timer on, and its stored heat rising fast since the draw:
1.5 kW) goes to `heating` then, about 6 minutes after the draw, rather
than when the power is known again, about 17. `unknown` before the tank's power is first judged, and while its
data is stale (then until it is judged again).

## Events

`{base}/events`, not retained, QoS 1. Every event has `schema`, `event` and
`timestamp`, then exactly one body, named by its shape:

| `event` | Body key |
|---|---|
| `draw_started`, `draw_updated` | `active_draw` |
| `draw_ended` | `draw_ended` |
| `draw_balanced` | `draw_balanced` |
| `continuous_flow_started`, `continuous_flow_ended` | `continuous_flow` |
| `heating_started`, `heating_ended`, `tank_state_changed` | `tank` |
| `tank_lost` | `tank_lost` |
| `tank_restored` | `tank_restored` |
| `system_state_changed` | `system` |

A consumer must ignore an `event` it doesn't know (new ones are additive).

`timestamp` is the event's own time, in event time, and events go out in
the order they are decided. Two are dated before they are decided, so one
can be dated before one already sent: `draw_started`, at the draw's first
litre, which the meter can only confirm when the next litre or a sweep
comes; and `continuous_flow_started`, at the second creep litre, which is
creep only once 60 s pass with no litre after it. Events dated at a deadline
rather than an input (`continuous_flow_ended`, at the last creep litre + 45
min) carry the deadline.

### Draws

A draw is metered hot water: litres less than 60 s apart, counted by the
meter on the merged hot outlet. The probes never make or size a draw; they
only attribute it, afterwards. So every draw is real water (no confidence
field), and its volume is good to about ±1 L (a part-litre at each end).

```json
{
  "schema": "net.swee.washhouse.event.v1",
  "event": "draw_started",
  "timestamp": "2001-01-01T00:10:10.308Z",
  "active_draw": {
    "draw_id": "20001231T235443Z-76",
    "started_at": "2001-01-01T00:10:10.308Z",
    "last_litre_at": "2001-01-01T00:10:10.308Z",
    "litres": 1,
    "flow_l_min": null,
    "kind": "tap"
  }
}
```

**`active_draw`** (in `draw_started`, `draw_updated` and State):

| Field | Meaning |
|---|---|
| `draw_id` | the meter's `counting_since` (`YYYYMMDDTHHMMSSZ`) and `seq` of the draw's first litre, so never reused, and the same across every event of the draw |
| `started_at` | the first litre's closing (the meter's `last_pulse_at`) |
| `last_litre_at` | the latest litre's closing |
| `litres` | litres so far |
| `flow_l_min` | the median gap between litres, as a flow; `null` until there are two |
| `kind` | **provisional**: `tap`, `shower` or `bath`, from the flow and size so far. A shower starts as a tap. The final kind is in `draw_ended` |

`draw_started` is sent at the first litre. `draw_updated` follows at a
litre, at most every 60 s, while the draw runs.

**`draw_ended`** is sent once the meter has ended the draw (60 s with no
litre) and each tank's sweep after it is in, about 60–70 s after the last
litre. It is the meter's account, final; the attribution comes later, in
`draw_balanced`.

```json
{
  "schema": "net.swee.washhouse.event.v1",
  "event": "draw_ended",
  "timestamp": "2001-01-01T00:18:54.000Z",
  "draw_ended": {
    "draw_id": "20001231T235443Z-76",
    "started_at": "2001-01-01T00:10:10.308Z",
    "ended_at": "2001-01-01T00:17:46.608Z",
    "duration_s": 456.3,
    "litres": 50,
    "volume_kind": "metered",
    "flow_l_min": 6.297,
    "kind": "shower",
    "meter_from": {"counting_since": "2000-12-31T23:54:43.000Z", "seq": 76},
    "meter_to": {"counting_since": "2000-12-31T23:54:43.000Z", "seq": 220}
  }
}
```

| Field | Meaning |
|---|---|
| `draw_id`, `started_at` | as in its `draw_started` |
| `ended_at` | the last litre's closing: when the water stopped, to a litre. **Not** the event's `timestamp`, which is a minute or so later. A consumer clearing an activity at the end of the draw should use this |
| `duration_s` | `ended_at` − `started_at` |
| `litres` | the volume, whole litres from the meter's count |
| `volume_kind` | always `metered` |
| `flow_l_min` | the median gap between litres, as a flow; `null` for a one-litre draw |
| `kind` | final. `bath`: 10 L/min or more and 20 L or more. `shower`: 20 L or more, over 3 min or more, at 3 L/min or more. Otherwise `tap` (which includes a slow steady run, a tap left dribbling) |
| `meter_from`, `meter_to` | the meter messages the draw covers: its first litre's and its last's |

**`draw_balanced`** is sent when the attribution is complete: once each
tank's sweep about 8 min after the last litre is in (the probes have
settled), or earlier if the next draw starts. It has its `draw_ended`'s
`draw_id` and an identical `ended_at`.

```json
{
  "schema": "net.swee.washhouse.event.v1",
  "event": "draw_balanced",
  "timestamp": "2001-01-01T00:25:54.000Z",
  "draw_balanced": {
    "draw_id": "20001231T235443Z-76",
    "ended_at": "2001-01-01T00:17:46.608Z",
    "tanks": [
      {"device_id": "hot_water_cylinder_left", "share": 0.107, "litres": 5.338,
       "outlet_peak_c": 65.25, "inlet_drop_c": 20.75},
      {"device_id": "hot_water_cylinder_right", "share": 0.893, "litres": 44.662,
       "outlet_peak_c": 62, "inlet_drop_c": 24.5}
    ],
    "outlet_peak_c": 62.347,
    "inlet_drop_c": 24.5,
    "energy_kwh": 2.924,
    "heat_balance_l": 48.041,
    "heat_balance_reliable": true,
    "reasons": [],
    "masked_by_reheat": false
  }
}
```

| Field | Meaning |
|---|---|
| `tanks` | every cylinder, in config order |
| `tanks[].share`, `tanks[].litres` | the tank's part of the draw: its heat lost over what a litre from its own outlet carries, scaled to the metered litres; the shares sum to 1. **Absent** (both keys) when the split can't be measured: on a draw masked by a reheat or with the programmer's HW unknown (the coil's heat, not the pipework, would set the split), or when a tank's sweeps are missing. `reasons` says which. Below about 10 L shares scatter, and are indicative only |
| `tanks[].outlet_peak_c` | the tank's hot-outlet probe at its highest during the draw: the temperature the tank delivered. That probe is heat-sunk and reads low at rest, so its peak is the true top. `null` if it had no reading |
| `tanks[].inlet_drop_c` | how far the tank's cold-inlet probe fell during the draw. `null` if it had no reading |
| `outlet_peak_c` | the outlet peaks weighted by the shares: what reached the taps before mixing. When the shares are absent because of a reheat or HW unknown, they are weighted by the configured outlet split (the pipework's, about 0.11/0.89) instead, since the split the probes give then measures the coil. A tank with no outlet reading counts with its profile's top. `null` when a tank's sweeps are missing, or (unmasked) no heat was lost (`no_loss`) |
| `inlet_drop_c` | the largest of the tanks' inlet drops |
| `energy_kwh` | the heat the tanks lost from just before the draw to the settled sweep. During a reheat it can be small or negative |
| `heat_balance_l` | the probes' estimate of the volume from that heat at `outlet_peak_c`, a **cross-check** of `litres`, never the volume. `0`, never negative, when the tanks gained heat overall; `null` when it can't be worked out |
| `heat_balance_reliable` | `false` when any reason in `reasons` applies |
| `reasons` | why the cross-check (and, for the masking ones, the shares) can't be trusted; `[]` when it can. Masking: `hw_on` (the HW timer was on), `tank_gained` (a tank's stored heat rose across the draw), `hw_unknown` (the programmer's HW was unknown at some point). Others: `small` (under 20 L), `thermocline_gap` (the cold layer sat between two widely spaced probes, so it was barely seen), `gap_unread` (one of those probes had no reading), `interrupted` (the next draw started before the settled sweep), `shares_early` (the shares came from the sweep about a minute after the draw, the settled one being cut short), `no_loss` (no heat was lost to balance), `tank_missing` (a tank's sweeps were missing). A consumer must accept a reason it doesn't know |
| `masked_by_reheat` | `true` when `hw_on` or `tank_gained` applies: a reheat was seen |

### Continuous flow

Creep: a steady trickle, such as a tap not fully closed, or water
circulating through the meter. A lone litre (no other within 60 s) whose
reed stayed closed 10 s or more is only a *candidate*. On its
own it is a one-litre draw: a small draw that stops with the meter's pointer
on its magnet leaves the reed closed until the next water moves it, so a
long closure says where the pointer stopped, not how fast the water ran
(sweeney/washhouse#22). A run of 5 candidates, each within
45 min of the last, whose gaps are all within ±30% of their median, is
creep: the 5th starts a continuous flow, and later candidates within 45 min
of its last litre join it. An ordinary draw in between starts the run
again. The run's earlier candidates were already given as one-litre draws,
which are never taken back: **a real drip shows first as four one-litre
draws**, which a consumer counting draws as presence will count, before its
continuous flow starts. A continuous flow is never a draw and never evidence
of a person.

```json
{
  "schema": "net.swee.washhouse.event.v1",
  "event": "continuous_flow_started",
  "timestamp": "2001-01-01T00:14:11.903Z",
  "continuous_flow": {
    "since": "2001-01-01T00:01:05.217Z",
    "last": "2001-01-01T00:14:11.903Z",
    "litres": 2,
    "flow_l_min": 0.076
  }
}
```

| Field | Meaning |
|---|---|
| `since` | the first creep litre's closing: the candidate that completed the run |
| `last` | the latest creep litre's closing |
| `litres` | creep litres so far |
| `flow_l_min` | the median gap between the run's litres and the flow's, as a flow |

The examples are common/wire's goldens from before #22. A flow now starts
with one litre, `since` equal to `last`, at the run's rate; the shape is
unchanged.

`continuous_flow_started` is dated at `last` (see Events). `continuous_flow_ended`
carries the flow's final shape, dated `last` + 45 min, once 45 min pass with
no creep litre (a draw in between doesn't end it). The running flow is in State's
`meter.continuous_flow`.

### Tank events

```json
{
  "schema": "net.swee.washhouse.event.v1",
  "event": "heating_started",
  "timestamp": "2001-01-01T06:42:10.000Z",
  "tank": {
    "device_id": "hot_water_cylinder_left",
    "state": "heating",
    "prev": "cooling",
    "heat_source": "hw",
    "power_kw": 9.84
  }
}
```

| Field | Meaning |
|---|---|
| `state`, `prev` | the tank's state after and before the change |
| `heat_source` | the new heat source; for `heating_ended`, the heating spell's last. `null` when none or not known |
| `power_kw` | the power when the change was decided; `null` when unknown |

Every change of a tank's `state` or `heat_source` is a `tank_state_changed`.
`heating_started` and `heating_ended` are sent as well, after it, when the
tank's heating decision changes. A draw during a heating spell makes the
state `drawing` without ending the spell: the decision holds through the
draw (its loss swamps the power) and is judged again after it, so a
`heating_ended` comes only when the heating is judged over, or the tank
goes blind (its `state` then `unknown`).

A cylinder lost (Faults, above), 5 minutes into its blind spell:

```json
{
  "schema": "net.swee.washhouse.event.v1",
  "event": "tank_lost",
  "timestamp": "2001-01-01T00:35:17.000Z",
  "tank_lost": {
    "device_id": "hot_water_cylinder_right",
    "reason": "probes",
    "errors": {"not_present": 5},
    "since": "2001-01-01T00:30:17.000Z"
  }
}
```

and restored, 2 minutes after its first estimated sweep:

```json
{
  "schema": "net.swee.washhouse.event.v1",
  "event": "tank_restored",
  "timestamp": "2001-01-02T22:55:23.000Z",
  "tank_restored": {
    "device_id": "hot_water_cylinder_right",
    "lost_since": "2001-01-01T00:30:17.000Z",
    "duration_s": 166986
  }
}
```

| Field | Meaning |
|---|---|
| `reason`, `errors`, `since` | as the tank's `fault` when it was lost |
| `lost_since` | the blind spell's `since` |
| `duration_s` | from `lost_since` to the first estimated sweep that began the recovery: how long the cylinder was blind |

### System events

```json
{
  "schema": "net.swee.washhouse.event.v1",
  "event": "system_state_changed",
  "timestamp": "2001-01-03T04:12:30.000Z",
  "system": {
    "state": "cold",
    "prev": "cooling",
    "state_since": "2001-01-03T04:12:30.000Z"
  }
}
```

| Field | Meaning |
|---|---|
| `state`, `prev` | the system `state` after and before the change; never equal |
| `state_since` | the new `state_since`: always the event's `timestamp`, so State and the event agree |

Every change of the State's `state` is a `system_state_changed`, sent
before the State that carries it. The first after a start or a reload has
`prev` `unknown`. A change to `drawing` is dated at the draw's first litre
(System state), so, like `draw_started`, it can carry a `timestamp` older
than an event or a State already sent: don't drop it as stale when
ordering by `timestamp`.

## Status

`{base}/status`, retained, QoS 1: the daemon, in tanktemp's shape.

```json
{
  "schema": "net.swee.washhouse.status.v1",
  "online": true,
  "event": "HEARTBEAT",
  "timestamp": "2001-01-01T00:15:00.000Z",
  "version": "e34968b",
  "ready": true,
  "uptime_s": 900,
  "tanks": ["hot_water_cylinder_left", "hot_water_cylinder_right"]
}
```

| Field | Meaning |
|---|---|
| `online` | `true`; `false` on SHUTDOWN and in the last will |
| `event` | `STARTUP`, `HEARTBEAT`, `SHUTDOWN` or `LWT` |
| `timestamp` | washhouse's wall clock (the only wall-clock time on the wire) |
| `version` | the commit washhouse was built from |
| `ready` | `true` once washhouse has its config and is subscribed to its inputs. It never goes back to `false` while washhouse runs (a reconnect resubscribes, and a failed config reload keeps the last good config); a new run starts `false` at STARTUP |
| `uptime_s` | seconds since start |
| `tanks` | the configured cylinders, in config order |
| `reason` | SHUTDOWN only, after `tanks`: the signal (`SIGTERM`, `SIGINT`) or `context` |

The **last will** is exactly `{"online":false,"event":"LWT"}`, retained,
QoS 1, with no `schema` or timestamp: a will is fixed when washhouse
connects. A consumer sees `online: false` whether washhouse stopped cleanly
or vanished.

## Delivery

- **Nothing is queued while the broker is unreachable.** State and tank
  messages published then are lost; the next change replaces them. Events
  decided then are lost too (QoS 1 covers a flaky link, not a down broker),
  and State's `active_draw` is how a consumer recovers a running draw.
- **Some events are dated before they are sent** (Events):
  `draw_started` and a `system_state_changed` to `drawing` at the draw's
  first litre, and `continuous_flow_started` (Events). Order
  by arrival, not by `timestamp`, and don't drop one as stale for being
  older than a message already seen.
- **Events aren't retained.** A consumer that restarts misses the events
  sent while it was down; State and the tank messages give it the present.
- **washhouse restarting** takes the retained meter message as its
  baseline, so litres counted while it was down are never a draw. A draw
  running across the restart is cut: the part before it never gets a
  `draw_ended`, and the litres after it are a new draw with its own
  `draw_id`. A consumer shouldn't leave such a draw to an expiry, which
  would date its end too late. Reconcile from State: when `active_draw` no
  longer names a draw that has had no `draw_ended`, or on washhouse's
  STARTUP or last will, end it at its last known `last_litre_at`. This
  relies on `active_draw` leaving, or changing to the next draw, only in
  the publish after `draw_ended`.
- **The retained messages outlive washhouse.** While its status is
  `online: false`, the retained state and tank messages are the last it
  published, not the present (`active_draw`, `low_hot_water` and the tank
  states included). Gate on status, as for tanktemp.
- **A behaviour reload is a restart** of everything below, though the
  process and its status carry on: when washhouse applies a changed
  behaviour document (on SIGHUP), its engine starts again, so a draw
  running at the reload is cut as above. The next state comes from the
  new engine. It is given the
  latest input on each topic, as a restart's retained messages would be,
  so these carry on:
  - the programmer, the room, tanktemp's status and each tank's estimate;
  - each cylinder's blind spell: a cylinder blind or lost before the
    reload keeps its `fault`'s `since` and `lost_at`, so `tank_lost` and
    `tank_restored` each come once, when they would have. A cylinder the
    reload removes from the config gets no `tank_restored`;
  - `low_hot_water`, with its hysteresis: a `true` held inside the margin
    stays `true`. Changed levels apply at once, judged at the reload;
  - `cold`'s smoothed room and hysteresis (System state);
  - a drip's creep run and its continuous flow, and a litre still being
    settled (about a minute after its reed opens): litres after the
    reload continue the run or the flow, with no one-litre draws and none
    lost. A tap's first litre between its pulse and its open is kept the
    same way; a draw already running is cut, as above;
  - whether the latest sweep was the first after an outage, so State's
    hold for that sweep's tanks (above) is as it was.

  What is learnt over time resets: each tank's `state` is `unknown` with
  `power_kw` `null` until its power is judged again, so the system's
  `state` is `unknown` (or `drawing`) and `state_since` `null` until it
  next changes; `ua_w_per_k` goes back to its starting value; and
  `litres_since_start` starts at 0. Reconcile a cut draw the same way,
  from `active_draw`. `/healthz` shows when the running document was
  applied (`behaviour_applied_at`).
- **What a restart resets**, since it is all in memory: `ua_w_per_k` goes
  back to its starting value until the fit has evidence again, so a step
  in it after a restart isn't a change in the tank; each tank is `unknown`
  until its power is first judged (at least 5 min of sweeps, about 17 min
  after a draw that comes first; System state), and the
  system's `state` with it, with `state_since` `null` until it first
  changes; `low_hot_water` is `null` until the first full estimate, then
  judged without its earlier hysteresis, and `cold` likewise; a
  continuous flow running then is cut (its `continuous_flow_ended` never
  comes), and the creep's run starts again, so its next four litres are
  published as one-litre draws (a consumer counting draws as presence
  counts them) before a new continuous flow starts at the fifth
  (Continuous flow); `litres_since_start` starts at 0.

## Changes

- **2026-12-13, v1, wording (not of shape):** the behaviour document
  keeps only the facts about the house and the owner's choices; the
  thresholds it held are now fixed in washhouse's code, at the values
  they had. So this document gives those as values (2 minutes for a
  stale tank and State's hold, 5 minutes to `tank_lost`, 2 minutes to
  `tank_restored`, `cold`'s 3 K, 2 K margin and 12 h smoothing) where
  it named the keys `thermal.stale_after`, `tank_fault_after`,
  `tank_restore_after`, `cold_on_k`, `cold_margin_k` and
  `cold_ambient_tau`; and `low_hot_water`'s level and margin are now the
  keys `low_hot_water_litres` and `low_hot_water_clear_margin_litres`.
  The other values it called configured (the low factor, the room
  reading's 60-minute limit, the 60 s drawing settle, the 1.5 kW after a
  draw, draw_updated's 60 s, the drip's 10 s and 5 candidates) are
  likewise fixed in code. Nothing published changes. `/api/v1/model`
  shows every value in code.
- **2026-12-09, v1, a fix (not of shape):** State goes out once per sweep,
  complete, on the first sweep after an outage too, unless an input in it
  makes an event, as on any sweep. That sweep waits for
  every tank washhouse has heard from (still bounded by
  `thermal.stale_after`), where before it waited only for tanks that
  weren't stale, which after an outage was none. Before, the first tank's
  state after the outage published State with the others `missing` from
  `partial`, and the next tank's published it again, complete, at the
  same `timestamp`. A behaviour reload keeps whether the latest sweep
  was after an outage. sweeney/washhouse#34.

- **2026-12-09, v1, a fix (not of shape):** a cylinder whose sweeps stop
  is `unknown` from the first input after `thermal.stale_after`, whatever
  that input is, with its `tank_state_changed` (and `heating_ended` if it
  was heating), as this document always said. Before, when tanktemp's
  status or meter was that input, the cylinder was blind but still
  `cooling` or `heating`. washhouse refused to send that, so the state,
  the tanks and that input's events were all lost until the next sweep.
  Those events are dated at that input, so they can fall between sweeps
  (as at a programmer change, or a draw's start or end, already).
  sweeney/washhouse#35.

- **2026-12-09, v1, a fix (not of shape):** what comes due when
  tanktemp's status is the next input (between sweeps, often just after
  an outage) is sent. Before, a `tank_restored` or `tank_lost`, a
  `system_state_changed`, or a `tank_state_changed` from the
  programmer's silence (its `heat_source` cleared) that came due there
  was dropped and never sent, while State and the tank messages moved
  on: a consumer could see a cylinder's `fault` clear with no
  `tank_restored`, or the system's `state` change with no
  `system_state_changed`. A status is now also time passing, as when
  no input comes: a cylinder that has gone stale by it changes there
  (`tank_state_changed`, and `heating_ended` if it was heating), before
  the `system_state_changed` that follows from it, where the system's
  `state` used to change first and the cylinder only at the next tick;
  and a draw or continuous flow that has ended by it ends there.
  sweeney/washhouse#33.

- **2026-12-06, v1, a fix (not of shape):** a behaviour reload keeps a
  drip's creep run and continuous flow, and a litre still being settled:
  a drip running then no longer shows four one-litre draws after the
  reload, nor loses a litre or its `continuous_flow_ended`. A restart
  still cuts it. sweeney/washhouse#31.

- **2026-12-06, v1, a fix (not of shape):** a behaviour reload keeps
  `low_hot_water`'s hysteresis: a `true` held inside the margin stays
  `true`, where it was judged afresh and went `false`, a false all-clear
  that alerted again at the next dip. Delivery also says a continuous flow
  running at a reload is cut. sweeney/washhouse#29.

- **2026-12-06, v1, a fix (not of shape):** a behaviour reload keeps each
  cylinder's blind spell, as Delivery always said: a reload mid-fault no
  longer sends a second `tank_lost` (moving `since` and `lost_at` to the
  reload), nor, once the cylinder reads again, loses its `tank_restored`;
  a reload that shortens a fault delay past a spell sends its event at
  the next input (greenhouse's review). sweeney/washhouse#27.

- **2026-12-06, v1, additive:** a system state. The state's `state`
  (`drawing`, `heating`, `cold`, `cooling` or `unknown`: what the system
  as a whole is doing, judged by washhouse so consumers needn't combine
  `active_draw` and the tanks) and `state_since`, and the event
  `system_state_changed`. `state` is a closed vocabulary of its own; a
  tank's `state` is unchanged (`cold` is the system's only). The
  behaviour document gains `cold_on_k`, `cold_margin_k` and
  `cold_ambient_tau` (the room is smoothed for it: tanktemp's review of
  #25). A v1 decoder
  ignores the new keys and event; common/wire v0.3.0 decodes them, and
  takes a missing `state` as not given and a missing `state_since` as
  `null`. Agreed with statehouse and the owner on 2026-12-04;
  sweeney/washhouse#25, sweeney/common#24.

- **2026-11-29, v1, a change of value (not of shape):** a lone litre whose
  reed stayed closed 10 s or more is a one-litre draw, not creep. A long
  closure is the pointer resting on the magnet after a small draw.
  tanktemp's eight-day replay found 36 such litres, none overnight, all
  real. A continuous flow now needs a regular run of 5 such litres, and
  starts at the 5th. Consumers see more small draws (`draw_*` with 1 L)
  and far fewer `continuous_flow_*`. Over those eight days: 165 draws
  instead of 129, every metered litre in one, and no continuous flow.
  sweeney/washhouse#22.

- **2026-11-28, v1, a change of source (not of shape):** `ambient_c` comes
  from statehouse's retained device message for the boiler-room sensor,
  dated by statehouse's `last_seen` for it, rather than zigbee2mqtt's own
  message, which isn't retained (after a restart `ambient_c` was `null`
  until the sensor next reported). sweeney/washhouse#19.

- **2026-11-28, v1, additive:** a blind cylinder. The state's `partial`
  (the known cylinders' totals, a lower bound, while one is blind) and the
  tank's `fault` (why it is blind, since when), both `null` otherwise;
  the events `tank_lost` and `tank_restored`. `fault.lost_at` is the
  retained record of `tank_lost` (statehouse's review of
  sweeney/common#18), and `fault` holds until `tank_restored`. `low_hot_water` can be
  `false`, rather than `null`, from a partial figure that clears its
  level (never `true`). A blind cylinder's `state` is `unknown` from its
  first unreadable sweep, not 2 min later. A v1 decoder ignores the new
  keys and events; common/wire v0.2.0 decodes them, and takes a missing
  `partial` or `fault` as `null`. The State example's `usable_l40` is now
  its tanks' summed (357), as since 2026-11-24 (sweeney/washhouse#17).

- **2026-11-24, v1, sooner (not a change of shape):** a reheat that starts
  soon after a draw shows as `heating` about 6 minutes after the draw,
  not 17 (States). `power_kw` stays `null` until then as before.
- **2026-11-24, v1, when State is published (not its payload):** once per
  tanktemp sweep, when every tank's state for it is in, rather than after
  each of the sweep's three messages, two of which carried a half-updated
  state under the sweep's timestamp (the owner noticed them as
  duplicates). Litres and events still publish it at once. The shower
  fixture's States fall from 954 to 437; its events are unchanged.
- **2026-11-24, v1, a change of value (not of shape):** the drawable water
  runs to the top of the dome, not the outlet fitting (the outlet has an
  internal pipe up to it; the owner), and the outlet probe's resting
  under-read is corrected (Tank). Each tank's `top_c`, `stored_kwh`,
  `mean_c`, `hot_l`, `usable_l40` and `usable_l40_low` rise. Draws and
  their attribution are unchanged: it compares energy without the
  correction.
- **2026-11-24, v1, a change of value (not of shape):** the state's
  `usable_l40` and `usable_l40_low` are the tanks' own summed, no longer a
  draw simulated at a fixed outlet split. A 40 L run with one tank at
  62 °C and the other at 40 °C was too hot to hold, where a fixed 0.89
  from the cooler tank would have given 43 °C: the split moves with the
  tanks' temperatures. The figures rise (both tanks hot at the start of
  the shower fixture: 291 L before, 521 L now), and `low_hot_water` sets
  less often. Keys, types and nulls are unchanged.
- **2026-11-23, v1 clarified (not a change to any payload):** a behaviour
  reload restarts the engine without a STARTUP (Delivery), so a consumer
  reconciles a cut draw from `active_draw`, not from status alone.
- **2026-11-23, v1 clarified (not a change to any payload):** `timestamp`
  after a silence with no input, and the refusal of an input dated too far
  ahead (Conventions). Both describe what the service does when
  it runs; the bytes are unchanged.
- **2026-11-23, v1 frozen:** after statehouse's review (no blockers; it reconciles cut draws from State and throttles on its side) and tanktemp's two reviews (12 points, all taken) on sweeney/washhouse#3. The code moved to `sweeney/common`'s `wire` module the same day; the bytes are unchanged.
