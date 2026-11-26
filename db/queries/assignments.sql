-- Table assignment (W-36) and the floor's "My tables" filter (W-04).

-- name: ListAssignments :many
SELECT ta.table_id, ta.staff_id, s.name AS staff_name
FROM table_assignments ta JOIN staff_users s ON s.id = ta.staff_id
WHERE ta.outlet_id = $1;

-- name: ListAssignmentsForUpdate :many
SELECT * FROM table_assignments WHERE outlet_id = $1 AND table_id = ANY(sqlc.arg(table_ids)::uuid[]) FOR UPDATE;

-- name: UpsertAssignment :exec
INSERT INTO table_assignments (outlet_id, table_id, staff_id, assigned_by)
VALUES ($1, $2, $3, $4)
ON CONFLICT (table_id) DO UPDATE SET staff_id = EXCLUDED.staff_id, assigned_by = EXCLUDED.assigned_by, assigned_at = now();

-- name: DeleteAssignment :exec
DELETE FROM table_assignments WHERE outlet_id = $1 AND table_id = $2;

-- name: DeleteAllAssignments :execrows
DELETE FROM table_assignments WHERE outlet_id = $1;

-- name: CountOutletTables :one
SELECT count(*)::int FROM dining_tables WHERE outlet_id = $1 AND archived_at IS NULL AND id = ANY(sqlc.arg(table_ids)::uuid[]);

-- name: ListFloorStaff :many
-- Who tables can be assigned to: active waiters and managers.
SELECT id, name, roles FROM staff_users
WHERE outlet_id = $1 AND active AND (roles && ARRAY['waiter','manager']::text[])
ORDER BY name;

-- name: GetFloorStaff :one
SELECT id, name FROM staff_users
WHERE outlet_id = $1 AND id = $2 AND active AND (roles && ARRAY['waiter','manager']::text[]);
