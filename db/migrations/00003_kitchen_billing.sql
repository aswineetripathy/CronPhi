-- +goose Up
-- Phase 2: kitchen display, item lifecycle, payments, closing and bill numbering.

-- A chef may acknowledge allergies from the KDS device or a staff login with the chef role.
-- allergy_changed_at marks a NEW ALLERGY declared after the round was sent: it needs a fresh
-- acknowledgement before cooking continues (10.5).
ALTER TABLE orders
    ADD COLUMN allergy_ack_by_staff UUID REFERENCES staff_users(id),
    ADD COLUMN allergy_changed_at   TIMESTAMPTZ;

-- Who recalled an item, and why (K-08; reason also in the audit log).
ALTER TABLE order_items
    ADD COLUMN recalled_at   TIMESTAMPTZ,
    ADD COLUMN recall_reason TEXT CHECK (recall_reason IS NULL OR length(recall_reason) <= 200);

CREATE INDEX orders_kitchen_recent ON orders (outlet_id, confirmed_at) WHERE status IN ('confirmed', 'completed');
CREATE INDEX order_items_ready ON order_items (outlet_id) WHERE status = 'ready';
CREATE INDEX bills_outlet_created ON bills (outlet_id, created_at);

-- Bills are immutable once written (8.1 rule 8). The one permitted change is the 90-day purge of
-- the allergy text they keep for incident investigation (10.2): removing that key, nothing else.
-- +goose StatementBegin
CREATE FUNCTION bills_immutable() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    IF TG_OP = 'DELETE' THEN
        RAISE EXCEPTION 'bills are immutable (DELETE not allowed)' USING ERRCODE = 'insufficient_privilege';
    END IF;
    IF NEW.snapshot = (OLD.snapshot - 'allergies')
       AND OLD.snapshot ? 'allergies'
       AND (NEW.id, NEW.outlet_id, NEW.session_id, NEW.bill_no, NEW.financial_year, NEW.subtotal, NEW.discount_total,
            NEW.tax_total, NEW.round_off, NEW.grand_total, NEW.paid_total, NEW.created_at)
         = (OLD.id, OLD.outlet_id, OLD.session_id, OLD.bill_no, OLD.financial_year, OLD.subtotal, OLD.discount_total,
            OLD.tax_total, OLD.round_off, OLD.grand_total, OLD.paid_total, OLD.created_at) THEN
        RETURN NEW;
    END IF;
    RAISE EXCEPTION 'bills are immutable (only the allergy purge may change one)' USING ERRCODE = 'insufficient_privilege';
END
$$;
-- +goose StatementEnd
CREATE TRIGGER bills_no_change BEFORE UPDATE OR DELETE ON bills FOR EACH ROW EXECUTE FUNCTION bills_immutable();
REVOKE DELETE, TRUNCATE ON bills FROM PUBLIC;

-- Payments and bill counters are append/increment-only records of money.
-- +goose StatementBegin
CREATE FUNCTION payments_append_only() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    RAISE EXCEPTION 'payments are append-only (% not allowed)', TG_OP USING ERRCODE = 'insufficient_privilege';
END
$$;
-- +goose StatementEnd
CREATE TRIGGER payments_no_change BEFORE UPDATE OR DELETE ON payments FOR EACH ROW EXECUTE FUNCTION payments_append_only();

-- +goose Down
DROP TRIGGER IF EXISTS payments_no_change ON payments;
DROP FUNCTION IF EXISTS payments_append_only();
DROP TRIGGER IF EXISTS bills_no_change ON bills;
DROP FUNCTION IF EXISTS bills_immutable();
DROP INDEX IF EXISTS bills_outlet_created, order_items_ready, orders_kitchen_recent;
ALTER TABLE order_items DROP COLUMN IF EXISTS recall_reason, DROP COLUMN IF EXISTS recalled_at;
ALTER TABLE orders DROP COLUMN IF EXISTS allergy_changed_at, DROP COLUMN IF EXISTS allergy_ack_by_staff;
