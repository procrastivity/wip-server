#!/usr/bin/env python3
"""Real historical binaries, private state only; never invent an upgrade API.

Run: python3 scripts/qualify-upgrade.py
Optional WIP_SYNC_CHECKOUT selects the history-only shared checkout;
WIP_SERVER_QUAL_BASE selects the parent evidence directory.
Builds an isolated snapshot of working-tree runtime sources, recording baseline,
diff (including untracked product files), source hashes and binary provenance.
Historical unpublished local-replace builds are explicitly reconstructed from
paired commits, not represented as published release artifacts. No client runs.
"""
import hashlib
import json
import os
from pathlib import Path
import shutil
import socket
import sqlite3
import subprocess
import tarfile
import tempfile
import time
import traceback
from contextlib import closing
from http.cookiejar import CookieJar
import urllib.error
import urllib.parse
import urllib.request


SOURCE = Path(__file__).resolve().parents[1]
SYNC = Path(os.environ.get("WIP_SYNC_CHECKOUT", SOURCE.parent / "wip-sync")).resolve()
CURRENT = "c676a815c34e48d3e8969a8f45b153f6d8e87f39"
PUBLISHED = "31027cfaa41def9ea8cf5c901e454c3583e07b0c"
FOUNDATION = "21727a2ccad9fd66e41ca0c07a792af9390fa456"
FOUNDATION_SHARED = "f3a71f8ddee95e93a8b44196ad83f0dbe62ab2bc"
BLOBS = "f340910c5a8b03aad3e85fccea154efafc7ed6c5"
BLOBS_SHARED = "ba498a582c8d308e64854dd34b022a25490a98ba"
PASSWORD = "disposable upgrade qualification password"
PUBLISHER = "33333333-3333-4333-8333-333333333333"
process = None
report = {"status": "RUNNING", "versions": {}, "checks": [], "blockers": []}


def sha(raw):
    return hashlib.sha256(raw).hexdigest()


def run(args, cwd=SOURCE, **kwargs):
    return subprocess.run([str(a) for a in args], cwd=cwd, capture_output=True,
                          text=True, timeout=300, **kwargs)


def checked(args, cwd=SOURCE, **kwargs):
    result = run(args, cwd, **kwargs)
    assert result.returncode == 0, (args, result.stdout, result.stderr)
    return result.stdout


def passed(message):
    report["checks"].append(message)
    print("PASS " + message, flush=True)


def export(repo, revision, target):
    target.mkdir()
    archive = target.with_suffix(".tar")
    with archive.open("wb") as out:
        subprocess.run(["git", "archive", revision], cwd=repo, stdout=out, check=True)
    with tarfile.open(archive) as tar:
        tar.extractall(target, filter="data")
    archive.unlink()
    return checked(["git", "rev-parse", revision], repo).strip()


def product_hashes(directory):
    files = [directory / "go.mod", directory / "go.sum"]
    for name in ("cmd", "internal"):
        files.extend(p for p in (directory / name).rglob("*") if p.is_file())
    return {str(p.relative_to(directory)): sha(p.read_bytes()) for p in sorted(files)}


def build(label, revision, shared_revision=None, working_tree=False):
    source = root / (label + "-source")
    commit = export(SOURCE, revision, source)
    provenance = {}
    if working_tree:
        before = product_hashes(SOURCE)
        paths = ["cmd", "internal", "go.mod", "go.sum"]
        patch = checked(["git", "diff", "--binary", revision, "--", *paths])
        for path in checked(["git", "ls-files", "--others", "--exclude-standard", "--", *paths]).splitlines():
            change = run(["git", "diff", "--no-index", "--binary", "--", "/dev/null", path])
            assert change.returncode == 1, change.stderr
            patch += change.stdout
        (root / "working-tree.patch").write_text(patch)
        for name in ("cmd", "internal"):
            shutil.rmtree(source / name)
            shutil.copytree(SOURCE / name, source / name)
        for name in ("go.mod", "go.sum"):
            shutil.copy2(SOURCE / name, source / name)
        assert product_hashes(source) == before == product_hashes(SOURCE), "product sources changed during capture; rerun"
        provenance = {"working_tree": True, "product_diff_sha256": sha(patch.encode()),
                      "product_source_hashes": before,
                      "head_at_capture": checked(["git", "rev-parse", "HEAD"]).strip()}
    shared_commit = None
    env = dict(os.environ, CGO_ENABLED="0", GOTOOLCHAIN="go1.27.4",
               TMPDIR=str(root / "tmp"))
    if shared_revision:
        shared = root / (label + "-shared")
        shared_commit = export(SYNC, shared_revision, shared)
        checked(["go", "mod", "edit", "-replace=github.com/procrastivity/wip-sync=" + str(shared)], source, env=env)
    binary = root / ("server-" + label)
    checked(["go", "build", "-o", binary, "./cmd/wip-server"], source, env=env)
    info = checked(["go", "version", "-m", binary], env=env)
    (root / (label + ".build-info.txt")).write_text(info)
    report["versions"][label] = {"server_commit": commit, "shared_commit_override": shared_commit,
                                 "binary_sha256": sha(binary.read_bytes()), "go_version_m": info, **provenance}
    return binary


def cli(binary, state, *args):
    return run([binary, *args[:1], "--state-dir", state, *args[1:]], root)


def operator(binary, state, *args):
    result = cli(binary, state, "operator", *args)
    assert result.returncode == 0, result.stderr
    return json.loads(result.stdout)["result"]


def request(url, method, path, data=None, token=None, opener=None, headers=None, expected=200):
    h = {"Accept": "application/json", **(headers or {})}
    if token:
        h["Authorization"] = "Bearer " + token
    if isinstance(data, dict):
        data = json.dumps(data).encode()
        h["Content-Type"] = "application/json"
    req = urllib.request.Request(url + path, data=data, method=method, headers=h)
    try:
        response = (opener.open(req, timeout=10) if opener else urllib.request.urlopen(req, timeout=10))
    except urllib.error.HTTPError as error:
        response = error
    with response:
        body = response.read()
        assert response.status == expected, (method, path, response.status, body[:200])
        return body


def login(url):
    jar = CookieJar()
    opener = urllib.request.build_opener(urllib.request.HTTPCookieProcessor(jar))
    request(url, "GET", "/sanctum/csrf-cookie", opener=opener, expected=204)
    def csrf():
        return {"X-XSRF-TOKEN": urllib.parse.unquote(next(c.value for c in jar if c.name == "XSRF-TOKEN"))}
    request(url, "POST", "/login", {"email": "owner@example.test", "password": PASSWORD}, opener=opener, headers=csrf())
    request(url, "POST", "/user/confirm-password", {"password": PASSWORD}, opener=opener, headers=csrf(), expected=201)
    return json.loads(request(url, "POST", "/tokens", {"name": "upgrade"}, opener=opener, headers=csrf(), expected=201))["token"]


def start(binary, state, url, label):
    global process
    with (root / (label + ".stdout")).open("wb") as out, (root / (label + ".stderr")).open("wb") as err:
        process = subprocess.Popen([str(binary), "serve", "--state-dir", str(state)], cwd=root, stdout=out, stderr=err)
    for _ in range(200):
        assert process.poll() is None, (label, (root / (label + ".stderr")).read_text())
        try:
            return json.loads(request(url, "GET", "/health"))
        except (OSError, urllib.error.URLError):
            time.sleep(.05)
    raise AssertionError("server did not become healthy: " + label)


def stop():
    global process
    if process:
        process.terminate()
        assert process.wait(timeout=20) == 0
        process = None


def snapshot(state):
    """Typed, exact logical snapshot including all tables, schema and BLOB bytes."""
    with closing(sqlite3.connect(f"file:{state / 'wip-server.sqlite'}?mode=ro", uri=True)) as db:
        assert db.execute("pragma integrity_check").fetchall() == [("ok",)]
        assert not db.execute("pragma foreign_key_check").fetchall()
        schema = db.execute("select type,name,tbl_name,sql from sqlite_master order by type,name").fetchall()
        tables = {}
        for (name,) in db.execute("select name from sqlite_master where type='table' order by name"):
            quoted = '"' + name.replace('"', '""') + '"'
            values = [[{"blob_hex": v.hex()} if isinstance(v, bytes) else v for v in row]
                      for row in db.execute("select * from " + quoted)]
            values.sort(key=lambda value: json.dumps(value, sort_keys=True))
            tables[name] = values
    return {"schema": schema, "tables": tables}


def evidence(label, state):
    data = snapshot(state)
    result = {"logical_sha256": sha(json.dumps(data, sort_keys=True).encode()),
              "database_sha256": sha((state / "wip-server.sqlite").read_bytes()),
              "sqlite_files": {p.name: sha(p.read_bytes()) for p in
                               (state / "wip-server.sqlite", state / "wip-server.sqlite-wal") if p.exists()},
              "instance_sha256": sha((state / "instance").read_bytes()),
              "tables": {name: {"rows": len(rows), "sha256": sha(json.dumps(rows, sort_keys=True).encode())}
                         for name, rows in data["tables"].items()}}
    report.setdefault("evidence", {})[label] = result
    return data


def refuse(binary, state, label, command, expected, active=False):
    before = evidence(label + "-before", state)
    identity = (state / "instance").read_bytes()
    endpoint = (state / "operator.sock").stat() if active else None
    result = cli(binary, state, command)
    (root / (label + ".stderr")).write_text(result.stderr)
    assert result.returncode != 0 and expected in result.stderr, (label, result.returncode, result.stderr)
    assert evidence(label + "-after", state) == before
    assert (state / "instance").read_bytes() == identity
    assert report["evidence"][label + "-after"]["sqlite_files"] == report["evidence"][label + "-before"]["sqlite_files"]
    if active:
        assert (state / "operator.sock").stat().st_ino == endpoint.st_ino
    else:
        assert not (state / "operator.sock").exists()
    report.setdefault("refusals", {})[label] = {"exit_code": result.returncode, "stderr": result.stderr}
    passed(label + ": refusal preserved exact database file, logical rows and instance bytes")


def populate(binary, label, blobs=False, sources=False):
    state = root / label
    with socket.socket() as sock:
        sock.bind(("127.0.0.1", 0))
        port = sock.getsockname()[1]
    url = f"http://127.0.0.1:{port}"
    result = cli(binary, state, "init", "--listen-host", "127.0.0.1", "--listen-port", str(port))
    assert result.returncode == 0, result.stderr
    health = start(binary, state, url, label + "-populate")
    password = root / "password"
    password.write_text(PASSWORD + "\n")
    password.chmod(0o600)
    for who in ("owner", "member", "outsider"):
        operator(binary, state, "account", "create", "--name", who, "--email", who + "@example.test", "--password-file", password)
    password.unlink()
    org = operator(binary, state, "organization", "create", "--account", "owner@example.test", "--name", "Upgrade", "--slug", "upgrade")["organization"]
    operator(binary, state, "member", "provision", "--account", "owner@example.test", "--organization", org["id"], "--member", "member@example.test", "--role", "member")
    token = login(url)
    repo = json.loads(request(url, "POST", f'/api/organizations/{org["id"]}/repos',
                             {"name": "Retained", "slug": "retained", "creation_key": "11111111-2222-4333-8444-555555555555"}, token, expected=201))
    path = f'/api/organizations/{org["id"]}/repos/{repo["id"]}'
    raw = bytes((i * 31 + i // 251 + 17) % 256 for i in range(4099))
    if blobs:
        request(url, "PUT", path + "/blobs/" + sha(raw) + "?length=" + str(len(raw)), raw, token, expected=201)
    source = None
    if sources:
        request(url, "POST", path + "/publisher-registrations", {"publisher_id": PUBLISHER}, token)
        # Deliberately noncanonical spacing and unknown payload: Server must
        # retain opaque source bytes, not normalize or apply client events.
        source = ' \t' + json.dumps({"Version": 2, "PublisherID": PUBLISHER, "Actions": [{"Event": {
            "ID": "01ARZ3NDEKTSV4RRFFQ69G5FAV", "Type": "matter.created", "OccurredAt": "2026-01-01T00:00:00Z",
            "Actor": "human", "Causation": "01ARZ3NDEKTSV4RRFFQ69G5FAV", "Correlation": "01ARZ3NDEKTSV4RRFFQ69G5FAV",
            "Repo": "01ARZ3NDEKTSV4RRFFQ69G5FAW", "Clone": "", "Worktree": "", "Subject": "01ARZ3NDEKTSV4RRFFQ69G5FAX",
            "Payload": {"qualification": "verbatim", "blob_digest": sha(raw)}}, "Baseline": "", "Parent": "", "Ancestors": None}]}, indent=2) + '\r\n'
        change = {"version": 2, "publisher_id": PUBLISHER, "group_id": "01ARZ3NDEKTSV4RRFFQ69G5FAV",
                  "source_repo_id": "01ARZ3NDEKTSV4RRFFQ69G5FAW", "source": source}
        assert json.loads(request(url, "POST", path + "/changes", {"changes": [change]}, token))["sequences"] == [1]
    stop()
    return state, url, health, token, path, raw, source


def main():
    current = build("current", CURRENT, working_tree=True)
    published = build("published", PUBLISHED)
    foundation = build("foundation", FOUNDATION, FOUNDATION_SHARED)
    blobs = build("blobs", BLOBS, BLOBS_SHARED)
    report["qualification_scope"] = {
        "same_schema": "published prior executable replacement; not a migration",
        "historical_reconstruction": "foundation/blob revisions used sibling replace; paired explicit contemporary shared commits",
        "failed_upgrade": "real embedded migration fails on injected table collision after an earlier migration commits; recover from untouched stopped backup",
        "source_fixture": "accepted HTTP source fixture, not client-authored/applied history"}

    state, url, health, token, path, raw, source = populate(published, "published-state", True, True)
    baseline = evidence("published-populated", state)
    backup = root / "published-backup"
    shutil.copytree(state, backup)
    assert snapshot(backup) == baseline
    identity = (state / "instance").read_bytes()
    upgraded = start(current, state, url, "published-to-current")
    assert upgraded["runtime_id"] == health["runtime_id"]
    assert evidence("published-current-startup", state) == baseline, "startup changed populated prior schema state"
    assert (state / "instance").read_bytes() == identity
    assert request(url, "GET", path + "/blobs/" + sha(raw), token=token) == raw
    feed = json.loads(request(url, "GET", path + "/changes", token=token))
    assert feed["changes"][0]["source"] == source
    assert feed["changes"][0]["publisher_id"] == PUBLISHER
    assert feed["changes"][0]["group_id"] == "01ARZ3NDEKTSV4RRFFQ69G5FAV"
    # Old token authenticates; password is independently tested without resets.
    login(url)
    stop()
    after = evidence("published-current", state)
    for table in baseline["tables"]:
        if table not in ("sessions", "bearer_tokens", "sqlite_sequence"):
            assert after["tables"][table] == baseline["tables"][table], table
    report["retained"] = {"runtime_id": health["runtime_id"], "repo_path": path, "publisher_id": PUBLISHER,
                           "blob_sha256": sha(raw), "blob_length": len(raw), "source_sha256": sha(source.encode()),
                           "source_utf8_length": len(source.encode())}
    passed("populated published executable -> current: exact startup snapshot, accounts/password/token, Repo, source identities/bytes, BLOB and runtime/instance identity retained")

    for label, statement in (
            ("incompatible", "update runtime_metadata set value='999' where key='schema.version'"),
            ("partial-record", "delete from migrations where migration='0004_01_01_000000_create_exchange'")):
        damaged = root / label
        shutil.copytree(backup, damaged)
        with closing(sqlite3.connect(damaged / "wip-server.sqlite")) as db, db:
            db.execute(statement)
        refuse(current, damaged, label, "serve", "incompatible" if label == "incompatible" else "required shared migrations")
        # Recovery uses a separately retained, stopped, consistent private copy;
        # no in-place migration/metadata surgery is advertised as recovery.
        recovered = root / (label + "-restore")
        shutil.copytree(backup, recovered)
        assert snapshot(recovered) == baseline
        assert start(current, recovered, url, label + "-restored")["runtime_id"] == health["runtime_id"]
        assert snapshot(recovered) == baseline
        assert request(url, "GET", path + "/blobs/" + sha(raw), token=token) == raw
        assert json.loads(request(url, "GET", path + "/changes", token=token))["changes"][0]["source"] == source
        stop()
        passed(label + ": restoring stopped private backup recovers exact source/BLOB/identity and old bearer access")

    for label, binary, has_blobs in (("foundation-state", foundation, False), ("blobs-state", blobs, True)):
        oldstate, oldurl, oldhealth, oldtoken, oldpath, oldraw, _ = populate(binary, label, has_blobs)
        oldbaseline = evidence(label + "-populated", oldstate)
        oldbackup = root / (label + "-backup")
        shutil.copytree(oldstate, oldbackup)
        backup_hash = sha((oldbackup / "wip-server.sqlite").read_bytes())
        refuse(current, oldstate, label + "-current-serve", "serve", "required shared migrations")
        refuse(current, oldstate, label + "-current-init", "init", "not empty")
        assert start(binary, oldstate, oldurl, label + "-active-owner")["runtime_id"] == oldhealth["runtime_id"]
        refuse(current, oldstate, label + "-active-upgrade", "upgrade", "owns this state directory", active=True)
        assert json.loads(request(oldurl, "GET", "/health"))["runtime_id"] == oldhealth["runtime_id"]
        stop()
        identity = (oldstate / "instance").read_bytes()
        upgrade(current, oldstate, label + "-upgrade", 1 if has_blobs else 2, oldhealth["runtime_id"])
        migrated = evidence(label + "-upgraded", oldstate)
        retained_tables(oldbaseline, migrated)
        assert (oldstate / "instance").read_bytes() == identity
        assert len(migrated["tables"]["migrations"]) == 4
        assert set(migrated["tables"]) >= {"repo_blobs", "repo_changes", "publisher_registrations"}
        assert not migrated["tables"]["repo_changes"] and not migrated["tables"]["publisher_registrations"]
        if not has_blobs:
            assert not migrated["tables"]["repo_blobs"]
        upgrade(current, oldstate, label + "-repeat-upgrade", 0, oldhealth["runtime_id"])
        assert evidence(label + "-repeat", oldstate) == migrated
        assert sha((oldstate / "wip-server.sqlite").read_bytes()) == report["evidence"][label + "-upgraded"]["database_sha256"]
        assert start(current, oldstate, oldurl, label + "-current")["runtime_id"] == oldhealth["runtime_id"]
        assert snapshot(oldstate) == migrated
        exercise_schema(oldurl, oldpath, oldtoken, oldraw, source, has_blobs)
        login(oldurl)
        stop()
        passed(label + ": actual populated upgrade preserves all existing rows/schema/identity, repeated upgrade is byte-exact no-op, new BLOB/source schema serves real HTTP")

        if not has_blobs:
            upgrade_refusals(current, oldbackup)
            failed_upgrade(current, binary, oldbackup, oldurl, oldhealth, oldtoken, oldpath, oldraw, source)
        assert snapshot(oldbackup) == oldbaseline
        assert sha((oldbackup / "wip-server.sqlite").read_bytes()) == backup_hash
        passed(label + ": untouched stopped backup remains byte-exact after qualification")
    upgrade(current, backup, "published-noop-upgrade", 0, health["runtime_id"])
    assert snapshot(backup) == baseline
    report["status"] = "PASS"
    return 0


def upgrade(binary, state, label, expected_count, runtime_id):
    result = cli(binary, state, "upgrade")
    (root / (label + ".stdout")).write_text(result.stdout)
    (root / (label + ".stderr")).write_text(result.stderr)
    assert result.returncode == 0, (label, result.stderr)
    receipt = json.loads(result.stdout)
    assert receipt == {"upgraded": True, "migrations_applied": expected_count, "runtime_id": runtime_id}, receipt
    assert not (state / "operator.sock").exists(), "offline upgrade started an operator service"
    report.setdefault("upgrades", {})[label] = receipt


def retained_tables(before, after):
    assert set(map(tuple, before["schema"])) <= set(map(tuple, after["schema"])), "preexisting schema changed"
    for table, values in before["tables"].items():
        if table == "migrations":
            assert all(row in after["tables"][table] for row in values)
        elif table == "sqlite_sequence":
            assert [row for row in after["tables"][table] if row[0] != "migrations"] == [row for row in values if row[0] != "migrations"]
        else:
            assert after["tables"][table] == values, "upgrade changed existing " + table


def exercise_schema(url, path, token, raw, source, has_blob):
    if has_blob:
        assert request(url, "GET", path + "/blobs/" + sha(raw), token=token) == raw
    request(url, "PUT", path + "/blobs/" + sha(raw) + "?length=" + str(len(raw)), raw, token, expected=200 if has_blob else 201)
    assert request(url, "GET", path + "/blobs/" + sha(raw), token=token) == raw
    request(url, "POST", path + "/publisher-registrations", {"publisher_id": PUBLISHER}, token)
    assert json.loads(request(url, "GET", path + "/changes", token=token))["changes"] == []
    change = {"version": 2, "publisher_id": PUBLISHER, "group_id": "01ARZ3NDEKTSV4RRFFQ69G5FAV",
              "source_repo_id": "01ARZ3NDEKTSV4RRFFQ69G5FAW", "source": source}
    assert json.loads(request(url, "POST", path + "/changes", {"changes": [change]}, token))["sequences"] == [1]
    feed = json.loads(request(url, "GET", path + "/changes", token=token))
    assert feed["changes"][0]["source"] == source
    assert feed["changes"][0]["publisher_id"] == PUBLISHER


def upgrade_refusals(current, backup):
    for label, statement, expected in (
            ("upgrade-version", "update runtime_metadata set value='999' where key='schema.version'", "incompatible"),
            ("upgrade-unknown", "insert into migrations(migration,batch) values('9999_unknown',99)", "not a supported prefix"),
            ("upgrade-nonprefix", "delete from migrations where migration='0001_01_01_000000_create_runtime_metadata'", "not a supported prefix"),
            ("upgrade-identity", None, "does not match")):
        state = root / label
        shutil.copytree(backup, state)
        if statement:
            with closing(sqlite3.connect(state / "wip-server.sqlite")) as db, db:
                db.execute(statement)
        else:
            (state / "instance").write_text("11111111-2222-4333-8444-555555555555\n")
        refuse(current, state, label, "upgrade", expected)


def failed_upgrade(current, older, backup, url, health, token, path, raw, source):
    state = root / "failed-migration"
    shutil.copytree(backup, state)
    # Actual migration 3 commits, then migration 4 attempts to create its
    # publisher table and collides with this deliberately incompatible table.
    with closing(sqlite3.connect(state / "wip-server.sqlite")) as db, db:
        db.execute("create table repo_changes (qualification_collision text)")
        db.execute("insert into repo_changes values ('preserve collision sentinel')")
    before = evidence("failed-migration-before", state)
    identity = (state / "instance").read_bytes()
    result = cli(current, state, "upgrade")
    (root / "failed-migration.stderr").write_text(result.stderr)
    assert result.returncode == 1 and "after 1 completed migrations" in result.stderr, result.stderr
    assert "keep ingress off" in result.stderr and "earlier migrations may remain applied" in result.stderr
    assert "already exists" in result.stderr and "repo_changes" in result.stderr
    after = evidence("failed-migration-after", state)
    retained_tables(before, after)
    assert (state / "instance").read_bytes() == identity
    assert len(after["tables"]["migrations"]) == 3
    assert "repo_blobs" in after["tables"] and not after["tables"]["repo_blobs"]
    assert "publisher_registrations" not in after["tables"], "failed migration was not individually rolled back"
    assert not (state / "operator.sock").exists()
    report["failed_migration"] = {"exit_code": result.returncode, "stderr": result.stderr,
                                  "completed_migrations": 1, "migration_records_after": after["tables"]["migrations"]}
    refuse(current, state, "failed-migration-serve", "serve", "required shared migrations")
    refuse(current, state, "failed-migration-retry", "upgrade", "after 0 completed migrations")
    recovered = root / "failed-restored"
    shutil.copytree(backup, recovered)
    assert snapshot(recovered) == snapshot(backup)
    assert start(older, recovered, url, "failed-restored-old")["runtime_id"] == health["runtime_id"]
    assert snapshot(recovered) == snapshot(backup)
    stop()
    upgrade(current, recovered, "failed-restored-upgrade", 2, health["runtime_id"])
    retained_tables(snapshot(backup), evidence("failed-restored-upgraded", recovered))
    assert start(current, recovered, url, "failed-restored-current")["runtime_id"] == health["runtime_id"]
    exercise_schema(url, path, token, raw, source, False)
    stop()
    passed("real later migration failure honestly reports one committed migration, retains all prior data, refuses serve/retry without mutation; untouched backup restores old runtime and subsequently upgrades successfully")


if __name__ == "__main__":
    base = Path(os.environ.get("WIP_SERVER_QUAL_BASE", SOURCE / ".amp/in/m8-upgrade")).resolve()
    if base.is_relative_to(SOURCE / ".amp/in"):
        exclude = Path(checked(["git", "rev-parse", "--git-path", "info/exclude"]).strip())
        if not exclude.is_absolute():
            exclude = SOURCE / exclude
        assert "/.amp/in/" in exclude.read_text().splitlines(), "exclude /.amp/in/ before writing private evidence"
    base.mkdir(parents=True, exist_ok=True)
    root = Path(tempfile.mkdtemp(prefix="run-", dir=base))
    root.chmod(0o700)
    (root / "tmp").mkdir()
    print("INFO evidence_root=" + str(root), flush=True)
    status = 1
    try:
        status = main()
    except Exception:
        report["status"] = "ERROR"
        report["error"] = traceback.format_exc()
        traceback.print_exc()
    finally:
        stop()
        (root / "report.json").write_text(json.dumps(report, indent=2, sort_keys=True) + "\n")
        print(report["status"] + " report=" + str(root / "report.json"), flush=True)
    raise SystemExit(status)
