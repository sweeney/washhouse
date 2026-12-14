#!/usr/bin/env bash
# Tests for deploy/cutover.sh. The config service is a fake auth.py over a
# file (FAKE_NS); the broker a mosquitto_sub that reports a draw running
# for the first FAKE_DRAWS reads; deploy.sh a stub that logs, notes the
# document live when it ran, and exits FAKE_DEPLOY_RC; git and go are
# stubs, and the fake build refuses a document holding "bad". No host,
# no network.
#
# Usage: deploy/cutover_test.sh
# shellcheck disable=SC2034 # RC and the like are read in expect's eval strings
set -euo pipefail

HERE=$(cd "$(dirname "$0")" && pwd)
WORK=$(cd "$(mktemp -d "${TMPDIR:-/tmp}/cutover-test.XXXXXX")" && pwd)
trap 'rm -rf "$WORK"' EXIT
STUBS="$WORK/stubs"
mkdir -p "$STUBS"

stub() { printf '#!/usr/bin/env bash\n%s\n' "$3" >"$1/$2"; chmod +x "$1/$2"; }
LOGIT='echo "$(basename "$0") $*" >>"$FAKE_LOG"'

stub "$STUBS" git "$LOGIT"'
case "$1" in
    status) printf "%s" "${FAKE_DIRTY:-}" ;;
    fetch) ;;
    merge-base) exit "${FAKE_UNPUSHED:-0}" ;;
    rev-parse) echo abc1234 ;;
    *) exit 1 ;;
esac'
stub "$STUBS" go "$LOGIT"'
out=""
while [ $# -gt 0 ]; do [ "$1" != -o ] || out=$2; shift; done
cat >"$out" <<"EOS"
#!/usr/bin/env bash
[ "$1" = -check-behaviour ] || exit 2
if grep -q "\"bad\"" "$2"; then echo "config: bad: refused" >&2; exit 1; fi
echo "$2: ok"
EOS
chmod +x "$out"'
stub "$STUBS" sleep ":"
stub "$STUBS" mosquitto_sub 'echo "mosquitto_sub $*" >>"$FAKE_LOG"
[ -z "${FAKE_NO_STATE:-}" ] || exit 27
n=$(cat "$FAKE_HOME/reads" 2>/dev/null || echo 0)
echo $((n + 1)) >"$FAKE_HOME/reads"
if [ "$n" -lt "${FAKE_DRAWS:-0}" ]; then
    echo "{\"state\":\"drawing\",\"active_draw\":{\"draw_id\":\"d1\"}}"
else
    echo "{\"state\":\"cooling\",\"active_draw\":null}"
fi'
stub "$STUBS" deploy "$LOGIT"'
case "$1" in
    --yes) cp "$FAKE_NS" "$FAKE_HOME/ns-at-deploy"; exit "${FAKE_DEPLOY_RC:-0}" ;;
    --rollback) cp "$FAKE_NS" "$FAKE_HOME/ns-at-rollback"; exit "${FAKE_ROLLBACK_RC:-0}" ;;
    *) exit 2 ;;
esac'
cat >"$STUBS/auth.py" <<'EOF'
import os, sys
args = sys.argv[1:]
assert args[0] == "call", args
method, data, url = "GET", None, None
i = 1
while i < len(args):
    if args[i] == "-X": method = args[i + 1]; i += 2
    elif args[i] == "-d": data = args[i + 1]; i += 2
    else: url = args[i]; i += 1
with open(os.environ["FAKE_LOG"], "a") as f:
    f.write(f"auth {method} {url}\n")
assert url == "https://config.example/api/v1/config/washhouse", url
ns = os.environ["FAKE_NS"]
put_seen = os.path.join(os.path.dirname(ns), "put-seen")
if method == "GET":
    # FAKE_GET_FAIL_AFTER_PUT: the first read after the first write fails.
    if os.environ.get("FAKE_GET_FAIL_AFTER_PUT") and os.path.exists(put_seen) and not os.path.exists(put_seen + ".failed"):
        open(put_seen + ".failed", "w").close()
        print("network error talking to " + url, file=sys.stderr); sys.exit(1)
    print(open(ns).read())
elif method == "PUT":
    if os.environ.get("FAKE_PUT_FAIL"):
        print("  HTTP 403  PUT " + url, file=sys.stderr); sys.exit(1)
    open(put_seen, "w").close()
    if not os.environ.get("FAKE_PUT_LOST"):
        open(ns, "w").write(data)
    print('{"changed": true}')
EOF

cat >"$WORK/config.yaml" <<'EOF'
mqtt:
  broker: tcp://broker.example:1883
  base_topic: water/hot
http:
  listen: 127.0.0.1:8787
remote_config:
  base_url: https://config.example
  namespace: washhouse
EOF
echo '{"version": "old", "outlet_split": 0.6, "tanks": []}' >"$WORK/old.json"
echo '{"version": "slim", "tanks": []}' >"$WORK/slim.json"
echo '{"version": "bad", "tanks": []}' >"$WORK/bad.json"

fresh() {
    REPO="$WORK/repo-$RANDOM"
    mkdir -p "$REPO/deploy"
    cp "$HERE/cutover.sh" "$REPO/deploy/"
    cp "$WORK/config.yaml" "$REPO/deploy/config.local.yaml"
    export FAKE_HOME="$WORK/home-$RANDOM"
    mkdir -p "$FAKE_HOME"
    export FAKE_LOG="$FAKE_HOME/log" FAKE_NS="$FAKE_HOME/ns.json"
    cp "$WORK/old.json" "$FAKE_NS"
    : >"$FAKE_LOG"
    export SWEENET_AUTH="$STUBS/auth.py" CUTOVER_DEPLOY="$STUBS/deploy" CUTOVER_SAVE_DIR="$FAKE_HOME/saved"
    export WASHHOUSE_BROKER=broker.example
    unset FAKE_GET_FAIL_AFTER_PUT FAKE_DIRTY FAKE_UNPUSHED FAKE_DRAWS FAKE_NO_STATE FAKE_DEPLOY_RC FAKE_ROLLBACK_RC FAKE_PUT_FAIL FAKE_PUT_LOST DRAW_WAIT || true
}
run() { set +e; OUT=$(PATH="$STUBS:$PATH" bash "$REPO/deploy/cutover.sh" "$@" 2>&1 <"${STDIN:-/dev/null}"); RC=$?; set -e; }
# same A B: the two JSON files hold the same document.
same() { python3 -c 'import json,sys; sys.exit(json.load(open(sys.argv[1])) != json.load(open(sys.argv[2])))' "$1" "$2"; }
line() { grep -n -- "$1" "$FAKE_LOG" | head -n 1 | cut -d: -f1; }
puts() { grep -c "^auth PUT" "$FAKE_LOG" || true; }
deployed() { grep -q "^deploy --yes" "$FAKE_LOG"; }
rolled_back() { grep -q "^deploy --rollback" "$FAKE_LOG"; }

pass=0 fail=0
ok() { pass=$((pass + 1)); }
bad() { fail=$((fail + 1)); echo "FAIL: $1 (RC=$RC)"; printf '%s\n' "$OUT" | sed 's/^/    /'; }
expect() { if eval "$2"; then ok; else bad "$1"; fi; }

# --- --check: reads, writes nothing, saves nothing, deploys nothing.
fresh
run --check "$WORK/slim.json"
expect "check: exit 0" '[ $RC -eq 0 ] && [[ "$OUT" == *"--check: would save washhouse, write $WORK/slim.json to it, and deploy abc1234; nothing written"* ]]'
expect "check: nothing written or deployed" '[ "$(puts)" = 0 ] && ! deployed && [ ! -e "$CUTOVER_SAVE_DIR" ] && same "$FAKE_NS" "$WORK/old.json"'
expect "check: the build checked the document" '[[ "$OUT" == *"slim.json: ok"* ]]'
expect "check: says whether a draw runs" '[[ "$OUT" == *"no draw running"* ]]'
rm -f "$FAKE_HOME/reads"
FAKE_DRAWS=1 run --check "$WORK/slim.json"
expect "check: a draw running" '[ $RC -eq 0 ] && [[ "$OUT" == *"a draw is running: the deploy would wait for it"* ]]'

# --- The cutover: saved, written, read back, deployed, in that order.
fresh
run --yes "$WORK/slim.json"
expect "cutover: exit 0" '[ $RC -eq 0 ] && [[ "$OUT" == *"=== Cut over to abc1234 ==="* ]]'
expect "cutover: the old document saved" 'same "$CUTOVER_SAVE_DIR/latest.json" "$WORK/old.json" && ls "$CUTOVER_SAVE_DIR"/washhouse-2*Z.json >/dev/null'
expect "cutover: the namespace is the new document" 'same "$FAKE_NS" "$WORK/slim.json"'
expect "cutover: the deploy ran on the new document" 'same "$FAKE_HOME/ns-at-deploy" "$WORK/slim.json"'
expect "cutover: no draw, then write, then deploy" '[ "$(line "^mosquitto_sub")" -lt "$(line "^auth PUT")" ] && [ "$(line "^auth PUT")" -lt "$(line "^deploy --yes")" ]'
expect "cutover: read back after the write" '[ "$(grep -n "^auth GET" "$FAKE_LOG" | tail -n 1 | cut -d: -f1)" -gt "$(line "^auth PUT")" ]'
expect "cutover: the retained state on base_topic" 'grep -q "^mosquitto_sub -h broker.example -p 1883 -t water/hot/state --retained-only -C 1 -W 5$" "$FAKE_LOG"'
expect "cutover: no rollback" '! rolled_back'

# --- Run again: the document is already written, so nothing is written
# or saved over; it deploys.
rm "$FAKE_HOME/ns-at-deploy"
: >"$FAKE_LOG"
run --yes "$WORK/slim.json"
expect "again: deploys, writes nothing" '[ $RC -eq 0 ] && deployed && [ "$(puts)" = 0 ] && [[ "$OUT" == *"nothing to write; deploying"* ]]'
expect "again: the saved document is still the old one" 'same "$CUTOVER_SAVE_DIR/latest.json" "$WORK/old.json"'

# --- Refused before anything is written.
fresh
run --yes "$WORK/bad.json"
expect "refused by the build: exit 1" '[ $RC -eq 1 ] && [[ "$OUT" == *"the build at HEAD refuses"* ]] && [[ "$OUT" == *"bad: refused"* ]]'
expect "refused by the build: nothing written" '[ "$(puts)" = 0 ] && ! deployed && same "$FAKE_NS" "$WORK/old.json"'
for c in "FAKE_DIRTY=' M x.go'|uncommitted changes" "FAKE_UNPUSHED=1|HEAD isn't on origin/main" \
    "FAKE_NO_STATE=1|no retained message on water/hot/state"; do
    fresh
    eval "export ${c%%|*}"
    run --yes "$WORK/slim.json"
    want=${c#*|}
    expect "refused ($want)" '[ $RC -eq 1 ] && [[ "$OUT" == *"$want"* ]] && [ "$(puts)" = 0 ] && ! deployed'
done
fresh
run --yes "$WORK/nothing.json"
expect "refused: no document" '[ $RC -eq 1 ] && [[ "$OUT" == *"no document at"* ]] && [ "$(puts)" = 0 ]'
echo n >"$WORK/no"
STDIN="$WORK/no" run "$WORK/slim.json"
expect "answered no: nothing written" '[ $RC -eq 1 ] && [[ "$OUT" == *"nothing changed"* ]] && [ "$(puts)" = 0 ] && ! deployed && [ ! -e "$CUTOVER_SAVE_DIR" ]'

# --- A draw: it waits for it to end, then cuts over; one that outlasts
# DRAW_WAIT stops it with nothing written.
fresh
FAKE_DRAWS=2 run --yes "$WORK/slim.json"
expect "draw: waits, then cuts over" '[ $RC -eq 0 ] && [ "$(grep -c "^mosquitto_sub" "$FAKE_LOG")" = 3 ] && same "$FAKE_NS" "$WORK/slim.json"'
fresh
FAKE_DRAWS=99 DRAW_WAIT=30 run --yes "$WORK/slim.json"
expect "long draw: nothing written" '[ $RC -eq 1 ] && [[ "$OUT" == *"a draw is still running after 30s; nothing written"* ]] && [ "$(puts)" = 0 ] && ! deployed'
expect "long draw: the prompt came first" '[ "$(line "^mosquitto_sub")" -gt 0 ]'

# --- A write that fails or doesn't stick: the saved one goes back, and
# nothing deploys.
fresh
FAKE_PUT_FAIL=1 run --yes "$WORK/slim.json"
expect "write fails: exit 1, nothing deployed" '[ $RC -eq 1 ] && [[ "$OUT" == *"the write failed"* ]] && ! deployed && same "$FAKE_NS" "$WORK/old.json"'
fresh
FAKE_PUT_LOST=1 run --yes "$WORK/slim.json"
expect "write lost: exit 1, nothing deployed" '[ $RC -eq 1 ] && [[ "$OUT" == *"doesn'"'"'t read back as written"* ]] && ! deployed && same "$FAKE_NS" "$WORK/old.json"'

fresh
FAKE_GET_FAIL_AFTER_PUT=1 run --yes "$WORK/slim.json"
expect "read-back fails: the old document back, nothing deployed" '[ $RC -eq 1 ] && ! deployed && same "$FAKE_NS" "$WORK/old.json" && [ "$(puts)" = 2 ]'
expect "read-back fails: says the write may have happened" '[[ "$OUT" == *"can'"'"'t read washhouse back after writing it"* ]]'

# --- A live namespace that isn't a behaviour document (a wrapper, say)
# is never saved as one.
fresh
echo '{"data": {"tanks": []}}' >"$FAKE_NS"
run --yes "$WORK/slim.json"
expect "not a document: refused, nothing written" '[ $RC -eq 1 ] && [[ "$OUT" == *"isn'"'"'t a behaviour document"* ]] && [ "$(puts)" = 0 ] && ! deployed && [ ! -e "$CUTOVER_SAVE_DIR" ]'
run --check "$WORK/slim.json"
expect "not a document: --check says so" '[ $RC -eq 1 ] && [[ "$OUT" == *"isn'"'"'t a behaviour document"* ]]'

# --- deploy.sh's exit decides the way back.
fresh
FAKE_DEPLOY_RC=1 run --yes "$WORK/slim.json"
expect "deploy 1: the old document back, no rollback" '[ $RC -eq 1 ] && same "$FAKE_NS" "$WORK/old.json" && ! rolled_back && [[ "$OUT" == *"stopped before the switch"* ]]'
fresh
FAKE_DEPLOY_RC=3 run --yes "$WORK/slim.json"
expect "deploy 3: the old document back, then the rollback" '[ $RC -eq 1 ] && same "$FAKE_NS" "$WORK/old.json" && rolled_back && same "$FAKE_HOME/ns-at-rollback" "$WORK/old.json"'
expect "deploy 3: says so" '[[ "$OUT" == *"abc1234 didn'"'"'t serve: rolled back, on the saved document"* ]]'
fresh
FAKE_DEPLOY_RC=3 FAKE_ROLLBACK_RC=1 run --yes "$WORK/slim.json"
expect "deploy 3, rollback fails: says what's left" '[ $RC -eq 1 ] && [[ "$OUT" == *"run deploy/deploy.sh --rollback"* ]]'
fresh
FAKE_DEPLOY_RC=4 run --yes "$WORK/slim.json"
expect "deploy 4: the route; nothing undone" '[ $RC -eq 4 ] && same "$FAKE_NS" "$WORK/slim.json" && ! rolled_back && [[ "$OUT" == *"the route, not the build"* ]]'
for rc in 5 255; do
fresh
FAKE_DEPLOY_RC=$rc run --yes "$WORK/slim.json"
expect "deploy $rc: nothing undone, both ways back named" '[ $RC -eq 1 ] && same "$FAKE_NS" "$WORK/slim.json" && ! rolled_back && [[ "$OUT" == *"cutover.sh --restore"* ]] && [[ "$OUT" == *"cutover.sh --rollback"* ]]'
done

# --- --restore and --rollback, after a cutover.
fresh
run --yes "$WORK/slim.json"
: >"$FAKE_LOG"
run --restore --yes
expect "restore: the old document, no rollback" '[ $RC -eq 0 ] && same "$FAKE_NS" "$WORK/old.json" && ! rolled_back'
run --yes "$WORK/slim.json"
: >"$FAKE_LOG"
run --rollback --yes
expect "rollback: the old document, then the rollback" '[ $RC -eq 0 ] && same "$FAKE_HOME/ns-at-rollback" "$WORK/old.json" && [ "$(line "^auth PUT")" -lt "$(line "^deploy --rollback")" ]'
fresh
run --rollback --yes
expect "rollback: nothing saved" '[ $RC -eq 1 ] && [[ "$OUT" == *"nothing saved at"* ]] && [ "$(puts)" = 0 ] && ! rolled_back'
mkdir -p "$CUTOVER_SAVE_DIR"
echo '{"data": 1}' >"$CUTOVER_SAVE_DIR/latest.json"
run --restore --yes
expect "restore: a saved file that isn't a document" '[ $RC -eq 1 ] && [[ "$OUT" == *"isn'"'"'t a behaviour document"* ]] && [ "$(puts)" = 0 ]'
run --restore "$WORK/slim.json"
expect "restore takes no document" '[ $RC -eq 1 ] && [[ "$OUT" == *"take no document"* ]]'

echo "cutover_test: $pass passed, $fail failed"
[ "$fail" -eq 0 ]
