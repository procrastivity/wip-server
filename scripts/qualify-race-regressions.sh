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
command -v python3 >/dev/null 2>&1 || fail 'python3 is required'
command -v strace >/dev/null 2>&1 || fail 'strace is required for deterministic syscall-delay race qualification'

BASE=${WIP_SERVER_QUAL_BASE:-$HOME/.cache/wip-server-qualification}
mkdir -p "$BASE" || fail 'create qualification base'
ROOT=$(mktemp -d "$BASE/wip-server-race-qual.XXXXXX") || fail 'create disposable root'
printf 'INFO disposable_root=%s\n' "$ROOT"
SERVER_SRC=$(CDPATH= cd -- "$(dirname "$0")/.." && pwd)
SHARED_SRC=$(CDPATH= cd -- "$SERVER_SRC/../wip-sync" && pwd)
[ -f "$SHARED_SRC/shared/assembly.go" ] || fail 'shared wip-sync checkout is unavailable'

mkdir -p "$ROOT/control/wip-server" "$ROOT/control/wip-sync"
cp -a "$SERVER_SRC/cmd" "$SERVER_SRC/internal" "$SERVER_SRC/go.mod" "$SERVER_SRC/go.sum" "$ROOT/control/wip-server/" || fail 'copy wip-server control source'
cp -a "$SHARED_SRC/cmd" "$SHARED_SRC/shared" "$SHARED_SRC/go.mod" "$SHARED_SRC/go.sum" "$ROOT/control/wip-sync/" || fail 'copy wip-sync control source'
python3 - "$ROOT/control/wip-server/internal/server/app.go" "$ROOT/control/wip-server/internal/server/operator.go" <<'PY'
import sys
operator_path = sys.argv[2]
operator_source = open(operator_path).read()
operator_source = operator_source.replace('os.O_WRONLY|os.O_CREATE|os.O_EXCL', 'os.O_WRONLY|os.O_CREATE|os.O_TRUNC', 1)
open(operator_path, 'w').write(operator_source)
path = sys.argv[1]
s = open(path).read()
s = s.replace('lock, err := acquireInitialOwnership(filepath.Join(stateDir, lockFile))', 'lock, err := acquireOwnership(filepath.Join(stateDir, lockFile), true)', 1)
old = '''
	entries, err = directoryEntries(stateDir)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if entry.Name() != lockFile {
			return errors.New("state directory changed during initialization; init refuses to overwrite existing state")
		}
	}
'''
if old not in s:
    raise SystemExit('corrected initialization block not found for control removal')
s = s.replace(old, '', 1)
s = s.replace('shared.OpenSQLiteExisting(databasePath)', 'shared.OpenSQLite(databasePath)')
open(path, 'w').write(s)
PY
(
    cd "$ROOT/control/wip-server" || exit 1
    CGO_ENABLED=0 GOTOOLCHAIN=go1.27.4 go build -o "$ROOT/wip-server-original-control" ./cmd/wip-server
) || fail 'build original-behavior control executable'
(
    cd "$SERVER_SRC" || exit 1
    CGO_ENABLED=0 GOTOOLCHAIN=go1.27.4 go build -o "$ROOT/wip-server-corrected" ./cmd/wip-server
) || fail 'build corrected executable'
pass 'built original-behavior control and corrected executables'

json_field() {
    python3 -c 'import json,sys; print(json.load(open(sys.argv[1])).get(sys.argv[2], ""))' "$1" "$2" 2>/dev/null || true
}
metadata() {
    python3 - "$1" <<'PY'
import sqlite3, sys
conn = sqlite3.connect(sys.argv[1])
row = conn.execute('select value from runtime_metadata where key = ?', ('runtime.id',)).fetchone()
conn.close()
print(row[0] if row else '')
PY
}

run_init_race() {
    bin=$1
    label=$2
    dir="$ROOT/$label-init-state"
    mkdir -m 700 "$dir" || return 1
    strace -f -o "$ROOT/$label-init.trace" -e trace=openat -e inject=openat:delay_enter=1200ms:when=7 \
        "$bin" init --state-dir "$dir" --listen-port 19101 --external-url http://127.0.0.1:19101 \
        >"$ROOT/$label-a.out" 2>"$ROOT/$label-a.err" &
    delayed_pid=$!
    i=0
    while ! python3 - "$ROOT/$label-init.trace" "$dir" <<'INNER' 2>/dev/null
import sys
try:
    for line in open(sys.argv[1], errors='replace'):
        if sys.argv[2] in line and 'O_DIRECTORY' in line:
            raise SystemExit(0)
except FileNotFoundError:
    pass
raise SystemExit(1)
INNER
    do
        i=$((i + 1))
        [ "$i" -lt 100 ] || fail "$label initializer did not reach the pre-open state-directory inspection"
        sleep 0.05
    done
    "$bin" init --state-dir "$dir" --listen-port 19102 --external-url http://127.0.0.1:19102 \
        >"$ROOT/$label-b.out" 2>"$ROOT/$label-b.err"
    b_rc=$?
    wait "$delayed_pid"
    a_rc=$?
    if ! python3 - "$ROOT/$label-init.trace" "$dir/owner.lock" <<'PY'
import sys
for line in open(sys.argv[1], errors='replace'):
    if sys.argv[2] in line and '(DELAYED)' in line:
        raise SystemExit(0)
raise SystemExit(1)
PY
    then
        fail "$label init race did not deterministically delay owner.lock open"
    fi
    printf 'INFO %s_init_rc delayed=%s competitor=%s delayed_err=%s competitor_err=%s\n' \
        "$label" "$a_rc" "$b_rc" "$(cat "$ROOT/$label-a.err")" "$(cat "$ROOT/$label-b.err")"
    printf '%s %s' "$a_rc" "$b_rc" >"$ROOT/$label-init.rc"
}

run_init_race "$ROOT/wip-server-original-control" control
control_a=$(cut -d' ' -f1 "$ROOT/control-init.rc")
control_b=$(cut -d' ' -f2 "$ROOT/control-init.rc")
control_a_id=$(json_field "$ROOT/control-a.out" runtime_id)
control_b_id=$(json_field "$ROOT/control-b.out" runtime_id)
control_persisted=$(metadata "$ROOT/control-init-state/wip-server.sqlite")
[ "$control_a" -eq 0 ] && [ "$control_b" -eq 0 ] || fail 'original-behavior control did not reproduce two successful initializers'
[ -n "$control_a_id" ] && [ -n "$control_b_id" ] && [ "$control_a_id" != "$control_b_id" ] || fail 'original-behavior control did not produce competing identities'
[ "$control_persisted" = "$control_a_id" ] || fail 'original-behavior control did not overwrite the first identity with the delayed initializer identity'
printf 'INFO control competing_ids winner=%s delayed_overwrite=%s persisted=%s\n' "$control_b_id" "$control_a_id" "$control_persisted"
pass 'process-level regression control fails safely on original behavior: competing initializers both succeeded and identity was overwritten'

run_init_race "$ROOT/wip-server-corrected" corrected
corrected_a=$(cut -d' ' -f1 "$ROOT/corrected-init.rc")
corrected_b=$(cut -d' ' -f2 "$ROOT/corrected-init.rc")
corrected_successes=$(( (corrected_a == 0) + (corrected_b == 0) ))
[ "$corrected_successes" -eq 1 ] || fail "corrected competing initializers successes=$corrected_successes, want exactly one"
corrected_winner_id=$(json_field "$ROOT/corrected-b.out" runtime_id)
[ -n "$corrected_winner_id" ] || corrected_winner_id=$(json_field "$ROOT/corrected-a.out" runtime_id)
corrected_persisted=$(metadata "$ROOT/corrected-init-state/wip-server.sqlite")
[ -n "$corrected_winner_id" ] && [ "$corrected_persisted" = "$corrected_winner_id" ] || fail 'corrected initializer did not preserve exactly the winning identity'
printf 'INFO corrected persisted_id=%s successes=%s\n' "$corrected_persisted" "$corrected_successes"
pass 'corrected competing initializers produced exactly one success and never overwrote persisted identity'

run_serve_create_race() {
    bin=$1
    label=$2
    dir="$ROOT/$label-serve-state"
    "$bin" init --state-dir "$dir" --listen-port 19103 --external-url http://127.0.0.1:19103 >"$ROOT/$label-serve-init.out" 2>"$ROOT/$label-serve-init.err" || return 1
    original_hash=$(sha256sum "$dir/wip-server.sqlite" | awk '{print $1}')
    strace -f -o "$ROOT/$label-serve.trace" -e trace=open -e inject=open:delay_enter=1200ms:when=1 \
        "$bin" serve --state-dir "$dir" >"$ROOT/$label-serve.out" 2>"$ROOT/$label-serve.err" &
    serve_pid=$!
    sleep 0.25
    mv "$dir/wip-server.sqlite" "$dir/original.sqlite" || fail "$label could not remove database before delayed SQLite open"
    wait "$serve_pid"
    serve_rc=$?
    if ! python3 - "$ROOT/$label-serve.trace" "$dir/wip-server.sqlite" <<'PY'
import sys
for line in open(sys.argv[1], errors='replace'):
    if sys.argv[2] in line and '(DELAYED)' in line:
        raise SystemExit(0)
raise SystemExit(1)
PY
    then
        fail "$label serve race did not deterministically delay the real SQLite database open"
    fi
    replacement_hash=''
    if [ -f "$dir/wip-server.sqlite" ]; then
        replacement_hash=$(sha256sum "$dir/wip-server.sqlite" | awk '{print $1}')
    fi
    printf 'INFO %s_serve_rc=%s original_sha256=%s replacement=%s stderr=%s\n' \
        "$label" "$serve_rc" "$original_hash" "${replacement_hash:-none}" "$(cat "$ROOT/$label-serve.err")"
    printf '%s %s' "$serve_rc" "$replacement_hash" >"$ROOT/$label-result.rc"
}

run_serve_create_race "$ROOT/wip-server-original-control" control-serve
control_serve_rc=$(cut -d' ' -f1 "$ROOT/control-serve-result.rc")
control_replacement=$(cut -d' ' -f2- "$ROOT/control-serve-result.rc")
[ "$control_serve_rc" -ne 0 ] || fail 'original-behavior serve control unexpectedly succeeded'
[ -n "$control_replacement" ] || fail 'original-behavior serve control did not reproduce replacement database creation'
pass 'process-level regression control fails safely on original behavior: disappearing database was recreated by SQLite open'

run_serve_create_race "$ROOT/wip-server-corrected" corrected-serve
corrected_serve_rc=$(cut -d' ' -f1 "$ROOT/corrected-serve-result.rc")
corrected_replacement=$(cut -d' ' -f2- "$ROOT/corrected-serve-result.rc")
[ "$corrected_serve_rc" -ne 0 ] || fail 'corrected serve unexpectedly succeeded after database disappearance'
[ -z "$corrected_replacement" ] || fail 'corrected serve created a replacement database'
[ -f "$ROOT/corrected-serve-serve-state/original.sqlite" ] || fail 'corrected serve race lost the renamed original fixture copy'
pass 'corrected serve database disappearance failed without creating a replacement database'

printf 'RESULT PASS race regression qualification complete; evidence_root=%s\n' "$ROOT"
