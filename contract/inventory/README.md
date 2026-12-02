# Compatibility inventory — index and journey↔contract map

Step-01 deliverable for `wip-server-contract`. Two source-traced inventories:

- [`wip-client-journeys.md`](wip-client-journeys.md) — what the unchanged Wip
  client puts on the wire (repo `wip` @ `169fbbf3aeb4e16830591050b8007fc1403b6bc3`).
- [`wip-cloud-contracts.md`](wip-cloud-contracts.md) — what wip Cloud serves
  (repo `wip-cloud` @ `478c6c6b180361a211568356f21ffda03e848dc7`, worktree
  `/home/beausimensen/Code/wip-cloud-baseline`).

Every claim in both files cites `file:line`. This index maps each supported
journey to its client section and server section; it adds no new claims.

## Supported profile

Password + manual-pair only. No Amp OIDC, no browser admin, no public
signup/reset delivery, no push channel. Accounts are provisioned host-locally
(`wip-server account create`); the client only consumes already-verified
accounts.

## Journey map

| # | Journey | Client (wip-client-journeys.md) | Server (wip-cloud-contracts.md) | Hard rules the client relies on |
|---|---------|--------------------------------|--------------------------------|----------------------------------|
| 1 | CSRF + password login | §1 | §1, §2.1 | `GET /sanctum/csrf-cookie` → `POST /login` → session cookie + `XSRF-TOKEN` cookie echoed as `X-XSRF-TOKEN`; any 2xx accepted |
| 2 | Password confirmation | §1 step 4 | §2.6 | `POST /user/confirm-password` any 2xx; gates `POST /tokens` (423 if stale >3 h) |
| 3 | Token issuance | §1 step 5 | §2.7 | `POST /tokens {"name"}` session+verified+password.confirm → 201 `{"token":"<id>\|<secret>"}`; client stores bearer, never sees abilities |
| 4 | Session logout | §1 step 3 | §2.3 | `POST /logout` best-effort, errors ignored |
| 5 | `/api/me` pinning | §2 | §3.1 | Bearer → 200 JSON with numeric `id`; called before every online op; 401 on revoked |
| 6 | Token self-revocation | §3 | §3.2 | `DELETE /api/token` → any 2xx (204 in baseline); 401 tolerated as already-revoked |
| 7 | Org + repo discovery | §4 | §4.1, §6.1 | Laravel paginator `{data[], next_page_url}` null-terminated; ids path-safe; `remote_url` canonical `host/path` |
| 8 | Pairing (manual) | §5 | §6.3, §7.1 | `GET repo` any JSON body; `POST origins {installation_id}` idempotent, any 2xx |
| 9 | Exchange upload | §6.2 | §7.3 | `POST changes` batches ≤50 groups/≤1 MiB; blobs PUT first; any 2xx = committed; identical replay OK, same identity + different bytes → 409; whole batch atomic |
| 10 | Exchange download | §6.3 | §7.4 | `GET changes?after=N` → `{changes[], cursor}`; contiguous per-repo `sequence`, `cursor == last sequence`, empty page `cursor == after`; ≤100/page server-chosen |
| 11 | Blobs | §6.4 | §8 | `PUT blobs/{digest}?length=N` octet-stream, 200/201 both OK; `GET` → 200 bytes + optional `X-Blob-SHA256`; 404 = absent-or-denied (wait state); exact 32 MiB cap; per-repo scope; client re-verifies SHA-256 |
| 12 | Repo creation (creation key) | §7 | §6.2 | `POST repos {name,slug,remote_url?,creation_key:uuid}` → 201; same key+payload → 200 replay; same key+diff payload → 409; slug taken → 409; validation → 422; lost response → client retries identical payload |
| 13 | Repo delete | §8 | §6.5, §6.6 | `GET …/deletion` → `{repo{id==requested}, changes, origins, blobs}` counts; `DELETE` must return **exactly 204**; <500 non-2xx = not confirmed; ≥500/transport = outcome unknown, retry exact endpoint |
| 14 | Watch / polling | §9 | (none — no push exists) | Pure client polling; every cycle re-runs §2 + §9/§10 per bound repo |
| 15 | Onboarding (`wip init`) | §10 | composite of §4–§7 rows | Discovery → match → pair → optional create → first sync; zero network when unconfigured |

## Server surface with NO client journey (profile decision needed at step-02)

Exists in Cloud, never called by the supported client:

- `PATCH /api/organizations/{org}` and `PATCH …/repos/{repo}` (rename/edit)
- `DELETE …/origins/{installation}` (origin revocation)
- Org/member/invitation admin: `POST /api/organizations`, `GET/PATCH {org}`,
  `…/members*`, `…/invitations*`, `POST /api/invitations/accept`
- `POST /register`, `POST /forgot-password`, `POST /reset-password`,
  `GET /reset-password/{token}`, `GET /email/verify*`, `POST
  /email/verification-notification`, `PUT /user/password` — account lifecycle
  is host-local admin in wip-server (`account create`, `account
  reset-password`), not public HTTP
- `GET /`, `GET /up`, Amp routes (`/api/amp/*`, `/account/connections/amp*`)

Membership/role *enforcement* still matters where the client reads shared
orgs (rows 7–11 authorize through org membership); the admin *endpoints*
themselves are not client-required.

## Cross-cutting contract rules (both inventories agree)

- **Auth**: session cookie (web guard) for login/logout/confirm/tokens;
  `Authorization: Bearer <id>|<secret>` Sanctum PAT for all `/api/*`; CSRF only
  on session mutations; `verified` + `foundation` ability gates `/api/*`.
- **Errors are JSON always** (`bootstrap/app.php`); non-member → **404**,
  member-insufficient-role → **403**; validation → **422**; unauthenticated →
  **401**; throttle → **429**; unconfirmed password at `/tokens` → **423**;
  session-token self-revoke → **400**; oversized blob → **413**; storage
  failure → **503**.
- **Pagination**: Laravel `LengthAwarePaginator` envelope, 15/page orgs+repos,
  100/page changes feed; client only reads `data` + `next_page_url` nullness.
- **Idempotency**: creation_key (repos), `(installation_id, group_id)` (changes),
  `(repo_id, digest)` (blobs), `(repo_id, installation_id)` (origins) — all
  replay-safe; conflicts are explicit 409s, never silent divergence.
- **Identity**: users bigint id; orgs/repos/origins ULID/UUID; `remote_url`
  normalized to `host/path`; per-repo `exchange_sequence` monotonic.
- **Blobs**: 32 MiB exact cap both directions; SHA-256 address; per-repo
  namespace (no cross-repo dedup — matches accepted exclusions).
- **Quirks to preserve or consciously drop** (decide at step-02):
  - members list leaks full user records incl. `email` via
    `BelongsToMany::paginate` widening (cloud §4.5) — client never calls it.
  - org list items carry a `pivot` object (cloud §4.1) — client ignores extras.
  - `GET repo` pair check accepts any JSON body (client §5).
  - Successful password reset does not log the user in (cloud §2.5).
  - Repo `PATCH` allows any member; only delete is owner-gated (cloud §5, §6.4).

## UNRESOLVED carried into step-02

- Exact required 2xx codes: client accepts any 2xx except repo DELETE (204).
- Session-cookie names/mechanics are server-side; client only special-cases
  `XSRF-TOKEN`.
- Changes-feed page size is server-chosen (baseline: 100).
- Whether wip-server must implement the no-client-journey admin endpoints for
  its own host-local administration story (accepted plan says administration
  is a private Unix socket, not HTTP — suggests no).
