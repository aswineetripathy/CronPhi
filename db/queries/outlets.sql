-- name: GetOutlet :one
SELECT * FROM outlets WHERE id = $1;

-- name: GetOutletByDomain :one
SELECT * FROM outlets WHERE domain = $1 AND kind = 'live' AND archived_at IS NULL;

-- name: ListOutletsLimit :many
-- Live outlets only: a training outlet must never be picked as "the only outlet".
SELECT * FROM outlets WHERE kind = 'live' AND archived_at IS NULL ORDER BY created_at LIMIT $1;

-- name: CreateOutlet :one
INSERT INTO outlets (name, gstin, currency, timezone, domain, settings)
VALUES ($1, $2, $3, $4, $5, $6)
RETURNING *;

-- name: GetOutletForUpdate :one
SELECT * FROM outlets WHERE id = $1 FOR UPDATE;

-- name: UpdateOutlet :one
UPDATE outlets
SET name = $2, gstin = $3, currency = $4, timezone = $5, domain = $6, settings = $7
WHERE id = $1
RETURNING *;

-- ------------------------------------------------------------ training mode

-- name: GetActiveTrainingOutlet :one
SELECT * FROM outlets WHERE parent_id = $1 AND kind = 'training' AND archived_at IS NULL;

-- name: ArchiveTrainingOutlets :many
UPDATE outlets SET archived_at = now()
WHERE parent_id = $1 AND kind = 'training' AND archived_at IS NULL
RETURNING id;

-- name: CreateTrainingOutlet :one
INSERT INTO outlets (name, gstin, currency, timezone, settings, kind, parent_id)
VALUES ($1, '', $2, $3, $4, 'training', $5)
RETURNING *;

-- name: DeactivateOutletStaff :exec
UPDATE staff_users SET active = false WHERE outlet_id = $1;

-- name: RevokeOutletDevices :exec
UPDATE devices SET revoked_at = now() WHERE outlet_id = $1 AND revoked_at IS NULL;

-- name: RevokeOutletRefreshTokens :exec
UPDATE staff_refresh_tokens SET revoked_at = now() WHERE outlet_id = $1 AND revoked_at IS NULL;
