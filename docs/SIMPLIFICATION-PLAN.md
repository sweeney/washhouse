# washhouse: simplification plan

Written 13 Dec 2026 for the agent that will implement it. It was agreed
with the owner in a review session; the decisions are in
[Decisions](#decisions-made-by-the-owner), and what is still open is in
[Open questions](#open-questions-for-the-owner). Read `CLAUDE.md` first: its
rules still apply, except the one this plan changes (phase 1).

Nothing in this plan has been implemented. The only commit from the review
session is this file.

## Why

The owner's worry: the config is too big, its names are oblique, and that
is a sign the service will be hard to run and maintain for years. The
review agreed, and found the config is a cause as well as a symptom.

### What the review found

1. **The behaviour document is mostly algorithm tuning, not settings.** It
   has 72 distinct keys, all required, with no defaults. About 49 are
   fitted thresholds, physical constants (the specific heat of water), or
   timings that belong to other services' protocols. In the visible git
   history only one value was ever edited (`draw_to_mm`, a geometry
   correction); every other change added a new required key.
2. **The tests do not test what runs.** The fixtures pin behaviour at the
   example document's values. Production differs in four:

   | Key | Example | Live |
   |---|---|---|
   | `ambient_topic` | `zigbee2mqtt/climate_groundfloor_boiler-room` | `house/state/devices/climate_groundfloor_boiler-room` |
   | `thermal.ambient_stale` | `40m` | `60m` |
   | `low_hot_water_l` | `60` | `30` |
   | right tank `prior_ua_w_per_k` | `17` | `4` (its return valve is closed) |

   The other 68 keys were equal on 13 Dec 2026. Fetch `GET /api/v1/model`
   and diff again before phase 2; do not trust this table if time has
   passed.
3. **The config drives a lot of machinery.**
   - Three layers: the file structs in `internal/behaviour`,
     `engine.Config`, and each package's own `Config`, joined by about 70
     lines of field copying. The tank list is duplicated across them
     (`Tanks`, `Thermal.Tanks`, `Draw.Tanks`, two `OutletSplit`s) and then
     validated for equality.
   - `tools/config.html` and `tools/config-core.js` (about 1,600 lines)
     explain the document in a browser and re-implement its validation in
     JavaScript. `testdata/configtool/cases.jsonl` (1,870 cases) holds the
     two validators together.
   - Hot reload on SIGHUP. Because the document can change at runtime, the
     engine has six carry-over functions (`TakeOutlet`, `TakeSystem`,
     `TakeSweep`, `TakeFaults`, `TakeMeter`, and `meter.TakeCreep`) with a
     subtle ordering in `service.apply`. Several review-found bugs (#28,
     #31, #34) were in this path.
   - Every new required key needs "write the namespace before deploying
     the build". The commit that added two creep keys touched 28 files.
4. **The domain logic is sound but hard to read.**
   - `engine.Engine` is 1,092 lines and about 45 fields. It holds at least
     six independent small state machines.
   - Comments record history and provenance ("tanktemp's review of #18",
     "the owner, 24 Nov 2026") rather than what the code does now. The
     `thermal` package doc is a 100-line lab notebook. `PLAN.md`'s phase 6
     is one paragraph of about 1,500 words.
   - Internal names are terse: `done`, `see`, `pend`, `cands`, `sig`,
     `held`, `ambOK`, and four different "settle" settings.
   - There is no document that says how the service works today.
5. **The code is tank-agnostic, but that is unproven.** No non-test Go
   code names a tank or assumes two. But no test runs with one tank or
   three. It also assumes every tank is the same cylinder model, in
   parallel on one merged outlet, with one meter and one programmer.

### What is good and must survive

- The pure core, the boundaries test, event time, and the interfaces with
  contract tests.
- The fixtures and the wire goldens. They are what makes this refactor
  safe.
- `docs/WIRE.md` as the contract, and the split of work with tanktemp and
  statehouse.

## The target

### The new rule for config

Config holds **facts about this house** and **the owner's preferences**.
Algorithm tuning lives in code, as named values beside the logic they
tune, each with a comment saying what it is and why it has that value.

### The slim behaviour document (23 keys)

| Today | New key | Meaning |
|---|---|---|
| `ambient_topic` | `room_temperature_topic` | Where the boiler room's temperature is read |
| `meter.device_id` | `meter_device_id` | The hot-water meter |
| `cold_c` | `cold_feed_c` | Temperature of the cold feed |
| `low_hot_water_l` | `low_hot_water_litres` | Below this, hot water is low |
| `low_hot_water_margin_l` | `low_hot_water_clear_margin_litres` | It clears this far above the level |
| `vessel.capacity_l` | `cylinder.capacity_litres` | |
| `vessel.inner_diameter_mm` | `cylinder.inner_diameter_mm` | |
| `vessel.dome_depth_mm` | `cylinder.dome_depth_mm` | |
| `vessel.z0_mm` | `cylinder.water_bottom_height_mm` | Height of the inside of the bottom dome |
| `estimate.draw_from_mm` | `cylinder.cold_inlet_height_mm` | Drawable water starts here |
| `estimate.draw_to_mm` | `cylinder.hot_outlet_height_mm` | Drawable water ends here |
| `meter.bath_flow_l_per_min` | `draw_kinds.bath_min_flow_l_per_min` | |
| `meter.bath_min_litres` | `draw_kinds.bath_min_litres` | |
| `meter.shower_min_litres` | `draw_kinds.shower_min_litres` | |
| `meter.shower_min_duration` | `draw_kinds.shower_min_duration` | |
| `meter.shower_min_flow_l_per_min` | `draw_kinds.shower_min_flow_l_per_min` | |
| `tanks[].device_id` | unchanged | |
| `tanks[].prior_ua_w_per_k` | `tanks[].starting_heat_loss_w_per_k` | The loss fit starts from this after a restart |
| `tanks[].prior_outlet_underread` | `tanks[].starting_outlet_underread` | The outlet probe correction starts from this |
| `tanks[].outlet_split` | `tanks[].nominal_draw_share` | Fallback share of a draw when it can't be measured |
| `tanks[].probes[].position` | unchanged | |
| `tanks[].probes[].role` | unchanged | |
| `tanks[].probes[].height_mm` | unchanged | |

The owner has not yet confirmed these names (open question 4). The tanks
stay a list of any length, each with its own values: the right tank's
loss prior is 4 only because its valve is closed.

The slim document for the live house, in the new names:

```json
{
  "room_temperature_topic": "house/state/devices/climate_groundfloor_boiler-room",
  "meter_device_id": "hot_water_meter",
  "cold_feed_c": 10,
  "low_hot_water_litres": 30,
  "low_hot_water_clear_margin_litres": 10,
  "cylinder": {
    "capacity_litres": 200,
    "inner_diameter_mm": 460,
    "dome_depth_mm": 60,
    "water_bottom_height_mm": 150,
    "cold_inlet_height_mm": 281,
    "hot_outlet_height_mm": 1412
  },
  "draw_kinds": {
    "bath_min_flow_l_per_min": 10,
    "bath_min_litres": 20,
    "shower_min_litres": 20,
    "shower_min_duration": "180s",
    "shower_min_flow_l_per_min": 3
  },
  "tanks": [
    {
      "device_id": "hot_water_cylinder_left",
      "starting_heat_loss_w_per_k": 4,
      "starting_outlet_underread": 0.16,
      "nominal_draw_share": 0.11,
      "probes": [
        {"position": "bottom", "role": "inlet", "height_mm": 265},
        {"position": "lower", "role": "bulk", "height_mm": 400},
        {"position": "middle", "role": "bulk", "height_mm": 825},
        {"position": "upper", "role": "bulk", "height_mm": 945},
        {"position": "top", "role": "outlet", "height_mm": 1215}
      ]
    },
    {
      "device_id": "hot_water_cylinder_right",
      "starting_heat_loss_w_per_k": 4,
      "starting_outlet_underread": 0.17,
      "nominal_draw_share": 0.89,
      "probes": [
        {"position": "bottom", "role": "inlet", "height_mm": 265},
        {"position": "lower", "role": "bulk", "height_mm": 400},
        {"position": "middle", "role": "bulk", "height_mm": 825},
        {"position": "upper", "role": "return", "height_mm": 945},
        {"position": "top", "role": "outlet", "height_mm": 1215}
      ]
    }
  ]
}
```

### The 49 keys that move into code

Each becomes a named value in the package that uses it, set to the value
below (today's live value). The Go names are suggestions; pick plain ones.

| Package | Today's key | Value | What it is |
|---|---|---|---|
| service | `freshness.ahead` | 90s | An input dated further ahead than this is refused |
| service | `freshness.stale` | 90s | A retained sweep older than this is refused |
| service | `freshness.silence` | 2m | After this long with no tanktemp input, time moves by the clock |
| engine | `boiler_heartbeat` | 15m | boiler-sensor's heartbeat interval when it doesn't say |
| engine | `boiler_missed_heartbeats` | 2.5 | HW and CH are unknown after this many missed |
| engine | `recent_draws` | 50 | Ended draws kept for the API |
| engine | `tank_fault_after` | 5m | A blind tank is lost after this |
| engine | `tank_restore_after` | 2m | A lost tank is restored after this long read well |
| engine | `cold_on_k` | 3 | The system is cold within this of the room |
| engine | `cold_margin_k` | 2 | It stops being cold this much further above |
| engine | `cold_ambient_tau` | 12h | Smoothing of the room for the cold judgement |
| estimate | `heat_capacity_kwh_per_litre_k` | 4.186/3600 | Water's specific heat. Write it as that expression |
| estimate | `estimate.min_c` | 40 | "Hot" is at or above this |
| estimate | `estimate.mix_c` | 40 | Usable litres are of water at this (the wire's `usable_l40`) |
| estimate | `estimate.low_factor` | 0.85 | `usable_l40_low` is this fraction of `usable_l40` |
| vessel | `vessel.slice_mm` | 1 | Integration step |
| tank | `tanks[].trust_suspect` | false | Whether to use tanktemp's suspect readings |
| meter | `meter.draw_end` | 60s | A draw ends this long after its last litre |
| meter | `meter.update_every` | 60s | `draw_updated` at most this often |
| meter | `meter.stale_after` | 90s | The meter is stale after this |
| meter | `meter.creep_closed` | 10s | A reed closed this long makes a lone litre a drip candidate |
| meter | `meter.creep_min_litres` | 5 | A drip is this many regular lone litres |
| meter | `meter.creep_spread` | 0.3 | "Regular": gaps within this fraction of their median |
| meter | `meter.creep_window` | 2700s | Each drip litre within this of the last |
| thermal | `thermal.power_window` | 10m | Power is the slope over this much |
| thermal | `thermal.power_min_span` | 5m | With less span, power is unknown |
| thermal | `thermal.power_min_samples` | 3 | With fewer samples, power is unknown |
| thermal | `thermal.power_exclude` | inlet, outlet | Probe roles left out of the power's energy |
| thermal | `thermal.min_probes` | 2 | Fewer usable probes is unknown |
| thermal | `thermal.stale_after` | 2m | No sweep for this long is unknown |
| thermal | `thermal.heating_on_kw` | 0.5 | Heating starts at this power |
| thermal | `thermal.heating_off_kw` | 0.3 | Heating ends below this |
| thermal | `thermal.heating_on_after_draw_kw` | 1.5 | Heating soon after a draw needs this much |
| thermal | `thermal.draw_settle` | 60s | A tank is drawing this long after a draw ends |
| thermal | `thermal.power_settle` | 12m | Power is unknown this long after a draw |
| thermal | `thermal.source_hold` | 30m | A switched-off channel is still the source this long |
| thermal | `thermal.ua_tau` | 24h | The loss fit's memory |
| thermal | `thermal.ua_quiet` | 60m | The loss fit needs this long cooling first |
| thermal | `thermal.ua_min_delta_k` | 5 | The loss fit needs the tank this far above the room |
| thermal | `thermal.ambient_stale` | **60m** | A room reading older than this is no use |
| thermal | `tanks[].prior_hours` | 1 | How many hours of evidence the starting loss is worth |
| draw | `draw.share_settle` | 60s | The share sweep is this long after the last litre |
| draw | `draw.balance_settle` | 8m | The balance sweep is this long after the last litre |
| draw | `draw.max_sweep_gap` | 2m | How long to wait for either sweep |
| draw | `draw.min_reliable_litres` | 20 | The heat balance is unreliable below this |
| draw | `draw.gain_kwh` | 0.05 | A tank gaining this much during a draw is being heated |
| draw | `draw.thermocline_c` | 40 | The cold layer's edge |
| draw | `draw.gaps[].low`, `.high` | lower, middle | The probe pair the cold layer can hide between |

**How to hold them.** The tests are all in-package, and many unit tests
vary a threshold to reach a case. So give each package an unexported
`tuning` struct with one documented `defaultTuning` value, and keep the
public `Config` for site facts only. Production code always uses
`defaultTuning`; in-package tests may build a variant. This keeps the
existing unit tests almost unchanged. Do not turn the values into bare
`const`s if that means rewriting the tests that vary them.

## How we know nothing broke

Every refactoring step must leave the published output **byte for byte
identical**. Three nets:

1. **The existing tests**: wire goldens, the service-equals-replay test,
   the OpenAPI spec test in both directions, the fixture assertions.
2. **A new all-fixture baseline** (phase 0). Today only `shower-layered`
   has its full wire output pinned. The baseline pins every fixture.
3. **A live shadow before the one deploy** (phase 7).

The baseline is hashes, not text: the full outputs total about 23 MB (the
lost-bus fixture alone is 15 MB). Commit one SHA-256 per fixture and per
output mode, and give the test a flag that writes the real output to a
directory so a mismatch can be diffed locally.

The baseline is a refactoring guard, not the wire contract. `CLAUDE.md`'s
golden rule still governs the goldens. The baseline may be regenerated
only in a commit whose message says which output changed and why, and
only in the phases this plan marks as changing output.

A field-level comparison is far more useful than a line diff when
something does move. During the review, a short script that split each
`topic payload` line, flattened the JSON and counted differing key paths
per fixture showed at once that aligning the config changed only
`tank:ua_w_per_k`. Write the same helper early.

## Phases

Each phase is one or more commits on a branch. Only phases that change
`docs/WIRE.md` or the API go to the tanktemp and statehouse sessions for
review (phases 2 and 3). Nothing is deployed until phase 7.

### Phase 0: the safety net

No production code changes. The order matters: fixtures first, then the
example, then the baseline.

**0a. Re-cut the fixtures with statehouse's room message.**
The fixtures hold the old zigbee room topic. Live reads statehouse's
retained device message. The owner wants the fixtures on statehouse's.

- Re-cut from the original recordings under `~/washhouse-recordings/` if
  the `full-*.log` files hold
  `house/state/devices/climate_groundfloor_boiler-room` for the same
  spans. If they do not, make new recordings (the owner has agreed) and
  cut equivalent fixtures; `tools/record.sh` already subscribes to that
  topic.
- `scripts/fixture.py` has the zigbee topic as its `CLIMATE` constant;
  change what it keeps. Check what else of statehouse's device message
  must be stripped for privacy before it is committed (room names, device
  metadata), and keep `last_seen` shifted to the fake epoch like every
  other time. Extend the script's leak checks and its tests first.
- Recordings stay local. Draw times are an occupancy pattern.
- Expect outputs to move: a dated room reading advances event time, where
  a zigbee one did not, and statehouse republishes every 30 s. Review the
  field-level differences; they should be confined to `ambient_c` and
  timing around it. Anything else needs explaining before going on.
- If a fixture has to be replaced by a new recording rather than re-cut,
  its assertions (litres, kinds, shares) are rewritten against
  `tools/meter_audit.py` on the new recording, as the originals were.
  `testdata/fixtures/README.md` and `draws.json` change with it.
- `right-bus-lost` and `ch-only-right-reheat` have no room readings. See
  open question 1.
- Then delete the zigbee form from `ingest.decodeAmbient` and from
  `ingest.eventTime`'s comment, with the tests that cover it (red first:
  a test that a `{"temperature": …}` payload is no reading).

**0b. Align the example document with live.** In
`testdata/behaviour.example.json`: `ambient_topic` to statehouse's,
`thermal.ambient_stale` to `60m`, `low_hot_water_l` to `30`, the right
tank's `prior_ua_w_per_k` to `4`. The owner approved regenerating the
goldens for this.

What moved when the review tried three of these (without 0a):

- Across all eleven fixtures, exactly one field changed: the right tank's
  `ua_w_per_k`. `low_hot_water` and the room staleness changed nothing.
- Goldens to regenerate: `cmd/washreplay/testdata/shower-layered.txt`,
  `.jsonl` and `.wire`.
- Tests that pin the old values and need their pins updated:
  - `internal/behaviour`: `planConfig()` and the `"null"` case's
    `"low_hot_water_l": 60,` string in `behaviour_test.go`;
    `TestConfigExplorerMatchesTheDecoder` (copy the example into
    `tools/config.html`'s `sample` block).
  - `cmd/washhouse/service_test.go`: `TestReloadKeepsLowHotWater` and
    `TestReloadAppliesNewLowHotWaterLevels` replace the string
    `"low_hot_water_l": 60,`; `TestTanktempNeverHeardStillTicks` advances
    one hour and expects the room stale, which at 60m it is not (advance
    further).
- The engine, thermal and draw tests have their own hardcoded config
  copies (17 W/K, 60 L, 40m). **Leave them** (owner's decision): phase 2
  removes most of them.

**0c. The all-fixture baseline.** A test in `cmd/washreplay` that hashes
`-wire` and `-json -state-every 0` for every fixture against a committed
file. Add the same for the API: the spec test already serves every route
over every fixture; hash those responses too.

**0d. Prove N tanks.** Write these first and see whether they fail:

- One tank: a sweep, a metered draw through to `draw_balanced`, a blind
  spell to `tank_lost`. Shares are 1.
- Three tanks: the same, plus totals summed over three, the outlet shares
  summing to 1, and the first sweep after an outage waiting for all three.
- Through `publish` as well as the engine, so the topics and the state's
  tank list are covered.

If any fail, fix them here, each with its red reported. Synthetic inputs
are fine; no fixture exists for other counts.

**Done when:** `make check` is green, the baseline is committed, and the
N-tank tests pass.

### Phase 1: the rule

- Replace `CLAUDE.md`'s "Config is declared and strictly validated … no
  hardware or threshold value lives in code" with the new rule above.
  Keep strict validation (unknown keys refused, integers checked) for the
  keys that remain.
- Remove the `CLAUDE.md` line about the config rollout order if phase 2
  makes it moot, and keep the scripts rule.
- Get the owner's answer on the key names (open question 4) before
  phase 2.

### Phase 2: shrink the config

Changes `/api/v1/model` and wording in `docs/WIRE.md`: goes for review.

There is one deploy at the end, so there is no two-build migration: the
new build accepts only the slim document (open question 2).

1. **Introduce the tuning values, one package at a time**, in this order:
   vessel, estimate, tank, meter, thermal, draw, engine, service. For
   each: add `tuning` and `defaultTuning`, move the fields out of the
   public `Config`, move their validation to a test that
   `defaultTuning` is valid, and delete the keys from
   `internal/behaviour`. After each package the baseline must be
   identical.
2. **Collapse the layers.** One decoded struct for the slim document,
   strict as now, turned straight into what the engine needs. Give the
   tank list once: delete `Thermal.Tanks`, `Draw.Tanks` and the second
   `OutletSplit`, and the validation that they agree.
3. **Rename the keys** to the new names, in the decoder, the example, the
   docs and `tools/live.sh` (its `--low`/`--margin` help names the keys).
4. **Cross-key rules that remain** must still be validated: shares sum to
   1, device ids match `[a-z0-9_-]+` and are unique, probe positions are
   unique per tank, every tank has the probe pair the cold-layer check
   uses (now fixed in code as lower and middle, so a tank without them is
   a config error with a message that says so), inlet below outlet.
5. **`/api/v1/model`.** No consumer uses it yet (owner). Make it report
   the config as decoded plus the effective tuning values, so every
   number the service runs with is still visible. Declare its shape in
   `openapi.yaml`; today `behaviour` is an untyped object. The spec test
   must cover it both ways.
6. **`docs/WIRE.md`** names behaviour keys in at least these places:
   `thermal.stale_after`, `low_hot_water_l`, `cold_on_k`. Reword each to
   state the value or the new key. This is wording, not shape: add a
   changelog entry saying so.
7. **Docs in the same commits:** `README.md`, `deploy/config.example.yaml`
   comments, `testdata/fixtures/README.md`.

Before declaring done, fetch the live document again and confirm every
moved key still equals the coded value.

**Done when:** the document has 23 keys, the baseline is identical
(except `/api/v1/model`, regenerated once with the reason in the commit),
and `make check` is green.

### Phase 3: remove reload

Changes `docs/WIRE.md`: goes for review.

The owner decided: drop SIGHUP reload; only restart exists.

Delete:

- `service.apply`, `reload`, `reloadFrom`, the reload channel and its
  request types, the `latest` admitted-input map kept for replay, and the
  SIGHUP handling in `main.go`.
- `Engine.TakeOutlet`, `TakeSystem`, `TakeSweep`, `TakeFaults`,
  `TakeMeter`; `meter.Consumer.TakeCreep`; the tank's getters and setters
  that exist only for them (`OutletUnderreads`, `SetOutletUnderreads`,
  `FlowState` if unused after).
- `ExecReload` from `deploy/washhouse.service`.
- The 14 `TestReload…` tests, and reload cases in `fault_test.go` and
  elsewhere.
- `behaviour_applied_at` on `/healthz` becomes redundant with the start
  time; remove it or keep it equal to the start (say which in the spec).
- The recorder's `keep` on a behaviour change.

Keep: fetching the namespace at boot, refusing to start without it,
`-check-config`, and `-check-behaviour FILE`.

`docs/WIRE.md` promises things about reload (the Delivery section, the
cold judgement's carry-over, "a behaviour reload is a restart", the
changelog entry of 2026-12-06, the hold after an outage). Rewrite them to
say that applying new behaviour is a restart. Add a changelog entry. The
frozen v1 shapes do not change.

What consumers lose: a tank's fault spell, a drip's run, the held
`low_hot_water` and the cold judgement no longer survive a config change.
They already do not survive a deploy.

This phase touches the service loop: run `go test -race -count=200
./cmd/washhouse/` before calling it done.

**Done when:** no code path handles SIGHUP, the baseline is identical,
and the `-race -count=200` run is clean.

### Phase 4: delete the config explorer

Delete `tools/config.html`, `tools/config-core.js`,
`tools/config_core_test.js`, `testdata/configtool/`,
`internal/behaviour/configtool_test.go`, and their lines in
`tools/README.md`, `tools/test.sh` and the `Makefile`. A 23-key document
is explained by the comments in its example and by `/api/v1/model`.

Consider turning the example into a commented YAML or JSONC only if the
config service accepts it; otherwise document the keys in `README.md`.

### Phase 5: split the engine

No output changes. One extraction per commit, baseline identical after
each. Each new type is small, has its own unit tests, and takes event
time as an argument.

| New type | What it owns | Fields it takes from `Engine` |
|---|---|---|
| programmer | HW and CH, the heartbeat interval, silence | `hw`, `ch`, `boilerSeen`, `boilerAt`, `interval`, `silent` |
| room | The latest room reading, its smoothing | `ambOK`, `ambAt`, `ambC`, `roomOK`, `roomAt`, `roomC` |
| tank fault tracker | Blind, lost, restored, per tank | `tankSlot`'s `blindSince`, `reason`, `lost`, `lostAt`, `goodSince` |
| low-water latch | The hysteresis and its held value | `low` |
| system state | Drawing, heating, cold, cooling, unknown | `sys`, `sysSince`, `cold` |
| outlet learner | The outlet probe's resting under-read | `lastDrawEnd`, `outletRest` |
| sweep grouping | Which sweep an input belongs to, the hold after an outage | `sweepAt`, `lastSweep`, `afterOutage` |
| recent draws | The ring | `recent` |

`Engine` is left as wiring: it routes each input, runs the trackers in a
stated order, and collects events. `engine.go` should end well under 400
lines. Move the matching tests with each type rather than leaving them
all in `engine_test.go`.

Decide per type whether it is a file in `internal/engine` or its own
package. Prefer files unless something else needs it; every new core
package must be added to `boundaries_test.go`.

### Phase 6: docs, comments and names

No output changes.

1. **`docs/HOW-IT-WORKS.md`.** The service as it is today, for someone
   who has never seen it: inputs, the pipeline, each rule in a sentence
   or two, the outputs. State the topology assumption plainly: N
   identical cylinders, in parallel on one merged outlet, one meter, one
   programmer. Include a glossary (sweep, draw, drip, blind, lost,
   settle, loss fit, under-read). No dates, no review references.
2. **`docs/DECISIONS.md`.** The provenance that is now in comments and in
   `PLAN.md`: what was measured, when, and who asked. One dated entry per
   decision. House-specific measurements stay in
   `docs/HOT-WATER-SYSTEM.md`.
3. **Trim `PLAN.md`** (owner's decision) to what is still planned. Move
   the rest to `DECISIONS.md` or delete it if `HOW-IT-WORKS.md` covers
   it. Delete this file when the work is done, or fold what remains into
   `PLAN.md`.
4. **Comments.** A comment says what the code does and why it must.
   Remove review references, issue numbers, dates and "the owner said"
   from code (there were 39 in non-test Go). Remove left/right and other
   house specifics from code comments (34 mentions); the code is
   tank-agnostic and its comments should be too. Cut package docs to
   what a reader needs before the first function.
5. **Full rename** (owner's decision), tests included. At least:

   | Today | Suggestion |
   |---|---|
   | `Engine.done` | `finishInput` |
   | `Engine.see` / `advance` | `startAndAdvanceTo` / `advanceTo` |
   | `judgeFaults`, `judgeLow`, `judgeSystem` | named for what they update |
   | `tankSlot` | `tankRecord` |
   | `meter.Consumer.pend`, `cands` | `waitingLitre`, `dripCandidates` |
   | `thermal` `sig`, `decided`, `reported`, `episode` | `probeSet`, `heatingKnown`, `heatingReported`, `heatingSource` |
   | creep (code and comments) | drip, where the wire doesn't say otherwise |
   | `UA…` | `heatLoss…` |
   | the four "settle"s | names that say what is being waited for |
   | `ambient` | `room` |
   | `vessel` (package) | `cylinder`, if the rename is cheap |

   Wire field names and event names do **not** change: `ua_w_per_k`,
   `continuous_flow_started` and the rest are the contract.
   Do renames in commits that change nothing else, so the diff is
   reviewable as a rename.

### Phase 7: the one deploy

Run by the local agent, late.

1. Diff the live namespace against the coded tuning values one last
   time.
2. **Live shadow.** Run the new build locally against the real broker,
   publishing under `test/water/hot`, with the slim document from a local
   file path if `-check-behaviour` style loading allows, for a day.
   Compare its messages with the running service's on `water/hot`: they
   should be identical apart from the base topic and anything tied to
   start time (the loss fit restarts from its starting value).
3. Check the slim document with the new build:
   `washhouse -check-behaviour slim.json`.
4. Save the current namespace document somewhere local.
5. Write the slim document to the namespace, then deploy at once. The
   running old build does not re-read the namespace until it restarts,
   but if it restarts in between it will refuse the slim document, so
   keep the gap short.
6. **Rollback** is two steps, in this order: restore the saved namespace
   document, then `deploy/deploy.sh --rollback`.
7. `deploy/deploy.sh` and `bootstrap.sh` and their tests: remove anything
   that refers to reload. Keep `--check` first and `--yes`.

statehouse and tanktemp should know the date: consumers see a restart.

## Decisions made by the owner

| Topic | Decision |
|---|---|
| The config rule | Facts about the house and preferences in config; tuning in code |
| Per-tank values | Stay per tank and in config. N tanks named in config |
| Cold feed temperature, low-water margin, bath and shower thresholds | Stay in config |
| Key names | The implementer proposes (table above); owner to confirm |
| Right tank's loss prior | 4 goes into the example; regenerate the goldens |
| The tests' own config copies | Leave until phase 2 |
| Room reading in fixtures | Re-cut from the original recordings with statehouse's message, or make new recordings |
| statehouse's topic in a public repo | Fine |
| Reload | Dropped. SIGHUP and `ExecReload` removed; restart only |
| `/api/v1/model` | No consumers yet, so it may change |
| Baseline | SHA-256 hashes per fixture are acceptable |
| Shared cylinder shape | Leave as one shape until a second model exists |
| Comments | Clean up, including left/right |
| Renames | Full rename |
| `PLAN.md` | Trim |
| Reviews | Only phases that touch the API or the wire |
| Deploys | Late, by the local agent |
| Commit dates | "Now" was given for the plan commit. Ask again for the implementation's commits, as `CLAUDE.md` requires |

## Open questions for the owner

Asked in the review session and not yet answered. Each has a default the
plan assumes.

1. **Fixtures with no room readings** (`right-bus-lost`,
   `ch-only-right-reheat`): leave as they are? *Assumed: yes, unless the
   original recordings hold statehouse's message for those spans.*
2. **One build that accepts only the slim document**, with rollback as
   "restore the namespace, then `--rollback`"? *Assumed: yes, since
   nothing deploys until the end.*
3. **Does anything besides washhouse read the `washhouse` namespace?**
   Renaming keys would break it. *Assumed: no. `tools/live.sh` takes the
   level and margin as flags and does not read the namespace.*
4. **The key names**, especially `nominal_draw_share`,
   `starting_heat_loss_w_per_k` and `starting_outlet_underread`.
   *Assumed: as in the table.*
5. **Do the 21–22 Nov `full-*.log` recordings hold statehouse's room
   message?** The implementer can check this locally; it decides between
   re-cutting and recording afresh.

## Risks

- **Re-cut fixtures drift from the originals.** Any change beyond the
  room reading means the cut differs (span, de-duplication). Compare the
  non-room lines of each new fixture with the old one; they should be
  identical.
- **A moved key's live value changes before the deploy.** The final diff
  in phase 7 catches it.
- **A unit test silently stops testing its case** when its threshold
  becomes fixed. Where a test varied a value, keep varying it through
  `tuning`; do not delete the test to make the package compile. Keep the
  mutant habit: for each moved threshold, one test must fail if its value
  is changed.
- **The rename hides a behaviour change.** Renames go in their own
  commits, with the baseline identical.
- **The explorer's deletion removes the only prose description of some
  keys.** Carry each surviving key's description into the example or the
  README, and each moved key's into its tuning value's comment, before
  deleting.
