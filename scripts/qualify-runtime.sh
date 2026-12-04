#!/bin/sh
set -u

TMPDIR=${TMPDIR:-$HOME/.cache/wip-go-tmp}
mkdir -p "$TMPDIR" || exit 1
export TMPDIR

fail() {
    printf 'FAIL %s\n' "$*" >&2
    exit 1
}
pass() {
    printf 'PASS %s\n' "$*"
}
command -v curl >/dev/null 2>&1 || fail 'curl is required'
command -v python3 >/dev/null 2>&1 || fail 'python3 is required'
command -v strace >/dev/null 2>&1 || fail 'strace is required for deterministic drain qualification'

BASE=${WIP_SERVER_QUAL_BASE:-$HOME/.cache/wip-server-qualification}
mkdir -p "$BASE" || fail 'create qualification base'
ROOT=$(mktemp -d "$BASE/wip-server-runtime-qual.XXXXXX") || fail 'create disposable root'
RUN="$ROOT/run"
STATE="$ROOT/state"
mkdir -p "$RUN"
printf 'INFO disposable_root=%s\n' "$ROOT"

(
    cd "$(dirname "$0")/.." || exit 1
    CGO_ENABLED=0 GOTOOLCHAIN=go1.27.4 go build -o "$ROOT/wip-server-build" ./cmd/wip-server
) || fail 'build real wip-server executable'
cp "$ROOT/wip-server-build" "$RUN/wip-server" || fail 'copy executable outside source tree'
cd "$RUN" || fail 'enter disposable execution directory'
pass 'built and copied real executable outside source tree'

PORT=$(python3 - <<'PY'
import socket
s = socket.socket()
s.bind(("127.0.0.1", 0))
print(s.getsockname()[1])
s.close()
PY
)
[ -n "$PORT" ] || fail 'allocate loopback port'
EXTERNAL="http://127.0.0.1:$PORT"
printf 'INFO port=%s external=%s\n' "$PORT" "$EXTERNAL"

metadata() {
    python3 - "$STATE/wip-server.sqlite" "$1" <<'PY'
import sqlite3, sys
conn = sqlite3.connect(sys.argv[1])
row = conn.execute('select value from runtime_metadata where key = ?', (sys.argv[2],)).fetchone()
conn.close()
print(row[0] if row else '')
PY
}
health() {
    curl -fsS --max-time 2 "http://127.0.0.1:$PORT/health" 2>/dev/null
}
wait_health() {
    i=0
    while [ "$i" -lt 100 ]; do
        body=$(health) && { printf '%s' "$body"; return 0; }
        i=$((i + 1))
        sleep 0.1
    done
    return 1
}
json_field() {
    python3 -c 'import json,sys; print(json.load(sys.stdin).get(sys.argv[1], ""))' "$1"
}
stop_server() {
    pid=$1
    kill -TERM "$pid" 2>/dev/null || return 1
    i=0
    while kill -0 "$pid" 2>/dev/null; do
        [ "$i" -lt 100 ] || return 1
        i=$((i + 1))
        sleep 0.1
    done
    wait "$pid"
}

if [ -e "$STATE" ]; then fail 'disposable state unexpectedly exists before init'; fi
"$RUN/wip-server" init --state-dir "$STATE" --listen-port "$PORT" --external-url "$EXTERNAL" >init.out 2>init.err || {
    cat init.err >&2
    fail 'fresh init'
}
[ -f "$STATE/wip-server.sqlite" ] || fail 'init did not create database'
[ "$(stat -c '%a' "$STATE")" = 700 ] || fail 'state directory is not 0700'
[ "$(stat -c '%a' "$STATE/wip-server.sqlite")" = 600 ] || fail 'state database is not 0600'
FIRST_ID=$(metadata runtime.id)
FIRST_SETTINGS=$(metadata runtime.settings)
[ -n "$FIRST_ID" ] || fail 'initialized runtime identity missing'
printf 'INFO runtime_id=%s\n' "$FIRST_ID"
pass 'fresh init created owner-private state outside checkout'

"$RUN/wip-server" init --state-dir "$STATE" --listen-port "$PORT" --external-url "$EXTERNAL" >init-repeat.out 2>init-repeat.err
repeat_rc=$?
[ "$repeat_rc" -ne 0 ] || fail 'repeated init unexpectedly succeeded'
[ "$(metadata runtime.id)" = "$FIRST_ID" ] || fail 'repeated init changed runtime identity'
printf 'INFO repeated_init_rc=%s message=%s\n' "$repeat_rc" "$(cat init-repeat.err)"
pass 'repeated init refused without overwriting identity'

MISSING="$ROOT/missing-state"
"$RUN/wip-server" serve --state-dir "$MISSING" >missing.out 2>missing.err
missing_rc=$?
[ "$missing_rc" -ne 0 ] || fail 'serve missing state unexpectedly succeeded'
[ ! -e "$MISSING/wip-server.sqlite" ] || fail 'serve missing state created a database'
printf 'INFO missing_state_rc=%s message=%s\n' "$missing_rc" "$(cat missing.err)"
pass 'serve missing state refused without creating replacement database'

EMPTY="$ROOT/empty-state"
mkdir -m 700 "$EMPTY"
"$RUN/wip-server" serve --state-dir "$EMPTY" >empty.out 2>empty.err
empty_rc=$?
[ "$empty_rc" -ne 0 ] || fail 'serve empty state unexpectedly succeeded'
[ -z "$(ls -A "$EMPTY")" ] || fail 'serve empty state mutated state directory'
printf 'INFO empty_state_rc=%s message=%s\n' "$empty_rc" "$(cat empty.err)"
pass 'serve empty/misconfigured state refused without mutation'

# Matter 2 initialized valid state before the operator identity sidecar existed.
# Model that format without touching an original state directory.
mv "$STATE/instance" "$ROOT/initialized-instance.saved" || fail 'preserve sidecar for legacy-state control'
BEFORE=$(sha256sum "$STATE/wip-server.sqlite" | awk '{print $1}')
"$RUN/wip-server" serve --state-dir "$STATE" >first.out 2>first.err &
FIRST_PID=$!
FIRST_HEALTH=$(wait_health) || {
    cat first.err >&2
    fail 'first serve health readiness'
}
printf 'INFO first_health=%s\n' "$FIRST_HEALTH"
[ "$(printf '%s' "$FIRST_HEALTH" | json_field runtime_id)" = "$FIRST_ID" ] || fail 'health runtime identity mismatch'
pass 'first serve became healthy with stable runtime identity'
[ "$(cat "$STATE/instance")" = "$FIRST_ID" ] || fail 'legacy-state sidecar changed runtime identity'
[ "$(stat -c '%a' "$STATE/instance")" = 600 ] || fail 'legacy-state sidecar is not owner-private'
pass 'accepted pre-operator state remains servable with the same identity and private sidecar'

SPOOFED=$(curl -fsS --max-time 2 -H 'X-Forwarded-Proto: https' -H 'X-Forwarded-Host: attacker.example' "http://127.0.0.1:$PORT/health")
[ "$(printf '%s' "$SPOOFED" | json_field secure)" = 'False' ] || [ "$(printf '%s' "$SPOOFED" | json_field secure)" = 'false' ] || fail 'untrusted forwarded proto influenced health security evidence'
printf 'INFO untrusted_forwarded_health=%s\n' "$SPOOFED"
pass 'default empty proxy trust ignores spoofed forwarded proto'

"$RUN/wip-server" serve --state-dir "$STATE" >second.out 2>second.err
second_rc=$?
[ "$second_rc" -ne 0 ] || fail 'second concurrent serve unexpectedly succeeded'
[ "$(metadata runtime.id)" = "$FIRST_ID" ] || fail 'second concurrent serve changed runtime identity'
[ "$(metadata runtime.settings)" = "$FIRST_SETTINGS" ] || fail 'second concurrent serve changed settings'
AFTER_SECOND=$(sha256sum "$STATE/wip-server.sqlite" | awk '{print $1}')
[ "$AFTER_SECOND" = "$BEFORE" ] || fail "second concurrent serve changed database bytes: before=$BEFORE after=$AFTER_SECOND"
printf 'INFO second_serve_rc=%s sha256_before=%s after=%s message=%s\n' "$second_rc" "$BEFORE" "$AFTER_SECOND" "$(cat second.err)"
pass 'second concurrent serve refused by single-owner lock and preserved database bytes'

stop_server "$FIRST_PID"
first_stop_rc=$?
[ "$first_stop_rc" -eq 0 ] || fail 'first graceful shutdown exit'
printf 'INFO first_shutdown_rc=%s stderr=%s\n' "$first_stop_rc" "$(cat first.err)"
pass 'graceful shutdown drained and closed first owner'

rm -f drain-server.pid drain-client.json drain-client.done
strace -f -s 4096 -o drain.trace -e trace=read,pread64,write -e inject=write:delay_enter=500ms \
    sh -c 'echo $$ >"$0/run/drain-server.pid"; exec "$0/run/wip-server" serve --state-dir "$0/state"' "$ROOT" \
    >restart.out 2>restart.err &
TRACE_PID=$!
i=0
while ! grep -q 'Server running at' restart.err 2>/dev/null; do
    i=$((i + 1))
    [ "$i" -lt 200 ] || {
        cat restart.err >&2
        fail 'restart did not report readiness for drain qualification'
    }
    sleep 0.1
done
[ -s drain-server.pid ] || fail 'drain server pid file missing'
RESTART_PID=$(cat drain-server.pid)

python3 - "$PORT" <<'PYCLIENT' &
import json, time, urllib.request, sys
start = time.time()
try:
    response = urllib.request.urlopen('http://127.0.0.1:%s/health' % sys.argv[1], timeout=8)
    result = {'status': response.status, 'body': response.read().decode(), 'error': ''}
except Exception as exc:
    result = {'status': 0, 'body': '', 'error': repr(exc)}
result['elapsed'] = time.time() - start
open('drain-client.json', 'w').write(json.dumps(result))
open('drain-client.done', 'w').write(str(time.time()))
PYCLIENT
DRAIN_CLIENT_PID=$!
i=0
while ! grep -q 'User-Agent: Python-urllib' drain.trace 2>/dev/null; do
    i=$((i + 1))
    [ "$i" -lt 200 ] || fail 'in-flight drain request was not observed in the syscall trace'
    sleep 0.03
done
[ ! -e drain-client.done ] || fail 'drain request completed before SIGTERM; not an in-flight drain proof'
kill -TERM "$RESTART_PID" || fail 'send SIGTERM during in-flight drain request'
wait "$DRAIN_CLIENT_PID" || fail 'drain HTTP client failed'
[ -e drain-client.done ] || fail 'drain client did not complete after SIGTERM'
wait "$TRACE_PID"
restart_stop_rc=$?
[ "$restart_stop_rc" -eq 0 ] || fail "restart graceful shutdown exit=$restart_stop_rc"
cat > "$ROOT/check-drain-trace.py" <<'PYTRACE'
import re
import sys

lines = open(sys.argv[1], errors='replace').read().splitlines()
request = None
for index, line in enumerate(lines):
    match = re.match(r'\s*(\d+)\s+read\((\d+),', line)
    if match and 'GET /health' in line and 'User-Agent: Python-urllib' in line:
        request = (index, int(match.group(1)), int(match.group(2)))
        break
if request is None:
    raise SystemExit('Python /health request read was not observed')
request_index, request_pid, request_fd = request

response = None
for index in range(request_index + 1, len(lines)):
    line = lines[index]
    match = re.match(r'\s*(\d+)\s+write\((\d+),', line)
    # A Go request goroutine may move between OS threads after the read.
    # Correlate its socket, then require the write to resume on its writer thread.
    if not match or int(match.group(2)) != request_fd:
        continue
    if 'HTTP/1.1 200 OK' not in line or '<unfinished' not in line:
        continue
    size_match = re.search(r',\s*(\d+)\s*<unfinished', line)
    if not size_match:
        raise SystemExit('unfinished response write size was not captured')
    response = (index, int(size_match.group(1)), int(match.group(1)))
    break
if response is None:
    raise SystemExit('unfinished HTTP 200 write on the request socket was not observed')
response_index, response_size, response_pid = response

sigterm_index = None
for index in range(response_index + 1, len(lines)):
    if '--- SIGTERM' in lines[index]:
        sigterm_index = index
        break
if sigterm_index is None:
    raise SystemExit('SIGTERM after the unfinished response write was not observed')

resumed = None
for index in range(sigterm_index + 1, len(lines)):
    match = re.match(r'\s*(\d+)\s+<\.\.\. write resumed>\)\s*=\s*(\d+)', lines[index])
    if match and int(match.group(1)) == response_pid:
        resumed = (index, int(match.group(2)))
        break
if resumed is None:
    raise SystemExit('resumed write on the pending response thread was not observed after SIGTERM')
resumed_index, resumed_size = resumed
if resumed_size != response_size:
    raise SystemExit(f'resumed write byte count {resumed_size} does not match pending response write byte count {response_size}')
print(f'correlated read_thread={request_pid} write_thread={response_pid} fd={request_fd} request_line={request_index + 1} unfinished_line={response_index + 1} sigterm_line={sigterm_index + 1} resumed_line={resumed_index + 1} response_bytes={response_size}')
PYTRACE
python3 "$ROOT/check-drain-trace.py" drain.trace >drain-trace-check.out 2>&1 || { cat drain-trace-check.out >&2; fail 'syscall trace does not correlate the pending response thread/write across SIGTERM'; }
printf 'INFO drain_trace_%s\n' "$(cat drain-trace-check.out)"
python3 - drain.trace drain-tampered.trace <<'PYTAMPER' || fail 'create tampered drain-trace control'
import re
import sys
text = open(sys.argv[1], errors='replace').read()
match = re.search(r'<\.\.\. write resumed>\)\s*=\s*(\d+)', text)
if not match:
    raise SystemExit(1)
replacement = str(int(match.group(1)) + 1)
start, end = match.span(1)
open(sys.argv[2], 'w').write(text[:start] + replacement + text[end:])
PYTAMPER
if python3 "$ROOT/check-drain-trace.py" drain-tampered.trace >drain-tampered-check.out 2>&1; then
    fail 'tampered drain-trace control unexpectedly passed correlation validation'
fi
printf 'INFO drain_tampered_control_rejection=%s\n' "$(cat drain-tampered-check.out)"
pass 'tampered drain-trace control with mismatched resumed byte count was rejected'
DRAIN_STATUS=$(python3 -c 'import json; print(json.load(open("drain-client.json"))["status"])')
DRAIN_BODY=$(python3 -c 'import json; print(json.load(open("drain-client.json"))["body"])')
DRAIN_ELAPSED=$(python3 -c 'import json; print(json.load(open("drain-client.json"))["elapsed"])')
[ "$DRAIN_STATUS" = 200 ] || fail "drain health status=$DRAIN_STATUS"
[ "$(printf '%s' "$DRAIN_BODY" | json_field runtime_id)" = "$FIRST_ID" ] || fail 'restart changed runtime identity'
[ "$(printf '%s' "$DRAIN_BODY" | json_field ok)" = 'True' ] || [ "$(printf '%s' "$DRAIN_BODY" | json_field ok)" = 'true' ] || fail 'drain health was not ready'
[ "$(metadata runtime.settings)" = "$FIRST_SETTINGS" ] || fail 'restart changed settings'
printf 'INFO drain_status=%s elapsed_seconds=%s pending_at_sigterm=true health=%s\n' "$DRAIN_STATUS" "$DRAIN_ELAPSED" "$DRAIN_BODY"
pass 'SIGTERM during an in-flight /health response drained the request, returned 200, and exited cleanly'
printf 'INFO restart_health=%s\n' "$DRAIN_BODY"
pass 'clean reopen/restart preserved runtime identity and settings'

AFTER=$(sha256sum "$STATE/wip-server.sqlite" | awk '{print $1}')
[ "$AFTER" = "$BEFORE" ] || fail "restart/drain changed database bytes: before=$BEFORE after=$AFTER"
printf 'INFO database_sha256_before_serve=%s after_restart_shutdown=%s\n' "$BEFORE" "$AFTER"
pass 'restart owner shut down cleanly and preserved database bytes'

INCOMPATIBLE="$ROOT/incompatible-state"
cp -a "$STATE" "$INCOMPATIBLE" || fail 'copy state for incompatible-start proof'
python3 - "$INCOMPATIBLE/wip-server.sqlite" <<'PY'
import sqlite3, sys
conn = sqlite3.connect(sys.argv[1])
conn.execute("update runtime_metadata set value = '999' where key = 'schema.version'")
conn.commit()
conn.close()
PY
INCOMPAT_BEFORE=$(sha256sum "$INCOMPATIBLE/wip-server.sqlite" | awk '{print $1}')
"$RUN/wip-server" serve --state-dir "$INCOMPATIBLE" >incompatible.out 2>incompatible.err
incompatible_rc=$?
INCOMPAT_AFTER=$(sha256sum "$INCOMPATIBLE/wip-server.sqlite" | awk '{print $1}')
[ "$incompatible_rc" -ne 0 ] || fail 'serve incompatible state unexpectedly succeeded'
[ "$INCOMPAT_BEFORE" = "$INCOMPAT_AFTER" ] || fail 'incompatible failed start changed database bytes'
printf 'INFO incompatible_rc=%s sha256_before=%s after=%s message=%s\n' "$incompatible_rc" "$INCOMPAT_BEFORE" "$INCOMPAT_AFTER" "$(cat incompatible.err)"
pass 'incompatible startup refused before listening and preserved state bytes'

printf 'RESULT PASS runtime lifecycle qualification complete; evidence_root=%s\n' "$ROOT"
