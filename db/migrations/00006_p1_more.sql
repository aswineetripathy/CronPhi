-- +goose Up
-- Remaining P1: round approval after Request bill (B-04), dietary tags (C-24), table assignment
-- (W-36), audit log viewer filters (A-08).

-- B-04: a guest round placed after Request bill waits for the waiter (pending_approval), who
-- approves it (→ confirmed, with a round number) or rejects it (→ rejected, with a reason).
ALTER TABLE orders DROP CONSTRAINT orders_status_check;
ALTER TABLE orders ADD CONSTRAINT orders_status_check
    CHECK (status IN ('pending_pin','pending_approval','confirmed','rejected','expired','completed'));
ALTER TABLE orders
    ADD COLUMN decided_by    UUID REFERENCES staff_users(id),
    ADD COLUMN decided_at    TIMESTAMPTZ,
    ADD COLUMN reject_reason TEXT CHECK (reject_reason IS NULL OR length(reject_reason) <= 200);
CREATE INDEX orders_pending_approval ON orders (outlet_id, created_at) WHERE status = 'pending_approval';

-- C-24: the dietary preference tags a guest applied to the round or a line, copied as text so a
-- later change to the outlet's tag list never rewrites what the kitchen was asked.
ALTER TABLE orders      ADD COLUMN tags TEXT[] NOT NULL DEFAULT '{}';
ALTER TABLE order_items ADD COLUMN tags TEXT[] NOT NULL DEFAULT '{}';

-- W-36: one waiter per table; a waiter may have many. Kept until changed (a new shift reassigns).
CREATE TABLE table_assignments (
    table_id    UUID PRIMARY KEY REFERENCES dining_tables(id),
    outlet_id   UUID NOT NULL REFERENCES outlets(id),
    staff_id    UUID NOT NULL REFERENCES staff_users(id),
    assigned_by UUID REFERENCES staff_users(id),
    assigned_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX table_assignments_staff ON table_assignments (outlet_id, staff_id);

-- A-08: filter by staff and by action within a date range.
CREATE INDEX audit_log_outlet_actor ON audit_log (outlet_id, actor_id, created_at);
CREATE INDEX audit_log_outlet_action ON audit_log (outlet_id, action, created_at);

-- +goose Down
DROP INDEX IF EXISTS audit_log_outlet_action, audit_log_outlet_actor;
DROP TABLE IF EXISTS table_assignments;
ALTER TABLE order_items DROP COLUMN IF EXISTS tags;
ALTER TABLE orders DROP COLUMN IF EXISTS tags;
DROP INDEX IF EXISTS orders_pending_approval;
UPDATE orders SET status = 'expired' WHERE status IN ('pending_approval','rejected');
ALTER TABLE orders DROP COLUMN IF EXISTS reject_reason, DROP COLUMN IF EXISTS decided_at, DROP COLUMN IF EXISTS decided_by;
ALTER TABLE orders DROP CONSTRAINT orders_status_check;
ALTER TABLE orders ADD CONSTRAINT orders_status_check CHECK (status IN ('pending_pin','confirmed','expired','completed'));
