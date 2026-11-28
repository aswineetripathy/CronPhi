-- ------------------------------------------------------------ areas

-- name: ListAreas :many
SELECT * FROM areas WHERE outlet_id = $1 AND archived_at IS NULL ORDER BY sort, name, id;

-- name: GetArea :one
SELECT * FROM areas WHERE outlet_id = $1 AND id = $2 AND archived_at IS NULL;

-- name: CreateArea :one
INSERT INTO areas (outlet_id, name, sort) VALUES ($1, $2, $3) RETURNING *;

-- name: UpdateArea :one
UPDATE areas SET name = $3, sort = $4
WHERE outlet_id = $1 AND id = $2 AND archived_at IS NULL
RETURNING *;

-- name: ArchiveArea :one
UPDATE areas SET archived_at = now()
WHERE outlet_id = $1 AND id = $2 AND archived_at IS NULL
RETURNING *;

-- name: CountTablesInArea :one
SELECT count(*) FROM dining_tables WHERE area_id = $1 AND archived_at IS NULL;

-- ------------------------------------------------------------ tables

-- name: ListTables :many
SELECT t.*, a.name AS area_name, a.sort AS area_sort
FROM dining_tables t
JOIN areas a ON a.id = t.area_id
WHERE t.outlet_id = $1 AND t.archived_at IS NULL
-- Natural order: T1, T2 … T10 (letters first, then the number as a number).
ORDER BY a.sort, a.name, lower(substring(t.number from '^[^0-9]*')), substring(t.number from '[0-9]+')::numeric NULLS FIRST, t.number;

-- name: GetTable :one
SELECT * FROM dining_tables WHERE outlet_id = $1 AND id = $2 AND archived_at IS NULL;

-- name: GetTableForUpdate :one
SELECT * FROM dining_tables WHERE outlet_id = $1 AND id = $2 AND archived_at IS NULL FOR UPDATE;

-- name: GetTableByQRCode :one
SELECT t.*, a.name AS area_name
FROM dining_tables t
JOIN areas a ON a.id = t.area_id
WHERE t.qr_code = $1 AND t.archived_at IS NULL;

-- name: CreateTable :one
INSERT INTO dining_tables (outlet_id, number, area_id, capacity, qr_code)
VALUES ($1, $2, $3, $4, $5)
RETURNING *;

-- name: UpdateTable :one
UPDATE dining_tables SET number = $3, area_id = $4, capacity = $5
WHERE outlet_id = $1 AND id = $2 AND archived_at IS NULL
RETURNING *;

-- name: SetTableQRCode :one
UPDATE dining_tables SET qr_code = $3
WHERE outlet_id = $1 AND id = $2 AND archived_at IS NULL
RETURNING *;

-- name: ArchiveTable :one
UPDATE dining_tables SET archived_at = now()
WHERE outlet_id = $1 AND id = $2 AND archived_at IS NULL
RETURNING *;

-- name: HasOpenSession :one
SELECT EXISTS (SELECT 1 FROM table_sessions WHERE table_id = $1 AND status <> 'closed');

-- name: HasPendingSeatRequest :one
SELECT EXISTS (SELECT 1 FROM seat_requests WHERE table_id = $1 AND status = 'pending' AND expires_at > now());

-- ------------------------------------------------------------ table state (phase 1)

-- name: SetTableState :one
UPDATE dining_tables
SET state = $3, reservation = $4, version = version + 1,
    state_changed_by = $5, state_changed_at = now()
WHERE outlet_id = $1 AND id = $2
RETURNING *;

-- name: GetStaffName :one
SELECT name FROM staff_users WHERE id = $1;

-- ------------------------------------------------------------ sessions

-- name: ListOpenPinLookups :many
SELECT pin_lookup FROM table_sessions WHERE outlet_id = $1 AND status <> 'closed';

-- name: CreateSession :one
INSERT INTO table_sessions (id, outlet_id, table_id, party_size, pin_encrypted, pin_lookup, opened_by)
VALUES ($1, $2, $3, $4, $5, $6, $7)
RETURNING *;

-- name: GetSession :one
SELECT * FROM table_sessions WHERE outlet_id = $1 AND id = $2;

-- name: GetSessionForUpdate :one
SELECT * FROM table_sessions WHERE outlet_id = $1 AND id = $2 FOR UPDATE;

-- name: GetOpenSessionByTable :one
SELECT * FROM table_sessions WHERE table_id = $1 AND status <> 'closed';

-- name: UpdateSessionPin :one
UPDATE table_sessions
SET pin_encrypted = $2, pin_lookup = $3, pin_version = pin_version + 1, failed_pin_total = 0
WHERE id = $1
RETURNING *;

-- name: IncrementSessionPinFailures :one
UPDATE table_sessions SET failed_pin_total = failed_pin_total + 1 WHERE id = $1 RETURNING failed_pin_total;

-- name: SetSessionAllergies :one
UPDATE table_sessions SET allergies = $2 WHERE id = $1 RETURNING *;

-- name: ListOpenSessions :many
SELECT * FROM table_sessions WHERE outlet_id = $1 AND status <> 'closed';

-- ------------------------------------------------------------ session devices

-- name: AddSessionDevice :one
-- Joining (or rejoining after removal) always starts unverified.
INSERT INTO session_devices (outlet_id, session_id, guest_device_id)
VALUES ($1, $2, $3)
ON CONFLICT (session_id, guest_device_id) DO UPDATE
SET removed_at = NULL,
    verified_at = CASE WHEN session_devices.removed_at IS NULL THEN session_devices.verified_at ELSE NULL END
RETURNING *;

-- name: GetSessionDevice :one
SELECT * FROM session_devices WHERE session_id = $1 AND guest_device_id = $2;

-- name: GetSessionDeviceForUpdate :one
SELECT * FROM session_devices WHERE session_id = $1 AND guest_device_id = $2 FOR UPDATE;

-- name: VerifySessionDevice :exec
UPDATE session_devices SET verified_at = now(), failed_pin_count = 0, locked_until = NULL WHERE id = $1;

-- name: RecordDevicePinFailure :one
UPDATE session_devices
SET failed_pin_count = failed_pin_count + 1,
    locked_until = CASE
        WHEN failed_pin_count + 1 >= sqlc.arg(max_attempts)::int
        THEN now() + make_interval(secs => sqlc.arg(lock_seconds)::int)
        ELSE locked_until END
WHERE id = $1
RETURNING failed_pin_count, locked_until;

-- name: UnlockSessionDevice :one
UPDATE session_devices SET failed_pin_count = 0, locked_until = NULL
WHERE session_id = $1 AND guest_device_id = $2 AND removed_at IS NULL
RETURNING *;

-- name: RemoveSessionDevice :one
UPDATE session_devices SET removed_at = now(), verified_at = NULL
WHERE session_id = $1 AND guest_device_id = $2 AND removed_at IS NULL
RETURNING *;

-- name: ListSessionDevices :many
SELECT * FROM session_devices WHERE session_id = $1 AND removed_at IS NULL ORDER BY created_at;

-- name: ListOpenSessionDeviceStats :many
SELECT sd.session_id,
       count(*) FILTER (WHERE sd.verified_at IS NOT NULL)::int AS verified,
       count(*) FILTER (WHERE sd.locked_until > now())::int AS locked
FROM session_devices sd
JOIN table_sessions ts ON ts.id = sd.session_id
WHERE ts.outlet_id = $1 AND ts.status <> 'closed' AND sd.removed_at IS NULL
GROUP BY sd.session_id;

-- ------------------------------------------------------------ seat requests

-- name: CreateSeatRequest :one
INSERT INTO seat_requests (outlet_id, table_id, guest_device_id, party_size, guest_name, expires_at)
VALUES ($1, $2, $3, $4, $5, $6)
RETURNING *;

-- name: GetSeatRequest :one
SELECT * FROM seat_requests WHERE outlet_id = $1 AND id = $2;

-- name: GetSeatRequestForUpdate :one
SELECT * FROM seat_requests WHERE outlet_id = $1 AND id = $2 FOR UPDATE;

-- name: ResolveSeatRequest :one
UPDATE seat_requests
SET status = $2, resolved_by = $3, resolved_at = now(), reason = $4, moved_to_table_id = $5, session_id = $6
WHERE id = $1 AND status = 'pending'
RETURNING *;

-- name: SupersedeDeviceSeatRequests :many
-- A device has at most one pending request: a new one replaces the old.
UPDATE seat_requests SET status = 'expired', resolved_at = now(), reason = 'superseded'
WHERE guest_device_id = $1 AND status = 'pending'
RETURNING *;

-- name: ExpireSeatRequests :many
UPDATE seat_requests SET status = 'expired', resolved_at = now(), reason = 'no_staff_action'
WHERE status = 'pending' AND expires_at <= now()
RETURNING *;

-- name: ListPendingSeatRequests :many
SELECT sr.*, t.number AS table_number
FROM seat_requests sr
JOIN dining_tables t ON t.id = sr.table_id
WHERE sr.outlet_id = $1 AND sr.status = 'pending' AND sr.expires_at > now()
ORDER BY sr.created_at;

-- name: ListOtherPendingSeatRequestsForTable :many
SELECT * FROM seat_requests
WHERE table_id = $1 AND id <> $2 AND status = 'pending' AND expires_at > now();

-- name: ListActiveLockouts :many
SELECT sd.session_id, sd.guest_device_id, sd.locked_until, sd.updated_at, ts.table_id
FROM session_devices sd JOIN table_sessions ts ON ts.id = sd.session_id
WHERE ts.outlet_id = $1 AND ts.status <> 'closed' AND sd.removed_at IS NULL AND sd.locked_until > now()
ORDER BY sd.updated_at;

-- name: ListPendingPinOrders :many
SELECT o.id, o.session_id, o.placed_by_device, o.created_at, o.expires_at, ts.table_id
FROM orders o JOIN table_sessions ts ON ts.id = o.session_id
WHERE o.outlet_id = $1 AND o.status = 'pending_pin' AND o.expires_at > now()
ORDER BY o.created_at;

-- name: ListPendingApprovalOrders :many
SELECT o.id, o.session_id, o.created_at, ts.table_id
FROM orders o JOIN table_sessions ts ON ts.id = o.session_id
WHERE o.outlet_id = $1 AND o.status = 'pending_approval'
ORDER BY o.created_at;

-- name: ListGuestTables :many
SELECT t.id, t.number, t.state, a.id AS area_id, a.name AS area_name, a.sort AS area_sort,
       EXISTS (SELECT 1 FROM table_sessions s WHERE s.table_id = t.id AND s.status <> 'closed') AS session_active
FROM dining_tables t JOIN areas a ON a.id = t.area_id
WHERE t.outlet_id = $1 AND t.archived_at IS NULL AND a.archived_at IS NULL
-- Natural order: T1, T2 … T10 (letters first, then the number as a number).
ORDER BY a.sort, a.name, lower(substring(t.number from '^[^0-9]*')), substring(t.number from '[0-9]+')::numeric NULLS FIRST, t.number;

-- name: GetDeviceGuestName :one
-- The name this phone gave when it asked for the table, if any (Play Game G-10: nickname default).
SELECT COALESCE(guest_name, '')::text FROM seat_requests
WHERE session_id = $1 AND guest_device_id = $2 AND COALESCE(guest_name, '') <> ''
ORDER BY created_at DESC LIMIT 1;

-- name: SessionHasFoodWaiting :one
-- Play Game G-01: any of the table's confirmed dishes still Sent, Preparing or Ready.
SELECT EXISTS (
  SELECT 1 FROM order_items oi JOIN orders o ON o.id = oi.order_id
  WHERE o.session_id = $1 AND o.status = 'confirmed' AND oi.status IN ('sent', 'preparing', 'ready')
)::bool AS waiting;

-- name: ListTablesWithFoodWaiting :many
-- Play Game from the table picker: tables whose open session has a confirmed dish still Sent,
-- Preparing or Ready (the same rule as SessionHasFoodWaiting, for all tables at once).
SELECT DISTINCT s.table_id FROM table_sessions s
JOIN orders o ON o.session_id = s.id
JOIN order_items oi ON oi.order_id = o.id
WHERE s.outlet_id = $1 AND s.status <> 'closed' AND o.status = 'confirmed'
  AND oi.status IN ('sent', 'preparing', 'ready');
