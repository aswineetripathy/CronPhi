-- Audit log viewer (A-08): newest first, filtered by date, staff, action and table.

-- name: ListAuditLog :many
-- Each entry's table is derived from what it refers to; for sessions that later moved this is
-- the table they are on now.
WITH a AS (
    SELECT l.*,
        CASE l.entity
            WHEN 'dining_table'    THEN l.entity_id
            WHEN 'table_session'   THEN (SELECT s.table_id FROM table_sessions s WHERE s.id = l.entity_id)
            WHEN 'order'           THEN (SELECT s.table_id FROM orders o JOIN table_sessions s ON s.id = o.session_id WHERE o.id = l.entity_id)
            WHEN 'order_item'      THEN (SELECT s.table_id FROM order_items oi JOIN orders o ON o.id = oi.order_id JOIN table_sessions s ON s.id = o.session_id WHERE oi.id = l.entity_id)
            WHEN 'payment'         THEN (SELECT s.table_id FROM payments p JOIN table_sessions s ON s.id = p.session_id WHERE p.id = l.entity_id)
            WHEN 'discount'        THEN (SELECT s.table_id FROM discounts d JOIN table_sessions s ON s.id = d.session_id WHERE d.id = l.entity_id)
            WHEN 'service_request' THEN (SELECT s.table_id FROM service_requests r JOIN table_sessions s ON s.id = r.session_id WHERE r.id = l.entity_id)
            WHEN 'seat_request'    THEN (SELECT r.table_id FROM seat_requests r WHERE r.id = l.entity_id)
        END::uuid AS table_id
    FROM audit_log l
    WHERE l.outlet_id = sqlc.arg(outlet_id)
      AND l.created_at >= sqlc.arg(from_ts) AND l.created_at < sqlc.arg(to_ts)
      AND (sqlc.narg(staff_id)::uuid IS NULL OR (l.actor_type = 'staff' AND l.actor_id = sqlc.narg(staff_id)))
      AND (sqlc.narg(action)::text IS NULL OR l.action = sqlc.narg(action) OR
           (right(sqlc.narg(action), 1) = '.' AND starts_with(l.action, sqlc.narg(action))))
      AND (sqlc.narg(before_at)::timestamptz IS NULL OR (l.created_at, l.id) < (sqlc.narg(before_at), sqlc.narg(before_id)::uuid))
)
SELECT a.id, a.created_at, a.actor_type, a.actor_id, a.device_id, a.action, a.entity, a.entity_id, a.before, a.after,
       COALESCE(host(a.ip), '')::text AS ip, a.table_id, t.number AS table_number,
       su.name AS actor_name, d.name AS device_name, d.kind AS device_kind
FROM a
LEFT JOIN dining_tables t ON t.id = a.table_id
LEFT JOIN staff_users su ON a.actor_type = 'staff' AND su.id = a.actor_id
LEFT JOIN devices d ON d.id = a.device_id
WHERE sqlc.narg(table_id)::uuid IS NULL OR a.table_id = sqlc.narg(table_id)
ORDER BY a.created_at DESC, a.id DESC
LIMIT sqlc.arg(lim);

-- name: ListAuditActions :many
SELECT DISTINCT action FROM audit_log WHERE outlet_id = $1 ORDER BY action;
