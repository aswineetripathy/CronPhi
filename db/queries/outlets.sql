-- name: GetOutlet :one
SELECT * FROM outlets WHERE id = $1;

-- name: GetOutletByDomain :one
SELECT * FROM outlets WHERE domain = $1;

-- name: ListOutletsLimit :many
SELECT * FROM outlets ORDER BY created_at LIMIT $1;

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
