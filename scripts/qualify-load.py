#!/usr/bin/env python3
"""Isolated Matter 8 mixed-load qualification; stdlib only, no live stores.

Run from any directory. WIP_SERVER_BINARY optionally selects an already built
binary; otherwise Go builds the current checkout. All state/evidence is private
under --evidence-base. Bounds below are experimental inputs, not product quotas.
HTTP timings include full body consumption; byte verification follows each read.
"""
import argparse
from collections import Counter, defaultdict
from concurrent.futures import ThreadPoolExecutor
import hashlib
import http.client
from http.cookiejar import CookieJar
import json
import os
from pathlib import Path
import platform
import shutil
import socket
import sqlite3
import struct
import subprocess
import tempfile
import threading
import time
import traceback
import urllib.parse
import urllib.request
import uuid


SOURCE = Path(__file__).resolve().parents[1]
MAX_BLOB = 32 * 1024 * 1024


def sha(data):
    return hashlib.sha256(data).hexdigest()


def ulid(number):
    alphabet = "0123456789ABCDEFGHJKMNPQRSTVWXYZ"
    result = ""
    for _ in range(26):
        result = alphabet[number & 31] + result
        number >>= 5
    return result


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--duration", type=float, default=120)
    parser.add_argument("--recovery", type=float, default=15)
    parser.add_argument("--evidence-base", type=Path, default=SOURCE / ".amp/in/m8-load")
    args = parser.parse_args()
    assert args.duration >= 10 and args.recovery >= 1
    os.umask(0o077)
    args.evidence_base.mkdir(parents=True, exist_ok=True)
    root = Path(tempfile.mkdtemp(prefix="mixed-", dir=args.evidence_base.resolve()))
    print("INFO evidence_root=" + str(root), flush=True)
    run, state = root / "run", root / "state"
    run.mkdir()
    binary, dbpath = run / "wip-server", state / "wip-server.sqlite"
    env = dict(os.environ, CGO_ENABLED="0", GOTOOLCHAIN="go1.27.4")
    env.setdefault("TMPDIR", str(Path.home() / ".cache/wip-go-tmp"))
    Path(env["TMPDIR"]).mkdir(parents=True, exist_ok=True)
    process = None
    stop_monitor = threading.Event()
    lock = threading.Lock()
    metrics, samples, errors = [], [], []
    expected, acknowledged = {}, set()
    cancelled = set()
    phase = "setup"
    result = {"result": "FAIL", "parameters": vars(args) | {"evidence_base": str(args.evidence_base)}}
    started = time.monotonic()
    request_log = (root / "requests.ndjson").open("w")
    sample_log = (root / "resources.ndjson").open("w")

    def execute(argv, cwd=run):
        p = subprocess.run(list(map(str, argv)), cwd=cwd, env=env, text=True, capture_output=True, timeout=180)
        assert p.returncode == 0, (argv[:2], p.stderr)
        return p.stdout

    def operator(*words):
        return json.loads(execute([binary, "operator", "--state-dir", state, *words]))["result"]

    def sql(query, parameters=(), writable=False):
        connection = sqlite3.connect(str(dbpath) if writable else f"file:{dbpath}?mode=ro", uri=not writable, timeout=15)
        try:
            return connection.execute(query, parameters).fetchall()
        finally:
            connection.close()

    def record(kind, begin, status, size=0, detail=None):
        entry = {"at_s": time.monotonic() - started, "phase": phase, "operation": kind,
                 "seconds": time.monotonic() - begin, "status": status, "bytes": size}
        if detail:
            entry["detail"] = detail
        with lock:
            metrics.append(entry)
            request_log.write(json.dumps(entry) + "\n")
            request_log.flush()

    def request(method, path, token=None, data=None, allowed=(200,), kind="setup", slow=False, cancel=False):
        begin = time.monotonic()
        headers = {"Connection": "close"}
        if token:
            headers["Authorization"] = "Bearer " + token
        if isinstance(data, dict):
            data = json.dumps(data, ensure_ascii=False).encode()
            headers["Content-Type"] = "application/json"
        conn = http.client.HTTPConnection("127.0.0.1", port, timeout=45)
        status = "transport_error"
        size = 0
        response = None
        try:
            conn.request(method, path, data, headers)
            response = conn.getresponse()
            status = response.status
            assert status in allowed, (kind, method, status, response.read(256))
            if cancel:
                response.read(65536)
                size = 65536
                # Connection: close transfers ownership of the socket to response.
                response.fp.raw._sock.setsockopt(socket.SOL_SOCKET, socket.SO_LINGER, struct.pack("ii", 1, 0))
                return b"", dict(response.getheaders()), status
            if slow:
                body = bytearray()
                while True:
                    part = response.read(65536)
                    if not part:
                        break
                    body.extend(part)
                    time.sleep(.003)
                body = bytes(body)
            else:
                body = response.read()
            size = len(body)
            return body, dict(response.getheaders()), status
        finally:
            if response is not None:
                response.close()
            conn.close()
            record(kind, begin, status, size)

    def login(email, password):
        jar = CookieJar()
        opener = urllib.request.build_opener(urllib.request.HTTPCookieProcessor(jar))
        with opener.open(endpoint + "/sanctum/csrf-cookie", timeout=15) as response:
            assert response.status == 204
        for path, body, status in (("/login", {"email": email, "password": password}, 200),
                                   ("/user/confirm-password", {"password": password}, 201),
                                   ("/tokens", {"name": "isolated load"}, 201)):
            csrf = urllib.parse.unquote(next(c.value for c in jar if c.name == "XSRF-TOKEN"))
            req = urllib.request.Request(endpoint + path, data=json.dumps(body).encode(),
                                         headers={"Content-Type": "application/json", "X-XSRF-TOKEN": csrf})
            with opener.open(req, timeout=30) as response:
                assert response.status == status
                value = json.load(response)
        return value["token"]

    def monitor():
        while not stop_monitor.is_set():
            try:
                proc = Path(f"/proc/{process.pid}")
                status = dict(line.split(":", 1) for line in (proc / "status").read_text().splitlines() if ":" in line)
                sample = {"at_s": time.monotonic() - started, "phase": phase,
                          "rss_kib": int(status["VmRSS"].split()[0]),
                          "hwm_kib": int(status["VmHWM"].split()[0]),
                          "threads": int(status["Threads"]), "fds": len(list((proc / "fd").iterdir())),
                          "stat": (proc / "stat").read_text(), "io": (proc / "io").read_text(),
                          "files": {suffix: Path(str(dbpath) + suffix).stat().st_size if Path(str(dbpath) + suffix).exists() else 0
                                    for suffix in ("", "-wal", "-shm")}}
                with lock:
                    samples.append(sample)
                    sample_log.write(json.dumps(sample) + "\n")
                    sample_log.flush()
            except (FileNotFoundError, ProcessLookupError):
                break
            stop_monitor.wait(.25)

    def guarded(name, function):
        try:
            function()
        except Exception:
            with lock:
                errors.append({"worker": name, "traceback": traceback.format_exc()})

    try:
        if os.environ.get("WIP_SERVER_BINARY"):
            shutil.copy2(os.environ["WIP_SERVER_BINARY"], binary)
        else:
            execute(["go", "build", "-o", binary, "./cmd/wip-server"], SOURCE)
        (root / "binary-build-info.txt").write_text(execute(["go", "version", "-m", binary]))
        hardware = {"uname": platform.uname()._asdict(), "cpu_count": os.cpu_count(),
                    "affinity_count": len(os.sched_getaffinity(0)),
                    "cpuinfo": Path("/proc/cpuinfo").read_text(), "meminfo": Path("/proc/meminfo").read_text(),
                    "loadavg": Path("/proc/loadavg").read_text(),
                    "filesystem": execute(["df", "-T", root]),
                    "cgroup": Path("/proc/self/cgroup").read_text()}
        hardware["cgroup_v2_ancestors"] = {}
        for membership in hardware["cgroup"].splitlines():
            if membership.startswith("0::"):
                mount = Path("/sys/fs/cgroup")
                group = mount / membership[3:].lstrip("/")
                while group.is_relative_to(mount):
                    hardware["cgroup_v2_ancestors"][str(group)] = {
                        name: (group / name).read_text().strip()
                        for name in ("memory.max", "memory.current", "cpu.max", "cpuset.cpus.effective", "memory.swap.max")
                        if (group / name).is_file()}
                    if group == mount:
                        break
                    group = group.parent
        hardware["cgroup_scope"] = "Visible process membership and ancestors, not a guarantee of exclusive or available capacity"
        (root / "hardware.json").write_text(json.dumps(hardware, indent=2))
        result["versions"] = {"head": execute(["git", "rev-parse", "HEAD"], SOURCE).strip(),
                              "origin_main": execute(["git", "rev-parse", "origin/main"], SOURCE).strip(),
                              "binary_sha256": sha(binary.read_bytes()), "go": execute(["go", "version"]).strip(),
                              "python": platform.python_version(), "python_sqlite": sqlite3.sqlite_version}
        with socket.socket() as sock:
            sock.bind(("127.0.0.1", 0))
            port = sock.getsockname()[1]
        endpoint = f"http://127.0.0.1:{port}"
        execute([binary, "init", "--state-dir", state, "--listen-host", "127.0.0.1", "--listen-port", port])
        process = subprocess.Popen([str(binary), "serve", "--state-dir", str(state)], cwd=run,
                                   stdout=(root / "serve.out").open("w"), stderr=(root / "serve.err").open("w"))
        for _ in range(200):
            assert process.poll() is None
            try:
                health = json.loads(request("GET", "/health")[0])
                if health["ok"]:
                    break
            except OSError:
                time.sleep(.05)
        else:
            raise AssertionError("server not ready")
        (root / "health.json").write_text(json.dumps(health, indent=2))
        monitor_thread = threading.Thread(target=monitor)
        monitor_thread.start()
        accounts = []
        for i in range(3):
            email = f"load-{i}@example.test"
            password = "disposable load " + str(uuid.uuid4())
            password_file = root / "password"
            password_file.write_text(password)
            account = operator("account", "create", "--name", f"Load {i}", "--email", email,
                               "--password-file", password_file)["account"]
            password_file.unlink()
            accounts.append((email, account, login(email, password)))
        org = operator("organization", "create", "--account", accounts[0][0], "--name", "Load shared", "--slug", "load-shared")["organization"]
        for email, _, _ in accounts[1:]:
            operator("member", "provision", "--account", accounts[0][0], "--organization", org["id"], "--member", email, "--role", "member")
        repos = []
        for i in range(4):
            who = 0 if i == 0 else i - 1
            organization = org["id"] if i == 0 else accounts[who][1]["personal_organization"]["id"]
            repo = json.loads(request("POST", f"/api/organizations/{organization}/repos", accounts[who][2],
                                      {"name": f"Load {i}", "slug": f"load-{i}", "creation_key": str(uuid.uuid4())}, (201,))[0])
            repos.append({"id": repo["id"], "path": f'/api/organizations/{organization}/repos/{repo["id"]}', "token": accounts[who][2]})
        writers = []
        for i in range(6):
            repo = repos[0] if i < 3 else repos[i - 2]
            token = accounts[i % 3][2] if i < 3 else repo["token"]
            publisher = str(uuid.uuid5(uuid.NAMESPACE_URL, f"isolated-wip-load-{i}"))
            request("POST", repo["path"] + "/publisher-registrations", token, {"publisher_id": publisher})
            writers.append((repo, token, publisher))
        # Deterministic asymmetric vectors, including exactly the maximum, per Repo.
        vectors = {}
        for i, repo in enumerate(repos):
            vectors[repo["id"]] = []
            for n in (4099, 1048576, MAX_BLOB):
                block = hashlib.sha256(f"load-vector-{i}-{n}".encode()).digest() + bytes(range(256))
                data = (block * (n // len(block) + 1))[:n]
                vectors[repo["id"]].append((sha(data), data))

        def put_blob(repo, vector, kind="blob_put"):
            digest, data = vector
            body, _, status = request("PUT", repo["path"] + f"/blobs/{digest}?length={len(data)}", repo["token"], data,
                                      (200, 201), kind)
            assert json.loads(body) == {"digest": digest, "byte_length": len(data), "created": status == 201}

        def get_blob(repo, vector, kind="blob_get", slow=False):
            digest, data = vector
            body, headers, _ = request("GET", repo["path"] + "/blobs/" + digest, repo["token"], kind=kind, slow=slow)
            headers = {key.lower(): value for key, value in headers.items()}
            assert body == data and sha(body) == digest
            assert int(headers["content-length"]) == len(data) and headers["x-blob-sha256"] == digest

        for repo in repos:
            for vector in vectors[repo["id"]]:
                put_blob(repo, vector, "seed_put")
                get_blob(repo, vector, "seed_get")
        result["vectors"] = [{"repo": repo["id"], "sha256": digest, "length": len(data)} for repo in repos for digest, data in vectors[repo["id"]]]
        phase = "baseline"
        time.sleep(2)
        phase = "mixed"
        load_start = time.monotonic()
        deadline = load_start + args.duration

        def writer(index):
            repo, token, publisher = writers[index]
            turn = 0
            while time.monotonic() < deadline:
                changes = []
                for offset in range(3):
                    group = ulid((index + 1) * 10**12 + turn * 3 + offset + 1)
                    source_repo = ulid(index + 101)
                    source = json.dumps({"Version": 2, "PublisherID": publisher, "Actions": [{"Event": {
                        "ID": group, "Type": "matter.created", "OccurredAt": "2026-01-01T00:00:00Z", "Actor": "human",
                        "Causation": group, "Correlation": group, "Repo": source_repo, "Clone": "", "Worktree": "",
                        "Subject": ulid(index + 1001), "Payload": {"marker": f"writer {index} turn {turn} offset {offset} — λ\n", "padding": "z" * 1024}},
                        "Baseline": "", "Parent": "", "Ancestors": None}]}, ensure_ascii=False, indent=1)
                    change = {"version": 2, "publisher_id": publisher, "group_id": group, "source_repo_id": source_repo, "source": source}
                    changes.append(change)
                    with lock:
                        expected[(repo["id"], publisher, group)] = change
                body, _, _ = request("POST", repo["path"] + "/changes", token, {"changes": changes}, kind="source_write")
                sequences = json.loads(body)["sequences"]
                assert len(sequences) == 3 and sequences == list(range(sequences[0], sequences[0] + 3))
                with lock:
                    acknowledged.update((repo["id"], publisher, c["group_id"]) for c in changes)
                if turn % 7 == 0:
                    retry = request("POST", repo["path"] + "/changes", token, {"changes": changes}, kind="source_retry")[0]
                    assert json.loads(retry)["sequences"] == sequences
                if turn % 11 == 0:
                    conflict = dict(changes[0], source=changes[0]["source"].replace("writer ", "conflict "))
                    request("POST", repo["path"] + "/changes", token, {"changes": [conflict]}, (409,), "source_conflict")
                turn += 1
                time.sleep(.03)

        def blob_worker(index):
            turn = 0
            while time.monotonic() < deadline:
                repo = repos[(turn + index) % 4]
                vector = vectors[repo["id"]][turn % 3]
                put_blob(repo, vector, "mixed_put_" + str(len(vector[1])))
                get_blob(repo, vector, "mixed_get_" + str(len(vector[1])))
                turn += 1
                time.sleep(.05)

        def slow_reader(index):
            turn = 0
            while time.monotonic() < deadline:
                repo = repos[(turn + index) % 4]
                get_blob(repo, vectors[repo["id"]][-1], "slow_get_33554432", slow=True)
                turn += 1

        def validate_feed(repo, after):
            page = json.loads(request("GET", repo["path"] + f"/changes?after={after}", repo["token"], kind="feed_read")[0])
            for entry in page["changes"]:
                after += 1
                assert entry["sequence"] == after
                key = repo["id"], entry["publisher_id"], entry["group_id"]
                with lock:
                    wanted = expected[key]
                for field in ("version", "publisher_id", "group_id", "source_repo_id", "source"):
                    assert entry[field] == wanted[field], (field, key)
            assert page["cursor"] == after
            return after, len(page["changes"])

        def feed_reader():
            cursors = [0] * 4
            while time.monotonic() < deadline:
                for i, repo in enumerate(repos):
                    cursors[i], _ = validate_feed(repo, cursors[i])
                time.sleep(.1)

        def cancellation_worker():
            turn = 0
            while time.monotonic() < deadline:
                repo = repos[turn % 4]
                data = (f"cancelled unique upload {turn} ".encode() * 5000)
                digest = sha(data)
                begin = time.monotonic()
                with socket.create_connection(("127.0.0.1", port), timeout=5) as sock:
                    sock.sendall((f'PUT {repo["path"]}/blobs/{digest}?length={len(data)} HTTP/1.1\r\nHost: 127.0.0.1\r\nAuthorization: Bearer {repo["token"]}\r\nContent-Length: {len(data)}\r\nConnection: close\r\n\r\n').encode() + data[:97])
                    sock.setsockopt(socket.SOL_SOCKET, socket.SO_LINGER, struct.pack("ii", 1, 0))
                cancelled.add((repo["id"], digest))
                record("cancel_upload", begin, "client_reset", 97)
                request("GET", repo["path"] + "/blobs/" + vectors[repo["id"]][-1][0], repo["token"], kind="cancel_download", cancel=True)
                turn += 1
                time.sleep(.2)

        # External read snapshot pins WAL history, modelling a local backup/reader.
        # Only the fresh disposable store is opened; the lock does not inject data.
        def wal_and_writer_contention():
            with sqlite3.connect(dbpath, timeout=15) as reader:
                reader.execute("begin")
                reader.execute("select count(*) from repo_changes").fetchone()
                time.sleep(min(20, args.duration / 3))
                result["pinned_wal_bytes"] = Path(str(dbpath) + "-wal").stat().st_size
                result["pinned_passive_checkpoint"] = sql("pragma wal_checkpoint(PASSIVE)", writable=True)
                busy, frames, checkpointed = result["pinned_passive_checkpoint"][0]
                assert busy == 0 and frames > checkpointed >= 0, "reader did not demonstrate checkpoint pinning"
                reader.rollback()
            with sqlite3.connect(dbpath, timeout=15) as blocker:
                blocker.execute("begin immediate")
                begin = time.monotonic()
                time.sleep(.5)
                blocker.rollback()
                record("external_writer_lock", begin, "released")

        jobs = [(f"writer-{i}", lambda i=i: writer(i)) for i in range(6)]
        jobs += [(f"blob-{i}", lambda i=i: blob_worker(i)) for i in range(2)]
        jobs += [(f"slow-{i}", lambda i=i: slow_reader(i)) for i in range(2)]
        jobs += [("feed", feed_reader), ("cancel", cancellation_worker), ("wal-lock", wal_and_writer_contention)]
        with ThreadPoolExecutor(max_workers=len(jobs)) as pool:
            futures = [pool.submit(guarded, name, fn) for name, fn in jobs]
            for future in futures:
                future.result()
        result["mixed_elapsed_s"] = time.monotonic() - load_start
        phase = "recovery"
        time.sleep(args.recovery)
        phase = "verification"
        assert process.poll() is None
        result["checkpoint_after_load"] = sql("pragma wal_checkpoint(PASSIVE)", writable=True)
        busy, frames, checkpointed = result["checkpoint_after_load"][0]
        assert busy == 0 and frames == checkpointed, "released reader did not permit complete checkpoint"
        durable = set()
        for repo in repos:
            after = 0
            while True:
                after, count = validate_feed(repo, after)
                if not count:
                    break
            records = sql("select publisher_id,group_id,source_repo_id,source,sequence from repo_changes where repo_id=? order by sequence", (repo["id"],))
            assert [r[4] for r in records] == list(range(1, len(records) + 1)) and after == len(records)
            for publisher, group, source_repo, source, _ in records:
                key = repo["id"], publisher, group
                assert expected[key]["source"] == source and expected[key]["source_repo_id"] == source_repo
                durable.add(key)
            for vector in vectors[repo["id"]]:
                get_blob(repo, vector, "final_blob_get")
                digest, data = vector
                assert sql("select byte_length,content from repo_blobs where repo_id=? and digest=?", (repo["id"], digest)) == [(len(data), data)]
        assert durable == acknowledged, (len(durable), len(acknowledged))
        for repo_id, digest in cancelled:
            assert not sql("select 1 from repo_blobs where repo_id=? and digest=?", (repo_id, digest))
        assert sql("select count(*) from repo_blobs")[0][0] == 12
        assert sql("pragma integrity_check") == [("ok",)] and sql("pragma foreign_key_check") == []
        result["correctness"] = {"durable_exact_sources": len(durable), "acknowledged_sources": len(acknowledged),
                                 "cancelled_uploads_absent": len(cancelled), "exact_blobs": 12,
                                 "continuous_sequences": True, "integrity_check": "ok", "foreign_key_check": []}
        (root / "expected-sources.json").write_text(json.dumps(list(expected.values()), ensure_ascii=False))
        result["checkpoint_truncate"] = sql("pragma wal_checkpoint(TRUNCATE)", writable=True)
        result["wal_bytes_after_truncate"] = Path(str(dbpath) + "-wal").stat().st_size
        assert result["checkpoint_truncate"] == [(0, 0, 0)] and result["wal_bytes_after_truncate"] == 0
        assert not errors, errors
        result["result"] = "PASS"
    except Exception:
        result["failure"] = traceback.format_exc()
        print(result["failure"], flush=True)
    finally:
        stop_monitor.set()
        if "monitor_thread" in locals():
            monitor_thread.join(timeout=5)
        if process and process.poll() is None:
            process.terminate()
            try:
                result["server_exit"] = process.wait(timeout=30)
            except subprocess.TimeoutExpired:
                process.kill()
                result["server_exit"] = process.wait()
                result["result"] = "FAIL"
        if result.get("server_exit", 0) != 0:
            result["result"] = "FAIL"
        request_log.close()
        sample_log.close()
        result["worker_errors"] = errors
        grouped = defaultdict(list)
        for entry in metrics:
            grouped[(entry["phase"], entry["operation"])].append(entry)
        result["latencies"] = {}
        for (sample_phase, operation), values in grouped.items():
            durations = sorted(v["seconds"] for v in values)
            result["latencies"][sample_phase + "/" + operation] = {
                "count": len(values), "statuses": dict(Counter(str(v["status"]) for v in values)),
                "bytes": sum(v["bytes"] for v in values),
                **{label: durations[min(len(durations) - 1, int((len(durations) - 1) * q))]
                   for label, q in (("p50_s", .5), ("p95_s", .95), ("p99_s", .99), ("max_s", 1))}}
        result["resources"] = {}
        for sample_phase in sorted(set(s["phase"] for s in samples)):
            values = [s for s in samples if s["phase"] == sample_phase]
            result["resources"][sample_phase] = {"samples": len(values), "first": values[0], "last": values[-1],
                "peak_rss_kib": max(s["rss_kib"] for s in values),
                "peak_fds": max(s["fds"] for s in values), "peak_threads": max(s["threads"] for s in values),
                "peak_wal_bytes": max(s["files"]["-wal"] for s in values)}
        result["limitations"] = ["Shared host; no exclusive CPU, memory, or disk; not a production capacity guarantee.",
            "Python stdlib load generator, loopback HTTP, deterministic synthetic data; not TLS/WAN or actual Client workload.",
            "Two concurrent blob PUT/GET loops, six source writers, two slow readers, feed reader and cancellation loop; bounded duration only.",
            "RSS recovery is observational; no forced Go GC, no assertion that retained heap is an unbounded leak.",
            "Passive/truncate checkpoints use a separate Python SQLite connection; settings on that connection are not Server connection settings.",
            "Source-free means copied executable in an execution directory containing no source files; checkout remains accessible on host."]
        (root / "summary.json").write_text(json.dumps(result, indent=2))
        print("RESULT " + result["result"] + " evidence_root=" + str(root), flush=True)
    return 0 if result["result"] == "PASS" else 1


if __name__ == "__main__":
    raise SystemExit(main())
