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
cleanup() {
    [ -n "${SERVER_PID:-}" ] && kill -TERM "$SERVER_PID" 2>/dev/null || true
    [ -n "${TRAEFIK_PID:-}" ] && kill -TERM "$TRAEFIK_PID" 2>/dev/null || true
    [ -n "${RELAY_PID:-}" ] && kill -TERM "$RELAY_PID" 2>/dev/null || true
}
trap cleanup EXIT
command -v curl >/dev/null 2>&1 || fail 'curl is required'
command -v python3 >/dev/null 2>&1 || fail 'python3 is required'
command -v openssl >/dev/null 2>&1 || fail 'openssl is required'

TRAEFIK_VERSION=v3.8.0
TRAEFIK_SHA256=266f4b02a3c9d16880c6d913053c6358df8163e296b6f0899ed4544d0a742bd6
BASE=${WIP_SERVER_QUAL_BASE:-$HOME/.cache/wip-server-qualification}
mkdir -p "$BASE" || fail 'create qualification base'
ROOT=$(mktemp -d "$BASE/wip-server-proxy-qual.XXXXXX") || fail 'create disposable root'
RUN="$ROOT/run"
STATE="$ROOT/state"
TOOLS="$ROOT/tools"
mkdir -p "$RUN" "$TOOLS"
printf 'INFO disposable_root=%s\n' "$ROOT"

if [ -n "${TRAEFIK_BIN:-}" ]; then
    cp "$TRAEFIK_BIN" "$TOOLS/traefik" || fail 'copy supplied Traefik binary'
else
    ARCHIVE="$ROOT/traefik_${TRAEFIK_VERSION}_linux_amd64.tar.gz"
    URL="https://github.com/traefik/traefik/releases/download/${TRAEFIK_VERSION}/traefik_${TRAEFIK_VERSION}_linux_amd64.tar.gz"
    curl -fL --retry 2 -o "$ARCHIVE" "$URL" || fail 'download pinned Traefik release'
    ACTUAL=$(sha256sum "$ARCHIVE" | awk '{print $1}')
    [ "$ACTUAL" = "$TRAEFIK_SHA256" ] || fail "Traefik archive sha256 $ACTUAL did not match pinned $TRAEFIK_SHA256"
    tar -xzf "$ARCHIVE" -C "$TOOLS" traefik || fail 'extract Traefik binary'
fi
chmod +x "$TOOLS/traefik"
printf 'INFO traefik_version='; "$TOOLS/traefik" version 2>/dev/null | awk '/^Version:/ {print $2; found=1} END {if (!found) print "unknown"}'
pass 'pinned real Traefik binary available'

(
    cd "$(dirname "$0")/.." || exit 1
    CGO_ENABLED=0 GOTOOLCHAIN=go1.27.4 go build -o "$ROOT/wip-server-build" ./cmd/wip-server
) || fail 'build real wip-server executable'
cp "$ROOT/wip-server-build" "$RUN/wip-server" || fail 'copy executable outside source tree'
cd "$RUN" || fail 'enter disposable execution directory'
pass 'built and copied real executable outside source tree'

free_port() {
    python3 - <<'PY'
import socket
s = socket.socket()
s.bind(("127.0.0.1", 0))
print(s.getsockname()[1])
s.close()
PY
}
BACKEND_PORT=$(free_port)
RELAY_PORT=$(free_port)
PROXY_PORT=$(free_port)
while [ "$RELAY_PORT" = "$BACKEND_PORT" ]; do RELAY_PORT=$(free_port); done
while [ "$PROXY_PORT" = "$BACKEND_PORT" ] || [ "$PROXY_PORT" = "$RELAY_PORT" ]; do PROXY_PORT=$(free_port); done
EXTERNAL_HOST="wip-server.test:$PROXY_PORT"
printf 'INFO backend_port=%s relay_port=%s proxy_port=%s external=%s\n' "$BACKEND_PORT" "$RELAY_PORT" "$PROXY_PORT" "$EXTERNAL_HOST"

cat > relay.py <<'PY'
import socket
import sys
import threading

listen_port = int(sys.argv[1])
backend_port = int(sys.argv[2])

def pipe(source, target):
    try:
        while True:
            data = source.recv(65536)
            if not data:
                break
            target.sendall(data)
    except OSError:
        pass
    finally:
        for sock in (source, target):
            try:
                sock.shutdown(socket.SHUT_RDWR)
            except OSError:
                pass

server = socket.socket()
server.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEADDR, 1)
server.bind(("127.0.0.1", listen_port))
server.listen()
while True:
    client, _ = server.accept()
    try:
        upstream = socket.socket()
        upstream.bind(("127.0.0.2", 0))
        upstream.connect(("127.0.0.1", backend_port))
    except OSError:
        client.close()
        continue
    threading.Thread(target=pipe, args=(client, upstream), daemon=True).start()
    threading.Thread(target=pipe, args=(upstream, client), daemon=True).start()
PY
python3 relay.py "$RELAY_PORT" "$BACKEND_PORT" >relay.out 2>relay.err &
RELAY_PID=$!

"$RUN/wip-server" init --state-dir "$STATE" --listen-host 127.0.0.1 --listen-port "$BACKEND_PORT" --external-url "https://$EXTERNAL_HOST" --trusted-proxy 127.0.0.2 >init.out 2>init.err || {
    cat init.err >&2
    fail 'initialize backend with trusted proxy boundary'
}
pass 'initialized backend trusting only simulated proxy peer 127.0.0.2'

"$RUN/wip-server" serve --state-dir "$STATE" >server.out 2>server.err &
SERVER_PID=$!
json_bool() {
    python3 -c 'import json,sys; print(str(json.load(sys.stdin).get(sys.argv[1], "")).lower())' "$1"
}
json_string() {
    python3 -c 'import json,sys; print(json.load(sys.stdin).get(sys.argv[1], ""))' "$1"
}
wait_direct_health() {
    i=0
    while [ "$i" -lt 100 ]; do
        body=$(curl --noproxy '*' -fsS --max-time 1 "http://127.0.0.1:$BACKEND_PORT/health" 2>/dev/null) && { printf '%s' "$body"; return 0; }
        i=$((i + 1))
        sleep 0.1
    done
    return 1
}
DIRECT_HEALTH=$(wait_direct_health) || {
    cat server.err >&2
    fail 'backend direct health readiness'
}
printf 'INFO direct_health=%s\n' "$DIRECT_HEALTH"
pass 'private backend healthy on loopback'

HOSTIP=$(hostname -I 2>/dev/null | awk '{print $1}')
if [ -n "$HOSTIP" ]; then
    if curl --noproxy '*' -fsS --connect-timeout 1 --max-time 2 "http://$HOSTIP:$BACKEND_PORT/health" >nonloopback.out 2>nonloopback.err; then
        fail 'backend unexpectedly reachable through non-loopback host address'
    fi
    printf 'INFO nonloopback_refused=%s\n' "$(cat nonloopback.err)"
    pass 'plaintext backend is not exposed on the non-loopback host address'
else
    printf 'INFO nonloopback_check=skipped-no-host-address\n'
fi

DIRECT_SPOOF=$(curl --noproxy '*' -fsS --max-time 2 -H 'X-Forwarded-Proto: https' -H 'X-Forwarded-Host: attacker.example' "http://127.0.0.1:$BACKEND_PORT/health") || fail 'direct spoofed request failed before response'
[ "$(printf '%s' "$DIRECT_SPOOF" | json_bool secure)" = false ] || fail 'untrusted direct spoofed forwarded proto was trusted'
printf 'INFO direct_spoofed_health=%s\n' "$DIRECT_SPOOF"
pass 'untrusted direct spoofed forwarded headers are ignored'

openssl req -x509 -newkey rsa:2048 -nodes -keyout "$ROOT/key.pem" -out "$ROOT/cert.pem" -days 1 -subj '/CN=wip-server.test' -addext 'subjectAltName=DNS:wip-server.test' -addext 'basicConstraints=critical,CA:TRUE' >openssl.out 2>openssl.err || {
    cat openssl.err >&2
    fail 'generate disposable certificate'
}
pass 'generated disposable wip-server.test certificate'

cat > "$ROOT/static.yaml" <<YAML
entryPoints:
  websecure:
    address: "127.0.0.1:$PROXY_PORT"
providers:
  file:
    filename: "$ROOT/dynamic.yaml"
log:
  level: ERROR
YAML
cat > "$ROOT/dynamic.yaml" <<YAML
http:
  routers:
    wip-server:
      rule: "PathPrefix(\`/\`)"
      entryPoints:
        - websecure
      service: wip-server
      tls: {}
  services:
    wip-server:
      loadBalancer:
        servers:
          - url: "http://127.0.0.1:$RELAY_PORT"
tls:
  certificates:
    - certFile: "$ROOT/cert.pem"
      keyFile: "$ROOT/key.pem"
YAML
"$TOOLS/traefik" --configFile "$ROOT/static.yaml" >traefik.out 2>traefik.err &
TRAEFIK_PID=$!

external_curl() {
    curl --noproxy '*' --cacert "$ROOT/cert.pem" --resolve "wip-server.test:$PROXY_PORT:127.0.0.1" --max-time 2 "$@" "https://wip-server.test:$PROXY_PORT/health"
}
wait_external_health() {
    i=0
    while [ "$i" -lt 100 ]; do
        body=$(external_curl -fsS 2>/dev/null) && { printf '%s' "$body"; return 0; }
        i=$((i + 1))
        sleep 0.1
    done
    return 1
}
EXTERNAL_HEALTH=$(wait_external_health) || {
    cat traefik.err >&2
    fail 'external HTTPS health through Traefik'
}
[ "$(printf '%s' "$EXTERNAL_HEALTH" | json_bool secure)" = true ] || fail 'trusted proxy HTTPS scheme was not applied'
EXTERNAL_SEEN_HOST=$(printf '%s' "$EXTERNAL_HEALTH" | json_string host)
printf '%s' "$EXTERNAL_SEEN_HOST" | grep -q '^wip-server\.test' || fail "trusted proxy external host was not applied: $EXTERNAL_SEEN_HOST"
printf 'INFO external_health=%s\n' "$EXTERNAL_HEALTH"
pass 'real Traefik external HTTPS reaches private backend with trusted scheme and host'

if curl --noproxy '*' --resolve "wip-server.test:$PROXY_PORT:127.0.0.1" -fsS --max-time 2 "https://wip-server.test:$PROXY_PORT/health" >untrusted-ca.out 2>untrusted-ca.err; then
    fail 'certificate validation unexpectedly succeeded without the disposable CA'
fi
printf 'INFO certificate_validation_failure=%s\n' "$(cat untrusted-ca.err)"
pass 'external endpoint uses a real TLS certificate validated by curl'

PROXIED_SPOOF=$(external_curl -fsS -H 'X-Forwarded-Proto: http' -H 'X-Forwarded-Host: attacker.example') || fail 'proxied spoofed request failed before response'
[ "$(printf '%s' "$PROXIED_SPOOF" | json_bool secure)" = true ] || fail 'client-spoofed forwarded proto survived Traefik to the trusted backend'
PROXIED_HOST=$(printf '%s' "$PROXIED_SPOOF" | json_string host)
printf '%s' "$PROXIED_HOST" | grep -q '^wip-server\.test' || fail "client-spoofed forwarded host survived Traefik: $PROXIED_HOST"
printf 'INFO proxied_spoofed_health=%s\n' "$PROXIED_SPOOF"
pass 'real Traefik overwrites client-spoofed forwarded headers before trusted forwarding'

kill -TERM "$TRAEFIK_PID" 2>/dev/null || fail 'terminate Traefik'
wait "$TRAEFIK_PID" 2>/dev/null
TRAEFIK_PID=
kill -TERM "$SERVER_PID" 2>/dev/null || fail 'terminate backend'
wait "$SERVER_PID"
server_rc=$?
[ "$server_rc" -eq 0 ] || fail 'backend graceful shutdown after proxy qualification'
SERVER_PID=
kill -TERM "$RELAY_PID" 2>/dev/null || true
wait "$RELAY_PID" 2>/dev/null || true
RELAY_PID=
printf 'INFO backend_shutdown_rc=%s\n' "$server_rc"
pass 'proxy, relay, and backend shut down cleanly'

printf 'RESULT PASS real Traefik proxy qualification complete; evidence_root=%s\n' "$ROOT"
