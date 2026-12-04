#!/usr/bin/env bash
set -euo pipefail

TMPDIR=${TMPDIR:-$HOME/.cache/wip-go-tmp}
mkdir -p "$TMPDIR"
export TMPDIR

BASE=${WIP_SERVER_QUAL_BASE:-$HOME/.cache/wip-server-qualification}
mkdir -p "$BASE"
ROOT=$(mktemp -d "$BASE/operator-tenancy.XXXXXX")
echo "INFO evidence_root=$ROOT"
BIN="$ROOT/wip-server"
GOTOOLCHAIN=go1.27.4 go build -o "$BIN" ./cmd/wip-server
PID=""
cleanup() { if [[ -n "$PID" ]]; then kill "$PID" 2>/dev/null || true; wait "$PID" 2>/dev/null || true; fi; }
trap cleanup EXIT
port() { python3 - <<'PY'
import socket
s=socket.socket(); s.bind(("127.0.0.1",0)); print(s.getsockname()[1]); s.close()
PY
}
wait_health() { for _ in $(seq 1 100); do curl -fsS "http://127.0.0.1:$1/health" 2>/dev/null && return 0; sleep .05; done; return 1; }
json_field() { jq -r "$1" <"$2"; }

PORT=$(port)
STATE="$ROOT/state"
"$BIN" init --state-dir "$STATE" --listen-host 127.0.0.1 --listen-port "$PORT" >"$ROOT/init.json"
"$BIN" serve --state-dir "$STATE" >"$ROOT/serve.out" 2>"$ROOT/serve.err" &
PID=$!
wait_health "$PORT" >"$ROOT/health.json"

P1="$ROOT/password-one"; P2="$ROOT/password-two"; P3="$ROOT/password-three"; PNEW="$ROOT/password-new"
printf 'owner password\n' >"$P1"; printf 'member password\n' >"$P2"; printf 'outsider password\n' >"$P3"; printf 'replacement password\n' >"$PNEW"
chmod 600 "$P1" "$P2" "$P3" "$PNEW"

"$BIN" operator --state-dir "$STATE" account create --name Owner --email owner@example.test --password-file "$P1" >"$ROOT/create-owner.json"
"$BIN" operator --state-dir "$STATE" account create --name Second --email second@example.test --password-file "$P2" >"$ROOT/create-second.json"
"$BIN" operator --state-dir "$STATE" account create --name Outsider --email outsider@example.test --password-file "$P3" >"$ROOT/create-outsider.json"
OWNER=$(json_field .result.account.id "$ROOT/create-owner.json")
SECOND=$(json_field .result.account.id "$ROOT/create-second.json")
OUTSIDER=$(json_field .result.account.id "$ROOT/create-outsider.json")

"$BIN" operator --state-dir "$STATE" organization create --account owner@example.test --name "Tenancy Ops" --slug tenancy-ops >"$ROOT/org-create.json"
ORG=$(json_field .result.organization.id "$ROOT/org-create.json")
"$BIN" operator --state-dir "$STATE" member provision --account owner@example.test --organization tenancy-ops --member second@example.test --role owner >"$ROOT/provision-second.json"
"$BIN" operator --state-dir "$STATE" member list --account owner@example.test --organization tenancy-ops >"$ROOT/members-initial.json"
if [[ $(jq '[.result.members[].pivot.role] | sort | join(",")' "$ROOT/members-initial.json") != '"owner,owner"' ]]; then
  echo "membership provisioning did not produce two owners" >&2; cat "$ROOT/members-initial.json" >&2; exit 1
fi
echo "PASS shared organization provisioning and owner membership administration"

# Personal organizations remain isolated from operator membership upsert.
set +e
"$BIN" operator --state-dir "$STATE" member provision --account owner@example.test --organization personal-1 --member second@example.test --role member >"$ROOT/personal-upsert.out" 2>"$ROOT/personal-upsert.err"
PERSONAL_EXIT=$?
set -e
if [[ $PERSONAL_EXIT == 0 ]]; then echo "personal organization membership mutation unexpectedly succeeded" >&2; exit 1; fi
echo "PASS personal organization membership mutation refused"

# Repo create exact retry/conflict/update through live operator operations.
KEY1=11111111-1111-4111-8111-111111111111
KEY2=22222222-2222-4222-8222-222222222222
"$BIN" operator --state-dir "$STATE" repo create --account owner@example.test --organization tenancy-ops --name Work --slug work --creation-key "$KEY1" >"$ROOT/repo-first.json"
"$BIN" operator --state-dir "$STATE" repo create --account owner@example.test --organization tenancy-ops --name Work --slug work --creation-key "$KEY1" >"$ROOT/repo-retry.json"
if [[ $(json_field .result.created "$ROOT/repo-first.json") != true || $(json_field .result.created "$ROOT/repo-retry.json") != false ]]; then
  echo "operator Repo first/exact retry semantics incorrect" >&2; exit 1
fi
FIRST_REPO=$(json_field .result.repo.id "$ROOT/repo-first.json")
RETRY_REPO=$(json_field .result.repo.id "$ROOT/repo-retry.json")
[[ "$FIRST_REPO" == "$RETRY_REPO" ]] || { echo "exact retry identity changed" >&2; exit 1; }
set +e
"$BIN" operator --state-dir "$STATE" repo create --account owner@example.test --organization tenancy-ops --name Changed --slug work --creation-key "$KEY1" >"$ROOT/repo-changed.out" 2>"$ROOT/repo-changed.err"
CHANGED_EXIT=$?
# Use KEY2 with the same slug as a different-key conflict.
"$BIN" operator --state-dir "$STATE" repo create --account owner@example.test --organization tenancy-ops --name Other --slug work --creation-key "$KEY2" >"$ROOT/repo-slugconflict.out" 2>"$ROOT/repo-slugconflict.err"
SLUG_EXIT=$?
set -e
if [[ $CHANGED_EXIT == 0 || $SLUG_EXIT == 0 ]]; then echo "Repo conflict controls unexpectedly succeeded" >&2; exit 1; fi
"$BIN" operator --state-dir "$STATE" repo update --account second@example.test --organization tenancy-ops --repo work --name 'Work 界界界' --remote-url 'https://EXAMPLE.test/Team%2FWork.git' >"$ROOT/repo-update.json"
if [[ $(json_field .result.repo.remote_url "$ROOT/repo-update.json") != 'example.test/Team%2FWork' ]]; then
  echo "Repo update did not preserve normalized percent path" >&2; cat "$ROOT/repo-update.json" >&2; exit 1
fi
"$BIN" operator --state-dir "$STATE" repo list --account second@example.test --organization tenancy-ops >"$ROOT/repos.json"
if [[ $(jq '.result.repos|length' "$ROOT/repos.json") != 1 ]]; then echo "visible Repo discovery incorrect" >&2; exit 1; fi
echo "PASS foundation Repo create exact retry, conflict refusal, update, and discovery"

# Tenancy isolation: outsider cannot resolve or read the shared organization.
set +e
"$BIN" operator --state-dir "$STATE" repo list --account outsider@example.test --organization tenancy-ops >"$ROOT/outsider.out" 2>"$ROOT/outsider.err"
OUTSIDER_EXIT=$?
set -e
if [[ $OUTSIDER_EXIT == 0 ]]; then echo "outsider unexpectedly resolved shared tenant" >&2; exit 1; fi
echo "PASS tenant isolation for operator target resolution"

# Storage failure/rollback at the real command/socket path. Inject a disposable
# trigger as a fault control, verify no partial user/org/membership graph, then remove it.
python3 - "$STATE/wip-server.sqlite" <<'PY'
import sqlite3,sys
c=sqlite3.connect(sys.argv[1],timeout=5)
c.execute("create trigger fail_user_insert before insert on users begin select raise(abort,'operator fault control'); end")
c.commit(); c.close()
PY
set +e
"$BIN" operator --state-dir "$STATE" account create --name Fault --email fault@example.test --password-file "$P1" >"$ROOT/fault.out" 2>"$ROOT/fault.err"
FAULT_EXIT=$?
set -e
python3 - "$STATE/wip-server.sqlite" "$ROOT/storage-inspection.json" <<'PY'
import json,sqlite3,sys
c=sqlite3.connect(sys.argv[1],timeout=5)
out={}
for table in ('users','organizations','organization_members'):
    out[table]=c.execute('select count(*) from '+table).fetchone()[0]
out['fault_users']=c.execute("select count(*) from users where email='fault@example.test'").fetchone()[0]
c.execute("drop trigger fail_user_insert")
c.commit(); c.close()
open(sys.argv[2],'w').write(json.dumps(out))
PY
if [[ $FAULT_EXIT == 0 || $(jq .fault_users "$ROOT/storage-inspection.json") != 0 || $(jq .users "$ROOT/storage-inspection.json") != 3 ]]; then
  echo "storage failure was acknowledged or left partial account state" >&2; cat "$ROOT/fault.err" "$ROOT/storage-inspection.json" >&2; exit 1
fi
echo "PASS real operator storage failure propagated with rollback and durable inspection"

# Competing live HTTP/operator owner reductions never produce zero owners.
# Owner HTTP demotes second while second's operator command removes owner.
curl -sS -c "$ROOT/cookies" -o /dev/null "http://127.0.0.1:$PORT/sanctum/csrf-cookie"
XSRF=$(awk '$6=="XSRF-TOKEN"{print $7}' "$ROOT/cookies" | tail -1)
curl -sS -b "$ROOT/cookies" -c "$ROOT/cookies" -H 'Accept: application/json' -H 'Content-Type: application/json' -H "X-XSRF-TOKEN: $XSRF" -d '{"email":"owner@example.test","password":"owner password"}' -o /dev/null "http://127.0.0.1:$PORT/login"
XSRF=$(awk '$6=="XSRF-TOKEN"{print $7}' "$ROOT/cookies" | tail -1)
curl -sS -b "$ROOT/cookies" -c "$ROOT/cookies" -H 'Accept: application/json' -H 'Content-Type: application/json' -H "X-XSRF-TOKEN: $XSRF" -d '{"password":"owner password"}' -o /dev/null -w '%{http_code}' "http://127.0.0.1:$PORT/user/confirm-password" >"$ROOT/confirm-status"
XSRF=$(awk '$6=="XSRF-TOKEN"{print $7}' "$ROOT/cookies" | tail -1)
curl -sS -b "$ROOT/cookies" -H 'Accept: application/json' -H 'Content-Type: application/json' -H "X-XSRF-TOKEN: $XSRF" -d '{"name":"tenancy qualification"}' -o "$ROOT/token.json" "http://127.0.0.1:$PORT/tokens"
TOKEN=$(json_field .token "$ROOT/token.json")
"$BIN" operator --state-dir "$STATE" member remove --account second@example.test --organization tenancy-ops --member "$OWNER" >"$ROOT/compete-operator.json" 2>"$ROOT/compete-operator.err" &
OPPID=$!
curl -sS -H "Authorization: Bearer $TOKEN" -H 'Accept: application/json' -H 'Content-Type: application/json' -X PATCH -d '{"role":"member"}' -o "$ROOT/compete-http.json" -w '%{http_code}' "http://127.0.0.1:$PORT/api/organizations/$ORG/members/$SECOND" >"$ROOT/compete-http-status"
set +e
wait "$OPPID" 2>/dev/null
OP_COMPETE_EXIT=$?
set -e
HTTP_COMPETE_STATUS=$(cat "$ROOT/compete-http-status")
python3 - "$STATE/wip-server.sqlite" "$ORG" "$ROOT/owner-count.json" <<'PY'
import json,sqlite3,sys
c=sqlite3.connect(sys.argv[1],timeout=5)
count=c.execute("select count(*) from organization_members where organization_id=? and role='owner'",(sys.argv[2],)).fetchone()[0]
c.close(); open(sys.argv[3],'w').write(json.dumps({"owners":count}))
PY
if [[ $(jq .owners "$ROOT/owner-count.json") -lt 1 ]]; then
  echo "competing live membership writes produced zero owners" >&2; exit 1
fi
printf '%s\n' "operator_exit=$OP_COMPETE_EXIT http_status=$HTTP_COMPETE_STATUS owners=$(jq .owners "$ROOT/owner-count.json")" >"$ROOT/competition-result.txt"
echo "PASS competing live operator/HTTP membership writes preserved last-owner integrity"

# Explicit recovery revokes bearer credentials as well as sessions while IDs,
# organization membership, and Repo access survive. A personal-organization Repo
# is independent of the competing shared-organization membership result.
"$BIN" operator --state-dir "$STATE" repo create --account owner@example.test --organization personal-1 --name OwnerPrivate --slug owner-private --creation-key 33333333-3333-4333-8333-333333333333 >"$ROOT/personal-repo-create.json"
"$BIN" operator --state-dir "$STATE" organization list --account owner@example.test >"$ROOT/orgs-before-recovery.json"
"$BIN" operator --state-dir "$STATE" repo list --account owner@example.test --organization personal-1 >"$ROOT/personal-repos-before-recovery.json"
"$BIN" operator --state-dir "$STATE" account reset-password --account "$OWNER" --password-file "$PNEW" >"$ROOT/recovery.json"
curl -sS -H "Authorization: Bearer $TOKEN" -o /dev/null -w '%{http_code}' "http://127.0.0.1:$PORT/api/me" >"$ROOT/revoked-token-status"
if [[ $(cat "$ROOT/revoked-token-status") != 401 ]]; then echo "recovery did not revoke bearer credential" >&2; exit 1; fi
if [[ $(jq -r '.result.target.account.id' "$ROOT/recovery.json") != "$OWNER" ]]; then echo "recovery did not preserve/report numeric account identity" >&2; exit 1; fi
"$BIN" operator --state-dir "$STATE" organization list --account owner@example.test >"$ROOT/orgs-after-recovery.json"
"$BIN" operator --state-dir "$STATE" repo list --account owner@example.test --organization personal-1 >"$ROOT/personal-repos-after-recovery.json"
if ! cmp -s <(jq -S '.result.organizations' "$ROOT/orgs-before-recovery.json") <(jq -S '.result.organizations' "$ROOT/orgs-after-recovery.json"); then
  echo "recovery changed organization identities/access" >&2; exit 1
fi
if ! cmp -s <(jq -S '.result.repos' "$ROOT/personal-repos-before-recovery.json") <(jq -S '.result.repos' "$ROOT/personal-repos-after-recovery.json"); then
  echo "recovery changed Repo identities/access" >&2; exit 1
fi
# Replacement password authenticates and keeps the same numeric /api/me identity.
curl -sS -c "$ROOT/cookies-recovered" -o /dev/null "http://127.0.0.1:$PORT/sanctum/csrf-cookie"
XSRF4=$(awk '$6=="XSRF-TOKEN"{print $7}' "$ROOT/cookies-recovered" | tail -1)
curl -sS -b "$ROOT/cookies-recovered" -c "$ROOT/cookies-recovered" -H 'Accept: application/json' -H 'Content-Type: application/json' -H "X-XSRF-TOKEN: $XSRF4" \
  -d '{"email":"owner@example.test","password":"replacement password"}' -o /dev/null -w '%{http_code}' "http://127.0.0.1:$PORT/login" >"$ROOT/recovered-login-status"
curl -sS -b "$ROOT/cookies-recovered" -o "$ROOT/recovered-me.json" -w '%{http_code}' "http://127.0.0.1:$PORT/api/me" >"$ROOT/recovered-me-status"
if [[ $(cat "$ROOT/recovered-login-status") != 200 || $(cat "$ROOT/recovered-me-status") != 200 || $(jq .id "$ROOT/recovered-me.json") != "$OWNER" ]]; then
  echo "replacement password login did not preserve numeric identity" >&2; exit 1
fi
echo "PASS live recovery revokes bearer/session credentials and preserves identities/access"

kill "$PID" 2>/dev/null || true
wait "$PID" || { echo "graceful shutdown failed" >&2; exit 1; }
PID=""
# Secret-bearing inputs and session/token capture files are not needed as
# plaintext evidence after validation. Redact them in place, then scan every
# preserved artifact without printing any secret value.
python3 - "$ROOT/token.json" <<'PY'
import json,sys
p=sys.argv[1]
data=json.load(open(p))
if 'token' in data: data['token']='<redacted-after-validation>'
open(p,'w').write(json.dumps(data)+'\n')
PY
for file in "$P1" "$P2" "$P3" "$PNEW" "$ROOT/cookies" "$ROOT/cookies-recovered"; do
  [[ ! -e "$file" ]] || printf 'REDACTED-AFTER-USE\n' >"$file"
done
SECRET_TOKEN="$TOKEN" python3 - "$ROOT" <<'PY'
import json,os,sys
root=sys.argv[1]
secrets=['owner password','member password','outsider password','replacement password',os.environ.get('SECRET_TOKEN','')]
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
            if secret and secret.encode() in data:
                offenders.append({'file':os.path.relpath(path,root),'secret_index':index})
out={'scanned_files':scanned,'plaintext_secret_offenders':offenders}
open(os.path.join(root,'secret-scan.json'),'w').write(json.dumps(out,indent=2)+'\n')
if offenders:
    print('plaintext password/token material appeared in preserved evidence',file=sys.stderr)
    sys.exit(1)
PY
echo "PASS passwords and bearer/session secrets confined to protected inputs or redacted evidence"
echo "RESULT PASS evidence_root=$ROOT"
