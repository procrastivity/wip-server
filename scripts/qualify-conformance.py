#!/usr/bin/env python3
"""Run identical lifecycle, amendment and priority contracts on fresh backends.

Requires Go, PHP 8.5 + Composer-installed Cloud, PostgreSQL 17 client tools and
a disposable-capable PostgreSQL cluster. Never accepts an existing endpoint,
Server state directory, database name, or client HOME. Evidence is retained;
the adapters delete only the runtime state/databases/storage they created.
"""
import copy
import json
import os
from pathlib import Path
import subprocess
import tempfile


def revision(path):
    return subprocess.check_output(["git", "-C", str(path), "rev-parse", "HEAD"], text=True).strip()


def require_cases(path, overlap=False):
    summary = json.loads(path.read_text())
    expected = {
        "clientjourneys.lifecycle.reverse-false",
        "clientjourneys.lifecycle.reverse-true",
        "clientjourneys.lifecycle.reverse-false.client",
        "clientjourneys.lifecycle.reverse-true.client",
        "clientjourneys.amendment.reverse-false",
        "clientjourneys.amendment.reverse-true",
        "clientjourneys.amendment.reverse-false.client",
        "clientjourneys.amendment.reverse-true.client",
        "current.creation-identity",
        "current.reader-publication-attempts",
        "current.deletion-race-attempts",
    }
    if overlap:
        expected = {"current.reader-publication-overlap", "current.deletion-overlap"}
    cases = summary["cases"]
    if (summary["verdict"] != "PASS" or summary["secrets_leak"]
            or sorted(case["id"] for case in cases) != sorted(expected)
            or any(case["result"] != "pass" for case in cases)):
        raise ValueError("required passing evidence records not present in " + str(path))


def main():
    server = Path(__file__).resolve().parents[1]
    client = Path(os.environ["WIP_CLIENT_REPO"]).resolve(strict=True)
    cloud = Path(os.environ["WIP_CLOUD_PATH"]).resolve(strict=True)
    base = Path(os.environ["WIP_CONFORMANCE_BASE"]).resolve(strict=True)
    root = Path(tempfile.mkdtemp(prefix="conformance-", dir=base))
    root.chmod(0o700)
    print("Evidence: " + str(root), flush=True)
    env = dict(os.environ, WIP_CLIENT_REPO=str(client), WIP_CLIENT_REVISION=revision(client))
    targets = {
        "server": {"adapter": "wip-server", "adapter_config": {
            "server_path": str(server), "expect_revision": revision(server)}},
        "cloud": {"adapter": "cloud", "adapter_config": {
            "cloud_path": str(cloud), "expect_revision": revision(cloud),
            "pg_host": os.environ.get("WIP_CONFORMANCE_PG_HOST", "/var/run/postgresql"),
            "pg_port": os.environ.get("WIP_CONFORMANCE_PG_PORT", "5432")}},
    }
    # Ordinary binaries/routers remain qualified separately. Instrumentation
    # observes and holds current handlers; it never substitutes their results.
    for name in list(targets):
        targets[name+"-overlap"] = copy.deepcopy(targets[name])
        targets[name+"-overlap"]["adapter_config"]["overlap_probe"] = True
    results = {}
    for name, descriptor in targets.items():
        descriptor.update(schema="wip-conformance/target/v1", name=name+"-current", harness="api")
        target = root / (name+".yaml")
        target.write_text(json.dumps(descriptor, indent=2))  # JSON is valid YAML.
        overlap = name.endswith("-overlap")
        tests = "^TestDeterministicOverlapConformance$" if overlap else "^Test(ClientLifecycle|ClientConcurrentAmendment|SharedPriority)Conformance$"
        command = ["go", "test", "-race", "./internal/clientjourneys", "-run", tests,
                   "-count=1", "-timeout=15m", "-v", "-target", str(target),
                   "-evidence-dir", str(root / name)]
        result = subprocess.run(command, cwd=server / "contract/fixtures", env=env,
                                text=True, stdout=subprocess.PIPE, stderr=subprocess.STDOUT)
        (root / (name+".log")).write_text(result.stdout)
        print(result.stdout, end="", flush=True)
        results[name] = {"exit": result.returncode, "revision": descriptor["adapter_config"]["expect_revision"]}
        try:
            require_cases(root / name / "summary.json", overlap)
        except (OSError, ValueError, KeyError, TypeError) as error:
            results[name]["evidence_error"] = str(error)
    report = {"client_revision": revision(client), "backends": results,
              "scope": "ordinary backends: lifecycle and concurrent amendment orders/third-store reconstruction, creation identity, timing-dependent attempts; separate instrumented current handlers: two held-publication and four held deletion/register/publish/preview schedules with observed backend waiters"}
    (root / "result.json").write_text(json.dumps(report, indent=2)+"\n")
    if any(r["exit"] or r.get("evidence_error") for r in results.values()):
        raise SystemExit("RESULT FAIL: inspect " + str(root))
    print("RESULT PASS: both ordinary backends and both deterministic-overlap targets; evidence=" + str(root))


if __name__ == "__main__":
    main()
