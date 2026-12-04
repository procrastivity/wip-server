# Private Xcind/Traefik profile

This is an initial deployment profile only; it has not been deployed. Exact
Docker/Xcind profile/network/certificate issuance and real public-TLS deployment
qualification are deferred until a suitable Xcind environment is available, and
remain prerequisites before advertising this deployment profile. Standalone
Traefik/test-CA qualification is not Xcind qualification. It adopts
the current `wip-cloud` Xcind pattern (an unpublished application service,
ingress through Xcind's Docker/Traefik proxy, and compose-defined state) without
adopting Cloud's PHP runtime, PostgreSQL service, object volume, hosted state,
or broad `TRUSTED_PROXIES=*` configuration.

Reference inputs read for this profile were `/home/beausimensen/Code/wip-cloud`
revision `48e8321fa4b8c1c908f8989fecaf236b207ff255` (`.xcind.sh`,
`compose.yaml`, `docker/php/Dockerfile`, and `config/trustedproxy.php`).

## Topology

- `wip-server` listens only as private backend HTTP on port `8790` inside the
  compose network.
- Xcind/Traefik owns public HTTPS, certificates, and forwarding to
  `server:8790`.
- The compose default network is deliberately fixed to
  `10.89.40.0/24` unless `WIP_SERVER_PROXY_SUBNET` overrides it.
- Initialize the runtime with exactly that subnet as `--trusted-proxy`. The
  backend trusts forwarded scheme/host headers only from that private proxy
  boundary. Do not use `*` here.
- SQLite state lives in the `wip-server-state` volume at
  `/var/lib/wip-server`. No source checkout, PHP/Laravel CLI, Node, worker,
  SMTP, external database, or hosted account is needed at runtime.

## Build and initialize in a disposable environment

The image consumes a locally built standalone binary. Build it first from the
repository root:

```sh
CGO_ENABLED=0 GOTOOLCHAIN=go1.27.4 go build -o dist/wip-server ./cmd/wip-server
```

Then, in a disposable Docker/Xcind environment and substituting the deliberate
public HTTPS authority, initialize once and start the service:

```sh
docker compose -f deploy/xcind/compose.yaml build
docker compose -f deploy/xcind/compose.yaml run --rm server \
  init --state-dir /var/lib/wip-server \
  --listen-host 0.0.0.0 --listen-port 8790 \
  --external-url https://wip-server.example.test \
  --trusted-proxy 10.89.40.0/24
docker compose -f deploy/xcind/compose.yaml up -d
```

`deploy/xcind/xcind.sh` is a template showing the corresponding Xcind export.
It is deliberately not active as repository-root `.xcind.sh`; review and copy it
only in a disposable environment before an explicitly authorized Xcind test.
