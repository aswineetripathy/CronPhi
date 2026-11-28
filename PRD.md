# PRD — Restaurant & Café Table Ordering System

Nov 25, 2026 · @aswinee

## 1. Overview and goals

Guests order from their own phone at the table, a waiter verifies them with a 4-digit PIN, and confirmed orders reach the kitchen screen instantly with every preference and allergy attached. The system has three front-ends and one Go backend:

| App | User | Device | Purpose |
| --- | --- | --- | --- |
| Client PWA | Guest | Guest's phone (no install needed) | Pick table, browse menu, order, add items, view bill |
| Waiter app | Waiter, manager | Staff phone or tablet | Confirm table state, give PIN, track every table, serve, close bill |
| Kitchen display (KDS) | Chef | Wall-mounted tablet or screen | See what to cook with full details, mark items and orders done |
| Admin console | Manager, owner | Laptop | Menu, tables, staff, taxes, reports |

**Problem.** Paper orders get lost or misread, allergies are passed on verbally, and guests wait for a waiter just to add one drink.

**Goals (v1)**

- Every confirmed order appears on the KDS within 2 seconds (p95).
- Zero orders reach the kitchen without a waiter having verified the table (PIN).
- Every allergy a guest declares is shown on the kitchen ticket and acknowledged by a chef.
- Add-on orders need no waiter visit and post to the running bill automatically.
- Waiters see the live state of every table on one screen.

**Non-goals (v1)**

- Online payment inside the client PWA (waiter collects payment and marks the bill paid).
- Advance reservation booking by guests (staff set Reserved manually).
- Delivery, takeaway and aggregator integrations.
- Inventory and recipe costing.
- Multi-outlet chains (the data model is outlet-scoped so this can be added later).

**Success metrics (first 60 days after launch)**

| Metric | Target |
| --- | --- |
| Seat request to table confirmed | Median under 2 min |
| Order confirmed to visible on KDS | p95 under 2 s |
| Orders sent with wrong table or wrong items | Under 0.5% |
| Allergy tickets acknowledged before cooking | 100% |
| Share of add-on rounds placed from the PWA | Over 60% |
| Bill disputes at checkout | Under 1% of sessions |

## 2. Users, roles and permissions

Five roles; a guest is anonymous and is trusted only after a waiter's PIN binds their device to a table session.

| Role | Authenticates with | Can do | Cannot do |
| --- | --- | --- | --- |
| Guest | Anonymous device token, then session PIN | Request a table, order, add items, view own table's bill, call waiter | See other tables, change prices, cancel an order the kitchen has started |
| Waiter | Staff login (phone + 6-digit staff PIN, or email + password) | Accept or reject seat requests, change table state, view session PIN, void items not yet started, mark items served, record payment, close session | Change menu or prices, void items already cooking without manager approval, delete history |
| Chef | Staff login on the kitchen display device | View all kitchen tickets, acknowledge allergies, start, mark done, recall a done ticket | See bills or payments, change orders |
| Manager | Staff login | Everything a waiter can, plus void cooked items, discounts, reopen a closed bill, move or merge tables | Edit audit log |
| Admin / owner | Staff login with 2FA | Menu, prices, taxes, tables, staff accounts, devices, reports, settings | Edit audit log |

Rules:

- Permissions are checked on the server for every request; the front-ends only hide buttons.
- A staff user can hold several roles (a manager who also waits tables).
- Every state change records who did it, from which device, and when (see Audit, section 10).
- A KDS device logs in once and stays signed in; chefs do not log in individually in v1.

## 3. End-to-end flow

A meal runs through ten steps across the three apps; the PIN step happens once per guest device, and every later round loops straight back to the kitchen.

&#91;embedded content: end-to-end flow · 3 apps, 10 steps, 1 add-on loop\]

The backend sits behind every arrow: each step is one API call, and the other apps learn about it through a live event (section 9.5). Steps 6–9 repeat for every add-on round until the bill is requested.

## 4. State machines

Four entities have explicit states, and the server rejects any transition not listed here with HTTP 409.

&#91;embedded content: table and order item state machines\]

| Entity | Transition | Triggered by | Side effects |
| --- | --- | --- | --- |
| Table | Empty → Reserved | Waiter, manager | Optional reservation name, size, time |
| Table | Reserved → Empty | Waiter, manager | Reservation cleared |
| Table | Empty → Booked | Waiter confirms seat request, or seats a walk-in | Session opened, PIN generated |
| Table | Reserved → Booked | Waiter confirms the reserved party | Session opened, PIN generated |
| Table | Booked → Empty | Session closed only | PIN expired, guest devices signed out |
| Session | active → bill\_requested | Guest Request bill, or waiter | Guest ordering paused (waiter can still order) |
| Session | bill\_requested → active | Waiter | Guest ordering resumes |
| Session | active or bill\_requested → closed | Waiter when balance is 0; manager with reason otherwise | Bill snapshot and number written, table → Empty |
| Order (round) | (new) → pending\_pin | Guest on an unverified device | Waiter sees "waiting for PIN"; not on bill or KDS |
| Order (round) | (new) or pending\_pin → confirmed | Correct PIN, verified device, or waiter-placed | Items → Sent, ticket on KDS, lines on bill |
| Order (round) | pending\_pin → expired | No PIN within 15 min | Guest keeps the cart and can resubmit |
| Order (round) | confirmed → completed | Every item Served or Voided | None |
| Order item | Sent → Preparing | Chef Start (after allergy acknowledgement if flagged) | Guest and waiter see Preparing |
| Order item | Preparing → Ready | Chef Done | Waiter alert with sound |
| Order item | Ready → Served | Waiter | None |
| Order item | Ready or Served → Preparing | Chef recall | Waiter and guest notified; reason logged |
| Order item | Sent → Voided | Waiter, reason required | KDS VOID alert; line at ₹0 on bill |
| Order item | Preparing or Ready → Voided | Manager approval, reason required | Same as above |

## 5. Client PWA (guest)

The guest never installs anything: scanning the table's QR code or opening the outlet URL loads the PWA, and the menu stays usable on weak Wi-Fi.

Priority: P0 = launch blocker, P1 = within 4 weeks of launch, P2 = later.

**5.1 Entry and table selection**

| ID | Requirement | Priority |
| --- | --- | --- |
| C-01 | Each table has a QR code encoding `https://<outlet-domain>/t/<table_code>`; scanning pre-selects that table. `table_code` is a random 8-character string, not the table number, so it cannot be guessed. | P0 |
| C-02 | Opening the outlet URL without a code shows a table picker (numbers grouped by area, e.g. Indoor, Terrace). An occupied table can be picked to join friends there: the table PIN is asked at once (no QR code shows the phone is at the table). | P0 |
| C-03 | Guest enters party size (1–20) and an optional name, then taps Request table. This creates a seat request and shows "Waiting for staff to confirm your table". | P0 |
| C-04 | While waiting, the screen updates live: Confirmed (go to menu), Rejected with reason (e.g. "Table is reserved, please see staff"), or Moved to another table. | P0 |
| C-05 | If the table already has an active session, the guest can tap Join this table; they browse immediately and enter the session PIN at their first order. | P0 |
| C-06 | A pending seat request expires after 10 minutes with no staff action; the guest can request again. | P0 |

**5.2 Menu and cart**

| ID | Requirement | Priority |
| --- | --- | --- |
| C-10 | Menu shows categories, items with photo, name, description, price, veg / non-veg / vegan mark and spice level. Dishes carry no allergen tags. | P0 |
| C-11 | Items marked unavailable ("86'd") by staff are shown greyed out with "Not available" and cannot be added; this updates live. | P0 |
| C-12 | Item detail allows quantity, modifier groups (required or optional, single or multi-select, each with price delta), and a free-text note up to 200 characters ("less oil", "no onion"). | P0 |
| C-13 | Search by name and filters for veg and vegan. | P1 |
| C-14 | Cart is stored on the device (IndexedDB) and survives a reload or app close for the life of the session. | P0 |
| C-15 | Cart shows line totals and subtotal, calculated by the server (the PWA never computes prices itself), with the note "Taxes are added on the bill". Menu and cart prices never include tax. | P0 |

**5.3 Allergies and preferences**

| ID | Requirement | Priority |
| --- | --- | --- |
| C-20 | Before the first order, the guest is asked "Does anyone at the table have food allergies?" and types them in a free-text box (up to 200 characters, e.g. "peanuts, shellfish"). Skippable, but the question is always shown. | P0 |
| C-21 | Declared allergies apply to the guest's whole order and are editable later; per-item notes stay separate. | P0 |
| C-22 | The app does not check dishes against allergies. The guest's typed allergies travel with every order to the kitchen display word for word. | P0 |
| C-23 | A fixed notice is shown under the allergy box: "Please also tell your waiter about severe allergies." | P0 |
| C-24 | Dietary preferences (Jain, no garlic, no egg, etc.) are configurable tags the guest can apply to the order or an item. | P1 |

**5.4 Placing and confirming an order**

| ID | Requirement | Priority |
| --- | --- | --- |
| C-30 | Tapping Place order sends the cart with an idempotency key; double taps or retries never create two orders. | P0 |
| C-31 | If this device is not yet verified for the session, the app shows a 4-digit PIN pad: "Ask your waiter for the table PIN". | P0 |
| C-32 | A correct PIN confirms the order (sent to kitchen) and verifies the device for the rest of the session. A wrong PIN shows attempts left. | P0 |
| C-33 | After 5 wrong PINs the device is locked for 5 minutes and the waiter app is alerted. | P0 |
| C-34 | Orders from a verified device go straight to the kitchen with no PIN (add-on rounds). There is no setting to require a fresh PIN per round. | P0 |
| C-35 | If an item became unavailable or its price changed between adding and submitting, the server rejects the order with the affected lines; the app highlights them for the guest to fix. | P0 |

**5.5 Tracking, bill and service**

| ID | Requirement | Priority |
| --- | --- | --- |
| C-40 | My orders shows every round and item with live status: Sent, Preparing, Ready, Served, Cancelled. | P0 |
| C-41 | Running bill shows every item ordered by anyone at the table, voids shown struck through, taxes and total; updates live. | P0 |
| C-42 | Buttons: Call waiter, Request bill. Each creates a request on the waiter app; repeated taps within 60 s are merged. | P1 |
| C-43 | When the session closes, the PWA shows a thank-you screen with the final bill (downloadable as PDF) and clears local data. | P0 |

**5.6 PWA technical**

- Installable manifest and service worker; menu, images and app shell cached for offline viewing.
- Orders are never queued offline silently: if the network is down, Place order shows "No connection — try again" and keeps the cart.
- Live updates over WebSocket, falling back to polling every 10 s.
- Works on the last 2 versions of Chrome, Safari (iOS 16.4+), Samsung Internet; usable from 360 px wide.
- Language: English only.

## 6. Waiter app

One floor screen shows every table's state and what it needs right now, so a waiter can act without opening each table.

**6.1 Floor view**

| ID | Requirement | Priority |
| --- | --- | --- |
| W-01 | Grid of all tables grouped by area, each tile showing number, state colour (Empty = grey, Reserved = blue, Booked = green), party size and time seated. | P0 |
| W-02 | Badges on a tile: pending seat request, PIN lockout, items Ready to serve, Call waiter, Bill requested. Badge count and colour are visible at arm's length. | P0 |
| W-03 | A "Needs action" list above the grid, oldest first: seat requests, ready items, waiter calls, bill requests. | P0 |
| W-04 | Filter by area and "My tables" (tables assigned to this waiter). | P1 |
| W-05 | All views update live; a banner shows "Reconnecting…" when the socket is down and the data age. | P0 |

**6.2 Seat requests and table state**

| ID | Requirement | Priority |
| --- | --- | --- |
| W-10 | A seat request shows table, party size, guest name and wait time, with actions Confirm, Reject (reason required), or Seat at another table. | P0 |
| W-11 | Confirm on an Empty table sets it to Booked and opens a table session. Confirm on a Reserved table asks "Is this the reserved party?" and, if yes, sets Booked. | P0 |
| W-12 | Waiter can set any table's state manually: Empty → Reserved, Reserved → Empty, Empty → Booked (walk-in without a phone). Booked → Empty is only possible by closing the session (bill paid or voided by a manager). | P0 |
| W-13 | Two waiters acting on the same table at once: the second action is rejected with "Table was updated by Ravi just now" and the screen refreshes. | P0 |
| W-14 | Reserved tables show an optional reservation name, party size and time. | P1 |

**6.3 PIN**

| ID | Requirement | Priority |
| --- | --- | --- |
| W-20 | When a session opens, the table screen shows its 4-digit PIN in large digits, with a Hide toggle. The waiter tells it to the guest in person. | P0 |
| W-21 | Regenerate PIN (e.g. if overheard by another table). Devices already verified stay verified; unverified ones need the new PIN. | P0 |
| W-22 | A PIN lockout alert names the table and device count; the waiter can unlock a device or dismiss. | P0 |
| W-23 | Orders waiting for PIN are listed on the table screen, so a waiter can see a guest is ready to order. | P0 |

**6.4 Table detail and service**

| ID | Requirement | Priority |
| --- | --- | --- |
| W-30 | Table screen shows party size, seated time, declared allergies (red banner), verified devices, and every round with items, modifiers, notes and live status. | P0 |
| W-31 | Ready items alert with sound and vibration on the waiter's device; tap Served per item or Serve all ready. | P0 |
| W-32 | Waiter can place an order for the table on the guest's behalf from the waiter app, for guests without a phone or who prefer not to use it (no PIN needed, attributed to the waiter). It goes to the kitchen and onto the bill exactly like a guest order. | P0 |
| W-33 | Void an item in Sent state (reason required). Void of Preparing or Ready items requires manager approval (manager PIN on the same device). | P0 |
| W-34 | Mark an item 86'd (unavailable) from any screen; it disappears from all guest carts live. | P0 |
| W-35 | Move a session to another table; merge two sessions into one bill. | P1 |
| W-36 | Assign tables to waiters at shift start. | P1 |

**6.5 Bill and close**

| ID | Requirement | Priority |
| --- | --- | --- |
| W-40 | View the running bill exactly as the guest sees it. | P0 |
| W-41 | Print or show bill; apply discount (manager only, amount or %, reason required). | P0 (print), P1 (discount) |
| W-42 | Record payment: method (cash, card, UPI, other), amount, reference; partial payments allowed until the balance is 0. | P0 |
| W-43 | Close session only when balance is 0, or by a manager with a reason. Closing sets the table to Empty, expires the PIN and signs out all guest devices for that session. | P0 |
| W-44 | Split bill by item or equally. | P1 |

## 7. Kitchen display (KDS)

Each confirmed round becomes one ticket on the KDS, oldest first, and an allergy ticket cannot be started until a chef acknowledges the allergy.

| ID | Requirement | Priority |
| --- | --- | --- |
| K-01 | Ticket shows table number, round number (e.g. "T12 · Round 2"), time since confirmed, party size, and each item: quantity, name, modifiers, guest note. | P0 |
| K-02 | Allergies are shown at the top of the ticket in a red band showing the guest's allergy text exactly as typed, beside the order. | P0 |
| K-03 | An allergy ticket shows Acknowledge allergy; Start and Done stay disabled until it is tapped. The acknowledgement is logged. | P0 |
| K-04 | Actions per item: Start (Preparing), Done (Ready). Per ticket: Start all, Done all. Done on the last open item moves the ticket to the Done column. | P0 |
| K-05 | Ticket timer turns amber at the item's target prep time (default 15 min) and red at 1.5× that time. | P0 |
| K-06 | Add-on rounds for a table already on screen appear as a new ticket tagged "ADD-ON", visually linked to the earlier ticket. | P0 |
| K-07 | A voided item stays on the ticket struck through with "VOID" for 60 s and an alert sound, then disappears; a fully voided ticket is removed after 60 s. | P0 |
| K-08 | Recall: the last 20 done tickets can be reopened (e.g. dish sent back). Reopened items return to Preparing. | P0 |
| K-09 | Layout for landscape tablets 10" and up: columns New, Preparing, Done (last 10 min). Text minimum 18 px for item names; touch targets minimum 48 px. | P0 |
| K-10 | New ticket alert sound (volume set per device) and screen flash; works with the screen locked awake (Wake Lock API). | P0 |
| K-11 | One kitchen, no bar or separate stations: every item, drinks included, goes to the kitchen display. If the kitchen adds a second screen, all screens show the same tickets and stay in sync. | P1 |
| K-12 | If the KDS loses connection it shows a full-width red "OFFLINE — orders may be missing" bar and plays an alert; on reconnect it reloads all open tickets from the server. | P0 |
| K-14 | Bump bar / keyboard shortcuts to move between tickets and mark done. | P2 |

## 8. Billing, add-ons and admin

The bill is never stored as a running total: it is computed from the session's order items, each carrying the price that applied when it was confirmed, so add-ons and voids are always reflected exactly.

**8.1 Bill rules**

1. A line is added to the bill when its round is confirmed (PIN entered, or sent from a verified device, or placed by a waiter). Carts and orders awaiting PIN are never billed.
2. Each order item stores `unit_price`, modifier price deltas, tax rate and item name at confirmation time. Later menu price changes never alter an open bill.
3. Voided items stay on the bill at 0 with the void reason, so the guest and the auditor see what happened.
4. All money is stored as integer minor units (paise for INR) in `BIGINT`; no floating point anywhere, including in Go (`int64`) and JSON (integers).
5. Calculation order: line total = (unit price + modifier deltas) × qty → subtotal → discount → taxes per tax class on the discounted amount → round the grand total to the nearest whole rupee (configurable), showing the round-off as its own line.
6. Tax rates are configured per tax class (e.g. Food, Packaged drinks) by the admin and are never hard-coded. Menu prices are shown without tax; taxes appear only on the bill.
7. There is no service charge.
8. When the session closes, a bill snapshot (all lines, taxes, payments, bill number) is written and becomes immutable. Bill numbers are sequential per outlet per financial year with no gaps, as tax invoices require.

**8.2 Add-on orders**

| ID | Requirement | Priority |
| --- | --- | --- |
| B-01 | Any verified device at a Booked table can place more rounds at any time until the bill is requested. | P0 |
| B-02 | Each add-on round goes straight to the KDS as a new ticket and its lines appear on the bill instantly on all three apps. | P0 |
| B-03 | Add-on rounds never need a fresh PIN. This is fixed behaviour, not an outlet setting. | P0 |
| B-04 | After Request bill, new rounds need waiter approval on the waiter app before reaching the kitchen. | P1 |
| B-05 | Optional per-session spend alert: the waiter is notified if a single round exceeds a set amount (e.g. ₹5,000). | P2 |

**8.3 Admin console**

| ID | Requirement | Priority |
| --- | --- | --- |
| A-01 | Menu: categories, items, photos, descriptions, prices, tax class, veg mark, modifier groups, target prep time, availability schedule (e.g. breakfast 8–11 am). | P0 |
| A-03 | Tables: number, area, capacity, QR code generation and printable PDF of QR cards; regenerate a QR (invalidates the old code). | P0 |
| A-04 | Staff accounts, roles, reset staff PIN, deactivate. | P0 |
| A-05 | Devices: register and revoke KDS and waiter devices. | P0 |
| A-06 | Settings: outlet name, GSTIN, address, currency, tax rates, rounding, seat-request expiry, PIN lockout limits. | P0 |
| A-07 | Reports: daily sales, item sales, voids and discounts by staff, average prep time per item, table turn time; CSV export. | P1 |
| A-08 | Audit log viewer, filter by table, staff, action, date. | P1 |

## 9. Go backend

One Go service (a modular monolith) with PostgreSQL as the single source of truth serves REST for commands and WebSockets for live updates; it can be split into services later without changing the API.

**9.1 Stack**

| Concern | Choice | Why |
| --- | --- | --- |
| Language | Go, latest stable release | Team choice; fast, simple concurrency for sockets |
| HTTP router | `net/http` ServeMux (method + path patterns) or `chi` | Standard library first, no framework lock-in |
| Database | PostgreSQL 16+ | Transactions, partial unique indexes, `LISTEN/NOTIFY` |
| DB access | `pgx` v5 + `sqlc` (typed queries from SQL) | No ORM surprises; compile-time checked queries |
| Migrations | `goose` or `golang-migrate`, run on deploy | Versioned schema |
| Realtime | WebSocket (`github.com/coder/websocket`), polling fallback | Two-way, works in all target browsers |
| Fan-out across instances | Redis pub/sub (or Postgres `LISTEN/NOTIFY` for one-box setups) | Any instance can push to any connected device |
| Validation | `go-playground/validator` + explicit domain checks |  |
| Logging / metrics / tracing | `log/slog` JSON, Prometheus, OpenTelemetry |  |
| Config | Environment variables, 12-factor |  |
| Deploy | Docker image; one container per instance behind a load balancer with sticky-free WebSockets |  |

**9.2 Modules (Go packages under `internal/`)**

- `auth` — staff login, refresh, roles; guest device tokens; middleware.
- `floor` — tables, areas, table state, seat requests, sessions, PINs.
- `menu` — categories, items, modifiers, availability.
- `ordering` — carts validation, order rounds, order items, item status transitions.
- `kitchen` — ticket queries, allergy acknowledgements, recall.
- `billing` — bill computation, discounts, payments, bill snapshot, bill numbering.
- `events` — transactional outbox, dispatcher, WebSocket hub, replay.
- `audit` — append-only audit log.
- `admin` — settings, staff, devices, reports.

Each module exposes a service interface; handlers never touch SQL directly. Every write that other apps must see goes through one database transaction that also inserts an outbox event.

**9.3 Data model (PostgreSQL)**

All tables have `id UUID` (v7, time-ordered), `outlet_id`, `created_at`, `updated_at` (timestamptz, UTC). Money columns are `BIGINT` minor units.

| Table | Key columns | Notes |
| --- | --- | --- |
| `outlets` | name, gstin, currency, timezone, settings JSONB | Settings validated by a Go struct |
| `staff_users` | name, phone, email, password\_hash (argon2id), pin\_hash, roles\[\], active |  |
| `devices` | kind (waiter, kds, admin), name, token\_hash, revoked\_at |  |
| `areas` | name, sort |  |
| `dining_tables` | number, area\_id, capacity, qr\_code (unique), state (`empty`, `reserved`, `booked`), version INT, reservation JSONB | `version` for optimistic locking |
| `seat_requests` | table\_id, guest\_device\_id, party\_size, guest\_name, status (`pending`, `confirmed`, `rejected`, `moved`, `expired`), resolved\_by, reason, expires\_at |  |
| `table_sessions` | table\_id, party\_size, status (`active`, `bill_requested`, `closed`), pin\_encrypted, pin\_version, opened\_by, closed\_by, closed\_at, allergies JSONB | Partial unique index: one non-closed session per table |
| `guest_devices` | token\_hash, user\_agent, last\_seen\_at | Anonymous device identity |
| `session_devices` | session\_id, guest\_device\_id, verified\_at, failed\_pin\_count, locked\_until | Device ↔ session membership |
| `menu_categories` | name, sort, available\_from/to |  |
| `menu_items` | category\_id, name, description, price, tax\_class\_id, diet (`veg`, `non_veg`, `vegan`, `egg`), spice\_level, prep\_minutes, image\_url, available BOOL, price\_version INT |  |
| `modifier_groups` / `modifiers` | item\_id, name, min, max / group\_id, name, price\_delta, available |  |
| `tax_classes` | name, rate\_bp (basis points, e.g. 500 = 5%) |  |
| `orders` | session\_id, round\_no, source (`guest`, `waiter`), placed\_by\_device / placed\_by\_staff, status, idempotency\_key, confirmed\_at, allergies\_snapshot JSONB, allergy\_ack\_by, allergy\_ack\_at | Unique (session\_id, round\_no) and (placed\_by\_device, idempotency\_key) |
| `order_items` | order\_id, menu\_item\_id, name\_snapshot, unit\_price, qty, tax\_rate\_bp, note, status, void\_reason, voided\_by, status timestamps | Price and name frozen at confirmation |
| `order_item_modifiers` | order\_item\_id, modifier\_id, name\_snapshot, price\_delta |  |
| `service_requests` | session\_id, kind (`call_waiter`, `bill`), status, resolved\_by |  |
| `discounts` | session\_id, kind (`amount`, `percent`), value, reason, approved\_by |  |
| `payments` | session\_id, method, amount, reference, recorded\_by |  |
| `bills` | session\_id, bill\_no, financial\_year, snapshot JSONB, totals | Immutable once written; unique (outlet\_id, financial\_year, bill\_no) |
| `outbox_events` | seq BIGSERIAL, topic, type, payload JSONB, published\_at | Kept 24 h for replay |
| `audit_log` | actor\_type, actor\_id, device\_id, action, entity, entity\_id, before JSONB, after JSONB, ip | Append-only; no UPDATE/DELETE grants |

**9.4 REST API (v1, JSON, prefix `/api/v1`)**

Guest endpoints use header `Authorization: Device <token>`; staff endpoints use `Authorization: Bearer <access JWT>`. All POSTs that create things accept `Idempotency-Key`.

| Method + path | Who | Purpose |
| --- | --- | --- |
| `POST /guest/devices` | Guest | Create anonymous device token |
| `GET /guest/tables/{qr_code}` | Guest | Table number, area, state, whether a session is active |
| `POST /guest/seat-requests` | Guest | Request a table (table, party size, name) |
| `GET /guest/seat-requests/{id}` | Guest | Status (also pushed live) |
| `POST /guest/sessions/{id}/join` | Guest | Join an active session as unverified device |
| `GET /menu` | Guest, staff | Full menu with availability and `price_version` |
| `PUT /guest/sessions/{id}/allergies` | Verified or joining guest | Set declared allergies |
| `POST /guest/sessions/{id}/orders/quote` | Guest | Server-priced cart preview, flags unavailable items |
| `POST /guest/sessions/{id}/orders` | Guest | Place round; body has items and optional `pin`; returns `pin_required`, `confirmed`, or `rejected` with lines |
| `GET /guest/sessions/{id}` | Verified guest | Rounds, item status, running bill |
| `POST /guest/sessions/{id}/service-requests` | Verified guest | Call waiter / request bill |
| `POST /staff/auth/login`, `/refresh`, `/logout` | Staff | Auth |
| `GET /staff/floor` | Waiter | Snapshot of all tables, sessions, badges, last event `seq` |
| `POST /staff/seat-requests/{id}/confirm` · `/reject` · `/move` | Waiter | Resolve request |
| `PATCH /staff/tables/{id}/state` | Waiter | Change state; body includes `version` |
| `GET /staff/sessions/{id}` | Waiter | Full session detail incl. PIN |
| `POST /staff/sessions/{id}/pin/regenerate` | Waiter | New PIN |
| `POST /staff/sessions/{id}/devices/{device_id}/unlock` | Waiter | Clear PIN lockout |
| `POST /staff/sessions/{id}/orders` | Waiter | Order on guest's behalf |
| `POST /staff/order-items/{id}/void` | Waiter / manager | Void with reason (manager approval token if cooking) |
| `POST /staff/order-items/serve` | Waiter | Mark list of items Served |
| `PATCH /staff/menu-items/{id}/availability` | Waiter, chef | 86 / un-86 |
| `POST /staff/sessions/{id}/discounts` · `/payments` · `/close` | Waiter / manager | Bill actions |
| `GET /kds/tickets` | KDS | Open and recent tickets |
| `POST /kds/orders/{id}/ack-allergy` | KDS | Acknowledge allergies |
| `POST /kds/order-items/status` | KDS | Bulk set Preparing / Ready; `POST /kds/orders/{id}/recall` |
| `/admin/*` | Admin | CRUD for menu, tables, staff, devices, settings, reports |

Errors use one shape: `{"error": {"code": "table_version_conflict", "message": "...", "details": {...}}}` with HTTP 400 validation, 401, 403, 404, 409 conflict / state transition not allowed, 422 business rule (item unavailable, price changed), 423 PIN locked, 429 rate limited.

**9.5 Realtime events**

Clients connect to `GET /ws?since=<seq>`. The server subscribes each connection to topics allowed for its identity: `outlet:{id}:staff` (waiters), `outlet:{id}:kitchen` (KDS), `session:{id}` (guests of that session), `seatreq:{id}` (a waiting guest).

| Event | Topics | Payload |
| --- | --- | --- |
| `table.state_changed` | staff | table\_id, state, version |
| `seat_request.created` / `.resolved` | staff, seatreq | request, result, session\_id |
| `session.opened` / `.closed` / `.pin_regenerated` | staff, session | session (PIN only to staff) |
| `session.pin_locked` | staff | session\_id, device\_id |
| `order.pending_pin` | staff | order summary |
| `order.confirmed` | staff, kitchen, session | full order with items, allergies |
| `order.allergy_acknowledged` | staff, kitchen | order\_id, by |
| `order_item.status_changed` | staff, kitchen, session | item ids, status |
| `order_item.voided` | staff, kitchen, session | item id, reason |
| `menu_item.availability_changed` | staff, all sessions, kitchen | item id, available |
| `bill.updated` | staff, session | totals |
| `service_request.created` / `.resolved` | staff, session | kind |

Delivery: every event has an outlet-wide `seq`. On reconnect a client sends its last `seq`; the server replays missed events from the outbox, or sends `resync_required` if older than 24 h, and the client reloads its snapshot. Clients treat events as hints and ignore any `seq` they have already applied. Heartbeat ping every 20 s; a connection silent for 45 s is closed.

**9.6 Critical transactions**

- **Confirm seat request**: in one transaction, lock the table row (`SELECT … FOR UPDATE`), check state is `empty` or `reserved`, set `booked`, increment `version`, insert session with a new PIN, mark request confirmed, write outbox events. The partial unique index guarantees one active session per table even under a race.
- **Place order**: check session `active`; check device verified, else check PIN (constant-time compare, increment `failed_pin_count`, lock at 5); re-price every line from current menu and compare to the client's `price_version`; reject with 422 on any unavailable or changed line; insert order + items with snapshots; assign `round_no`; write `order.confirmed` + `bill.updated`; commit. Duplicate `Idempotency-Key` returns the original response.
- **PIN generation**: `crypto/rand`, 4 digits, excluding 0000, 1234, 4321 and four identical digits, and unique among the outlet's active sessions (so a guest entering a PIN for the wrong table fails). Stored encrypted (AES-GCM, key from secret manager), returned only to staff.
- **Item status**: only allowed transitions (section 4) are accepted; anything else returns 409.

## 10. Non-functional requirements, security and edge cases

The system must keep working through a dinner rush on restaurant Wi-Fi, and no failure may silently drop an order.

**10.1 Performance and reliability**

| Requirement | Target |
| --- | --- |
| Order confirmed → shown on KDS | p95 under 2 s, p99 under 5 s |
| API response time (non-report endpoints) | p95 under 300 ms |
| Menu load on 4G, first visit | Under 3 s to interactive; repeat visits under 1 s from cache |
| Capacity per outlet | 100 tables, 600 concurrent guest devices, 20 staff devices, 6 KDS screens |
| Uptime during opening hours | 99.9% monthly |
| Data loss | Zero confirmed orders lost; Postgres with point-in-time recovery, RPO 5 min, RTO 30 min |
| Deploys | Zero-downtime rolling deploys; WebSocket clients reconnect and replay |

**10.2 Security and privacy**

- TLS everywhere (HTTPS, WSS); HSTS on.
- Staff passwords hashed with argon2id; staff PINs also hashed; access JWT 15 min, refresh token 12 h in an httpOnly, Secure, SameSite=Strict cookie, rotated on use.
- Guest device tokens are 32 random bytes, stored only as SHA-256 hashes; a device can only read its own session.
- PIN brute force: 5 wrong attempts per device per session → 5-min lock; 15 wrong attempts across a table's devices → PIN auto-regenerated and waiter alerted; per-IP rate limit 30 PIN attempts per 10 min.
- Rate limits on all guest endpoints (e.g. 10 seat requests per device per hour, 30 orders per session per hour).
- QR codes carry only the random table code, never session IDs or PINs.
- Server-side authorisation on every endpoint by role and by ownership (outlet, session, device).
- Personal data kept to a minimum: guest name is optional; allergy data is health data, so it is kept only with the session and purged from guest-facing views when the session closes; bills keep it for 90 days for incident investigation, then remove it. Follow India's DPDP Act 2023 for consent notices and deletion requests.
- Audit log for every state change, void, discount, payment, PIN regeneration, lockout, allergy acknowledgement and setting change; retained 3 years.
- Dependency scanning (`govulncheck`) and static analysis in CI; secrets only in a secret manager.

**10.3 Usability and accessibility**

- WCAG 2.2 AA for the PWA: contrast, screen-reader labels, 44 px touch targets, no colour-only meaning (allergy alerts and states also have text).
- Waiter and KDS screens usable with wet or gloved hands: 48 px targets, no swipe-only actions, confirmations for destructive actions.
- Every live change in a staff app is visible within one glance (badge, colour, sound) without opening menus.

**10.4 Observability**

- Metrics: orders per minute, order-to-KDS latency, WebSocket connections per app type, reconnect rate, PIN failures, 4xx/5xx rates, prep time per item.
- Alerts: KDS device offline over 60 s during opening hours, outbox lag over 5 s, error rate over 2%.
- Structured logs with request ID, outlet, session and order IDs; traces across HTTP → DB → publish.

**10.5 Edge cases and required behaviour**

| Situation | Required behaviour |
| --- | --- |
| Two groups request the same Empty table | Both requests appear; the waiter confirms one; the other is told "Please see staff" and can be moved to another table. |
| Guest picks the wrong table number | Waiter rejects or uses Seat at another table; the guest's screen moves to the right table. |
| Guest requests a Reserved table | Waiter confirms only if it is the reserved party; otherwise rejects with reason or moves them. |
| Two waiters change the same table at once | Optimistic lock: second change gets 409 and a refreshed view. |
| Guest enters a PIN from another table | Fails (PINs are unique across active sessions) and counts as a wrong attempt. |
| PIN overheard by a neighbouring table | A neighbour could join this table and order onto its bill. Mitigations: the table screen shows the count of verified devices and tags the first round from each new device; the waiter can remove a device and regenerate the PIN. |
| Guest taps Place order twice or network retries | Idempotency key returns the same order; no duplicate ticket. |
| Item 86'd while in a guest's cart | Live greyed out; submit is rejected with that line highlighted. |
| Admin changes a price during service | Open bills keep confirmed prices; carts re-quote and the guest sees the new price before ordering. |
| Guest closes the browser mid-session | Device token and cart persist; reopening returns to the session. |
| Guest switches phone | New device joins the session with the PIN; old device stays verified until the session closes. |
| KDS loses Wi-Fi | Red offline bar and sound; waiter app shows "Kitchen screen offline"; on reconnect all open tickets reload. Waiter can read the order aloud as fallback. |
| Backend restarts during service | Clients reconnect and replay from `seq`; no confirmed order is lost because confirmation commits before any event is sent. |
| Dish sent back | Chef recalls the ticket; waiter may void and re-order or keep the item; reason logged. |
| Waiter voids an item already cooking | Needs manager approval; KDS shows VOID alert. |
| Guest leaves without paying | Manager closes the session with reason "walkout"; bill kept as unpaid for reporting. |
| Party moves tables mid-meal | Move session (P1): orders, bill, devices and PIN follow the session to the new table; old table becomes Empty. |
| Session left open overnight | At outlet closing time, managers get a list of open sessions; no auto-close, because money is involved. |
| Allergy declared after an order was sent | The new allergy is added to the session; already-sent open tickets are updated with a red "NEW ALLERGY" alert that needs acknowledgement again. |

## 11. Release plan, assumptions and open questions

Launch the P0 scope in one pilot outlet in about 12 weeks, then add P1 items once the pilot has run 2 weeks of real service.

**11.1 Phases**

| Phase | Weeks | Scope | Exit criteria |
| --- | --- | --- | --- |
| 0. Foundations | 1–2 | Repo, CI, schema, auth, outbox + WebSocket hub, admin menu and tables | Menu and tables editable; events reach a test client |
| 1. Floor and ordering | 3–6 | Client PWA (C-01 to C-43 P0), waiter floor, seat requests, PIN, order placement | A guest can be seated and place a confirmed order end to end |
| 2. Kitchen and billing | 7–9 | KDS P0, item status, serving, running bill, payments, close, bill numbering | Full meal from QR scan to paid bill with add-ons |
| 3. Hardening | 10–11 | Load test (600 devices), offline and reconnect tests, security review, accessibility audit, staff training mode | All NFR targets met in test |
| 4. Pilot | 12+ | One outlet, real service, daily review with staff | Success metrics (section 1) trending to target |
| 5. P1 | After pilot | Split bill, move/merge tables, discounts, reports, call waiter |  |

**11.2 Assumptions made in this PRD**

1. "Booked" means guests are seated and a session is active; "Reserved" means held for a future party; "Empty" means free. Decided: there is no fourth state such as "Needs cleaning".
2. One 4-digit PIN per table session (not per order). It confirms the device's first order and verifies that device; later rounds from it are add-ons that go straight to the kitchen and onto the bill. Decided: add-on rounds never need a fresh PIN.
3. The waiter collects payment in person; the system records it. Decided: no online payment in this build.
4. Single outlet with one kitchen and no bar in v1; all items, drinks included, go to the one kitchen display; the schema is outlet-scoped for future chains.
5. Prices are in INR. Decided: menu prices are shown without tax, GST is added only on the bill, and there is no service charge.

**11.3 Decisions from review**

All open questions are answered; nothing blocks the build.

| Question | Decision | Where it shows in this PRD |
| --- | --- | --- |
| Fresh PIN for every add-on round? | No | C-34, B-03 |
| "Needs cleaning" table state? | No | Section 4 |
| Bar or separate kitchen stations? | No bar; one kitchen display for all items | K-11 |
| Online payment in the PWA? | Not in this build | Non-goals, W-42 |
| Ordering without a phone? | Waiter orders on the guest's behalf from the waiter app | W-32 |
| Tax on the menu? | Menu shows prices without tax; taxes only on the bill | C-15, 8.1 rule 6 |
| Service charge? | No | 8.1 rule 7 |
| Languages? | English only | 5.6 |
| Printed KOT backup? | No; the kitchen display is the only kitchen copy | Section 7 |
| Allergen information in the kitchen? | Guest types allergies as free text; shown beside the order on the kitchen display. No allergen tags on dishes | K-02, K-03 |
