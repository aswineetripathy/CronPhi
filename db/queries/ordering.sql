-- name: GetOrderByDeviceKey :one
SELECT * FROM orders WHERE placed_by_device = $1 AND idempotency_key = $2;

-- name: GetOrderByStaffKey :one
SELECT * FROM orders WHERE placed_by_staff = $1 AND idempotency_key = $2;

-- name: GetOrder :one
SELECT * FROM orders WHERE outlet_id = $1 AND id = $2;

-- name: CreateOrder :one
INSERT INTO orders (outlet_id, session_id, round_no, source, placed_by_device, placed_by_staff, status,
                    idempotency_key, request_hash, confirmed_at, expires_at, allergies_snapshot, tags)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13)
RETURNING *;

-- name: ConfirmPendingOrder :one
UPDATE orders
SET status = 'confirmed', round_no = $2, confirmed_at = now(), expires_at = NULL, allergies_snapshot = $3
WHERE id = $1 AND status = 'pending_pin'
RETURNING *;

-- name: NextRoundNo :one
SELECT (COALESCE(max(round_no), 0) + 1)::int FROM orders WHERE session_id = $1;

-- name: InsertOrderItem :one
INSERT INTO order_items (outlet_id, order_id, menu_item_id, name_snapshot, unit_price, qty, tax_class_id,
                         tax_rate_bp, prep_minutes_snapshot, note, status, sent_at, line_no, tags)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14)
RETURNING *;

-- name: InsertOrderItemModifier :exec
INSERT INTO order_item_modifiers (outlet_id, order_item_id, modifier_id, name_snapshot, price_delta)
VALUES ($1, $2, $3, $4, $5);

-- name: DeleteOrderItemModifiersForOrder :exec
DELETE FROM order_item_modifiers WHERE order_item_id IN (SELECT id FROM order_items WHERE order_id = $1);

-- name: DeleteOrderItemsForOrder :exec
DELETE FROM order_items WHERE order_id = $1;

-- name: ListSessionOrders :many
SELECT * FROM orders WHERE session_id = $1 ORDER BY created_at;

-- name: ListOrderItemsForSession :many
SELECT oi.* FROM order_items oi JOIN orders o ON o.id = oi.order_id
WHERE o.session_id = $1 ORDER BY oi.order_id, oi.line_no;

-- name: ListOrderItemModifiersForSession :many
-- Modifiers follow the menu's own order within each line.
SELECT m.* FROM order_item_modifiers m
JOIN order_items oi ON oi.id = m.order_item_id
JOIN orders o ON o.id = oi.order_id
JOIN modifiers mm ON mm.id = m.modifier_id
WHERE o.session_id = $1 ORDER BY oi.order_id, oi.line_no, mm.sort, m.name_snapshot, m.id;

-- name: ListOrderItems :many
SELECT * FROM order_items WHERE order_id = $1 ORDER BY line_no;

-- name: ListOrderItemModifiers :many
SELECT m.* FROM order_item_modifiers m
JOIN order_items oi ON oi.id = m.order_item_id
JOIN modifiers mm ON mm.id = m.modifier_id
WHERE oi.order_id = $1 ORDER BY oi.line_no, mm.sort, m.name_snapshot, m.id;

-- name: ExpirePendingOrders :many
UPDATE orders SET status = 'expired'
WHERE status = 'pending_pin' AND expires_at <= now()
RETURNING *;

-- name: SupersedeDevicePendingOrders :many
-- A new cart from the same device replaces its earlier order still waiting for the PIN.
UPDATE orders SET status = 'expired'
WHERE session_id = $1 AND placed_by_device = $2 AND status = 'pending_pin' AND id <> sqlc.arg(keep_id)::uuid
RETURNING *;

-- name: ExpireSessionPendingOrders :many
-- On close: rounds still waiting for a PIN or for the waiter's approval (B-04) never happen.
UPDATE orders SET status = 'expired'
WHERE session_id = $1 AND status IN ('pending_pin','pending_approval')
RETURNING *;

-- name: CountPendingPinOrders :many
SELECT session_id, count(*)::int AS n FROM orders
WHERE outlet_id = $1 AND status = 'pending_pin' AND expires_at > now()
GROUP BY session_id;

-- name: HasConfirmedOrderFromDevice :one
SELECT EXISTS (SELECT 1 FROM orders WHERE session_id = $1 AND placed_by_device = $2 AND status IN ('confirmed','completed'));

-- ------------------------------------------------------------ billing

-- name: ListTaxClassNames :many
SELECT id, name FROM tax_classes WHERE outlet_id = $1;

-- name: ListSessionDiscounts :many
SELECT * FROM discounts WHERE session_id = $1 AND removed_at IS NULL ORDER BY created_at, id;

-- name: SumSessionPayments :one
SELECT COALESCE(sum(amount), 0)::bigint FROM payments WHERE session_id = $1;

-- name: ExpireSessionPendingOrdersForDevice :many
UPDATE orders SET status = 'expired'
WHERE session_id = $1 AND placed_by_device = $2 AND status IN ('pending_pin','pending_approval')
RETURNING *;

-- ------------------------------------------------------------ round approval (B-04)

-- name: AwaitApproval :one
-- A round that waited for the PIN, after Request bill, now waits for the waiter instead.
UPDATE orders SET status = 'pending_approval', expires_at = NULL
WHERE id = $1 AND status = 'pending_pin'
RETURNING *;

-- name: ApproveOrder :one
UPDATE orders
SET status = 'confirmed', round_no = $2, confirmed_at = now(), allergies_snapshot = $3,
    decided_by = $4, decided_at = now()
WHERE id = $1 AND status = 'pending_approval'
RETURNING *;

-- name: RejectOrder :one
UPDATE orders
SET status = 'rejected', decided_by = $2, decided_at = now(), reject_reason = $3
WHERE id = $1 AND status = 'pending_approval'
RETURNING *;

-- name: SendOrderItems :exec
UPDATE order_items SET status = 'sent', sent_at = now() WHERE order_id = $1 AND status = 'pending';

-- name: ListUnavailableInOrder :many
-- What can no longer be made: dishes and options marked unavailable or removed since the guest ordered.
SELECT oi.name_snapshot::text AS name FROM order_items oi JOIN menu_items mi ON mi.id = oi.menu_item_id
WHERE oi.order_id = $1 AND (NOT mi.available OR mi.archived_at IS NOT NULL)
UNION
SELECT (oi.name_snapshot || ': ' || m.name_snapshot)::text FROM order_item_modifiers m
JOIN order_items oi ON oi.id = m.order_item_id JOIN modifiers mm ON mm.id = m.modifier_id
WHERE oi.order_id = $1 AND (NOT mm.available OR mm.archived_at IS NOT NULL)
ORDER BY 1;
