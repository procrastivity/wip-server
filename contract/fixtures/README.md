# Wip conformance fixtures

The shared black-box conformance suite for the `wip-server` compatibility
contract. Go module `github.com/procrastivity/wip-server/contract/fixtures`
(`go 1.23`). Design of record:
`../conformance/setup-and-evidence.md`; normative contract:
`../profile/public-profile.md`; phase handoff for the foundation matter:
`../conformance/phase-handoff.md`.

Cases observe only the public wire surface; adapters provision test state
through host-local administration only — never the API under test.

## Layout

```
cmd/conformance/          thin CLI wrapper over `go test` (§5.6)
internal/runner/          Adapter contract, target descriptors, instrumented
                          HTTP client, evidence recorder, redaction
targets/*.yaml            target descriptors (wip-conformance/target/v1)
internal/adapters/        adapter registry (blank imports)
internal/adapters/cloud/  Cloud adapter + provision.php (PHP provisioning)
internal/adapters/wipserver/   (added by wip-server-foundation)
internal/cases/           suite machinery (cases.Main, Session, assertions,
                          data loader) + unit tests
internal/cases/{smoke,authlifecycle,feedblob}/   API case packages
internal/clientjourneys/  unchanged-built-client subprocess journeys
data/v1/                  versioned raw fixtures + index.json (sha256-verified)
```

## Prerequisites

- **Go** (module `go 1.23`; developed on 1.26.x).
- **Target-specific** (Cloud baseline): PostgreSQL 17 unix socket at
  `/var/run/postgresql` (peer auth as `$USER`), PHP 8.5 + composer already
  installed in the target checkout (`vendor/autoload.php` required), and a
  wrapper providing the tools — on this host `/tmp/wip-exchange-env.sh`
  (nix PHP/PG + proot socket bind; see `wip/AGENTS.md`). The PHP ini
  overlay for >8 MiB uploads is applied automatically by the adapter.
- **`internal/clientjourneys` additionally**: `sqlite3` and `timeout(1)`
  on `PATH`; builds `go build ./cmd/wip` from the client checkout
  (`WIP_CLIENT_REPO`, default `/home/beausimensen/Code/wip`; pin
  `169fbbf3aeb4e16830591050b8007fc1403b6bc3`, override
  `WIP_CLIENT_REVISION`).

## Run

```sh
cd contract/fixtures

# Full suite against the pinned Cloud baseline (canonical):
WIP_CONFORMANCE_TARGET=cloud-baseline /tmp/wip-exchange-env.sh \
  go test -count=1 -timeout=10m ./...

# One package / one case-ID glob / thin CLI (same engine):
go test -count=1 ./internal/cases/feedblob/
go test -count=1 ./internal/cases/... -args --fixture 'feedblob.exchange.*'
go run ./cmd/conformance --target cloud-baseline --fixture 'smoke.*'
```

Target selection: `--target <name-or-path>` flag or
`WIP_CONFORMANCE_TARGET` env; `<name>` resolves to `targets/<name>.yaml`.
Always `-count=1` (evidence runs must not be cached).

Each case package (`smoke`, `authlifecycle`, `feedblob`, `clientjourneys`)
runs its own disposable target and writes its own evidence dir — one
`go test ./...` produces one run dir per package.

## Evidence

Per run: `../evidence/runs/<UTC-ts>-<target>-<runid8>/` with `run.json`
(`wip-conformance-evidence/v1`), `summary.json` (verdict + rollup),
`cases/*.json`, `captures/`, `divergences.json`, `adapter.log`. Verdicts:
`PASS` / `DIVERGENT` / `INCOMPLETE` / `FAIL`; `secrets_leak` invalidates a
run. Process exit is non-zero unless every package verdict is `PASS`.

The unmodified pinned Cloud baseline still FAILs
`feedblob.exchange.source-byte-fidelity` (TrimStrings). December 3 Cloud fix
`f8a67b332d31fb7fdacdd80e14223849f1c44293`, now pushed to main, passes all
four conformance packages locally without changing fixture assertions.
Automatic deployment completion is not verified here. See
[`cloud-baseline-reconciliation.md` §9](../conformance/cloud-baseline-reconciliation.md#9-december-3-local-correction-and-acceptance-reconciliation)
for candidate identity and passing evidence; §3 preserves the baseline failure.
