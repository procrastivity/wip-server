#!/usr/bin/env python3
"""Matter 6: actual source-free executable, disposable SQLite, no publisher/feed."""
from concurrent.futures import ThreadPoolExecutor
import hashlib
from http.client import HTTPConnection
import json
import os
from pathlib import Path
import shutil
import signal
import socket
import sqlite3
import subprocess
import tempfile
import time
import urllib.error
import urllib.parse
import urllib.request
from http.cookiejar import CookieJar

SOURCE = Path(__file__).resolve().parents[1]
BASE = Path(os.environ.get("WIP_SERVER_QUAL_BASE", Path.home()/".cache/wip-server-qualification"))
BASE.mkdir(parents=True, exist_ok=True)
ROOT = Path(tempfile.mkdtemp(prefix="blobs-", dir=BASE))
os.chmod(ROOT, 0o700)
RUN = ROOT/"run"
RUN.mkdir()
BIN = RUN/"wip-server"
STATE = ROOT/"state"
ENV = dict(os.environ, GOTOOLCHAIN="go1.27.4", CGO_ENABLED="0",
           TMPDIR=os.environ.get("TMPDIR", str(Path.home()/".cache/wip-go-tmp")))
Path(ENV["TMPDIR"]).mkdir(parents=True, exist_ok=True)
CHECKS = []
process = None
print(f"INFO evidence_root={ROOT}", flush=True)


def passed(message):
    CHECKS.append(message)
    print("PASS "+message, flush=True)


def command(*args):
    p = subprocess.run([str(BIN), *args], cwd=RUN, capture_output=True, text=True, timeout=30)
    assert p.returncode == 0, (args[:2], p.stderr)
    return json.loads(p.stdout)


def start(label, preexec_fn=None):
    global process
    process = subprocess.Popen([str(BIN), "serve", "--state-dir", str(STATE)], cwd=RUN,
                               stdout=(ROOT/(label+".out")).open("w"), stderr=(ROOT/(label+".err")).open("w"),
                               preexec_fn=preexec_fn)
    for _ in range(200):
        assert process.poll() is None, "server exited; see retained logs"
        try:
            with urllib.request.urlopen(BASE_URL+"/health", timeout=1) as response:
                return json.load(response)
        except (OSError, urllib.error.URLError):
            time.sleep(.05)
    raise AssertionError("server not healthy")


def stop():
    global process
    if process is not None:
        process.terminate()
        assert process.wait(timeout=15) == 0
        process = None


def http(method, path, token=None, data=None, expected=200, opener=None, headers=None):
    request_headers = {"Accept": "application/json"}
    if token:
        request_headers["Authorization"] = "Bearer "+token
    if isinstance(data, dict):
        data = json.dumps(data).encode()
        request_headers["Content-Type"] = "application/json"
    request_headers.update(headers or {})
    req = urllib.request.Request(BASE_URL+path, data=data, method=method, headers=request_headers)
    try:
        response = (opener or urllib.request).open(req, timeout=30) if opener else urllib.request.urlopen(req, timeout=30)
    except urllib.error.HTTPError as error:
        response = error
    with response:
        body = response.read()
        assert response.status == expected, (method, path, response.status, body[:160])
        return body, response.headers


def login(email):
    jar = CookieJar()
    opener = urllib.request.build_opener(urllib.request.HTTPCookieProcessor(jar))
    http("GET", "/sanctum/csrf-cookie", expected=204, opener=opener)
    csrf = next(c.value for c in jar if c.name == "XSRF-TOKEN")
    headers = {"X-XSRF-TOKEN": urllib.parse.unquote(csrf)}
    http("POST", "/login", data={"email": email, "password": PASSWORD}, opener=opener, headers=headers)
    csrf = next(c.value for c in jar if c.name == "XSRF-TOKEN")
    headers = {"X-XSRF-TOKEN": urllib.parse.unquote(csrf)}
    http("POST", "/user/confirm-password", data={"password": PASSWORD}, expected=201, opener=opener, headers=headers)
    body, _ = http("POST", "/tokens", data={"name": "blob qualification"}, expected=201, opener=opener, headers=headers)
    return json.loads(body)["token"]


def sql(statement, args=()):
    # Only this newly initialized disposable database; never a user's Wip store.
    with sqlite3.connect(STATE/"wip-server.sqlite", timeout=10) as c:
        return c.execute(statement, args).fetchall()


def blob_path(repo, digest):
    return f'/api/organizations/{repo["organization_id"]}/repos/{repo["id"]}/blobs/{digest}'


def put(repo, data, token, expected=201, digest=None, length=None):
    digest = digest or hashlib.sha256(data).hexdigest()
    body, _ = http("PUT", blob_path(repo, digest)+f'?length={len(data) if length is None else length}',
                   token, data, expected)
    if expected in (200, 201):
        receipt = json.loads(body)
        assert receipt == {"digest": digest, "byte_length": len(data), "created": expected == 201}, receipt
    return digest


def verify(repo, data, token):
    digest = hashlib.sha256(data).hexdigest()
    path = blob_path(repo, digest)
    body, headers = http("GET", path, token)
    assert body == data and headers["X-Blob-SHA256"] == digest
    assert headers["Content-Type"] == "application/octet-stream"
    assert headers["Cache-Control"] == "private, no-store"
    assert int(headers["Content-Length"]) == len(data)
    body, headers = http("HEAD", path, token)
    assert not body and int(headers["Content-Length"]) == len(data)
    rows = sql("select byte_length,content from repo_blobs where repo_id=? and digest=?", (repo["id"], digest))
    assert rows == [(len(data), data)], "durable SQLite bytes/length differ"


try:
    subprocess.run(["go", "build", "-o", str(ROOT/"build"), "./cmd/wip-server"], cwd=SOURCE, env=ENV, check=True)
    shutil.copy2(ROOT/"build", BIN)
    with socket.socket() as s:
        s.bind(("127.0.0.1", 0))
        PORT = s.getsockname()[1]
    BASE_URL = f"http://127.0.0.1:{PORT}"
    command("init", "--state-dir", str(STATE), "--listen-host", "127.0.0.1", "--listen-port", str(PORT))
    initial_health = start("first")
    PASSWORD = "disposable blob qualification password"
    password_file = ROOT/"password"
    password_file.write_text(PASSWORD)
    password_file.chmod(0o600)
    accounts = []
    for label in ("owner", "member", "outsider"):
        result = command("operator", "--state-dir", str(STATE), "account", "create", "--name", label,
                         "--email", label+"@example.test", "--password-file", str(password_file))
        accounts.append(result["result"]["account"])
    password_file.unlink()
    owner, member, outsider = [login(a["email"]) for a in accounts]
    org = command("operator", "--state-dir", str(STATE), "organization", "create", "--account", "owner@example.test",
                  "--name", "Blob shared", "--slug", "blob-shared")["result"]["organization"]
    command("operator", "--state-dir", str(STATE), "member", "provision", "--account", "owner@example.test",
            "--organization", org["id"], "--member", "member@example.test", "--role", "member")
    def create_repo(org_id, token, key):
        body, _ = http("POST", f"/api/organizations/{org_id}/repos", token,
                       {"name": "Blob repo", "slug": "blobs", "creation_key": key}, 201)
        return json.loads(body)
    repo = create_repo(org["id"], owner, "11111111-2222-4333-8444-555555555555")
    foreign = create_repo(accounts[2]["personal_organization"]["id"], outsider, "11111111-2222-4333-8444-555555555555")
    passed("source-free executable initialized and provisioned through live operator + real HTTP")

    vectors = []
    for n in (4099, 33554431, 33554432):
        # A separate-language implementation from shared Go tests; no implementation-derived expected bytes.
        data = bytes((i*31+i//251+17)%256 for i in range(n))
        digest = put(repo, data, member)
        verify(repo, data, owner)
        vectors.append((n, digest))
        passed(f"exact {n} bytes upload/GET/HEAD + independent digest + durable SQLite comparison")
    small = bytes((i*31+i//251+17)%256 for i in range(4099))
    digest = hashlib.sha256(small).hexdigest()
    path = blob_path(repo, digest)
    before = sql("select uploader_id,received_at from repo_blobs where repo_id=? and digest=?", (repo["id"], digest))
    put(repo, small, owner, 200)
    assert sql("select uploader_id,received_at from repo_blobs where repo_id=? and digest=?", (repo["id"], digest)) == before
    for value, length in ((small[:-1],len(small)),(small,len(small)-1),(b"x"+small[1:],len(small))):
        put(repo,value,owner,422,digest,length)
    above = small*(33554433//len(small))+small[:33554433%len(small)]
    put(repo,small,owner,422,length=33554433)
    # An oversized Content-Length is rejected before receiving the body. Do
    # not force a client to finish sending 32 MiB after the server rejects it.
    conn = HTTPConnection("127.0.0.1", PORT, timeout=5)
    conn.putrequest("PUT", blob_path(repo,hashlib.sha256(above).hexdigest())+"?length=33554432")
    conn.putheader("Authorization", "Bearer "+owner)
    conn.putheader("Content-Length", "33554433")
    conn.endheaders()
    response=conn.getresponse(); response.read(); assert response.status==413,response.status
    conn.close()
    assert not sql("select 1 from repo_blobs where digest=?", (hashlib.sha256(above).hexdigest(),))
    verify(repo,small,owner)
    passed("invalid digest/length/truncation/above-cap cannot replace verified bytes or create rows")

    for token in (outsider,):
        http("GET",path,token,expected=404)
        http("HEAD",path,token,expected=404)
        put(repo,small,token,404)
    http("GET",blob_path(foreign,digest),outsider,expected=404)
    put(foreign,small,outsider)
    http("GET",blob_path(foreign,digest),owner,expected=404)
    passed("asymmetric Repo authorization: known digest neither grants access nor links foreign bytes")

    for damaged in (b"", small[:-1], b"x"+small[1:]):
        sql("update repo_blobs set content=? where repo_id=? and digest=?", (damaged,repo["id"],digest))
        http("GET",path,owner,expected=404)
        http("HEAD",path,owner,expected=404)
        put(repo,small,owner,200)
        verify(repo,small,member)
        verify(foreign,small,outsider)
        assert sql("select uploader_id,received_at from repo_blobs where repo_id=? and digest=?",(repo["id"],digest)) == before
    passed("missing/incomplete/same-length corrupt BLOB unavailable; exact repair preserves receipt and other Repo")

    concurrent = b"new concurrent content\x00\xff\nnot a boundary vector"
    cd = hashlib.sha256(concurrent).hexdigest()
    def concurrent_put(_):
        body, _ = http_flexible_put()
        return json.loads(body)["created"]
    def http_flexible_put():
        connection = HTTPConnection("127.0.0.1", PORT, timeout=30)
        connection.request("PUT",blob_path(repo,cd)+f"?length={len(concurrent)}",concurrent,{"Authorization":"Bearer "+owner})
        response=connection.getresponse()
        body=response.read()
        assert response.status in (200,201), response.status
        connection.close()
        return body,response.status
    with ThreadPoolExecutor(max_workers=8) as pool:
        assert sum(pool.map(concurrent_put,range(8))) == 1
    verify(repo,concurrent,owner)
    passed("eight concurrent retries create one receipt, retain one exact durable BLOB")

    # Unknown-length/chunked valid upload, and bounded oversized chunked input.
    for data, expected in ((b"chunked\x00nontrivial\xff"*73,201),(above,413)):
        d=hashlib.sha256(data).hexdigest()
        conn=HTTPConnection("127.0.0.1",PORT,timeout=30)
        conn.request("PUT",blob_path(repo,d)+f"?length={min(len(data),33554432)}",
                     (data[i:i+65536] for i in range(0,len(data),65536)),
                     {"Authorization":"Bearer "+owner},encode_chunked=True)
        response=conn.getresponse(); response.read(); assert response.status==expected,response.status;conn.close()
        if expected==201:verify(repo,data,owner)
    passed("unknown-length chunked receive succeeds; chunked actual bytes above cap rejected without row")

    failed=b"trigger failure atomic durable ack"
    fd=hashlib.sha256(failed).hexdigest()
    sql("create trigger fail_blob before insert on repo_blobs begin select raise(abort,'disposable injected failure'); end")
    put(repo,failed,owner,500)
    assert not sql("select 1 from repo_blobs where repo_id=? and digest=?",(repo["id"],fd))
    put(repo,small,owner,500)
    verify(repo,small,owner)
    sql("drop trigger fail_blob")
    sql("create table commit_fault (user_id integer references users(id) deferrable initially deferred)")
    sql("create trigger fail_commit after insert on repo_blobs begin insert into commit_fault values(-1); end")
    put(repo,failed,owner,500)
    assert not sql("select 1 from repo_blobs where repo_id=? and digest=?",(repo["id"],fd))
    assert not sql("select 1 from commit_fault")
    sql("drop trigger fail_commit")
    sql("drop table commit_fault")
    put(repo,failed,owner)
    verify(repo,failed,owner)
    passed("SQLite injected statement/COMMIT failures: no success/partial row, existing content intact, retry recovers")

    # 100 Continue is emitted on the first body read, after the shared handler's
    # initial authorization. Revoke while that exact request waits for bytes.
    for mutation in ("membership", "token"):
        paused=("paused receive "+mutation).encode()+b"\x00\xff"
        pd=hashlib.sha256(paused).hexdigest()
        raw=socket.create_connection(("127.0.0.1",PORT),timeout=5)
        raw.sendall((f"PUT {blob_path(repo,pd)}?length={len(paused)} HTTP/1.1\r\nHost: 127.0.0.1:{PORT}\r\nAuthorization: Bearer {member}\r\nContent-Length: {len(paused)}\r\nExpect: 100-continue\r\nConnection: close\r\n\r\n").encode())
        interim=b""
        while b"\r\n\r\n" not in interim: interim+=raw.recv(4096)
        assert interim==b"HTTP/1.1 100 Continue\r\n\r\n",interim
        if mutation=="membership":
            command("operator","--state-dir",str(STATE),"member","remove","--account","owner@example.test",
                    "--organization",org["id"],"--member","member@example.test")
        else:
            http("DELETE","/api/token",member,expected=204)
        raw.sendall(paused)
        response=b""
        while True:
            chunk=raw.recv(65536)
            if not chunk:break
            response+=chunk
        raw.close()
        expected=404 if mutation=="membership" else 403
        assert f" {expected} ".encode() in response.split(b"\r\n",1)[0],response[:80]
        assert not sql("select 1 from repo_blobs where digest=?",(pd,))
        if mutation=="membership":
            command("operator","--state-dir",str(STATE),"member","provision","--account","owner@example.test",
                    "--organization",org["id"],"--member","member@example.test","--role","member")
    passed("real TCP 100-Continue barrier: membership removal and token revocation commit during receive; no blob accepted")

    # Truncated TCP stream and receive-side cancellation: no row may survive.
    interrupted=b"interrupted network receive"*181
    interrupted_digest=hashlib.sha256(interrupted).hexdigest()
    raw=socket.create_connection(("127.0.0.1",PORT),timeout=5)
    raw.sendall((f"PUT {blob_path(repo,interrupted_digest)}?length={len(interrupted)} HTTP/1.1\r\nHost: 127.0.0.1:{PORT}\r\nAuthorization: Bearer {owner}\r\nContent-Length: {len(interrupted)}\r\nConnection: close\r\n\r\n").encode()+interrupted[:97])
    raw.shutdown(socket.SHUT_WR)
    truncated_response=b""
    while True:
        chunk=raw.recv(65536)
        if not chunk:break
        truncated_response+=chunk
    raw.close()
    assert b" 422 " in truncated_response.split(b"\r\n",1)[0],truncated_response[:80]
    assert not sql("select 1 from repo_blobs where digest=?",(interrupted_digest,))
    http("HEAD",blob_path(repo,interrupted_digest),owner,expected=404)
    passed("mid-body TCP truncation/cancellation rejected with no durable or available blob")

    lost=b"committed but caller loses response\x00\xff"
    ld=hashlib.sha256(lost).hexdigest()
    conn=HTTPConnection("127.0.0.1",PORT,timeout=5)
    conn.request("PUT",blob_path(repo,ld)+f"?length={len(lost)}",lost,{"Authorization":"Bearer "+owner})
    # Observe durable completion independently, intentionally never read the HTTP response.
    for _ in range(100):
        if sql("select content from repo_blobs where repo_id=? and digest=?",(repo["id"],ld))==[(lost,)]:break
        time.sleep(.02)
    else:raise AssertionError("lost-response upload never committed")
    conn.close()
    stop()
    restarted=start("restarted")
    assert restarted["runtime_id"]==initial_health["runtime_id"]
    put(repo,lost,owner,200)
    verify(repo,lost,owner)
    for n,d in vectors:
        data=bytes((i*31+i//251+17)%256 for i in range(n))
        verify(repo,data,owner)
    passed("response-loss + full process restart: exact retry/identity and all boundary bytes durable")
    if os.environ.get("WIP_SERVER_QUAL_RESOURCE_FAULT") == "1":
        import resource

        def constrain_file_writes():
            # A per-process file-write failure, not a product quota and not a
            # claim that the physical disk or another filesystem was filled.
            signal.signal(signal.SIGXFSZ, signal.SIG_IGN)
            resource.setrlimit(resource.RLIMIT_FSIZE, (65536, 65536))

        stop()
        start("file-write-limited", preexec_fn=constrain_file_writes)
        exhausted = bytes(range(256)) * 8192 + b"independent file-write failure tail"
        ed = hashlib.sha256(exhausted).hexdigest()
        put(repo, exhausted, owner, 500)
        assert not sql("select 1 from repo_blobs where repo_id=? and digest=?", (repo["id"], ed))
        verify(repo, small, owner)
        stop()
        start("after-file-write-failure")
        assert not sql("select 1 from repo_blobs where repo_id=? and digest=?", (repo["id"], ed))
        put(repo, exhausted, owner)
        verify(repo, exhausted, owner)
        passed("RLIMIT_FSIZE injected SQLite/WAL write failure returns no acknowledgement/partial blob; restart and exact retry recover (not physical disk exhaustion)")
    assert sql("pragma integrity_check")==[("ok",)]
    assert sql("pragma foreign_key_check")==[]
    versions={"go":subprocess.check_output(["go","version"],env=ENV,text=True).strip(),
              "python_sqlite":sqlite3.sqlite_version,"sqlite_pragmas":dict((key,sql("pragma "+key)[0][0]) for key in ("journal_mode","synchronous"))}
    (ROOT/"results.json").write_text(json.dumps({"result":"PASS","checks":CHECKS,"versions":versions,"vectors":vectors},indent=2)+"\n")
    passed("SQLite integrity and foreign keys valid; results.json records versions and independent digests")
finally:
    stop()
