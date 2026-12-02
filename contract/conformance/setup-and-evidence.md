# Conformance setup and evidence format — design (step-03)

Design for the shared black-box API fixture suite that step-04 (auth /
discovery / lifecycle fixtures) and step-05 (exchange / blob fixtures) will
implement, and that step-06 will run against disposable Cloud and later
against wip-server.

Evidence base (this document adds no new wire claims):

- `profile §x` → `contract/profile/public-profile.md` (normative R/B/I/E
  classes; §11 orchestrator decisions).
- `client §n` → `contract/inventory/wip-client-journeys.md` (wip @
  `169fbbf3aeb4e16830591050b8007fc1403b6bc3`).
- `server §n` → `contract/inventory/wip-cloud-contracts.md` (wip-cloud @
  `478c6c6b180361a211568356f21ffda03e848dc7`).
- `README row n` → `contract/inventory/README.md` journey↔contract map.
- `server §11` → Cloud test coverage map: existing Laravel feature tests
  are **prior art for fixture ideas only — they are not the suite**.
- `plan` → accepted plan snapshots in `.wip/generated/wip-server-contract/
  {brief,workplan}.md` (read-only).

Step acceptance satisfied (verbatim, `plan` step-03):

> "Adapters only provision accounts, memberships and test state; shared
> assertions observe raw API results. No production server requires the
> other. Returned random IDs are captured, incidental timestamps/key order
> are not compared as guarantees, exact source strings/bytes are retained
> and secrets are excluded."

---

## 1. Suite ownership, layout, and targeting

### 1.1 Ownership and repository layout

The suite is **owned by wip-server** and lives in this repository:

```
contract/
  conformance/setup-and-evidence.md   ← this document
  fixtures/                           ← the suite; own Go module (§4.1)
    go.mod                             module github.com/procrastivity/wip-server/contract/fixtures
    cmd/conformance/                   optional thin CLI wrapper (§5.6)
    internal/runner/                   target config, instrumented HTTP client, evidence recorder
    internal/adapters/cloud/           Go adapter + provision.php (our copy)
    internal/adapters/wipserver/       added later by foundation matter; interface fixed in §2
    internal/cases/{auth,lifecycle,exchange,blobs}/   step-04 / step-05
    data/v1/                           versioned raw payloads + index manifest (§4.4)
    targets/*.yaml                     example target descriptors (§1.2)
  evidence/runs/<run-id>/              per-run evidence (§5.1)
```

`contract/fixtures/` is a **nested Go module** (`go 1.23`; host has Go
1.26.4). Rationale: the suite must run before and independently of the
wip-server implementation existing; a nested module avoids presuming the
future server module's layout.

### 1.2 Target selection — DECIDED: YAML descriptor + `--target` flag

A run selects its target with **one configuration file**: a YAML "target
descriptor" resolved by `--target <name-or-path>`, falling back to
`WIP_CONFORMANCE_TARGET`. `<name>` resolves to
`contract/fixtures/targets/<name>.yaml`; a path is used verbatim.

```yaml
# contract/fixtures/targets/cloud-baseline.yaml  (committed example; no secrets)
schema: wip-conformance/target/v1
name: cloud-baseline
adapter: cloud                      # selects internal/adapters/cloud
harness: api                        # §1.5; stage-3 adds "client"
adapter_config:
  cloud_path: /home/beausimensen/Code/wip-cloud-baseline
  expect_revision: 478c6c6b180361a211568356f21ffda03e848dc7   # optional pin
  pg_host: /var/run/postgresql     # unix-socket dir (proot-bound, §3.1)
  pg_port: "5432"
  env_wrapper: /tmp/wip-exchange-env.sh   # optional PATH/env wrapper
```

**Why a config file (chosen):** a target is *structured* provisioning
topology (checkout path, DB socket, wrapper, revision pin), not flat
key/value; committed descriptors document how to run the suite (the `plan`
requires documented, reproducible runs). Secrets are excluded **by construction** — the
descriptor never carries credentials (§1.3); the flag/env var only selects
a file. Rejected: env-vars-only (error-prone, not committable
documentation) and CLI-flags-only (nested params would sprawl; flags remain
only as the file selector). The schema is versioned
(`wip-conformance/target/v1`); unknown fields are rejected so typos cannot
silently disable safety rails.

### 1.3 Credentials — never hardcoded, never committed

- **Passwords are derived per run** (`conf-<run-id>-<case-id>-<rand>`),
  passed to the adapter inside the provisioning request, held in runner
  memory only, excluded from evidence (§5.4). They authenticate the J1
  login journey.
- **Bearer tokens are never supplied by adapters.** Every token is obtained
  by executing the profile's login sequence (`GET /sanctum/csrf-cookie` →
  `POST /login` → `POST /user/confirm-password` → `POST /tokens` →
  `GET /api/me`; `profile §4` J1–J5, `client §1`) over the public API under
  test. Rationale: it exercises the contract on every case rather than
  assuming J1–J5 work; it keeps the adapter surface minimal and identical
  across targets (Cloud's `createToken()` shortcut, `server §2.7`, has no
  wip-server equivalent and the plan does not promise one — `profile §10`);
  cost is ~5 requests per principal per case.
- Session state (cookies, `XSRF-TOKEN`) lives in the instrumented client's
  jar per case; values are never persisted (§5.4).

### 1.4 Tested-revision capture

`run.json` (§5.2) records, per §1.2 `expect_revision`:

| Field | Cloud adapter | wip-server adapter (forward spec) |
|---|---|---|
| `vcs_revision` / `vcs_dirty` | `git -C <cloud_path> rev-parse HEAD` + `status --porcelain` (runtime writes are all gitignored — verified at `478c6c6`) | source commit / build VCS stamp |
| `revision_match` | `false` (adapter fails before provisioning) if pin set and HEAD differs | same |
| dependency/runtime | `composer.lock` sha256, `php -v`, PG `server_version` | `wip-server --version`, Go runtime |

### 1.5 Harness dimension (stage-3 seam)

`harness:` selects the observation layer: `api` (default — raw HTTP cases)
or later `client` (unchanged-built-client harness, `plan` stage 3). The
§2 adapter contract is harness-agnostic: a client target reuses the same
`Provision`/`Manifest`/`Target`/`Revision` surface and adds a `client:`
descriptor section (binary path, store dirs, wip revision) consumed only by
the client driver. This step fixes the seam; the client harness itself is
not designed here.

---

## 2. Adapter contract

### 2.1 Interface

```go
// contract/fixtures/internal/runner/adapter.go

type Adapter interface {
    Name() string                                  // "cloud", "wip-server"
    Version() string                               // adapter impl version → evidence
    Start(ctx context.Context, cfg TargetConfig) (*Target, error)
    Provision(ctx context.Context, t *Target, s ScenarioSpec) (*Manifest, error)
    Mutate(ctx context.Context, t *Target, m *Manifest, op Mutation) error // §2.5
    Stop(ctx context.Context, t *Target) error     // idempotent
}

// Target: {Name, Origin (loopback URL), Adapter, Revision (§1.4), RunID,
//          adapter-private handles: process, db name, temp dirs}
// Revision: {VCSRevision, VCSDirty []string, RevisionMatch bool,
//            Runtime map[string]string, Extras map[string]string}

type ScenarioSpec struct {
    CaseID    string
    Accounts  []AccountSpec              // {Role, Email}; passwords supplied by runner
    Orgs      []OrgSpec                  // {Kind personal|shared, Members []role}
    Repos     []RepoSpec                 // {Org role-ref, Slug}
    FeedRows  int                        // optional adapter-seeded exchange rows (§7)
    BlobSeeds []BlobSeed                 // optional adapter-seeded blobs (§2.4)
}

// RepoSpec.ViaAPI (if present) is bookkeeping ONLY — it declares that the
// CASE will create this repo through the API under test. The adapter MUST
// NOT create it; no manifest ID exists until the case captures the
// server-minted one (§5.2). Declaring it lets evidence distinguish
// "adapter-seeded" from "API-created under test" state.

// Manifest: role → {UserID, Email, PersonalOrgID, Orgs, Repos map[string]string}
// — server-assigned IDs only; passwords held in a parallel in-memory
// structure the recorder never serializes (§5.4).
```

`Start` brings up a fresh disposable target; `Provision` creates one
case-scoped scenario; `Mutate` (§2.5) applies admin-layer test-state
changes mid-case; `Stop` tears down everything `Start` created.
Implementations MUST refuse non-disposable state (production URLs,
non-loopback origins without explicit opt-in, pre-existing databases they
did not create).

### 2.2 The provisioning boundary — the acceptance criterion, made mechanical

Adapters MUST provision **only** through host-local administration:

| Target | Permitted channel | Forbidden |
|---|---|---|
| Cloud | PHP provisioning script bootstrapping the app (Eloquent/actions — `exchange-fixture.php` pattern, `server §11` prior art); `php artisan migrate`; direct DB only inside the disposable DB the adapter created | Any call to the public `/api/*`/web routes under test; writes outside disposable DB/temp dirs |
| wip-server | `wip-server account create` / `organization …` / `repo …` and/or the owner-private admin socket (`plan`); fresh `init` in a temp state dir (`plan`: "never initialize over existing state") | Same |

Rules:

1. **Adapters never interpret API results** — `Provision` returns raw
   identifiers it created; it does not call, wrap, normalize, or assert on
   `/api/*`. All behavioral observation is the shared assertion layer on
   raw HTTP (§4.2, §5.3).
2. **Adapters are independent** — they share only this Go interface and the
   fixture data. Neither requires the other's repo, DB, or process; "no
   production server requires the other" (`plan`).
3. **Provisioning ≠ testing** — adapter-seeded state (e.g. `FeedRows` for a
   pagination case) is marked `origin: "adapter"` in the manifest/evidence
   so it is distinguishable from history the cases uploaded themselves
   (`profile §6.5` makes both legitimate feed content).
4. **Disposability is enforced inside the adapter**: the Cloud provisioner
   self-guards on `APP_ENV=testing` + a `wip_conformance_*` DB-name prefix —
   the `exchange-fixture.php:18-20` pattern (`server §11`), re-implemented
   in **our** repo (§3.1).

### 2.3 Adding a new target adapter

Implement `Adapter` in `internal/adapters/<name>/`; register it in the
adapter registry keyed by the descriptor's `adapter:` field; add
`targets/<name>.example.yaml`; pass a self-check (`Start` → minimal
`Provision` → `Stop`) before cases run. No case file changes: cases observe
only the `profile §4` wire surface. If a target lacks a capability a case
needs, the case records a skip with reason — never a silent pass.

### 2.4 Adapter-seeded blob/feed state (`BlobSeed`, `FeedRows`)

`BlobSeeds` express **stored-object states the PUT path cannot produce** —
required by step-05's corruption/repair cases (`server §11` `BlobTest`
prior art tampers disk directly):

```go
type BlobSeed struct {
    RepoRole  string // manifest role-ref of the owning repo
    Digest    string // 64-hex sha256 the row claims
    Variant   SeedVariant // Valid | MissingObject | WrongBytes | Oversized | Short
    ByteLen   int64       // declared length for Valid/WrongBytes/Short
}
```

Seeds write the `repo_blobs` row AND the storage object directly (bypassing
PUT verification — that bypass is the point: they model corruption the
server must detect on GET, `profile §6.2`, `server §8.2`). `MissingObject`
writes the row with no bytes; `WrongBytes`/`Short`/`Oversized` write
mismatched content. Seeds are marked `origin:"adapter"` and their digests
recorded in `manifest_ids`. `FeedRows` likewise seeds `repo_changes` rows
directly for download/pagination cases — used ONLY where a case is
download/isolation-focused (§7).

### 2.5 Mid-case state mutation seam (needed by step-04)

Step-04's acceptance requires member-revocation cases (`profile §9`,
`§11.6`), which are admin-layer operations with no public endpoint
(`profile §10`). `Provision` alone cannot express them. The interface
therefore includes ONE additional method, used only for admin-layer
test-state mutation during a case:

```go
Mutate(ctx context.Context, t *Target, m *Manifest, op Mutation) error
// Mutation: {Kind: RevokeMembership|RestoreMembership|RevokeOrigin|
//   RestoreOrigin|ResetPassword, Targets: role/id refs}
```

Same boundary rules as `Provision` (§2.2): admin channel only, never
`/api/*`. Results are observable only through subsequent raw API calls.
The wip-server adapter maps these to its admin socket/commands when
`wip-server-foundation` lands; the Cloud adapter maps them to Eloquent
writes inside the disposable DB. NOTE: last-owner protection and
org-manage owner-only rules (`profile §9`) have **no public wire surface**
— they are invariants of the admin layer and are OUT OF SCOPE for this
API suite (they belong to the foundation matter's admin tests), except
where a `Mutate` op's wire-observable effect is asserted (e.g. revoked
member → 404/403 on subsequent calls).

---

## 3. Disposable-target lifecycle

### 3.1 Cloud target — recommended path (verified feasible on this host)

Prior art is proven: `startLaravelFixture`
(`wip/internal/store/shared_exchange_test.go:46-139`, tag
`sharedstoreexperiment`) already stands up disposable Cloud — `createdb` →
`php artisan migrate --force` → PHP seed → `php -S` → `GET /up` readiness.
The Cloud adapter replicates this recipe, owned by this repo:

```
Start(cfg):
  1. Preconditions (fail fast): cloud_path is a git checkout (linked
     worktree or main — the baseline worktree qualifies); record HEAD +
     status (§1.4); abort if expect_revision mismatches; require
     <cloud_path>/vendor/autoload.php (composer install is a documented
     prerequisite, NOT run implicitly — Appendix A); php/createdb/dropdb on
     PATH directly or via cfg.env_wrapper.
  2. db = "wip_conformance_<run-id>"; createdb -h pg_host -p pg_port db
     (peer auth as $USER — shared_exchange_test.go:60-72).
  3. env = APP_ENV=testing APP_DEBUG=false APP_KEY=<fixed test key>
       APP_CONFIG_CACHE/APP_ROUTES_CACHE=<run tempdir>   (keeps bootstrap/cache clean)
       DB_CONNECTION=pgsql DB_HOST/PORT/DATABASE/USERNAME=$USER DB_PASSWORD= DB_URL=
       CACHE_STORE=array SESSION_DRIVER=database SESSION_SECURE_COOKIE=false
       QUEUE_CONNECTION=sync MAIL_MAILER=array
       (verbatim from shared_exchange_test.go:74-76 plus explicit DB_URL=
       clear — an ambient DB_URL would override the disposable DB).
       Plus PHP_INI_SCAN_DIR=<run tempdir>/php-ini: the adapter copies the
       discovered extension ini set there and adds
       post_max_size/upload_max_filesize=64M, memory_limit=512M — the PHP
       default post_max_size=8M makes Symfony 413 before the app's own
       (inclusive) 32 MiB blob check can run.
  4. php artisan migrate --force --no-interaction   (cwd=cloud_path)
  5. Record runtime versions.
Stop(t): kill the php -S PROCESS GROUP (Setpgid at spawn; with
  PHP_CLI_SERVER_WORKERS=4 the master can orphan workers that keep the
  port bound — killing only the master breaks idempotent Stop and the
  next run's port probe); dropdb --force db; remove tempdirs. Idempotent;
  never touches a DB not named wip_conformance_*.
```

Per-case `Provision` runs **our own** `internal/adapters/cloud/
provision.php` (`php provision.php <scenario.json>`, same env). It
bootstraps the target app by absolute path (`require
<cloud_path>/vendor/autoload.php`; `require <cloud_path>/bootstrap/app.php`
— its `__DIR__`-relative internals resolve inside the checkout), guards on
`APP_ENV=testing` + `wip_conformance_*` prefix, provisions via
`CreateNewUser` + `markEmailAsVerified()` + `Organization`/`organization_user`/
`repos` models (the `exchange-fixture.php:22-39` pattern generalized to
`ScenarioSpec`), and emits `Manifest` JSON.

**Why not reuse `tests/Support/exchange-fixture.php`:** fixed scenario
(3 hardcoded users, 1 org, 1 repo, `'fixture-password-123'`), lives in the
*target* repo (can change in future revisions), cannot express the scenario
matrix steps-04/05 need. Ours is scenario-driven, owned here, targets any
Cloud checkout via `cloud_path`.

HTTP serving: `php -S 127.0.0.1:<port> -t public public/index.php`,
`cwd=<cloud_path>` with `PHP_CLI_SERVER_WORKERS=4` (OQ-1 decision) —
the proven mechanism (`shared_exchange_test.go:108-131`) plus workers
for real concurrency. Process spawned in its own process group (§3.1
Stop).
Port: bind `127.0.0.1:0` to learn a free port, close, pass to `php -S`
(accepted loopback race, same as prior art). Readiness = `GET /up` → 200 in
10 s; `/up` is ops-only (`server §1`, `profile §1.2`) — adapter-internal,
never an assertion. For Cloud runs the whole `go test` invocation runs
under `/tmp/wip-exchange-env.sh` (nix PHP 8.5 + PG17 tools + proot socket
bind; `AGENTS.md`) so `php`/`createdb` are on PATH.

### 3.2 wip-server target — forward spec (interface fixed, internals deferred)

The foundation matter implements `internal/adapters/wipserver`. Obligations
fixed here: `Start` = `wip-server init` + `serve` in a fresh temp state dir
on an ephemeral loopback port (disposable loopback HTTP is explicit per
`plan`; no TLS/cert paths in fixtures); `Provision` = `account create`
(born-verified, personal org atomic — `profile §2`) plus `organization`/
`repo` admin or the admin socket for shared-org memberships and test state
(command surface is the foundation matter's decision; the adapter contract
does not depend on its shape); `Revision` = binary version/build info +
source revision; `Stop` = terminate + remove temp dir.

### 3.3 Safety and reproducibility

- **Disposable only**: DB-name prefix guard (adapter + provisioner),
  `createdb`/`dropdb` bracket every run; writes confined to the disposable
  DB, run tempdirs, and gitignored paths inside the checkout
  (`storage/app/private`, `storage/framework`, `bootstrap/cache` —
  verified `.gitignore`s at `478c6c6`); tracked files never modified.
  wip-server: temp state dir only.
- **No production state**: adapters bind `127.0.0.1` ephemeral ports;
  `Start` refuses non-loopback origins unless the descriptor sets
  `allow_remote: true` (future staging escape hatch — off by default,
  recorded in evidence when used).
- **Reproducible**: same descriptor + revisions + fixture set ⇒ same case
  IDs, same generated payloads (§4.4), same assertions. Server-minted
  randomness (passwords are ours; server UUIDs/ids) is captured, not
  compared (§5.5).

---

## 4. Fixture format

### 4.1 DECIDED: Go test cases + versioned data payloads

Cases are **Go code** in `internal/cases/<category>/`, run by `go test`
with a suite `TestMain` owning target bring-up, per-case provisioning, the
instrumented client, and evidence finalization (§5.6). Bulky/byte-sensitive
inputs live in `data/v<N>/` (§4.4).

Weighed against a declarative case-file DSL (YAML request sequences +
expectation matchers):

| Requirement | Go cases | YAML DSL |
|---|---|---|
| Request sequences, status classes/codes (`profile §11.1` pins baseline codes) | natural | expressible |
| Captured-ID substitution across steps (org/repo/user IDs) | variables | needs a template language |
| Byte-exact `source` round-trip (`profile §6.7`, `§7.2`) | `[]byte` compare | binary/base64 + canonicalization pitfalls |
| Feed contiguity/cursor semantics (`profile §4` J10, `§6.6`) | loops + asserts | needs a bespoke `feed_page` assertion — growing vocabulary |
| Digest/blob edge cases incl. concurrency (step-05; `server §11` `ConcurrencyTest` prior art) | goroutines | inexpressible |
| "Independently derived assertions" (`plan` stage-2 goal) | assertions cite `profile §x` | DSL schema becomes the review surface |
| Versioned fixtures (`plan`) | git + `FixtureSetVersion` + data schema | schema version |

The DSL's assertion vocabulary would grow into a programming language —
Go with worse ergonomics. Rejected: pure-declarative fixtures and JSON
case files (no comments; fixtures must cite profile sections inline).

### 4.2 Case anatomy and assertion vocabulary

```go
// internal/cases/exchange/upload_download_test.go  (illustrative)
cases.Run(t, cases.Spec{ID: "exchange.upload-download.roundtrip",
    Category: "exchange", ProfileRef: "profile §4 J9–J10; §5.1; §6.4–§6.7",
    Scenario: cases.SharedOrgPair{},
    Run: func(t *testing.T, s *cases.Session) {
        bearer := s.Login("owner")                 // J1 over the wire (§1.3)
        s.Pair(bearer, "owner")                     // J8: GET repo + POST origins
        src := s.Data("v1", "source/valid-basic.src.json") // raw []byte
        s.UploadChanges(bearer, src)
        page := s.DownloadChanges(bearer, 0)
        s.AssertFeedContiguous(page)                // §6.6
        s.AssertSourceBytesEqual(page.Change(0).Source, src) // §6.7 byte-exact
    }})
```

`cases.Session` wraps the instrumented client + manifest + data loader +
evidence recorder. Helpers encode the status-class contract (`profile
§3.6`): `WantStatusExact` (baseline pin, `§11.1`), `WantStatusClass`,
`WantStatusIn` — each recording baseline-pin vs contract-envelope outcome
(§6.1). Minimum vocabulary for step-04/05:

- **Status**: exact code, code set, class (`2xx`, `<500`, `==204` for repo
  `DELETE` — `client §0.1`, `profile §4` J13).
- **JSON semantics** (`profile §7.1`): path equality, **type** checks
  (`/api/me` `id` is a JSON number — `§11.10`), presence/absence, enums.
  Key order and extra fields never asserted (`§7.3`).
- **Headers/cookies**: `Set-Cookie` contains a named cookie (session +
  `XSRF-TOKEN` — `profile §3.3`); `X-Blob-SHA256` equals digest **when
  present** (`§4` J11); values recorded redacted (§5.4).
- **Bytes**: body equality / sha256 / length — for `source` strings and
  blob bodies only, never JSON envelopes.
- **Feed**: contiguous `sequence` (`after+1…`), `cursor == last`, empty
  page `cursor == after`, no gaps across pages (`profile §4` J10, `§6.6`).
- **Identity/authz**: provisioned-ID equality (`profile §2`), path-safe IDs
  (`§8`), 404-vs-403 matrix (`§9`).
- **Retry** (`profile §5`): exact-replay helpers (same `creation_key`/
  payload, same `(installation_id, group_id)`, same blob digest) and
  conflict helpers (same identity + different payload → conflict class,
  `§5.2`).

### 4.3 Case metadata and independence

Every case declares `ID` (stable dotted id), `Category`, `ProfileRef`
(citation, required), `Scenario`, and capability guards.

**Isolation:** one target per run (§3); each *case* gets a freshly
provisioned scenario (new accounts/orgs/repos via `Provision`) — row-level
isolation without per-case DB resets. Cases MUST NOT assume global
emptiness; they assert only within their own org/repo scope. To defeat the
baseline login throttle (5/min/email+IP — `server §2.1`, class B per
`profile §11.5`) every account gets a **unique email**
(`<case-id>-<rand>@example.test`) so throttle keys never collide.
Adapter-seeded bulk state (>100 feed rows for pagination — `server §7.4`
page size 100, class B) is declared via `ScenarioSpec.FeedRows`, marked
`origin:"adapter"`.

### 4.4 Versioned fixture data

`data/v1/` holds raw inputs; `data/v1/index.json`:

```json
{"schema": "wip-fixture-data/v1",
 "files": [{"path": "source/valid-basic.src.json", "sha256": "…",
            "media_type": "application/json-string", "profile_ref": "§7.2",
            "generator": null}]}
```

- Files load as **raw `[]byte`** — no trimming, no re-encode — because
  `source` byte-exactness is the contract (`profile §6.7`); manifest
  `sha256` verifies fixture integrity at load.
- **Large/adversarial payloads use named generators**: `gen:zero-filled:
  33554432` (exact 32 MiB boundary — `profile §6.1`), `gen:sha256-chain:<n>`,
  `gen:random:<seed>:<n>`. Small edge payloads (1 byte, 32 MiB−1, wrong
  digest/length bodies, unicode/whitespace `source` variants) are stored
  files. Generators are versioned with the data schema; output is
  reproducible from (name, params).
- `source` samples must cover client-emitted structure AND
  opaque-preservation rules: valid version-1 envelopes, absent/0/1 inner
  `version`, unknown future versions, reordered keys, unicode escapes,
  `derivative.parent` present/absent (`client §6.2–§6.3`, `server §7.3–§7.4`,
  `profile §8`).

### 4.5 Versioning summary

| Artifact | Version carrier |
|---|---|
| Case code + helpers | git revision + `FixtureSetVersion` const (bumped on assertion-semantics changes) |
| `data/v<N>/` payloads + generators | dir version `N` + `index.json` `schema: wip-fixture-data/v1` + per-file sha256 |
| Target descriptor | `schema: wip-conformance/target/v1` |
| Adapter | `Adapter.Version()` + git revision |
| Evidence | `schema: wip-conformance-evidence/v1` (§5.2) |

---

## 5. Evidence format

### 5.1 Location and layout

```
contract/evidence/runs/<UTC-ts>-<target>-<runid8>/
  run.json               # run manifest (§5.2)
  summary.json           # verdict + per-case rollup (§6.3)
  cases/<case-id>.json   # steps, captures, assertions, result (§5.3)
  captures/              # bodies too large for inline JSON (§5.3)
  divergences.json       # divergence records (§6.2)
  adapter.log            # provisioning/lifecycle log (secret-scanned, §5.4)
```

`contract/evidence/` is canonical (`plan`: "preserve reproducible
inputs/results"). Whether run dirs are committed is a step-06 hygiene call
(§8 OQ-4); recommendation: commit `run.json`/`summary.json`/
`divergences.json` for baseline runs; `captures/` is regenerable (inputs
live in `data/`; captures exist for divergence forensics).

### 5.2 `run.json` — run manifest (schema `wip-conformance-evidence/v1`)

`run.json` (`schema: wip-conformance-evidence/v1`) fields:

- `run_id`, `started_at`/`finished_at`/`duration_ms`,
  `secrets_policy: "wip-conformance-redaction/v1"`.
- `suite`: `{name: "wip-server-contract/fixtures", git_revision,
  fixture_set_version, go_version}`.
- `target`: `{name, adapter, adapter_version, origin, revision:
  {vcs_revision, vcs_dirty[], revision_match, runtime{php, postgres,
  composer_lock_sha256, …}}, allow_remote}`.
- `environment`: `{os, arch, env_wrapper, wip_cloud_path, …}`.
- `cases[]`: `{id, category, profile_ref, scenario{accounts[], orgs[],
  repos[{id, origin}], feed_rows, blob_seeds}, result, duration_ms,
  manifest_ids{…}}` — `feed_rows`/`blob_seeds` counts make
  adapter-seeded state visible in the run manifest (§2.4).

**Captured for reproducibility** (`plan` acceptance): all server-minted
random IDs — user numeric ids, org/repo ids, installation UUIDs,
`group_id`s, `creation_key`s, feed `sequence`s — in `scenario`/
`manifest_ids`. **Never compared as guarantees** (§5.5): `received_at`/
timestamps, JSON key order, `next_page_url` non-null values, paginator
metadata, token string format (`profile §7.3` — INCIDENTAL).

### 5.3 Per-case records and raw-capture policy

`cases/<case-id>.json` (`schema: wip-conformance-case/v1`):

```json
{"id": "exchange.upload-download.roundtrip", "result": "pass|divergence|fail|error",
 "steps": [{"seq": 1, "method": "POST", "path": "/api/…/changes",
   "request":  {"headers": {"authorization": "<redacted:bearer>"},
                "body_file": "captures/1-….req.bin", "body_sha256": "…", "body_bytes": 1234},
   "response": {"status": 200, "headers": {"content-type": "application/json"},
                "body_file": "captures/1-….resp.bin", "body_sha256": "…", "body_bytes": 567},
   "asserts": [{"kind": "status", "expect": {"baseline": 200, "contract": "2xx"},
                "observed": 200, "verdict": "baseline-match"}]}]}
```

- **Every** request/response is recorded: method, path (query included —
  no secrets appear in URLs in this profile), status, redacted headers,
  body sha256 + byte count always; body bytes inline (≤64 KiB) or as
  `captures/` files.
- **`body_sha256`/`body_bytes` describe the WIRE bytes, computed before
  any redaction** (§5.4). Stored body artifacts are the wire bytes with
  secret-value substitution applied (§5.4) — every non-secret byte,
  including `source` strings and JSON escapes, remains byte-identical to
  what was sent/received.
- **Blob bodies** always stored as files + sha256 — they are the comparison
  target (`profile §6`); 32 MiB bodies are never inlined.
- **`source` strings** captured verbatim (inside body files; the
  byte-equality assertion compares string bytes, not the envelope).
- Transport failures recorded as `error` steps — an `error` result is a
  harness/environment outcome, **not** a contract verdict (§6.1).

### 5.4 Redaction mechanism (`wip-conformance-redaction/v1`)

Redaction happens inside the evidence recorder **before** bytes hit disk,
and is designed to preserve byte fidelity of everything except secrets:

**Principle: substitute secret VALUES in raw bytes — never parse and
re-serialize.** JSON re-serialization would normalize escapes
(`\u0041`→`A`) and whitespace inside `source` strings, silently corrupting
the byte-exact evidence the suite exists to retain (`profile §6.7`).

| What | Rule |
|---|---|
| `Authorization` header | → `"<redacted:bearer>"` (name kept — presence is contract-relevant, `profile §3`) |
| `Cookie` header | → `"<redacted:cookies>"` + `cookie_names: [...]` (`XSRF-TOKEN` presence asserted; value is secret) |
| `X-XSRF-TOKEN` header | value → `"<redacted:xsrf>"` |
| `Set-Cookie` header | each → `name=<redacted>; <attributes kept>` |
| Body bytes (all content types) | byte-level substitution of every KNOWN secret value — runner-generated passwords, issued bearer tokens, session/XSRF cookie values — replaced by `"<redacted:…>"` markers, longest-match-first. Only the secret byte sequence changes; all other bytes are wire-identical |
| JSON bodies | parsed ONLY to *discover* additional secret values: denylist keys `{password, password_confirmation, current_password, token, secret, remember_token, session}` (`profile §4` J1–J3) — extracted values join the substitution set. If a denylisted value cannot be located verbatim in the raw bytes (e.g. JSON-escaped differently), the recorder stores a parsed-redacted JSON projection for that body and marks the step `redaction_projection: true` — a recorded fidelity caveat, never silent |
| URL query/path | unchanged — carries no secrets in this profile (`?length=`, `?after=`, `?page=`) |
| Provisioning passwords | never enter the recorder — side channel the `Session` API never serializes (§1.3) |
| Emails | recorded (run-scoped `*.example.test` fixture identities, not credentials) |

**Self-check:** after finalizing, the recorder scans the run dir
**recursively, including `captures/`** for the run's actual secret values
(passwords, issued tokens, cookie values — known in memory) and `Bearer `
/`XSRF-TOKEN=` patterns. Any hit → `secrets_leak: true` in `summary.json`;
the run is invalid as evidence. Redaction is verifiable, not aspirational
(`plan`: "raw evidence contains no auth secrets").

### 5.5 What is and is not compared

| Compared exactly | Never compared as guarantees |
|---|---|
| `source` string bytes, sent vs served (`profile §6.7`) | `received_at`/timestamps (`§7.3`) |
| Blob bytes + length + sha256 (`profile §6.1–§6.3`) | JSON key order, whitespace (`§7.3`) |
| Semantic JSON fields per `profile §7.1` | Extra/unknown fields anywhere (`§7.3`) |
| Status codes per this document's §6.1 verdict rules | `next_page_url` non-null value (`client §0.3`) |
| Provisioned vs served IDs (`profile §2`) | Token string format, cookie names other than `XSRF-TOKEN` (`§7.3`, `§11.8`) |

### 5.6 Runner mechanics

`go test ./contract/fixtures/...` is the entry point (§4.1). A suite
`TestMain` (shared `cases.Main`):

1. Parse `--target` / `WIP_CONFORMANCE_TARGET` → load descriptor (§1.2).
2. `adapter.Start` → `Target`; defer `adapter.Stop`.
3. `m.Run()` runs cases as subtests; each subtest calls
   `session.Provision(spec)` → `Manifest`, runs steps, emits
   `cases/<id>.json` **incrementally** (flush per step — a panic still
   leaves partial evidence).
4. After `m.Run()`: write `run.json` + `summary.json` +
   `divergences.json`, run the §5.4 secret scan, `os.Exit` non-zero unless
   verdict is `PASS` (§6.3). Invoke with `-count=1` (documented; caching
   off).
5. Optional `cmd/conformance` wrapper adds `--fixture` (case-ID glob),
   `--evidence-dir` overrides, pretty output — a thin shell over the same
   `TestMain` path, not a second engine.

---

## 6. Divergence handling

### 6.1 Three-way verdict model

Every assertion carries **two** expectations (§4.2 helpers): `baseline` —
the pinned wip-cloud observation (`profile §11.1`: "Fixtures pin baseline
codes") — and `contract` — the profile-legal envelope (status class,
REQUIRED semantic, or "any 2xx" where the client accepts any —
`profile §3.6`, `§5.3`).

| Observed | Verdict |
|---|---|
| == baseline | `pass` |
| ∈ contract, ≠ baseline | `divergence` — recorded (§6.2); subtest stays green but the run cannot reach `PASS` while unresolved |
| ∉ contract / REQUIRED semantic violated | `fail` — candidate non-conformance |
| transport/harness failure | `error` — not a contract verdict |

This distinguishes valid behavior from malformed, unauthorized, and
conflicting input (`plan` stage-2 goal): negative cases assert the
conflict/denial classes (`profile §5.2`, `§9`); INCIDENTAL surface
(`profile §7.3`) has **no assertions** — it cannot produce false failures.

### 6.2 Divergence record (`divergences.json` + embedded per-case)

```json
{"id": "div-…-001", "case": "repos.create.slug-conflict", "step": 3,
 "profile_ref": "profile §4 J12; §11.1",
 "expectation": {"baseline": {"status": 409}, "contract": {"status_in": [409, 422]}},
 "observed": {"status": 422, "body_sha256": "…"},
 "status": "open|investigated|accepted-divergence|resolved-as-defect|fixture-bug",
 "notes": "…", "evidence_refs": ["cases/repos.create.slug-conflict.json#steps[2]"],
 "investigator": "…", "updated_at": "…Z"}
```

A divergence is **investigated, not accepted blindly** (`plan` phase
exit). `accepted-divergence` requires a profile citation for legality, the
baseline citation for the difference, and a named investigator — the
runner never sets it. `resolved-as-defect` feeds back as a wip-server bug
or a profile amendment (review, not silent edit — `plan`: "Intentional
future contract changes require review, not blind Cloud copying").

### 6.3 Phase-exit gate

`summary.json` verdict: `FAIL` (any case `fail` or `secrets_leak`);
`DIVERGENT` (no fails, ≥1 divergence `open`/`investigated`);
`INCOMPLETE` (no fails/divergences-blocking, but ≥1 case `error` —
harness/environment outcome, never a contract verdict; non-zero exit,
distinct from `FAIL` so environment breakage is not mistaken for
non-conformance);
`PASS` (all pass, or divergences dispositioned `accepted-divergence`/
`resolved-*` with records). Process gate (`plan` stage-2 acceptance):
"material divergences are explicitly unresolved and block the phase exit."
The step-06 Cloud baseline is expected `PASS` (Cloud *is* the baseline —
divergences there indicate fixture/profile bugs); wip-server runs must
reach `PASS` before contract-phase exit. Exit code mirrors: non-zero
unless `PASS`. If `Start` itself fails, the runner still writes
`run.json`/`summary.json` with `result: "error"` and the failure detail —
a run that cannot start is evidence of environment state, not silence.

---

## 7. Step-04/05 handoff

Both steps implement `cases.Spec` functions against `cases.Session`
(§4.2–§4.3) declaring `ScenarioSpec`s for `Adapter.Provision` (§2.1).
Targeting, adapters, and evidence are already fixed.

| Step | Category (`internal/cases/`) | Profile refs | Scenario needs (`ScenarioSpec`) |
|---|---|---|---|
| 04 | `auth/` — J1–J6: csrf-cookie, login, logout, confirm-password, `/tokens`, `/api/me` numeric id, `DELETE /api/token` + post-revoke 401 | `profile §3.3`, `§4` J1–J6, `§5.3`, `§11.4–5`, `§11.8`, `§11.10`; `client §1–§3`; `server §1–§3` | 1 account (personal org auto-provisioned — `profile §2` REQUIRED); 2nd account for isolation; wrong-password/throttle probes (unique emails, §4.3) |
| 04 | `lifecycle/` — J7–J8 discovery+pair, J12 repo create (exact/conflicting `creation_key`, slug conflict, prohibited fields, lost-response retry), J13 deletion preview/DELETE-204/retry-404, 404-vs-403 matrix, member allowances | `profile §4` J7–J8/J12–J13, `§5.1–§5.3`, `§9`, `§11.2–3`, `§11.9`; `client §4–§5`, `§7–§8`; `server §4–§6`, `§11` | shared org owner+member(+outsider); member-allowance cases need `role=member` doing repo create/origin/blob ops (`§11.9` REQUIRED); repos for J12 created **via the API under test** — adapter-seeded repos only for non-creation cases (`origin:"adapter"`) |
| 05 | `exchange/` — J9–J10: origins idempotent re-POST, batch atomicity (no partial publication/cursor gaps), exact/conflicting `(installation_id, group_id)` replays, opaque `source.version` preservation, feed pagination, member reads all origins | `profile §4` J9–J10, `§5.1–§5.2`, `§6.4–§6.7`, `§8`; `client §6.1–§6.3`; `server §7.1–§7.4`, `§11` | shared org, ≥2 members each with own `installation_id` (client-side UUIDs — `client §5`); `FeedRows` for pagination; `data/v1/source/*` per §4.4 |
| 05 | `blobs/` — J11: PUT idempotent replay (200/201), exact 32 MiB accept / +1 reject, `length`/digest mismatch, declared-length conflict, GET 404 wait-state indistinguishable, `X-Blob-SHA256` when present, per-repo namespace, member upload | `profile §4` J11, `§6.1–§6.3`, `§5.1–§5.2`, `§11.9`; `client §6.4`; `server §8.1–§8.2`, `§11` | same shared-org scenario; digest/byte fixtures per §4.4 (generators for 32 MiB); concurrent-PUT cases via goroutines (`server §11` `ConcurrencyTest` prior art) |

Adapter operations relied on: `Start`/`Provision`/`Mutate`/`Stop`/
`Name`/`Version` — fixed in §2.1–§2.5. `Mutate` covers the admin-layer
cases (member/origin revocation + restore per `profile §11.6`); its
defined `Mutation` kinds are the ceiling — extend by review only.
`ScenarioSpec.Orgs[].Members[].role` covers shared-org provisioning
(Cloud: `organization_user` attach; wip-server: `organization` admin —
`profile §10`). `FeedRows`/`BlobSeeds` are used **only** where a case is
download/isolation/corruption-focused; every upload-path assertion
creates state through the API under test. A cheap watch-cadence smoke
case (sustained poll loop → no 429 starvation, `profile §11.5`) belongs
in `lifecycle/` or `exchange/` — the throttle-safety requirement is a
profile MUST, so it gets a case, not just a design note.

**Prior-art mapping** (`server §11`, fixture *ideas* only):
`FoundationTest` → auth/lifecycle; `ExchangeTest` → exchange; `BlobTest` →
blobs; `ConcurrencyTest` → concurrent/replay cases. Assertions are
re-derived from `profile §4–§9` independently — Cloud tests evidence what
the baseline does, never the assertion source.

---

## 8. Open questions and flagged choices

Decided (not open): nested Go module; YAML descriptor + `--target`; Go
cases + versioned data; adapters never mint tokens (J1 over the wire);
three-way pass/divergence/fail; evidence under `contract/evidence/runs/`;
`php -S` + disposable `wip_conformance_*` PG DB for Cloud.

| # | Item | Status |
|---|---|---|
| OQ-1 | `PHP_CLI_SERVER_WORKERS` for concurrency fidelity: `php -S` is single-process; workers>1 parallelizes requests but each worker gets its own `array` cache (throttle counters, `server §2.1`). **DECIDED: workers=4** — concurrency/replay cases (step-05) need real parallel requests; per-worker throttle counters are a documented caveat in `environment`, acceptable because the suite asserts 429-class only where throttling is exercised deliberately, and baseline pins live in `run.json`. php-fpm parity is out of scope | DECIDED (workers=4) |
| OQ-2 | `composer install` timing: prerequisite (fail-fast) chosen over implicit install — slow/network-dependent; revisit if step-06 hits friction | DECIDED (prerequisite), revisitable |
| OQ-3 | wip-server adapter internals (admin socket vs CLI provisioning, revision reporting) — blocked on `wip-server-foundation`; interface reserves the shape | OPEN (downstream matter) |
| OQ-4 | Whether `contract/evidence/runs/*` is committed — step-06 repo-hygiene call; format supports either | OPEN (step-06) |
| OQ-5 | `allow_remote: true` escape hatch for non-loopback targets — in descriptor schema for future staging use; unused in phase 2 | DECIDED (present, default off) |

---

## Appendix A — environment feasibility (verified on this host)

- **Go** `go1.26.4 linux/amd64`; wip-server repo has no `go.mod` → nested
  module under `contract/fixtures/` (§1.1).
- **Cloud worktree** `wip-cloud-baseline`: detached HEAD at `478c6c6` ==
  pinned revision; `git status` clean; **no `vendor/`** → `composer install`
  prerequisite inside the nix-PHP env (`/tmp/wip-exchange-env.sh` PATH).
  All runtime writes (`storage/`, `bootstrap/cache/`) are gitignored —
  verified `.gitignore` + nested ignores; tracked tree stays clean.
- **PostgreSQL**: `/tmp/pgdata` PG17 cluster initialized but postmaster
  **not running**; `/tmp/pgsock-run/postgresql` proot bind per `AGENTS.md`
  must be up before any Cloud run (peer auth as `$USER`, socket at
  `/var/run/postgresql`). Step-06 starts it first.
- **PHP/composer**: only inside `/tmp/wip-exchange-env.sh` PATH (nix PHP
  8.5.12 + composer). Documented invocation:
  `/tmp/wip-exchange-env.sh go test -count=1 ./contract/fixtures/...`.
- **wip client repo** `wip` @ `169fbbf`: `startLaravelFixture`
  (`internal/store/shared_exchange_test.go:46-139`) is the proven
  disposable-Cloud recipe mirrored here; `labExchangeFeed` (`:239-434`) is
  a fake and is **not** used — the suite targets real servers only.
- Read-only inspection only; no services started, nothing installed.
