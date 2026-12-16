# washhouse: plan

What is still to do. How the service works is
[docs/HOW-IT-WORKS.md](docs/HOW-IT-WORKS.md); why each rule is as it is,
with the measurements and who asked, is
[docs/DECISIONS.md](docs/DECISIONS.md); the wire contract is
[docs/WIRE.md](docs/WIRE.md).

## Working with the other services

- tanktemp owns the raw facts (probes, the meter, `water/hot/tanktemp/`)
  and its `WIRE.md`, which is normative for what washhouse reads.
  washhouse owns the interpretation and everything else under
  `water/hot/`.
- Neither session edits the other's repo. Changes to shared docs go to
  the owning session as patches, one writer per file.
- washhouse changes to the API or the wire are reviewed by the statehouse
  and tanktemp sessions before merging.
- Decisions about the house go to the owner.

## Next

The simplification is deployed (DECISIONS.md, 16 Dec). What it leaves:

- **The old namespace.** `washhouse` stays while a rollback past the
  release that reads `washhouse_behaviour` might be wanted
  (`deploy/deploy.sh --rollback` takes the old name back with the old
  build); delete it when the owner says.
- **The tuning keys' names.** `/api/v1/model`'s `tuning` keeps the old
  namespace's key names (`ua_*`, `creep_*`, `draw_settle_s`); they can
  take the code's names (heat loss, drip, cylinder, room, drawing hold).
  Nothing reads them yet; it is an OpenAPI change, reviewed. With it, the
  README gains a table from each tuning key to its meaning.

## Open follow-ups

- **The outage hold (#39):** an outage that starts just after a sweep's
  meter reading isn't held.
- **The programmer's last will:** a SHUTDOWN delivered live should make
  HW and CH unknown at once. Through a bridge a replayed retained message
  arrives with retain 0, so the live bit can't rest on the flag alone:
  combine it with the will arriving after the last applied input in
  event time.
- **Power's settle tail:** after the 50 L shower the first power back
  still carried −1.3 kW of settling. Raise the 12-minute wait, or leave
  it documented in WIRE.md (`power_kw`); decide with more showers.
- **The heat source when HW goes off with CH on:** it flips to `ch`, and
  back to `hw` through the hold when CH goes off. CH heats neither tank,
  so it should stay `hw`.
- **Shares while one tank is blind:** draws in a blind spell get no
  shares. A fully known tank's litres could be given, and the blind
  one's as metered minus the rest.
- **One refused sweep** makes a tank unknown at once, which would split a
  heating spell. No recording has one outside a fault; wait for
  evidence.
- **`top_c`** is the profile top. It could be the outlet probe's last
  draw peak, decayed; the seam is the outlet reading before the profile
  is built (package profile).
- **The outlet split** (the attribution's fallback when a reheat masks a
  draw) could be re-fitted from more unmasked draws.
- **The loss fit's reference:** the loss is fitted against the boiler
  room. Fitting the reference temperature too, loss = UA·(T − T_ref),
  would fit a running secondary loop better.
- **A `hot_water_meter` series** in Influx: `count` per counting run from
  the meter's sweep messages, to reconcile a day's litres with cut draws
  and drip.
- **`http.audience`** is `warn`: switch to `enforce` once the log shows
  every caller's tokens name washhouse. The draws are an occupancy
  record.

## statehouse's side (in statehouse's repo)

1. A `washhouse` adapter: a draw as a `hot_water_draw` activity signal
   from `draw_started` to `draw_ended`'s `ended_at`, recovered from a
   retained `active_draw` at a restart; a continuous flow is never
   occupancy.
2. The cylinders, and the system, as devices carrying litres and stored
   energy.
3. The programmer's timers are not people: HW and CH out of occupancy
   and activity.
4. Ordering: deploy the statehouse that knows `adapters.washhouse`, then
   write its namespace, then restart it.

## Later

- Time-to-empty and time-to-full forecasts.
- A daily usage summary.
- A programme advisor, in the spirit of `hwplan.py`.
- Watching the pipe-lagging protocol (HOT-WATER-SYSTEM.md §8) through the
  loss fit.
- Moving statehouse, greenhouse and countinghouse onto common's
  `web/apiauth` and `web/serve`; sharing the status/LWT payloads and
  `deploy/lib.sh` once a third copy appears.

## Verification

- `make check`: vet, gofmt, staticcheck, `go test -race`, the tools tests;
  `make spectral` lints the OpenAPI. CI runs both.
- Every fixture's output is pinned by SHA-256 (README, Development): a
  refactoring leaves it identical.
- Before a deploy that changes behaviour, a live shadow: the new build
  as a second process against the real broker, publishing under
  `test/water/hot` for a day, with every input recorded beside both
  outputs so a difference can be replayed; every draw
  must match `tools/meter_audit.py` on the same recording, litre for
  litre, and `tools/smoke.sh` must pass throughout.
