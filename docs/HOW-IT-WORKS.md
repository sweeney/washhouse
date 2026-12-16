# How washhouse works

washhouse turns raw readings from a house's hot-water cylinders into what a
person, or statehouse, cares about: how much hot water is left, whether the
cylinders are heating or cooling, and every draw, with its litres, kind and
which cylinder supplied it.

This page describes the service as it is. Why each rule is as it is, with
the measurements, is in [DECISIONS.md](DECISIONS.md); the wire contract is
[WIRE.md](WIRE.md); the house's own cylinders are
[HOT-WATER-SYSTEM.md](HOT-WATER-SYSTEM.md). The numbers below are the
defaults in code; `GET /api/v1/model` shows every value the service runs
with.

## The house it assumes

- **N identical cylinders in parallel**, each with a heating coil, feeding
  **one merged hot outlet**. Every draw takes water from all of them, in a
  split that moves with their temperatures.
- **One meter** on the merged outlet, one pulse per litre.
- **Probes** at known heights on each cylinder, some on fittings: the cold
  inlet, the hot outlet, perhaps a secondary return. Each probe has a
  **role** that says which.
- **One programmer** with an HW and a CH channel. The channels say what the
  programmer asks for, not what the stats or valves do.
- **One room sensor** beside the cylinders, for heat loss.

The behaviour document (the `washhouse_behaviour` config namespace) describes this
house: the cylinders and their probes, each cylinder's starting heat loss,
outlet under-read and nominal draw share, the cylinder shape, the meter's
id, the room sensor's topic, the cold feed's temperature, what makes a bath
or a shower, and when hot water is low. Everything else is in code.

## Inputs

All over MQTT:

| Input | From | What washhouse takes |
|---|---|---|
| A cylinder's state | tanktemp, every 30 s, one message per cylinder | each probe's temperature and height, and the sweep's time |
| The meter | tanktemp, with its sweeps and as litres arrive | the litre count, the counting run, and each litre's closing time and reed closure |
| tanktemp's status | tanktemp | online or not; its timestamp moves time on |
| The programmer | boiler-sensor, events and a heartbeat | HW and CH on or off |
| The room | statehouse's retained device message for the room sensor | the temperature, dated by the sensor's last report |

An input is refused if its publisher dates it more than 90 s ahead of the
clock. A retained cylinder sweep more than 90 s old is refused too; the
other inputs are taken whatever their age (a retained room reading is
often minutes old at a start). Meter messages
are de-duplicated on their counting run and sequence number, everything
else by timestamp.

## Time

The core runs on **event time**: the timestamps in the messages, never the
clock. Every rule below that waits ("for 12 minutes", "after 60 s") waits
in event time. A replay of a recording therefore gives exactly what the
service published live. When tanktemp has been silent for 2 minutes, the
service moves event time on by the clock, so a draw still ends and the
cylinders still go stale.

## The pipeline

Each input goes to the engine, which updates the trackers it concerns and
returns the events it decided. The publisher turns those into messages.

### 1. A sweep becomes an estimate (`tank`, `profile`, `estimate`, `cylinder`)

The probes are placed by height and given their roles. The temperature
profile is interpolated between them, flat beyond the end probes, and made
**stratified**: no layer is colder than one below it. The outlet probe's
resting reading is raised by the tank's learnt **under-read** (below).

The cylinder model (a cylinder with dished ends, sliced by height) turns
the profile into:

- **stored energy**: kWh above the cold feed;
- **hot litres**: litres at 40 °C or more;
- **usable litres** (`usable_l40`): litres of 40 °C water those make when
  mixed with cold, assuming plug flow (the top water leaves first and does
  not mix). `usable_l40_low` is 85% of that, for the mixing real draws
  cause. Only water between the cold inlet and the top of the dome is
  drawable.

### 2. The meter becomes draws (`meter`)

Litres come only from the meter's count. A **draw** starts at its first
litre and ends 60 s after its last, so litres less than a minute apart are
one draw. Its flow is the median gap between litres, and its kind follows
from the behaviour document: a **bath** is fast and big, a **shower** is
long, steady and big enough, anything else is a **tap**. The kind is final
when the draw ends.

A lone litre whose reed stayed closed 10 s or more is a candidate **drip**.
It is a one-litre draw, unless five such candidates in a regular run
(gaps within ±30% of their median, each within 45 min) make a
**continuous flow**, which is never a draw. The four before the fifth
stay one-litre draws: a draw is never taken back.

### 3. Each cylinder's heat (`thermal`)

- **Power** is the slope of the cylinder's energy over the last 10 minutes
  of sweeps, from every probe but the inlet and outlet fittings (the bulk
  probes and any on the return).
  It is unknown for 12 minutes after a draw, while the cold water settles.
- **State** is `drawing` during a draw (every cylinder, since they share
  the outlet), else `heating` at 0.5 kW or more until it falls below
  0.3 kW, else `cooling`; `unknown` when the cylinder's input is stale or
  too thin. With HW on, a cylinder is heating straight after a draw if its
  sweeps since rise at 1.5 kW or more.
- **Source**: a heating cylinder's source is the programmer channel that is
  on (HW first), or that switched off within the last 30 minutes. A
  cylinder not judged heating has none.
- **Heat loss** (W/K) is fitted online against the room, from quiet
  stretches: an hour or more cooling, clear of draws, at least 5 K above
  the room. Each cylinder starts from its configured value; old evidence
  decays over a day.

### 4. Attribution (`draw`)

Once a draw has ended, the probes say where it came from. Each cylinder's
litres are its heat lost over what a litre from its own outlet carries.
Its shares are those litres normalised. The heat lost is read from the
**balance sweep**, 8 minutes after the last litre, when the probes have
settled. The outlet's peak during the draw gives the delivered temperature.
The total is a **heat balance**: a volume from the probes, kept only as a
cross-check of the meter's.

The cross-check is **unreliable** for a draw under 20 L, during a possible
reheat (HW on or unknown, or a cylinder gaining energy), or when a cold
layer may be hiding between two probes. During a reheat, or with the
programmer's HW unknown, the shares are withheld, since the coil, not the
plumbing, would set the split; the nominal shares then weight the
delivered temperature and the heat balance.

A draw goes out twice: `draw_ended` about a minute after its last litre,
with the litres and kind, then `draw_balanced` at the balance sweep, with
the attribution.

### 5. The system (`engine`)

- **Totals** are the cylinders' summed. If any cylinder's estimate is
  unknown the totals are `null`, and `partial` gives the rest as a lower
  bound.
- **`low_hot_water`** sets when `usable_l40_low` falls below the configured
  level and clears above it plus the margin.
- **System state**: `drawing`, else `heating` if any cylinder is, else
  `cold` if every cylinder is cooling and settled and the warmest is within
  3 K of the room (smoothed over 12 hours; it clears above 3 + 2 K), else
  `cooling`, else `unknown`.
- **Faults**: a cylinder is **blind** from the first sweep whose probes
  can't be read, from 2 minutes without a sweep, or while tanktemp is
  offline (the fault's `reason`: `probes`, `stale`, `tanktemp_offline`). After 5 minutes blind it is **lost** (`tank_lost`,
  `/healthz` degraded); after 2 minutes of good sweeps it is restored.
- **The under-read**: after a rested draw a cylinder gave 2 L or more of,
  its outlet peak against its reading just before gives the fraction the
  probe reads low. The median of the last five is used.
- **The programmer** is unknown after 2.5 of its 15-minute heartbeats
  with no word from it.

## Outputs

| Where | What |
|---|---|
| `water/hot/state` | Retained. The system: totals, state, `low_hot_water`, the active draw, the programmer, the room, the meter. Once per sweep. |
| `water/hot/tank/{id}` | Retained. One cylinder: state, source, energy, litres, power, heat loss, fault. |
| `water/hot/events` | Draws, continuous flow, heating, state changes, faults. Not retained. |
| `water/hot/status` | Retained. STARTUP, HEARTBEAT, SHUTDOWN, and the last will. |
| The API | The state and tanks byte for byte, the last 50 draws, and the model. |
| `/healthz` | The inputs' ages, the config fetch, Influx, faults. |
| Influx | What went out on the wire, one measurement per kind. |

An unknown value is `null`, never 0. A new behaviour document takes a
restart; nothing learnt survives one, and a draw in progress is cut.

## Glossary

- **Sweep**: one round of tanktemp reading every cylinder's probes, about
  every 30 s. Its messages (one per cylinder, plus the meter's) share a
  timestamp; State goes out once the whole sweep is in.
- **Draw**: hot water running, as the meter counts it: from the first
  litre to 60 s after the last.
- **Drip**: litres from a slow leak or a tap not quite closed: lone litres
  with a long reed closure in a regular run. From the fifth, a continuous
  flow, never a draw; the four before stay one-litre draws.
- **Blind**: a cylinder that can't be estimated: its probes unreadable, no
  sweep for 2 minutes, or tanktemp offline. Unknown at once.
- **Lost**: blind for 5 minutes. Announced once, and `/healthz` degraded,
  until 2 minutes of good sweeps restore it.
- **Settle**: the probes moving after the water has stopped, as cold water
  finds its level and fittings recover. Power waits 12 minutes for it, and
  attribution 8.
- **Balance sweep**: the sweep 8 minutes after a draw's last litre, when
  the total heat lost has settled.
- **Loss fit**: the online fit of a cylinder's heat loss in W/K against the
  room.
- **Under-read**: how low the outlet probe reads at rest, heat-sunk by its
  pipe, as a fraction of the way to the cold feed. Learnt from draws,
  where the flow brings the true top past it.
- **Strat**: the stratified profile, where no layer is colder than one
  below it.
- **Event time**: time from the messages, not the clock.
