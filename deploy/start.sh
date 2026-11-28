#!/bin/sh
# Starts the game server in the background and the main server in front (deploy/Dockerfile).
# On Render, the public address comes from RENDER_EXTERNAL_URL unless PUBLIC_BASE_URL is set.
set -eu
PUBLIC_BASE_URL=${PUBLIC_BASE_URL:-${RENDER_EXTERNAL_URL:-http://localhost:${PORT:-10000}}}
host=${PUBLIC_BASE_URL#*://}
export PUBLIC_BASE_URL
export ALLOWED_ORIGINS=${ALLOWED_ORIGINS:-${host%%/*}}
export HTTP_ADDR=${HTTP_ADDR:-:${PORT:-10000}}
export METRICS_ADDR=${METRICS_ADDR:-127.0.0.1:9090}
export TRUST_PROXY=${TRUST_PROXY:-true}
export GAMES_UPSTREAM=http://127.0.0.1:8090

if [ -n "${GAME_TICKET_PUBLIC_KEY:-}" ]; then
  # Restart the game server if it ever stops; ordering never depends on it.
  ( while :; do GAME_TICKET_KEY= GAMES_HTTP_ADDR=127.0.0.1:8090 gamesvc || true; sleep 2; done ) &
else
  echo "GAME_TICKET_PUBLIC_KEY not set: PLAY GAME will be unavailable" >&2
fi
exec server serve
