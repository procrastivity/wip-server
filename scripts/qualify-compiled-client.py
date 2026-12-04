#!/usr/bin/env python3
"""Focused real-server/compiled-client qualification for Matter 4 stage 3."""

import concurrent.futures
import json
import hashlib
import os
import re
import shutil
import signal
import socket
import sqlite3
import subprocess
import sys
import tempfile
import threading
import time
import urllib.error
import urllib.parse
import urllib.request
import uuid
from http.cookiejar import CookieJar
from pathlib import Path

SERVER_CHECKOUT = Path(__file__).resolve().parents[1]
CLIENT_CHECKOUT = Path(os.environ.get("WIP_CLIENT_CHECKOUT", SERVER_CHECKOUT.parent / "wip")).resolve()
SHARED_CHECKOUT = Path(os.environ.get("WIP_SYNC_CHECKOUT", SERVER_CHECKOUT.parent / "wip-sync")).resolve()
BASE = Path(os.environ.get("WIP_SERVER_QUAL_BASE", Path.home() / ".cache" / "wip-server-qualification"))
GOENV = dict(os.environ, GOTOOLCHAIN="go1.27.4", CGO_ENABLED="0", TMPDIR=os.environ.get("TMPDIR", str(Path.home() / ".cache" / "wip-go-tmp")))

checks = []


def fail(message):
    print(f"FAIL {message}", file=sys.stderr)
    raise SystemExit(1)


def passed(message):
    print(f"PASS {message}")
    checks.append(message)


def run(cmd, cwd=None, env=None, stdout=None, stderr=None, check=True, timeout=60):
    proc = subprocess.run(cmd, cwd=cwd, env=env, stdout=stdout or subprocess.PIPE, stderr=stderr or subprocess.PIPE, text=True, timeout=timeout)
    if check and proc.returncode != 0:
        raise RuntimeError(f"command failed ({proc.returncode}): {' '.join(map(str, cmd))}\nstdout={proc.stdout}\nstderr={proc.stderr}")
    return proc


def write_json(path, value):
    path.write_text(json.dumps(value, indent=2, sort_keys=True) + "\n")


def unused_port():
    s = socket.socket()
    s.bind(("127.0.0.1", 0))
    port = s.getsockname()[1]
    s.close()
    return port


def wait_health(server_binary, port, timeout=15):
    deadline = time.time() + timeout
    while time.time() < deadline:
        try:
            status, body, _ = http_request("GET", f"http://127.0.0.1:{port}/health")
            if status == 200 and body.get("ok") is True:
                return body
        except Exception:
            pass
        time.sleep(0.1)
    raise RuntimeError("server did not become healthy")


def http_request(method, url, payload=None, token=None, opener=None, extra_headers=None):
    data = None
    headers = {"Accept": "application/json"}
    if payload is not None:
        data = json.dumps(payload).encode()
        headers["Content-Type"] = "application/json"
    if token:
        headers["Authorization"] = "Bearer " + token
    if extra_headers:
        headers.update(extra_headers)
    req = urllib.request.Request(url, data=data, headers=headers, method=method)
    active = opener or urllib.request.build_opener()
    try:
        with active.open(req, timeout=10) as response:
            raw = response.read()
            status = response.status
    except urllib.error.HTTPError as exc:
        raw = exc.read()
        status = exc.code
    try:
        body = json.loads(raw.decode()) if raw else None
    except Exception:
        body = raw.decode(errors="replace")
    return status, body, dict(headers)


def cookie_opener():
    jar = CookieJar()
    return urllib.request.build_opener(urllib.request.HTTPCookieProcessor(jar)), jar


def xsrf(jar, url):
    host = urllib.parse.urlparse(url).hostname
    values = [c.value for c in jar if c.name == "XSRF-TOKEN" and (c.domain in (host, "") or host.endswith(c.domain.lstrip(".")))]
    if not values:
        raise RuntimeError("XSRF cookie missing")
    return urllib.parse.unquote(values[-1])


def operator(server_binary, state, *args):
    proc = run([str(server_binary), "operator", "--state-dir", str(state), *args], timeout=20)
    return json.loads(proc.stdout)


def sqlite_value(db, sql, params=()):
    conn = sqlite3.connect(db)
    try:
        row = conn.execute(sql, params).fetchone()
        return row[0] if row else None
    finally:
        conn.close()


def sqlite_rows(db, sql, params=()):
    conn = sqlite3.connect(db)
    try:
        return conn.execute(sql, params).fetchall()
    finally:
        conn.close()


def stop_process(proc, pid=None, timeout=12):
    target = pid or proc.pid
    os.kill(target, signal.SIGTERM)
    deadline = time.time() + timeout
    while time.time() < deadline:
        if proc.poll() is not None:
            return proc.returncode
        time.sleep(0.1)
    proc.kill()
    raise RuntimeError("server did not stop after SIGTERM")


def client_env(root):
    home = root / "client-home"
    config = root / "client-config"
    db = root / "client-store" / "wip.sqlite"
    for path in (home, config, db.parent):
        path.mkdir(parents=True, exist_ok=True)
    env = dict(os.environ)
    env.update({
        "HOME": str(home),
        "XDG_CONFIG_HOME": str(config),
        "WIP_DB_PATH": str(db),
        "WIP_AS_ROLE": "",
        "WIP_EXPERIMENTAL_WIPD_PROFILE": "",
    })
    return env, config


def client(root, client_binary, env, cwd, *args, check=True):
    proc = run([str(client_binary), *args], cwd=cwd, env=env, check=False, timeout=45)
    if check and proc.returncode != 0:
        raise RuntimeError(f"client command failed {proc.returncode}: {' '.join(args)}\nstdout={proc.stdout}\nstderr={proc.stderr}")
    return proc


def connection_record(config, name):
    path = config / "wip" / "sync" / "credentials.json"
    data = json.loads(path.read_text())
    connections = data.get("Connections", data.get("connections", {}))
    return connections.get(name), data


def conn_value(conn, key):
    return conn.get(key) or conn.get(key.capitalize())


def redact_credentials(config):
    path = config / "wip" / "sync" / "credentials.json"
    if not path.exists():
        return
    data = json.loads(path.read_text())
    for conn in data.get("Connections", data.get("connections", {})).values():
        for key in ("token", "Token"):
            if conn.get(key):
                conn[key] = "<redacted-after-validation>"
        for key in ("session", "Session"):
            if conn.get(key):
                conn[key] = "<redacted-after-validation>"
    path.write_text(json.dumps(data, indent=2, sort_keys=True) + "\n")


def main():
    for tool in ("curl", "strace", "git"):
        if shutil.which(tool) is None:
            fail(f"{tool} is required")
    if not CLIENT_CHECKOUT.is_dir():
        fail(f"compiled-client checkout is missing: {CLIENT_CHECKOUT}")
    if not SHARED_CHECKOUT.is_dir():
        fail(f"shared checkout is missing: {SHARED_CHECKOUT}")
    Path(GOENV["TMPDIR"]).mkdir(parents=True, exist_ok=True)
    BASE.mkdir(parents=True, exist_ok=True)
    root = Path(tempfile.mkdtemp(prefix="compiled-client.", dir=BASE))
    run_dir = root / "run"
    state = root / "state"
    client_cwd = root / "client-cwd"
    for path in (run_dir, client_cwd):
        path.mkdir(parents=True)
    print(f"INFO evidence_root={root}")

    client_head = run(["git", "rev-parse", "HEAD"], cwd=CLIENT_CHECKOUT).stdout.strip()
    scoped_diff = run(["git", "diff", "HEAD", "--", "cmd", "internal/verbs/sync"], cwd=CLIENT_CHECKOUT).stdout
    scoped_status = run(["git", "status", "--short", "--", "cmd", "internal/verbs/sync"], cwd=CLIENT_CHECKOUT).stdout
    (root / "client-revision.txt").write_text(f"HEAD={client_head}\nscoped_cmd_sync_diff_empty={not bool(scoped_diff)}\nscoped_cmd_sync_status_empty={not bool(scoped_status)}\n")
    if scoped_diff or scoped_status:
        fail("compiled-client cmd/sync scope has uninspected source drift")
    version = "matter4-qualification-" + client_head[:12]
    date = time.strftime("%Y-%m-%dT%H:%M:%SZ", time.gmtime())
    ldflags = f"-X main.version={version} -X main.commit={client_head} -X main.date={date}"
    try:
        run(["go", "build", "-ldflags", ldflags, "-o", str(run_dir / "wip"), "./cmd/wip"], cwd=CLIENT_CHECKOUT, env=GOENV, timeout=180)
        run(["go", "build", "-o", str(run_dir / "wip-server"), "./cmd/wip-server"], cwd=SERVER_CHECKOUT, env=GOENV, timeout=180)
    except Exception as exc:
        fail(str(exc))
    client_binary = run_dir / "wip"
    server_binary = run_dir / "wip-server"
    client_version = run([str(client_binary), "version"]).stdout.strip()
    (root / "versions.txt").write_text(f"client={client_version}\nclient_HEAD={client_head}\ngo={run(['go','version']).stdout.strip()}\n")
    passed("built actual Server and compiled Wip client outside both source checkouts")

    port = unused_port()
    external = f"http://127.0.0.1:{port}"
    try:
        run([str(server_binary), "init", "--state-dir", str(state), "--listen-port", str(port), "--external-url", external])
    except Exception as exc:
        fail(str(exc))
    serve_out = open(root / "serve.out", "w")
    serve_err = open(root / "serve.err", "w")
    server = subprocess.Popen([str(server_binary), "serve", "--state-dir", str(state)], cwd=run_dir, stdout=serve_out, stderr=serve_err)
    try:
        wait_health(server_binary, port)
    except Exception as exc:
        server.kill()
        fail(str(exc))
    passed("real Server runs outside the checkout with owner-private disposable SQLite state")

    secrets = {
        "alpha": "alpha initial password",
        "alpha-new": "alpha replacement password",
        "beta": "beta valid password",
        "gamma": "gamma valid password",
    }
    password_files = {}
    for name, secret in secrets.items():
        path = root / f"password-{name}"
        path.write_text(secret + "\n")
        path.chmod(0o600)
        password_files[name] = path

    alpha = operator(server_binary, state, "account", "create", "--name", "Alpha Owner", "--email", "alpha@example.test", "--password-file", str(password_files["alpha"]))["result"]["account"]
    beta = operator(server_binary, state, "account", "create", "--name", "Beta Member", "--email", "beta@example.test", "--password-file", str(password_files["beta"]))["result"]["account"]
    gamma = operator(server_binary, state, "account", "create", "--name", "Gamma Outside", "--email", "gamma@example.test", "--password-file", str(password_files["gamma"]))["result"]["account"]
    shared_org = operator(server_binary, state, "organization", "create", "--account", "alpha@example.test", "--name", "Shared Tenant", "--slug", "shared-tenant")["result"]["organization"]
    operator(server_binary, state, "member", "provision", "--account", "alpha@example.test", "--organization", shared_org["id"], "--member", "beta@example.test", "--role", "member")
    repo_keys = [str(uuid.uuid4()) for _ in range(17)]
    for index, key in enumerate(repo_keys, 1):
        operator(server_binary, state, "repo", "create", "--account", "alpha@example.test", "--organization", shared_org["id"], "--name", f"Shared Repo {index:02d}", "--slug", f"shared-{index:02d}", "--creation-key", key)
    ids = {"alpha": alpha["id"], "beta": beta["id"], "gamma": gamma["id"], "shared_org": shared_org["id"]}
    write_json(root / "tenant-setup.json", {"account_ids": ids, "shared_repo_count": 17, "password_file_modes": {k: oct(p.stat().st_mode & 0o777) for k, p in password_files.items()}})
    passed("operator provisioned asymmetric personal/shared tenants and 17 paginated Repos")

    env, config = client_env(root)
    login = client(root, client_binary, env, client_cwd, "plumbing", "sync", "login", "--server", external, "--connection", "alpha", "--email", "alpha@example.test", "--password-file", str(password_files["alpha"]), "--json")
    write_json(root / "client-alpha-login.json", {"exit": login.returncode, "stdout": json.loads(login.stdout), "stderr_contains_password": secrets["alpha"] in login.stderr})
    alpha_conn, registry = connection_record(config, "alpha")
    if not alpha_conn or conn_value(alpha_conn, "account") != str(alpha["id"]) or not conn_value(alpha_conn, "token"):
        fail("compiled client did not pin the expected numeric alpha identity and token")
    if conn_value(alpha_conn, "server") != external:
        fail("compiled client alpha connection routed outside the disposable endpoint")
    repos_proc = client(root, client_binary, env, client_cwd, "plumbing", "sync", "repos", "--server", external, "--connection", "alpha", "--json")
    alpha_discovery = json.loads(repos_proc.stdout)
    write_json(root / "client-alpha-discovery.json", alpha_discovery)
    groups = {json.loads(json.dumps(g["organization"]))["id"]: g for g in alpha_discovery}
    shared_group = groups.get(shared_org["id"])
    if len(alpha_discovery) != 2 or shared_group is None or len(shared_group["repos"]) != 17:
        fail("compiled client alpha discovery did not traverse exactly the expected personal/shared organizations and 17 Repos")
    passed("compiled client password login, numeric identity pinning, bearer discovery and pagination passed")

    wrong = client(root, client_binary, env, client_cwd, "plumbing", "sync", "login", "--server", external, "--connection", "wrong", "--email", "beta@example.test", "--password-file", str(password_files["alpha"]), check=False)
    wrong_conn, _ = connection_record(config, "wrong")
    write_json(root / "client-wrong-password-control.json", {"exit": wrong.returncode, "stderr_redacted": re.sub(r"[^\s]+password[^\s]*", "<password-text-redacted>", wrong.stderr), "connection_written": wrong_conn is not None})
    if wrong.returncode == 0 or wrong_conn is not None:
        fail("wrong-password compiled-client login unexpectedly succeeded or persisted credentials")
    passed("wrong-password compiled-client control fails without durable credentials")

    # Bounded login throttling is email+IP scoped: repeated gamma failures do not
    # block beta's valid password or alpha's already-issued bearer synchronization.
    throttle_statuses = []
    for _ in range(6):
        opener, jar = cookie_opener()
        http_request("GET", external + "/sanctum/csrf-cookie", opener=opener)
        status, _, _ = http_request("POST", external + "/login", {"email": "gamma@example.test", "password": "wrong gamma password"}, opener=opener, extra_headers={"X-XSRF-TOKEN": xsrf(jar, external)})
        throttle_statuses.append(status)
    beta_login = client(root, client_binary, env, client_cwd, "plumbing", "sync", "login", "--server", external, "--connection", "beta", "--email", "beta@example.test", "--password-file", str(password_files["beta"]), "--json")
    alpha_sync_after_throttle = client(root, client_binary, env, client_cwd, "plumbing", "sync", "repos", "--server", external, "--connection", "alpha", "--json", check=False)
    write_json(root / "login-throttle-control.json", {"gamma_statuses": throttle_statuses, "beta_login_exit": beta_login.returncode, "alpha_bearer_discovery_exit": alpha_sync_after_throttle.returncode})
    if throttle_statuses[:5] != [422] * 5 or throttle_statuses[5] != 429 or beta_login.returncode != 0 or alpha_sync_after_throttle.returncode != 0:
        fail("login throttling was unbounded, incorrectly scoped, or blocked bearer synchronization")
    beta_conn, _ = connection_record(config, "beta")
    if not beta_conn or conn_value(beta_conn, "account") != str(beta["id"]):
        fail("beta compiled-client login did not pin the expected distinct numeric identity")
    if conn_value(beta_conn, "server") != external:
        fail("compiled client beta connection routed outside the disposable endpoint")
    beta_repos = json.loads(client(root, client_binary, env, client_cwd, "plumbing", "sync", "repos", "--server", external, "--connection", "beta", "--json").stdout)
    write_json(root / "client-beta-discovery.json", beta_repos)
    beta_org_ids = [json.loads(json.dumps(g["organization"]))["id"] for g in beta_repos]
    alpha_orgs = operator(server_binary, state, "organization", "list", "--account", "alpha@example.test")["result"]["organizations"]
    alpha_personal = [o for o in alpha_orgs if o["kind"] == "personal"][0]
    if shared_org["id"] not in beta_org_ids or alpha_personal["id"] in beta_org_ids or len(beta_org_ids) != 2:
        fail("beta tenant visibility was not asymmetrically isolated")
    passed("bounded throttling, unrelated-account control, bearer continuity, and asymmetric tenant discovery passed")

    # Explicit ingress controls for wrong confirmation, missing/wrong CSRF,
    # hashed tokens, session-independent bearer use, and exact self-revocation.
    opener, jar = cookie_opener()
    st_csrf, _, _ = http_request("GET", external + "/sanctum/csrf-cookie", opener=opener)
    token = xsrf(jar, external)
    st_login, _, _ = http_request("POST", external + "/login", {"email": "beta@example.test", "password": secrets["beta"]}, opener=opener, extra_headers={"X-XSRF-TOKEN": token})
    token = xsrf(jar, external)
    st_bad_confirm, _, _ = http_request("POST", external + "/user/confirm-password", {"password": "wrong beta password"}, opener=opener, extra_headers={"X-XSRF-TOKEN": token})
    st_good_confirm, _, _ = http_request("POST", external + "/user/confirm-password", {"password": secrets["beta"]}, opener=opener, extra_headers={"X-XSRF-TOKEN": token})
    token = xsrf(jar, external)
    st_tok_a, tok_a_body, _ = http_request("POST", external + "/tokens", {"name": "qualification A"}, opener=opener, extra_headers={"X-XSRF-TOKEN": token})
    st_tok_b, tok_b_body, _ = http_request("POST", external + "/tokens", {"name": "qualification B"}, opener=opener, extra_headers={"X-XSRF-TOKEN": token})
    token_a, token_b = tok_a_body["token"], tok_b_body["token"]
    no_csrf_status, _, _ = http_request("POST", external + "/user/confirm-password", {"password": secrets["beta"]}, opener=opener)
    wrong_csrf_status, _, _ = http_request("POST", external + "/user/confirm-password", {"password": secrets["beta"]}, opener=opener, extra_headers={"X-XSRF-TOKEN": "wrong"})
    st_logout, _, _ = http_request("POST", external + "/logout", {}, opener=opener, extra_headers={"X-XSRF-TOKEN": xsrf(jar, external)})
    st_a_after_logout, _, _ = http_request("GET", external + "/api/me", token=token_a)
    st_revoke_a, _, _ = http_request("DELETE", external + "/api/token", token=token_a)
    st_a_after_revoke, _, _ = http_request("GET", external + "/api/me", token=token_a)
    st_b_after_revoke, me_b, _ = http_request("GET", external + "/api/me", token=token_b)
    plaintext_a = token_a.split("|", 1)[1]
    token_b_id, plaintext_b = token_b.split("|", 1)
    token_b_digest = hashlib.sha256(plaintext_b.encode()).hexdigest()
    hash_rows = sqlite_rows(state / "wip-server.sqlite", "select token_hash from bearer_tokens")
    plaintext_present = any(row[0] in (plaintext_a, plaintext_b) for row in hash_rows)
    token_b_exact_hash = sqlite_value(state / "wip-server.sqlite", "select count(*) from bearer_tokens where id=? and token_hash=?", (int(token_b_id), token_b_digest)) == 1
    ingress = {
        "csrf_cookie": st_csrf, "login": st_login, "wrong_confirm": st_bad_confirm, "good_confirm": st_good_confirm,
        "token_a_create": st_tok_a, "token_b_create": st_tok_b, "missing_csrf": no_csrf_status, "wrong_csrf": wrong_csrf_status,
        "logout": st_logout, "token_a_after_session_logout": st_a_after_logout, "token_a_self_revoke": st_revoke_a,
        "token_a_after_revoke": st_a_after_revoke, "token_b_after_a_revoke": st_b_after_revoke,
        "token_b_identity": me_b.get("id") if isinstance(me_b, dict) else None,
        "plaintext_token_hash_stored": plaintext_present, "token_b_exact_sha256_hash_present": token_b_exact_hash, "token_hash_rows": len(hash_rows),
    }
    write_json(root / "session-token-ingress-controls.json", ingress)
    expected = [st_login, st_bad_confirm, st_good_confirm, st_tok_a, st_tok_b, no_csrf_status, wrong_csrf_status, st_logout, st_a_after_logout, st_revoke_a, st_a_after_revoke, st_b_after_revoke]
    if expected != [200, 422, 201, 201, 201, 419, 419, 204, 200, 204, 401, 200] or plaintext_present or not token_b_exact_hash or me_b.get("id") != beta["id"]:
        fail("session/CSRF/token ingress controls did not produce the required statuses or token isolation")
    passed("wrong confirmation/CSRF controls, hashed bearer storage, session independence, and exact self-revocation passed")

    alpha_token = conn_value(alpha_conn, "token")
    repo_url = external + "/api/organizations/" + shared_org["id"] + "/repos"
    st_page1, page1, _ = http_request("GET", repo_url + "?page=1", token=alpha_token)
    st_page2, page2, _ = http_request("GET", repo_url + "?page=2", token=alpha_token)
    pagination_proof = {
        "page1_status": st_page1, "page1_count": len(page1.get("data", [])), "page1_next": page1.get("next_page_url"), "page1_last_page": page1.get("last_page"),
        "page2_status": st_page2, "page2_count": len(page2.get("data", [])), "page2_next": page2.get("next_page_url"), "page2_prev": page2.get("prev_page_url"),
    }
    write_json(root / "repo-pagination-runtime.json", pagination_proof)
    if (st_page1, len(page1.get("data", [])), page1.get("last_page")) != (200, 15, 2) or not str(page1.get("next_page_url", "")).startswith(external + "/") or (st_page2, len(page2.get("data", [])), page2.get("next_page_url")) != (200, 2, None):
        write_json(root / "repo-pagination-runtime.json", pagination_proof)
        fail("runtime Repo pagination boundary/links did not match the compiled-client discovery requirement")
    key1 = str(uuid.uuid4())
    payload1 = {"name": "HTTP Replay One", "slug": "http-replay-one", "creation_key": key1, "remote_url": "https://EXAMPLE.test/Team%2FWork.git"}
    st_first, first_repo, _ = http_request("POST", repo_url, payload1, token=alpha_token)
    st_retry, retry_repo, _ = http_request("POST", repo_url, payload1, token=alpha_token)
    changed = dict(payload1, name="HTTP Replay Changed")
    st_changed, changed_body, _ = http_request("POST", repo_url, changed, token=alpha_token)
    different_key = dict(payload1, creation_key=str(uuid.uuid4()))
    st_different, different_body, _ = http_request("POST", repo_url, different_key, token=alpha_token)
    replay = {"first": st_first, "retry": st_retry, "same_id": first_repo.get("id") == retry_repo.get("id"), "changed_payload": st_changed, "different_key_same_slug": st_different, "first_has_exchange_sequence": "exchange_sequence" in first_repo, "retry_exchange_sequence": retry_repo.get("exchange_sequence"), "remote_url": retry_repo.get("remote_url"), "changed_message": changed_body.get("message") if isinstance(changed_body, dict) else None, "different_message": different_body.get("message") if isinstance(different_body, dict) else None}
    if (st_first, st_retry, st_changed, st_different) != (201, 200, 409, 409) or not replay["same_id"] or replay["first_has_exchange_sequence"] or replay["retry_exchange_sequence"] != 0 or retry_repo.get("remote_url") != "example.test/Team%2FWork":
        write_json(root / "repo-replay.json", replay)
        fail("Repo first/exact-retry/conflict/shape semantics failed")
    write_json(root / "repo-replay.json", replay)

    org_payload = {"name": "Shape Check", "slug": "shape-check"}
    st_org_first, org_first, _ = http_request("POST", external + "/api/organizations", org_payload, token=alpha_token)
    st_org_loaded, org_loaded, _ = http_request("GET", external + "/api/organizations/" + org_first.get("id", ""), token=alpha_token)
    org_shape = {"first_status": st_org_first, "first_has_personal_owner_key": "personal_owner_user_id" in org_first, "loaded_status": st_org_loaded, "loaded_personal_owner": org_loaded.get("personal_owner_user_id", "missing"), "same_id": org_first.get("id") == org_loaded.get("id")}
    write_json(root / "organization-shape-runtime.json", org_shape)
    if st_org_first != 201 or org_shape["first_has_personal_owner_key"] or st_org_loaded != 200 or org_loaded.get("personal_owner_user_id") is not None or not org_shape["same_id"]:
        fail("initial-versus-loaded organization response shape changed")

    def concurrent_create(payload):
        return http_request("POST", repo_url, payload, token=alpha_token)[0:2]

    exact_key = str(uuid.uuid4())
    exact_payload = {"name": "Concurrent Exact", "slug": "concurrent-exact", "creation_key": exact_key}
    with concurrent.futures.ThreadPoolExecutor(max_workers=4) as pool:
        exact_results = list(pool.map(concurrent_create, [exact_payload] * 4))
    exact_statuses = sorted(r[0] for r in exact_results)
    exact_ids = {r[1].get("id") for r in exact_results if isinstance(r[1], dict)}
    conflict_key = str(uuid.uuid4())
    conflict_payloads = [{"name": f"Concurrent Conflict {i}", "slug": "concurrent-conflict", "creation_key": conflict_key} for i in range(4)]
    with concurrent.futures.ThreadPoolExecutor(max_workers=4) as pool:
        conflict_results = list(pool.map(concurrent_create, conflict_payloads))
    conflict_successes = [r for r in conflict_results if r[0] in (200, 201)]
    concurrency = {"exact_statuses": exact_statuses, "exact_ids": len(exact_ids), "conflict_statuses": sorted(r[0] for r in conflict_results), "conflict_success_count": len(conflict_successes)}
    write_json(root / "repo-concurrency.json", concurrency)
    if exact_statuses.count(201) != 1 or exact_statuses.count(200) != 3 or len(exact_ids) != 1 or len(conflict_successes) != 1 or any(r[0] not in (200, 201, 409) for r in conflict_results):
        fail("concurrent exact/conflicting Repo creation semantics failed")
    passed("real HTTP Repo creation, exact retry, conflict refusal, shape and concurrent replay controls passed")

    rollback_test = run(["go", "test", "./shared", "-run", "^TestFoundationOrganizationsMembershipAndRepos$", "-count=1", "-v"], cwd=SHARED_CHECKOUT, env=GOENV, timeout=90)
    (root / "repo-outer-rollback-test.log").write_text(rollback_test.stdout + rollback_test.stderr)
    passed("caller-owned outer rollback coverage for consumed shared Repo creation passed")

    # Commit-then-lost-response proof: response writes are delayed by strace
    # fault injection. The POST body commits before the response write begins;
    # close the client socket without reading, restart, and retry exactly.
    stop_process(server)
    server.wait()
    lost_key = str(uuid.uuid4())
    lost_payload = {"name": "Lost Response Replay", "slug": "lost-response-replay", "creation_key": lost_key}
    lost_body = json.dumps(lost_payload)
    trace = root / "lost-response.trace"
    pidfile = root / "lost-response-server.pid"
    out = open(root / "lost-response-server.out", "w")
    err = open(root / "lost-response-server.err", "w")
    cmd = f"echo $$ >{pidfile}; exec {server_binary} serve --state-dir {state}"
    traced = subprocess.Popen(["strace", "-f", "-s", "4096", "-o", str(trace), "-e", "trace=read,pread64,write", "-e", "inject=write:delay_enter=700ms", "sh", "-c", cmd], cwd=run_dir, stdout=out, stderr=err)
    deadline = time.time() + 15
    while time.time() < deadline and (not pidfile.exists() or pidfile.stat().st_size == 0):
        time.sleep(0.05)
    if not pidfile.exists() or pidfile.stat().st_size == 0:
        traced.kill()
        fail("strace server pidfile missing")
    lost_pid = int(pidfile.read_text().strip())
    wait_health(server_binary, port)
    sock = socket.create_connection(("127.0.0.1", port), timeout=5)
    request = (f"POST /api/organizations/{shared_org['id']}/repos HTTP/1.1\r\nHost: 127.0.0.1:{port}\r\nAccept: application/json\r\nContent-Type: application/json\r\nAuthorization: Bearer {alpha_token}\r\nContent-Length: {len(lost_body)}\r\nConnection: close\r\n\r\n" + lost_body).encode()
    sock.sendall(request)
    deadline = time.time() + 10
    observed = False
    while time.time() < deadline:
        if trace.exists() and "HTTP/1.1 201 Created" in trace.read_text(errors="replace") and "<unfinished" in trace.read_text(errors="replace"):
            observed = True
            break
        time.sleep(0.05)
    if not observed:
        sock.close()
        os.kill(lost_pid, signal.SIGTERM)
        fail("lost-response control did not observe an unfinished committed response write")
    sock.close()
    stop_process(traced, pid=lost_pid)
    if trace.exists():
        raw_trace = trace.read_bytes()
        raw_trace = raw_trace.replace(alpha_token.encode(), b"<redacted-bearer-token>")
        trace.write_bytes(raw_trace)
    row = sqlite_rows(state / "wip-server.sqlite", "select id,creation_key from repos where slug='lost-response-replay'")
    if len(row) != 1:
        fail("lost-response creation did not commit before the deliberately dropped response")
    lost_id = row[0][0]
    server = subprocess.Popen([str(server_binary), "serve", "--state-dir", str(state)], cwd=run_dir, stdout=open(root / "serve-after-lost.out", "w"), stderr=open(root / "serve-after-lost.err", "w"))
    wait_health(server_binary, port)
    st_lost_retry, lost_retry, _ = http_request("POST", repo_url, lost_payload, token=alpha_token)
    write_json(root / "repo-lost-response-restart-retry.json", {"client_response_bytes_read": 0, "unfinished_response_observed": observed, "durable_id_after_commit": lost_id, "retry_status": st_lost_retry, "retry_id": lost_retry.get("id"), "retry_exchange_sequence": lost_retry.get("exchange_sequence")})
    if st_lost_retry != 200 or lost_retry.get("id") != lost_id or lost_retry.get("exchange_sequence") != 0:
        fail("exact retry after deliberately lost response and restart did not return the original durable identity")
    passed("committed create with deliberately lost response replayed exactly across restart")

    write_json(root / "client-isolation.json", {
        "HOME": env["HOME"], "XDG_CONFIG_HOME": env["XDG_CONFIG_HOME"], "WIP_DB_PATH": env["WIP_DB_PATH"],
        "all_under_evidence_root": all(str(env[key]).startswith(str(root)) for key in ("HOME", "XDG_CONFIG_HOME", "WIP_DB_PATH")),
        "alpha_connection_server": conn_value(alpha_conn, "server"), "beta_connection_server": conn_value(beta_conn, "server"), "disposable_endpoint": external,
    })
    if not all(str(env[key]).startswith(str(root)) for key in ("HOME", "XDG_CONFIG_HOME", "WIP_DB_PATH")):
        fail("compiled-client isolation environment escaped the disposable root")
    passed("compiled-client HOME/XDG/store/credential routing stayed on disposable paths and endpoint")

    # Recovery through the live operator path invalidates alpha's bearer token,
    # then the same compiled-client connection clears it and proves immutable
    # numeric identity when the replacement password logs in.
    operator(server_binary, state, "account", "reset-password", "--account", str(alpha["id"]), "--password-file", str(password_files["alpha-new"]))
    st_old_after_recovery, _, _ = http_request("GET", external + "/api/me", token=alpha_token)
    logout = client(root, client_binary, env, client_cwd, "plumbing", "sync", "logout", "--server", external, "--connection", "alpha", "--json")
    relogin = client(root, client_binary, env, client_cwd, "plumbing", "sync", "login", "--server", external, "--connection", "alpha", "--email", "alpha@example.test", "--password-file", str(password_files["alpha-new"]), "--json", check=False)
    alpha_after, _ = connection_record(config, "alpha")
    recovered = {"old_bearer_status_after_recovery": st_old_after_recovery, "logout_exit": logout.returncode, "relogin_exit": relogin.returncode, "account_before": alpha["id"], "account_after": int(conn_value(alpha_after, "account")) if alpha_after and conn_value(alpha_after, "account") else None}
    write_json(root / "operator-recovery-compiled-client.json", recovered)
    if st_old_after_recovery != 401 or logout.returncode != 0 or relogin.returncode != 0 or recovered["account_after"] != alpha["id"]:
        fail("operator recovery did not revoke the old bearer or preserve the compiled-client numeric identity")
    passed("live operator recovery revoked old credentials and replacement password preserved client identity")

    # Redact credential artifacts and password inputs after all validation. The
    # database retains only hashes; no plaintext secret is needed as evidence.
    _, final_registry = connection_record(config, "alpha")
    registry_connections = final_registry.get("Connections", final_registry.get("connections", {}))
    secret_values = list(secrets.values()) + [alpha_token, token_a, token_b]
    for conn in registry_connections.values():
        for key in ("token", "Token"):
            if conn.get(key):
                secret_values.append(conn[key])
    redact_credentials(config)
    for path in password_files.values():
        path.write_text("REDACTED-AFTER-USE\n")
        path.chmod(0o600)
    offenders = []
    scanned_files = 0
    for path in root.rglob("*"):
        if not path.is_file() or path.stat().st_size > 64 * 1024 * 1024:
            continue
        scanned_files += 1
        try:
            data = path.read_bytes()
        except OSError:
            continue
        for index, secret in enumerate(secret_values):
            if secret and secret.encode() in data:
                offenders.append({"file": str(path.relative_to(root)), "secret_index": index})
    modes = {p.name: oct(p.stat().st_mode & 0o777) for p in password_files.values()}
    (root / "secret-confinement.json").write_text(json.dumps({"credential_file": str(config / "wip" / "sync" / "credentials.json"), "credential_mode": oct((config / "wip" / "sync" / "credentials.json").stat().st_mode & 0o777), "password_input_modes_after_redaction": modes, "plaintext_inputs_redacted_after_validation": True, "plaintext_secret_scan_files": scanned_files, "plaintext_secret_offenders": offenders}, indent=2) + "\n")
    if offenders:
        fail("plaintext password or bearer token remained in qualification evidence")

    rc = stop_process(server)
    write_json(root / "server-shutdown.json", {"exit": rc})
    write_json(root / "checks.json", checks)
    print(f"RESULT PASS evidence_root={root}")


if __name__ == "__main__":
    try:
        main()
    except SystemExit:
        raise
    except Exception as exc:
        print(f"FAIL {exc}", file=sys.stderr)
        raise SystemExit(1)
