# CronPhi: restaurant & café table ordering backend

The Go backend (a modular monolith on PostgreSQL) for the table-ordering system described in
[PRD.md](PRD.md). It covers the guest PWA, waiter app, kitchen display and admin console. This
repository is at **Phase 0, Foundations** (PRD §11.1).

## Phase 0 status

| Scope (PRD §11.1) | Delivered |
| --- | --- |
| Repo, CI | Go module, `Makefile`, Dockerfile, GitHub Actions: sqlc drift check, gofmt, vet, staticcheck, govulncheck, race tests on PostgreSQL 16, image build |
| Schema | Full v1 data model (§9.3) in `db/migrations/00001_init.sql`: UUID v7 keys, BIGINT money, partial unique indexes (one open session per table, PIN unique among open sessions), append-only audit log, outbox |
| Auth | Staff login (email + password, or phone + 6-digit PIN), admin TOTP 2FA, 15 min access JWT, 12 h rotating refresh cookie with reuse detection, lockout, guest device tokens, registered KDS/waiter devices, server-side role checks on every route |
| Outbox + WebSocket hub | Transactional outbox, LISTEN/NOTIFY tailer on every instance, `/ws` with topics per identity, replay from `seq`, `resync_required`, 20 s heartbeat / 45 s timeout, polling fallback `/api/v1/events` |
| Admin menu and tables | Tax classes, categories (with time windows), items, modifier groups, modifiers, 86 toggle; areas, tables, random 8-char QR codes, QR PNG, printable QR card PDF, QR regeneration; settings, staff, devices |

**Exit criteria:** "Menu and tables editable; events reach a test client". Both are covered by the
end-to-end tests in `internal/app/app_test.go` and by `cmd/wsclient`.

Not in Phase 0 (they arrive with their phases): table state changes, seat requests, sessions and
PINs, ordering, the KDS ticket flow, billing, and all front-ends. The tables for them already exist.

## Quick start

Requirements: Go 1.27+ and PostgreSQL 16+. Docker is optional; it's only used for the database.

```bash
cp .env.example .env
# fill JWT_SECRET, ENCRYPTION_KEY, LOOKUP_KEY:  head -c 32 /dev/urandom | base64
make db-up                     # or point DATABASE_URL at any PostgreSQL 16+
make bootstrap OUTLET="Demo Café" NAME="Owner" EMAIL=owner@example.com
make run                       # migrates on start, serves :8080, metrics on :9090
```

`bootstrap` prints a TOTP secret once. Add it to an authenticator app, because admin login needs it:

```bash
curl -s localhost:8080/api/v1/staff/auth/login -H 'Content-Type: application/json' \
  -d '{"email":"owner@example.com","password":"…","totp_code":"123456"}'
```

Watch live events with the test client:

```bash
go run ./cmd/wsclient -url ws://localhost:8080/ws -auth "Bearer <access_token>"
```

Tests: `make test` runs the unit tests plus the end-to-end tests against `TEST_DATABASE_URL`. That
database's `public` schema is **dropped and recreated**, so use a dedicated one.

## Layout

```
cmd/server            serve | migrate up|down|status | bootstrap
cmd/wsclient          live-event test client (reconnects with ?since=)
db/migrations         goose migrations (embedded in the binary)
db/queries            SQL for sqlc → internal/platform/db/dbgen
internal/auth         login, refresh, logout, device tokens, auth middleware
internal/admin        settings, staff, devices, bootstrap
internal/menu         menu CRUD, GET /menu, 86
internal/floor        areas, tables, QR codes (sessions/PINs in phase 1)
internal/events       outbox, tailer, hub, /ws, /events
internal/audit        append-only audit writer
internal/platform     config, db, crypto, httpx, identity, idempotency, outlet, ratelimit
```

Handlers never touch SQL. Every write that other apps must see runs in one transaction that also
writes its audit row and outbox events.

## API (v1)

Errors always look like `{"error":{"code":"…","message":"…","details":{…}}}`. The codes are 400
validation, 401, 403, 404, 409 conflict, 422 business rule, 423 locked and 429 rate limited.
`PATCH` bodies are partial: omitted fields stay as they are, and `null` clears a field that can be
null. A POST that carries `Idempotency-Key` runs once per caller and key; a retry gets the stored
response back, with `Idempotent-Replayed: true`.

| Method + path | Who |
| --- | --- |
| `POST /api/v1/staff/auth/login` · `/refresh` · `/logout`, `GET /api/v1/staff/me` | Staff |
| `POST /api/v1/guest/devices` (optional `{"qr_code"}`) | Anyone |
| `GET /api/v1/guest/tables/{qr_code}` | Guest |
| `GET /api/v1/menu` | Guest, staff, KDS |
| `PATCH /api/v1/staff/menu-items/{id}/availability` | Waiter, manager, chef, KDS |
| `GET /api/v1/admin/menu` | Admin |
| `GET POST /api/v1/admin/tax-classes`, `PATCH DELETE …/{id}` | Admin |
| `GET POST /api/v1/admin/menu/categories`, `PATCH DELETE …/{id}` | Admin |
| `POST /api/v1/admin/menu/items`, `GET PATCH DELETE …/{id}` | Admin |
| `POST /api/v1/admin/menu/items/{id}/modifier-groups`, `PATCH DELETE /api/v1/admin/menu/modifier-groups/{id}` | Admin |
| `POST /api/v1/admin/menu/modifier-groups/{id}/modifiers`, `PATCH DELETE /api/v1/admin/menu/modifiers/{id}` | Admin |
| `GET POST /api/v1/admin/areas`, `PATCH DELETE …/{id}` | Admin |
| `GET POST /api/v1/admin/tables`, `GET PATCH DELETE …/{id}`, `POST …/{id}/qr/regenerate`, `GET …/{id}/qr.png`, `GET /api/v1/admin/tables/qr-cards.pdf[?ids=…]` | Admin |
| `GET PATCH /api/v1/admin/settings` | Admin |
| `GET POST /api/v1/admin/staff`, `PATCH …/{id}`, `POST …/{id}/reset-pin` · `/reset-password` · `/reset-totp` | Admin |
| `GET POST /api/v1/admin/devices`, `POST …/{id}/revoke` | Admin |
| `GET /ws?since=<seq>`, `GET /api/v1/events?since=<seq>` | Staff, KDS, guest |
| `GET /healthz`, `GET /readyz`; Prometheus on `METRICS_ADDR` | — |

Credentials:
- **Staff:** `Authorization: Bearer <jwt>`.
- **Guests:** `Authorization: Device gst_…`.
- **KDS:** `Authorization: Device dev_…`. The KDS logs in once and stays signed in until an admin
  revokes it.
- **Waiter devices:** a waiter or admin device token sent as `X-Device-Token` at login binds the
  staff session to that device for the audit trail.

Admin endpoints require the admin role **and** a TOTP login. An admin who also holds other roles
can log in without a code, but then gets a token without admin rights.

## Live events protocol

Connect to `/ws` with subprotocol `cronphi.v1`. Browsers can't set headers on a WebSocket, so they
authenticate by also offering a subprotocol `bearer.<jwt>` or `device.<token>`. The server picks
topics from the caller's identity:

| Caller | Topics |
| --- | --- |
| Staff | `outlet:{id}:staff` (chefs also get `outlet:{id}:kitchen`) |
| KDS | `outlet:{id}:kitchen` |
| Guest | `outlet:{id}:guests`, `session:{id}`, `seatreq:{id}` |

Messages from the server:

- Events: `{"type":"menu.updated","seq":42,"topic":"…","data":{…},"ts":"…"}`
- Control: `ready` (replay done, live from here), `resync_required` (reload your snapshot) and
  `pong`. A client may send `{"type":"ping"}`.

Clients store the highest `seq` they have applied, ignore anything at or below it, and reconnect
with `?since=<seq>` after any close.

Private close codes:

| Code | Meaning |
| --- | --- |
| 4001 | Too far behind |
| 4002 | Credential expired or revoked: refresh first, then reconnect |
| 4003 | Subscriptions changed |
| 1001 | Server restarting |

Open connections are re-authenticated every minute.

Why this delivers every event exactly once, in order:

1. Outbox writers take a transaction-scoped advisory lock, so `seq` order equals commit order.
2. Each instance's tailer reads `seq > last`, woken by `NOTIFY` and backed by a 1 s poll.
3. Replay registers on the hub before it reads the outbox, then drops duplicates by `seq`.

Events are kept for 24 h; replaying past that window returns `resync_required`.

## Configuration

All configuration is in environment variables; see `.env.example`.

| Variable | Notes |
| --- | --- |
| `JWT_SECRET`, `LOOKUP_KEY` | Base64, ≥ 32 bytes |
| `ENCRYPTION_KEY` | Base64, exactly 32 bytes (AES-256-GCM, for PINs and TOTP secrets) |
| `TRUST_PROXY` | Set to `true` only behind the load balancer, so `X-Forwarded-For` is trusted |
| `COOKIE_SECURE` | Defaults to on, and so does HSTS, unless `APP_ENV=dev` |

## Notes and known limits

- **Rate limits are per instance and in memory.** With N instances the effective limit is up to N
  times higher. Per-IP limits are sized for a whole restaurant sharing one public IP.
- **The audit log can't be updated or deleted.** A trigger blocks it even for the table owner. The
  3-year retention purge (§10.2) will need a privileged maintenance job.
- **Menu photos are stored as URLs (`image_url`).** An upload endpoint and object storage are not
  in Phase 0.
- **Tracing is not in Phase 0.** Logs are structured JSON with request IDs and Prometheus metrics
  are in place; OpenTelemetry tracing (§9.1) is still to do.
