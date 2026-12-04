# wip-server

Wip Server — a standalone community server intended to be compatible with the Wip client. The current implementation provides the private server runtime, embedded shared account/organization/Repo foundation APIs, and owner-private live operator administration. Synchronization feed/blob exchange, publisher registration, public signup/mail, and complete client pairing remain outside this implementation stage.

## Runtime commands

Build the standalone executable from this checkout:

```sh
CGO_ENABLED=0 GOTOOLCHAIN=go1.27.4 go build -o dist/wip-server ./cmd/wip-server
```

Initialize owner-private state once. The state directory must be empty; repeated initialization refuses to overwrite it.

```sh
dist/wip-server init --state-dir /path/to/private-state   --listen-host 127.0.0.1 --listen-port 8790   --external-url http://127.0.0.1:8790
```

Serve the initialized state:

```sh
dist/wip-server serve --state-dir /path/to/private-state
```

`serve` reads hosting settings stored by `init`; it does not silently create missing state. Runtime health is available at `/health` and reports runtime/authentication/operator capabilities; synchronization remains false until feed/blob exchange is implemented.

Valid state initialized before operator support remains supported: after validating the existing database under the exclusive state lock, `serve` creates a missing owner-private `instance` sidecar from the stored runtime identity. Existing invalid or mismatched sidecars are refused, not overwritten. Missing or invalid databases still fail without replacement.

## Owner-private live operator administration

While `serve` owns the state directory, the same executable also exposes an owner-private Unix socket at `operator.sock` inside that state directory. Operator commands connect to that live socket; they do not open or mutate the SQLite database independently. The serving process verifies the Unix peer owner and the instance identity before dispatching any operation, and the CLI validates the owner-private `instance` file and owner-owned socket. A stale owner-owned socket is replaced only after connection refusal; arbitrary files, wrong-owner endpoints, active endpoints, and mismatched instance identities are refused rather than unlinked or used.

Passwords are never command arguments. Use an owner-private regular file (mode `0600`, not a symlink) with a trailing newline permitted:

```sh
printf '%s\n' 'new password' > /private/password
chmod 600 /private/password

dist/wip-server operator --state-dir /path/to/private-state account create --name 'Ada Example' --email ada@example.test --password-file /private/password

dist/wip-server operator --state-dir /path/to/private-state account reset-password --account ada@example.test --password-file /private/password
```

Available families are `account list/create/reset-password`, `organization list/create/update`, `member list/provision/set/remove`, and `repo list/create/update`. Account, organization, and Repo selectors use precise numeric IDs, emails, ULIDs, or slugs. A selector may be omitted only when exactly one eligible target is visible; otherwise the command refuses before mutation instead of guessing the first match. Responses report the resolved account/organization/Repo target for state-changing operations.

The same executable can be invoked through ordinary SSH on the Server host; no public operator endpoint is exposed:

```sh
ssh server-host 'dist/wip-server operator --state-dir /path/to/private-state organization list --account ada@example.test'
```

The remote path, state directory, and password-file path are interpreted on the Server host. SSH transport security and host authentication are provided by SSH; the Unix operator socket remains local and owner-private.

## Direct HTTP operation

Direct HTTP is a supported initial operating and test path. It is plaintext: HTTP does not encrypt or authenticate transport, so operators should evaluate their network threat model before exposing a listener beyond loopback and use HTTPS, a reverse proxy, or another safer transport where appropriate. Direct HTTP support is operational flexibility, not assurance that any particular network is safe. The actual backend listener is the initialized `--listen-host`/`--listen-port` pair. The `--external-url` authority is the externally correct scheme/host used in runtime URLs and health evidence; it does not by itself change the listener. With no `--trusted-proxy`, forwarded scheme/host headers are ignored. When a reverse proxy is used, initialize with the exact proxy IP/CIDR as `--trusted-proxy` so only that boundary can supply forwarded headers; do not use a wildcard.

For an HTTPS reverse-proxy deployment, initialize with the deliberate external HTTPS authority and the specific trusted proxy boundary. Exact Docker/Xcind profile/network/certificate issuance and real public-TLS deployment qualification are deferred until a suitable Xcind environment is available; they are prerequisites before advertising that deployment profile. See `deploy/xcind/README.md` for the undeployed private Xcind/Traefik profile. Existing standalone Traefik/test-CA qualification is useful evidence, but it is not Xcind qualification.

## Qualification

The repository carries focused disposable-state qualification scripts rather than a broad conformance platform. `scripts/qualify-runtime.sh` preserves the private runtime/storage/drain controls, `scripts/qualify-operator-foundation.sh` exercises owner-private live administration including local SSH transport, `scripts/qualify-operator-tenancy.sh` exercises credential/tenancy/target safety, and `scripts/qualify-compiled-client.py` builds the real Server plus the real Wip client checkout and exercises password login, numeric identity pinning, paginated discovery, bearer/session controls, operator recovery, and foundation Repo creation/replay against a disposable loopback Server. `WIP_CLIENT_CHECKOUT` can select the client checkout; missing prerequisites fail rather than skip.

The compiled-client qualification intentionally stops before publisher registration and complete pairing. Those operations require later synchronization feed/blob/registration implementation; no fake registration endpoint or client-side completion claim is provided.
