# wip-server

Wip Server — a standalone community server intended to be compatible with the Wip client. Matter 2 is implementing only the private server runtime; synchronization, authentication, account/Repo domain APIs, feed/blob behavior, and private operator administration remain outside this implementation stage.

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

`serve` reads hosting settings stored by `init`; it does not silently create missing state. Runtime health is available at `/health` and intentionally reports only runtime readiness/capabilities, not sync or authentication compatibility.

## Direct HTTP operation

Direct HTTP is a supported initial operating and test path. It is plaintext: HTTP does not encrypt or authenticate transport, so operators should evaluate their network threat model before exposing a listener beyond loopback and use HTTPS, a reverse proxy, or another safer transport where appropriate. Direct HTTP support is operational flexibility, not assurance that any particular network is safe. The actual backend listener is the initialized `--listen-host`/`--listen-port` pair. The `--external-url` authority is the externally correct scheme/host used in runtime URLs and health evidence; it does not by itself change the listener. With no `--trusted-proxy`, forwarded scheme/host headers are ignored. When a reverse proxy is used, initialize with the exact proxy IP/CIDR as `--trusted-proxy` so only that boundary can supply forwarded headers; do not use a wildcard.

For an HTTPS reverse-proxy deployment, initialize with the deliberate external HTTPS authority and the specific trusted proxy boundary. Exact Docker/Xcind profile/network/certificate issuance and real public-TLS deployment qualification are deferred until a suitable Xcind environment is available; they are prerequisites before advertising that deployment profile. See `deploy/xcind/README.md` for the undeployed private Xcind/Traefik profile. Existing standalone Traefik/test-CA qualification is useful evidence, but it is not Xcind qualification.
