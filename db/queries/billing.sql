-- name: InsertPayment :one
INSERT INTO payments (outlet_id, session_id, method, amount, reference, recorded_by)
VALUES ($1, $2, $3, $4, $5, $6)
RETURNING *;

-- name: ListSessionPayments :many
SELECT * FROM payments WHERE session_id = $1 ORDER BY created_at, id;

-- name: NextBillNo :one
-- Gapless per outlet and financial year (8.1 rule 8): the counter row stays locked until the closing
-- transaction commits, and a rollback undoes the increment.
INSERT INTO bill_counters (outlet_id, financial_year, last_no)
VALUES ($1, $2, 1)
ON CONFLICT (outlet_id, financial_year) DO UPDATE SET last_no = bill_counters.last_no + 1
RETURNING last_no;

-- name: InsertBill :one
INSERT INTO bills (outlet_id, session_id, bill_no, financial_year, snapshot, subtotal, discount_total, tax_total,
                   round_off, grand_total, paid_total)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11)
RETURNING *;

-- name: GetBillBySession :one
SELECT * FROM bills WHERE outlet_id = $1 AND session_id = $2;

-- name: CloseSession :one
UPDATE table_sessions
SET status = 'closed', closed_at = now(), closed_by = $2, close_reason = $3
WHERE id = $1 AND status <> 'closed'
RETURNING *;

-- name: SetSessionStatus :one
UPDATE table_sessions SET status = $2 WHERE id = $1 AND status <> 'closed' RETURNING *;

-- name: PurgeOldSessionAllergies :execrows
-- 10.2: allergy text is health data. Sessions and their rounds lose it 90 days after closing.
UPDATE table_sessions SET allergies = NULL
WHERE status = 'closed' AND closed_at < now() - interval '90 days' AND allergies IS NOT NULL;

-- name: PurgeOldOrderAllergies :execrows
UPDATE orders SET allergies_snapshot = NULL
WHERE allergies_snapshot IS NOT NULL
  AND session_id IN (SELECT id FROM table_sessions WHERE status = 'closed' AND closed_at < now() - interval '90 days');

-- name: PurgeOldBillAllergies :execrows
UPDATE bills SET snapshot = snapshot - 'allergies'
WHERE created_at < now() - interval '90 days' AND snapshot ? 'allergies';
