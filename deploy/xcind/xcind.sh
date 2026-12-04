# shellcheck shell=bash
# Template only: copy to the repository-root .xcind.sh only when deliberately
# activating this profile in a disposable Xcind environment.

XCIND_APP="wip-server"

XCIND_COMPOSE_FILES=("deploy/xcind/compose.yaml")

# Xcind terminates public HTTPS and forwards private HTTP to this backend.
# Do not publish the backend port directly.
XCIND_PROXY_EXPORTS=(
    "server:8790"
)

XCIND_BINS=(
    "bash:server"
)

# Initialize once before the first `compose up`. The trusted proxy boundary is
# the private compose network CIDR, not `*`.
XCIND_SCRIPTS=(
    "init:
        @compose run --rm server init --state-dir /var/lib/wip-server --listen-host 0.0.0.0 --listen-port 8790 --external-url \${XCIND_WIP_SERVER_APEX_URL} --trusted-proxy \${WIP_SERVER_PROXY_SUBNET:-10.89.40.0/24}"
)
