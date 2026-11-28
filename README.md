# CronPhi: restaurant & café table ordering

The table-ordering system described in [PRD.md](PRD.md): a Go backend (a modular monolith on
PostgreSQL) and React front-ends for guests, waiters and the kitchen. Phases 0 (Foundations),
1 (floor and ordering), 2 (kitchen and billing), 3 (hardening) and **5 (P1 features)** are built (PRD
§11.1), along with the **admin console** and **every remaining P1 requirement** (see [Remaining P1
features](#remaining-p1-features)). Phase 4 is the pilot, which is operational. **Play Game While You
Wait** ([its PRD](Play%20Game%20While%20You%20Wait.md)) is built too; see [below](#play-game-while-you-wait).

## Play Game While You Wait

Guests whose food is on its way see **PLAY GAME** on *My orders* (only on a phone that entered the
table PIN, while the table is open, and while the admin switch in *Settings → Games while guests
wait* is on). It opens a games hub inside the guest app with an always-visible bar: *← Back to my
order* and the live order status. Guests pick a nickname, then create a room (name + a 4-digit room
PIN, separate from the table PIN) or join one from any table. Two games: **Four in a Row** (2
players) and **Colour Clash** (an original shedding card game, 2–6 players). While playing, the bar
says when the food is ready or served, and checkout ends the game with "Your table has checked out".

How it is built:

| Part | Where | Notes |
| --- | --- | --- |
| Game server | `cmd/gamesvc`, `internal/games/{server,rules,names,feed}` | Separate binary; one goroutine per room; rules, timers, PIN lockouts and limits all on the server. Reads the outbox for checkouts and the outlet's switch; writes nothing to the database |
| Tickets | `internal/games/ticket`, `internal/play` | `POST /api/v1/guest/sessions/{id}/game-ticket` signs an Ed25519 ticket (2 h) for a verified guest; the game server only needs the public key |
| Pass-through | `internal/play` | The main server proxies `/games/ws` and `/games/healthz` to `GAMES_UPSTREAM`, so phones use one origin |
| Game client | `games/godot` (Godot 4.7, GDScript) | Single-threaded web export, Compatibility renderer; built by `scripts/build-games.sh` into `web/public/games/<hash>/` with Brotli copies (≈7 MB on the wire, the build fails over 10 MB). Served with a strict CSP in a same-origin iframe |
| Hub | `web/src/guest/Play.tsx` | Nickname, download progress and Retry, order bar, food alerts, ticket refresh |

Running it: `go run ./cmd/gamesvc keys` prints a key pair. Give the main server `GAME_TICKET_KEY`
and `GAMES_UPSTREAM` (e.g. `http://127.0.0.1:8090`); run `gamesvc` with `GAME_TICKET_PUBLIC_KEY`,
`DATABASE_URL` and `GAMES_HTTP_ADDR`. Build the client with `GODOT=/path/to/godot
scripts/build-games.sh` **before** `npm run build` (the export templates for 4.7.2 must be
installed). The Docker image contains `/gamesvc` too. Without the key the button never shows;
without the build or the game server the hub says games are unavailable. The local demo does all of
this (set `GODOT` once to build the games).

## Admin console

`/admin` is a separate chunk: guests and waiters never download it. Sign-in is email, password and
authenticator code only, because the admin APIs need the admin role *and* a second factor (§10.2).
A reload keeps you signed in, since the refresh token remembers the second factor. Staff without the
admin role are refused even if they're signed in on the waiter app.

| Section | PRD | What it does |
| --- | --- | --- |
| Menu | A-01 | GST tax classes; categories with optional serving hours (e.g. breakfast 07:00–11:00); dishes with price, tax class, diet, spice, target prep time, photo URL and availability (86 here or on the waiter app); option groups ("choose 0 to 2") with options and price changes. Guests see changes at once |
| Tables & QR | A-03 | Areas and tables; each table's QR as a PNG, or printable QR cards for every table as one PDF; **New QR** replaces a code (the old card stops working at once) |
| Staff | A-04 | Add staff with roles. Waiters, chefs and managers get a 6-digit PIN; admins get a password and an authenticator secret (with an "open in authenticator" link). Secrets are shown **once**. Edit roles, deactivate (signs them out everywhere), new PIN, set password, reset 2FA. Locked accounts are flagged. You can't remove your own admin access |
| Devices | A-05 | Register kitchen screens and shared devices; the token is shown once and pasted into `/kds`; revoking disconnects at once |
| Reports | A-07 | The five reports for any date range in the outlet's time zone, on screen (money in rupees, times as m:ss, totals) or as CSV |
| Audit log | A-08 | Every change, who made it and from which device, filtered by date, table, staff member and action (or a whole family, e.g. every "order item" action); 100 per page with "Show older", each entry expandable to its full before/after record. Read-only |
| Settings | A-06 | Name, address and GSTIN (printed on bills), time zone, bill rounding, closing time, the seat-request, PIN-expiry and lockout limits (each checked against its allowed range), and the **dietary preference tags** guests can use (C-24) |
| Training | §11.1 Phase 3 | Set up or reset training mode; the trainee PINs and kitchen token are shown once |

Deleting a dish, category, table or area archives it: past orders and bills keep their copies.
QR images, PDFs and CSVs are fetched with the access token and saved as files, since a plain link
can't carry the Authorization header. The service worker never caches `/api/`, so admin data
isn't kept on the device.

Tests: `web/e2e/admin.spec.ts` drives every section in the browser and checks each change where it
takes effect:
- a new dish and its options appear in the guest menu; marking it 86 hides it from ordering
- the QR PNG and PDF are real files, and a replaced QR code stops working
- a new waiter's one-time PIN signs in, and stops working once they're deactivated
- a new kitchen token reads tickets, and gets 401 once revoked
- settings survive a reload; the CSV header is exact

The test removes what it creates, and every admin screen and dialog is in the WCAG 2.2 AA audit.
A second test checks that a signed-in manager is refused.

## Phase 5 status (P1 features)

| Scope (PRD §11.1) | Delivered |
| --- | --- |
| **Discounts (W-41)** | Amount or %, reason required, manager only: a manager's login, or a manager's PIN entered on the waiter's device. Applied live to the bill, and a manager can remove one (the record is kept). Attributed to staff in the reports |
| **Split bill (W-44)** | **Equally** (what is still due, in N shares) or **by item** (every line assigned to a share; each share carries its own tax and a proportional part of the discount and round-off). Shares always add up to the paisa (2,000 randomized bills tested). The table screen keeps the plan and ticks off each share as it's paid. One tax invoice stays the legal bill |
| **Move tables (W-35, §10.5)** | Orders, bill, phones and PIN follow the session; the old table becomes Empty; the guests' screens show the new table number |
| **Merge tables (W-35)** | Another table's session joins this bill. Its rounds are renumbered after this one's, and its phones (still verified) and allergies move across. It closes without a bill number and points at the merged session, so its phones follow automatically. A table that has already taken payments can't be merged (payments are append-only) |
| **Call waiter / Request bill (C-42)** | Guest buttons (PIN-verified phones); taps within 60 s merge; the waiter gets a sound alert, a "Calling" badge and a Needs-action entry, and marks it Done. After Request bill, new guest rounds wait for the waiter's approval (B-04, below); the waiter can **Resume ordering** or request the bill on the table's behalf |
| **Reports (A-07)** | `GET /api/v1/admin/reports/{daily-sales, item-sales, voids-discounts, prep-times, table-turns}?from=&to=[&format=csv]`: daily sales with payment methods and unpaid bills, item sales with voids, voids and discounts by staff and approver, average cook and ticket time per dish against its target, and table turns. Dates are in the outlet's time zone; CSV amounts are in rupees |

Tests: `internal/app/phase5_test.go` (every rule above), `internal/billing/calc/split_test.go`
(exactness), and `web/e2e/p1.spec.ts`, which drives the whole flow in the browser: call waiter,
move, merge with the second phone following, request bill, a 10% discount approved by the manager's
PIN, an equal split collected share by share, and close. The new dialogs are in the accessibility
audit, and every new route is in the authorization matrix.

## Remaining P1 features

The P1 requirements that weren't on the Phase 5 list (migration `00006_p1_more.sql`):

| Requirement | Delivered |
| --- | --- |
| **Menu search and filters (C-13)** | Search by name (ignoring case and accents) and **Veg only** / **Vegan only** filters on the guest menu; Veg includes vegan dishes. Shows how many dishes match, with a way back to everything |
| **Dietary preferences (C-24)** | The outlet's tags (default Jain, No onion, No garlic, No egg; edited in admin Settings, up to 20) come with the menu. Guests, and waiters ordering for them, tap them on a dish, and guests can also put them on the whole order. They're checked against the list (case doesn't matter; repeats are dropped), copied onto the order as text, and shown on the kitchen ticket, the waiter's and guest's rounds. Editing the list refreshes open menus at once and never changes past orders; a cart drops tags that were removed |
| **Table assignment (W-36)** | **Assign tables** on the waiter app: pick whose tables you're setting, then tap tables. Waiters take and drop their own; a manager sets anyone's, and **New shift** clears every assignment. Floor tiles show who has the table |
| **Floor filters (W-04)** | **My tables** and per-area filters, remembered on the device. Needs action follows the filter but says how many items are at other tables, with **Show all tables**, so nothing is missed |
| **Approval after Request bill (B-04)** | A guest round placed after Request bill waits (`pending_approval`): not in the kitchen, not on the bill. The waiter gets an alert, a badge and a Needs-action entry, and **Approves** it (it becomes the next round; refused if a dish was 86'd meanwhile) or **Declines** it with an optional reason the guest sees. A phone that hasn't entered the PIN still enters it first. The waiter's own orders go straight through; closing the table drops rounds still waiting. This replaces Phase 5's outright pause: section 4 says guest ordering is paused, and B-04 says how |
| **Audit log viewer (A-08)** | See [Admin console](#admin-console). Each entry's table comes from what it refers to (table, session, order, item, payment, discount, request); for a session that later moved, that's its current table |
| **Two kitchen screens (K-11)** | Already worked; now tested: every item, drinks included, reaches both screens, and a Start on one shows on the other at once |

Reservation details on Reserved tables (W-14) were built in Phase 1.

Tests: `internal/app/p1more_test.go` covers every rule above:
- approve and decline, retries, 86'd dishes, the PIN step first, waiter orders, and closing the table
- tags in the outlet's spelling, unknown tags, live list changes, and past orders kept as they were
- who may assign whom, and clearing for a new shift
- audit filters, paging without gaps or repeats, and bad input
- two kitchen screens in sync

`web/lib` unit tests check that untagged carts keep their idempotency key. `web/e2e/p1-more.spec.ts`
drives all of it in the browser:
- search and filters
- a Jain dish in a "No egg" order, shown on the kitchen screen
- assigning T9 and filtering to My tables
- Request bill, then one round approved and one declined
- adding a tag in admin and seeing it on the guest's open menu
- the audit log filtered by table and action

Every new screen is in the accessibility audit, and every new route is in the authorization matrix.

## Phase 3 status (hardening)

**Exit criterion:** "All NFR targets met in test". Every §10.1 target that can be tested is met:

| PRD §10.1 target | Result | How it's tested |
| --- | --- | --- |
| Capacity: 100 tables, 600 guest phones, 20 staff devices, 6 KDS screens | 626 of 626 live connections, 0 errors | `make loadtest` (`cmd/loadtest`) |
| Order confirmed → on KDS: p95 < 2 s, p99 < 5 s | **p95 22 ms, p99 37 ms**, max 84 ms over 10,338 deliveries (1,723 orders × 6 screens) | `make loadtest` (3 min, about 9.6 orders/s) |
| No confirmed order lost | 0 orders missing from any KDS under load; 0 lost across a rolling deploy and an instance dying mid-service | `make loadtest`, `TestRollingRestartLosesNothing` |
| API p95 < 300 ms (non-report endpoints) | **40 ms** over 79,599 requests (worst endpoint p95: KDS board 75 ms) | `make loadtest` |
| Menu on 4G: first visit < 3 s to interactive; repeat < 1 s | **2.2 s** first visit and **0.3 s** repeat, on slow 4G (1.6 Mbps, 150 ms round trips) with 4× CPU slowdown | `web/e2e/perf.spec.ts` |
| Zero-downtime rolling deploys; clients reconnect and replay | KDS on a stopped instance reconnects to another and replays exactly once, in order; phones retry on another instance with the same key and nothing duplicates | `TestRollingRestartLosesNothing` (three instances, one database) |
| Uptime 99.9%; RPO 5 min / RTO 30 min | Operational: needs the production setup (health checks, PITR) | `/healthz`, `/readyz` |

The load test drives a real server through a whole service, with every device behaving like the
real apps:
- **Guests:** they order rounds, PIN first, and reload their views on live events.
- **Waiters:** they refresh the floor and serve ready food.
- **Kitchen screens:** they reload on events; one chef acknowledges allergies and starts and
  finishes tickets.

At about 9.6 orders a second it is several times busier than a real 100-table dinner.

CI runs a 60-second version at full capacity on every pull request. All correctness checks and the
KDS delivery targets are enforced as specified. The runner is a shared 4-vCPU VM that also hosts
PostgreSQL and all 626 simulated devices, and a request there is about 40 times slower than on
dedicated cores (API p95 725 ms there, 72 ms here with everything pinned to 4 cores). So in CI the
API latency is a **regression budget** (`-p95-api 1.5s`, about twice today's runner figure). The
strict 300 ms target is what `make loadtest` checks on dedicated hardware.

The other Phase 3 work:
- **Offline and reconnect** (`web/e2e/offline.spec.ts`):
  - **Guest:** a lost connection keeps the cart, and the retry sends exactly once. After a reload
    with no network, the service worker still shows the menu, marked as the saved menu; the screen
    recovers by itself.
  - **KDS:** a dropped connection shows the full-width OFFLINE bar, and a ticket placed meanwhile
    appears on reconnect without anyone touching the screen (K-12).
  - **Waiter:** "Reconnecting… showing data from HH:MM (N s ago)" (W-05).
- **Security review:** see [SECURITY.md](SECURITY.md).
  - **Authorization matrix:** every route against eight identities. It fails if a new route is
    added without an entry.
  - **Isolation:** outlet-isolation tests.
  - **Static analysis:** gosec triage.
  - **One real finding fixed:** one-time secrets could have been stored by the idempotency cache.
- **Accessibility audit** (`web/e2e/a11y.spec.ts`): axe-core checks every screen of all three apps
  against WCAG 2.2 AA, plus touch targets (44 px for guests, 48 px for staff, §10.3). The fixes were
  visible labels matching accessible names (2.5.3) and a too-small "← Floor" target.
- **Staff training mode** (`internal/training`):
  - **Reset:** an admin calls `POST /api/v1/admin/training/reset` to create a training outlet that
    copies the live menu and floor.
  - **Credentials:** the reset issues trainee waiter and manager logins and a training kitchen-screen
    token, all shown once.
  - **Getting in:** trainees sign in with **Practice in training mode**.
  - **Visibility:** every screen (waiter, kitchen, guest at a training table) shows a TRAINING banner.
  - **Isolation:** practice orders and bills never touch the live kitchen, floor or bill numbers, and
    training bills print as "TRAINING — NOT A BILL".
  - **Resetting again:** a new reset cuts off the previous trainees and devices.
  - **Admin:** the console's Training page sets it up, resets it and shows the current one
    (`GET /api/v1/admin/training`).

## Phase 2 status

| Scope (PRD §11.1) | Delivered |
| --- | --- |
| Kitchen display (`/kds`) | Columns New / Preparing / Done (last 10 min); ticket with table, round, party, items, options and notes; timer amber at the target prep time, red at 1.5×; red allergy band with **Acknowledge** gating Start/Done (logged); per-item Start/Done and Start all / Done all; ADD-ON tickets linked to the earlier round; VOID struck through for 60 s with an alert; recall of the last 20 done tickets with a reason; sound + flash with per-device volume; screen wake lock; full-width OFFLINE bar, reload on reconnect (K-01..K-10, K-12) |
| Item status (section 4) | Sent → Preparing → Ready → Served; recall Ready/Served → Preparing; void Sent (waiter) or Preparing/Ready (manager approval: the manager picks their name and types their staff PIN on the same device); every other transition is a 409; a round completes when every item is Served or Voided |
| Allergies | Every round carries the allergy text; one declared after sending re-flags open tickets as **NEW ALLERGY** needing a fresh acknowledgement (10.5) |
| Serving | Ready alerts with sound and vibration on any waiter screen; "Food ready to serve" in Needs action; Served per item or Serve all ready (W-02, W-03, W-31) |
| Payments and closing | Cash / card / UPI / other with reference, partial payments, never more than the balance (W-42); close at balance 0, or by a manager with a reason (walkout → kept as unpaid) (W-43); gapless bill numbers per outlet per financial year (`2026-27/000001`), immutable bill snapshot, table → Empty, PIN dead, phones signed out (8.1) |
| Bills | Print/download as PDF (running bill, or the tax invoice once closed) (W-41); guest thank-you screen with the final bill and PDF, then the phone forgets the table (C-43) |
| Edge cases (10.5) | "Kitchen screen offline" on the waiter floor (the KDS heartbeats every 15 s); open sessions listed at closing time, never auto-closed; allergy text purged 90 days after closing (sessions, rounds and bills) |

**Exit criterion:** "Full meal from QR scan to paid bill with add-ons". It's covered by the
browser test `web/e2e/full-meal.spec.ts`, which runs a guest phone, a waiter tablet and the kitchen
display together. The steps are: QR scan, seat request, PIN, round 1 with an allergy, allergy
acknowledgement, Start all, Done all, Serve all ready, an add-on round linked on the KDS, a cash
plus UPI payment, close, the final bill on the phone, and a PDF download. Behind the UI,
`internal/app/phase2_test.go` covers every rule (allergy gate, invalid transitions, NEW ALLERGY,
void approval, the 60 s VOID window, recall, overpayment, close rules, immutability). It also
checks that bill numbers stay gapless when tables close at the same moment.

Decisions worth knowing:
- **A payment can't exceed the balance.** Cash change and tips aren't recorded; there's no
  service charge (8.1 rule 7).
- **Closing with any non-zero balance needs a manager and a reason.** That includes an overpaid
  bill, for example after a late void.
- **Done needs Start first, as the state machine says.** The KDS "Done all" button does both in one
  tap.
- **Bills and payments are protected by database triggers.** The only change ever allowed is
  removing a bill's allergy text after 90 days.

Not in this phase: discounts (W-41, P1; bills already honour them), split bills (W-44), the
"Request bill" / "Call waiter" buttons (C-42), and the admin console UI.

## Phase 1 status

### Front-ends (`web/`)

One React + TypeScript app built with Vite, served by the Go server from `WEB_DIR` (same origin as
the API, so the refresh cookie and WebSocket need no CORS):

| App | Routes | What it does |
| --- | --- | --- |
| Guest PWA | `/t/:code` (QR), `/` (table picker), `/wait/:id`, `/s/:session` | Request or join a table, live "waiting for staff", menu with live 86s, item options and notes, server-priced cart kept in IndexedDB, allergy question, PIN pad, my orders with live status, running bill. Installable; the menu and app shell stay viewable offline, orders never queue offline |
| Kitchen display | `/kds` (loaded only there) | Set up once with the device token from admin; see Phase 2 |
| Admin console | `/admin` (loaded only there) | Menu, tables and QR codes, staff, devices, reports, settings, training; see [Admin console](#admin-console) |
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


## Try it on your computer and phones (local demo)

```bash
DEMO_DATABASE_URL=postgres://user@localhost:5432/cronphi_demo scripts/demo.sh start
```

This builds everything and starts the server on your Wi-Fi address (e.g. `http://192.168.1.6:8080`),
so phones on the same network can use it. On the first run it creates a demo café:
- a 25-dish menu with a breakfast window and options
- 12 tables across Indoor and Terrace
- two waiters, a manager and a kitchen screen

The sign-ins and table links are written to `.demo/logins.txt` (git-ignored). Use
`scripts/demo.sh info` to see them again, `stop` to stop, and `reset` to wipe the demo data and start
fresh. Scan a table's QR code from the admin console's printable cards, or open its link.

It runs over plain HTTP. That means phones can't install it as an app or use it offline, the
kitchen screen can't keep itself awake, and Copy buttons may not work; all of these need HTTPS. If a
phone can't connect, allow the port through the firewall (e.g. `sudo ufw allow 8080/tcp`). Not for
production.

## Quick start

Requirements: Go 1.27+ and PostgreSQL 16+. Docker is optional; it's only used for the database.

```bash
cp .env.example .env
# fill JWT_SECRET, ENCRYPTION_KEY, LOOKUP_KEY:  head -c 32 /dev/urandom | base64
make db-up                     # or point DATABASE_URL at any PostgreSQL 16+
make bootstrap OUTLET="Demo Café" NAME="Owner" EMAIL=owner@example.com
make run                       # migrates on start, serves :8080, metrics on :9090
```

`bootstrap` prints a TOTP secret once. Add it to an authenticator app, because admin login needs it.
Then open `http://localhost:8080/admin` to set up the menu, tables, staff and kitchen screens. Or
use the API directly:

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
web/                  React apps: guest PWA, waiter app, kitchen display (Vite, TypeScript, Playwright e2e)
db/migrations         goose migrations (embedded in the binary)
db/queries            SQL for sqlc → internal/platform/db/dbgen
internal/auth         login, refresh, logout, device tokens, auth middleware
internal/admin        settings, staff, devices, bootstrap
internal/menu         menu CRUD, GET /menu, 86
internal/floor        areas, tables, QR codes, table state, seat requests, sessions, PINs, floor snapshot
internal/ordering     cart pricing, placing orders, rounds, item lifecycle (serve, void, recall), session views
internal/kitchen      KDS ticket board and routes
internal/training     staff training mode (training outlet: copy, trainee logins, reset)
internal/reports      owner reports (A-07), JSON and CSV
cmd/loadtest          PRD 10.1 load test (scripts/loadtest.sh runs it against a fresh server)
internal/billing      payments, closing, bill numbers, snapshots, PDF (arithmetic in billing/calc)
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
| `POST /api/v1/staff/order-items/serve` (`item_ids`), `POST /api/v1/staff/order-items/{id}/void` (`reason`, `approver_id`, `approver_pin`), `GET /api/v1/staff/managers` | Waiter, manager |
| `POST /api/v1/staff/sessions/{id}/payments` (`method`, `amount`, `reference`), `POST …/close` (`reason`, approval), `GET …/bill`, `GET …/bill.pdf` | Waiter, manager |
| `GET /api/v1/kds/tickets[?view=recall]`, `POST /api/v1/kds/orders/{id}/ack-allergy`, `POST /api/v1/kds/order-items/status` (`item_ids`, `status`), `POST /api/v1/kds/orders/{id}/recall` (`reason`), `POST /api/v1/kds/heartbeat` | KDS device (or chef login) |
| `GET /api/v1/guest/sessions/{id}/bill`, `GET …/bill.pdf` (after closing) | Guest who was at the table |
| `GET /api/v1/outlet` (name, `training`) | Any signed-in app |
| `POST /api/v1/staff/sessions/{id}/discounts` (`kind`, `value`, `reason`, approval), `POST …/discounts/{discount_id}/remove`, `POST …/split` (`mode: equal`, `ways` or `mode: items`, `groups`) | Waiter, manager (discounts need a manager) |
| `POST /api/v1/staff/sessions/{id}/move` (`table_id`), `POST …/merge` (`from_session_id`), `POST …/bill-requested` (`requested`), `POST /api/v1/staff/service-requests/{id}/resolve` | Waiter, manager |
| `POST /api/v1/guest/sessions/{id}/service-requests` (`kind: call_waiter or bill`) | PIN-verified guest |
| `GET /api/v1/admin/reports/{name}?from=&to=&format=csv` | Admin |
| `POST /api/v1/staff/orders/{id}/approve`, `POST /api/v1/staff/orders/{id}/reject` (`reason`) | Waiter, manager |
| `GET /api/v1/staff/floor-staff`, `POST /api/v1/staff/assignments` (`table_ids`, `staff_id` or null) | Waiter (own tables only), manager |
| `POST /api/v1/staff/assignments/clear` | Manager |
| `GET /api/v1/admin/audit?from=&to=&table_id=&staff_id=&action=&before=`, `GET /api/v1/admin/audit/actions` | Admin |
| `GET /api/v1/staff/auth/training` (the training outlet for the login switch), `GET /api/v1/admin/training`, `POST /api/v1/admin/training/reset` | Anyone / Admin |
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

`POST /api/v1/guest/sessions/{id}/orders` with `{"items":[{"menu_item_id","qty","modifier_ids","note","price_version","tags"?}],"tags"?}`
(`tags`: dietary preferences from the menu's `dietary_tags`, per line and for the whole round):

| Response | Meaning |
| --- | --- |
| 201 `{"status":"confirmed","order":{…}}` | Sent to the kitchen and on the bill |
| 200 `{"status":"confirmed","replayed":true}` | A retry of an order already confirmed under this `Idempotency-Key` |
| 202 `{"status":"pin_required","order":{…}}` | This device isn't verified yet: show the PIN pad, then send the same request with `"pin"` and the **same** key |
| 202 `{"status":"awaiting_approval","order":{…}}` | The bill was requested, so the round waits for a waiter (B-04); `order.confirmed` or `order.rejected` follows |
| 422 `pin_incorrect` (`details.attempts_left`) · 423 `pin_locked` (`Retry-After`) | Wrong PIN · device locked |
| 422 `order_rejected` (`details.lines[]`: `item_unavailable`, `price_changed`, `invalid_modifiers`, `invalid_tags`) | Fix the highlighted lines and resubmit with a new key |
| 400 `validation_failed` (`tags`) | A round tag the outlet no longer offers |
| 409 `order_expired` · 409 `round_rejected` | The order waited too long for the PIN · a waiter declined it; resubmit with a new key |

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
| `order_item.status_changed` (`ready` names the items, for the waiter alert), `order_item.voided`, `order.recalled`, `order.completed` | staff, kitchen, session |
| `order.allergy_acknowledged`, `order.allergy_changed` | staff, kitchen |
| `payment.recorded` | staff, session |
| `session.closed` (bill number, total) | staff, kitchen, session, device |
| `session.moved`, `session.merged` | staff, kitchen, session |
| `session.status_changed` (bill requested / resumed), `service_request.created` · `.resolved`, `discount.applied` | staff, session |
| `order.pending_approval` | staff, device |
| `order.rejected` (reason) | staff, session, device |
| `tables.assigned` | staff |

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
| `GAME_TICKET_KEY` | Base64 Ed25519 seed for game tickets (`gamesvc keys`). Unset: no PLAY GAME |
| `GAMES_UPSTREAM` | Address of the game server for the `/games/ws` pass-through, e.g. `http://127.0.0.1:8090` |
| gamesvc: `GAME_TICKET_PUBLIC_KEY`, `DATABASE_URL`, `GAMES_HTTP_ADDR`, `ALLOWED_ORIGINS` | The matching public key; the same database (read only); listen address (default `:8090`); extra WebSocket origins |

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
