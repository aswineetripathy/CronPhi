# CronPhi: restaurant & café table ordering

The table-ordering system described in [PRD.md](PRD.md): a Go backend (a modular monolith on
PostgreSQL) and React front-ends for guests and waiters. Phase 0 (Foundations) and **Phase 1
(floor and ordering)** are built (PRD §11.1); the kitchen display, billing actions and admin
console arrive in later phases.

## Phase 1 status

### Front-ends (`web/`)

One React + TypeScript app built with Vite, served by the Go server from `WEB_DIR` (same origin as
the API, so the refresh cookie and WebSocket need no CORS):

| App | Routes | What it does |
| --- | --- | --- |
| Guest PWA | `/t/:code` (QR), `/` (table picker), `/wait/:id`, `/s/:session` | Request or join a table, live "waiting for staff", menu with live 86s, item options and notes, server-priced cart kept in IndexedDB, allergy question, PIN pad, my orders with live status, running bill. Installable; the menu and app shell stay viewable offline, orders never queue offline |
| Waiter app | `/waiter` (loaded only by staff) | Phone + PIN or email login; live floor with state colours *and* labels, badges and "Needs action"; confirm / reject / seat elsewhere; reserve, walk-in; table screen with PIN (hide, regenerate), phones (unlock, remove), allergies, rounds, waiting-for-PIN, bill, order on the guest's behalf; 86 toggles; sound + vibration alerts |

`web/src/live/live.ts` is the live-update client every screen uses. It replays from `since`, applies
each `seq` once, reconnects on 4003, refreshes the token on 4002, backs off between reconnects, runs
its own ping/pong, and polls every 10 s while the socket is down.

```bash
make web-install && make web-dev    # Vite on :5173, proxying /api and /ws to the API on :8080
make web-build                      # web/dist; run the API with WEB_DIR=web/dist to serve it
make web-test                       # typecheck + unit tests
make e2e                            # Playwright: real server + Chromium, guest phone + waiter tablet
```

The browser test `web/e2e/seat-and-order.spec.ts` drives the exit criterion through the real UI:
the guest scans the QR code and requests the table, then the waiter confirms and reads the PIN. The
guest picks a dish, chooses a size and adds a note, then places the order: allergy question, wrong
PIN (attempts left), right PIN, "Round 1 sent". It goes on to check the waiter's table screen, an
add-on round without the PIN, the running bill (₹348.00 with round-off) on both screens, and a live
86 that greys the dish out on the guest's phone.

### Backend

| Scope (PRD §11.1) | Delivered |
| --- | --- |
| Seat requests | Guest requests a table by QR code or picker (C-01..C-06); waiter confirms, rejects with a reason, or seats at another table (W-10, W-11); "Is this the reserved party?"; other groups waiting for the table are told to see staff; 10 min expiry |
| Table state | Empty ↔ Reserved (with reservation details), Empty/Reserved → Booked for walk-ins, Booked → Empty only by closing; optimistic locking with "Table was updated by Ravi just now" (W-12, W-13) |
| Sessions and PINs | 4-digit PIN from `crypto/rand`, no 0000/1234/4321/four-identical, unique among open sessions, AES-GCM at rest, shown only to staff; regenerate (W-21); 5 wrong per device → 5 min lock + waiter alert, waiter unlock (C-33, W-22); 15 wrong across a table → automatic regeneration (10.2); join a running table (C-05); remove a device (10.5) |
| Ordering | Server-priced quote (C-15); place order with `Idempotency-Key` (C-30); PIN on first order, then add-ons go straight through (C-31..C-34, B-01..B-03); 422 with the affected lines when an item is 86'd, a price changed or an option is invalid (C-35); waiter orders on a guest's behalf (W-32); allergies snapshot onto every round (C-20..C-22); orders waiting for the PIN expire after 15 min |
| Views | Waiter floor snapshot with badges and an oldest-first "Needs action" list (W-01..W-03); waiter table screen with PIN, devices, allergies, rounds, orders waiting for PIN and bill (W-20, W-23, W-30, W-40); guest session with live item status and running bill (C-40, C-41) |
| Billing (computation) | Line totals → subtotal → discounts → tax per class on the discounted amount → rounding with its own round-off line (8.1); integer paise throughout |

**Exit criterion:** "A guest can be seated and place a confirmed order end to end". It's covered by
`TestSeatAndOrderEndToEnd` in `internal/app/phase1_test.go`, which drives the whole flow over HTTP
and WebSockets (QR scan → seat request → waiter confirm → PIN → kitchen ticket → add-on → bill).
Concurrency (double-tapped orders, two waiters seating one table, parallel rounds) is covered in
`concurrency_test.go`.

Not yet built: P1 items such as call
waiter / request bill (C-42), waiter approval of rounds after the bill is requested (B-04), and
move or merge tables (W-35). Until B-04 lands, guests can't order after the bill is requested;
waiters still can.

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
web/                  React apps: guest PWA and waiter app (Vite, TypeScript, Playwright e2e)
db/migrations         goose migrations (embedded in the binary)
db/queries            SQL for sqlc → internal/platform/db/dbgen
internal/auth         login, refresh, logout, device tokens, auth middleware
internal/admin        settings, staff, devices, bootstrap
internal/menu         menu CRUD, GET /menu, 86
internal/floor        areas, tables, QR codes, table state, seat requests, sessions, PINs, floor snapshot
internal/ordering     cart pricing, placing orders, rounds, session views
internal/billing      bill computation (pure, unit-tested)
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
| `GET /api/v1/guest/tables` (picker) | Guest |
| `POST /api/v1/guest/seat-requests` (`qr_code` or `table_id`, `party_size`, `guest_name`), `GET …/{id}` | Guest |
| `POST /api/v1/guest/sessions/{id}/join`, `PUT …/allergies`, `GET …/{id}` | Guest |
| `POST /api/v1/guest/sessions/{id}/orders/quote`, `POST …/orders` (`items`, optional `pin`; `Idempotency-Key` required) | Guest |
| `GET /api/v1/staff/floor` | Waiter, manager |
| `POST /api/v1/staff/seat-requests/{id}/confirm` · `/reject` · `/move` | Waiter, manager |
| `PATCH /api/v1/staff/tables/{id}/state` (`state`, `version`, `party_size`, `reservation`) | Waiter, manager |
| `GET /api/v1/staff/sessions/{id}`, `PUT …/allergies`, `POST …/pin/regenerate`, `POST …/devices/{device_id}/unlock` · `/remove` | Waiter, manager |
| `POST /api/v1/staff/sessions/{id}/orders` (`Idempotency-Key` required) | Waiter, manager |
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

### Placing an order

`POST /api/v1/guest/sessions/{id}/orders` with `{"items":[{"menu_item_id","qty","modifier_ids","note","price_version"}]}`:

| Response | Meaning |
| --- | --- |
| 201 `{"status":"confirmed","order":{…}}` | Sent to the kitchen and on the bill |
| 200 `{"status":"confirmed","replayed":true}` | A retry of an order already confirmed under this `Idempotency-Key` |
| 202 `{"status":"pin_required","order":{…}}` | This device isn't verified yet: show the PIN pad, then send the same request with `"pin"` and the **same** key |
| 422 `pin_incorrect` (`details.attempts_left`) · 423 `pin_locked` (`Retry-After`) | Wrong PIN · device locked |
| 422 `order_rejected` (`details.lines[]`: `item_unavailable`, `price_changed`, `invalid_modifiers`) | Fix the highlighted lines and resubmit with a new key |
| 409 `order_expired` | The order waited too long for the PIN; resubmit with a new key |

The order endpoints enforce `Idempotency-Key` inside their own transaction (the generic middleware
skips them), so a double tap or network retry never creates a second order or ticket.

## Live events protocol

Connect to `/ws` with subprotocol `cronphi.v1`. Browsers can't set headers on a WebSocket, so they
authenticate by also offering a subprotocol `bearer.<jwt>` or `device.<token>`. The server picks
topics from the caller's identity:

| Caller | Topics |
| --- | --- |
| Staff | `outlet:{id}:staff` (chefs also get `outlet:{id}:kitchen`) |
| KDS | `outlet:{id}:kitchen` |
| Guest | `outlet:{id}:guests`, `device:{id}`, `seatreq:{id}` while a request is pending, and `session:{id}` once the device is PIN-verified |

Messages from the server:

- Events: `{"type":"menu.updated","seq":42,"topic":"…","data":{…},"ts":"…"}`
- Control: `ready` (replay done, live from here), `resync_required` (reload your snapshot) and
  `pong`. A client may send `{"type":"ping"}`.

Event types so far:

| Event | Topics |
| --- | --- |
| `menu.updated`, `menu_item.availability_changed` | staff, kitchen, guests |
| `floor.updated` (admin edits), `table.state_changed` | staff |
| `seat_request.created` · `.resolved` · `.table_taken` | staff, `seatreq`, `device` |
| `session.opened` · `.pin_regenerated` (PIN only on the staff topic) | staff, session |
| `session.pin_locked`, `session.device_unlocked` | staff, device |
| `session.device_joined` · `.device_verified` · `.device_removed` | staff |
| `session.allergies_updated` | staff, kitchen, session |
| `order.pending_pin`, `order.expired` | staff, device |
| `order.confirmed` (full order with items, modifiers, notes, allergies, `add_on`) | staff, kitchen, session |
| `bill.updated` (totals) | staff, session |
| `subscriptions.changed` | device |

Clients store the highest `seq` they have applied, ignore anything at or below it, and reconnect
with `?since=<seq>` after any close.

Private close codes:

| Code | Meaning |
| --- | --- |
| 4001 | Too far behind |
| 4002 | Credential expired or revoked: refresh first, then reconnect |
| 4003 | Subscriptions changed: sent right after a `subscriptions.changed` event (for example when a guest's PIN is accepted); reconnect with `since` and the replay includes the new topics |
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
| `WEB_DIR` | Directory of the built web app (`web/dist`; `/web` in the Docker image). Unset: API only |
| `TRUST_PROXY` | Set to `true` only behind the load balancer, so `X-Forwarded-For` is trusted |
| `COOKIE_SECURE` | Defaults to on, and so does HSTS, unless `APP_ENV=dev` |

## Notes and known limits

- **Rate limits are per instance and in memory.** With N instances the effective limit is up to N
  times higher. Per-IP limits are sized for a whole restaurant sharing one public IP.
- **The audit log can't be updated or deleted.** A trigger blocks it even for the table owner. The
  3-year retention purge (§10.2) will need a privileged maintenance job.
- **The per-IP PIN limit counts wrong PINs only.** PRD §10.2 says "30 PIN attempts per 10 min"
  per IP, but every guest at a restaurant shares one public IP, so counting correct PINs too would
  lock out a busy dinner service. Brute force is still capped: 30 wrong PINs per IP per 10 min,
  plus the per-device and per-table limits.
- **An unverified device sees only its own things.** It gets its seat request and its orders
  waiting for the PIN, never the table's rounds or bill, so a neighbour who joins a table can't
  read it before knowing the PIN.
- **Menu photos are stored as URLs (`image_url`).** An upload endpoint and object storage are not
  in Phase 0.
- **Tracing is not in Phase 0.** Logs are structured JSON with request IDs and Prometheus metrics
  are in place; OpenTelemetry tracing (§9.1) is still to do.
