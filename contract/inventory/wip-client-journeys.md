# Wip client network journeys — compatibility inventory (client half)

Source repo: `/home/beausimensen/Code/wip`, module `github.com/procrastivity/wip`
(`go.mod:1`), Go `1.23` / toolchain `go1.23.4` (`go.mod:3-5`), verified at
`169fbbf3aeb4e16830591050b8007fc1403b6bc3` (== origin/main).

Scope: every network journey the **unchanged client** performs against "wip
Cloud" for the supported **password / manual-pair profile**. All paths below are
relative to the client repo root. Server-side route names are cross-referenced
against `wip-cloud-baseline` rev `478c6c6` only as implied-contract hints; the
authoritative server inventory is produced separately.

## 0. Transport layer (the code that puts bytes on the wire)

There are exactly **two** HTTP client implementations used against wip Cloud.
Everything else in the repo that uses `net/http` is either a test fake, the
local `wipd`/`wipdseed` daemon IPC (`internal/wipdseed/client.go:407-433`), or
third-party tracker APIs (`internal/tracker/{github,gitlab,linear}`) — none of
which speak to wip Cloud.

### 0.1 `apiClient` — JSON control-plane client

`internal/verbs/sync/auth.go:136-197`

- Constructed by `newAPI(server, token)` (`auth.go:149-151`):
  `http.Client{Timeout: 30s, CheckRedirect: → http.ErrUseLastResponse}`.
  Redirects are never followed (bearer/session credentials must not leak to a
  redirected origin). The same 30 s client is reused for exchange traffic via
  `store.ExchangeClient{HTTP: api.http}` (`internal/verbs/sync/operations.go:139`).
- `request(ctx, method, path, input, output)` (`auth.go:153-197`):
  - URL is `c.server + path`; `path` always begins with `/` (e.g. `/api/me`,
    `/api/organizations/...`).
  - Headers on every request: `Accept: application/json`,
    `Content-Type: application/json` (`auth.go:166-167`), and
    `Authorization: Bearer <token>` only when `c.token != ""` (`auth.go:168-170`).
  - Cookie jar: when `c.http.Jar != nil`, every cookie named `XSRF-TOKEN` is
    `url.QueryUnescape`d and sent back as `X-XSRF-TOKEN` (`auth.go:171-181`).
    The jar is installed **only** for the login flow (`auth.go:237`); all later
    bearer API calls use a jarless client, so CSRF headers appear only during
    the web-session login sequence.
  - Any 2xx is success; any non-2xx returns `*httpStatusError{status, path}`
    (`auth.go:142-147`, `187-189`). Transport errors are wrapped as
    `"sync: server request failed: %w"` (`auth.go:183-185`).
  - Special case: `DELETE` whose path contains `/repos/` must return exactly
    `204`, otherwise the call fails with "remote deletion response was not 204;
    outcome unconfirmed" (`auth.go:190-192`). This is the repo-delete journey's
    hard status requirement.
  - Response bodies are JSON-decoded into `output` when non-nil
    (`auth.go:193-195`); decode errors propagate.

### 0.2 `store.ExchangeClient` — exchange data-plane client

`internal/store/shared_exchange.go:184-316`

- `ExchangeClient{HTTP *http.Client, Token string}` (`shared_exchange.go:186-189`)
  — "deliberately explicit … Tokens remain in caller memory" (`:184-185`).
- `request()` (`shared_exchange.go:201-237`): same headers
  (`Accept`/`Content-Type: application/json`, `Authorization: Bearer`),
  non-2xx → `ExchangeHTTPError{Status}` (`:193-199`, `:225-227`), response JSON
  decoded into `output`, remainder of body drained for keep-alive (`:233-236`).
  `CheckRedirect` forced to `ErrUseLastResponse` on a copied client so the bearer
  is never forwarded (`:217-220`).
- `blobRequest()` (`shared_exchange.go:259-274`): binary sibling —
  `Accept: application/octet-stream`, `Content-Type: application/octet-stream`
  only when a body is sent, explicit `ContentLength`, same bearer + no-redirect
  policy.
- `UploadBlob` (`shared_exchange.go:280-291`):
  `PUT {endpoint}/blobs/{digest}?length={n}` — **200 and 201 are both success**
  (idempotent replay); anything else → `ExchangeBlobError{Status}`.
- `FetchBlob` (`shared_exchange.go:298-316`):
  `GET {endpoint}/blobs/{digest}` — `404` → sentinel
  `errExchangeBlobUnavailable` (`:254`, treated as "wait", never a failure);
  non-200 → `ExchangeBlobError`; `200` with an `X-Blob-SHA256` response header
  present but ≠ requested digest → hard protocol error (`:311-314`). Body is
  returned unbuffered; the caller verifies length+SHA-256 itself.
- There is **no HEAD blob call** in the client (the lab fake implements one for
  completeness only — `internal/store/shared_exchange_test.go:392`).

### 0.3 Pagination helper

`apiClient.list()` — `internal/verbs/sync/sync.go:422-437`: repeatedly issues
`GET {path}?page={n}` starting at `page=1`, appends `data[]`, and stops when
`next_page_url` is JSON `null`/absent. The non-null **value** of
`next_page_url` is never followed as a URL — only its nullness matters
(`sync.go:427`, `433`). This is Laravel paginator-shaped (`{data, next_page_url}`);
server may return any non-null string to mean "more pages".

---

## 1. Web-session auth: CSRF → login → password confirmation → token issuance

**Entry point:** `wip plumbing sync login --server <origin> --email <email>
[--password-file <path>] [--connection <name>]` (`--auth password` is the
default; `--auth amp`, `--audience`, `--link` are Amp-only, see §11).
Command wiring: `internal/verbs/sync/sync.go:83-117`; implementation:
`internal/verbs/sync/auth.go:199-269`.

Wire sequence (all on the cookie-jar `apiClient`, `auth.go:236-237`):

| # | Call | Body | Client expectation |
|---|------|------|--------------------|
| 1 | `GET /sanctum/csrf-cookie` | none | Any 2xx (`auth.go:238`). Sanctum's endpoint; its job is to set the `XSRF-TOKEN` cookie the jar then echoes as `X-XSRF-TOKEN` (`auth.go:171-181`). |
| 2 | `POST /login` | `{"email": <email>, "password": <secret>}` | Any 2xx (`auth.go:242`). Password is `strings.TrimSuffix(\n/\r)`-trimmed (`auth.go:241`). Non-2xx → `httpStatusError`, login aborts. The web-session cookie(s) set by this response are kept in the jar for steps 3–5. |
| 3 | `POST /logout` | none | Deferred, errors **ignored** (`auth.go:245`) — session teardown is best-effort after token issuance. |
| 4 | `POST /user/confirm-password` | `{"password": <secret>}` | Any 2xx required (`auth.go:246`). This is the password-confirmation gate the server's token route sits behind (Fortify `password.confirm`). |
| 5 | `POST /tokens` | `{"name": "wip explicit sync"}` | Any 2xx **with JSON body `{"token": "<nonempty>"}`** (`auth.go:249-257`). Laravel returns 201 (`wip-cloud-baseline/routes/web.php:19-25`); client accepts any 2xx. Empty/missing token → error. |
| 6 | `GET /api/me` | Bearer = new token | `{"id": <number>}` required (`auth.go:259` → `connections.go:143-158`). See §2. |

Post-login persistence (`auth.go:258-268`): the issued token is stored as
`credentials{Server, Token}` then `identify()` pins `Account`; the registry is
replaced atomically via `replaceConnection` (`connections.go:59-84`). Any
failure after issuance runs `cleanupLogin` → `DELETE /api/token` with the new
bearer (`auth.go:271-276`); if that revoke also fails the error tells the user
to revoke manually.

Local preconditions (no wire): `checkResetPending` (`auth.go:200`),
`credentialPath` must resolve outside the git checkout (`auth.go:59-71`),
existing connection's `Server`/`Account` are immutable and a live credential
must be logged out first (`auth.go:210-216`). Password comes from
`--password-file` (owner-private 0600 regular file, `readPrivate`
`auth.go:77-99`) or a hidden terminal prompt (`auth.go:221-227`); it is never
an argument and never persisted.

**Implied server contract:** a Laravel-style session login (`POST /login` sets
the session cookie), Sanctum `XSRF-TOKEN` cookie + `X-XSRF-TOKEN` header CSRF
protection on session-authenticated POSTs, a password-confirmation endpoint,
and a session-authenticated token-issuance endpoint that returns
`{"token": ...}`. Email must already be verified server-side — the client has
no verification journey (see §10).

---

## 2. `/api/me` identity pinning

**Entry points:** every authenticated operation goes through
`onlineConnection` (`internal/verbs/sync/routing.go:262-300`), which for
password credentials calls `c.identify(ctx)` (`routing.go:285-288`) **on every
invocation** — i.e. each `sync repos`, `pair`, `run`, `repo delete`, onboarding
lookup re-fetches identity before doing work.

- `identify` (`internal/verbs/sync/connections.go:143-158`):
  `GET /api/me` with `Authorization: Bearer <token>`; decodes
  `{"id": json.Number}`; empty `id` → `"sync: server did not supply account
  identity"`; if a saved `Account` exists and differs → `"sync: authenticated
  account differs from saved identity"`; otherwise `Account` is (re)pinned and,
  when it changed, persisted via `replaceConnection` (`routing.go:289-296`).
- Account immutability is also enforced at login (`auth.go:262-264`) and at
  connection replace (`connections.go:74-76`).
- Legacy credentials with no pinned account get pinned lazily on first use —
  including inside `logout` for already-revoked tokens, where a 401 from
  `/api/me` is tolerated (`sync.go:161-170`).
- Bound Repos additionally verify `b.Account == c.Account` before any exchange
  (`routing.go:289-291`, `selectBound` `routing.go:186-213`).

**Implied contract:** `GET /api/me` → 200 JSON containing a numeric `id` field
for a valid `foundation`-able bearer token; 401 for revoked/invalid tokens.
The client reads **only** `id`; extra fields are ignored.

---

## 3. Token revocation / logout

**Entry point:** `wip plumbing sync logout` (`sync.go:144-182`).

Password profile (`sync.go:161-181`):

1. If `Account == ""`, `identify()` runs first to pin the account; a 401 there
   is tolerated (`sync.go:164-169`) so an already-dead token can still be
   forgotten.
2. `DELETE /api/token` with the saved bearer (`sync.go:171`). Expected success
   is any 2xx (Laravel returns 204 — `wip-cloud-baseline/routes/api.php:21-26`,
   which deletes `currentAccessToken`); a 401 is explicitly tolerated as
   "already revoked" (`sync.go:172-176`). Any other failure aborts and the
   credential file is left untouched.
3. On success the registry entry's `Token` is cleared but `Server`, `Account`,
   `Provider` etc. are retained (`sync.go:177-181`) — pairings stay bound but
   every later online call fails with `refusal.credentials` "login required"
   (`connections.go:166-167`).

There is **no** client call to list or selectively revoke tokens; `/api/token`
only ever revokes the *current* bearer token.

Amp-profile logout is local-only (`sync.go:154-160`) — out of scope (§11).

---

## 4. Paginated organizations and Repos discovery

**Entry points:** `wip plumbing sync repos [--json]` (`sync.go:183-193`) and
the onboarding lookup inside `wip init` (`onboarding.go:207-212`,
`285-307`).

- `discoverRepos` (`operations.go:18-45`):
  1. `onlineConnection` → `GET /api/me` first (§2).
  2. `GET /api/organizations?page=1,2,…` via `api.list` until
     `next_page_url == null` (`sync.go:422-437`). Each org item must unmarshal
     with a non-empty `id` passing `destinationID` (`operations.go:29-37`,
     `:47` — rejects `/ ? # % \` and whitespace).
  3. For **each** org: `GET /api/organizations/{org.id}/repos?page=1,2,…`,
     same pagination.
- Consumed item fields (`remoteIdentity`, `onboarding.go:37-41`):
  `id` (required, `destinationID`-shaped), `name`, `remote_url`.
  `sync repos --json` passes the raw `{"organization":…, "repos":[…]}` groups
  through verbatim (`operations.go:13-16`, `sync.go:188-192`); onboarding
  unmarshals `id`/`name`/`remote_url` for matching (`onboarding.go:239-270`).
- Matching semantics (onboarding only): a repo matches the local clone's
  `RemoteURL` when `remote_url` equals it exactly **or**
  `tiers.NormalizeRemote(remote_url)` equals the normalized local key
  (`onboarding.go:257-265`). Zero or multiple matches never auto-select.

**Implied contract:** Laravel-style `paginate()` JSON — `data` array +
`next_page_url` (null-terminated). Org `id` and repo `id` are path-segment-safe
stable IDs (the client interpolates them raw into URLs, `operations.go:38`;
`destinationID` is the only guard). `remote_url` is the canonical
host/path key used for remote matching.

---

## 5. Pairing (`wip plumbing sync pair`)

**Entry point:** `wip plumbing sync pair --org <id> --server-repo <id>
[--dry-run] [--repo <id>]` (`sync.go:252-294`) → `applyPair`
(`operations.go:51-107`). Also reached from onboarding (`onboarding.go:368-392`).

Wire calls (in order):

1. `GET /api/organizations/{org}/repos/{remote}` — destination revalidation.
   Response body is decoded into `json.RawMessage` and **never parsed**
   (`operations.go:83-86`): any JSON value satisfies the client (a non-JSON or
   empty body fails decoding and aborts pairing). The IDs themselves are
   validated client-side by `destinationID` (`operations.go:56-58`) and
   rejected if they contain `/ ? # %`.
2. Local-only: `PairExchangeConnectionAt` → `bindExchange`
   (`shared_exchange_cli.go:137-146`, `shared_exchange.go:49-182`) — allocates
   the per-store `installation_id` UUID (`shared_exchange.go:111-117`),
   persists endpoint/connection/account/boundary atomically, generation-fenced.
3. `POST {endpoint}/origins` body `{"installation_id": "<uuid>"}`
   (`operations.go:89`; endpoint = `{server}/api/organizations/{org}/repos/{remote}`).
   Any 2xx accepted; failure aborts with the local binding retained (retry-safe
   — doc `docs/shared-store-experiment.md:668-670`).
4. Local-only: release the onboarding hold under registry lock
   (`operations.go:91-105`).

Immutability rules the server never sees but the client enforces: endpoint,
connection origin and account cannot change once bound (`operations.go:60-68`,
`routing.go:186-213`); `unpair` is local-only (§8).

**Implied contract:** `GET` repo must return 200 + JSON body to an authorized
member; `POST …/origins` must accept `{"installation_id": string}` idempotently
(retried on every pass — §6).

---

## 6. The exchange pass — origins, changes feed, blobs

**Entry points:**

- `wip plumbing sync run [--repo <id>]` — single Repo, `RunExchange`
  (`sync.go:295-415` → `runBound` `operations.go:109-144` →
  `RunExchange` `shared_exchange_cli.go:438-444`).
- `wip plumbing sync run --all [--repo-timeout]` — sequential sweep,
  `RunExchangeCatchUp` (`all.go:38-42`, `sync.go:313-334`).
- `wip plumbing sync watch [--all]` — foreground poll loop, same catch-up
  path (`watch.go:41-167`, §9).
- `wip init` first-sync offer → `onboardingRun` → `runBound(…, nil)` →
  `RunExchange` (`onboarding.go:407-438`).
- Low-level `Store.ExchangePass`/`RunExchange`/`RunExchangeCatchUp` Go API used
  by tests and `runBound` (`shared_exchange.go:321`,
  `shared_exchange_cli.go:446`,`:541`).

All calls below are on `ExchangeClient` (§0.2): `Authorization: Bearer
<token>`, JSON for control calls, octet-stream for blobs, **no cookies, no
CSRF**, no redirects. Base = the immutable bound endpoint
`{server}/api/organizations/{org}/repos/{remote}` (`ExchangeBinding.Endpoint`,
`shared_exchange.go:22-28`).

### 6.1 `POST {endpoint}/origins` — installation registration

- Body: `{"installation_id": "<per-store UUID>"}`
  (`shared_exchange.go:325`, `shared_exchange_cli.go:458`, `operations.go:89`).
- Sent once at pair time and **at the start of every pass** (idempotent
  re-registration; `shared_exchange_cli.go:456-460`).
- Any 2xx accepted; non-2xx → `ExchangeHTTPError{Status}` aborts the pass
  (`shared_exchange.go:225-227`).

### 6.2 `POST {endpoint}/changes` — upload change batches

- Envelope per change (`ExchangeChange`, `shared_exchange.go:32-41`):
  ```json
  {"version": 1,
   "installation_id": "<uuid>",
   "group_id": "<origin event ULID = correlation>",
   "source_repo_id": "<local repo ULID>",
   "source": "<JSON-encoded ExperimentSource as a string>"}
  ```
  `sequence`, `uploader_id`, `received_at` are `omitempty` server-observed
  fields the client never sets on upload (`shared_exchange.go:38-40`).
- `source` string decodes to `ExperimentSource`
  (`shared_store_experiment.go:52-64`): `{version?, host, actions[],
  derivative?}` where `host` must equal `installation_id`
  (receiver check `shared_exchange.go:759`), `actions[]` are
  `{event, baseline, native_baseline?, parent, ancestors[]}`
  (`shared_store_experiment.go:21-33`) and `event` is the 11-column store
  `Event` (`store.go:114-141`: `id,type,occurred_at,actor,causation,
  correlation,repo,clone,worktree,subject,payload`). `version` marker: absent/0
  or 1 accepted (`shared_store_experiment.go:44-49`); exports stamp 1
  (`:455`).
- Batch shape (`runExchange`, `shared_exchange_cli.go:461-531`):
  `{"changes": [<change>, …]}` — at most **50 groups AND ≤ 1 MiB of encoded
  JSON** per POST (`shared_exchange_cli.go:430-433`, flush logic `:517-521`).
  These are transport targets, not limits: a single oversized group travels
  alone, unchanged. `ExchangePass` (explicit-group variant) posts one change
  per request (`shared_exchange.go:339`).
- Ordering guarantee the server must preserve for the client's own sanity:
  **all required blobs for a batch are PUT before that batch's `POST /changes`**
  (`shared_exchange_cli.go:471-481`); groups are sent in local command order.
- Response: body ignored; **any 2xx = the whole batch committed**
  (`shared_exchange_cli.go:481-483` then local ack insert `:484-498`).
- Idempotency the client relies on (verified by `labExchangeFeed`,
  `shared_exchange_test.go:289-310`): re-POSTing an identical
  `(installation_id, group_id, source)` is a no-op success; the **same
  identity with different bytes → 409**. A lost response is safe to retry —
  the client resends the exact cached envelope (`shared_exchange_cli.go:435-437`).
- Non-2xx → `ExchangeHTTPError`; the batch stays unacknowledged and is
  replayed next pass.

### 6.3 `GET {endpoint}/changes?after=<cursor>` — download feed

Polled in a loop until an empty page (`shared_exchange.go:343-367`,
`receiveExchangePage` `:739-801`). Request has no other parameters; the client
follows whatever page size the server chooses.

Response shape the client requires:

```json
{"changes": [ <ExchangeChange with server-set sequence/uploader_id/received_at> ],
 "cursor": <int64>}
```

Client-side validation (`shared_exchange.go:751-796`) — violations are hard
errors that abort the pass:

- `version` must be `1` (`:752`).
- `sequence` must be exactly `after+1`, `after+2`, … — contiguous, no gaps,
  no repeats (`:752`).
- `source` must parse; `source.host == change.installation_id`;
  `source.actions[0].event.id == change.group_id`;
  `source.derivative.parent == group_id` when present; every action's
  `event.repo == change.source_repo_id` (`:755-769`).
- Re-delivery of an identical committed envelope is deduped; **different bytes
  under an already-received `(repo, sequence)` → "exchange: committed feed
  changed" error** (`:774-778`).
- Page `cursor` must equal the last change's `sequence`; an empty page must
  return `cursor == after` (`:358-362`, `:794-796`).

After receipt, pages are applied locally (`ApplyExchangeInbox`,
`shared_exchange.go:806-894`) — no further wire calls. `RunExchangeCatchUp`
(`shared_exchange_cli.go:553-576`) additionally loops
`exchangeFetchBlobs`+`ApplyExchangeInbox` while `status.Waiting > 0` **and**
integrated count keeps increasing (progress-bounded; used by `run --all` and
`watch`, not single `sync run`).

### 6.4 Blobs — `PUT`/`GET {endpoint}/blobs/{digest}`

Content-addressed spill storage for `content.*` payloads whose bytes exceeded
the inline threshold (`ContentWritten.blob_ref/byte_len/sha256`,
`payloads.go:50-68`; spill classifier `shared_exchange.go:487-518`).

- Digest must be 64-char lowercase hex sha256 — validated client-side before
  URL placement (`exchangeDigestShaped`, `shared_exchange.go:468-478`).
- `PUT {endpoint}/blobs/{digest}?length={byteLen}` with raw
  `application/octet-stream` body and `Content-Length` set
  (`shared_exchange.go:280-291`). **200 and 201 both mean stored**; other
  statuses → `ExchangeBlobError`. The `length` query param is always sent and
  is the declared byte length.
- Client-side preconditions before upload: bytes re-hashed and checked against
  `byte_len`/`sha256`; `byte_len` must be ≤ **32 MiB**
  (`exchangeBlobMaxBytes = 32 << 20`, `shared_exchange.go:605`; admitted-shape
  check `:493-494`, snapshot guard `:571-575`). Larger spilled content is never
  portable, so the client never PUTs >32 MiB.
- `GET {endpoint}/blobs/{digest}` (`shared_exchange.go:298-316`):
  `200` + `application/octet-stream` body; optional `X-Blob-SHA256` header must
  equal the requested digest if present; `404` = absent-or-unauthorized
  (indistinguishable — a wait state, `errExchangeBlobUnavailable`); other
  non-200 → `ExchangeBlobError`. Client independently verifies SHA-256 and
  per-ref `byte_len`, bounded read at `32 MiB+1` (`shared_exchange.go:680-687`).
- Upload order per pass (`runExchange` `shared_exchange_cli.go:471-481`):
  blobs for a whole batch land **before** its `POST /changes`; fetch order is
  after all change pages are durably received (`ExchangePass`
  `shared_exchange.go:368-374`).

**Implied contract:** idempotent digest-keyed blob store that re-verifies
bytes on retry; 404 must be indistinguishable for absent vs unauthorized;
32 MiB whole-object cap.

---

## 7. Repo creation — "creation keys" (idempotency)

**There is no standalone `sync repo create` verb.** Creation exists only inside
interactive `wip init` onboarding: `promptCreation` → `retainCreation` →
`onboardingCreate` (`internal/verbs/sync/onboarding_create.go:125-236`), reached
from `Onboard`'s "Create a shared project" choice (`onboarding.go:323-330`,
`:236`) or resume of a pending creation (`onboarding.go:122-145`).

Wire call:

- `POST /api/organizations/{org}/repos` (`onboarding_create.go:201`), 30 s
  context (`:192`).
- Body `createRepoPayload` (`onboarding_create.go:20-25`):
  ```json
  {"name": "<display name>",
   "slug": "<lowercase-digits-hyphens, regex ^[a-z0-9]+(?:-[a-z0-9]+)*$>",
   "remote_url": "<local clone's normalized remote, omitempty>",
   "creation_key": "<uuid v4>"}
  ```
  `creation_key` = `uuid.NewString()` minted once per pending operation
  (`onboarding_create.go:160`).
- Success: any 2xx decoding to `remoteIdentity` (`{id,name,remote_url}`);
  `id` must pass `destinationID` (`onboarding_create.go:215-217`). The created
  repo is then paired via `onboardingPair` → `applyPair` (§5) with generation
  fencing (`onboarding_create.go:224`, `operations.go:69-90`).

Retry/crash semantics — this is the idempotency contract:

- Before POST, the full pending request is published to a private file
  `create-<sha256(localRepoID)>.json` in the credential directory via
  write-temp+fsync+hard-link, no-overwrite (`pendingCreationPath`
  `onboarding_create.go:33-42`, `retainCreationLocked` `:79-121`). A concurrent
  initializer either wins the link or must present a byte-identical request
  (key excluded from comparison) — a different payload/target can never borrow
  another operation's key (`:113-120`).
- On **422 or 409** the outcome is definitive "no create" → pending record is
  removed and the user may correct fields (`onboarding_create.go:204-209`).
- On **any other error after the POST was attempted** (network failure, 5xx,
  lost response) the outcome "may be unknown"; the pending record is **kept**
  and the error explicitly warns not to create a replacement by slug
  (`onboarding_create.go:210-213`). Next interactive `wip init` offers "Resume
  the same creation request", which re-POSTs the **identical payload including
  the same `creation_key`** (`onboarding.go:126-144`,
  `onboarding_create.go:196-202`).
- The pending record is only removed **after** successful pair + hold release
  (`onboarding_create.go:231-234`); a lost pairing response keeps it for retry.
- `connection forget` archives pending creations rather than deleting them
  (`reset.go:281-322`, `:382-403`).

**Implied contract:** `creation_key` (UUID) must dedupe retried POSTs
server-side — same key + same payload returns the already-created repo (or an
idempotent replay); same key + different payload → 409; slug conflicts → 422.
(Server baseline confirms `creation_key` is `required|uuid` and looked up for
idempotent replay — `wip-cloud-baseline/app/Http/Controllers/RepoController.php:31,40`.)

---

## 8. Repo deletion preview + delete

**Entry point:** `wip plumbing sync repo delete --connection <name> --org <id>
--server-repo <id> [--dry-run] [--yes]` (`reset.go:568-656`).

1. `onlineConnection` → `GET /api/me` identity revalidation (§2); a second
   `loadConnection`/`identify` re-check happens immediately before DELETE
   (`reset.go:588-595`, `:624-637`) — credential replacement mid-flow aborts.
2. `GET /api/organizations/{org}/repos/{remote}/deletion`
   (`reset.go:602`). Expected JSON (`reset.go:597-608`):
   ```json
   {"repo": {"id": "<must equal requested remote id>", "name": ..., "remote_url": ...},
    "changes": <int>, "origins": <int>}
   ```
   (the Cloud baseline additionally returns a "blobs" count; the client
   struct ignores unknown fields)
   `preview.repo.id != remote` → hard error (`:605-607`). Any error is reported
   as "deletion preview unavailable (404 means absent OR inaccessible)" — the
   client treats 404 as ambiguous absent-vs-forbidden (`:602-604`).
3. `DELETE /api/organizations/{org}/repos/{remote}` (`reset.go:638`).
   - Must return **exactly 204** — enforced generically for `DELETE` paths
     containing `/repos/` (`auth.go:190-192`).
   - Any non-2xx with status < 500 → "deletion not confirmed" error
     (`reset.go:639-642`).
   - Status ≥ 500 or transport failure → `sync.remote_outcome_unknown` with
     instructions to retry the exact endpoint and never discover a replacement
     by slug (`reset.go:643`). The operation is safely retryable because the
     preview+delete pair is revalidated each run.
- Local state is untouched by design (`reset.go:497`, `:609`) — "use connection
  forget separately".

**Implied contract:** owner-authorized delete; preview endpoint returns counts
of changes/origins; 404 indistinguishable absent-vs-inaccessible; successful
delete returns 204 (not 200).

---

## 9. Watch / scheduled loops — pure polling, no push channel

**Entry points:** `wip plumbing sync watch [--all] [--interval 60s]
[--repo-timeout 2m]` (`watch.go:41-167`); `wip plumbing sync run --all`
(`all.go:38-42`).

- `watch` is a **foreground polling loop**: immediate catch-up, then
  `--interval` sleep after each completed cycle; SIGINT/SIGTERM cancels
  (`watch.go:44-46`, `:74-85`, `:149-159`). There is **no SSE, websocket,
  long-poll or server push** anywhere in the client — the doc explicitly warns
  polling keeps Cloud compute awake (`docs/shared-store-experiment.md:506-512`).
- Each cycle calls `runSelected` (`all.go:44-142`) → per binding `runBound`
  (`operations.go:109-144`) → `onlineConnection` (`GET /api/me`, §2) →
  `PrepareExchangeRun` (local generation check) → `RunExchangeCatchUp`
  (§6) — i.e. the full §6 wire sequence per Repo per cycle.
- Per-Repo deadline `--repo-timeout` (default 2 m) covers auth + exchange
  (`watch.go:165`, `all.go:66`); the shared 30 s HTTP client timeout still
  applies per request (`auth.go:150`).
- Failure backoff is local-only: exponential jittered delay capped at 5 min,
  keyed by association generation (`watch.go:19-39`, `:86-121`). HTTP 401/403
  and credential refusals are labeled "action required" (`all.go:114-133`).
- `run --all`/`watch --all` iterate `ExchangeBindings` (offline store read,
  `shared_exchange_cli.go:73-107`) — no discovery calls; each Repo retains its
  own connection/account/endpoint pins (`all.go:37`, `operations.go:120-135`).

---

## 10. Onboarding during `wip init` (manual-pair profile)

**Entry point:** `wip init` → `tiers.Init` → `sync.Onboard`
(`internal/verbs/init/init.go:51`; `internal/verbs/sync/onboarding.go:53-237`).
Gated entirely by local config `sync.onboarding.on_init`
(`onboarding.go:31-35`, `:57-63`, `:440-454`) in
`$XDG_CONFIG_HOME/wip/config.yaml` (`internal/config/config.go`). Unconfigured
init performs **zero** network I/O (`onboarding.go:50-52`).

Online journeys (all reuse §2/§4/§5/§6/§7):

- Connection/route selection is offline config: `sync.connections.<name>.server`
  and `sync.routes[]` `{repo, connection, join:{mode, organization_id}}`
  (`routing.go:17-30`, `:37-74`, `:78-184`). Route matching is longest-prefix on
  the normalized remote key; ambiguity is an error (`routing.go:78-121`).
- Discovery: `discoverRepos` per selected connection (§4), 30 s lookup context
  (`onboarding.go:207-209`, `:291-293`).
- Match → prompt → `onboardingPair` → `applyPair` (§5) (`onboarding.go:341-392`).
- `join.mode=auto` + unique match → pair + first `RunExchange` without prompts
  (`onboarding.go:225-235`, `:388-391`).
- "Create a shared project" → §7 creation journey.
- "Find this project across my connections" → `discoverRepos` per saved
  connection (`onboarding.go:285-307`).
- First sync: `onboardingRun` → `runBound(…, nil)` → `RunExchange` with
  configurable `sync.onboarding.sync_timeout` (default 2 m)
  (`onboarding.go:407-438`).
- Local-only gates that suppress all network: onboarding hold after
  `connection forget` (`onboarding.go:73-104`), retained paused pairing
  (`:105-118`), pending creation reconcile (`:122-145`).

**Implied contract:** identical endpoints to §4–§7; the only addition is that
onboarding may interleave several connections' discovery calls, each preceded
by its own `GET /api/me`.

---

## 11. Explicitly OUT OF SCOPE for the password/manual-pair profile

The server profile may exclude everything below — the supported client never
reaches it with password credentials:

- **Amp OIDC / workload identity** — entire `internal/verbs/sync/amp.go`:
  - `POST /api/amp/token` — exchange an `amp orb id-token` proof for a
    temporary bearer (`amp.go:66-91`); response `{token, token_type:"Bearer",
    expires_at}` (`:67-71`), 403 = unlinked/revoked.
  - `POST /api/amp/link-requests` and
    `POST /api/amp/link-requests/{id}/status` — browser-consent linking flow
    (`amp.go:93-134`); approval URL shape
    `{server}/account/connections/amp/authorize/{id}` (`:104`).
  - `ampTransport.RoundTrip` (`amp.go:180-230`) — per-request token renewal,
    origin pinning, no replay on 401.
  - `login --auth amp`, `--link`, `--audience` (`sync.go:92-103`,
    `auth.go`-adjacent `loginAmp` `amp.go:136-178`).
- **`wip plumbing sync bootstrap`** — unattended Orb init; requires an
  `amp`-provider saved connection or performs `loginAmp` itself
  (`sync.go:56-80`, `bootstrap.go:110-186` — rejects non-amp saved
  connections at `:156-159`). Password-profile servers never see it succeed.
- **Server endpoints with no client journey** (verified by grep — the client
  never issues these methods/paths):
  - `PATCH /api/organizations/{org}/repos/{repo}` — repo update exists
    server-side (`wip-cloud-baseline/routes/api.php:42`) but **no client call
    site exists**; repo metadata is immutable to this client.
  - `DELETE …/repos/{repo}/origins/{installation}` — origin revocation exists
    server-side (`api.php:46`) but the client never calls it (only test
    fixtures do, e.g. `shared_exchange_test.go:757`).
  - `POST /api/organizations`, `GET/PATCH /api/organizations/{org}`,
    `…/members*`, `…/invitations*`, `POST /api/invitations/accept` — org
    administration; only test fixtures POST orgs to seed pagination
    (`shared_exchange_cli_test.go:1718`). No client journey.
  - `GET/POST /account/connections/amp*` web routes — Amp account UI only.
  - `GET /` (service banner), `GET /up` (health — test fixture only,
    `shared_exchange_test.go:121`), `GET /reset-password/{token}`.
- **Email verification journey** — the client never calls
  `/email/verify*`; `--email` is documented as a *verified* account email
  (`sync.go:112`) and server `verified` middleware is assumed already
  satisfied. An unverified account simply fails at `/tokens` or `/api/*` with
  a non-2xx the client surfaces as `httpStatusError`. There is no client flow
  to complete verification — the password profile presumes pre-verified users.
- **Third-party trackers** (GitHub/GitLab/Linear issue sync,
  `internal/tracker/*`, `internal/verbs/tracker`) — different services, not
  wip Cloud.
- **`wipd`/`wipdseed`/`wipdauthority`** — local daemon IPC (`net/http` to a
  local endpoint, `internal/wipdseed/client.go:407-433`), not wip Cloud.
- **`sync connection forget`** — deliberately **zero HTTP**: local credential/
  config/binding retirement only; the command's own output states "remote:
  unchanged; no HTTP or revocation" (`reset.go:497`). Its only server-visible
  effect is indirect: subsequent online calls fail `refusal.credentials`.
  Still listed here for completeness of the local lifecycle (§12).

---

## 12. Offline commands (no wire calls — listed so the server isn't asked for them)

- `wip plumbing sync connections` — registry dump, tokens never printed
  (`sync.go:118-124`, `routing.go:215-235`).
- `wip plumbing sync bindings` — store inventory (`sync.go:125-143`,
  `shared_exchange_cli.go:73-107`).
- `wip plumbing sync route` — offline route explanation (`sync.go:222-251`).
- `wip plumbing sync status|unpair|activity|recheck|ack` — local store ops
  only (`sync.go:295-415`); `recheck` with no args calls `ApplyExchangeInbox`
  which is explicitly "needs no server" (`shared_exchange.go:803-806`).
- `wip plumbing sync connection forget <name>` — local retirement journal
  `forget-<name>.json`, blocks later online ops via `checkResetPending`
  (`reset.go:117-131`, callers `auth.go:200`, `routing.go:263`,
  `reset.go:576,621`).
- `pair --dry-run`, `run --dry-run`, `repo delete --dry-run` (preview half is
  online; the flag suppresses writes), `watch` backoff — local.

---

## 13. Credential & session storage (client side, for the server's revocation model)

- File: `$XDG_CONFIG_HOME/wip/sync/credentials.json` (fallback OS user config
  dir + `/wip/sync/`; `credentialPath` `auth.go:34-73`), mode 0600 inside a
  0700 dir, must resolve outside the git checkout, symlink-safe reads
  (`readPrivate`/`credentialDir` `auth.go:77-126`). Registry JSON keys are
  **capitalized Go field names** (no json tags): `{"Version":1,
  "Connections":{"<name>":{"Server","Account","Token","Provider","Audience",
  "Session","LoggedOut"}}}` (`auth.go:23-28`, `connections.go:17-20`;
  confirmed by tests `sync_terminal_test.go:154`,
  `sync_connections_test.go:191-204`). Atomic replace under
  `credentials.json.lock` flock (`connections.go:59-109`, `:111-141`).
- Password profile stores **only** `{Server, Account, Token}` — the Sanctum
  bearer token is the sole long-lived credential; the password is never
  persisted (`docs/shared-store-experiment.md:645-659`).
- Tokens are per-connection named `"wip explicit sync"` at issuance
  (`auth.go:252`); revocation is `DELETE /api/token` (§3) or server-side
  expiry/revocation surfacing as 401 on the next `GET /api/me`.
- Legacy single-object credential files migrate to the `default` connection on
  read (`connections.go:36-44`).

---

## 14. Test / fixture pointers

Build tag `sharedstoreexperiment` gates the real-Laravel suite; it requires
`WIP_CLOUD_PATH` (a `procrastivity/wip-cloud` checkout, `composer install`ed)
plus PostgreSQL — see repo `AGENTS.md` for the disposable host setup
(`/tmp/wip-exchange-env.sh`, nix PHP/PostgreSQL under proot).

| Coverage | Location |
|---|---|
| Real Laravel round-trip: origins/changes/pages/blobs, revocation, concurrency | `internal/store/shared_exchange_test.go` (`TestLaravelExchange*`, e.g. `:545`, `:794`, `:817`, `:947`, `:1110`, `:1237`, `:1299`, `:1486`, `:1704`) |
| Stateful fake feed implementing the §6 wire contract (origins/changes/blobs, idempotent replay, 409 conflict, blob verify) | `labExchangeFeed` `internal/store/shared_exchange_test.go:239-434` |
| CLI-level exchange: batching (50 groups/1 MiB), blob ordering, lost responses, offline inbox recovery | `internal/store/shared_exchange_cli_test.go` (`TestRunExchange*`, `:607-900`) |
| Real Laravel onboarding/pair/run/login via built CLI | `TestLaravelInitOnboardingCLI` `shared_exchange_cli_test.go:901`; `TestLaravelNamedConnections` `:1244`; `TestLaravelExplicitSyncCLI*` `:1698`,`:2005`,`:2146`,`:2199`; `TestLaravelAmpConnections` `:423` (Amp — out of scope) |
| Login/logout/credential safety over fake HTTP + PTY | `internal/cli/sync_terminal_test.go` (whole file); `internal/cli/sync_connections_test.go` (`TestSyncNamedCredentialConcurrency` `:120`) |
| Repo delete wire matrix (preview/DELETE/204/404/403/500/lost) | `internal/cli/sync_reset_test.go:336-472` |
| Init onboarding wire (orgs/repos pagination, matching, pair, first sync) | `internal/cli/sync_onboarding_test.go` (`TestSyncInitOnboarding` `:304`, `TestSyncInitPromptedOnboarding` `:466`, `TestSyncOrbBootstrap` `:25` — Amp) |
| Offline credential/preview safety | `internal/cli/sync_e2e_test.go` (`TestSyncCredentialSafetyAndOfflinePreview` `:35`) |
| Connection forget / pair holds (local) | `internal/cli/sync_reset_test.go:74`, `internal/cli/sync_reset_pair_test.go:17`, `internal/cli/sync_bindings_test.go` |

---

## 15. UNRESOLVED / notes for the server implementer

- `UNRESOLVED:` exact success status codes the client *requires* beyond "any
  2xx" — it accepts any 2xx everywhere except repo `DELETE` (must be 204,
  `auth.go:190-192`). Laravel's actual codes (201 for `/tokens` and repo
  create, 204 for deletes/origins/changes POSTs in fixtures) are all within
  2xx so any 2xx works; only the delete-204 rule is hard.
- `UNRESOLVED:` whether `POST /login`, `/user/confirm-password`, `/tokens`
  responses carry bodies the client ignores — client decodes nothing from
  them (`output=nil`, `auth.go:242-252`), so body content is incidental.
- `UNRESOLVED:` the session cookie mechanics are implied, not asserted: the
  client relies on the jar capturing whatever cookies `/login` sets and on
  `XSRF-TOKEN` being present after `/sanctum/csrf-cookie`. Exact cookie names
  are server-side (Laravel defaults); the client only special-cases the name
  `XSRF-TOKEN` (`auth.go:173`).
- `UNRESOLVED:` `GET /api/me` — client reads only `id` into `json.Number`
  (`connections.go:144-146`). A JSON number works; whether a quoted numeric
  string also decodes is incidental — the baseline returns the numeric user
  id (`wip-cloud-baseline/routes/api.php:20`), so emit a number.
- `UNRESOLVED:` changes-feed page size — client imposes none; loops until an
  empty page with unchanged cursor. Server chooses; must still guarantee
  contiguous `sequence` and `cursor == last sequence` per page.
- `UNRESOLVED:` `GET {repo}` (pair revalidation) — client accepts **any** JSON
  body including `null`; only transport/2xx matters. Server may return the repo
  resource; shape is incidental to this client.
- Surprise/absence notes:
  - No repo **update** (PATCH) journey exists — repo fields are write-once
    from this client.
  - No origin **revocation** journey — `DELETE …/origins/{installation}` is
    never called by the client; installations live until repo/account/token
    revocation.
  - No token **listing/renaming** — one opaque self-revoking token per login.
  - No email-verification, password-reset, or registration journey — accounts
    are provisioned server-side; the client only consumes verified accounts.
  - No invitations/membership management — `sync repos` only *reads* what the
    account can already see; a 403/404 on org repo listing surfaces as a plain
    `httpStatusError`.
  - Blobs have **no HEAD/probe** call — availability is learned only via GET
    404 (wait state) or PUT idempotent replay.
  - `sync login` issues the token through the **web session** (`/tokens`),
    not a Sanctum abilities API — the `foundation` ability is granted
    server-side (`wip-cloud-baseline/routes/web.php:23`); the client never
    sees or checks abilities, only 403s.
