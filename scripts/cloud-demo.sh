#!/usr/bin/env bash
# Free cloud demo on Render + Neon (see deploy/README.md).
#
#   scripts/cloud-demo.sh keys                         make the secrets once and print them for Render
#   DATABASE_URL=… scripts/cloud-demo.sh seed <url>   create the demo café in the cloud database,
#                                                      through the live site at <url>
#   scripts/cloud-demo.sh info                         print the links and sign-ins again
#
# Secrets and sign-ins stay on this computer in .deploy/ (git-ignored). Keep that folder: the
# server's ENCRYPTION_KEY must match the one used to seed, or sign-in breaks.
set -euo pipefail
cd "$(dirname "$0")/.."
STATE=${CLOUD_DEMO_STATE:-.deploy}

keys() {
  mkdir -p "$STATE"; chmod 700 "$STATE"
  if [[ ! -f $STATE/keys.env ]]; then
    umask 077
    {
      echo "JWT_SECRET=$(head -c 32 /dev/urandom | base64)"
      echo "ENCRYPTION_KEY=$(head -c 32 /dev/urandom | base64)"
      echo "LOOKUP_KEY=$(head -c 32 /dev/urandom | base64)"
      go run ./cmd/gamesvc keys | sed 's/ *#.*//'
      echo "ADMIN_PASSWORD=$(head -c 12 /dev/urandom | base64 | tr -dc 'A-Za-z0-9' | head -c 14)"
    } >"$STATE/keys.env"
  fi
  echo "Paste these into Render (Environment), along with DATABASE_URL from Neon:"
  echo
  grep -v '^ADMIN_PASSWORD=' "$STATE/keys.env"
}

seed() {
  local url=${1:?usage: DATABASE_URL=… scripts/cloud-demo.sh seed https://<your-app>.onrender.com}
  url=${url%/}
  : "${DATABASE_URL:?Set DATABASE_URL to the Neon connection string}"
  [[ -f $STATE/keys.env ]] || { echo "Run  scripts/cloud-demo.sh keys  first"; exit 1; }
  [[ -f $STATE/seeded ]] && { echo "Already seeded:"; info; return; }
  echo "Waiting for $url to be up (a sleeping free instance takes about a minute)…"
  for i in $(seq 60); do
    curl -fsS "$url/readyz" >/dev/null 2>&1 && break
    [[ $i == 60 ]] && { echo "$url/readyz didn't answer; check the Render logs"; exit 1; }
    sleep 5
  done
  set -a; . "$STATE/keys.env"; set +a
  echo "Creating the demo café…"
  out=$(APP_ENV=prod PUBLIC_BASE_URL=$url BOOTSTRAP_ADMIN_PASSWORD=$ADMIN_PASSWORD go run ./cmd/server bootstrap \
    -outlet "CronPhi Demo Café" -admin-name "Owner" -admin-email owner@demo.local 2>&1) || { echo "$out"; exit 1; }
  secret=$(sed -n 's/.*secret: \([A-Z2-7]*\).*/\1/p' <<<"$out" | head -1)
  [[ -n $secret ]] || { echo "bootstrap failed:"; echo "$out"; exit 1; }
  (umask 077; echo "$secret" >"$STATE/totp_secret")
  (umask 077; node scripts/demo-seed.mjs "$url" "$url" "$ADMIN_PASSWORD" "$secret" |
    sed -e 's/CronPhi local demo/CronPhi cloud demo/' \
        -e 's/Open on this computer or any phone on the same Wi-Fi:/Open on any computer or phone:/' \
        -e '/^Note: the demo uses plain HTTP/,/those need HTTPS\./d' >"$STATE/logins.txt")
  touch "$STATE/seeded"
  info
}

info() {
  if [[ -f $STATE/logins.txt ]]; then cat "$STATE/logins.txt"; else echo "Not seeded yet."; fi
}

case "${1:-}" in
  keys) keys ;;
  seed) shift; seed "$@" ;;
  info) info ;;
  *) sed -n '2,11p' "$0" | sed 's/^# \{0,1\}//'; exit 2 ;;
esac
