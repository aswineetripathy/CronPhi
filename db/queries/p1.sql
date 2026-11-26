-- ------------------------------------------------------------ discounts (W-41)

-- name: InsertDiscount :one
INSERT INTO discounts (outlet_id, session_id, kind, value, reason, created_by, approved_by)
VALUES ($1, $2, $3, $4, $5, $6, $7)
RETURNING *;

-- name: RemoveDiscount :one
UPDATE discounts SET removed_at = now(), removed_by = $3
WHERE session_id = $1 AND id = $2 AND removed_at IS NULL
RETURNING *;

-- ------------------------------------------------------------ service requests (C-42)

-- name: RecentOpenServiceRequest :one
-- Repeated taps within 60 s are merged into the open request.
SELECT * FROM service_requests
WHERE session_id = $1 AND kind = $2 AND status = 'open' AND created_at > now() - interval '60 seconds'
ORDER BY created_at DESC LIMIT 1;

-- name: InsertServiceRequest :one
INSERT INTO service_requests (outlet_id, session_id, kind) VALUES ($1, $2, $3) RETURNING *;

-- name: GetServiceRequestForUpdate :one
SELECT * FROM service_requests WHERE outlet_id = $1 AND id = $2 FOR UPDATE;

-- name: ResolveServiceRequest :one
UPDATE service_requests SET status = 'resolved', resolved_by = $2, resolved_at = now()
WHERE id = $1 AND status = 'open'
RETURNING *;

-- name: ResolveSessionServiceRequests :many
UPDATE service_requests SET status = 'resolved', resolved_by = $2, resolved_at = now()
WHERE session_id = $1 AND status = 'open' AND (sqlc.narg(kind)::text IS NULL OR kind = sqlc.narg(kind)::text)
RETURNING *;

-- name: ListOpenServiceRequests :many
SELECT sr.*, ts.table_id
FROM service_requests sr JOIN table_sessions ts ON ts.id = sr.session_id
WHERE sr.outlet_id = $1 AND sr.status = 'open' AND ts.status <> 'closed'
ORDER BY sr.created_at;

-- name: ListSessionOpenServiceRequests :many
SELECT * FROM service_requests WHERE session_id = $1 AND status = 'open' ORDER BY created_at;

-- ------------------------------------------------------------ move / merge (W-35)

-- name: SetSessionTable :one
UPDATE table_sessions SET table_id = $2 WHERE id = $1 AND status <> 'closed' RETURNING *;

-- name: MaxRoundNo :one
SELECT COALESCE(max(round_no), 0)::int FROM orders WHERE session_id = $1;

-- name: MoveOrdersToSession :exec
-- Rounds of the merged session follow the target's, so (session_id, round_no) stays unique.
UPDATE orders
SET session_id = sqlc.arg(to_session),
    round_no = CASE WHEN round_no IS NULL THEN NULL ELSE round_no + sqlc.arg(offset_by)::int END
WHERE session_id = sqlc.arg(from_session);

-- name: MoveDevicesToSession :many
UPDATE session_devices sd
SET session_id = sqlc.arg(to_session)
WHERE sd.session_id = sqlc.arg(from_session) AND sd.removed_at IS NULL
  AND sd.guest_device_id NOT IN (SELECT t.guest_device_id FROM session_devices t WHERE t.session_id = sqlc.arg(to_session))
RETURNING sd.guest_device_id;

-- name: RemoveRemainingDevices :exec
UPDATE session_devices SET removed_at = now() WHERE session_id = $1 AND removed_at IS NULL;

-- name: MoveDiscountsToSession :exec
UPDATE discounts SET session_id = sqlc.arg(to_session) WHERE session_id = sqlc.arg(from_session);

-- name: CountSessionPayments :one
SELECT count(*) FROM payments WHERE session_id = $1;

-- name: CloseMergedSession :one
UPDATE table_sessions
SET status = 'closed', closed_at = now(), closed_by = $2, close_reason = $3, merged_into = $4
WHERE id = $1 AND status <> 'closed'
RETURNING *;

-- name: UpdateSessionPartySize :exec
UPDATE table_sessions SET party_size = $2 WHERE id = $1;
