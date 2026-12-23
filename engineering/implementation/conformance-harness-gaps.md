# Conformance harness gaps

**Date**: 2026-12-23

**Status**: open

---

These are harness-quality gaps in the `contract/fixtures` conformance suite. They
came from the verifier findings of the `wip-server-contract` matter (steps 07 and
08, re-checked at step 09). None affected the step-09 verdicts. They do not change
what the contract requires, only how strictly the harness asserts it. Fix them
with the Server adapter work, and fix the `wantExact` reclassification before
trusting a Server `FAIL` or `DIVERGENT` verdict at face value.

File paths are relative to `contract/fixtures`. Line numbers were verified
against the tree on 2026-12-02. On 2026-12-23 each gap below still matched the
code.

## `wantExact` → correct-envelope reclassification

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

## Watch canceled-cycle exclusion is cycle-level, not reason-level

`syncwatch_test.go:756-758`: `if !rec.Canceled { failedRepos += rec.Failed }`
excludes **all** repo failures in any cycle marked `canceled` — but the
justification (comment :751-755) only covers the in-flight attempt that
SIGTERM interrupted (context error). A genuine contract-reason failure in
the same cycle would be masked. Fix: filter by the repo outcome's `reason`
(context/canceled), not the cycle flag.

## Step-08 cases lack `clientRevisionAssert` under `-run` isolation

`clientRevisionAssert` (`harness.go:323-328`) is called only in the two
step-07 cases (`clientjourneys_test.go:233`, `:432`). The four step-08
cases in `syncwatch_test.go` (`TestClientSyncTwoClientConvergence` :233,
`TestClientSyncAsymmetricHistory` :470, `TestClientSyncDeniedAccess` :557,
`TestClientSyncWatchLiveFeed` :679) never assert the built client's
revision — so a `-run`-isolated sync-case run records no client-revision
evidence at all.

## Deferred-logout assert absent

The unchanged client's login flow defers `POST /logout` session cleanup
(`wip/internal/verbs/sync/auth.go:245` — `defer c.request("POST",
"/logout")`, errors ignored). Journeys count `/logout` in
`authFlowPaths` (`clientjourneys_test.go:91`) for retained-identity checks
but never attach a status assert to it (same "recorded, never asserted"
posture as `Session.Login`, `session.go:368-370`). If the deferred logout
ever fails server-side it is invisible to the suite.

## Conditional status asserts can silently skip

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

## `h.finish` ignores `t.Failed` for `.client.json` cosmetics

`Harness.finish` (`harness.go:98-103`) seals the parallel case record with
`h.cr.SetResult(h.worst, nil)` — the tracked assert verdicts only. It does
**not** fold `t.Failed()` the way `cases.Run`'s deferred finalize does
(`cr.FinalResult(t.Failed())`, `cases.go:424-426`). A `t.Fatalf` path that
recorded no fail assert (e.g. `RepoPath` errors, `wantExit`'s harness
`Fatalf`) leaves `.client.json` saying `pass` while the Go subtest failed —
the merged summary can then disagree with `go test`'s own result.

## `assertInboxIdentical` doesn't compare the `applied` column

`syncwatch_test.go:176-193` compares `Sequence` + `Envelope` between two
clients' `exchange_inbox` rows but not `Applied` — even though
`inboxRow.Applied` is selected (`storeinspect.go:61,67`) and
`assertInboxMatchesFeed` does check `Applied == 1` (:159). A divergence in
application state between converged clients would pass unnoticed.

## Denied-access case lacks a zero-partial-materialization assert

`TestClientSyncDeniedAccess` (`syncwatch_test.go:557-654`) proves denied
syncs exit non-zero and origins POSTs get 403/404 — but never inspects the
denied client's store afterward. There is no assert that the revoked
member's `exchange_inbox`/blob sidecar/`exchange_exports` gained **zero**
rows during the denied window (the "denied access must not partially
materialize" control). `c.inbox(t)`, `c.blobDir(t)`, `c.exportGroups(t)`
(`storeinspect.go`) are the inspection surface.

