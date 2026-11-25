-- +goose Up
-- Phase 1: who last changed a table's state (W-13 "Table was updated by Ravi just now"),
-- and a hash of each order's cart so an idempotency key reused for a different cart is refused.

ALTER TABLE dining_tables
    ADD COLUMN state_changed_by UUID REFERENCES staff_users(id),
    ADD COLUMN state_changed_at TIMESTAMPTZ;

ALTER TABLE orders
    ADD COLUMN request_hash BYTEA;

-- Lines keep the guest's cart order on tickets and bills (UUID v7 ids are not ordered within a millisecond).
ALTER TABLE order_items
    ADD COLUMN line_no INT NOT NULL DEFAULT 0;

CREATE INDEX session_devices_session ON session_devices (session_id) WHERE removed_at IS NULL;
CREATE INDEX orders_session ON orders (session_id);
CREATE INDEX order_items_order_line ON order_items (order_id, line_no);
CREATE INDEX orders_pending_pin ON orders (expires_at) WHERE status = 'pending_pin';
CREATE INDEX seat_requests_table_pending ON seat_requests (table_id) WHERE status = 'pending';
CREATE INDEX seat_requests_device_pending ON seat_requests (guest_device_id) WHERE status = 'pending';

-- +goose Down
DROP INDEX IF EXISTS order_items_order_line, seat_requests_device_pending, seat_requests_table_pending, orders_pending_pin,
    orders_session, session_devices_session;
ALTER TABLE order_items DROP COLUMN IF EXISTS line_no;
ALTER TABLE orders DROP COLUMN IF EXISTS request_hash;
ALTER TABLE dining_tables DROP COLUMN IF EXISTS state_changed_at, DROP COLUMN IF EXISTS state_changed_by;
