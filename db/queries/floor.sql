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
ORDER BY a.sort, a.name, t.number;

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
