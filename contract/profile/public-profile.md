# Wip Server public compatibility profile — password/manual-pair

Normative specification of the wire behavior a compatible `wip-server` must
satisfy for the **unchanged Wip client** (`github.com/procrastivity/wip`)
under the supported **password / manual-pair** profile.

Evidence base (all claims trace to these; this file adds no new client or
server claims):

- `client §n` → `contract/inventory/wip-client-journeys.md` (wip @
  `169fbbf3aeb4e16830591050b8007fc1403b6bc3`).
- `server §n` → `contract/inventory/wip-cloud-contracts.md` (wip-cloud @
  `478c6c6b180361a211568356f21ffda03e848dc7`).
- `README row n` → `contract/inventory/README.md` journey↔contract map.
- `plan` → accepted plan constraints in `.wip/generated/wip-server-contract/
  {brief,workplan}.md` (read-only snapshots).

## Normative language

- **REQUIRED** — the unchanged client hard-depends on this; violating it
  breaks a supported journey.
- **BASELINE** — observed wip-cloud behavior the client tolerates variation
  from; kept for conformance-fixture parity, not a client hard dependency.
- **INCIDENTAL** — representation the client ignores; non-normative.
- **EXCLUDED** — outside the supported profile (see §1.2).

---

## 1. Scope

### 1.1 Supported profile

Password credentials + manual pairing only. Accounts are provisioned
host-locally by the operator (`wip-server account create`), born verified;
the client only consumes already-verified accounts and has no registration,
email-verification, or password-reset journey (`client §11`, `client §15`;
`server §2.2`, `§2.4`, `§2.5`). Pairing is the manual `POST …/origins` +
`POST …/changes` exchange; there is no browser admin and no push channel
(`plan`; `client §9`, `§11`).

### 1.2 Exclusions carried from the accepted plan and client inventory

The following exist in wip-cloud but are **EXCLUDED** from the public wire
contract (`plan` v1 exclusions; `client §11`; `server §9`):

- Amp OIDC / workload-token exchange / link requests / Orb bootstrap
  (`/api/amp/*`, `/account/connections/amp*`) — `client §11`, `server §9`.
- Browser/public administration API — org/member/invitation endpoints,
  public signup, email invitations, reset delivery, SMTP — `plan`;
  `server §4.2`, `§4.4`–`§4.7`, `§9`.
- SSE / server watcher / push channel — none exists (`server §9`);
  `client §9` is pure client polling.
- S3/R2 or any second blob backend, cross-repo blob dedup, compression,
  chunking — `plan`; baseline blob store is per-repo (`server §8.2`).
- Quotas of any kind (user/org/storage); ACME / live certificate reload —
  `plan`.
- LDAP or other external identity; live-store forking — `plan`.
- Cloud server-state migration, automatic retained-binding retargeting,
  alternative-client semantics, server ownership election — `plan`.
- Non-wire exclusions (billing/subscriptions, replication/HA/multi-writer
  qualification, network-filesystem stores, online backup automation,
  automatic blob GC, SLA/universal capacity promises) — `plan`; they
  constrain implementation, not the wire contract.
- `GET /` banner, `GET /up` health, `GET /reset-password/{token}`, `HEAD`
  blob probe — no client journey (`client §11`, `server §1`, `§8.1`); a
  server MAY implement health endpoints for operators — not contract.
- Third-party tracker APIs, `wipd`/`wipdseed` daemon IPC — not wip-cloud
  traffic at all (`client §11`, `§12`).

---

## 2. Identity and access model

Stable principals the wire exposes (`server §10`; `plan`):

| Principal | Identity | Stability rule |
|---|---|---|
| Account (user) | numeric `id` returned by `GET /api/me` | MUST be stable for the life of the account; `account reset-password` MUST NOT change it (`plan`). MUST serialize as a JSON **number** — the client decodes `id` into `json.Number` (`client §2`, `§15`). |
| Personal access token | opaque bearer string issued by `POST /tokens` | Client stores and replays verbatim; format (`<id>\|<secret>` in baseline, `server §2.7`) is **INCIDENTAL** — the client never parses it (`client §1`, `§13`). |
| Organization | stable ID in list/detail JSON and URL paths | ULID in baseline (`server §4`); REQUIRED property is a stable, URL-path-safe single segment — see §8. `kind` ∈ `personal\|shared` (`server §4`). |
| Repo | stable ID under `{org}` | Same path-safety rule; scoped binding means a repo ID from another org MUST yield 404 (`server §5`, `§6.3`). |
| Origin / installation | client-generated UUID `installation_id` | Per-store, stable for the binding's life (`client §5`, `§6.1`); registered per `(repo_id, installation_id)` (`server §7.1`). |
| Creation key | client-generated UUID `creation_key` | Per pending create operation, stable across retries (`client §7`). |

Roles and access (`server §5`, `§7`; `plan`):

- Organization membership with `role ∈ {owner, member}`; a **personal**
  org has exactly one owner (its account). REQUIRED: `account create`
  MUST atomically provision the account's personal organization with the
  account as owner — baseline does this at registration
  (`server §2.2`, `§10`; `ProvisionPersonalOrganization`), and discovery
  (`client §4`) plus repo creation (`client §7`) both require an existing
  org.
- Repo access derives from org membership; there is no per-repo role.
  Any member MAY read the repo, its full changes feed (all origins), and
  its blobs, and MAY upload blobs and register origins
  (`server §6.1`–`§6.3`, `§7`, `§8.1`). Changes **upload** additionally
  requires the `(repo, installation)` origin to exist, be unrevoked, and
  belong to the caller (`server §7.3`).
  **REQUIRED:** every allowance baseline grants to `role=member` (read,
  feed, blobs, origin register, repo create) MUST hold for shared-org
  members — the plan preserves shared organizations, and a member
  account's sync journey breaks if these are owner-gated (§11.9).
- Client-interpreted **advisory ownership**: `creator_id`, `uploader_id`,
  and origin `user_id` are recorded and returned but the client does not
  enforce them (`server §6`, `§7.1`). The server MUST NOT invent ownership
  election or promotion — `plan` excludes "server ownership election".

Revocation semantics:

- Self-service: `DELETE /api/token` revokes only the current bearer
  (`client §3`, `server §3.2`); after revocation the token MUST fail with
  401 on every `/api/*` route (`server §3.2`; test `FoundationTest.php:
  232-235`).
- Operator recovery: `wip-server account reset-password` revokes all
  existing sessions and bearer tokens **without changing identity or
  access** — account ID, orgs, memberships, repos, origins, and feed
  content are untouched (`plan`). Clients recover by re-running the login
  journey (`client §1`) to obtain a fresh token.
- Origin revocation exists as an internal capability for recovery (no
  client journey — see §10); if exercised, uploads from that origin MUST
  fail 403 while feed reads continue (`server §7.2`).

---

## 3. Cross-cutting transport and authentication rules

The client has exactly two HTTP implementations (`client §0`):

- **`apiClient`** — JSON control plane. Every request sends
  `Accept: application/json`, `Content-Type: application/json`, and
  `Authorization: Bearer <token>` when a token is set; a cookie jar is
  installed **only** during the login flow (`client §0.1`, `§1`).
- **`ExchangeClient`** — same bearer/JSON policy for control calls;
  `application/octet-stream` with explicit `Content-Length` for blob
  bodies (`client §0.2`, `§6.4`).

REQUIRED transport invariants:

1. **No redirects.** Both clients set `CheckRedirect = ErrUseLastResponse`;
   a 3xx is a non-2xx failure (`client §0.1`, `§0.2`). Every contract
   endpoint MUST answer directly at its canonical path.
2. **Bearer-only `/api/*`.** Exchange and API calls carry no cookies and no
   CSRF headers; the server MUST NOT require session state on `/api/*`
   (baseline additionally accepts stateful session auth on `/api/*` —
   INCIDENTAL, `server §3`).
3. **Session surface is web-only.** Cookies matter only for
   `/login`, `/logout`, `/user/confirm-password`, `/tokens`,
   `/sanctum/csrf-cookie`. REQUIRED: the client's exact sequence —
   `GET /sanctum/csrf-cookie` (any 2xx — the client calls it
   unconditionally, so the endpoint MUST exist and answer 2xx; it MUST set
   an `XSRF-TOKEN` cookie **if** the Sanctum-style CSRF scheme is used —
   baseline 204 empty, `server §1`),
   then session-cookie-authenticated POSTs — MUST succeed (`client §1`;
   `server §1`, `§2.1`). The client echoes any cookie named `XSRF-TOKEN`
   as the `X-XSRF-TOKEN` header (`client §0.1`); that cookie name is
   REQUIRED, all others INCIDENTAL (`client §15`). A compatible server MAY
   omit CSRF entirely; any *other* CSRF scheme is incompatible because the
   client cannot satisfy it.
4. **Timeouts.** The client uses a single 30 s HTTP timeout for every
   request (`client §0.1`, `§9`). REQUIRED: no endpoint may rely on
   long-polling, streaming, or responses slower than the client's deadline;
   slow storage MUST surface as an error status (baseline: 503,
   `server §8`) so retry semantics apply.
5. **Error bodies.** The client classifies failures by HTTP status only;
   it does not parse error bodies (`client §0.1`, `§0.2`). REQUIRED:
   correct status classes (§4, §5); JSON error bodies are BASELINE
   (`server §1` conventions) and SHOULD be emitted for operability.
6. **Status-class contract.** The client branches on: any 2xx = success
   (except repo `DELETE` = exactly 204); 404 on blob GET = wait state;
   409/422 on repo create = definitive "no create"; `<500` non-2xx on repo
   delete = "not confirmed"; `≥500`/transport on repo delete = outcome
   unknown; every other non-2xx = error (`client §0.1`, `§6.4`, `§7`, `§8`).
   REQUIRED: the server MUST use status codes inside these classes
   consistently per endpoint; the exact code within a class is BASELINE
   unless noted.

---

## 4. Required wire surface — per journey

Classification: **R** = REQUIRED, **B** = BASELINE, **I** = INCIDENTAL,
**E** = EXCLUDED. Evidence column cites inventory sections, not file:line.

### Journeys 1–4 — session auth surface (`README rows 1–4`; `client §1`; `server §1`, `§2`)

One cookie-jar `apiClient` sequence (`client §1`); all web mutations need
the session cookie + CSRF (§3.3):

| Step | Endpoint | Contract | Class |
|---|---|---|---|
| 1 | `GET /sanctum/csrf-cookie` | Any 2xx; MUST cause an `XSRF-TOKEN` cookie to be set (baseline 204 empty, `server §1`) | R endpoint+cookie; status B |
| 2 | `POST /login` | `{"email","password"}` → any 2xx + session cookie; wrong creds → non-2xx (baseline 422; throttle → 429, `server §2.1`) | R |
| 3 | `POST /logout` | Deferred best-effort; errors ignored (`client §1`) | R-attempted / outcome I |
| 4 | `POST /user/confirm-password` | `{"password"}` → any 2xx; wrong → non-2xx (baseline 422, `server §2.6`) | R |
| 5 | `POST /tokens` | Session + verified + recent password-confirm; `{"name": string}` → any 2xx with JSON `{"token": "<nonempty>"}` (baseline 201, `server §2.7`); stale confirmation → 423 baseline | R; 423 window B |
| 6 | `GET /api/me` | Bearer → see J5 | R |

Notes: email lowercased before auth baseline → **B** (case-insensitive
lookup recommended); login throttle 5/min/email+IP baseline → **B**, any
throttle MUST surface as 429. Response bodies of steps 2–5 ignored → **I**
(`client §15`). The 3 h confirm window and 423 gate are baseline policy
(`server §2.6`–`§2.7`): the client always confirms immediately before
`/tokens`, so any reasonable window works, and a server MAY skip
enforcement entirely — but if it enforces, non-2xx MUST result (J2). Token
string format and `foundation` abilities are never client-visible → **I**;
issued tokens carry full access, no scope negotiation (`client §1`, `§15`).

### Journey 5 — `/api/me` identity pinning (`README row 5`; `client §2`; `server §3.1`)

`GET /api/me` with bearer → `200` JSON with `"id"` as a JSON **number**
(client decodes `json.Number`; empty/missing `id` is a client error,
`client §2`). All other fields are **I** — client reads only `id`. Invalid/
revoked token → non-2xx (baseline 401, `server §3`). REQUIRED: called
before every online operation; MUST be correct and cheap — it is the
revocation canary (`client §2`).

### Journey 6 — Token self-revocation (`README row 6`; `client §3`; `server §3.2`)

`DELETE /api/token` with the bearer → any 2xx (baseline 204); 401
tolerated as already-revoked (`client §3`). REQUIRED: revokes exactly the
presented token, nothing else. No list/revoke-others endpoint — **E**.

### Journeys 7–8 — discovery and manual pairing (`README rows 7–8`; `client §4`, `§5`; `server §4.1`, `§6.1`, `§6.3`, `§7.1`)

Base for repo-scoped calls: `{server}/api/organizations/{org}/repos/{repo}`.

| Endpoint | Contract | Class |
|---|---|---|
| `GET /api/organizations?page=N` | Paginator envelope: `data[]` + `next_page_url` **null-terminated**; client iterates `?page=1,2,…` itself, never follows the URL value (`client §0.3`, `§4`). Org `id` MUST be nonempty and URL-path-safe — client rejects `/ ? # % \` and whitespace (`client §4`). Page size server-chosen (baseline 15, `server §4.1`); `pivot`/extra fields **I**. | R shape; size B |
| `GET …/organizations/{org}/repos?page=N` | Same paginator contract; items consumed as `{id, name, remote_url}` (`client §4`); `remote_url` canonical `host/path` — baseline normalizes (`server §6.2`), client also normalizes before matching → **B** (§8). | R |
| `GET {repo}` | Pair revalidation: any 2xx **with any JSON-decodable body** (even `null`) (`client §5`, `§15`); repo JSON shape **I**. | R (2xx+JSON); shape I |
| `POST {repo}/origins` | `{"installation_id": "<uuid>"}` → any 2xx; idempotent — sent at pair time and at the start of **every** exchange pass (`client §6.1`). Baseline: same `(repo, installation)` re-POST by owning user → 200 echo; other-user or revoked origin → 403 (`server §7.1`). Member allowance REQUIRED (§11.9); 403-on-other-user B | R idempotent 2xx; member-R |

Both list endpoints and all repo-scoped routes are org-`view` gated:
non-member → 404 (`server §4.1`, `§6.1`, `§7.1`). REQUIRED: only orgs/
repos the account belongs to appear. Pairing failure retains the local
binding for retry — repeated `POST /origins` MUST be safe (§5.1).

### Journeys 9–10 — exchange upload and download (`README rows 9–10`; `client §6.2`, `§6.3`; `server §7.3`, `§7.4`)

**Upload** — `POST {repo}/changes`, body `{"changes": [<change>…]}`.
Per-change envelope (`client §6.2`):
`{"version": 1, "installation_id": <uuid>, "group_id": <ulid>,
"source_repo_id": <ulid>, "source": "<JSON-encoded string>"}`;
`sequence`/`uploader_id`/`received_at` are server-observed, never sent —
**I** inbound. Client batches ≤50 groups AND ≤1 MiB encoded JSON per POST
(transport targets; a single oversized group travels alone,
`client §6.2`) — REQUIRED: accept at least this; baseline imposes no
smaller cap (`server §7.3`).

| Aspect | Contract | Class |
|---|---|---|
| Success | Any 2xx = whole batch committed; body ignored (baseline `200 {"sequences":[…]}` — **I**, `server §7.3`, `client §6.2`) | R 2xx; body I |
| Atomicity | All-or-nothing: one invalid change rolls back all; no partial batch visible, no cursor gaps (`server §7.3`; `ExchangeTest.php:45-47`) | R |
| Origin precondition | `(repo_id, installation_id)` origin must exist, unrevoked, owned by caller → else 403 (`server §7.3`) | accept R; 403 B |
| Source validation | Baseline structurally validates decoded `source` → 422 (`server §7.3`). REQUIRED floor: accept **everything the unchanged client emits** (proven vs real Laravel, `client §14`); specific 422 rules **B** | accept R; rejects B |
| Conflicts | Same `(repo_id, installation_id, group_id)` + different `source`/`source_repo_id` → 409 (`server §7.3`) | R (§5.2) |

Non-member → 404; member not owning the origin → 403.

**Download** — `GET {repo}/changes?after=<int64>` →
`200 {"changes": […], "cursor": <int64>}`. REQUIRED feed semantics — the
client hard-validates every page (`client §6.3`):

- Per change: `version` == `1`; `sequence` == `after+1, after+2, …`
  contiguous, no gaps/repeats; `source` parses and satisfies the client's
  structural checks (`host == installation_id`, first action event id ==
  `group_id`, `derivative.parent == group_id` when present, every action's
  `event.repo == source_repo_id`).
- Page `cursor` == last change's `sequence`; empty page → `cursor ==
  after`, returned **only** when no `sequence > after` remains (a
  premature empty page silently truncates client history).
- `source` returned **byte-exact** as stored — mutation is a client hard
  error "committed feed changed" (`client §6.3`).
- Feed is repo-scoped: **every member reads all committed changes from
  all origins** (`server §7.4`). Committed content is immutable once
  served (§5.2).

Page size server-chosen (baseline 100, `server §7.4`) — **B**; client
loops until an empty page. `after` optional int ≥0 (negative → 422
baseline, **B**); `after=0` MUST return from the beginning.
`uploader_id`/`received_at` — **I**.

### Journeys 11–13 — blobs, repo creation, repo deletion (`README rows 11–13`; `client §6.4`, `§7`, `§8`; `server §8`, `§6.2`, `§6.5`, `§6.6`)

**Blobs** — base `{repo}/blobs/{digest}`; digest = 64-char lowercase hex
SHA-256 (client validates before URL placement, `client §6.4`).

| Call | Contract | Class |
|---|---|---|
| `PUT …/blobs/{digest}?length=N` | Raw `application/octet-stream` + explicit `Content-Length`; `length` = declared byte count, always sent. **200 and 201 both = stored**; idempotent replay. Baseline rejects: `length` outside `1..33554432` → 422; `Content-Length` or body >32 MiB → 413; body length ≠ `length` → 422; `sha256(body)` ≠ digest → 422; existing row with different `byte_length` → 409 (`server §8.1`). Storage failure → 503. | R accept≤32 MiB+verify+idempotent; reject codes B (§5.2, §6) |
| `GET …/blobs/{digest}` | `200` octet-stream bytes; optional `X-Blob-SHA256` — **if present MUST equal the digest** (client hard-errors otherwise, `client §0.2`); baseline always sends it (**B**). `404` = absent **or** unauthorized, indistinguishable — a wait state, never failure (`client §0.2`, `server §8.2`). Other non-200 → error; corrupt bytes → 503 baseline. | R (200 bytes, 404 wait); header B-when-present |

No `HEAD` probe in the client — **E** (baseline supports implicitly;
server MAY). Blobs are **per-repo**: `(repo_id, digest)` is the identity
(`server §8.2`) — REQUIRED (§6). Client PUTs a batch's blobs before its
`POST /changes` (`client §6.4`), but the server MUST NOT require blob
existence at upload time: receivers legitimately see `GET` 404 until the
origin's upload lands (`client §6.3` wait-state loop). Any org member MAY
upload blobs (`server §8.1`) — member allowance REQUIRED (§11.9).

**Repo creation** — `POST /api/organizations/{org}/repos`, body
`{"name", "slug", "remote_url"?, "creation_key": "<uuid>"}` (`client §7`).

| Outcome | Status (baseline) | Client treatment | Class |
|---|---|---|---|
| Created | 201 repo JSON, path-safe `id` | success → pair | R |
| Exact replay (same key + identical payload) | 200 existing repo | success | R (§5.1) |
| Same key + different payload | 409 | definitive "no create" | R (§5.2) |
| Slug taken | 409 (`server §6.2`) | definitive "no create" — client accepts 409 **or** 422 (`client §7`) | R-conflict; code B |
| Validation failure | 422 | definitive "no create" | B |
| Lost response / 5xx / transport | — | **outcome unknown**; pending record kept; identical payload+key retried (`client §7`) | R (§5.3) |

Comparison is on normalized `name`/`slug`/`remote_url` (`server §6.2`);
`creation_key` `required|uuid` — **B** format, R dedup semantics. Any
member MAY create (`server §6.2`) — member allowance REQUIRED (§11.9).
Prohibited fields
(`organization_id`, `creator_id`, `id`) → 422 baseline — **B**. Repo `id`
MUST pass `destinationID` path-safety (`client §7`).

**Repo deletion** — `GET {repo}/deletion` then `DELETE {repo}`.

| Call | Contract | Class |
|---|---|---|
| `GET …/deletion` | `200 {"repo": {"id": <must equal requested id>, …}, "changes": <int>, "origins": <int>, "blobs": <int>}` (baseline, `server §6.5`). REQUIRED: `repo.id` echo-match — mismatch is a client hard error (`client §8`); `changes`/`origins` counts consumed for preview (**R**-semantic; presence and accuracy REQUIRED — §11.2); `blobs` + extras **I**. 404 = absent **or** inaccessible — ambiguous by design. | R echo+counts; extras I |
| `DELETE {repo}` | **Exactly 204** — any other status incl. other 2xx = "outcome unconfirmed" (`client §0.1`, `§8`). Atomic delete of changes/origins/blobs + repo + best-effort bytes (`server §6.6`); post-delete all scoped routes → 404. `<500` non-2xx = "not confirmed"; `≥500`/transport = unknown → retry exact endpoint (`client §8`). | R |

Owner-gated authorization — §9. Repeat-delete ambiguity — §5.3.

### Journeys 14–15 — watch/polling and onboarding (`README rows 14–15`; `client §9`, `§10`; no new server surface)

**J14** is pure client polling — **no push/SSE/websocket/long-poll
endpoint exists or may be required** (`client §9`, `§11`; `server §9`).
Each cycle re-runs `GET /api/me` plus the full J9/J10 exchange per bound
repo (`client §9`). REQUIRED consequence: sustain that cadence — per-cycle
`/api/me` + per-repo calls — without throttling that breaks it (§11.5);
per-request deadline is the client's 30 s.

**J15** (`wip init` onboarding) is a composite of J5, J7–J9, J12 —
discovery → match → pair → optional create → first sync; zero network when
unconfigured (`client §10`). No additional endpoints; REQUIRED: all
underlying journeys behave identically when interleaved across multiple
connections, each preceded by its own `GET /api/me`.

---

## 5. Retry and outcome semantics

This section is the core compatibility contract: which replays MUST be
accepted identically, which MUST conflict explicitly, and which outcomes
the client treats as definitive vs unknown.

### 5.1 Exact retry — idempotent replays that MUST succeed identically

| Identity | Rule | Evidence |
|---|---|---|
| `creation_key` + identical payload | Return the already-created repo (any 2xx; baseline 200 replay vs 201 create); MUST NOT create a duplicate, MUST NOT conflict | `client §7`; `server §6.2` |
| `(installation_id, group_id)` + identical `source`/`source_repo_id` | Return the existing `sequence`(s); no new rows, no sequence advance, no feed duplication | `client §6.2`; `server §7.3` |
| `(repo_id, digest)` + identical bytes/`length` | Success (200/201); verified bytes never overwritten; replay is free | `client §6.4`; `server §8.1` |
| `(repo_id, installation_id)` origin re-POST | Same owning user, unrevoked → success echo; sent every pass | `client §6.1`; `server §7.1` |
| Changes-feed re-download | Identical committed envelope re-delivered is deduped client-side; pages must be re-fetchable via `?after=` at any cursor | `client §6.3` |
| Repo delete retry (pre-commit failure) | `<500` non-2xx left the repo intact → whole preview+delete flow safely re-runnable | `client §8` |

### 5.2 Conflicting retry — same identity, different payload → explicit conflict

Same key/identity with **different** bytes or metadata MUST produce an
explicit conflict status (409 class), NEVER silent acceptance,
divergence, or a second object (`client §6.2`, `§7`; `server §6.2`,
`§7.3`, `§8.1`):

| Identity | Conflict | Baseline status |
|---|---|---|
| `creation_key` + different `name`/`slug`/`remote_url` | 409 "key already used with different metadata" | 409 |
| Slug taken by a different repo | 409 "slug already in use" (client also accepts 422 as definitive) | 409 |
| `(repo_id, installation_id, group_id)` + different `source` or `source_repo_id` | 409 "immutable source identity reused" | 409 |
| `(repo_id, digest)` + different declared `byte_length` | 409 "immutable blob identity reused" | 409 |
| Blob body length ≠ declared `length`, or `sha256(body)` ≠ digest | 422 (non-2xx rejection class; client treats all non-2xx identically) | 422 |
| `POST /origins` for `(repo, installation)` owned by another user or revoked | 403 | 403 |

Note on blob conflicts: because the digest IS the SHA-256 of the bytes,
"same digest, different bytes" is computationally impossible; the only
reachable blob conflicts are the `byte_length` mismatch (409) and
length/digest mismatches (422). The server MUST still verify
`sha256(body) == digest` before commit — see §6.

### 5.3 Accepted vs uncertain outcomes — per journey

| Journey | Definitive success | Definitive failure (client aborts/errors) | Uncertain — outcome unknown, retry the EXACT same request |
|---|---|---|---|
| J1 login | any 2xx (+session cookie) | non-2xx (bad creds, throttle) | transport/timeout → user re-runs; no server state to reconcile |
| J3 `POST /tokens` | 2xx + `token` | non-2xx (401/403/422/423) | **Non-idempotent**: lost response may leave a live token the client never received and cannot revoke (§11.4); if token WAS received, `cleanupLogin` → `DELETE /api/token` (`client §1`) |
| J5 `/api/me` | 200 + numeric `id` | non-2xx → error (401 tolerated only in narrow logout paths, `client §3`) | transport → retry next operation |
| J6 `DELETE /api/token` | any 2xx | non-2xx other than tolerated 401 | transport → credential retained; next call surfaces truth |
| J7 discovery | 2xx pages, null-terminated | non-2xx → error | transport → retry next invocation |
| J8 pair (`GET repo`, `POST origins`) | any 2xx | non-2xx → abort; local binding retained, retry-safe (`client §5`) | transport → identical retry next pass |
| J9 `POST /changes` | any 2xx = committed | **none distinguished** — every non-2xx leaves batch unacked, replayed verbatim next pass (`client §6.2`); 409/422 "poison" batch replays indefinitely (no dead-letter) | lost response → exact cached envelope resent; dedup (§5.1) makes safe |
| J10 `GET /changes` | 200 page satisfying §4/J10 invariants | non-2xx → pass aborts, retried next cycle | transport → same; cursor semantics make partial progress safe |
| J11 `PUT blobs` | 200/201 | non-2xx → `ExchangeBlobError`, retried next pass | lost response → identical PUT retried; idempotent (§5.1) |
| J11 `GET blobs` | 200 bytes (+optional verified header) | non-200/404 → error | 404 is NOT failure — indefinite wait state while origin uploads (`client §6.3`) |
| J12 repo create | 2xx (201 new / 200 replay) | **422 or 409 = definitive "no create"** → pending record removed (`client §7`) | any other non-2xx/5xx/transport → **outcome unknown**; pending kept; next `wip init` re-POSTs byte-identical payload + same `creation_key` |
| J13 deletion preview | 2xx + `repo.id` echo | any error → "preview unavailable"; 404 ambiguous absent-vs-inaccessible (`client §8`) | transport → re-run |
| J13 repo `DELETE` | **exactly 204** | `<500` non-2xx → "deletion not confirmed" (definitive failure; flow re-runnable) | `≥500`/transport → **outcome unknown**; retry exact endpoint, never discover replacement by slug (`client §8`) |

**Repeat-delete ambiguity (documented, not a defect):** if `DELETE`
succeeds but the response is lost, the client's mandated retry hits a
repo that no longer exists → scoped binding yields 404 (<500) → "not
confirmed", and the preview yields 404 "absent or inaccessible". This is
inherent to baseline semantics (`server §6.6` post-delete 404) and the
client documents the ambiguity (`client §8`); a compatible server MUST
NOT paper over it with non-baseline responses (§11.3).

---

## 6. Durable-byte invariants

1. **32 MiB exact blob limit.** The client admits/emits blobs with
   `byte_len ≤ 32 << 20 = 33554432` and never PUTs larger (`client §6.4`);
   it bounds GET reads at 32 MiB+1. REQUIRED: the server MUST accept a
   blob of **exactly 33554432 bytes** (declared `length` and actual body
   both at the boundary) and MUST reject anything above — non-2xx (413
   baseline for oversize; 422 for declared-length violations,
   `server §8.1`; `length` rule `1..33554432`). No compression or chunked
   reassembly (`plan`).
2. **Server-side SHA-256 verification before commit.** REQUIRED: the
   server MUST verify `sha256(body) == digest` AND `strlen(body) ==
   length` before making bytes visible/committed (`server §8.1`); the
   client independently re-verifies digest, length, and the optional
   `X-Blob-SHA256` header on every GET (`client §6.4`). Verified bytes
   MUST NOT be overwritten by later PUTs (`server §8.1` `:64-76`).
3. **Per-repo blob namespace.** `(repo_id, digest)` is the storage
   identity; storage path `blobs/{repo_id}/{digest}` baseline
   (`server §8.1`); cross-repo dedup is an accepted exclusion (`plan`).
   REQUIRED: a digest uploaded to repo A MUST be invisible (404) under
   repo B until independently uploaded there (`server §8.2`,
   `BlobTest.php:324-342`).
4. **Atomic batch publication.** `POST /changes` is all-or-nothing: no
   subset of a batch may appear in the feed, and committed `sequence`
   values MUST be contiguous per repo with no gaps and no cursor gaps
   (`server §7.3`; `client §6.3` validation). REQUIRED.
5. **Unknown-source retention.** The feed MUST retain and serve every
   committed change to every member regardless of which origin or
   account uploaded it (`server §7.4`), including sources whose inner
   `version` or content the server does not understand — the inner
   version is opaque to the transport (`server §7.3`; `ExchangeTest.php:
   79-128`). REQUIRED: store and return `source` verbatim; never drop,
   rewrite, or reject retained history for being "unknown".
6. **Committed-cursor semantics.** `repos.exchange_sequence`-style
   per-repo monotonic counter: first sequence is 1 (baseline
   `exchange_sequence` default 0, pre-increment, `server §7`); `cursor`
   on a page MUST equal the last returned `sequence`, and an empty page
   MUST echo `after` (`client §6.3`; `server §7.4`). REQUIRED.
7. **Byte-exact source strings.** The `source` field is a JSON-encoded
   **string**, not an object (`client §6.2`); it MUST round-trip
   byte-identically through store → feed → client. Any reformatting,
   re-encoding, key reordering inside the string, or unicode
   normalization is a contract violation detectable by the client
   (`client §6.3` "committed feed changed"). REQUIRED.

---

## 7. JSON semantics — semantic fields vs exact strings vs incidental

### 7.1 Semantic JSON fields (MUST carry correct values)

| Field | Where | Rule |
|---|---|---|
| `id` | `/api/me` | JSON **number**, stable (§2) |
| `id`, `name`, `remote_url` | org/repo list + repo JSON | `id` path-safe stable; `remote_url` host/path canonical (B normalization, §8) |
| `kind` | org JSON | `personal`/`shared` enum (client does not read it — presence B, value I) |
| `data`, `next_page_url` | paginator envelope | `data` array REQUIRED; `next_page_url` null/non-null termination REQUIRED; its non-null **value** never followed — I (`client §0.3`) |
| `installation_id`, `group_id`, `source_repo_id`, `version` | change envelope | `version` MUST be `1` both directions (client hardcodes upload, validates download); ids per §8 |
| `sequence`, `cursor` | feed pages | contiguous ints per §4/J10, §6.6 |
| `sequences` | `POST /changes` response | aligned to input order — baseline; body I to client (`server §7.3`) |
| `token` | `POST /tokens` response | nonempty opaque string |
| `repo.id`, `changes`, `origins` | deletion preview | echo-match + accurate counts (§4/J13) |
| `digest`, `byte_length` | blob PUT response | informational; client ignores body (`client §6.4`) — I |
| `slug`, `name`, `creation_key`, `remote_url` | repo create request | per §4/J12 |

### 7.2 Source strings that MUST round-trip exactly

`changes[].source` (upload and download) — an opaque JSON-encoded
string preserved byte-exact (§6.7). Everything inside it — inner
`version` marker, `host`, `actions[]`, `event` columns, `payload` — is
semantic **to the client**, not to the transport: the server validates
structure (baseline rules, §4/J9) but MUST NOT rewrite, normalize, or
re-serialize the string. This is the single most important
representation invariant in the profile.

### 7.3 Incidental representation (explicitly non-normative)

JSON object key order; insignificant whitespace; timestamp formats
(`received_at`, `created_at`); presence of extra fields anywhere (client
ignores unknown fields — deletion-preview `blobs`, org `pivot`,
`personal_organization`, paginator metadata); `next_page_url` non-null
value; token string format; cookie names other than `XSRF-TOKEN`;
session-cookie names/mechanics beyond the login sequence; response
bodies of `/login`, `/logout`, `/user/confirm-password`, `POST
/changes`, `POST /origins`, blob PUT; `uploader_id`/`received_at`
presence in feed items. A server MAY add fields; it MUST NOT remove or
rename the semantic fields above.

---

## 8. Namespace and version rules

| Rule | Status | Evidence |
|---|---|---|
| Account/org/repo/origin/event IDs stable and unique for server lifetime | R | `server §10`; `plan` |
| IDs interpolated into URL paths MUST be single path-safe segments (no `/ ? # % \` or whitespace) — client `destinationID` rejects violators (`client §4`, `§5`, `§7`) | R (property); ULID **format** B (`server §4`, `§6`) |
| `installation_id`, `creation_key` are UUIDs client-side; server format validation (`required|uuid`) is B — dedup semantics are R | B format / R semantics | `client §5`, `§7`; `server §6.2`, `§7.1`, `§7.3` |
| `group_id`, event IDs, `source_repo_id` are Crockford-base32 ULIDs; server validates format and group integrity (unique event IDs, causation chain, correlation == group_id, repo == source_repo_id) → 422 baseline | B strictness / R acceptance of client output | `client §6.2`; `server §7.3` |
| Per-repo `exchange_sequence` monotonic, contiguous from 1; replayed groups return their original sequence | R | `client §6.3`; `server §7` |
| Envelope `version` == `1` on upload and download | R | `client §6.2`, `§6.3`; `server §7.3`, `§7.4` |
| Inner `source.version` marker: client export stamps `1`, accepts absent/0/1 inbound (`client §6.2` `:44-49`, `:455`); server treats as opaque integer — any int incl. future versions accepted and preserved verbatim (`server §7.3` `:519-520`). REQUIRED: preserve verbatim inside the opaque string and never rewrite it; accept-any-int breadth is B — only version-1-stamping clients upload in this profile, and receivers retain unknown versions rather than error | R (preserve/never-rewrite); int-acceptance B | both above |
| `remote_url` normalized to `host/path` (lowercase host, strip scheme/userinfo/`.git`/trailing slash/default ports) | B — client normalizes server-supplied values before matching (`client §4` `onboarding.go:257-265`), so unnormalized storage still matches, but baseline parity aids fixtures | `server §6.2` |
| `slug` regex `^[a-z0-9]+(?:-[a-z0-9]+)*$`, ≤255 | B — client only emits compliant slugs (`client §7`) | `server §6.2` |
| `remote_url` ≤2048 chars, nullable/omitted | B | `server §6.2`; `client §7` omitempty |

---

## 9. Owner-only lifecycle safeguards

REQUIRED invariants (`server §5`, `§6.5`, `§6.6`; `plan`):

| Resource / operation | Personal org | Shared org | Evidence |
|---|---|---|---|
| Repo delete (preview + DELETE) | personal owner only (org `view` = owner) | `role=owner` only (org `manage`) | `server §5` `RepoPolicy`, `§6.5`, `§6.6`; `client §8` |
| Repo create | any member (baseline; personal org ⇒ owner only in practice) | any member | `server §6.2` |
| Repo rename (`PATCH`) | — | any member baseline, but **E** from public wire (§10) | `server §6.4`; `client §11` |
| Org manage (rename etc.) | n/a | `role=owner` only | `server §4.4` — admin-internal (§10) |
| Member demote/remove | n/a | owner only; demoting/removing the **last owner → 409** | `server §4.6`, `§4.7` — admin-internal (§10) |
| Origin register | member becomes origin owner for that `(repo, installation)` | same | `server §7.1` |
| Origin revoke | origin owner or org owner | same | `server §7.2` — admin-internal (§10) |

**404-vs-403 convention (REQUIRED for conformance):** requests by
non-members and cross-tenant IDs MUST yield **404** (policies deny as
not-found); authenticated members lacking the required role MUST yield
**403** (`server §5`; `FoundationTest.php:515-559`). The client itself
only branches on 2xx/non-2xx/status-class (§3.6) — e.g., deletion-preview
404 is deliberately ambiguous "absent or inaccessible" (`client §8`) —
but shared fixtures assert the baseline convention, so wip-server MUST
reproduce it on every org/repo-scoped route.

**Last-owner protection** and **org-manage owner-only** have no public
wire endpoints in this profile; they are REQUIRED as invariants of the
administration layer (§10) wherever membership mutation exists.

---

## 10. Administration boundary

Per the accepted plan, live administration is a **host-local,
owner-private Unix socket in the same executable**, used directly or over
SSH — explicitly NOT public HTTP (`plan`: "Host-local live administration
uses an owner-private Unix socket"; v1 exclusion "browser/public
administration API").

**Excluded from the public wire contract** (no client journey —
`client §11` verified by grep; `server §9`; `README` "no client journey"
list):

| Cloud endpoint(s) | Disposition | Underlying capability the server still needs |
|---|---|---|
| `POST /register`, `POST /forgot-password`, `POST /reset-password`, `GET /reset-password/{token}`, `GET /email/verify*`, `POST /email/verification-notification`, `PUT /user/password` | E — account lifecycle is `wip-server account create` / `account reset-password` | Account provisioning (born-verified, personal org atomic — §2), credential reset that revokes sessions+tokens without changing identity/access (`plan`) |
| `POST /api/organizations`, `GET/PATCH /api/organizations/{org}`, `…/members*`, `…/invitations*`, `POST /api/invitations/accept` | E — org/member/invitation admin | Membership provisioning for shared orgs (operator-driven; no email delivery in v1), role storage/enforcement read by wire authz (§9), last-owner protection (§9) |
| `PATCH /api/organizations/{org}/repos/{repo}` | E — repo rename/edit | Optional `wip-server repo …` admin capability (`plan` command family) |
| `DELETE …/repos/{repo}/origins/{installation}` | E — origin revocation | Internal revocation capability for recovery: set `revoked_at`-equivalent so uploads → 403 while reads continue (`server §7.2`); re-registration semantics decided at §11.6 |
| `GET /api/organizations/{org}` (show), `GET …/members` | No client journey | Read-only conveniences; members list leaks full user records incl. `email` via `BelongsToMany::paginate` widening (`server §4.5`) — a quirk consciously **not** replicated; member PII MUST NOT be exposed publicly (§11.7) |
| `GET /`, `GET /up`, `HEAD` blob, `GET /reset-password/{token}` | E/I — ops conveniences, MAY exist | Health checks for the operator's own use; never contract |

The required public HTTP surface is therefore the journeys in §4:
session auth (csrf-cookie, login, logout, confirm-password, tokens),
`/api/me`, `DELETE /api/token`, org/repo discovery, repo show, origins
POST, changes GET/POST, blobs GET/PUT, repo create, deletion preview,
repo DELETE (plus the §11.7 MAY-exposed org show). Everything else is
excluded or incidental.

**Contradiction check:** none found — the client never calls the excluded
endpoints (`client §11` grep-verified), the plan excludes public
administration, and membership/role *enforcement* (not the admin
endpoints) is what the wire consumes (`README` cross-cutting note;
`server §5`). Shared-org membership arises only through the admin layer
in v1, matching the "no public signup/email delivery" exclusion.

---

## 11. Resolved questions and deferred items

The draft flagged eight questions; orchestrator decisions are recorded
below with rationale. None change the REQUIRED/BASELINE/INCIDENTAL
classifications in §4–§10.

1. **Exact success status codes per endpoint — DECIDED: mirror baseline.**
   Each endpoint emits the baseline's specific 2xx (201 create/replay
   distinctions, 200 echoes, 204 deletes). Zero client cost (any 2xx
   accepted), keeps shared fixtures aligned with Cloud, and makes
   baseline-vs-server diffs meaningful. Fixtures pin baseline codes.
2. **Deletion-preview counts — DECIDED: required and accurate.** `repo.id`
   echo-match stays REQUIRED; `changes`/`origins` counts MUST be present
   and accurate (they are the point of the preview); `blobs` and other
   extras remain INCIDENTAL.
3. **Repeat `DELETE` after lost-but-successful delete — DECIDED: baseline
   404.** The scoped binding yields 404 on the deleted repo; the client
   reports "not confirmed"/"absent or inaccessible" — an ambiguity the
   client itself documents (`client §8`). A compatible server MUST NOT
   diverge with an idempotent 204: shared fixtures must assert identical
   behavior against Cloud and wip-server. Recorded as a known baseline
   wart, not a defect to fix unilaterally.
4. **`POST /tokens` non-idempotent — DECIDED: accept + document.** A lost
   issuance response can orphan a PAT the client never received. Recovery
   is `account reset-password` (revokes all sessions+tokens without
   changing identity/access, `plan`). Dedup-by-(user,name) would be a
   non-baseline invention — rejected.
5. **Rate-limit policy — DECIDED: 429-or-nothing, watch-safe.** Any
   throttle MUST surface as 429 and MUST be sized so `watch --all`
   polling (steady per-repo `/api/me` + exchange traffic, `client §9`)
   is never starved. Exact numbers are server policy, not contract;
   fixtures assert only that throttling, if present, is 429.
6. **Origin revocation recovery — DECIDED: revocation marker + admin
   restore path.** Admin revocation MUST make that origin's uploads fail
   (403) while feed reads continue (baseline `server §7.2`). The admin
   surface MUST also provide a restore path such that the client's next
   idempotent `POST /origins` (same `installation_id`, sent every pass)
   succeeds again — whether by clearing the marker or re-registering is
   an implementation detail for `wip-server-foundation` (baseline's
   delete-row option is unsafe under the `repo_changes` FK). Whether
   client re-pair mints a new `installation_id` remains a client-side
   question to verify during fixture work; the wire requirement above
   holds either way.
7. **Read-only org/member endpoints — DECIDED: members list MUST NOT be
   public; org show MAY be.** `GET …/members` leaks full user records
   incl. `email` (`server §4.5`) — that quirk is consciously not
   replicated and the endpoint stays off the public API (admin socket
   covers operational needs). `GET /api/organizations/{org}` MAY be
   exposed read-only (no PII beyond list fields) but is not required.
8. **Session mechanism — DECIDED: observable wire behavior only.** The
   profile constrains the login sequence's observable behavior (cookie
   round-trip, `XSRF-TOKEN` → `X-XSRF-TOKEN` echo, §3.3), not the
   mechanism. A server MAY use any session/CSRF implementation
   satisfying it, including none where the client cannot tell. Fixtures
   must not over-pin cookie names beyond `XSRF-TOKEN`.
9. **Member allowances — DECIDED: REQUIRED for shared-org members.**
   Every allowance baseline grants `role=member` (repo read, feed read,
   blob GET/PUT, origin register, repo create) is REQUIRED, not
   BASELINE: the plan preserves shared organizations, and the client has
   no role concept — a non-owner member's sync journey fails outright
   (blob PUT error aborts the pass; repo create 403 becomes an infinite
   unknown-outcome pending retry) if these are owner-gated. Added during
   verification review; reflected in §2 and §4.
10. **`/api/me` `id` as JSON number — DECIDED: REQUIRED.** The client
    decodes `id` into `json.Number`; whether a quoted numeric string also
    decodes was an inventory UNRESOLVED. Resolved conservatively: emit a
    JSON number (baseline does), so account IDs MUST serialize as
    numbers. Non-blocking; recorded for traceability.

**Deferred to later stages/matters** (not contract questions):

- Exact throttle numbers, session lifetimes, token TTL policy —
  `wip-server-foundation` implementation choices within §3/§11.5 bounds.
- Admin socket protocol, `wip-server` command surface, storage layout —
  `wip-server-foundation` and later matters.
- Whether fixtures pin baseline-specific codes vs status classes —
  step-03/step-04 conformance-design decision, guided by §11.1.

---

## Appendix — evidence index

| Profile section | Primary evidence |
|---|---|
| §1 scope/exclusions | `plan` brief+workplan; `client §11`, `§15`; `server §9` |
| §2 identity/access | `server §3`–`§5`, `§10`; `client §2`–`§5`, `§13`; `plan` |
| §3 transport | `client §0`; `server §1`, `§3` |
| §4 journeys 1–15 | `README` rows 1–15; `client §1`–`§10`; `server §1`–`§8` |
| §5 retry/outcomes | `client §1`, `§5`–`§8`; `server §6.2`, `§6.5`–`§6.6`, `§7.1`–`§7.4`, `§8.1` |
| §6 durable bytes | `client §6.3`–`§6.4`; `server §7`, `§8`; `plan` (32 MiB, no dedup/compression) |
| §7 JSON semantics | `client §0.3`, `§6.2`–`§6.3`, `§15`; `server §4.1`, `§6`, `§7.4` |
| §8 namespaces/versions | `client §4`–`§7`; `server §4`, `§6.2`, `§7`, `§10` |
| §9 lifecycle safeguards | `server §4.4`–`§4.7`, `§5`, `§6.5`–`§6.6`, `§7.1`–`§7.2` |
| §10 admin boundary | `plan`; `client §11`; `server §4`, `§9`; `README` no-journey list |
