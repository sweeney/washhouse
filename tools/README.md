# washhouse tools

Live-data tools, first written before washhouse existed: record what
washhouse reads, smoke-test the producers, and audit recordings after the
fact.
All are read-only on the broker and the hosts. No host, IP or site detail is
named here: the broker and tanktemp's `/healthz` URL come from flags, env, or
one-line files in `~/washhouse-recordings/` (`broker`, `tanktemp-healthz`).

| Tool | What it does |
|---|---|
| `record.sh start\|stop\|status` | Records tanktemp and washhouse (`water/hot/#`), boiler-sensor (`energy/boiler/#`), boiler-room ambient, the weather station (`tempest/#` and statehouse's device) and statehouse's hot-water devices to `~/washhouse-recordings/live-YYYYMMDD.log`, one file per UTC day, each starting with the retained messages. Reconnects after broker restarts. |
| `smoke.sh [--expect-meter] [--healthz URL] [--save DIR]` | One PASS/WARN/FAIL line per check: tanktemp online, fresh, all probes OK; tank states fresh; the meter's retained message against WIRE.md (field order, vocabulary, freshness, counters 0); `/healthz` meter `counting` and agreeing with MQTT; boiler-sensor heartbeat. Exit 0 / 1 FAIL / 2 WARN / 3 couldn't fetch. |
| `meter_audit.py FILE...` | Post-hoc audit of a recording: seq gaps and duplicates, count monotonic, pulse/open pairing and timing, sweep cadence, counter rises with the nearest boiler event, then washhouse's provisional reading: draws (a draw ends after a minute with no litre), flow, and the reed's duty. Exit 1 on a contract problem. |
| `meter_scenarios.py [OUTDIR]` | Writes the synthetic meter scenarios (built with `meter_audit_test.py`'s emitter) and `meter_audit.py`'s draws for each to `internal/meter/testdata/audit/`, where the Go meter consumer's parity test replays them. `test.sh` fails if they are stale. |
| `wirediff.py OLD NEW` | Compares two washreplay outputs (`-wire` or `-json`) field by field: messages paired by order within each topic, flattened, and each key path that differs counted (list indexes folded). Exit 1 if they differ. For reviewing a baseline change (README, Development). |
| `live.sh [--check] [--demo] [--config FILE] [--ws-port N] [--low L --margin L]` | Opens `live.html`, a live view of the hot-water system in the browser: tanktemp's probes and meter beside washhouse's reading of them (the water to plan on against the low threshold, each cylinder's state and power, draws as they run and after, the heat loss over time), with a line on every message saying what it means. It reads the broker and topics from `deploy/config.local.yaml` (or `--config`), connects over MQTT-over-WebSockets (port 9001, or `--ws-port`), and only subscribes. `--low`/`--margin` are the namespace's `low_hot_water_litres` and `low_hot_water_clear_margin_litres`, which aren't on the wire, to draw the threshold. `--demo` opens the page on a made-up demo you can drive, without a broker or config (the page also falls back to it when it can't reach one). Built on tanktemp's `tools/live.html`. Its logic is `live-core.js`, tested against the wire goldens (`live_core_test.js`); `live_page_check.sh` runs the page in headless Chrome. |
| `fixture_draws.py [--check]` | Writes `meter_audit.py`'s reading of every recorded fixture (total litres, and each draw's start, litres, duration and median flow) to `testdata/fixtures/draws.json`, for the Go meter consumer's fixture parity test. `--check` fails if the file is stale; `test.sh` runs it. |
| `test.sh` | Runs every test (unit, then local-broker tests for the shell tools). |

After a tanktemp deploy: `tools/smoke.sh --expect-meter`, then later
`tools/meter_audit.py ~/washhouse-recordings/live-*.log`.
