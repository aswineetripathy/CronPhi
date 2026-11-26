#!/usr/bin/env bash
# Runs the PRD 10.1 load test: a fresh outlet on LOAD_DATABASE_URL (its public schema is DROPPED),
# one server instance, and cmd/loadtest simulating 100 tables / 600 phones / 20 waiters / 6 KDS.
# Extra arguments go to cmd/loadtest (e.g. -duration 5m).
set -euo pipefail
cd "$(dirname "$0")/.."
: "${LOAD_DATABASE_URL:?set LOAD_DATABASE_URL to a dedicated database (its schema is dropped)}"
work=$(mktemp -d)
trap 'kill "${server_pid:-0}" 2>/dev/null || true; rm -rf "$work"' EXIT

go build -o "$work/server" ./cmd/server
go build -o "$work/loadtest" ./cmd/loadtest
psql "$LOAD_DATABASE_URL" -q -c "DROP SCHEMA public CASCADE; CREATE SCHEMA public" 2>/dev/null

key() { head -c 32 /dev/urandom | base64; }
export APP_ENV=dev DATABASE_URL="$LOAD_DATABASE_URL" JWT_SECRET="$(key)" ENCRYPTION_KEY="$(key)" LOOKUP_KEY="$(key)" \
  HTTP_ADDR=127.0.0.1:18282 METRICS_ADDR=127.0.0.1:19292 COOKIE_SECURE=false LOG_LEVEL=warn \
  PUBLIC_BASE_URL=http://127.0.0.1:18282
password="load-test-password-1"
secret=$(BOOTSTRAP_ADMIN_PASSWORD="$password" "$work/server" bootstrap -outlet "Load test" -admin-name Owner -admin-email owner@load.test \
  | sed -n 's/^  secret: //p')
# SERVER_CPUS pins the server to given cores (e.g. "0-3") to measure it on a fixed budget.
if [[ -n "${SERVER_CPUS:-}" ]]; then
  taskset -c "$SERVER_CPUS" "$work/server" serve >"$work/server.log" 2>&1 &
else
  "$work/server" serve >"$work/server.log" 2>&1 &
fi
server_pid=$!
for _ in $(seq 100); do curl -fs http://127.0.0.1:18282/readyz >/dev/null && break; sleep 0.1; done

status=0
${LOADGEN_CPUS:+taskset -c "$LOADGEN_CPUS"} "$work/loadtest" -base http://127.0.0.1:18282 -admin-email owner@load.test -admin-password "$password" -totp-secret "$secret" "$@" || status=$?
echo
echo "server errors logged: $(grep -c '"level":"ERROR"' "$work/server.log" || true)"
grep '"level":"ERROR"' "$work/server.log" | head -5 || true
curl -s http://127.0.0.1:19292/metrics | grep -E '^(ws_connections|outbox_lag_seconds|events_delivered_total)' || true
exit $status
