-- Reports (A-07). Ranges are [from, to) instants; days are grouped in the outlet's time zone.

-- name: ReportDailySales :many
SELECT (b.created_at AT TIME ZONE sqlc.arg(tz)::text)::date AS day,
       count(*)::int AS bills,
       COALESCE(sum(b.subtotal), 0)::bigint AS subtotal,
       COALESCE(sum(b.discount_total), 0)::bigint AS discounts,
       COALESCE(sum(b.tax_total), 0)::bigint AS tax,
       COALESCE(sum(b.round_off), 0)::bigint AS round_off,
       COALESCE(sum(b.grand_total), 0)::bigint AS total,
       COALESCE(sum(b.paid_total), 0)::bigint AS paid,
       count(*) FILTER (WHERE (b.snapshot->>'unpaid')::boolean)::int AS unpaid_bills,
       COALESCE(sum(b.grand_total - b.paid_total) FILTER (WHERE (b.snapshot->>'unpaid')::boolean), 0)::bigint AS unpaid_amount
FROM bills b
WHERE b.outlet_id = $1 AND b.created_at >= sqlc.arg(from_ts)::timestamptz AND b.created_at < sqlc.arg(to_ts)::timestamptz
GROUP BY 1 ORDER BY 1;

-- name: ReportPaymentsByDay :many
SELECT (b.created_at AT TIME ZONE sqlc.arg(tz)::text)::date AS day, p.method, COALESCE(sum(p.amount), 0)::bigint AS amount
FROM payments p JOIN bills b ON b.session_id = p.session_id
WHERE b.outlet_id = $1 AND b.created_at >= sqlc.arg(from_ts)::timestamptz AND b.created_at < sqlc.arg(to_ts)::timestamptz
GROUP BY 1, 2 ORDER BY 1, 2;

-- name: ReportItemSales :many
SELECT oi.menu_item_id, oi.name_snapshot AS name,
       COALESCE(sum(oi.qty) FILTER (WHERE oi.status <> 'voided'), 0)::int AS qty,
       COALESCE(sum((oi.unit_price + COALESCE(m.deltas, 0)) * oi.qty) FILTER (WHERE oi.status <> 'voided'), 0)::bigint AS revenue,
       COALESCE(sum(oi.qty) FILTER (WHERE oi.status = 'voided'), 0)::int AS voided_qty
FROM order_items oi
JOIN orders o ON o.id = oi.order_id
JOIN bills b ON b.session_id = o.session_id
LEFT JOIN (SELECT order_item_id, sum(price_delta) AS deltas FROM order_item_modifiers GROUP BY order_item_id) m ON m.order_item_id = oi.id
WHERE b.outlet_id = $1 AND b.created_at >= sqlc.arg(from_ts)::timestamptz AND b.created_at < sqlc.arg(to_ts)::timestamptz
  AND o.status IN ('confirmed', 'completed')
GROUP BY oi.menu_item_id, oi.name_snapshot
ORDER BY revenue DESC, name;

-- name: ReportVoidsByStaff :many
SELECT oi.voided_by, COALESCE(s.name, '')::text AS staff_name, oi.void_approved_by, COALESCE(a.name, '')::text AS approver_name,
       count(*)::int AS voids,
       COALESCE(sum((oi.unit_price + COALESCE(m.deltas, 0)) * oi.qty), 0)::bigint AS value
FROM order_items oi
LEFT JOIN staff_users s ON s.id = oi.voided_by
LEFT JOIN staff_users a ON a.id = oi.void_approved_by
LEFT JOIN (SELECT order_item_id, sum(price_delta) AS deltas FROM order_item_modifiers GROUP BY order_item_id) m ON m.order_item_id = oi.id
WHERE oi.outlet_id = $1 AND oi.status = 'voided'
  AND oi.voided_at >= sqlc.arg(from_ts)::timestamptz AND oi.voided_at < sqlc.arg(to_ts)::timestamptz
GROUP BY oi.voided_by, s.name, oi.void_approved_by, a.name
ORDER BY value DESC;

-- name: ReportDiscountsByStaff :many
-- Amounts are the resolved ones frozen on the closed bills.
SELECT d.created_by, COALESCE(s.name, '')::text AS staff_name, d.approved_by, COALESCE(a.name, '')::text AS approver_name,
       count(*)::int AS discounts,
       COALESCE(sum((x->>'amount')::bigint), 0)::bigint AS amount
FROM bills b
CROSS JOIN LATERAL jsonb_array_elements(COALESCE(b.snapshot->'bill'->'discounts', '[]'::jsonb)) x
JOIN discounts d ON d.id = (x->>'id')::uuid
LEFT JOIN staff_users s ON s.id = d.created_by
LEFT JOIN staff_users a ON a.id = d.approved_by
WHERE b.outlet_id = $1 AND b.created_at >= sqlc.arg(from_ts)::timestamptz AND b.created_at < sqlc.arg(to_ts)::timestamptz
GROUP BY d.created_by, s.name, d.approved_by, a.name
ORDER BY amount DESC;

-- name: ReportPrepTimes :many
SELECT oi.menu_item_id, oi.name_snapshot AS name, count(*)::int AS items,
       round(avg(oi.prep_minutes_snapshot))::int AS target_minutes,
       COALESCE(round(avg(extract(epoch FROM oi.ready_at - oi.preparing_at)) FILTER (WHERE oi.preparing_at IS NOT NULL)), 0)::bigint AS avg_cook_seconds,
       COALESCE(round(avg(extract(epoch FROM oi.ready_at - oi.sent_at)) FILTER (WHERE oi.sent_at IS NOT NULL)), 0)::bigint AS avg_ticket_seconds
FROM order_items oi
WHERE oi.outlet_id = $1 AND oi.ready_at IS NOT NULL
  AND oi.ready_at >= sqlc.arg(from_ts)::timestamptz AND oi.ready_at < sqlc.arg(to_ts)::timestamptz
GROUP BY oi.menu_item_id, oi.name_snapshot
ORDER BY avg_ticket_seconds DESC;

-- name: ReportTableTurns :many
SELECT t.id AS table_id, t.number,
       count(ts.id)::int AS sittings,
       COALESCE(round(avg(extract(epoch FROM ts.closed_at - ts.created_at) / 60)), 0)::bigint AS avg_minutes,
       COALESCE(round(avg(ts.party_size), 1), 0)::float8 AS avg_party,
       COALESCE(sum(b.grand_total), 0)::bigint AS revenue
FROM table_sessions ts
JOIN dining_tables t ON t.id = ts.table_id
LEFT JOIN bills b ON b.session_id = ts.id
WHERE ts.outlet_id = $1 AND ts.status = 'closed' AND ts.merged_into IS NULL
  AND ts.closed_at >= sqlc.arg(from_ts)::timestamptz AND ts.closed_at < sqlc.arg(to_ts)::timestamptz
GROUP BY t.id, t.number
ORDER BY lower(substring(t.number from '^[^0-9]*')), substring(t.number from '[0-9]+')::numeric NULLS FIRST, t.number;
