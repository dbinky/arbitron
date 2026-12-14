#!/bin/bash
# Entrypoint for the Arbitron dev/test container.
#
# The home directory (/home/arbitron) is a persistent bind mount holding
# config, database, workspaces, the env file with dev's master key, and the
# agent CLIs' logins. The binary and its bundled samples come from the
# read-only builds mount: /opt/arbitron/builds/current/{arbitron,samples}.
set -euo pipefail

ARB_HOME="${HOME:-/home/arbitron}/.arbitron"
ENV_FILE="$ARB_HOME/arbitron.env"
CONFIG="$ARB_HOME/config.yaml"
BIN=/opt/arbitron/builds/current/arbitron

for f in "$ENV_FILE" "$CONFIG"; do
  [ -f "$f" ] || { echo "arbitron-dev: missing $f (run deploy/dev/arbdev.sh init on the host)" >&2; exit 64; }
done
[ -x "$BIN" ] || { echo "arbitron-dev: no binary at $BIN (run deploy/dev/arbdev.sh deploy on the host)" >&2; exit 65; }

# The env file holds ARBITRON_MASTER_KEY; source it rather than passing it via
# `docker run --env-file`, so the key never appears in `docker inspect`.
set -a
# shellcheck disable=SC1090
. "$ENV_FILE"
set +a

exec "$BIN" serve --config "$CONFIG"
