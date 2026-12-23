# Cloud baseline conformance reconciliation — step-06

- **Matter / step:** `wip-server-contract` / step-06 — "Run and reconcile the
  disposable Cloud baseline."
- **Step acceptance:** "Baseline passes or material divergences are explicitly
  unresolved and block the phase exit. Evidence includes tested revisions and
  positive/negative controls; no adapter rewrites responses to hide divergence
  and no test targets production state."
- **Date:** 2026-12-02 (all runs `20261202T083713Z-*`)
- **Design spec:** `contract/conformance/setup-and-evidence.md` (§5 evidence
  format, §6 verdicts)
- **Harness:** `contract/fixtures/` — Go module
  `github.com/procrastivity/wip-server/contract/fixtures`, Go 1.26.4,
  `fixture_set_version 0.1.0-skeleton` (recorded in every `run.json`).

**December 3 reconciliation:** the source-byte-fidelity blocker is resolved
by verified Cloud fix `f8a67b332d31fb7fdacdd80e14223849f1c44293`, pushed to
main. The unmodified baseline still fails; deployment is not verified here.
Section 9 records the candidate, passing evidence and review.
Sections 1–8 retain the December 2 historical failure; no failure was waived
or reclassified as a pass.

## 1. Tested revisions

| Component | Revision | How verified |
|---|---|---|
| wip client (inventory basis for expectations) | `169fbbf3aeb4e16830591050b8007fc1403b6bc3` | `contract/inventory/wip-client-journeys.md`; re-verified `git -C /home/beausimensen/Code/wip rev-parse HEAD` on 2026-12-02 |
| Cloud baseline (target under test) | `478c6c6b180361a211568356f21ffda03e848dc7` | Pin in `contract/fixtures/targets/cloud-baseline.yaml` (`expect_revision`); every `run.json` reports `vcs_revision` = this value, `revision_match: true`, `vcs_dirty: null`. Checkout `/home/beausimensen/Code/wip-cloud-baseline` is `main` @ this commit, clean except gitignored `vendor/` |
| Harness (`contract/fixtures`) | wip-server repo HEAD `c8c7f4001436986b9dcbfeb928928b283895a644` **plus an uncommitted `contract/` tree** | `git status` in `/home/beausimensen/Code/wip-server` shows `?? contract/` — the suite is not yet committed, so `run.json`'s `suite.git_revision` names only the repo HEAD. Content fingerprint of `contract/fixtures` at run time: sha256 `932f8b7b9fa11d81d64edabc7941c9ddf0752a02b90dd8f05e23a962bfa7e09d`, computed as the sha256 of the sorted per-file sha256 list over all 44 files in the tree |

**Runtime (identical across all three runs, from `run.json`):**
PHP 8.5.12 (nix `php85`, NTS), PostgreSQL 17.12 (nix, unix socket
`/var/run/postgresql` under proot), `composer.lock` sha256
`0b4147d2dc610b428382d028dcc5b1a4ec4c01f99f3bbf84f75c147dcca774fc`,
`PHP_CLI_SERVER_WORKERS=4` (OQ-1 decision), adapter `cloud-adapter/0.1.0`,
`allow_remote: false`, loopback origins on ephemeral ports
(`127.0.0.1:35651` / `:37397` / `:39235`).

**Command:**

```sh
cd /home/beausimensen/Code/wip-server/contract/fixtures && \
  WIP_CONFORMANCE_TARGET=cloud-baseline /tmp/wip-exchange-env.sh \
  go test -count=1 ./... -v
```

`go test ./...` exits non-zero because the `feedblob` package's
`cases.Main` exits non-zero on a non-`PASS` verdict (§5.6/§6.3) — expected,
not a harness crash. Each case package spins up its own fully disposable
target (`createdb wip_conformance_<run-id>` → `php artisan migrate` →
`php -S` → cases → `dropdb`/process-group kill).

## 2. Per-suite results

| Package | Cases | Pass | Fail | Error | Divergence | Verdict | Evidence run dir |
|---|---|---|---|---|---|---|---|
| `internal/cases/smoke` | 1 | 1 | 0 | 0 | 0 | **PASS** | `contract/evidence/runs/20261202T083713Z-cloud-baseline-0b3af892` |
| `internal/cases/authlifecycle` | 9 | 9 | 0 | 0 | 0 | **PASS** | `contract/evidence/runs/20261202T083713Z-cloud-baseline-63aa0336` |
| `internal/cases/feedblob` | 11 | 10 | 1 | 0 | 0 | **FAIL** | `contract/evidence/runs/20261202T083713Z-cloud-baseline-7147908f` |
| `internal/cases`, `internal/runner` (unit) | — | — | — | — | — | PASS (no target) | n/a — pure unit tests, no disposable target |
| `cmd/conformance`, `internal/adapters{,/cloud}` | — | — | — | — | — | no test files | n/a |

**Totals:** 21 contract cases — 20 pass, **1 fail**
(`feedblob.exchange.source-byte-fidelity`), 0 error, 0 open divergences.
Every `summary.json` reports `secrets_leak: false`; every
`divergences.json` is empty (`{"divergences": null}`) — the single failure
is a `fail` verdict (REQUIRED-property violation, §6.1), not a
contract-legal `divergence`, so no divergence records were produced. No
case file carries `redaction_projection: true`.

The `feedblob` run's Go subtests all print `PASS` — by design, case
assertions record verdicts into evidence rather than failing the Go test
(§4.2/§6.1); the package-level FAIL comes from `cases.Main` reading the
recorded verdicts.

## 3. Unresolved divergences — BLOCKS PHASE EXIT

### `feedblob.exchange.source-byte-fidelity` — **UNRESOLVED, contract-REQUIRED violation**

**Contract basis (REQUIRED, not baseline-pinned):**

- `profile §6.7` / `§7.2` — `changes[].source` is an opaque
  JSON-encoded string that MUST round-trip **byte-identically** through
  store → feed → client; "single most important representation invariant."
- `profile §5.2` — a retry with the same
  `(installation_id, group_id)` identity but **byte-different** payload
  MUST be an explicit conflict (409/422 class), never a silent dedupe.
- Case `ProfileRef`: `profile §4 J9–J10; §5.2; §6.7; §7.2`
  (`internal/cases/feedblob/exchange_test.go:97-101`).

**Observed** (run `20261202T083713Z-cloud-baseline-7147908f`,
`cases/feedblob.exchange.source-byte-fidelity.json`, 14 steps, 3 failed
assertions — all others in the case passed, including the canonical
control and the 4-group feed count):

| Step | Exchange | Expected | Observed | Verdict |
|---|---|---|---|---|
| 13 | `POST …/changes` — same `(installation_id, group_id)` as an accepted source, payload differing **only** by a trailing `\n` inside the `source` string | contract `status_in [409,422]` (§5.2 conflict) | `200` — idempotent replay | **fail** |
| 14 | `GET …/changes?after=0` — feed `source` for the trailing-`\n` variant | 634 bytes, sha256 `5686073c…` (submitted bytes) | 633 bytes, sha256 `d2f5ce0b…` (edge whitespace stripped) | **fail** |
| 14 | same, for the leading-space variant | 634 bytes, sha256 `117359a1…` | 633 bytes, sha256 `08fd68a6…` | **fail** |

The canonical (no-edge-whitespace) source and the non-whitespace-differing
conflict control round-tripped byte-exact, so the defect is specific to
insignificant leading/trailing whitespace inside the `source` string.

**Root cause (verified at the pinned revision):** Laravel's
`TrimStrings` middleware. The framework's default global middleware
stack — `Illuminate\Foundation\Configuration\Middleware::getGlobalMiddleware()`
at
`wip-cloud-baseline/vendor/laravel/framework/src/Illuminate/Foundation/Configuration/Middleware.php:513-524` —
includes `Illuminate\Foundation\Http\Middleware\TrimStrings::class`
(line 523), and `bootstrap/app.php` neither overrides `global` nor
registers a `TrimStrings::except('source')`/`skipWhen` exemption. The
middleware recursively `trim()`s every string in the decoded request
input —
including the opaque, already-JSON-encoded `source` string — **before**
the controller/validation layer sees it. Consequences, both observed:

1. Edge-whitespace `source` bytes are silently normalized at ingest, so
   the stored/served `source` is not the submitted byte string (§6.7/§7.2
   violation).
2. The §5.2 conflict comparison runs on the *trimmed* value, so a
   whitespace-only-different retry compares equal to the stored row and is
   deduplicated as a `200` idempotent replay instead of producing the
   required `409`/`422` conflict — a byte-different payload is silently
   accepted (§5.2 violation; also means a conflicting retry can be
   laundered into an "exact" replay by padding whitespace).

**Status and gating:** **UNRESOLVED.** This is a defect in the pinned
Cloud baseline relative to the contract — i.e. the suite did its job. Per
the step-06 acceptance, material unresolved divergences **block the phase
exit** until either (a) the baseline is corrected (a wip-cloud change —
exempt `source` from `TrimStrings` or otherwise preserve request bytes —
which per `plan` requires review, "not blind Cloud copying" / silent
edits), or (b) the divergence is explicitly dispositioned
`accepted-divergence`/`resolved-*` in `divergences.json` with a profile
citation, baseline citation, and named investigator (§6.2 — the runner
never sets this). Until then the Cloud baseline does **not** satisfy the
contract's REQUIRED source-byte-exactness, and any wip-server comparison
against this case must treat the baseline behavior as non-conformant, not
as the reference.

This finding was anticipated in the case's own analysis comments
(`internal/cases/feedblob/exchange_test.go:82-96`, naming Laravel
`TrimStrings` as the example normalizer) and is now evidenced end-to-end.
It should be carried into the matter findings and into the wip-server
implementation requirements (the server MUST NOT replicate this
normalization).

## 4. Positive and negative controls

The suite is not a smoke-only pass: it exercises both acceptance and
rejection paths against live wire behavior.

**Positive controls (all passed):**

- `smoke.api-me` — authenticated `GET /api/me` → 200 with numeric `id`
  (profile §11.10 type pin).
- `auth.login.journey` — full J1–J5 chain: `GET /sanctum/csrf-cookie` →
  `POST /login` → `POST /user/confirm-password` → `POST /tokens` →
  `GET /api/me`, all 2xx with contract-required cookies/headers.
- `auth.repos.create-idempotency` — repo `POST` → 201 create, exact-retry
  replay, `creation_key` semantics (§5.1).
- `feedblob.exchange.roundtrip` — two-change batch → 2xx, contiguous feed
  from sequence 1, **byte-exact `source` round-trip** for canonical
  payloads (§6.7), empty tail page `cursor==after` (§6.6).
- `feedblob.exchange.pagination` — 105 adapter-seeded rows
  (`ScenarioSpec.FeedRows`, marked `origin:"adapter"`), globally contiguous
  sequences 1..105 across page boundaries.
- `feedblob.exchange.atomic-batch` / `.retries` — all-or-nothing batch
  publication (§6.4), exact+concurrent idempotent replays (§5.1),
  conflicting retry → 409/422 for genuinely different bytes (§5.2).
- `feedblob.blobs.roundtrip` / `.boundary-32mib` — PUT → 201, GET → 200
  byte+sha256 verified, idempotent replay → 200; **exact 32 MiB accept**
  (§6.1 boundary) and +1-byte 413 reject riding along.
- `feedblob.blobs.duplicate-concurrent` / `.corruption-repair` /
  `.cross-repo` — concurrent same/different-digest PUTs, adapter-seeded
  corruption states (missing/wrong/oversized/short objects) detected on
  GET, cross-repo digest namespace isolation.

**Negative controls (all passed):**

- `auth.unauthenticated.protected-401` — unauthenticated API/blob calls →
  401, invalid bearer → 401, missing XSRF → 419 (§3.3/§9).
- `auth.membership.revocation` / `auth.origins.revocation` — admin-layer
  `Mutate` revocation → subsequent wire calls denied (403/404 class),
  restore → access returns (§11.6 fixture story).
- `feedblob.blobs.rejects` — declared-length short/long → 422, wrong
  sha256 → 422, non-hex digest path → 404, conflicting declared length →
  409, and proof that rejected writes cannot clobber accepted bytes
  (§6.2).
- `feedblob.blobs.boundary-32mib` — 32 MiB+1 → 413, absent afterwards.
- `auth.credentials.reset`, `auth.tokens.lifecycle`,
  `auth.repos.deletion` — credential/token/repo lifecycle negatives
  (post-revoke 401, delete-204/retry-404).

## 5. Isolation and safety statement

- Every target was **disposable**: per-run `wip_conformance_<run-id>`
  PostgreSQL databases created and dropped by the adapter; `php -S`
  bound to `127.0.0.1` ephemeral ports and killed by process group;
  run tempdirs (`/tmp/wip-conformance-cloud-*`) removed. `allow_remote:
  false` in every `run.json`; no descriptor permits non-loopback origins.
- **No production state touched**: all traffic went to loopback
  `php -S` instances serving the pinned checkout; provisioning ran only
  through the adapter's host-local channel (`provision.php` +
  `php artisan migrate` inside the disposable DB), never through the
  public API under test (§2.2). `git status` of
  `/home/beausimensen/Code/wip-cloud-baseline` is unchanged (still
  `478c6c6`, only gitignored `vendor/`); `/home/beausimensen/Code/wip` is
  untouched at `169fbbf3`.
- Post-run verification (2026-12-02, after all three runs):
  `psql -l | grep wip_conformance` → **no databases**;
  `pgrep -af "php -S"` → **no processes**; `ls -d
  /tmp/wip-conformance-cloud-*` → **no tempdirs**. See §7 for one
  pre-existing orphan from an earlier failed run, cleaned during
  verification.

## 6. Harness integrity

The adapter/recorder records responses **verbatim** — nothing rewrites
wire data to hide divergence:

- `internal/runner/client.go:57-105` (`Client.Do`): the exact request
  body bytes sent and the raw `io.ReadAll` response body are handed to
  the recorder unmodified; transport failures are recorded as `error`
  steps, not contract verdicts.
- `internal/runner/evidence.go:254-282` (`Recorder.message`):
  `body_sha256`/`body_bytes` are computed on the **wire bytes before any
  redaction** (§5.3), then `secrets.redactBody` performs byte-level
  substitution of known secret values only — every non-secret byte,
  including `source` strings and JSON escapes, remains wire-identical.
  No JSON parse-and-reserialize path exists for stored bodies except the
  flagged `redaction_projection` fallback, which none of these runs
  triggered.
- Assertions observe raw status/headers/body via `cases.Session`
  helpers; the failing byte comparisons in §3 are sha256/length checks
  against the submitted fixture bytes — the harness cannot have produced
  the 634→633 trim itself (fixtures load as raw `[]byte`,
  `internal/cases/session.go:82`; `data/v1` integrity is sha256-verified
  at load).
- The §5.4 self-check ran per run: `secrets_leak: false` in all three
  `summary.json` files.

## 7. Anomalies and cleanup notes

- **Pre-existing orphan (not from this step's runs):** an earlier
  same-day run `20261202T080652Z-cloud-baseline-30c0ad7f` ended
  `INCOMPLETE` with `start_error` — `php artisan migrate` failed with
  `Call to undefined function Laravel\Pao\filter_var()`
  (environment/PHP-extension issue, transient; all three step-06 runs
  migrated cleanly). Because `adapter.Start` failed **after** `createdb`
  but before `Stop`, it leaked `wip_conformance_20261202t080652z-30c0ad7f`
  and `/tmp/wip-conformance-cloud-1424830982`. Both were dropped/removed
  during this step's cleanup verification; no step-06 run leaked
  anything. **Minor harness robustness gap worth noting:** the adapter's
  `Start` failure path does not clean up a DB/tempdir it already
  created — a fix candidate for a later step (out of scope here; adapter
  code was not modified per step rules).
- No other surprises: no port collisions, no DB leftovers from the
  step-06 runs, no flakes observed. All three runs started at
  `2026-12-02T08:37:13Z` and ran in parallel (~4s / ~37s / ~28s).

## 8. Verdict

**Suite verdict: FAIL** — driven **solely** by
`feedblob.exchange.source-byte-fidelity` (1 of 21 cases). Per the
step-06 acceptance this is a material unresolved divergence-equivalent
(fail verdict) that **blocks the contract-phase exit** until resolved or
explicitly waived per §6.2. All other 20 cases pass on both positive and
negative controls; evidence is complete, secret-clean, and reproducible
from the pinned revisions in §1.

## 9. December 3 local correction and acceptance reconciliation

**Disposition: resolved for the tested local candidate.** Cloud at
`478c6c6b180361a211568356f21ffda03e848dc7` plus the subsequently committed change
`$middleware->trimStrings(except: ['changes.*.source']);` in
`bootstrap/app.php` preserves the source string before validation/storage.
The existing `tests/Feature/ExchangeTest.php` additionally checks padded
sources, exact replay/download, a whitespace-only conflicting retry and
ordinary organization-name trimming. No fixture assertions, profile
requirements, historical records or database schema were changed.

Candidate identity (SHA-256 of file contents):

- `bootstrap/app.php`: `c912a1d0a833d809b67769e136e1dfdf7ea25fc12964f764e17624bd34a9f8a6`
- `tests/Feature/ExchangeTest.php`: `afb780041992ad0cbed8df2f0ca95256164ad2b4337c3638ad62ba0b4ae1cec9`
- Cloud patch: `e07a8debf8fc68c57d1df57221be01ae404fd3c34f629659f4f4c7472875c778`

The unchanged conformance case and extended Cloud regression failed before
the fix and passed afterward. Initial reproduction used the older local
Cloud checkout `50b4aa2`; its affected bootstrap/controller/test files were
identical to the baseline above. Final runs below used that baseline plus
exactly the two modified files, fixtures at Wip Server
`7894b54e656a518f1719214c9e18d50bb041c908`, unchanged Wip client
`169fbbf3aeb4e16830591050b8007fc1403b6bc3`, Go 1.24.10, PHP 8.5.13,
locked Laravel 13.42.0 and disposable PostgreSQL 17.12 with UTF-8.

| Final package | Verdict | Run ID |
|---|---|---|
| Smoke | PASS | `20261203t140616z-9f5ae606` |
| Authentication lifecycle, including web-flow evidence | PASS, 12 records | `20261203t140851z-ccd74796` |
| Feed/blob, including `feedblob.exchange.source-byte-fidelity` | PASS, 11 cases | `20261203t140648z-6be072d7` |
| Unchanged-client journeys, including two-client sync/watch | PASS, 12 records | `20261203t140708z-ebf67c17` |

Packages ran with `go test -count=1 -timeout=10m` against a local-only
descriptor pinned to the Cloud baseline above. Each final summary reports
zero open divergences and `secrets_leak: false`; each target reports
`revision_match: true` and the two modified files. Authentication was rerun
with the canonical evidence layout to include all parallel web-flow records.
The full Cloud `php vendor/bin/phpunit` run passed 113 tests / 1,219
assertions; fixture/runner unit checks, Pint and `git diff --check` passed.

**Review:** independent read-only review found no blocking correctness,
security or regression findings. Installed Laravel's dotted-key wildcard
exception preserves only the matching source field, existing validation
and strict retry comparison remain active, and ordinary trimming remains.
Optional additional PHP edge-case tests were not required for acceptance;
the unchanged conformance case also tests canonical-first/padded-retry.

**Limits:** an earlier concurrent Cloud run missed an existing blob-deadline
wall-clock bound (0.877 seconds versus 0.8); the serial full run passed
unchanged. Its cause is not established. Test setup failures from SQL_ASCII
and temporary client credentials beneath a checkout were corrected without
product workarounds. Previously trimmed source bytes cannot be reconstructed
by this patch; retrying their original padded source now correctly conflicts
with the stored row. Existing feed history was not rewritten or audited.

**Acceptance and delivery:** the previously blocking behavior now has passing
local evidence without a waiver. This does not retroactively justify the
December 2 Done transition, certify an unpatched server or resolve the
separate harness follow-ups in the [conformance harness gaps](../implementation/conformance-harness-gaps.md). The correction is
now committed and pushed to main as
[`f8a67b3`](https://github.com/procrastivity/wip-cloud/commit/f8a67b332d31fb7fdacdd80e14223849f1c44293).
Beau authorized the push with its automatic deployment consequence;
deployment completion is not verified here. The tested file hashes above
match the committed files. A local Matter finding records this
reconciliation without reopening/finishing nodes or starting a dispatch;
it is not yet synced to Cloud. This reconciliation accompanies the authorized
documentation push. Any re-pin to a released fixing revision remains a
separate action; no live conformance rerun is implied.

Evidence, descriptor, logs and patch are retained in this planning Orb at
`/home/user/workspace/repo/.amp/in/orb-backup/source-fidelity/` (final
directories: `final-smoke`, `final-authlifecycle-canonical`, `final-feedblob`,
`final-clientjourneys`). The human-readable ongoing record is
[Self-hosted Wip compatibility](https://ampcode.com/artifacts/self-hosted-wip-compatibility-37dfe59c-458b-4ee8-b31e-5218c289ec25).
