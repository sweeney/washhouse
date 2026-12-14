#!/usr/bin/env bash
#
# Writes a new behaviour document to washhouse's namespace and deploys the
# build that needs it, back to back, for a change the running build
# refuses (it would not start on the new document, nor the new build on
# the old one):
#
#   deploy/cutover.sh --check DOC.json   # read-only: what it would do
#   deploy/cutover.sh DOC.json           # write and deploy, after a prompt
#   deploy/cutover.sh --yes DOC.json     # without the prompt
#   deploy/cutover.sh --restore          # the saved document back
#   deploy/cutover.sh --rollback         # the saved document back, then
#                                        # deploy.sh --rollback
#
# The order is enforced:
#   1. HEAD is committed and on origin/main (as deploy.sh needs), and the
#      build at HEAD accepts DOC.json (-check-behaviour).
#   2. The live document is saved, before anything is written, under
#      ~/washhouse-recordings/namespace/ (CUTOVER_SAVE_DIR): latest.json
#      is the one --restore writes back.
#   3. No draw is running ({base_topic}/state's active_draw is null),
#      since the restart cuts one; it waits up to DRAW_WAIT seconds (600).
#   4. DOC.json is written, read back and compared, then deploy.sh runs at
#      once: the running build refuses DOC.json if it restarts in between.
#   5. If the deploy fails, what deploy.sh's exit says decides the way
#      back: 1, nothing switched, so the saved document is written back;
#      3, switched but not serving, so the saved document goes back, then
#      deploy.sh --rollback; 4, the new build serves on the host and only
#      the public route fails, so nothing is undone. Anything else (5, a
#      failure after the switch began, or a code deploy.sh never gives)
#      is not guessed at: it stops and says what to look at.
#
# The prompt comes before the wait for no draw, so nothing waits on a
# person between the check and the write.
#
# A re-run after the document is written (the live one is DOC.json)
# writes nothing and deploys. The config service URL, the namespace and
# the base topic come from deploy/config.local.yaml; the broker from
# WASHHOUSE_BROKER or ~/washhouse-recordings/broker; the namespace is
# read and written with sweenet-auth's auth.py (SWEENET_AUTH), as the
# signed-in user, who needs the namespace's write role.
#
# Tests: deploy/cutover_test.sh.
set -euo pipefail

usage() { sed -n '3,14p' "$0" | sed 's/^# \{0,1\}//'; exit 2; }
die() { echo "cutover: $*" >&2; exit 1; }

CHECK="" YES="" RESTORE="" ROLLBACK="" DOC=""
while [ $# -gt 0 ]; do
    case "$1" in
        --check) CHECK=1 ;;
        --yes) YES=1 ;;
        --restore) RESTORE=1 ;;
        --rollback) RESTORE=1 ROLLBACK=1 ;;
        -h | --help) usage ;;
        -*) echo "cutover: unknown argument $1" >&2; usage ;;
        *) [ -z "$DOC" ] || usage; DOC=$1 ;;
    esac
    shift
done
if [ -n "$RESTORE" ]; then
    [ -z "$DOC" ] && [ -z "$CHECK" ] || die "--restore and --rollback take no document and no --check"
else
    [ -n "$DOC" ] || usage
    [ -s "$DOC" ] || die "no document at $DOC"
    DOC=$(cd "$(dirname "$DOC")" && pwd)/$(basename "$DOC")
fi

HERE=$(cd "$(dirname "$0")" && pwd)
REPO=$(cd "$HERE/.." && pwd)
DEPLOY=${CUTOVER_DEPLOY:-$HERE/deploy.sh}
CONFIG="$HERE/config.local.yaml"
[ -s "$CONFIG" ] || die "no deploy/config.local.yaml"
CONF_DIR="$HOME/washhouse-recordings"
SAVE_DIR=${CUTOVER_SAVE_DIR:-$CONF_DIR/namespace}
DRAW_WAIT=${DRAW_WAIT:-600}
DRAW_POLL=${DRAW_POLL:-15}

# yaml_get SECTION KEY, as deploy.sh's.
yaml_get() {
    awk -v s="$1" -v k="$2" '
        /^[^[:space:]#]/ { sec = $0; sub(/:.*/, "", sec) }
        sec == s && $0 ~ "^[[:space:]]+" k ":" {
            v = $0; sub(/^[^:]*:[[:space:]]*/, "", v); sub(/[[:space:]]+#.*$/, "", v)
            gsub(/^["\047]|["\047]$/, "", v); print v; exit
        }' "$CONFIG"
}
BASE_URL=$(yaml_get remote_config base_url)
NS=$(yaml_get remote_config namespace)
TOPIC="$(yaml_get mqtt base_topic)/state"
[ -n "$BASE_URL" ] && [ -n "$NS" ] || die "no remote_config.base_url or namespace in deploy/config.local.yaml"
[ "$TOPIC" != /state ] || die "no mqtt.base_topic in deploy/config.local.yaml"
NS_URL="${BASE_URL%/}/api/v1/config/$NS"

AUTH=${SWEENET_AUTH:-}
if [ -z "$AUTH" ]; then
    AUTH=$(ls -d "$HOME"/.claude/plugins/cache/sweeney/swee/*/skills/sweenet-auth/auth.py 2>/dev/null | sort -V | tail -n 1 || true)
fi
[ -n "$AUTH" ] && [ -f "$AUTH" ] || die "no sweenet-auth auth.py: set SWEENET_AUTH"
command -v python3 >/dev/null || die "python3 not found"

T=$(mktemp -d "${TMPDIR:-/tmp}/cutover.XXXXXX")
trap 'rm -rf "$T"' EXIT

# ns_get FILE: the live document into FILE. ns_put FILE: FILE becomes
# the live document, read back to check it is; any failure returns 1,
# never exits, so its caller can put the saved document back.
ns_get() { python3 "$AUTH" call "$NS_URL" >"$1" 2>"$T/err"; }
# is_doc FILE: FILE is a behaviour document, of either shape (an object
# with tanks), not an error or a wrapper around one.
is_doc() { python3 -c 'import json,sys; d=json.load(open(sys.argv[1])); sys.exit(not (isinstance(d, dict) and isinstance(d.get("tanks"), list)))' "$1" 2>/dev/null; }
same() { python3 -c 'import json,sys; sys.exit(json.load(open(sys.argv[1])) != json.load(open(sys.argv[2])))' "$1" "$2"; }
ns_put() {
    python3 "$AUTH" call -X PUT -d "$(cat "$1")" "$NS_URL" >/dev/null 2>"$T/err" || {
        echo "  ✗ the write failed: $(cat "$T/err")" >&2
        return 1
    }
    ns_get "$T/readback" || {
        echo "  ✗ can't read $NS back after writing it: $(cat "$T/err")" >&2
        return 1
    }
    same "$1" "$T/readback" || { echo "  ✗ $NS doesn't read back as written" >&2; return 1; }
}

confirm() {
    [ -z "$YES" ] || return 0
    printf '%s [y/N] ' "$1"
    local answer
    read -r answer || true
    case "$answer" in y | Y | yes) ;; *) die "nothing changed" ;; esac
}

# restore: the saved document back.
restore() {
    echo "=== Writing the saved document back to $NS ==="
    if ns_put "$SAVE_DIR/latest.json"; then
        echo "  ✓ $NS is the saved document again"
    else
        echo "  ✗ couldn't restore $NS: write $SAVE_DIR/latest.json to it by hand" >&2
        return 1
    fi
}

# ---------------------------------------------------------------------------
if [ -n "$RESTORE" ]; then
    [ -s "$SAVE_DIR/latest.json" ] || die "nothing saved at $SAVE_DIR/latest.json"
    is_doc "$SAVE_DIR/latest.json" || die "$SAVE_DIR/latest.json isn't a behaviour document; nothing written"
    if [ -z "$ROLLBACK" ]; then
        confirm "Write $SAVE_DIR/latest.json back to $NS?"
        restore || exit 1
        exit 0
    fi
    confirm "Write $SAVE_DIR/latest.json back to $NS, then roll washhouse back a release?"
    restore || exit 1
    echo "=== Rolling back ==="
    "$DEPLOY" --rollback --yes || die "the rollback failed (deploy.sh exit $?): $NS is the saved document"
    echo "=== Restored ==="
    exit 0
fi

echo "=== HEAD ==="
cd "$REPO"
[ -z "$(git status --porcelain)" ] || die "the tree has uncommitted changes: deploy a commit"
git fetch --quiet origin main || die "can't fetch origin/main"
git merge-base --is-ancestor HEAD origin/main || die "HEAD isn't on origin/main: merge and push it first"
COMMIT=$(git rev-parse --short HEAD)
echo "  $COMMIT"

echo "=== The build at HEAD checks $DOC ==="
command -v go >/dev/null || die "go not found"
go build -o "$T/washhouse" ./cmd/washhouse || die "can't build HEAD"
rc=0
out=$("$T/washhouse" -check-behaviour "$DOC" 2>&1) || rc=$?
printf '%s\n' "$out" | sed 's/^/  /'
[ "$rc" -eq 0 ] || die "the build at HEAD refuses $DOC; nothing written"

echo "=== $NS now ==="
ns_get "$T/live" || die "can't read $NS: $(cat "$T/err")"
is_doc "$T/live" || die "what $NS returned isn't a behaviour document (an object with tanks); nothing saved or written"
WRITE=1
if same "$T/live" "$DOC"; then
    WRITE=""
    echo "  already $DOC: nothing to write; deploying"
    [ -s "$SAVE_DIR/latest.json" ] || echo "  (and nothing is saved: --restore can't undo this)"
fi

echo "=== $TOPIC ==="
command -v mosquitto_sub >/dev/null || die "mosquitto_sub not found"
BROKER=${WASHHOUSE_BROKER:-}
[ -n "$BROKER" ] || { [ -s "$CONF_DIR/broker" ] && BROKER=$(head -n 1 "$CONF_DIR/broker"); }
[ -n "$BROKER" ] || die "no broker: set WASHHOUSE_BROKER, or write $CONF_DIR/broker"
PORT=1883
[ "${BROKER#*:}" = "$BROKER" ] || PORT=${BROKER##*:}
# drawing: 0 when a draw runs, 1 when none does; dies with no state.
drawing() {
    mosquitto_sub -h "${BROKER%%:*}" -p "$PORT" -t "$TOPIC" --retained-only -C 1 -W 5 >"$T/state" 2>/dev/null || true
    [ -s "$T/state" ] || die "no retained message on $TOPIC: is washhouse running?"
    python3 -c 'import json,sys; sys.exit(0 if json.load(open(sys.argv[1])).get("active_draw") is not None else 1)' "$T/state"
}
if [ -n "$CHECK" ]; then
    if drawing; then echo "  a draw is running: the deploy would wait for it"; else echo "  no draw running"; fi
    if [ -n "$WRITE" ]; then
        echo "--check: would save $NS, write $DOC to it, and deploy $COMMIT; nothing written"
    else
        echo "--check: would deploy $COMMIT; nothing written"
    fi
    exit 0
fi
if [ -n "$WRITE" ]; then
    confirm "Save $NS, write $DOC to it, and deploy $COMMIT at once, when no draw runs?"
else
    confirm "Deploy $COMMIT, when no draw runs?"
fi
waited=0
while drawing; do
    [ "$waited" -lt "$DRAW_WAIT" ] || die "a draw is still running after ${DRAW_WAIT}s; nothing written"
    echo "  a draw is running; waiting"
    sleep "$DRAW_POLL"
    waited=$((waited + DRAW_POLL))
done
echo "  no draw running"

if [ -n "$WRITE" ]; then
    echo "=== Saving $NS ==="
    mkdir -p "$SAVE_DIR"
    saved="$SAVE_DIR/$NS-$(date -u +%Y%m%dT%H%M%SZ).json"
    cp "$T/live" "$saved"
    cp "$T/live" "$SAVE_DIR/latest.json"
    echo "  $saved"
    echo "=== Writing $DOC to $NS ==="
    if ! ns_put "$DOC"; then
        restore || true
        die "nothing deployed"
    fi
    echo "  ✓ written and read back"
fi

echo "=== Deploying $COMMIT ==="
rc=0
"$DEPLOY" --yes || rc=$?
case $rc in
    0)
        echo "=== Cut over to $COMMIT ==="
        echo "  The document before is $SAVE_DIR/latest.json; deploy/cutover.sh --rollback puts both back."
        ;;
    1)
        restore || true
        die "the deploy stopped before the switch (exit 1): the build before still runs, on the saved document"
        ;;
    3)
        restore || die "the deploy switched but $COMMIT isn't serving, and $NS couldn't be restored: restore it, then deploy/deploy.sh --rollback"
        echo "=== Rolling back ==="
        "$DEPLOY" --rollback --yes || die "the rollback failed: $NS is the saved document; run deploy/deploy.sh --rollback"
        die "$COMMIT didn't serve: rolled back, on the saved document"
        ;;
    4)
        echo "cutover: $COMMIT serves on the host, but not at the public URL (the route, not the build)." >&2
        echo "  $NS stays $DOC: the running build needs it." >&2
        exit 4
        ;;
    *)
        echo "cutover: deploy.sh ended with exit $rc, which doesn't say whether it switched." >&2
        echo "  Nothing undone: $NS is $DOC. Look at what runs (its /healthz names its commit):" >&2
        echo "  the build before needs deploy/cutover.sh --restore; $COMMIT, not serving, needs" >&2
        echo "  deploy/cutover.sh --rollback; $COMMIT, serving, needs nothing." >&2
        exit 1
        ;;
esac
