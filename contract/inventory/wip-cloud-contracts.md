# Wip Cloud HTTP contract inventory (server half)

Source-traceable inventory of the HTTP surface the unchanged Wip client talks to,
as implemented by `procrastivity/wip-cloud` at revision
`478c6c6b180361a211568356f21ffda03e848dc7` (== `origin/main` at fetch time).
The supported profile is **password + manual-pair** only: web session auth
(Fortify), Sanctum personal access tokens, and the `/api/*` foundation
endpoints.

## Conventions

- All `path:line` citations are relative to the server worktree
  `/home/beausimensen/Code/wip-cloud-baseline` unless prefixed otherwise.
- Package-internal citations use `pkg@ref:path:line`:
  - `fortify@29041e3` = `laravel/fortify` **v1.42.0**, commit
    `29041e37e581fb58af62b70ee9649ad9105db0eb` (`composer.lock:1446-1451`).
    The app has **no `vendor/` install**, so these paths are inside the Fortify
    package repo, not the worktree.
  - `sanctum@a28ea5d` = `laravel/sanctum` **v4.4.0**, commit
    `a28ea5d4c2b123420562d6a3a233414f84b70774` (`composer.lock:1869-1874`).
  - `framework@13.42` = `laravel/framework` **v13.42.0**, commit
    `f5c01f6b63803f16f38ebb31622c4fea412bd022` (`composer.lock:1511-1517`).
- "Required wire behavior" = what a compatible client must send/expect.
  "Incidental" = JSON key order, timestamp formatting, DB internals — noted
  but not contract.
- Laravel serializes all errors as JSON for every request:
  `bootstrap/app.php:18-20` (`shouldRenderJsonWhen` always true) and guests are
  never redirected (`bootstrap/app.php:16` `redirectGuestsTo(null)`).

## 1. Platform baseline

- Routing bootstrap: `bootstrap/app.php:8-13` — `web`, `api`, `console` route
  files; health endpoint `/up` (`bootstrap/app.php:12`). There is **no**
  `app/Http/Kernel.php`; middleware is configured in `bootstrap/app.php`.
- `statefulApi()` (`bootstrap/app.php:15`) puts Sanctum's
  `EnsureFrontendRequestsAreStateful` on the `api` group: requests whose
  `Referer`/`Origin` host matches `sanctum.stateful` domains
  (`config/sanctum.php:21-26`, default `localhost,localhost:3000,127.0.0.1,`
  `127.0.0.1:8000,::1` + app URL) get cookie/session/CSRF middleware; other
  requests (e.g. bearer-token CLI) pass straight through
  (`sanctum@a28ea5d:src/Http/Middleware/EnsureFrontendRequestsAreStateful.php:19-25,73-95`).
- Session: driver `database` (`config/session.php:21`), lifetime 120 min
  (`config/session.php:35`), cookie name `{slug(APP_NAME)}-session`
  (`config/session.php:130-134`), `http_only` default true, `same_site=lax`
  (`config/session.php:185,202`); `.env.example:20-23` sets
  `SESSION_DRIVER=database`, `SESSION_ENCRYPT=true`.
- CSRF: all `web`-group mutations require a CSRF token (Laravel default
  `ValidateCsrfToken`). Sanctum exposes `GET /sanctum/csrf-cookie`
  (name `sanctum.csrf-cookie`, middleware `web`, returns 204 empty and causes
  the `XSRF-TOKEN` cookie to be set) registered by Sanctum's service provider
  unless `config('sanctum.routes') === false` — it is not disabled here
  (`sanctum@a28ea5d:src/SanctumServiceProvider.php` `defineRoutes()`;
  `sanctum@a28ea5d:src/Http/Controllers/CsrfCookieController.php:13-20`).
- `GET /` returns `200 {"service":"Laravel organization and Repo foundation"}`
  (`routes/web.php:15-17`).
- Fortify config: guard `web`, username/email field `email`, lowercased
  usernames, `views => false`, middleware `['web']`, prefix `''`
  (`config/fortify.php:18,48-50,63,89-104,134`). Enabled features:
  `registration`, `resetPasswords`, `emailVerification`, `updatePasswords`
  (`config/fortify.php:164-169`). Two-factor, passkeys, and
  update-profile-information are **not** enabled
  (`fortify@29041e3:src/Features.php:13-16` — feature strings must appear in
  `fortify.features`).
- Login throttle: `RateLimiter::for('login', …)` = 5 requests/minute keyed by
  `strtolower(email)|ip` (`app/Providers/FortifyServiceProvider.php:34-38`),
  referenced by `config/fortify.php:117-121` and applied as route middleware
  `throttle:login` (`fortify@29041e3:routes/routes.php:42-46`). Because a
  limiter is configured, Fortify's pipeline skips its own
  `EnsureLoginIsNotThrottled` (`fortify@29041e3:src/Http/Controllers/AuthenticatedSessionController.php:86`).
- Password rules everywhere: `['required','string', Password::default(),
  'confirmed']` (`app/Actions/Fortify/PasswordValidationRules.php:15-18`).
  `Password::default()` is the framework default; no app-level
  `Password::defaults()` override exists (`app/Providers/AppServiceProvider.php:21-23`
  is empty).
- User model: `App\Models\User` implements `MustVerifyEmail`
  (`app/Models/User.php:18`), uses `HasApiTokens` (`app/Models/User.php:21`),
  hides `password`/`remember_token` (`app/Models/User.php:17`), casts
  `password => hashed`, `email_verified_at => datetime`
  (`app/Models/User.php:38-44`). Fillable: `name,email,password`
  (`app/Models/User.php:16`). DB: `users.id` bigint auto-increment, unique
  `email`, nullable `email_verified_at`
  (`database/migrations/0001_01_01_000000_create_users_table.php:14-22`).

## 2. Web auth surface (session guard `web`, `web` middleware ⇒ CSRF on mutations)

All routes below are registered by Fortify's package routes file
(`fortify@29041e3:routes/routes.php`) under `config('fortify.middleware')` =
`['web']` (`routes/routes.php:27`; `config/fortify.php:104`). All POST routes
are guest-or-auth gated as noted; `views=false` suppresses every GET view
route (`fortify@29041e3:routes/routes.php:31,54-62,75-79,88-92,118-122`).

### 2.1 Login

- `POST /login`, name `login.store`
  (`fortify@29041e3:routes/routes.php:42-46`).
- Middleware: `guest:web` + `throttle:login` (5/min per email+IP,
  `app/Providers/FortifyServiceProvider.php:34-38`).
- Request fields (`fortify@29041e3:src/Http/Requests/LoginRequest.php:25-31`):
  `email` required string, `password` required string, `remember` optional.
  Email is lowercased before auth (`lowercase_usernames`,
  `config/fortify.php:63`; `CanonicalizeUsername` in the login pipeline,
  `fortify@29041e3:src/Http/Controllers/AuthenticatedSessionController.php:87`).
- Success: `200` JSON `{"two_factor": false}` and a session cookie; session
  id regenerated (`fortify@29041e3:src/Http/Responses/LoginResponse.php:18-20`;
  `fortify@29041e3:src/Actions/PrepareAuthenticatedSession.php:34-40`).
- Failure: bad credentials → `422` `ValidationException` on `email`
  (`auth.failed` message) (`fortify@29041e3:src/Actions/AttemptToAuthenticate.php:97-104`);
  missing fields → `422`; throttle → `429`.
- Test: `tests/Feature/FoundationTest.php:221-247` (`test_password_login_reset_and_token_revocation`).

### 2.2 Register

- `POST /register`, name `register.store`
  (`fortify@29041e3:routes/routes.php:81-84`); middleware `guest:web`.
- Request fields: `name` required string ≤255, `email` required email ≤255
  unique (lowercased+trimmed first, `app/Actions/Fortify/CreateNewUser.php:27-40`),
  `password` + `password_confirmation` per §password rules.
- Action: `App\Actions\Fortify\CreateNewUser::create`
  (`app/Actions/Fortify/CreateNewUser.php:25-52`) — creates the `User` and, in
  the same transaction, provisions the personal organization via
  `ProvisionPersonalOrganization` (`app/Actions/Fortify/CreateNewUser.php:42-51`).
- Side effects: `Registered` event fired and session login + regeneration
  (`fortify@29041e3:src/Http/Controllers/RegisteredUserController.php:60-71`).
  Because `User` implements `MustVerifyEmail`, Laravel's framework listener
  sends the verification email (framework default; exercised by
  `tests/Feature/FoundationTest.php:68-92,112-133`).
- Response: `201` empty JSON body (`fortify@29041e3:src/Http/Responses/RegisterResponse.php:19-21`).
  Duplicate email → `422`.
- Until `email_verified_at` is set, all `verified`-gated endpoints return `403`
  (`framework@13.42:src/Illuminate/Auth/Middleware/EnsureEmailIsVerified.php:36-38`).

### 2.3 Logout

- `POST /logout`, name `logout`
  (`fortify@29041e3:routes/routes.php:48-51`); middleware `auth:web` —
  **session only**; a bearer-token-only request gets `401`.
- Response: `204` empty JSON (`fortify@29041e3:src/Http/Responses/LogoutResponse.php:19-21`).
  Invalidates session and regenerates CSRF token
  (`fortify@29041e3:src/Http/Controllers/AuthenticatedSessionController.php:101-112`).

### 2.4 Email verification

- `GET /email/verify/{id}/{hash}`, name `verification.verify`
  (`fortify@29041e3:routes/routes.php:94-97`); middleware `auth:web` +
  `signed` + `throttle:6,1` (default `verification` limiter,
  `fortify@29041e3:routes/routes.php:40`).
- `VerifyEmailRequest::authorize` requires `id` == authenticated user's key
  and `hash` == `sha1(email)` (`fortify@29041e3:src/Http/Requests/VerifyEmailRequest.php:14-24`);
  the `signed` middleware rejects tampered/expired signatures with `403`.
- Response: `204` empty JSON when the request wants JSON; otherwise redirect
  (`fortify@29041e3:src/Http/Responses/VerifyEmailResponse.php:19-22`).
  Idempotent if already verified (`fortify@29041e3:src/Http/Controllers/VerifyEmailController.php:17-27`).
- `POST /email/verification-notification`, name `verification.send`
  (`fortify@29041e3:routes/routes.php:98-101`); `auth:web` + `throttle:6,1`
  → `202` empty JSON (`fortify@29041e3:src/Http/Responses/EmailVerificationNotificationSentResponse.php:19-21`).
- Tests: `tests/Feature/FoundationTest.php:82-87,116-133`.

### 2.5 Password reset (forgot/reset)

- `POST /forgot-password`, name `password.email`
  (`fortify@29041e3:routes/routes.php:64-66`); `guest:web`; field `email`
  required|email (`fortify@29041e3:src/Http/Requests/SendPasswordResetLinkRequest.php:26-29`).
  Success → `200 {"message": "<translated passwords.sent>"}`; unknown email
  → `422` `errors.email` (`fortify@29041e3:src/Http/Responses/SuccessfulPasswordResetLinkRequestResponse.php:36-38`,
  `FailedPasswordResetLinkRequestResponse.php:36-45`).
  Token broker `users`, expiry 60 min, throttle 60 s
  (`config/auth.php:95-101`).
- `POST /reset-password`, name `password.update`
  (`fortify@29041e3:routes/routes.php:68-70`); `guest:web`; fields `token`,
  `email`, `password`, `password_confirmation`
  (`fortify@29041e3:src/Http/Controllers/NewPasswordController.php:55-60`).
  App reset action `ResetUserPassword` validates password rules and rehashes
  (`app/Actions/Fortify/ResetUserPassword.php:22-31`).
  Success → `200 {"message": "<translated passwords.reset>"}`; bad/expired
  token → `422` `errors.email`
  (`fortify@29041e3:src/Http/Responses/PasswordResetResponse.php:37-39`,
  `FailedPasswordResetResponse.php:36-45`). On success
  `CompletePasswordReset` only rotates the remember token and fires
  `PasswordReset` — it does **not** log the user in
  (`fortify@29041e3:src/Actions/CompletePasswordReset.php`).
- `GET /reset-password/{token}?email=…`, name `password.reset`,
  `guest:web` — **app-defined** (`routes/web.php:28-30`); Fortify's own GET
  route is not registered because `views=false`. Returns
  `200 {"token", "email", "submit_to": "/reset-password"}`. This is the
  named target the password-reset notification URL uses (comment at
  `routes/web.php:27`).
- Test: `tests/Feature/FoundationTest.php:237-246`.

### 2.6 Password update & confirmation (session only)

- `PUT /user/password`, name `user-password.update`
  (`fortify@29041e3:routes/routes.php:112-114`); `auth:web` — session only.
  Fields `current_password` (validated `current_password:web`), `password`,
  `password_confirmation` (`app/Actions/Fortify/UpdateUserPassword.php:24-33`).
  Success → `200` empty JSON
  (`fortify@29041e3:src/Http/Responses/PasswordUpdateResponse.php:19-21`)
  and all outstanding reset tokens deleted
  (`fortify@29041e3:src/Http/Controllers/PasswordController.php:25-41`);
  failure → `422` (`errors.current_password` / `errors.password`, error bag
  `updatePassword`).
- `POST /user/confirm-password`, name `password.confirm.store`
  (`fortify@29041e3:routes/routes.php:128-130`); `auth:web`; field `password`
  (`fortify@29041e3:src/Http/Controllers/ConfirmablePasswordController.php:48-65`).
  Success → `201` empty JSON and sets session `auth.password_confirmed_at`
  (`fortify@29041e3:src/Http/Responses/PasswordConfirmedResponse.php:19-21`);
  wrong password → `422` `errors.password`
  (`fortify@29041e3:src/Http/Responses/FailedPasswordConfirmationResponse.php:21-28`).
- `GET /user/confirmed-password-status`, name `password.confirmation`
  (`fortify@29041e3:routes/routes.php:124-126`); `auth:web`; returns
  `200 {"confirmed": bool}` plus `X-Retry-After: <seconds since last confirm>`
  only when confirmed (`fortify@29041e3:src/Http/Controllers/ConfirmedPasswordStatusController.php:21-33`).
  The `seconds` query param can shorten the window; default window is
  `auth.password_timeout` = 10800 s = 3 h (`config/auth.php:115`).
- Test: `tests/Feature/FoundationTest.php:227-229`.

### 2.7 Token issuance (manual pair)

- `POST /tokens`, **no route name** (`routes/web.php:19-25`).
- Middleware: `auth` (default guard `web`, `config/auth.php:18-21` — session
  only) + `verified` + `password.confirm`
  (`Illuminate\Auth\Middleware\RequirePassword`).
- Request: `{"name": "<required string ≤255>"}` (`routes/web.php:20`).
- Response: `201 {"token": "<id>|<secret>"}`
  (`routes/web.php:22-24`). The token is a Sanctum PAT with abilities
  `["foundation"]` (`routes/web.php:23`); plaintext shown once — only the
  SHA-256 hash is stored (`sanctum@a28ea5d:src/HasApiTokens.php:60-71`,
  `src/PersonalAccessToken.php:58-67`). Plaintext format is
  `<token-id>|<40-char random + crc32 suffix>`
  (`sanctum@a28ea5d:src/HasApiTokens.php:60-89`).
- Errors: unauthenticated → `401`; unverified email → `403`; password not
  confirmed within 3 h → `423 {"message":"Password confirmation required."}`
  (`framework@13.42:src/Illuminate/Auth/Middleware/RequirePassword.php:72-79`);
  missing `name` → `422`.
- Tests: `tests/Feature/FoundationTest.php:227-235,457`.

## 3. `/api/*` auth model and identity

All `/api` routes sit in one group:
`auth:sanctum` + `verified` + `RequireFoundationAbility`
(`routes/api.php:19`).

- `auth:sanctum`: Sanctum's guard first tries the configured session guards
  (`sanctum.guard = ['web']`, `config/sanctum.php:40`) — i.e. an authenticated
  web session works on `/api/*` for stateful-domain requests — then falls back
  to `Authorization: Bearer <id>|<secret>` PAT auth
  (`sanctum@a28ea5d:src/Guard.php:30-75`). Token expiry: `sanctum.expiration`
  is `null` (`config/sanctum.php:53`); per-token `expires_at` and Sanctum
  `created_at`-based expiry are still honored
  (`sanctum@a28ea5d:src/Guard.php:121-140`). Bearer format is `<id>|<secret>`
  (`sanctum@a28ea5d:src/Guard.php:100-118`, `src/PersonalAccessToken.php:58-67`).
- `verified`: `email_verified_at` must be non-null → `403` for JSON
  (`framework@13.42:src/Illuminate/Auth/Middleware/EnsureEmailIsVerified.php:36-38`).
- `RequireFoundationAbility` (`app/Http/Middleware/RequireFoundationAbility.php:13-24`):
  `abort_unless($user->tokenCan('foundation'), 403)`. For session auth the
  access token is a `TransientToken` whose `can()` returns `true`
  (`sanctum@a28ea5d:src/TransientToken.php:15-17`); for PATs the `abilities`
  JSON must contain `foundation` or `*` (`sanctum@a28ea5d:src/PersonalAccessToken.php:77-81`).
  PATs carrying `amp_account_association_id` additionally require a live,
  unrevoked association (`RequireFoundationAbility.php:17-21`) — see §9.
- Unauthenticated → `401 {"message":"Unauthenticated."}` even without an
  `Accept: application/json` header (JSON rendering is forced globally,
  `bootstrap/app.php:18-20`) — proven by
  `tests/Feature/FoundationTest.php:194-201`.
- All authorization denials for non-members surface as **404** (policies use
  `Response::denyAsNotFound()`), while members lacking the required role get
  **403** — see §5.

### 3.1 `GET /api/me` — `routes/api.php:20`

- Returns the authenticated `User` model JSON with `personalOrganization`
  eager-loaded (`$request->user()->load('personalOrganization')`).
- Shape (incidental field order): `{id, name, email, email_verified_at,
  created_at, updated_at, personal_organization: {id, slug, name, kind,
  personal_owner_user_id, created_at, updated_at} | null}`. `password` and
  `remember_token` are hidden (`app/Models/User.php:17`); no `organizations`
  list is included.
- Tests: `tests/Feature/FoundationTest.php:81-87,131-133`.

### 3.2 `DELETE /api/token` — `routes/api.php:21-26`

- Self-revocation of the *current* access token. Requires the current token
  to be a `PersonalAccessToken`; session (TransientToken) access →
  `400 "Use a bearer token to revoke itself."` (`routes/api.php:22`).
- Success → `204` empty (`routes/api.php:23-25`). After revocation the same
  bearer token gets `401` on `/api/me`
  (`tests/Feature/FoundationTest.php:232-235`).
- Note: there is **no** endpoint to list tokens; revocation is self-only.

## 4. Organizations

Route group `Route::scopeBindings()->prefix('/organizations/{org}')`
(`routes/api.php:30-51`). `{org}` binds `Organization` by `id` (ULID);
scoped child bindings resolve through `Str::plural(Str::camel($param))`
relations (`framework@13.42:src/Illuminate/Database/Eloquent/Model.php:2594-2618`,
`src/Illuminate/Routing/ImplicitRouteBinding.php:42-58`), so `{repo}` binds via
`Organization::repos()` and `{invitation}` via `Organization::invitations()` —
a child ID belonging to another org yields `404`. `{member}` uses
`withoutScopedBindings()` and membership is re-checked inside
`ChangeMembership` (`routes/api.php:34-35`,
`app/Actions/ChangeMembership.php:17`).

Organization model: `HasUlids` (string ULID PK), `$guarded=['id']`
(`app/Models/Organization.php:10-14`); DB columns `id, slug (unique), name,
kind, personal_owner_user_id (unique, nullable), timestamps` plus CHECK
constraint tying `kind`↔`personal_owner_user_id`
(`database/migrations/2026_11_15_000000_create_organizations_and_repos.php:12-20`).
Org JSON: `{id, slug, name, kind, personal_owner_user_id, created_at,
updated_at}` (`kind` ∈ `personal|shared`).

### 4.1 `GET /api/organizations` — `routes/api.php:27` → `OrganizationController@index` (`app/Http/Controllers/OrganizationController.php:18-21`)

- Lists orgs the user belongs to via the `organization_user` pivot
  (`$request->user()->organizations()`). The personal org is included because
  provisioning also attaches the owner with `role=owner`
  (`app/Actions/ProvisionPersonalOrganization.php:31`).
- Pagination: `orderBy('id')->paginate()` — `LengthAwarePaginator`, **15 per
  page**, `?page=N` query param; `per_page` is not client-settable
  (`framework@13.42:src/Illuminate/Database/Eloquent/Builder.php:1179-1185`,
  `Model::$perPage` default 15; no override in the app).
- Envelope (`framework@13.42:src/Illuminate/Pagination/LengthAwarePaginator.php:206-223`):
  `{current_page, data:[org…], first_page_url, from, last_page, last_page_url,
  links:[{url,label,active}], next_page_url, path, per_page, prev_page_url,
  to, total}`.
- Incidental quirk: because `organizations()` is a `BelongsToMany` with
  `withPivot('role')->withTimestamps()` (`app/Models/User.php:23-26`) and
  `BelongsToMany::paginate` re-adds `*` + pivot columns
  (`framework@13.42:src/Illuminate/Database/Eloquent/Relations/BelongsToMany.php:1106-1115,1069-1098`),
  each `data` item carries a `pivot` object `{organization_id, user_id, role,
  created_at, updated_at}` in addition to org fields.
- Test: `tests/Feature/FoundationTest.php:266-267` (`data.*.id`).

### 4.2 `POST /api/organizations` — `routes/api.php:28` → `store` (`OrganizationController.php:23-37`)

- Creates a **shared** org. Fields: `name` required string ≤255; `slug`
  required string ≤255 matching `/^[a-z0-9]+(?:-[a-z0-9]+)*$/` and unique;
  `kind` and `personal_owner_user_id` are `prohibited` → `422` if sent
  (`OrganizationController.php:25-29`; test `FoundationTest.php:272`).
- Creator is attached as `role=owner` in the same transaction
  (`OrganizationController.php:31-36`). Response `201` org JSON.
- Errors: `422` validation (incl. duplicate slug); no other conflict codes.

### 4.3 `GET /api/organizations/{org}` — `routes/api.php:31` → `show` (`OrganizationController.php:39-44`)

- `Gate::authorize('view', $org)`; non-member (or personal-org non-owner) →
  `404` via `denyAsNotFound` (`app/Policies/OrganizationPolicy.php:11-18`).
  Response `200` org JSON.

### 4.4 `PATCH /api/organizations/{org}` — `routes/api.php:32` → `update` (`OrganizationController.php:46-57`)

- Field `name` required string ≤255 only. `Gate::authorize('manage', $org)` —
  shared org + pivot `role=owner` required (`OrganizationPolicy.php:20-29`);
  non-owner member → `403`, non-member → `404`. Row locked during update.
  Response `200` org JSON.

### 4.5 `GET /api/organizations/{org}/members` — `routes/api.php:33` → `members` (`OrganizationController.php:59-64`)

- `view` gate; paginated `org->users()` ordered by `users.id`, 15/page.
- Intended select is `users.id, users.name` (`OrganizationController.php:63`),
  **but** `BelongsToMany::paginate` re-adds `*` + pivot columns
  (`framework@13.42:src/Illuminate/Database/Eloquent/Relations/BelongsToMany.php:1106-1115`),
  so each `data` item is a full user serialization (password/remember_token
  hidden) **plus** `pivot` `{organization_id, user_id, role, created_at,
  updated_at}`. Member emails are therefore exposed in this list.

### 4.6 `PATCH /api/organizations/{org}/members/{member}` — `routes/api.php:34` → `changeMember` (`OrganizationController.php:66-72`)

- `role` required ∈ `{owner, member}` (`OrganizationController.php:68`).
- Delegates to `ChangeMembership::handle` (`app/Actions/ChangeMembership.php:12-28`):
  re-locks org, requires `manage` (owner-only), `404` if `{member}` is not a
  member (`firstOrFail`, `ChangeMembership.php:17`), `409` when demoting or
  removing the **last owner** (`ChangeMembership.php:18-20`).
- Response `204` empty.

### 4.7 `DELETE /api/organizations/{org}/members/{member}` — `routes/api.php:35` → `removeMember` (`OrganizationController.php:74-79`)

- Same action with `role=null` → detach. Same `manage`/`404`/last-owner `409`
  semantics. Response `204`.
- Tests: `tests/Feature/FoundationTest.php:289-343`,
  `tests/Feature/ConcurrencyTest.php:212-237` (concurrent owner removals).

## 5. Authorization model (policies)

- `OrganizationPolicy::view` (`app/Policies/OrganizationPolicy.php:11-18`):
  `kind=personal` → only `personal_owner_user_id === user.id`; `kind=shared` →
  any row in `organization_user`. Denial is `denyAsNotFound` → **404**.
- `OrganizationPolicy::manage` (`OrganizationPolicy.php:20-29`): requires
  `view` first, then `kind=shared` **and** pivot `role=owner`; members who can
  view but aren't owners get plain `deny` → **403**.
- `RepoPolicy` (`app/Policies/RepoPolicy.php:9-30`): `view`/`update` delegate to
  org `view` (any member can read **and update** repo metadata); `delete`
  requires org `view` for personal orgs (i.e. owner only) or org `manage` for
  shared orgs (owner role only) — repo `creator_id` does **not** grant delete
  (`RepoPolicy.php:21-29`; test `FoundationTest.php:515-541`).
- Membership rows live in `organization_user(organization_id, user_id,
  role ∈ {owner,member}, timestamps)` PK `(organization_id,user_id)`
  (`database/migrations/2026_11_15_000000_create_organizations_and_repos.php:22-28`).

## 6. Repos

Repo model: `HasUlids`, `$guarded=['id']`, `creation_payload` hidden from JSON
(`app/Models/Repo.php:9-20`). DB: `repos(id ULID, organization_id FK,
creator_id FK, slug, name, remote_url nullable ≤2048, creation_key uuid,
creation_payload json, exchange_sequence bigint default 0, timestamps)` with
`UNIQUE(organization_id, slug)` and `UNIQUE(organization_id, creation_key)`
(`database/migrations/2026_11_15_000000_create_organizations_and_repos.php:40-52`,
`database/migrations/2026_11_15_011707_create_repo_exchange_tables.php:11-13`).
Repo JSON (incidental order): `{id, organization_id, creator_id, slug, name,
remote_url, creation_key, exchange_sequence, created_at, updated_at}`.

### 6.1 `GET /api/organizations/{org}/repos` — `routes/api.php:39` → `RepoController@index` (`app/Http/Controllers/RepoController.php:18-23`)

- Org `view` gate → `404` for non-members; `orderBy('id')->paginate()` — 15/page,
  `?page=` envelope as §4.1. HasMany relation → plain repo objects, no pivot.

### 6.2 `POST /api/organizations/{org}/repos` — `routes/api.php:40` → `store` (`RepoController.php:25-57`)

- **Creation-key idempotency.** Fields (`RepoController.php:27-33`):
  `name` required ≤255; `slug` required ≤255 slug-regex; `remote_url`
  nullable ≤2048 validated+normalized by `App\Rules\RemoteUrl`
  (`app/Rules/RemoteUrl.php:18-48` — accepts `scheme://…`, `host/path`,
  `git@host:path`, `[v6]:port/path`; strips userinfo, default ports, `.git`,
  trailing `/`; stores `host/path` with lowercased host);
  `creation_key` **required uuid**; `organization_id`, `creator_id`, `id` are
  `prohibited` → `422`.
- Inside a transaction with the org row locked (`RepoController.php:37-56`):
  - existing repo with same `(org, creation_key)`: compares stored
    `creation_payload` field-by-field (`name`,`slug`,`remote_url`) with strict
    `===` against the normalized payload — identical → `200` existing repo;
    different → `409 "Creation key already used with different metadata."`
    (`RepoController.php:40-48`). JSON key order of the original payload is
    irrelevant (test `FoundationTest.php:203-219`).
  - no key match but slug taken → `409 "Repo slug already in use."`
    (`RepoController.php:49`).
  - otherwise creates repo (`creator_id` = caller, `exchange_sequence=0`) →
    `201` repo JSON.
- Only org `view` (membership) is required — members can create repos
  (`RepoController.php:39`; test `FoundationTest.php:393-413`).
- Tests: `FoundationTest.php:203-219,345-391`; `ConcurrencyTest.php:239-251`.

### 6.3 `GET /api/organizations/{org}/repos/{repo}` — `routes/api.php:41` → `show` (`RepoController.php:59-64`)

- `Gate::authorize('view', $repo)` → org membership; outsider → `404`
  (scoped binding also yields `404` cross-tenant, `FoundationTest.php:383-384`).
  `200` repo JSON.

### 6.4 `PATCH /api/organizations/{org}/repos/{repo}` — `routes/api.php:42` → `update` (`RepoController.php:116-137`)

- Updatable: `name` (sometimes required ≤255), `remote_url` (sometimes
  nullable, re-normalized). `id`, `organization_id`, `creator_id`,
  `creation_key`, `slug` all `prohibited` → `422`
  (`RepoController.php:118-123`; test `FoundationTest.php:385-390`).
- Requires org `view` then repo `update` (= org `view`) — any member can
  rename/edit remote (`RepoPolicy.php:16-19`). `200` repo JSON.

### 6.5 `GET /api/organizations/{org}/repos/{repo}/deletion` — `routes/api.php:43` → `deletion` (`RepoController.php:66-78`)

- Delete preview. `lockForDeletion` (`RepoController.php:105-114`): locks org
  + repo rows, org `view` then repo `delete` policy — shared org non-owner
  member → `403`, outsider → `404` (`FoundationTest.php:515-559`).
- `200 {"repo": <repo JSON>, "changes": <count repo_changes>, "origins":
  <count repo_origins>, "blobs": <count repo_blobs>}` — exact shape asserted
  by `FoundationTest.php:484-486`.

### 6.6 `DELETE /api/organizations/{org}/repos/{repo}` — `routes/api.php:44` → `destroy` (`RepoController.php:80-103`)

- Same authorization as preview. In one transaction deletes `repo_changes`,
  `repo_origins`, `repo_blobs` rows and the repo (`RepoController.php:82-88`);
  then best-effort deletes storage prefix `blobs/{repo->id}/` on disk
  `filesystems.sync_blob_disk` (`RepoController.php:94-100`; failures are
  reported, response still `204`).
- Response `204` empty. Post-delete the repo and all scoped routes → `404`.
- Tests: `FoundationTest.php:451-586`; `ConcurrencyTest.php:252-333`.

## 7. Exchange (origins + changes feed)

Tables: `repo_origins(repo_id, installation_id uuid, user_id, revoked_at
nullable, PK(repo_id,installation_id))` and `repo_changes(repo_id,
sequence bigint, installation_id, group_id ulid, source_repo_id ulid, source
text, uploader_id, received_at timestamptz, PK(repo_id,sequence),
UNIQUE(repo_id,installation_id,group_id), FK(repo_id,installation_id)→
repo_origins)` (`database/migrations/2026_11_15_011707_create_repo_exchange_tables.php:14-33`).
`repos.exchange_sequence` is the per-repo monotonic counter
(`…011707…:11-13`).

All routes require org `view` (any member) via `ExchangeController::lock`
(`app/Http/Controllers/ExchangeController.php:147-153`) plus route middleware.
Cross-tenant → `404`; non-member → `404`.

### 7.1 `POST /api/organizations/{org}/repos/{repo}/origins` — `routes/api.php:45` → `ExchangeController@origin` (`ExchangeController.php:15-30`)

- Field `installation_id` required uuid (`ExchangeController.php:17`).
- Registers (repo, installation) → caller `user_id`. Idempotent re-POST by the
  **same user while unrevoked** → `200 {"installation_id": "…"}` (echoes
  only the validated input, `ExchangeController.php:28`). Existing origin
  owned by another user or revoked → `403` (`ExchangeController.php:22-23`).
- Non-member → `404`.

### 7.2 `DELETE /api/organizations/{org}/repos/{repo}/origins/{installation}` — `routes/api.php:46` → `revoke` (`ExchangeController.php:32-46`)

- `{installation}` is a raw string path param (no model binding). Unknown
  installation → `404` (`ExchangeController.php:37`). Origin owner may revoke
  own origin; otherwise requires org `manage` (owner role)
  (`ExchangeController.php:38-40`). Sets `revoked_at` (idempotent — repeat
  calls still return `200 {"revoked": true}`).
- After revocation: origin owner can no longer upload (`403`) but feed reads
  continue (`tests/Feature/ExchangeTest.php:66-70`).

### 7.3 `POST /api/organizations/{org}/repos/{repo}/changes` — `routes/api.php:47` → `upload` (`ExchangeController.php:48-127`)

- Request: `{"changes": [ {version:1, installation_id:uuid, group_id:ulid,
  source_repo_id:ulid, source:"<JSON string>"}, … ]}` — `changes` required
  non-empty array; `version` must be `1`; ids uuid/ulid
  (`ExchangeController.php:50-57`).
- Per change, under repo row lock:
  - `(repo_id, installation_id)` origin must exist, be unrevoked, and belong
    to the caller → else `403` (`ExchangeController.php:63-65`).
  - `source` must decode to an object with `Host === installation_id`,
    non-empty list `Actions` (`ExchangeController.php:66-68`) → else `422`.
  - Inner source validation (`ExchangeController.php:69-97`): `Version`
    optional integer (opaque — any int incl. future versions accepted,
    `ExchangeTest.php:79-128`); each `Actions[i]` requires `Baseline`,
    `Parent` (present strings), `Ancestors` (nullable array of
    `{Subject:ulid, Event:ulid, NativeEvent?:string}`), `Event{ID:ulid,
    Subject:ulid, Type:string, Actor:string, OccurredAt:ISO-8601-with-zone
    regex, Causation:ulid, Correlation:ulid, Repo:ulid, Clone?, Worktree?,
    Payload?}`. Violations → `422`.
  - Group integrity (`ExchangeController.php:98-108`): event IDs must be
    Crockford ULIDs, unique within the group; first action's `Event.ID` must
    equal `group_id` with `Causation == ID`; each later action's `Causation`
    must reference an earlier-seen event ID; every event's `Correlation` must
    equal `group_id` and `Repo` must equal `source_repo_id` → else `422`.
  - Idempotent ingest: same `(repo_id, installation_id, group_id)` with
    identical `source` + `source_repo_id` returns the existing `sequence`;
    same key with different bytes → `409 "Immutable source identity reused."`
    (`ExchangeController.php:109-116`). The whole batch is atomic — one bad
    change rolls back all (`ExchangeTest.php:45-47`).
- New rows get `sequence = ++repos.exchange_sequence` under the repo lock
  (`ExchangeController.php:117-123`).
- Response `200 {"sequences": [<int>, …]}` aligned with input order
  (`ExchangeController.php:125`).
- Errors: `403` origin not owned/unrevoked; `409` identity reuse; `422`
  validation; `404` non-member/cross-tenant.

### 7.4 `GET /api/organizations/{org}/repos/{repo}/changes` — `routes/api.php:48` → `download` (`ExchangeController.php:129-145`)

- Query `after` optional integer ≥0 (`ExchangeController.php:131`; negative →
  `422`, `ExchangeTest.php:49`). Returns up to **100** rows with
  `sequence > after`, ordered by `sequence` (`ExchangeController.php:136-137`).
- Response `200 {"changes": [{version:1, sequence, installation_id, group_id,
  source_repo_id, source, uploader_id, received_at}, …], "cursor": <last
  sequence or `after` if empty>}` (`ExchangeController.php:137-143`).
  `source` is the verbatim stored JSON **string**; `received_at` is a
  timestamptz serialized ISO-8601. Any member may read the full feed
  regardless of origin ownership (`ExchangeTest.php:59-60,70`).
- Tests: `tests/Feature/ExchangeTest.php` (whole file),
  `tests/Feature/ConcurrencyTest.php:335-370`.

## 8. Blobs (content-addressed, 32 MiB cap)

Table `repo_blobs(repo_id, digest char(64), byte_length bigint, storage_path,
uploader_id, received_at, PK(repo_id,digest))`
(`database/migrations/2026_11_25_081444_create_repo_blobs_table.php:11-19`).
Route constraint: `{digest}` must match `[0-9a-f]{64}` else `404`
(`routes/api.php:49-50`; `BlobTest.php:295-302`).

- Whole-object cap `MAX_BYTES = 32 * 1024 * 1024` (`BlobController.php:24`).
- Storage backend abstraction: disk `filesystems.sync_blob_disk`
  (`config/filesystems.php:18`, env `SYNC_BLOB_DISK`, default `local` →
  `storage/app/private`; `.env.example:29-36` documents the `s3` option).
  `WithBlobStorage` (`app/Actions/WithBlobStorage.php:29-34`) passes through
  non-S3 disks unchanged; for `AwsS3V3Adapter` it wraps the disk with a
  private client enforcing a **15 s total deadline** across retries
  (`WithBlobStorage.php:27,36-44`), bounding `GetObject` response bodies to
  `length+1` bytes (`WithBlobStorage.php:68-90`), throwing
  `BlobStorageResponseTooLarge` (`app/Actions/BlobStorageResponseTooLarge.php`)
  on overflow, and logging non-secret attempt diagnostics
  (`WithBlobStorage.php:104-115`). Any storage failure/timeout/corruption →
  `503 "Blob storage unavailable."` (`BlobController.php:77-80,122-125`).

### 8.1 `PUT /api/organizations/{org}/repos/{repo}/blobs/{digest}` — `routes/api.php:49` → `BlobController@store` (`app/Http/Controllers/BlobController.php:26-95`)

- Request: raw body bytes (any content type; tests use `application/octet-stream`
  or none) + parameter `length` = declared byte count, required integer
  `1..33554432` (`BlobController.php:28-31`; supplied as `?length=` query in
  practice, `BlobTest.php:37`). The 32 MiB validation cap is here; the body is
  buffered in memory (comment `BlobController.php:19-24`).
- Pre-check (separate short transaction, `BlobController.php:35-42`): if a
  `repo_blobs` row exists for `(repo,digest)` with a **different**
  `byte_length` → `409 "Immutable blob identity reused."` before the body is
  consumed. `CONTENT_LENGTH > 32 MiB` → `413 "Blob too large."`
  (`BlobController.php:44-47`); actual body `> 32 MiB` → `413`
  (`BlobController.php:51`); `strlen(body) !== length` → `422 "Blob length
  mismatch."`; `sha256(body) !== digest` → `422 "Blob digest mismatch."`
  (`BlobController.php:52-53`).
- Write path (`BlobController.php:55-94`): object stored at
  `blobs/{repo->id}/{digest}` with `visibility=private`; verified by re-read +
  streaming SHA-256 (`hasVerifiedBytes`, `BlobController.php:137-161`). Already
  verified bytes are never overwritten (`BlobController.php:64-76`); corrupt
  but readable objects are overwritten+reverified; unreadable objects → `503`
  (no destructive retry, `BlobTest.php:393-456`). SQL row inserted only after
  verified bytes exist; no compensating delete on commit failure — orphans are
  safe and reused (`BlobController.php:82-91`, `BlobTest.php:458-500`).
- Authorization: `lock($org,$repo,'update')` — org `view` + repo `update`
  (= org view) → any member may upload; outsider → `404`
  (`BlobController.php:163-171`, `BlobTest.php:324-363`).
- Responses: `201 {"digest","byte_length","created":true}` on insert;
  `200 {…,"created":false}` on exact retry (`BlobController.php:86,93`).
- `HEAD` on the same URI works implicitly (GET route) returning headers only —
  used as an availability probe (`BlobTest.php:46-48`).

### 8.2 `GET /api/organizations/{org}/repos/{repo}/blobs/{digest}` — `routes/api.php:50` → `BlobController@show` (`BlobController.php:97-135`)

- `view` ability (org membership). Row lookup → `404` if absent; storage
  object missing → `404`; stored bytes failing length/SHA-256 verification →
  `503`; storage errors → `503` (`BlobController.php:100-126`,
  `BlobTest.php:393-416`).
- Success `200` raw bytes with headers `Content-Type: application/octet-stream`,
  `Content-Length`, `X-Blob-SHA256: <digest>`, `Cache-Control: private,
  no-store` (`BlobController.php:128-133`). Blobs are **per-repo**: same digest
  in a sibling repo is a different object (`BlobTest.php:324-342`).

## 9. Out-of-scope surface (exists, exclude from password/manual-pair profile)

- **Amp workload-token exchange**: `POST /api/amp/token`
  (`routes/api.php:15` → `AmpTokenController`, JWT workload-proof → derived
  Sanctum token, `app/Http/Controllers/AmpTokenController.php`).
- **Amp link requests**: `POST /api/amp/link-requests`,
  `POST /api/amp/link-requests/{link}/status` (`routes/api.php:16-17` →
  `AmpLinkRequestController`).
- **Amp browser account linking**: `GET /account/connections/amp`,
  `GET /account/connections/amp/authorize/{link}`, and (session+verified+
  password-confirm) `POST …/authorize/{link}`, `POST …/{association}/revoke`
  (`routes/web.php:8-13` → `AmpConnectionController`).
- Supporting actions: `app/Actions/VerifyAmpProof.php` (JWT/JWKS proof
  verification), `app/Actions/ManageAmpAccountAccess.php` (token issuance +
  link lifecycle), tables `amp_account_associations`, `amp_consumed_proofs`,
  `amp_link_requests`, and the `personal_access_tokens.amp_account_association_id`
  column (`database/migrations/2026_11_28_021720_create_amp_account_associations_table.php:25-26`).
  `RequireFoundationAbility.php:17-21` has an Amp-association check that is a
  no-op for ordinary PATs (column null).
- **Invitations / email onboarding**: `POST /api/invitations/accept`
  (`routes/api.php:29` → `InvitationController@accept`),
  `GET|POST /api/organizations/{org}/invitations`,
  `DELETE …/invitations/{invitation}` (`routes/api.php:36-38`), mail via
  `App\Notifications\OrganizationInvited` (`app/Notifications/`),
  `organization_invitations` table. Needed only if the server profile must
  support shared-org onboarding; membership/role *enforcement* (§4.6-4.7, §5)
  is in scope.
- **Fortify features not enabled**: two-factor (`/two-factor-challenge`,
  `/user/two-factor-*`), passkeys (`/passkeys/*`, `/user/passkeys*`),
  `PUT /user/profile-information` — not registered because absent from
  `fortify.features` (`config/fortify.php:164-169`;
  `fortify@29041e3:routes/routes.php:131-217`).
- **S3-specific internals**: `WithBlobStorage`'s AWS attempt/deadline wrapper
  only engages when `sync_blob_disk` resolves to `AwsS3V3Adapter`
  (`app/Actions/WithBlobStorage.php:31-34`); the wire contract is identical
  for `local` disk.
- No SSE/watch/webhook endpoints exist; `routes/console.php` only defines an
  `inspire` command — no scheduled pruning of tokens or amp rows.

## 10. Identity & data model summary

- `users`: bigint `id`, `name`, unique `email` (lowercased), `password`
  (hashed), `email_verified_at` nullable, `remember_token`
  (`database/migrations/0001_01_01_000000_create_users_table.php:14-22`).
- `personal_access_tokens`: bigint `id`, `tokenable` morph, `name`, `token`
  (sha256, unique), `abilities` json, `last_used_at`, `expires_at`,
  `amp_account_association_id` nullable FK
  (`database/migrations/2026_11_14_235246_create_personal_access_tokens_table.php:14-23`,
  `database/migrations/2026_11_28_021720_create_amp_account_associations_table.php:25-26`).
  Plaintext format `<id>|<secret>`; abilities `["foundation"]` issued by
  `POST /tokens`.
- `organizations`: ULID `id`, unique `slug`, `name`, `kind`,
  `personal_owner_user_id` unique nullable + CHECK constraint
  (`database/migrations/2026_11_15_000000_create_organizations_and_repos.php:12-20`).
  Personal org per user is provisioned atomically at registration
  (`app/Actions/ProvisionPersonalOrganization.php:12-35`: ULID id, slug
  `personal-<ulid-lowercase>`, name `"<name>’s personal organization"`
  truncated to fit, kind `personal`, owner attached) and is idempotent under
  the user row lock (`ProvisionPersonalOrganization.php:15-19`).
- `organization_user`: `(organization_id, user_id)` PK, `role ∈ {owner,member}`
  (`database/migrations/2026_11_15_000000_create_organizations_and_repos.php:22-28`).
- `repos`: ULID `id`, `(organization_id, slug)` and `(organization_id,
  creation_key)` unique (`database/migrations/2026_11_15_000000_create_organizations_and_repos.php:40-52`).
- `repo_origins`, `repo_changes`, `repo_blobs`: §7-§8.

## 11. Test coverage map

- Web auth + tokens + orgs + repos + deletion: `tests/Feature/FoundationTest.php`
  (601 lines; signup/verify `:68-192`, headless 401 `:194-201`, repo creation
  idempotency `:203-219`, password login/reset/token `:221-247`, abilities `:249-255`,
  multi-org isolation `:257-274`, personal-org invite/member rejection `:276-287`,
  invitations `:289-321`, owner roles `:323-343`, repo metadata/remote `:345-391`,
  member create `:393-413`, tenant-bound invitations `:415-423`, deletion
  preview/delete `:451-586`).
- Exchange feed: `tests/Feature/ExchangeTest.php` (origins/changes/revoke/delete
  `:16-77`, opaque source Version `:79-128`).
- Blobs: `tests/Feature/BlobTest.php` (round-trip/HEAD/idempotent `:29-59`,
  S3 deadline/bounds `:61-220`, 32 MiB cap `:257-270`, digest/length rejects
  `:272-322`, scoping `:324-363`, delete sweep `:365-391`, corrupt/missing
  repair `:393-416`, storage failure `:418-456`, commit-failure orphans
  `:458-500`, failed cleanup `:502-522`).
- Concurrency: `tests/Feature/ConcurrencyTest.php` (provisioning `:92`,
  owner races `:212-237`, creation retry `:239`, blob/deletion serialization
  `:252-333`, exchange feed `:335-370`).
- Amp (out of scope): `AmpAccountAccessTest`, `AmpBrowserLinkTest`,
  `AmpProofExchangeTest`.

## 12. UNRESOLVED / caveats

- **Fortify/framework internals** are cited at pinned package commits because
  the worktree has no `vendor/` install; line numbers were read from the exact
  tagged sources (`composer.lock` refs), not executed. `php artisan route:list`
  was unavailable, so route-name/middleware attribution for Fortify routes is
  from `fortify@29041e3:routes/routes.php` + `config/fortify.php`.
- `Password::default()` minimum is the framework default (believed min 8); no
  app override found, but the exact composed rule set is
  `Password::default()` internals — treat as "framework default" rather than a
  pinned guarantee.
- `GET /api/organizations/{org}/members` intended `select(users.id,users.name)`
  is widened to `users.*` + pivot by `BelongsToMany::paginate`
  (`OrganizationController.php:63` + `framework@13.42:src/Illuminate/Database/Eloquent/Relations/BelongsToMany.php:1106-1115`)
  — whether clients depend on the narrower shape is a client-side question;
  flag for the client inventory agent.
- The `login` throttle's `429` body is framework default (`{"message":"Too
  Many Attempts."}`); not asserted in app tests.
- `GET /api/me` for a user whose personal org provisioning somehow failed
  would return `personal_organization: null`; provisioning is transactional
  with registration (`CreateNewUser.php:42-51`) so this is defensive only.
