#!/usr/bin/env bash
# Local demo: runs CronPhi on this computer so it can be tried from this browser and from phones on
# the same Wi-Fi. The first start creates a demo café (menu, tables, staff, a kitchen screen) and
# writes the sign-in details to .demo/logins.txt. Data is kept between runs.
#
#   DEMO_DATABASE_URL=postgres://… scripts/demo.sh start    build, start (and seed on first run)
#   scripts/demo.sh stop                                     stop the server
#   scripts/demo.sh info                                     print the links and sign-ins again
#   DEMO_DATABASE_URL=postgres://… scripts/demo.sh reset    wipe the demo data and start fresh
#
# Optional: DEMO_PORT (default 8080), DEMO_HOST (default: this computer's Wi-Fi address),
# GODOT (the Godot 4.7 editor binary) to build the games for PLAY GAME when they aren't built yet.
# The game server (gamesvc) runs next to the main server on 127.0.0.1:DEMO_GAMES_PORT (default 8090).
# Not for production: plain HTTP, development settings.
set -euo pipefail
cd "$(dirname "$0")/.."

STATE=.demo
PORT=${DEMO_PORT:-8080}
GAMES_PORT=${DEMO_GAMES_PORT:-8090}
HOST=${DEMO_HOST:-$(ip -4 route get 1.1.1.1 2>/dev/null | sed -n 's/.* src \([0-9.]*\).*/\1/p')}
HOST=${HOST:-localhost}
BASE="http://$HOST:$PORT"

pid_running() { [[ -f $STATE/server.pid ]] && kill -0 "$(cat "$STATE/server.pid")" 2>/dev/null; }
games_running() { [[ -f $STATE/gamesvc.pid ]] && kill -0 "$(cat "$STATE/gamesvc.pid")" 2>/dev/null; }

stop() {
  if games_running; then
    kill "$(cat "$STATE/gamesvc.pid")"
    for _ in $(seq 50); do games_running || break; sleep 0.2; done
  fi
  rm -f "$STATE/gamesvc.pid"
  if pid_running; then
    kill "$(cat "$STATE/server.pid")"
    for _ in $(seq 50); do pid_running || break; sleep 0.2; done
    echo "Demo server stopped."
  else
    echo "Demo server is not running."
  fi
  rm -f "$STATE/server.pid"
}

need_db() {
  : "${DEMO_DATABASE_URL:?Set DEMO_DATABASE_URL to a PostgreSQL 16+ database for the demo (reset wipes it)}"
}

env_file() {
  mkdir -p "$STATE"
  chmod 700 "$STATE"
  if [[ ! -f $STATE/keys.env ]]; then
    umask 077
    {
      echo "JWT_SECRET=$(head -c 32 /dev/urandom | base64)"
      echo "ENCRYPTION_KEY=$(head -c 32 /dev/urandom | base64)"
      echo "LOOKUP_KEY=$(head -c 32 /dev/urandom | base64)"
      echo "ADMIN_PASSWORD=$(head -c 12 /dev/urandom | base64 | tr -dc 'A-Za-z0-9' | head -c 14)"
    } >"$STATE/keys.env"
  fi
  if ! grep -q '^GAME_TICKET_KEY=' "$STATE/keys.env"; then
    # Game tickets: the main server signs with the private key, the game server checks the public one.
    (umask 077; go run ./cmd/gamesvc keys >>"$STATE/keys.env")
  fi
  set -a
  # shellcheck disable=SC1091
  . "$STATE/keys.env"
  APP_ENV=dev
  DATABASE_URL=$DEMO_DATABASE_URL
  HTTP_ADDR=":$PORT"
  METRICS_ADDR=127.0.0.1:0
  PUBLIC_BASE_URL=$BASE
  COOKIE_SECURE=false
  WEB_DIR=web/dist
  LOG_LEVEL=info
  GAMES_UPSTREAM=http://127.0.0.1:$GAMES_PORT
  set +a
}

start() {
  need_db
  if pid_running; then
    echo "Already running at $BASE"
    info
    return
  fi
  env_file
  echo "Building the server and the web apps…"
  go build -o "$STATE/server" ./cmd/server
  go build -o "$STATE/gamesvc" ./cmd/gamesvc
  if [[ ! -f web/public/games/current.json ]]; then
    if [[ -n ${GODOT:-} ]]; then
      echo "Building the games…"
      scripts/build-games.sh
    else
      echo "Note: the games aren't built, so PLAY GAME will say they're unavailable. Set GODOT to build them."
    fi
  fi
  (cd web && { [[ -d node_modules ]] || npm ci --silent; } && npm run build --silent >/dev/null)

  local first=false
  if [[ ! -f $STATE/seeded ]]; then
    first=true
    echo "Creating the demo café…"
    out=$(BOOTSTRAP_ADMIN_PASSWORD=$ADMIN_PASSWORD "$STATE/server" bootstrap \
      -outlet "CronPhi Demo Café" -admin-name "Owner" -admin-email owner@demo.local 2>&1) || { echo "$out"; exit 1; }
    sed -n 's/.*secret: \([A-Z2-7]*\).*/\1/p' <<<"$out" | head -1 >"$STATE/totp_secret"
    [[ -s $STATE/totp_secret ]] || { echo "bootstrap failed:"; echo "$out"; exit 1; }
  fi

  GAME_TICKET_KEY= GAMES_HTTP_ADDR="127.0.0.1:$GAMES_PORT" setsid nohup "$STATE/gamesvc" >"$STATE/gamesvc.log" 2>&1 &
  echo $! >"$STATE/gamesvc.pid"
  setsid nohup "$STATE/server" serve >"$STATE/server.log" 2>&1 &
  echo $! >"$STATE/server.pid"
  for i in $(seq 100); do
    curl -fsS "http://127.0.0.1:$PORT/readyz" >/dev/null 2>&1 && break
    pid_running || { echo "The server stopped; see $STATE/server.log"; tail -20 "$STATE/server.log"; exit 1; }
    [[ $i == 100 ]] && { echo "The server didn't become ready; see $STATE/server.log"; exit 1; }
    sleep 0.2
  done

  if $first; then
    node scripts/demo-seed.mjs "http://127.0.0.1:$PORT" "$BASE" "$ADMIN_PASSWORD" "$(cat "$STATE/totp_secret")" >"$STATE/logins.txt"
    chmod 600 "$STATE/logins.txt"
    touch "$STATE/seeded"
  fi
  echo
  info
}

info() {
  if [[ -f $STATE/logins.txt ]]; then
    cat "$STATE/logins.txt"
  else
    echo "No demo yet: run  DEMO_DATABASE_URL=… scripts/demo.sh start"
  fi
  if pid_running; then echo "Server: running (log: $STATE/server.log)"; else echo "Server: stopped"; fi
  if games_running; then echo "Game server: running (log: $STATE/gamesvc.log)"; else echo "Game server: stopped"; fi
}

reset() {
  need_db
  stop
  psql "$DEMO_DATABASE_URL" -q -c "DROP SCHEMA public CASCADE; CREATE SCHEMA public" >/dev/null
  rm -f "$STATE/seeded" "$STATE/logins.txt" "$STATE/totp_secret" "$STATE/keys.env"
  start
}

case "${1:-}" in
  start) start ;;
  stop) stop ;;
  info) info ;;
  reset) reset ;;
  *) sed -n '2,13p' "$0" | sed 's/^# \{0,1\}//'; exit 2 ;;
esac
