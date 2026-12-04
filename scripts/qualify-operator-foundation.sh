#!/usr/bin/env bash
set -euo pipefail

TMPDIR=${TMPDIR:-$HOME/.cache/wip-go-tmp}
mkdir -p "$TMPDIR"
export TMPDIR

BASE=${WIP_SERVER_QUAL_BASE:-$HOME/.cache/wip-server-qualification}
mkdir -p "$BASE"
ROOT=$(mktemp -d "$BASE/operator-foundation.XXXXXX")
echo "INFO evidence_root=$ROOT"
BIN="$ROOT/wip-server"
GOTOOLCHAIN=go1.27.4 go build -o "$BIN" ./cmd/wip-server

PIDS=()
cleanup() {
  for pid in "${PIDS[@]:-}"; do
    kill "$pid" 2>/dev/null || true
  done
  for pid in "${PIDS[@]:-}"; do
    wait "$pid" 2>/dev/null || true
  done
}
trap cleanup EXIT

port() {
  python3 - <<'PY'
import socket
s=socket.socket()
s.bind(("127.0.0.1",0))
print(s.getsockname()[1])
s.close()
PY
}

wait_health() {
  local port=$1
  for _ in $(seq 1 100); do
    if curl -fsS "http://127.0.0.1:$port/health" 2>/dev/null; then
      return 0
    fi
    sleep 0.05
  done
  echo "server did not become healthy on $port" >&2
  return 1
}

start_server() {
  local state=$1 port=$2 out=$3
  "$BIN" serve --state-dir "$state" >"$out.stdout" 2>"$out.stderr" &
  STARTED_PID=$!
  PIDS+=("$STARTED_PID")
  wait_health "$port" >"$out.health"
}

stop_server() {
  local pid=$1
  kill "$pid" 2>/dev/null || true
  wait "$pid"
}

json_field() { jq -r "$1" <"$2"; }

PASSWORD_A="$ROOT/password-a"
PASSWORD_B="$ROOT/password-b"
printf 'first disposable password\n' >"$PASSWORD_A"
printf 'second disposable password\n' >"$PASSWORD_B"
chmod 600 "$PASSWORD_A" "$PASSWORD_B"

PORT_A=$(port)
PORT_B=$(port)
STATE_A="$ROOT/state-a"
STATE_B="$ROOT/state-b"
"$BIN" init --state-dir "$STATE_A" --listen-host 127.0.0.1 --listen-port "$PORT_A" >"$ROOT/init-a.json"
"$BIN" init --state-dir "$STATE_B" --listen-host 127.0.0.1 --listen-port "$PORT_B" >"$ROOT/init-b.json"
start_server "$STATE_A" "$PORT_A" "$ROOT/serve-a"
PID_A=$STARTED_PID
start_server "$STATE_B" "$PORT_B" "$ROOT/serve-b"
PID_B=$STARTED_PID
RUNTIME_A=$(json_field .runtime_id "$ROOT/serve-a.health")
RUNTIME_B=$(json_field .runtime_id "$ROOT/serve-b.health")
if [[ -z "$RUNTIME_A" || -z "$RUNTIME_B" || "$RUNTIME_A" == "$RUNTIME_B" ]]; then
  echo "simultaneous runtime identities were not distinct" >&2; exit 1
fi
echo "PASS two simultaneous instances have distinct runtime identities"

"$BIN" operator --state-dir "$STATE_A" account create --name 'Ada Operator' --email ada@example.test --password-file "$PASSWORD_A" >"$ROOT/create-a.json"
"$BIN" operator --state-dir "$STATE_B" account create --name 'Bea Operator' --email bea@example.test --password-file "$PASSWORD_B" >"$ROOT/create-b.json"
ACCOUNT_A=$(json_field .result.account.id "$ROOT/create-a.json")
ACCOUNT_B=$(json_field .result.account.id "$ROOT/create-b.json")
"$BIN" operator --state-dir "$STATE_A" account list >"$ROOT/accounts-a.json"
"$BIN" operator --state-dir "$STATE_B" account list >"$ROOT/accounts-b.json"
if [[ $(json_field '.result.accounts[0].email' "$ROOT/accounts-a.json") != ada@example.test || $(json_field '.result.accounts[0].email' "$ROOT/accounts-b.json") != bea@example.test ]]; then
  echo "simultaneous instance account data was not isolated" >&2; exit 1
fi
echo "PASS operator account provisioning through live sockets and instance data isolation"

python3 - "$STATE_A" <<'PY' >"$ROOT/wrong-instance-response.json"
import json, socket, sys, uuid
path=sys.argv[1]+"/operator.sock"
s=socket.socket(socket.AF_UNIX)
s.connect(path)
request={"protocol":1,"runtime_id":str(uuid.uuid4()),"operation":"account.list","params":{}}
s.sendall(json.dumps(request).encode()+b"\n")
out=b""
while True:
    b=s.recv(65536)
    if not b: break
    out+=b
print(out.decode(), end="")
PY
if [[ $(json_field .ok "$ROOT/wrong-instance-response.json") != false || $(json_field .error "$ROOT/wrong-instance-response.json") != *different* ]]; then
  echo "wrong-instance request was not refused" >&2; cat "$ROOT/wrong-instance-response.json" >&2; exit 1
fi
"$BIN" operator --state-dir "$STATE_A" account list >"$ROOT/accounts-after-wrong.json"
if [[ $(jq '.result.accounts|length' "$ROOT/accounts-after-wrong.json") != 1 ]]; then
  echo "wrong-instance request mutated account state" >&2; exit 1
fi
echo "PASS wrong-instance handshake refuses before mutation"

printf -v REMOTE_COMMAND '%q ' "$BIN" operator --state-dir "$STATE_A" organization create --account ada@example.test --name "Shared Ops" --slug shared-ops
ssh -o BatchMode=yes -o StrictHostKeyChecking=no -o UserKnownHostsFile="$ROOT/known-hosts" localhost \
  "$REMOTE_COMMAND" \
  >"$ROOT/ssh-organization-create.json" 2>"$ROOT/ssh-stderr.txt"
if [[ $(json_field .result.organization.slug "$ROOT/ssh-organization-create.json") != shared-ops ]]; then
  echo "SSH operator organization creation did not return expected durable result" >&2; cat "$ROOT/ssh-stderr.txt" >&2; exit 1
fi
"$BIN" operator --state-dir "$STATE_A" organization list --account ada@example.test >"$ROOT/organizations-a.json"
if [[ $(jq '[.result.organizations[].slug] | index("shared-ops")' "$ROOT/organizations-a.json") == null ]]; then
  echo "SSH organization mutation was not durable through local operator view" >&2; exit 1
fi
echo "PASS real SSH transport executed live operator administration"

# HTTP integration: real cookie login and authenticated /api/me through the
# serving executable, not a test-only server.
curl -sS -c "$ROOT/cookies" -o /dev/null -w '%{http_code}' "http://127.0.0.1:$PORT_A/sanctum/csrf-cookie" >"$ROOT/csrf-status"
XSRF=$(awk '$6=="XSRF-TOKEN"{print $7}' "$ROOT/cookies" | tail -1)
curl -sS -b "$ROOT/cookies" -c "$ROOT/cookies" -H 'Accept: application/json' -H 'Content-Type: application/json' -H "X-XSRF-TOKEN: $XSRF" \
  -d '{"email":"ada@example.test","password":"first disposable password"}' -o "$ROOT/login.json" -w '%{http_code}' "http://127.0.0.1:$PORT_A/login" >"$ROOT/login-status"
curl -sS -b "$ROOT/cookies" -o "$ROOT/me.json" -w '%{http_code}' "http://127.0.0.1:$PORT_A/api/me" >"$ROOT/me-status"
if [[ $(cat "$ROOT/login-status") != 200 || $(cat "$ROOT/me-status") != 200 || $(json_field .email "$ROOT/me.json") != ada@example.test ]]; then
  echo "integrated shared HTTP login/me failed" >&2; exit 1
fi
# Stateful cookie write without CSRF must not mutate.
curl -sS -b "$ROOT/cookies" -H 'Accept: application/json' -H 'Content-Type: application/json' \
  -d '{"name":"CSRF Negative","slug":"csrf-negative"}' -o "$ROOT/csrf-negative.json" -w '%{http_code}' "http://127.0.0.1:$PORT_A/api/organizations" >"$ROOT/csrf-negative-status"
if [[ $(cat "$ROOT/csrf-negative-status") != 419 ]]; then
  echo "missing-CSRF cookie write did not fail with 419" >&2; exit 1
fi
echo "PASS integrated shared HTTP login/me and centralized missing-CSRF control"

# Ambiguous target refusal: after a second account exists, omitting --account
# must fail before recovery mutation.
"$BIN" operator --state-dir "$STATE_A" account create --name 'Second Operator' --email second@example.test --password-file "$PASSWORD_B" >"$ROOT/create-second.json"
set +e
"$BIN" operator --state-dir "$STATE_A" account reset-password --password-file "$PASSWORD_B" >"$ROOT/ambiguous.out" 2>"$ROOT/ambiguous.err"
AMBIGUOUS_EXIT=$?
set -e
if [[ $AMBIGUOUS_EXIT == 0 || $(cat "$ROOT/ambiguous.err") != *ambiguous* ]]; then
  echo "ambiguous account reset was not refused" >&2; cat "$ROOT/ambiguous.err" >&2; exit 1
fi
# Original credentials still authenticate, proving the refusal preceded mutation.
curl -sS -c "$ROOT/cookies-ambiguous" -o /dev/null "http://127.0.0.1:$PORT_A/sanctum/csrf-cookie"
XSRF2=$(awk '$6=="XSRF-TOKEN"{print $7}' "$ROOT/cookies-ambiguous" | tail -1)
curl -sS -b "$ROOT/cookies-ambiguous" -H 'Accept: application/json' -H 'Content-Type: application/json' -H "X-XSRF-TOKEN: $XSRF2" \
  -d '{"email":"ada@example.test","password":"first disposable password"}' -o /dev/null -w '%{http_code}' "http://127.0.0.1:$PORT_A/login" >"$ROOT/post-ambiguous-login-status"
if [[ $(cat "$ROOT/post-ambiguous-login-status") != 200 ]]; then
  echo "ambiguous recovery refusal did not preserve original password" >&2; exit 1
fi
echo "PASS ambiguous destructive target refused before mutation"

# Explicit recovery through operator socket invalidates the existing session
# and permits the replacement password while preserving numeric identity.
"$BIN" operator --state-dir "$STATE_A" account reset-password --account "$ACCOUNT_A" --password-file "$PASSWORD_B" >"$ROOT/reset-a.json"
if [[ $(jq -r '.result.target.account.id' "$ROOT/reset-a.json") != "$ACCOUNT_A" ]]; then
  echo "recovery target did not report resolved account identity" >&2; exit 1
fi
curl -sS -b "$ROOT/cookies" -o /dev/null -w '%{http_code}' "http://127.0.0.1:$PORT_A/api/me" >"$ROOT/post-reset-old-session-status"
if [[ $(cat "$ROOT/post-reset-old-session-status") != 401 ]]; then
  echo "operator recovery did not invalidate existing session" >&2; exit 1
fi
curl -sS -c "$ROOT/cookies-reset" -o /dev/null "http://127.0.0.1:$PORT_A/sanctum/csrf-cookie"
XSRF3=$(awk '$6=="XSRF-TOKEN"{print $7}' "$ROOT/cookies-reset" | tail -1)
curl -sS -b "$ROOT/cookies-reset" -H 'Accept: application/json' -H 'Content-Type: application/json' -H "X-XSRF-TOKEN: $XSRF3" \
  -d '{"email":"ada@example.test","password":"second disposable password"}' -o /dev/null -w '%{http_code}' "http://127.0.0.1:$PORT_A/login" >"$ROOT/new-password-login-status"
if [[ $(cat "$ROOT/new-password-login-status") != 200 ]]; then
  echo "replacement password did not authenticate after operator recovery" >&2; exit 1
fi
echo "PASS explicit live recovery invalidates old credentials and permits replacement password"

# Graceful socket lifecycle: socket exists while owned and is removed only by
# the owning process at shutdown.
[[ -S "$STATE_A/operator.sock" ]] || { echo "operator socket absent while serving" >&2; exit 1; }
stop_server "$PID_A" >"$ROOT/stop-a.out" 2>"$ROOT/stop-a.err" || { echo "server A graceful shutdown failed" >&2; exit 1; }
[[ ! -e "$STATE_A/operator.sock" ]] || { echo "operator socket was not cleaned at shutdown" >&2; exit 1; }
echo "PASS owner-private socket lifecycle cleanup"

# Arbitrary non-socket path is never replaced/unlinked.
PORT_C=$(port)
STATE_C="$ROOT/state-c"
"$BIN" init --state-dir "$STATE_C" --listen-host 127.0.0.1 --listen-port "$PORT_C" >/dev/null
printf 'do not replace\n' >"$STATE_C/operator.sock"
chmod 600 "$STATE_C/operator.sock"
set +e
timeout 5 "$BIN" serve --state-dir "$STATE_C" >"$ROOT/refuse-file.out" 2>"$ROOT/refuse-file.err"
REFUSE_EXIT=$?
set -e
if [[ $REFUSE_EXIT == 0 || $(cat "$STATE_C/operator.sock") != 'do not replace' || $(cat "$ROOT/refuse-file.err") != *'not a socket'* ]]; then
  echo "regular-file socket path was replaced or not refused" >&2; cat "$ROOT/refuse-file.err" >&2; exit 1
fi
echo "PASS arbitrary operator path refusal without unlinking"

# A stale owner-owned Unix socket can be replaced only after connect refusal;
# the instance then serves normally.
PORT_D=$(port)
STATE_D="$ROOT/state-d"
"$BIN" init --state-dir "$STATE_D" --listen-host 127.0.0.1 --listen-port "$PORT_D" >/dev/null
python3 - "$STATE_D/operator.sock" <<'PY'
import socket,sys
s=socket.socket(socket.AF_UNIX)
s.bind(sys.argv[1])
s.close()
PY
"$BIN" serve --state-dir "$STATE_D" >"$ROOT/serve-d.stdout" 2>"$ROOT/serve-d.stderr" &
PID_D=$!
PIDS+=("$PID_D")
wait_health "$PORT_D" >"$ROOT/serve-d.health"
stop_server "$PID_D" >/dev/null 2>&1 || { echo "server D graceful shutdown failed" >&2; exit 1; }
echo "PASS stale owner-owned socket recovery and clean shutdown"

# Corrupted instance identity refuses startup before serving.
PORT_E=$(port)
STATE_E="$ROOT/state-e"
"$BIN" init --state-dir "$STATE_E" --listen-host 127.0.0.1 --listen-port "$PORT_E" >/dev/null
printf '00000000-0000-4000-8000-000000000000\n' >"$STATE_E/instance"
chmod 600 "$STATE_E/instance"
set +e
timeout 5 "$BIN" serve --state-dir "$STATE_E" >"$ROOT/wrong-identity.out" 2>"$ROOT/wrong-identity.err"
IDENTITY_EXIT=$?
set -e
if [[ $IDENTITY_EXIT == 0 || $(cat "$ROOT/wrong-identity.err") != *'does not match'* ]]; then
  echo "mismatched instance identity was not refused" >&2; cat "$ROOT/wrong-identity.err" >&2; exit 1
fi
echo "PASS wrong-instance identity startup refusal"

# Stop remaining instance. Secret-bearing inputs and session capture files are
# not needed as plaintext evidence after validation; redact them in place and
# scan every preserved artifact without printing any secret value.
stop_server "$PID_B" >/dev/null 2>&1 || { echo "server B graceful shutdown failed" >&2; exit 1; }
for file in "$PASSWORD_A" "$PASSWORD_B" "$ROOT/cookies" "$ROOT/cookies-ambiguous" "$ROOT/cookies-reset"; do
  [[ ! -e "$file" ]] || printf 'REDACTED-AFTER-USE\n' >"$file"
done
python3 - "$ROOT" <<'PY'
import json,os,sys
root=sys.argv[1]
secrets=['first disposable password','second disposable password']
offenders=[]; scanned=0
for base, dirs, files in os.walk(root):
    for name in files:
        path=os.path.join(base,name)
        try:
            if os.path.getsize(path)>64*1024*1024: continue
            data=open(path,'rb').read()
        except OSError:
            continue
        scanned+=1
        for index,secret in enumerate(secrets):
            if secret.encode() in data:
                offenders.append({'file':os.path.relpath(path,root),'secret_index':index})
out={'scanned_files':scanned,'plaintext_secret_offenders':offenders}
open(os.path.join(root,'secret-scan.json'),'w').write(json.dumps(out,indent=2)+'\n')
if offenders:
    print('plaintext password material appeared in preserved evidence',file=sys.stderr)
    sys.exit(1)
PY
echo "PASS passwords/session secrets confined to protected inputs or redacted evidence"

echo "RESULT PASS evidence_root=$ROOT"
