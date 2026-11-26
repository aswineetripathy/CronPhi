-- +goose Up
-- Phase 5 (P1): merge tables, removable discounts.

-- A session merged into another (W-35) is closed without a bill and points at the one it joined,
-- so its guests' phones can follow.
ALTER TABLE table_sessions
    ADD COLUMN merged_into UUID REFERENCES table_sessions(id);

-- A manager can take a discount off again; money records keep their history instead of deleting.
ALTER TABLE discounts
    ADD COLUMN removed_at TIMESTAMPTZ,
    ADD COLUMN removed_by UUID REFERENCES staff_users(id);

CREATE INDEX service_requests_outlet_open ON service_requests (outlet_id, created_at) WHERE status = 'open';
CREATE INDEX order_items_voided_at ON order_items (outlet_id, voided_at) WHERE status = 'voided';
CREATE INDEX order_items_ready_at ON order_items (outlet_id, ready_at) WHERE ready_at IS NOT NULL;
CREATE INDEX table_sessions_closed ON table_sessions (outlet_id, closed_at) WHERE status = 'closed';

-- +goose Down
DROP INDEX IF EXISTS table_sessions_closed, order_items_ready_at, order_items_voided_at, service_requests_outlet_open;
ALTER TABLE discounts DROP COLUMN IF EXISTS removed_by, DROP COLUMN IF EXISTS removed_at;
ALTER TABLE table_sessions DROP COLUMN IF EXISTS merged_into;
