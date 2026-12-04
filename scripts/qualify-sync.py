#!/usr/bin/env python3
"""Synthetic real-binary Matter7 journeys. No live stores, fake APIs or credentials.

Run with WIP_SERVER_BINARY and WIP_CLIENT_BINARY set to compiled binaries and
WIP_SERVER_QUAL_BASE to an evidence directory. The loopback proxy forwards every
request to real Server; its only interventions are transport loss/hold/truncation.
State is intentionally retained for independent inspection, including failures.
"""
import hashlib
import http.client
import http.server
from contextlib import closing
import json
import os
from pathlib import Path
import select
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
from http.cookiejar import CookieJar


def digest(raw):
    return hashlib.sha256(raw).hexdigest()


def rows(path, sql, args=()):
    with closing(sqlite3.connect(f"file:{path}?mode=ro", uri=True)) as db:
        return db.execute(sql, args).fetchall()


def wait(predicate, description, timeout=15):
    end = time.monotonic() + timeout
    while time.monotonic() < end:
        if predicate():
            return
        time.sleep(.05)
    raise AssertionError("timed out: " + description)


def port():
    with socket.socket() as sock:
        sock.bind(("127.0.0.1", 0))
        return sock.getsockname()[1]


class Proxy(http.server.ThreadingHTTPServer):
    daemon_threads = True

    def __init__(self, upstream, evidence, server_db):
        super().__init__(("127.0.0.1", 0), Forward)
        self.upstream, self.evidence, self.server_db = upstream, evidence, server_db
        self.rule = None
        self.entered, self.release = threading.Event(), threading.Event()
        self.records = []
        self.lock = threading.Lock()

    def fault(self, method, suffix, mode):
        with self.lock:
            assert self.rule is None
            self.rule = (method, suffix, mode)
            self.entered.clear()
            self.release.clear()


class Forward(http.server.BaseHTTPRequestHandler):
    protocol_version = "HTTP/1.1"

    def log_message(self, *_):
        pass

    def do_request(self):
        proxy = self.server
        raw = self.rfile.read(int(self.headers.get("Content-Length", "0")))
        path = self.path.split("?", 1)[0]
        mode = None
        with proxy.lock:
            if proxy.rule and proxy.rule[0] == self.command and path.endswith(proxy.rule[1]):
                mode = proxy.rule[2]
                proxy.rule = None
        if mode == "hold":
            proxy.entered.set()
            assert proxy.release.wait(40), "held request never released"
        record = {"method": self.command, "path": self.path,
                  "request_sha256": digest(raw), "fault": mode}
        if self.command == "POST" and path.endswith("/changes"):
            changes = json.loads(raw)["changes"]
            record["changes"] = changes
            # Independent check at the real publication boundary: every spilled
            # reference already has exact complete verified bytes in Server.
            repo = path.split("/")[-2]
            for change in changes:
                for action in json.loads(change["source"])["Actions"]:
                    payload = action["Event"]["Payload"]
                    if payload.get("blob_ref"):
                        stored = rows(proxy.server_db, "select byte_length,content from repo_blobs where repo_id=? and digest=?", (repo, payload["sha256"]))
                        assert len(stored) == 1 and stored[0][0] == payload["byte_len"]
                        assert digest(stored[0][1]) == payload["sha256"]
            record["blobs_precede_publication"] = True
        headers = {k: v for k, v in self.headers.items() if k.lower() not in ("host", "connection")}
        conn = http.client.HTTPConnection("127.0.0.1", proxy.upstream, timeout=30)
        try:
            conn.request(self.command, self.path, raw, headers)
            response = conn.getresponse()
            body = response.read()
        except OSError as error:
            record["transport_error"] = type(error).__name__
            with proxy.lock:
                proxy.records.append(record)
            self.close_connection = True
            conn.close()
            return
        record.update(status=response.status, response_sha256=digest(body))
        with proxy.lock:
            proxy.records.append(record)
            (proxy.evidence / "http.json").write_text(json.dumps(proxy.records, indent=2))
        if mode == "drop":
            self.close_connection = True
            conn.close()
            return
        self.send_response(response.status)
        for k, v in response.getheaders():
            if k.lower() not in ("transfer-encoding", "connection", "content-length"):
                self.send_header(k, v)
        self.send_header("Content-Length", str(len(body)))
        self.send_header("Connection", "close")
        self.end_headers()
        try:
            self.wfile.write(body[:37] if mode == "truncate" else body)
        except (BrokenPipeError, ConnectionResetError):
            pass
        self.close_connection = True
        conn.close()

    do_GET = do_POST = do_PUT = do_DELETE = do_PATCH = do_HEAD = do_request


def main():
    server_binary = Path(os.environ["WIP_SERVER_BINARY"]).resolve(strict=True)
    client_binary = Path(os.environ["WIP_CLIENT_BINARY"]).resolve(strict=True)
    root = Path(tempfile.mkdtemp(prefix="complete-sync.", dir=os.environ["WIP_SERVER_QUAL_BASE"]))
    root.chmod(0o700)
    print("INFO evidence_root=" + str(root), flush=True)
    run_dir, state = root / "run", root / "state"
    run_dir.mkdir()
    for source, name in ((server_binary, "wip-server"), (client_binary, "wip")):
        shutil.copy2(source, run_dir / name)
    (root / "binary-sha256.json").write_text(json.dumps({name: digest((run_dir / name).read_bytes()) for name in ("wip-server", "wip")}, indent=2))
    server_binary, client_binary = run_dir / "wip-server", run_dir / "wip"
    server_db = state / "wip-server.sqlite"
    env_base = {"PATH": os.environ["PATH"], "LANG": "C.UTF-8", "GIT_CONFIG_NOSYSTEM": "1", "GIT_CONFIG_GLOBAL": "/dev/null"}
    checks = []

    def passed(text):
        checks.append(text)
        (root / "checks.json").write_text(json.dumps(checks, indent=2))
        print("PASS " + text, flush=True)

    def execute(args, cwd=run_dir, env=env_base, check=True, input=None):
        proc = subprocess.run(list(map(str, args)), cwd=cwd, env=env, input=input, text=True, capture_output=True, timeout=50)
        if check:
            assert proc.returncode == 0, f"{args}: {proc.stdout}\n{proc.stderr}"
        return proc

    (root / "client-version.txt").write_text(execute([client_binary, "version"]).stdout)

    def operator(*args):
        return json.loads(execute([server_binary, "operator", "--state-dir", state, *args]).stdout)["result"]

    upstream = port()
    proxy = Proxy(upstream, root, server_db)
    endpoint = f"http://127.0.0.1:{proxy.server_port}"
    threading.Thread(target=proxy.serve_forever, daemon=True).start()
    execute([server_binary, "init", "--state-dir", state, "--listen-port", upstream, "--external-url", endpoint])
    server = None
    runtime_identity = []

    def start_server():
        nonlocal server
        server = subprocess.Popen([str(server_binary), "serve", "--state-dir", str(state)], cwd=run_dir, env=env_base,
                                  stdout=open(root / "serve.out", "a"), stderr=open(root / "serve.err", "a"))

        def healthy():
            try:
                with urllib.request.urlopen(endpoint + "/health", timeout=1) as response:
                    body = json.load(response)
                if not body["ok"]:
                    return False
                assert body["capabilities"]["synchronization"] is True
                runtime_identity.append(body["runtime_id"])
                assert len(set(runtime_identity)) == 1
                (root / "health.json").write_text(json.dumps(body, indent=2))
                return True
            except (OSError, ValueError):
                return False
        wait(healthy, "Server health")

    def stop_server():
        server.send_signal(signal.SIGTERM)
        assert server.wait(15) == 0

    clients = {}
    receiver = watcher = None

    def cli(who, *args, check=True):
        env, checkout, _ = clients[who]
        proc = execute([client_binary, *args, "--json"], cwd=checkout, env=env, check=check)
        with open(root / f"{who}-commands.ndjson", "a") as log:
            log.write(json.dumps({"args": list(map(str, args)), "exit": proc.returncode, "stdout": proc.stdout, "stderr": proc.stderr}) + "\n")
        return json.loads(proc.stdout) if check else proc

    def status(who):
        return cli(who, "plumbing", "sync", "status")

    def sync(who, check=True):
        return cli(who, "plumbing", "sync", "run", check=check)

    def terminal(who, steps, expected_exit):
        env, checkout, _ = clients[who]
        master, slave = os.openpty()
        proc = subprocess.Popen([str(client_binary), "init"], cwd=checkout, env=env, stdin=slave, stdout=slave, stderr=slave)
        os.close(slave)
        output, cursor = bytearray(), 0
        pending = list(steps)
        try:
            deadline = time.monotonic() + 30
            while proc.poll() is None:
                assert time.monotonic() < deadline, output.decode(errors="replace")
                if select.select([master], [], [], .05)[0]:
                    try:
                        output.extend(os.read(master, 65536))
                    except OSError:
                        pass
                if pending:
                    prompt, answer = pending[0]
                    found = output.find(prompt.encode(), cursor)
                    if found >= 0:
                        cursor = found + len(prompt)
                        os.write(master, (answer + "\n").encode())
                        pending.pop(0)
            assert proc.returncode == expected_exit and not pending, (proc.returncode, pending, output.decode(errors="replace"))
            with open(root / f"{who}-terminal.txt", "ab") as log:
                log.write(output + b"\n")
        finally:
            if proc.poll() is None:
                proc.kill()
            proc.wait()
            os.close(master)

    def db(who):
        return Path(clients[who][0]["WIP_DB_PATH"])

    def token(who):
        data = json.loads((Path(clients[who][0]["XDG_CONFIG_HOME"]) / "wip/sync/credentials.json").read_text())
        return data["Connections"]["test"]["Token"]

    def http(who, method, path, payload=None):
        raw = json.dumps(payload).encode() if payload is not None else None
        req = urllib.request.Request(endpoint + path, data=raw, method=method,
                                     headers={"Authorization": "Bearer " + token(who), "Content-Type": "application/json"})
        try:
            with urllib.request.urlopen(req, timeout=10) as result:
                return result.status, result.read()
        except urllib.error.HTTPError as error:
            return error.code, error.read()

    def content(who, subject, kind):
        records = rows(db(who), "select bytes,blob_ref,sha256,byte_len from content where node=? and kind=? order by id", (subject, kind))
        result = b""
        for raw, ref, sha, n in records:
            if ref:
                raw = (db(who).parent / "blobs" / ref).read_bytes()
            raw = bytes(raw or b"")
            assert digest(raw) == sha and len(raw) == n
            result += raw
        return result

    try:
        start_server()
        accounts = {}
        for who in ("a", "b", "outsider"):
            home = root / who
            checkout = home / "checkout"
            checkout.mkdir(parents=True)
            config_home = home / ("Library/Application Support" if sys.platform == "darwin" else "config")
            env = dict(env_base, HOME=str(home), XDG_CONFIG_HOME=str(config_home), XDG_DATA_HOME=str(home / "data"),
                       XDG_CACHE_HOME=str(home / "cache"), WIP_DB_PATH=str(home / "store/wip.sqlite"))
            clients[who] = env, checkout, home
            execute(["git", "init", "-q", checkout])
            execute(["git", "remote", "add", "origin", "https://example.invalid/synthetic/project.git"], cwd=checkout)
            password = home / "password"
            password.write_text("disposable synthetic " + who)
            password.chmod(0o600)
            accounts[who] = operator("account", "create", "--name", who, "--email", who + "@example.test", "--password-file", password)["account"]
            cli(who, "plumbing", "sync", "login", "--server", endpoint, "--connection", "test", "--email", who + "@example.test", "--password-file", password)
        org = operator("organization", "create", "--account", "a@example.test", "--name", "Synthetic shared", "--slug", "synthetic")["organization"]["id"]
        operator("member", "provision", "--account", "a@example.test", "--organization", org, "--member", "b@example.test", "--role", "member")
        personal = [o for o in operator("organization", "list", "--account", "a@example.test")["organizations"] if o["kind"] == "personal"][0]["id"]
        other = operator("repo", "create", "--account", "a@example.test", "--organization", personal, "--name", "Keep", "--slug", "keep")["repo"]["id"]
        groups = cli("a", "plumbing", "sync", "repos", "--connection", "test", "--server", endpoint)
        org_choice = next(i+1 for i, g in enumerate(groups) if g["organization"]["id"] == org)
        config = Path(clients["a"][0]["XDG_CONFIG_HOME"]) / "wip/config.yaml"
        config.write_text(f"sync:\n  connections:\n    test: {{server: {endpoint!r}}}\n  onboarding: {{on_init: true}}\n  routes:\n    - {{repo: 'example.invalid/**', connection: test}}\n")
        proxy.fault("POST", f"/organizations/{org}/repos", "drop")
        terminal("a", [("Choice [0]: ", "3"), ("Choice [0]: ", str(org_choice)), ("Project name [Project]: ", "Trial — λ"),
                       ("Project slug (lowercase letters, digits, hyphens) []: ", "trial"), ("Choice [0]: ", "1")], 1)
        pending_files = list(config.parent.joinpath("sync").glob("create-*.json"))
        assert len(pending_files) == 1
        pending = json.loads(pending_files[0].read_text())
        remote = rows(server_db, "select id,creation_key from repos where organization_id=? and slug='trial'", (org,))
        assert len(remote) == 1 and remote[0][1] == pending["Payload"]["creation_key"]
        repo = remote[0][0]
        terminal("a", [("Choice [0]: ", "1"), ("Choice [0]: ", "0")], 0)
        binding_a = status("a")["Binding"]
        assert binding_a["Endpoint"] == endpoint + f"/api/organizations/{org}/repos/{repo}"
        assert not pending_files[0].exists()
        cli("b", "init")
        cli("b", "plumbing", "sync", "pair", "--server", endpoint, "--connection", "test", "--org", org, "--server-repo", repo)
        binding_b = status("b")["Binding"]
        assert binding_a["InstallationID"] != binding_b["InstallationID"] and binding_a["LocalRepo"] != binding_b["LocalRepo"]
        passed("actual terminal create-and-pair recovers lost creation response with same key; independent client manually pairs")

        a = cli("a", "plumbing", "matter", "create", "--title", "Alpha independent", "--locator", "alpha")["id"]
        b = cli("b", "plumbing", "matter", "create", "--title", "Beta independent", "--locator", "beta")["id"]
        inline = "Alpha inline — λ\nsecond asymmetric line\n".encode()
        spilled = ("Beta spilled résumé — λ :: 0123456789\n".encode() * 33001) + b"nonperiodic final tail\n"
        (root / "inline.txt").write_bytes(inline)
        (root / "spilled.txt").write_bytes(spilled)
        cli("a", "plumbing", "brief", "alpha", "--file", root / "inline.txt")
        cli("b", "plumbing", "workplan", "beta", "--file", root / "spilled.txt")
        expected = {a: ("brief", inline), b: ("workplan", spilled)}
        sync("a")
        proxy.fault("POST", "/changes", "drop")
        assert sync("b", check=False).returncode != 0
        before = rows(server_db, "select publisher_id,group_id,source,sequence from repo_changes where repo_id=? order by sequence", (repo,))
        assert len(before) == 4 and status("b")["Categories"]["Queued"] == 2
        sync("b")
        after = rows(server_db, "select publisher_id,group_id,source,sequence from repo_changes where repo_id=? order by sequence", (repo,))
        assert before == after
        # Explicit run is one pass, not progress-bounded watch catch-up: newly
        # received spilled groups become pending before the next pass fetches.
        sync("a")
        assert status("a")["Categories"]["WaitingBytes"] == 1
        proxy.fault("GET", "/blobs/" + digest(spilled), "hold")
        env, cwd, _ = clients["a"]
        receiver = subprocess.Popen([str(client_binary), "plumbing", "sync", "run", "--json"], cwd=cwd, env=env, stdout=open(root / "interrupted-receive.out", "w"), stderr=open(root / "interrupted-receive.err", "w"))
        assert proxy.entered.wait(15)
        assert rows(db("a"), "select cursor from exchange_bindings")[0][0] == 4
        inbox = rows(db("a"), "select sequence,envelope from exchange_inbox order by sequence")
        assert len(inbox) == 4 and [r[0] for r in inbox] == [1, 2, 3, 4]
        assert rows(db("a"), "select count(*) from content where node=?", (b,))[0][0] == 0
        receiver.send_signal(signal.SIGKILL)
        assert receiver.wait(10) != 0
        proxy.release.set()
        (root / "receipt-before-fetch.json").write_text(json.dumps({"cursor": 4, "inbox": inbox, "spilled_not_applied": True}, indent=2))
        passed("source response loss retries exact immutable groups; incoming inbox/cursor durable before blocked dependency fetch and process interruption")
        stop_server()
        start_server()
        sync("a")
        sync("b")
        for who in ("a", "b"):
            assert status(who)["Binding"] == (binding_a if who == "a" else binding_b)
            assert status(who)["Categories"]["Waiting"] == status(who)["Categories"]["Conflicts"] == 0
            for subject, (kind, raw) in expected.items():
                assert content(who, subject, kind) == raw
            exported = {json.loads(raw)["group_id"]: json.loads(raw) for (raw,) in rows(db(who), "select envelope from exchange_exports")}
            for publisher, group, source, sequence in after:
                if group in exported:
                    assert exported[group]["source"] == source and exported[group]["publisher_id"] == publisher
            received = {seq: json.loads(envelope) for seq, envelope in rows(db(who), "select sequence,envelope from exchange_inbox")}
            for publisher, group, source, sequence in after:
                assert received[sequence]["source"] == source and received[sequence]["group_id"] == group and received[sequence]["publisher_id"] == publisher
        assert rows(server_db, "select digest,byte_length,content from repo_blobs where repo_id=?", (repo,)) == [(digest(spilled), len(spilled), spilled)]
        passed("restart preserves both distinct bindings; asymmetric inline/spilled histories and verbatim cached/received sources converge exactly")

        # Optional operational qualification keeps the introduction-time journey
        # unchanged unless explicitly requested. Only these disposable states are
        # copied; the full directory is copied after the owner has closed SQLite.
        recovery = os.environ.get("WIP_SERVER_QUAL_RECOVERY") == "1"
        if recovery:
            jar = CookieJar()
            session_client = urllib.request.build_opener(urllib.request.HTTPCookieProcessor(jar))

            def session_http(method, suffix, payload=None):
                headers = {"Content-Type": "application/json"}
                if payload is not None:
                    headers["X-XSRF-TOKEN"] = urllib.parse.unquote(next(c.value for c in jar if c.name == "XSRF-TOKEN"))
                request = urllib.request.Request(endpoint + suffix, method=method, headers=headers,
                                                 data=json.dumps(payload).encode() if payload is not None else None)
                try:
                    response = session_client.open(request, timeout=10)
                except urllib.error.HTTPError as error:
                    response = error
                with response:
                    return response.status, response.read()

            assert session_http("GET", "/sanctum/csrf-cookie")[0] == 204
            assert session_http("POST", "/login", {"email": "b@example.test", "password": (root / "b/password").read_text()})[0] == 200
            assert session_http("GET", "/api/me")[0] == 200
            stop_server()
            snapshot = root / "stopped-snapshot"
            shutil.copytree(state, snapshot)
            with closing(sqlite3.connect(f"file:{snapshot / 'wip-server.sqlite'}?mode=ro", uri=True)) as saved:
                assert saved.execute("pragma integrity_check").fetchall() == [("ok",)]
                snapshot_dump = list(saved.iterdump())
            snapshot_files = {p.name: digest(p.read_bytes()) for p in snapshot.iterdir() if p.is_file()}
            start_server()

        # A source cannot be published until its spilled dependency PUT is acknowledged.
        extra = spilled + b"second distinct dependency\n"
        (root / "extra.txt").write_bytes(extra)
        cli("b", "plumbing", "finding", "add", "beta", "--file", root / "extra.txt")
        proxy.fault("PUT", "/blobs/" + digest(extra), "drop")
        assert sync("b", check=False).returncode != 0
        assert rows(server_db, "select count(*) from repo_changes where repo_id=?", (repo,))[0][0] == 4
        assert rows(server_db, "select content from repo_blobs where repo_id=? and digest=?", (repo, digest(extra))) == [(extra,)]
        sync("b")
        sync("a")
        assert status("a")["Categories"]["WaitingBytes"] == 1
        proxy.fault("GET", "/blobs/" + digest(extra), "truncate")
        assert sync("a", check=False).returncode != 0
        assert rows(db("a"), "select cursor from exchange_bindings")[0][0] == 5
        assert not rows(db("a"), "select id from content where node=? and kind='findings'", (b,))
        sync("a")
        assert content("a", b, "findings") == extra
        passed("lost blob acknowledgement blocks source publication; truncated dependency retains cursor/evidence without partial content and retries exactly")

        # Existing source may name a dependency that storage temporarily lacks.
        missing = extra + b"missing dependency tail\n"
        (root / "missing.txt").write_bytes(missing)
        cli("b", "plumbing", "body", "beta", "--file", root / "missing.txt")
        sync("b")
        with sqlite3.connect(server_db) as fault_db:
            fault_db.execute("delete from repo_blobs where repo_id=? and digest=?", (repo, digest(missing)))
        sync("a")
        assert status("a")["Categories"]["WaitingBytes"] == 1
        assert not rows(db("a"), "select id from content where node=? and kind='body'", (b,))
        req = urllib.request.Request(endpoint + f"/api/organizations/{org}/repos/{repo}/blobs/{digest(missing)}?length={len(missing)}", data=missing, method="PUT", headers={"Authorization": "Bearer " + token("b")})
        with urllib.request.urlopen(req, timeout=10) as result:
            assert result.status == 201
        sync("a")
        assert content("a", b, "body") == missing and status("a")["Categories"]["WaitingBytes"] == 0
        passed("genuinely missing dependency remains pending and heals after exact authorized bytes return, without duplicate effects")

        watcher_out = root / "watch.ndjson"
        env, cwd, _ = clients["a"]
        with open(watcher_out, "w") as output:
            watcher = subprocess.Popen([str(client_binary), "plumbing", "sync", "watch", "--interval", "100ms", "--repo-timeout", "3s", "--json"], env=env, cwd=cwd, stdout=output, stderr=open(root / "watch.err", "w"))
            wait(lambda: watcher_out.stat().st_size > 0, "first watch cycle")
            note = "Beta foreground watch marker — independent remote effect"
            cli("b", "plumbing", "finding", "add", "beta", note)
            sync("b")
            wait(lambda: content("a", b, "findings") == extra + note.encode(), "watch applied exact remote finding")
            stop_server()
            wait(lambda: any(record.get("failed", 0) > 0 for record in map(json.loads, watcher_out.read_text().splitlines())), "watch records real unavailable-server failure")
            start_server()
            wait(lambda: "recovered after previous failure" in watcher_out.read_text(), "watch recovers after Server restart")
            watcher.send_signal(signal.SIGTERM)
            assert watcher.wait(10) == 0
        records = [json.loads(line) for line in watcher_out.read_text().splitlines()]
        assert records[-1]["type"] == "stopped"
        passed("foreground watch applies exact remote content, distinguishes transport failure/recovery and exits orderly on SIGTERM")

        if recovery:
            path = f"/api/organizations/{org}/repos/{repo}"
            newer_feed = rows(server_db, "select sequence,source from repo_changes where repo_id=? order by sequence", (repo,))
            newer_clients = {who: {"cursor": rows(db(who), "select cursor from exchange_bindings")[0][0],
                                  "exports": rows(db(who), "select * from exchange_exports"),
                                  "events": rows(db(who), "select id,type,payload from events order by id")}
                             for who in ("a", "b")}
            assert len(newer_feed) > len(after)
            assert all(v["cursor"] > len(after) for v in newer_clients.values())
            # Post-snapshot access/password changes must not be mistaken for
            # properties of an older backup. Retain the old client credentials.
            operator("member", "remove", "--account", "a@example.test", "--organization", org, "--member", "b@example.test")
            new_password = root / "changed-password"
            new_password.write_text("changed disposable password after snapshot")
            new_password.chmod(0o600)
            operator("account", "reset-password", "--account", "b@example.test", "--password-file", new_password)
            assert http("b", "GET", path + "/changes")[0] == 401
            assert session_http("GET", "/api/me")[0] == 401
            stop_server()
            # Preserve newest service state independently before old restore.
            newest = root / "newest-stopped-state"
            shutil.copytree(state, newest)
            shutil.rmtree(state)
            shutil.copytree(snapshot, state)
            assert {p.name: digest(p.read_bytes()) for p in state.iterdir() if p.is_file()} == snapshot_files
            with closing(sqlite3.connect(f"file:{server_db}?mode=ro", uri=True)) as restored:
                assert restored.execute("pragma integrity_check").fetchall() == [("ok",)]
                assert list(restored.iterdump()) == snapshot_dump
            start_server()
            assert http("b", "GET", path + "/changes")[0] == 200  # resurrected credential AND membership
            assert session_http("GET", "/api/me")[0] == 200  # restored authenticated session
            assert rows(server_db, "select publisher_id,group_id,source,sequence from repo_changes where repo_id=? order by sequence", (repo,)) == after
            assert rows(server_db, "select digest,byte_length,content from repo_blobs where repo_id=?", (repo,)) == [(digest(spilled), len(spilled), spilled)]
            # Deliberate negative control on an isolated endpoint only: normal
            # sync does not rewind a newer cursor or replay acknowledged exports.
            sync("a")
            assert rows(db("a"), "select cursor from exchange_bindings")[0][0] == newer_clients["a"]["cursor"]
            assert rows(db("a"), "select * from exchange_exports") == newer_clients["a"]["exports"]
            assert rows(db("a"), "select id,type,payload from events order by id") == newer_clients["a"]["events"]
            assert len(rows(server_db, "select sequence from repo_changes where repo_id=?", (repo,))) == len(after)
            # Operator reconciliation happens before ingress is reopened in a
            # real restore. Exercise all-account credential invalidation here.
            for who in ("a", "b", "outsider"):
                operator("account", "reset-password", "--account", who + "@example.test", "--password-file", new_password)
            for who in ("a", "b"):
                assert http(who, "GET", path + "/changes")[0] == 401
            assert session_http("GET", "/api/me")[0] == 401
            assert rows(server_db, "select count(*) from bearer_tokens")[0][0] == 0
            assert rows(server_db, "select count(*) from sessions where user_id is not null")[0][0] == 0
            (root / "recovery-summary.json").write_text(json.dumps({
                "snapshot_files_sha256": snapshot_files, "snapshot_feed": len(after),
                "newer_feed": len(newer_feed), "newer_cursors": {k: v["cursor"] for k, v in newer_clients.items()},
                "exact_stopped_restore": True, "resurrected_access_and_token_demonstrated": True,
                "routine_sync_did_not_repair_rollback": True, "all_restored_credentials_invalidated": True,
                "same_endpoint_resumption": "UNSAFE: keep ingress and writers off pending explicit reconciliation"}, indent=2))
            passed("stopped full-directory restore matches exact snapshot; older state resurrects access/credentials and loses newer acknowledged history; normal sync cannot reconcile rollback; all-account recovery invalidates restored credentials")
            stop_server()
            shutil.rmtree(state)
            shutil.copytree(newest, state)
            start_server()
            # Resume the ordinary journey using the newest saved state and a
            # supported fresh login, never a binding reset or identity rotation.
            operator("member", "provision", "--account", "a@example.test", "--organization", org, "--member", "b@example.test", "--role", "member")
            cli("b", "plumbing", "sync", "logout", "--connection", "test")
            cli("b", "plumbing", "sync", "login", "--server", endpoint, "--connection", "test", "--email", "b@example.test", "--password-file", new_password)
            assert status("b")["Binding"] == binding_b

        path = f"/api/organizations/{org}/repos/{repo}"
        private_path = f"/api/organizations/{personal}/repos/{other}"
        assert http("b", "GET", private_path)[0] == 404
        assert http("outsider", "GET", path + "/changes")[0] == 404
        assert http("outsider", "GET", path + "/blobs/" + digest(spilled))[0] == 404
        assert http("b", "GET", path + "/deletion")[0] == http("b", "DELETE", path)[0] == 403
        cli("b", "plumbing", "finding", "add", "beta", "queued during denied window")
        feed_before = rows(server_db, "select sequence,source from repo_changes where repo_id=? order by sequence", (repo,))
        operator("publisher", "revoke", "--account", "a@example.test", "--organization", org, "--repo", repo, "--publisher", binding_b["InstallationID"])
        assert sync("b", check=False).returncode != 0
        assert http("b", "GET", path + "/changes")[0] == 200
        assert http("b", "POST", path + "/publisher-registrations", {"publisher_id": binding_b["InstallationID"]})[0] == 403
        assert rows(server_db, "select sequence,source from repo_changes where repo_id=? order by sequence", (repo,)) == feed_before
        operator("publisher", "restore", "--account", "a@example.test", "--organization", org, "--repo", repo, "--publisher", binding_b["InstallationID"])
        publishers = operator("publisher", "list", "--account", "a@example.test", "--organization", org, "--repo", repo)["publishers"]
        assert next(p for p in publishers if p["publisher_id"] == binding_b["InstallationID"])["user_id"] == accounts["b"]["id"]
        sync("b")
        operator("member", "remove", "--account", "a@example.test", "--organization", org, "--member", "b@example.test")
        assert http("b", "GET", path + "/changes")[0] == http("b", "GET", path + "/blobs/" + digest(spilled))[0] == 404
        assert sync("b", check=False).returncode != 0
        operator("member", "provision", "--account", "a@example.test", "--organization", org, "--member", "b@example.test", "--role", "member")
        sync("b")
        assert http("b", "DELETE", "/api/token")[0] == 204
        assert sync("b", check=False).returncode != 0
        assert status("b")["Binding"] == binding_b
        passed("personal/shared/outsider isolation, publisher revoke/explicit restore ownership, membership removal and token revocation deny without rewriting retained identity")

        sync("a")
        before_local = rows(db("a"), "select id,type,payload from events order by id")
        # Authentication legitimately updates last_used_at. Compare durable
        # credential identities/hashes, not their mutable access observation.
        keep_queries = {table: "select * from " + table for table in ("users", "organizations", "organization_members")}
        keep_queries["bearer_tokens"] = "select id,user_id,name,token_hash,abilities,expires_at,created_at from bearer_tokens"
        keep = {table: rows(server_db, query) for table, query in keep_queries.items()}
        preview = cli("a", "plumbing", "sync", "repo", "delete", "--connection", "test", "--org", org, "--server-repo", repo, "--dry-run")
        assert preview["preview"]["repo"]["id"] == repo and preview["preview"]["changes"] == 8 and preview["preview"]["publisher_registrations"] == 2
        proxy.fault("DELETE", path, "drop")
        result = cli("a", "plumbing", "sync", "repo", "delete", "--connection", "test", "--org", org, "--server-repo", repo, "--yes", check=False)
        assert result.returncode != 0 and "remote_outcome_unknown" in result.stderr
        assert not rows(server_db, "select id from repos where id=?", (repo,))
        for table in ("publisher_registrations", "repo_changes", "repo_blobs"):
            assert not rows(server_db, "select * from " + table + " where repo_id=?", (repo,))
        assert rows(server_db, "select id from repos") == [(other,)]
        for table, expected_rows in keep.items():
            assert rows(server_db, keep_queries[table]) == expected_rows
        retry = cli("a", "plumbing", "sync", "repo", "delete", "--connection", "test", "--org", org, "--server-repo", repo, "--yes", check=False)
        assert retry.returncode != 0 and "absent OR inaccessible" in retry.stderr and "deleted" not in retry.stdout
        assert status("a")["Binding"] == binding_a and rows(db("a"), "select id,type,payload from events order by id") == before_local
        for subject, (kind, raw) in expected.items():
            assert content("a", subject, kind) == raw
        stop_server()
        start_server()
        assert http("a", "GET", path)[0] == 404 and http("a", "GET", private_path)[0] == 200
        passed("compiled-client owner preview/delete with lost response reports uncertainty; privileged durable scoped absence, sibling/account preservation, exact404 retry and local history survive restart")
        (root / "summary.json").write_text(json.dumps({"result": "PASS", "checks": checks, "organization": org, "repo_deleted": repo, "repo_preserved": other,
            "bindings": [binding_a, binding_b], "expected_inline_sha256": digest(inline), "expected_spilled_sha256": digest(spilled),
            "expected_spilled_length": len(spilled)}, indent=2))
        print("RESULT PASS evidence_root=" + str(root), flush=True)
    finally:
        proxy.release.set()
        for process in (receiver, watcher):
            if process and process.poll() is None:
                process.send_signal(signal.SIGTERM)
                process.wait(10)
        if server and server.poll() is None:
            stop_server()
        proxy.shutdown()
        # Synthetic credentials still stay private. Redact them once tests end.
        for env, _, _ in clients.values():
            credentials = Path(env["XDG_CONFIG_HOME"]) / "wip/sync/credentials.json"
            if credentials.exists():
                data = json.loads(credentials.read_text())
                for connection in data.get("Connections", {}).values():
                    connection["Token"] = "<redacted-after-validation>"
                credentials.write_text(json.dumps(data, indent=2))


if __name__ == "__main__":
    main()
