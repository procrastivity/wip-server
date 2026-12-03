# Contract phase handoff — `wip-server-contract` → `wip-server-foundation`

- **Matter / step:** `wip-server-contract` / step-09 — "Publish the local
  baseline evidence and phase handoff."
- **Step acceptance:** "A clean disposable run reproduces the Cloud baseline
  and supplies the fixture/profile inputs for foundation. This Step means
  prepare repository documentation/evidence locally; external publication or
  release remains separately authorized."
- **Date:** 2026-12-02
- **Audience:** the `wip-server-foundation` matter. Everything below is
  LOCAL repository state — nothing here has been published externally.

This document is the single entry point for foundation: what exists, how to
run it, how to retarget it at wip-server, the one blocking divergence, the
known harness nits, and the exact evidence index.

**December 3 status update:** the source-byte-fidelity blocker is resolved
by Cloud fix `f8a67b332d31fb7fdacdd80e14223849f1c44293`, pushed to main after
local verification with all four conformance packages passing and no waiver.
This reconciliation accompanies the authorized documentation push;
automatic deployment completion is not verified here. See
[`cloud-baseline-reconciliation.md` §9](cloud-baseline-reconciliation.md#9-december-3-local-correction-and-acceptance-reconciliation)
for exact candidate hashes, run IDs, review and rollout limits. The original
baseline results and December 2 workspace descriptions below remain
historical evidence; they do not describe the patched candidate or today's
repository delivery state. The separate harness follow-ups in §5 remain.

---

## 1. What exists

All deliverables live under `contract/` in this repository
(`/home/beausimensen/Code/wip-server`). The whole `contract/` tree is
currently **uncommitted** (`git status` → `?? contract/`); wip-server HEAD is
`c8c7f4001436986b9dcbfeb928928b283895a644` ("Initial commit").

| Path | Contents |
|---|---|
| `contract/profile/public-profile.md` | The **normative** public compatibility profile (password/manual-pair only). R/B/I/E requirement classes, §1–§11 + appendix evidence index. This is the contract wip-server must satisfy — assertions cite it by section. |
| `contract/inventory/README.md` | Journey↔contract map (15 supported journeys) + cross-cutting rules. |
| `contract/inventory/wip-client-journeys.md` | What the unchanged Wip client puts on the wire (wip @ `169fbbf3aeb4e16830591050b8007fc1403b6bc3`), every claim `file:line`-cited. |
| `contract/inventory/wip-cloud-contracts.md` | What wip Cloud serves (wip-cloud @ `478c6c6b180361a211568356f21ffda03e848dc7`), `file:line`-cited. §11 maps existing Laravel tests as prior art only. |
| `contract/conformance/setup-and-evidence.md` | The harness **design of record**: adapter contract (§2), disposable lifecycle (§3), fixture format (§4), evidence format (§5), divergence model (§6), step handoffs (§7). |
| `contract/conformance/cloud-baseline-reconciliation.md` | Step-06 reconciliation: tested revisions, per-suite results, the blocking TrimStrings finding (§3 there = §4 here), positive/negative controls, isolation statement. |
| `contract/conformance/phase-handoff.md` | This document. |
| `contract/fixtures/` | The runnable conformance suite — nested Go module `github.com/procrastivity/wip-server/contract/fixtures` (`go 1.23`; host Go 1.26.4). See §2/§6. |
| `contract/evidence/runs/` | Per-run evidence dirs (`<UTC-ts>-<target>-<runid8>/`), one per case-package TestMain invocation. See §7. |

---

## 2. How to run

### 2.1 Environment prerequisites (this host)

The Cloud adapter stands up a real Laravel app per case package, so the
following must exist **before** `go test` runs:

1. **PostgreSQL 17** reachable as a unix socket at `/var/run/postgresql`,
   peer auth as `$USER`. On this host there is no system PostgreSQL; the
   working setup is nixpkgs PG17 under `proot` with
   `-b /tmp/pgsock-run/postgresql:/var/run/postgresql` (AppArmor blocks
   unprivileged user namespaces, so `proot`, not `unshare`/`bwrap`). The
   postmaster must already be running; check
   `/tmp/pgsock-run/postgresql/.s.PGSQL.5432`. See `/home/beausimensen/Code/wip/AGENTS.md`
   for the full recipe.
2. **`/tmp/wip-exchange-env.sh`** — wraps any command with nix PHP 8.5 +
   PG17 client tools on `PATH`, `WIP_CLOUD_PATH`, `WIP_EXCHANGE_REQUIRED=1`,
   and the same proot socket bind. The whole `go test` invocation runs
   under it (the adapter also wraps individual `php`/`createdb`/`psql`
   calls through it when the tools are not already on `PATH` —
   `internal/adapters/cloud/adapter.go:109-122`).
3. **`composer install` already done** in the target checkout — the adapter
   refuses a `cloud_path` without `vendor/autoload.php`
   (`internal/adapters/cloud/adapter.go:230`). For the baseline that is
   `/home/beausimensen/Code/wip-cloud-baseline` (vendor/ present, gitignored).
4. **PHP ini overlay is automatic** — the adapter copies the discovered
   extension ini set into a run tempdir and adds
   `post_max_size`/`upload_max_filesize=64M`, `memory_limit=512M`
   (`adapter.go:146-190` `setupPHPIni`). No manual step.
5. For `internal/clientjourneys`: a `go` toolchain (builds
   `go build ./cmd/wip` from the client checkout into a temp dir — never
   into the checkout), `sqlite3` on `PATH` (read-only store inspection,
   `internal/clientjourneys/storeinspect.go:29`), and `timeout(1)` on
   `PATH` (watch bounding, `syncwatch_test.go:714`).

### 2.2 The canonical command

```sh
cd /home/beausimensen/Code/wip-server/contract/fixtures && \
WIP_CONFORMANCE_TARGET=cloud-baseline /tmp/wip-exchange-env.sh \
go test -count=1 -timeout=10m ./...
```

This is exactly what step-09 ran (evidence in §7). Notes:

- **Always `-count=1`** — caching off (§5.6).
- **Each case package is its own run**: `internal/cases/{smoke,
  authlifecycle,feedblob}` and `internal/clientjourneys` each have a
  `TestMain` calling `cases.Main`, which does adapter `Start` → per-case
  `Provision` → tests → `Stop`, and writes its own run dir. One
  invocation ⇒ one run dir **per package** (4 for `./...`). Packages
  without case tests (`internal/cases` unit tests, `internal/runner`,
  `internal/adapters`, `cmd/conformance`) run in-process with no target.
- Exit code is non-zero unless **every** package verdict is `PASS`
  (`cases.Main` → `exitCode`, `internal/cases/cases.go:151-161`). The
  feedblob package exits 1 on the known FAIL — expected (§4).

### 2.3 Target selection — descriptor + flag/env

`--target <name-or-path>` (suite flag) or `WIP_CONFORMANCE_TARGET=<name>`
(env fallback; flag wins). `<name>` resolves to
`contract/fixtures/targets/<name>.yaml`; anything containing `/`, `\`, or
a `.yaml`/`.yml` suffix is used as a path
(`internal/runner/target.go:74-101` `LoadTarget`). The descriptor schema is
`wip-conformance/target/v1`; unknown fields are rejected.

`targets/cloud-baseline.yaml` (committed, no secrets):

```yaml
schema: wip-conformance/target/v1
name: cloud-baseline
adapter: cloud                  # → internal/adapters/cloud via registry
harness: api                    # §1.5; only "api" exists today
allow_remote: false             # non-loopback origins need explicit opt-in
adapter_config:
  cloud_path: /home/beausimensen/Code/wip-cloud-baseline
  expect_revision: 478c6c6b180361a211568356f21ffda03e848dc7  # pin; "" disables
  pg_host: /var/run/postgresql  # unix-socket dir, peer auth as $USER
  pg_port: "5432"
  env_wrapper: /tmp/wip-exchange-env.sh   # omit inside an already-wrapped shell
```

`expect_revision` mismatch ⇒ `adapter.Start` fails **before** provisioning
and the run still writes `run.json`/`summary.json` with `result:"error"`
(§1.4, §6.3).

### 2.4 Running subsets

```sh
# One package
go test -count=1 ./internal/cases/feedblob/

# One Go test function (still a full disposable target + run dir)
go test -count=1 -run TestFeedblobExchangeSourceByteFidelity ./internal/cases/feedblob/

# Case-ID glob across packages (§5.6 --fixture)
go test -count=1 ./internal/cases/... -args --fixture 'feedblob.exchange.*'

# Thin CLI wrapper — same engine, forwards the flags (§5.6 step 5)
go run ./cmd/conformance --target cloud-baseline --fixture 'smoke.*'
```

Caveat (harness nit §5.3): `-run`/`--fixture` isolation means the
step-08 clientjourneys cases record **no** `client-revision` assert at
all — see §5.

### 2.5 Where evidence lands

`contract/evidence/runs/<UTC-ts>-<target>-<runid8>/` per package run
(`internal/cases/cases.go:204-225` `resolveRunDir`; `--evidence-dir`
overrides). Layout (§5.1):

```
run.json            # wip-conformance-evidence/v1 run manifest
summary.json        # wip-conformance-summary/v1 verdict + case rollup
cases/<case-id>.json# wip-conformance-case/v1 steps/asserts (incremental flush)
captures/           # bodies >64 KiB + all blob bodies (sha256+bytes always inline)
divergences.json    # wip-conformance-divergences/v1 records
adapter.log         # provisioning/lifecycle log (secret-scanned like everything)
```

Parallel recorders (`webFlow` in authlifecycle, `Harness` in
clientjourneys) write sibling `cases/<id>.<tag>.json` files into the same
run dir; `Recorder.Finish → mergeOrphanCaseFiles`
(`internal/runner/evidence.go:551`) folds them into `summary.json` /
`divergences.json` / the verdict — fixed mid-matter, see §5.9.

### 2.6 Verdict semantics (§6.1/§6.3, `evidence.go:602-633`)

Every assertion is **three-way**: `baseline` (pinned Cloud observation,
profile §11.1) vs `contract` (profile-legal envelope).

| Observed | Verdict |
|---|---|
| == baseline pin | `pass` |
| ∈ contract envelope, ≠ baseline | `divergence` — recorded in `divergences.json`, subtest stays green, run cannot reach `PASS` while `open`/`investigated` |
| ∉ contract / REQUIRED violation | `fail` — candidate non-conformance |
| transport/harness failure | `error` — **not** a contract verdict |

Run verdict (`summary.json.verdict`): **PASS** (all pass, or divergences
dispositioned `accepted-divergence`/`resolved-*` — the runner never sets
those); **DIVERGENT** (no fails, ≥1 open/investigated divergence);
**INCOMPLETE** (no fails/divergences, ≥1 `error` — environment breakage,
not non-conformance); **FAIL** (any case `fail` **or** `secrets_leak`).
Process exit is non-zero unless `PASS`.

`secrets_leak` (§5.4): after `Finish`, the recorder recursively scans the
run dir **including `captures/`** for the run's actual secret values
(passwords, issued tokens, cookie values) and `Bearer `/`XSRF-TOKEN=`
patterns; any hit ⇒ `secrets_leak: true` ⇒ verdict `FAIL` — the run is
invalid as evidence. All step-09 runs: `secrets_leak: false`,
`divergences.json` empty.

---

## 3. Retargeting to wip-server (what foundation must provide)

The suite is target-agnostic by construction: cases observe only the
profile §4 wire surface plus `ScenarioSpec`/`Manifest`; nothing in
`internal/cases` or `internal/clientjourneys` knows which server it is
talking to. Foundation adds a **new adapter**, not new cases.

### 3.1 Required deliverables

1. **`contract/fixtures/internal/adapters/wipserver/`** (package name is
   foundation's choice) implementing `runner.Adapter`
   (`internal/runner/adapter.go:18-37`):

   ```go
   type Adapter interface {
       Name() string
       Version() string
       Start(ctx, cfg runner.TargetConfig) (*runner.Target, error)
       Provision(ctx, t *runner.Target, s runner.ScenarioSpec) (*runner.Manifest, error)
       Mutate(ctx, t *runner.Target, m *runner.Manifest, op runner.Mutation) error
       Stop(ctx, t *runner.Target) error // idempotent
   }
   ```

   Optionally implement `runner.CapabilityReporter`
   (`Capabilities() []string`) — cases declare `Requires` and skip with
   reason when a capability is absent (`internal/cases/cases.go:374-395`).
   Cloud advertises `{"provision","mutate","feed_rows","blob_seeds"}`
   (`internal/adapters/cloud/adapter.go:56-58`); wip-server should
   advertise the same set or document gaps.

2. **Registration**: call `runner.RegisterAdapter(New())` from the
   package's `init()` (pattern: `internal/adapters/cloud/adapter.go:40`)
   and add a blank import in `internal/adapters/adapters.go` — that file's
   comment already reserves the slot ("The wip-server adapter registers
   here when wip-server-foundation lands").

3. **`contract/fixtures/targets/wip-server-<name>.yaml`** — same
   `wip-conformance/target/v1` schema, `adapter: <registered name>`,
   `harness: api`, `allow_remote: false`, and an `adapter_config` the new
   adapter decodes strictly (`json.Decoder.DisallowUnknownFields` pattern,
   `cloud/adapter.go:83-107`). Descriptor fields needed are the adapter's
   choice — expected: binary path / build dir, state dir policy, port
   strategy, `expect_revision`-equivalent pin.

4. **A `provision.php`-equivalent for the new provisioning model.** Cloud
   provisions via `internal/adapters/cloud/provision.php` — a PHP script
   that bootstraps the target app and writes Eloquent rows, self-guarded on
   `APP_ENV=testing` + `wip_conformance_*` DB prefix
   (`provision.php:44-52`). The wip-server adapter maps the same
   `ScenarioSpec` onto its own admin surface. Per the forward spec
   (setup-and-evidence §3.2) and the matter brief, that surface is the
   accepted command set — `wip-server init`, `serve`, `account create`,
   `account reset-password`, `organization …`, `repo …`, and the
   owner-private admin Unix socket — **never** the public `/api/*` under
   test (§2.2 boundary: adapters never interpret API results).

### 3.2 Lifecycle obligations (fixed by §3.2/§2.1, internals are foundation's)

- `Start` = fresh disposable target: `init` + `serve` in a **new temp
  state dir** on an ephemeral loopback port (`127.0.0.1:0`-style; the
  profile's disposable loopback HTTP is explicit — no TLS/cert paths in
  fixtures). Must refuse non-disposable state and honor
  `allow_remote: false`.
- `Provision` = one case-scoped scenario → `Manifest` of **server-assigned
  IDs only** (`runner.Manifest`, `adapter.go:204-249`). Account create is
  born-verified with atomic personal org (profile §2 REQUIRED); shared-org
  memberships and `ViaAPI` repos follow the same semantics as Cloud's.
- `Mutate` = the five fixed `MutationKind`s (`adapter.go:259-274`):
  `revoke_membership`, `restore_membership`, `revoke_origin`,
  `restore_origin`, `reset_password`. The set is the ceiling — extend by
  review only. Map to admin-socket/CLI operations; resolve role-refs
  through the `Manifest` exactly as `cloud/adapter.go:481`
  `resolveMutation` does.
- `Revision` capture (§1.4): wip-server reports binary version/build info
  + source commit (`Revision.VCSRevision`, `VCSDirty`, `RevisionMatch`,
  `Runtime`, `Extras` — `adapter.go:96-102`); an `expect_revision`-style
  pin should fail `Start` on mismatch.
- `Stop` = terminate + remove temp state; idempotent; never touches state
  it did not create.
- `FeedRows`/`BlobSeeds` (§2.4): if supported, seeds write server-side
  state directly (marked `origin:"adapter"`); the five `SeedVariant`s are
  `valid | missing_object | wrong_bytes | oversized | short`
  (`adapter.go:167-198`). Cases that need them declare `Requires`.

### 3.3 Selection mechanics

`WIP_CONFORMANCE_TARGET=wip-server-<name>` (or `--target`) →
`targets/wip-server-<name>.yaml` → `adapter:` field →
`runner.AdapterFor(name)` registry lookup (`registry.go:18-24`) → the new
adapter's `Start`. **No case file changes** are expected; if a capability
gap appears, the case records a skip with reason — never a silent pass
(§2.3).

### 3.4 What foundation should expect on first runs

- `smoke.api-me`, `authlifecycle.*`, `feedblob.*`, `clientjourneys.*` all
  run unchanged against wip-server once the adapter exists.
- `feedblob.exchange.source-byte-fidelity` **must PASS** on a conforming
  server (§4) — it FAILs on Cloud today.
- `clientjourneys` builds the pinned wip client (`169fbbf3…`, override via
  `WIP_CLIENT_REPO`/`WIP_CLIENT_REVISION`, `harness.go:256-270`) and needs
  `sqlite3`+`timeout` on PATH; it works against any loopback target.

---

## 4. Historical Cloud-baseline divergence — **BLOCKING when unpatched**

The following diagnosis and failure apply to the unmodified pinned baseline.
The December 3 local correction passes this case; see the status update above.
No deployed-server resolution or historical-verdict rewrite is implied.

### `feedblob.exchange.source-byte-fidelity` — contract-REQUIRED violation in the Cloud baseline

**Contract basis (REQUIRED, not baseline-pinned):**

- `profile §6.7` / `§7.2` — `changes[].source` is an opaque JSON-encoded
  string that MUST round-trip **byte-identically** through store → feed →
  client; "single most important representation invariant."
- `profile §5.2` — a retry with the same `(installation_id, group_id)`
  identity but **byte-different** payload MUST be an explicit conflict
  (409/422 class), never a silent dedupe.
- Case `ProfileRef`: `profile §4 J9–J10; §5.2; §6.7; §7.2`
  (`internal/cases/feedblob/exchange_test.go:97-101`).

**Observed** (identical in step-06 run `20261202T083713Z-cloud-baseline-7147908f`
and step-09 reproduction run `20261202T121915Z-cloud-baseline-11f0d82a`;
case file `cases/feedblob.exchange.source-byte-fidelity.json`, 3 failed
assertions — all other asserts in the case pass, including the canonical
control and the 4-group feed count):

| Step | Exchange | Expected | Observed | Verdict |
|---|---|---|---|---|
| 13 | `POST …/changes` — same `(installation_id, group_id)` as an accepted source, payload differing **only** by a trailing `\n` inside the `source` string | contract `status_in [409,422]` (§5.2) | `200` — idempotent replay | **fail** |
| 14 | `GET …/changes?after=0` — feed `source` for the trailing-`\n` variant | 634 bytes, submitted sha256 | 633 bytes — edge whitespace stripped | **fail** |
| 14 | same, for the leading-space variant | 634 bytes, submitted sha256 | 633 bytes — edge whitespace stripped | **fail** |

(Step-09 run observed values: step 13 status `200` vs contract `[409,422]`;
step 14 `bytes 634→633`, sha256 `b92f6a75…→5ee02a5f…` and
`72d83fe6…→857c5249…`.)

**Root cause (re-verified at `478c6c6` for this handoff):** Laravel's
`TrimStrings` middleware. `bootstrap/app.php` `withMiddleware` registers
only `statefulApi()` + `redirectGuestsTo` — no `global` override, no
`TrimStrings::except('source')`/`skipWhen`. The framework default global
stack includes `Illuminate\Foundation\Http\Middleware\TrimStrings::class`
at
`wip-cloud-baseline/vendor/laravel/framework/src/Illuminate/Foundation/Configuration/Middleware.php:523`
(within `getGlobalMiddleware()`, :513-524). The middleware recursively
`trim()`s every string in decoded request input — including the opaque,
already-JSON-encoded `source` — **before** validation/the controller.
Two consequences, both observed:

1. Edge-whitespace `source` bytes are silently normalized at ingest ⇒
   stored/served `source` ≠ submitted bytes (§6.7/§7.2 violation).
2. The §5.2 conflict comparison runs on the *trimmed* value ⇒ a
   whitespace-only-different retry compares equal and dedupes as `200`
   instead of the required `409`/`422` — a conflicting retry can be
   laundered into an "exact" replay by padding whitespace (§5.2 violation).

Full write-up: `contract/conformance/cloud-baseline-reconciliation.md` §3.

**Why it blocks phase exit:** per the step-06 acceptance and §6.3, a
material unresolved divergence-equivalent (`fail` verdict) **blocks the
contract-phase exit** until either (a) the baseline is corrected — a
wip-cloud change exempting `source` from `TrimStrings` or otherwise
preserving request bytes, which per the matter brief requires review
("Intentional future contract changes require review, not blind Cloud
copying" / silent edits) — or (b) the divergence is explicitly
dispositioned `accepted-divergence`/`resolved-*` in `divergences.json`
with a profile citation, baseline citation, and named investigator (§6.2;
the runner never sets this). The Cloud baseline run verdict is therefore
**FAIL** by design — the suite did its job.

**What "resolved" looks like for wip-server:** the server MUST NOT
replicate this normalization — preserve `source` bytes exactly as
submitted (no trim/re-encode/reorder/unicode-normalization anywhere in
the ingest path), and MUST compare the §5.2 conflict identity on the raw
submitted bytes so a whitespace-only-different retry conflicts. On a
conforming server this case **FAILs the Cloud baseline but PASSes
wip-server** — it is the sharpest single contract probe in the suite.
Carry this into implementation requirements and into any wip-cloud
baseline-amendment proposal.

---

## 5. Known harness nits to fix before/with wip-server reuse

Consolidated verifier findings (steps 07/08 verification passes + this
step's re-check). None affect the step-09 verdicts; all are harness-quality
items foundation should fix **with** the wip-server adapter work — they do
not change what the contract requires, only how strictly the harness
asserts it. Line numbers verified against the current tree.

### 5.1 `wantExact` → correct-envelope reclassification

`Harness.wantExact` (`internal/clientjourneys/harness.go:204-206`) calls
`wantStatus` with `cases.ExactStatus(code)` as the **contract** envelope —
so any non-baseline status is a hard `fail`, where the profile often only
requires a class/set (the client itself branches on classes; journey map
"Hard rules" column). These sites pin baseline-exact codes that the
contract allows wider:

- **`syncwatch_test.go` wire sites** — `h.wantExact` at :93 (pairedClient
  helper `/api/me`), :295, :305, :320, :392, :395, :417, :506, :606, :612,
  :620, :642, :650, :782 (14 sites; plus :301 `h.wantStatus` already uses
  `StatusIn(200,201)`). Verifier step-08 counted 13 wire sites needing
  reclassification. Priority: the revocation-denial asserts deserve a
  **{403,404} contract envelope** (denial-as-not-found vs forbidden is a
  server choice, profile §9/§11.6) — wire :612 (member→404) and :642
  (origin→403), Session-side :600/:634; the rest should use any-2xx/2xx
  where the client accepts any 2xx.
- **Session-side exact pins in `syncwatch_test.go`** — `s.WantStatusExact`
  at :518 and :729 (`POST /changes` uploads — contract is any-2xx "any 2xx
  = committed"), :600 (revoked-member feed read → {403,404}), :634
  (revoked-origin `POST /origins` → {403,404}). (Verifier reported 3;
  grep shows 4 sites — all four pin baseline-exact where the contract
  envelope is wider.)
- **`clientjourneys_test.go`** — 14 `h.wantExact` sites: :126, :130, :134,
  :138, :142 (J1 csrf/login/confirm/tokens/me — client accepts any 2xx on
  most), :274, :278, :282, :295, :299 (pair/run J8/J9 — any-2xx per
  journey rows 8–10), :332 (J6 `DELETE /api/token` — any-2xx/204-tolerant),
  :478, :526, :527 (J12 repo create + creation_key replay — 201 create /
  200 replay both contract-legal). Verifier step-07 listed the J1/J6/J8/
  J9/J12 areas.

Reclassification means calling `h.wantStatus`/`s.ExpectStatus` with the
profile-legal `StatusMatcher` (`StatusClass("2xx")`, `StatusIn(403,404)`,
…) instead of `ExactStatus(baseline)` — baseline pin stays, contract
envelope widens, and a conforming-but-different server yields `divergence`
evidence instead of a false `fail`.

### 5.2 Watch canceled-cycle exclusion is cycle-level, not reason-level

`syncwatch_test.go:756-758`: `if !rec.Canceled { failedRepos += rec.Failed }`
excludes **all** repo failures in any cycle marked `canceled` — but the
justification (comment :751-755) only covers the in-flight attempt that
SIGTERM interrupted (context error). A genuine contract-reason failure in
the same cycle would be masked. Fix: filter by the repo outcome's `reason`
(context/canceled), not the cycle flag.

### 5.3 Step-08 cases lack `clientRevisionAssert` under `-run` isolation

`clientRevisionAssert` (`harness.go:323-328`) is called only in the two
step-07 cases (`clientjourneys_test.go:233`, `:432`). The four step-08
cases in `syncwatch_test.go` (`TestClientSyncTwoClientConvergence` :233,
`TestClientSyncAsymmetricHistory` :470, `TestClientSyncDeniedAccess` :557,
`TestClientSyncWatchLiveFeed` :679) never assert the built client's
revision — so a `-run`-isolated sync-case run records no client-revision
evidence at all.

### 5.4 Deferred-logout assert absent

The unchanged client's login flow defers `POST /logout` session cleanup
(`wip/internal/verbs/sync/auth.go:245` — `defer c.request("POST",
"/logout")`, errors ignored). Journeys count `/logout` in
`authFlowPaths` (`clientjourneys_test.go:91`) for retained-identity checks
but never attach a status assert to it (same "recorded, never asserted"
posture as `Session.Login`, `session.go:368-370`). If the deferred logout
ever fails server-side it is invisible to the suite.

### 5.5 Conditional status asserts can silently skip

The `if len(calls) == 1 { h.wantExact(...) }` guard pattern means a
missing **or duplicated** wire call produces no status assert at all:
`clientjourneys_test.go:125,129,133,137,141` (J1 steps), `:273,277,281,
294,298` (pair/run), `:331` (`DELETE /api/token` — **no** companion count
assert), `:349` (`clientToken != ""` guard on the dead-token check),
`:446`; `syncwatch_test.go:92,294,391,424,605,619,649`. Some sites have a
separate count assert nearby (:609, :503) but several do not — a server
that never receives the expected call, or receives it twice, escapes
status scrutiny. Fix direction: assert the count, then assert statuses
unconditionally over the slice.

### 5.6 `h.finish` ignores `t.Failed` for `.client.json` cosmetics

`Harness.finish` (`harness.go:98-103`) seals the parallel case record with
`h.cr.SetResult(h.worst, nil)` — the tracked assert verdicts only. It does
**not** fold `t.Failed()` the way `cases.Run`'s deferred finalize does
(`cr.FinalResult(t.Failed())`, `cases.go:424-426`). A `t.Fatalf` path that
recorded no fail assert (e.g. `RepoPath` errors, `wantExit`'s harness
`Fatalf`) leaves `.client.json` saying `pass` while the Go subtest failed —
the merged summary can then disagree with `go test`'s own result.

### 5.7 `assertInboxIdentical` doesn't compare the `applied` column

`syncwatch_test.go:176-193` compares `Sequence` + `Envelope` between two
clients' `exchange_inbox` rows but not `Applied` — even though
`inboxRow.Applied` is selected (`storeinspect.go:61,67`) and
`assertInboxMatchesFeed` does check `Applied == 1` (:159). A divergence in
application state between converged clients would pass unnoticed.

### 5.8 Denied-access case lacks a zero-partial-materialization assert

`TestClientSyncDeniedAccess` (`syncwatch_test.go:557-654`) proves denied
syncs exit non-zero and origins POSTs get 403/404 — but never inspects the
denied client's store afterward. There is no assert that the revoked
member's `exchange_inbox`/blob sidecar/`exchange_exports` gained **zero**
rows during the denied window (the "denied access must not partially
materialize" control). `c.inbox(t)`, `c.blobDir(t)`, `c.exportGroups(t)`
(`storeinspect.go`) are the inspection surface.

### 5.9 Fixed mid-matter (recorded for completeness)

`Recorder.mergeOrphanCaseFiles` (`internal/runner/evidence.go:551-600`)
now folds parallel-recorder case files (`webFlow` `.web`/`.web-b`,
clientjourneys `.client`) into `summary.json`/`divergences.json`/the §6.3
verdict — previously their results and divergence verdicts were invisible
to the rollup (visible in step-06: authlifecycle run dir had 12 case files
but `summary.cases` = 9; step-09 correctly reports 12).

---

## 6. Fixture/profile inputs foundation can reuse as-is

Everything in `contract/fixtures/` except the adapter registry slot is
target-neutral and reusable unchanged:

- **Scenario/manifest model** — `runner.ScenarioSpec`/`Manifest`
  (`internal/runner/adapter.go:111-249`): accounts (role-ref, runner-derived
  unique `@example.test` emails + `conf-<run>-<case>-<rand>` passwords,
  memory-only), orgs (`personal`|`shared` + member role bindings), repos
  (`ViaAPI` bookkeeping flag — adapter MUST NOT create those), `FeedRows`
  per-repo counts, `BlobSeeds` with the five corruption variants. Manifest
  returns server-assigned IDs keyed by role-ref; `origin` marks
  `adapter`-seeded vs `api`-created state.
- **Mutation vocabulary** — the five `MutationKind`s + `Mutation`/
  `MutationPayload` shapes (`adapter.go:255-316`); `Mutation.MarshalJSON`
  strips passwords so commands never serialize secrets.
- **Cloud provisioner as reference implementation** —
  `internal/adapters/cloud/provision.php` (~460 lines): `provision` mode
  covers accounts (`CreateNewUser` + `markEmailAsVerified` → atomic
  personal org), orgs (personal bind / shared + pivot roles), repos,
  `feed_rows` direct `repo_changes` seeding, `blob_seeds` (row + storage
  object, bypassing PUT verification on purpose); `mutate` mode covers all
  five kinds incl. last-owner protection. Self-guards `APP_ENV=testing` +
  `wip_conformance_*`. The wip-server adapter needs the semantic
  equivalent, not this file.
- **Versioned data** — `data/v1/` + `index.json` (`wip-fixture-data/v1`
  schema: path/sha256/media_type/profile_ref/generator). Loader
  (`internal/cases/data.go`) returns **raw `[]byte`** — no trim/re-encode —
  sha256-verified at load; `gen:` generators `zero-filled:N`,
  `sha256-chain:N`, `random:SEED:N` for large deterministic payloads.
  Current set: `source/minimal.src.json`, `source/minimal-uniq.src.json`
  (placeholder-substituted via `Session.SourceDocument`),
  `source/invalid-structural.src.json`.
- **Session API** (`internal/cases/session.go`): `Login` (full J1 chain —
  csrf-cookie → login → confirm-password → tokens → /api/me → best-effort
  logout, bearer registered as secret), `Pair` (J8 GET repo + POST
  origins, records installation_id), `UploadChanges`/`DownloadChanges`
  (feed envelopes + pages), `Mutate`, `RepoPath`/`OrgPath`/`Account`/
  `Password` accessors, `Data`/`Gen`/`SourceDocument`.
- **Assertion vocabulary** (`internal/cases/assert.go`): three-way
  `WantStatusExact`/`WantStatusIn`/`WantStatusClass`/`ExpectStatus`
  (baseline pin + contract `StatusMatcher`), semantic `Assert` /
  `AssertContract` (pass/divergence/fail), `AssertFeedContiguous` +
  `AssertSourceBytesEqual`/`OnStep` (byte-exact `source`, §6.7), plus the
  clientjourneys `Harness` mirror (`harness.go:136-206`) for subprocess
  wire evidence.
- **Evidence schemas** (all under `internal/runner/evidence.go`):
  `wip-conformance-evidence/v1` (run.json), `wip-conformance-case/v1`
  (cases/*.json), `wip-conformance-divergences/v1`,
  `wip-conformance-summary/v1`, `wip-conformance-redaction/v1`
  (secrets policy), `wip-conformance/target/v1` (descriptors),
  `wip-fixture-data/v1` (data index).
- **Case suite shape** — `cases.Spec{ID, Category, ProfileRef (required),
  Scenario, Run, Requires, SkipReason}` + `cases.Main` TestMain pattern +
  named scenario presets (`SingleAccount`, `SharedOrgPair`,
  `ScenarioProvider`); 35 passing case records across smoke (1),
  authlifecycle (12 incl. web-flow), feedblob (10/11), clientjourneys (12
  incl. `.client` legs) as of the step-09 run.
- **Inventory/profile docs** — `contract/profile/public-profile.md` +
  `contract/inventory/*` are the normative expectation source; every case
  cites `ProfileRef`.

---

## 7. Evidence index

All evidence is local under `contract/evidence/runs/` (uncommitted with the
rest of `contract/`). Verdicts from each dir's `summary.json`;
`secrets_leak: false` and empty `divergences.json` in every run listed.

### 7.1 Step-09 clean reproduction run (this step — authoritative)

Command: `cd contract/fixtures && WIP_CONFORMANCE_TARGET=cloud-baseline
/tmp/wip-exchange-env.sh go test -count=1 -timeout=10m ./...`
(2026-12-02T12:19:15Z; all four `run.json` report
`vcs_revision=478c6c6b180361a211568356f21ffda03e848dc7`,
`revision_match=true`, `vcs_dirty=null`, `allow_remote=false`).

| Package | Run dir | Verdict | Cases |
|---|---|---|---|
| `internal/cases/smoke` | `20261202T121915Z-cloud-baseline-be6e991a` | **PASS** | `smoke.api-me` pass |
| `internal/cases/authlifecycle` | `20261202T121915Z-cloud-baseline-e8974c00` | **PASS** | 12 records pass (9 spec + 3 web-flow merged) |
| `internal/cases/feedblob` | `20261202T121915Z-cloud-baseline-11f0d82a` | **FAIL** | 10 pass, 1 fail — solely `feedblob.exchange.source-byte-fidelity` (§4) |
| `internal/clientjourneys` | `20261202T121915Z-cloud-baseline-62779058` | **PASS** | 12 records pass (6 API-leg + 6 `.client`-leg) |
| `internal/cases`, `internal/runner` (unit), `cmd/conformance`, `internal/adapters{,/cloud}` | — | PASS / no test files | n/a — no target |

`go test ./...` overall exit: **FAIL** (feedblob package's `cases.Main`
exit 1) — the expected, sole-divergence outcome. Post-run hygiene verified:
no `wip_conformance_*` databases, no `php -S` processes, no
`/tmp/wip-conformance-cloud-*` tempdirs remain.

### 7.2 Prior canonical runs

| Step | Run dir(s) | Verdict | Notes |
|---|---|---|---|
| step-06 baseline (authoritative then) | `20261202T083713Z-cloud-baseline-0b3af892` (smoke **PASS**), `…-63aa0336` (authlifecycle **PASS**, 9 in summary — pre-mergeOrphan fix), `…-7147908f` (feedblob **FAIL**, same single case) | mixed | Cited throughout `cloud-baseline-reconciliation.md`; identical failure signature to step-09 |
| step-06 anomaly | `20261202T080652Z-cloud-baseline-30c0ad7f` | INCOMPLETE | `start_error` — transient `Laravel\Pao\filter_var()` env issue; leaked DB/tempdir cleaned during step-06 (§7 of reconciliation doc) |
| step-04/05 development | `20261202T071456Z`–`083256Z-*` (13 dirs) | mixed PASS/FAIL/INCOMPLETE | Case-build iterations; superseded by step-06 runs |
| post-step-06 spot checks | `20261202T085311Z-cloud-baseline-58e8e0a4` (authlifecycle PASS), `20261202T090832Z-cloud-baseline-fa743edb` (smoke PASS) | PASS | |
| step-07 client journeys (dev) | `20261202T102116Z`–`103009Z-*` (5 dirs) | mixed | pair-run + lost-response iterations; latest PASS `…-66214b7b` (4 records) |
| step-08 sync/watch journeys (dev) | `20261202T114028Z`–`114625Z-*` (6 dirs) | mixed | Full 6-case clientjourneys suite iterations; latest PASS `20261202T114625Z-cloud-baseline-eee222cd` (12 records), also `…-114136Z-…-67d4917e` PASS; FAILs `…-114028Z`, `…-114423Z` were dev iterations |

Step-09 reproduces the step-06 baseline **exactly**: same revisions, same
single FAIL case, same empty divergences — confirming the baseline is
stable and the harness is reproducible from the pinned inputs.

---

## 8. Matter state

### 8.1 Revisions (all verified 2026-12-02 for this handoff)

| Component | Revision | State |
|---|---|---|
| wip client (journey/expectation basis) | `169fbbf3aeb4e16830591050b8007fc1403b6bc3` (`main`) | `/home/beausimensen/Code/wip`; `clientjourneys` builds `./cmd/wip` from it (`WIP_CLIENT_REPO`/`WIP_CLIENT_REVISION` overrides exist) |
| Cloud baseline (target under test) | `478c6c6b180361a211568356f21ffda03e848dc7` | `/home/beausimensen/Code/wip-cloud-baseline`, detached HEAD == `origin/main` @ that commit, clean except gitignored `vendor/`; pinned via `expect_revision` in `targets/cloud-baseline.yaml` |
| wip-cloud working checkout | `48e8321fa4b8c1c908f8989fecaf236b207ff255` (`preview`) | `/home/beausimensen/Code/wip-cloud` — **not** the baseline; the matter finding on preview/main divergence stands (`478c6c6` is not an ancestor of `preview`). `WIP_CLOUD_PATH` in `/tmp/wip-exchange-env.sh` defaults here, but the descriptor's `adapter_config.cloud_path` overrides it — do not confuse the two |
| wip-server repo | HEAD `c8c7f4001436986b9dcbfeb928928b283895a644` + **uncommitted** `contract/` tree + `start.md` | `run.json suite.git_revision` reports only the HEAD; the fixtures content is not yet committed — committing `contract/` is a foundation-matter-or-later hygiene decision |
| Harness | `fixture_set_version 0.1.0-skeleton` (bump on assertion-semantics changes, §4.5) | recorded in every `run.json` |
| Runtime (all step-09 runs) | PHP 8.5.12 (nix), PostgreSQL 17.12 (nix, proot socket), `composer.lock` sha256 `0b4147d2…774fc`, `PHP_CLI_SERVER_WORKERS=4` (OQ-1), adapter `cloud-adapter/0.1.0` | from `run.json` |

### 8.2 Verified vs assumed

**Verified this step (commands actually run):** the full-suite
reproduction (§7.1 verdicts, run dirs, `revision_match`, `secrets_leak`,
empty divergences); the TrimStrings root cause re-read at `478c6c6`
(`bootstrap/app.php` + vendor `Middleware.php:523`); post-run cleanup
(no DBs/processes/tempdirs); all file:line references in §5 spot-checked
against the current tree; wip/wip-cloud/wip-server revisions via
`git rev-parse`.

**Assumed / carried forward (not re-verified this step):** prior-step
detailed findings inside `cloud-baseline-reconciliation.md` §4–§7 (its own
evidence stands on the cited step-06 runs); the step-07/08 verifier nit
counts where noted (§5.1 "13 wire sites"/"3 Session-side" vs the grep
counts I document — treat the file:line lists as authoritative); wip
desktop/`wip plumbing` matter state (`.wip/generated/` snapshots are
stale by design — refresh before relying on them).

### 8.3 Out of scope (per matter brief — do not let foundation assume otherwise)

Accepted v1 exclusions: billing/subscriptions/payments or any commercial
Cloud dependency; browser/public administration API; public
signup/invitations/reset delivery or mandatory SMTP; Amp OIDC/delegation/
Orb bootstrap, LDAP or other external identity; SSE/server watcher/daemon
authority or replacement sync engine; S3/R2, second blob backend,
cross-repo dedup, compression or chunking; distributed
replication/HA/network-filesystem/multi-writer qualification; ACME/live
cert reload; online backup automation, automatic blob GC, SLA/capacity
promises; Cloud server-state migration or automatic retained-binding
retargeting; alternative-client semantics, live-store forking, server
ownership election. Linux/macOS amd64/arm64 are v1 qualification targets;
Windows server deferred. **Publication requires separate authorization** —
this handoff is local documentation only.

### 8.4 Handoff summary for foundation

1. Reuse `contract/fixtures` as-is; add `internal/adapters/wipserver` +
   `targets/wip-server-*.yaml` (§3). No case changes expected.
2. The contract is `contract/profile/public-profile.md`; expectations are
   already encoded as three-way assertions — a conforming wip-server
   should reach **PASS** on every package.
3. `feedblob.exchange.source-byte-fidelity` is the known Cloud-baseline
   defect (§4): wip-server must preserve `source` bytes exactly and
   conflict-compare on raw bytes; expect this case to PASS only on a
   correct implementation.
4. Fix/track the harness nits in §5 alongside the adapter work —
   especially the `wantExact` envelope reclassification before trusting a
   wip-server `FAIL`/`DIVERGENT` verdict at face value.
5. Baseline evidence is reproducible: §7.1 command + §7 index; keep
   `contract/evidence/runs/` with the repo (commit decision pending).
