-- ------------------------------------------------------------ tickets

-- name: ListKitchenOrders :many
-- Rounds the kitchen may need to show: confirmed in the last day (open ones, the Done column,
-- the recall list and VOID alerts are all derived from these). Once a table's bill is closed its
-- tickets leave the kitchen screen entirely: the guests have paid and gone.
SELECT o.*, t.number AS table_number, ts.party_size
FROM orders o
JOIN table_sessions ts ON ts.id = o.session_id
JOIN dining_tables t ON t.id = ts.table_id
WHERE o.outlet_id = $1 AND o.status IN ('confirmed', 'completed') AND o.confirmed_at > sqlc.arg(since)::timestamptz
  AND ts.status <> 'closed'
ORDER BY o.confirmed_at, o.id;

-- name: ListItemsForOrders :many
SELECT * FROM order_items WHERE order_id = ANY(sqlc.arg(order_ids)::uuid[]) ORDER BY order_id, line_no;

-- name: ListModifiersForOrders :many
SELECT m.*, oi.order_id FROM order_item_modifiers m
JOIN order_items oi ON oi.id = m.order_item_id
JOIN modifiers mm ON mm.id = m.modifier_id
WHERE oi.order_id = ANY(sqlc.arg(order_ids)::uuid[])
ORDER BY oi.order_id, oi.line_no, mm.sort, m.name_snapshot, m.id;

-- name: GetOrderForUpdate :one
SELECT * FROM orders WHERE outlet_id = $1 AND id = $2 FOR UPDATE;

-- name: LockItems :many
-- Locks items (and returns them) in a stable order to avoid deadlocks between concurrent bulk updates.
SELECT * FROM order_items WHERE outlet_id = $1 AND id = ANY(sqlc.arg(ids)::uuid[]) ORDER BY id FOR UPDATE;

-- name: LockOrderItems :many
SELECT * FROM order_items WHERE order_id = $1 ORDER BY id FOR UPDATE;

-- ------------------------------------------------------------ item transitions (section 4)

-- name: SetItemsPreparing :exec
UPDATE order_items SET status = 'preparing', preparing_at = now() WHERE id = ANY(sqlc.arg(ids)::uuid[]);

-- name: SetItemsReady :exec
UPDATE order_items SET status = 'ready', ready_at = now() WHERE id = ANY(sqlc.arg(ids)::uuid[]);

-- name: SetItemsServed :exec
UPDATE order_items SET status = 'served', served_at = now() WHERE id = ANY(sqlc.arg(ids)::uuid[]);

-- name: RecallItems :exec
UPDATE order_items
SET status = 'preparing', preparing_at = now(), ready_at = NULL, served_at = NULL, recalled_at = now(), recall_reason = sqlc.arg(reason)
WHERE id = ANY(sqlc.arg(ids)::uuid[]);

-- name: VoidItem :one
UPDATE order_items
SET status = 'voided', voided_at = now(), void_reason = $2, voided_by = $3, void_approved_by = $4
WHERE id = $1
RETURNING *;

-- name: CompleteOrderIfDone :one
-- A round is completed when every item is Served or Voided (section 4).
UPDATE orders SET status = 'completed'
WHERE orders.id = $1 AND orders.status = 'confirmed'
  AND NOT EXISTS (SELECT 1 FROM order_items oi WHERE oi.order_id = orders.id AND oi.status NOT IN ('served', 'voided'))
RETURNING *;

-- name: ReopenOrder :exec
UPDATE orders SET status = 'confirmed' WHERE id = $1 AND status = 'completed';

-- name: AckAllergy :one
UPDATE orders SET allergy_ack_by = $2, allergy_ack_by_staff = $3, allergy_ack_at = now()
WHERE id = $1
RETURNING *;

-- name: ReflagSessionAllergies :many
-- A NEW ALLERGY declared after rounds were sent: open rounds take the new text and need a fresh
-- acknowledgement before any more cooking (10.5).
UPDATE orders
SET allergies_snapshot = sqlc.arg(allergies), allergy_ack_by = NULL, allergy_ack_by_staff = NULL, allergy_ack_at = NULL,
    allergy_changed_at = now()
WHERE orders.session_id = $1 AND orders.status = 'confirmed'
  AND EXISTS (SELECT 1 FROM order_items oi WHERE oi.order_id = orders.id AND oi.status IN ('sent', 'preparing'))
RETURNING orders.id;

-- ------------------------------------------------------------ waiter views

-- name: ListReadyItemsByTable :many
SELECT ts.table_id, count(*)::int AS n, min(oi.ready_at)::timestamptz AS since
FROM order_items oi
JOIN orders o ON o.id = oi.order_id
JOIN table_sessions ts ON ts.id = o.session_id
WHERE oi.outlet_id = $1 AND oi.status = 'ready' AND ts.status <> 'closed'
GROUP BY ts.table_id;

-- name: KitchenLastSeen :one
SELECT COALESCE(max(last_seen_at), 'epoch'::timestamptz)::timestamptz AS last_seen FROM devices
WHERE outlet_id = $1 AND kind = 'kds' AND revoked_at IS NULL;

-- name: TouchDeviceNow :exec
UPDATE devices SET last_seen_at = now()
WHERE id = $1 AND (last_seen_at IS NULL OR last_seen_at < now() - interval '10 seconds');

-- name: ListManagers :many
SELECT id, name FROM staff_users
WHERE outlet_id = $1 AND active AND 'manager' = ANY(roles) AND pin_hash IS NOT NULL
ORDER BY name;

-- name: GetItemsByIDs :many
-- Unlocked read, used to find which orders to lock first.
SELECT * FROM order_items WHERE outlet_id = $1 AND id = ANY(sqlc.arg(ids)::uuid[]);
