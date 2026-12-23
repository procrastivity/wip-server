# Wip conformance fixtures

The shared black-box conformance suite for the `wip-server` compatibility
contract. Go module `github.com/procrastivity/wip-server/contract/fixtures`
(`go 1.23`). Design of record:
`../conformance/setup-and-evidence.md`; normative contract:
`../profile/public-profile.md`; phase handoff for the foundation matter:
`../../engineering/other/contract-phase-handoff.md`.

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
internal/adapters/server/ Server adapter (private operator provisioning)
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

### Current lifecycle and priority conformance

From the Server repository root, with Go 1.27.4, PHP 8.5, Composer-installed
current Cloud, PostgreSQL 17 tools, `sqlite3`, and `timeout` on PATH:

```sh
WIP_CLIENT_REPO=/path/to/wip \
WIP_CLOUD_PATH=/path/to/wip-cloud \
WIP_CONFORMANCE_BASE=/existing/private/evidence-directory \
WIP_CONFORMANCE_PG_HOST=/path/to/private/postgres-socket \
WIP_CONFORMANCE_PG_PORT=5432 \
python3 scripts/qualify-conformance.py
```

Use a disposable-capable local PostgreSQL cluster, never a live Cloud
database. The Cloud adapter creates a unique UTF-8 `wip_conformance_*`
database and private local storage and drops only its own database/storage.
Server builds from this checkout into an adapter-owned temporary directory,
initializes fresh state, and provisions accounts/organizations/Repos through
the private operator channel. Keep `TMPDIR` reasonably short for Server's
Unix socket. No existing endpoint, database name, state directory, client
HOME, or ordinary store is accepted by the wrapper. Cleanup failures fail
the command; evidence/logs remain under the selected evidence directory.

The wrapper captures checkout HEAD pins for this invocation, overrides the
historical client pin, and runs `TestClientLifecycleConformance` and
`TestSharedPriorityConformance` with Go's race detector on each fresh backend.
It then runs `TestDeterministicOverlapConformance` on two additional fresh,
explicitly instrumented targets. Ordinary and instrumented results are separate.
`result.json`, per-backend `run.json`,
`summary.json`, redacted wire/command cases, and process exit codes identify
the actual tested versions and outcomes. Dirty checkouts are recorded, not
silently equated with their committed revisions; check the manifests before
making a release claim.

Qualification fails closed unless the evidence summary contains exactly
both lifecycle orders, their two client evidence records and all three
priority cases (seven passing records). A skipped or filtered test cannot
turn an incomplete run into a qualification pass. Each instrumented target
must also contain exactly the two passing deterministic-overlap records.

The shared assertions cover independent Matter/Stage/Step families;
start/pause/resume/finish/cancel; sibling reorder/remove and tombstones;
later edits on the other client's received family; reversed publication
orders; exact inline and spilled bytes; successful committed-but-lost source
acknowledgement replay; contiguous immutable source-v2 identities; durable
applied receipts; and replay without duplicate effects. After both lifecycle
rounds a third empty store reconstructs all expected final nodes, hierarchy,
states, order, tombstones and content from the backend alone.

The priority cases pin strict creation metadata (`01` versus `1`, `02`
versus `2`), replay with reordered request keys, original creation retry
after remote update/clearing, and distinct identities sharing a remote.
They also run eight start-barrier attempts each for duplicate/distinct
publication plus a reader (alternating same-publisher/distinct-group and
distinct-publisher/same-group), and double deletion plus registration,
publication and preview. Every attempt checks exact acknowledgement
allocation, contiguous cursor continuation and source bytes, or single
deletion, consistent successful previews, public post-delete absence and
unchanged sibling metadata. Attempt outcomes appear in the backend logs.

The barrier synchronizes client launches only: these are **timing-dependent
race attempts**, not deterministic backend lock/transaction overlap proof.

The separate deterministic cases pause the real handler after successful SQL
inside its uncommitted transaction, launch peers, require positive backend
observations, then release it and reuse the same current-wire assertions:

- Two publication schedules cover same-publisher/distinct-group and
  distinct-publisher/same-group, each with duplicate retry and reader. The
  held writer must receive the first sequence; the reader must observe at
  least that committed row, and prefix plus continuation must match all exact
  acknowledged identities and source bytes once.
- Four deletion schedules hold delete, registration, publication or preview
  first, with both deletes and the other operations queued behind it. The
  held operation must succeed; delete-first requires all peers to see 404;
  preview-first requires the exact initial counts. Shared single-delete,
  snapshot, post-delete absence and sibling-preservation checks still apply.

Instrumentation lives only in adapters and private temporary runtimes:
Server uses a Go build overlay for request tags and a synchronous SQL
listener in the actual assembly configuration. A private modfile selects an
exact disposable copy of the resolved shared dependency because Go forbids
overlays inside its module cache. Neither the cache nor production source is
edited. Actual pool stats must show all peers waiting behind the held
single connection. This is deterministic **request/pool overlap**, not
simultaneously executing SQLite operation transactions; peers can queue
during authentication. The inference assumes no unrelated traffic in that
disposable process.

Cloud's test-only router boots the actual HTTP kernel/controllers and adds
a synchronous `QueryExecuted` listener. Each tagged request gets its own
isolated PHP HTTP worker to avoid the prefork development server queuing
several peers inside one blocked worker. `pg_stat_activity` must show every
tagged peer waiting on a lock whose blocking chain reaches the held
transaction's PID. Worker groups are killed and reaped on completion or
cancellation; logs are retained in `adapter.log`. Worker startup is serialized
until its actual `/up` response carries the expected private worker ID, then
operation requests execute concurrently with separate transports. Bare TCP
acceptance is not treated as proof that the intended PHP worker is serving.

Atomic held markers, backend entry markers, real wait observations and no
completed request before release are required. Time supplies only polling
cadence and failure deadlines, never evidence of overlap. Instrumentation
hashes and descriptions are recorded in `run.json`. These schedules do not
enumerate every post-release ordering or cover crashes/rollback.

Public absence does not prove physical orphan cleanup, and request key reordering
does not replace Cloud's native persisted-JSON-reordering regression.
Those backend-internal assertions remain native-suite responsibilities.

This journey does not cover every lifecycle amendment, locator conflicts,
concurrent edits of the same node, feeds larger than one page, process
interruption, watch, administrative revocation, or backup rollback.
The Server-specific fault/recovery journey remains `scripts/qualify-sync.py`;
its SQLite/operator assertions are deliberately not presented as shared
Cloud assertions.

### Historical profile runs

The commands below retain the earlier profile and pins for reproducibility.
They are **not current publisher/source-v2 compatibility evidence**:
historical API helpers and client journeys still use `/origins` and/or
envelope v1, which current backends reject. Do not run the whole historical
suite against current sources and interpret skipped/failing v1 cases as a
current compatibility result.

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
[`cloud-baseline-reconciliation.md` §9](../../engineering/other/cloud-baseline-reconciliation.md#9-december-3-local-correction-and-acceptance-reconciliation)
for candidate identity and passing evidence; §3 preserves the baseline failure.
