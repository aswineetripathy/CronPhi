-- +goose Up
-- Full v1 schema (PRD section 9.3). Conventions:
--   * every table has id UUID (v7, time-ordered), outlet_id, created_at, updated_at (timestamptz, UTC)
--   * money is BIGINT minor units (paise); rates are basis points
--   * enumerations are TEXT + CHECK so they can evolve without enum migrations

-- +goose StatementBegin
CREATE FUNCTION uuid_generate_v7() RETURNS uuid
LANGUAGE plpgsql VOLATILE AS $$
BEGIN
    -- 48-bit unix ms timestamp overlaid onto a random v4 UUID, version bits switched 4 -> 7.
    RETURN encode(
        set_bit(
            set_bit(
                overlay(uuid_send(gen_random_uuid())
                        PLACING substring(int8send(floor(extract(epoch FROM clock_timestamp()) * 1000)::bigint) FROM 3)
                        FROM 1 FOR 6),
                52, 1),
            53, 1),
        'hex')::uuid;
END
$$;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE FUNCTION set_updated_at() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    NEW.updated_at = now();
    RETURN NEW;
END
$$;
-- +goose StatementEnd

-- ---------------------------------------------------------------- outlets & staff

CREATE TABLE outlets (
    id         UUID PRIMARY KEY DEFAULT uuid_generate_v7(),
    name       TEXT NOT NULL CHECK (length(name) BETWEEN 1 AND 120),
    gstin      TEXT NOT NULL DEFAULT '',
    currency   TEXT NOT NULL DEFAULT 'INR' CHECK (currency ~ '^[A-Z]{3}$'),
    timezone   TEXT NOT NULL DEFAULT 'Asia/Kolkata',
    domain     TEXT UNIQUE,
    settings   JSONB NOT NULL DEFAULT '{}'::jsonb,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE staff_users (
    id                    UUID PRIMARY KEY DEFAULT uuid_generate_v7(),
    outlet_id             UUID NOT NULL REFERENCES outlets(id),
    name                  TEXT NOT NULL CHECK (length(name) BETWEEN 1 AND 120),
    phone                 TEXT,
    email                 TEXT,
    password_hash         TEXT,
    pin_hash              TEXT,
    roles                 TEXT[] NOT NULL,
    active                BOOLEAN NOT NULL DEFAULT true,
    totp_secret_encrypted BYTEA,
    totp_last_step        BIGINT NOT NULL DEFAULT 0,
    failed_login_count    INT NOT NULL DEFAULT 0,
    locked_until          TIMESTAMPTZ,
    last_login_at         TIMESTAMPTZ,
    created_at            TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at            TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT staff_roles_valid CHECK (cardinality(roles) > 0 AND roles <@ ARRAY['waiter','chef','manager','admin']::text[]),
    CONSTRAINT staff_has_identifier CHECK (phone IS NOT NULL OR email IS NOT NULL),
    CONSTRAINT staff_email_lower CHECK (email IS NULL OR email = lower(email))
);
CREATE UNIQUE INDEX staff_users_outlet_email ON staff_users (outlet_id, email) WHERE email IS NOT NULL;
CREATE UNIQUE INDEX staff_users_outlet_phone ON staff_users (outlet_id, phone) WHERE phone IS NOT NULL;

CREATE TABLE devices (
    id           UUID PRIMARY KEY DEFAULT uuid_generate_v7(),
    outlet_id    UUID NOT NULL REFERENCES outlets(id),
    kind         TEXT NOT NULL CHECK (kind IN ('waiter','kds','admin')),
    name         TEXT NOT NULL CHECK (length(name) BETWEEN 1 AND 120),
    token_hash   BYTEA NOT NULL UNIQUE,
    created_by   UUID REFERENCES staff_users(id),
    last_seen_at TIMESTAMPTZ,
    revoked_at   TIMESTAMPTZ,
    created_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at   TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX devices_outlet ON devices (outlet_id);

-- Refresh tokens rotate on every use; reuse of a rotated token revokes the whole family.
CREATE TABLE staff_refresh_tokens (
    id         UUID PRIMARY KEY DEFAULT uuid_generate_v7(),
    outlet_id  UUID NOT NULL REFERENCES outlets(id),
    staff_id   UUID NOT NULL REFERENCES staff_users(id),
    family_id  UUID NOT NULL,
    token_hash BYTEA NOT NULL UNIQUE,
    device_id  UUID REFERENCES devices(id),
    mfa        BOOLEAN NOT NULL DEFAULT false,
    expires_at TIMESTAMPTZ NOT NULL,
    used_at    TIMESTAMPTZ,
    revoked_at TIMESTAMPTZ,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX staff_refresh_tokens_family ON staff_refresh_tokens (family_id);
CREATE INDEX staff_refresh_tokens_staff ON staff_refresh_tokens (staff_id);

-- ---------------------------------------------------------------- floor

CREATE TABLE areas (
    id         UUID PRIMARY KEY DEFAULT uuid_generate_v7(),
    outlet_id  UUID NOT NULL REFERENCES outlets(id),
    name        TEXT NOT NULL CHECK (length(name) BETWEEN 1 AND 60),
    sort        INT NOT NULL DEFAULT 0,
    archived_at TIMESTAMPTZ,
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at  TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE UNIQUE INDEX areas_outlet_name ON areas (outlet_id, name) WHERE archived_at IS NULL;

CREATE TABLE dining_tables (
    id          UUID PRIMARY KEY DEFAULT uuid_generate_v7(),
    outlet_id   UUID NOT NULL REFERENCES outlets(id),
    number      TEXT NOT NULL CHECK (length(number) BETWEEN 1 AND 16),
    area_id     UUID NOT NULL REFERENCES areas(id),
    capacity    INT NOT NULL CHECK (capacity BETWEEN 1 AND 50),
    qr_code     TEXT NOT NULL UNIQUE CHECK (qr_code ~ '^[A-Za-z0-9]{8}$'),
    state       TEXT NOT NULL DEFAULT 'empty' CHECK (state IN ('empty','reserved','booked')),
    version     INT NOT NULL DEFAULT 1,
    reservation JSONB,
    archived_at TIMESTAMPTZ,
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at  TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE UNIQUE INDEX dining_tables_outlet_number ON dining_tables (outlet_id, number) WHERE archived_at IS NULL;
CREATE INDEX dining_tables_area ON dining_tables (area_id);

CREATE TABLE guest_devices (
    id           UUID PRIMARY KEY DEFAULT uuid_generate_v7(),
    outlet_id    UUID NOT NULL REFERENCES outlets(id),
    token_hash   BYTEA NOT NULL UNIQUE,
    user_agent   TEXT NOT NULL DEFAULT '',
    last_seen_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    created_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at   TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE table_sessions (
    id              UUID PRIMARY KEY DEFAULT uuid_generate_v7(),
    outlet_id       UUID NOT NULL REFERENCES outlets(id),
    table_id        UUID NOT NULL REFERENCES dining_tables(id),
    party_size      INT NOT NULL CHECK (party_size BETWEEN 1 AND 20),
    status          TEXT NOT NULL DEFAULT 'active' CHECK (status IN ('active','bill_requested','closed')),
    pin_encrypted   BYTEA NOT NULL,
    -- HMAC of the PIN: lets a unique index enforce "PIN unique among active sessions" without storing it in clear.
    pin_lookup      BYTEA NOT NULL,
    pin_version     INT NOT NULL DEFAULT 1,
    failed_pin_total INT NOT NULL DEFAULT 0,
    opened_by       UUID REFERENCES staff_users(id),
    closed_by       UUID REFERENCES staff_users(id),
    closed_at       TIMESTAMPTZ,
    close_reason    TEXT,
    allergies       JSONB,
    created_at      TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at      TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT session_closed_consistent CHECK ((status = 'closed') = (closed_at IS NOT NULL))
);
CREATE UNIQUE INDEX table_sessions_one_open_per_table ON table_sessions (table_id) WHERE status <> 'closed';
CREATE UNIQUE INDEX table_sessions_unique_open_pin ON table_sessions (outlet_id, pin_lookup) WHERE status <> 'closed';

CREATE TABLE seat_requests (
    id                UUID PRIMARY KEY DEFAULT uuid_generate_v7(),
    outlet_id         UUID NOT NULL REFERENCES outlets(id),
    table_id          UUID NOT NULL REFERENCES dining_tables(id),
    guest_device_id   UUID NOT NULL REFERENCES guest_devices(id),
    party_size        INT NOT NULL CHECK (party_size BETWEEN 1 AND 20),
    guest_name        TEXT CHECK (guest_name IS NULL OR length(guest_name) <= 60),
    status            TEXT NOT NULL DEFAULT 'pending' CHECK (status IN ('pending','confirmed','rejected','moved','expired')),
    resolved_by       UUID REFERENCES staff_users(id),
    resolved_at       TIMESTAMPTZ,
    reason            TEXT,
    moved_to_table_id UUID REFERENCES dining_tables(id),
    session_id        UUID REFERENCES table_sessions(id),
    expires_at        TIMESTAMPTZ NOT NULL,
    created_at        TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at        TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX seat_requests_pending ON seat_requests (outlet_id, expires_at) WHERE status = 'pending';

CREATE TABLE session_devices (
    id               UUID PRIMARY KEY DEFAULT uuid_generate_v7(),
    outlet_id        UUID NOT NULL REFERENCES outlets(id),
    session_id       UUID NOT NULL REFERENCES table_sessions(id),
    guest_device_id  UUID NOT NULL REFERENCES guest_devices(id),
    verified_at      TIMESTAMPTZ,
    failed_pin_count INT NOT NULL DEFAULT 0,
    locked_until     TIMESTAMPTZ,
    removed_at       TIMESTAMPTZ,
    created_at       TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at       TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (session_id, guest_device_id)
);
CREATE INDEX session_devices_device ON session_devices (guest_device_id);

-- ---------------------------------------------------------------- menu

CREATE TABLE tax_classes (
    id          UUID PRIMARY KEY DEFAULT uuid_generate_v7(),
    outlet_id   UUID NOT NULL REFERENCES outlets(id),
    name        TEXT NOT NULL CHECK (length(name) BETWEEN 1 AND 60),
    rate_bp     INT NOT NULL CHECK (rate_bp BETWEEN 0 AND 10000),
    archived_at TIMESTAMPTZ,
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at  TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE UNIQUE INDEX tax_classes_outlet_name ON tax_classes (outlet_id, name) WHERE archived_at IS NULL;

CREATE TABLE menu_categories (
    id             UUID PRIMARY KEY DEFAULT uuid_generate_v7(),
    outlet_id      UUID NOT NULL REFERENCES outlets(id),
    name           TEXT NOT NULL CHECK (length(name) BETWEEN 1 AND 80),
    sort           INT NOT NULL DEFAULT 0,
    available_from TIME,
    available_to   TIME,
    archived_at    TIMESTAMPTZ,
    created_at     TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at     TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT category_window_complete CHECK ((available_from IS NULL) = (available_to IS NULL)),
    CONSTRAINT category_window_nonempty CHECK (available_from IS NULL OR available_from <> available_to)
);
CREATE UNIQUE INDEX menu_categories_outlet_name ON menu_categories (outlet_id, name) WHERE archived_at IS NULL;

CREATE TABLE menu_items (
    id            UUID PRIMARY KEY DEFAULT uuid_generate_v7(),
    outlet_id     UUID NOT NULL REFERENCES outlets(id),
    category_id   UUID NOT NULL REFERENCES menu_categories(id),
    name          TEXT NOT NULL CHECK (length(name) BETWEEN 1 AND 120),
    description   TEXT NOT NULL DEFAULT '' CHECK (length(description) <= 1000),
    price         BIGINT NOT NULL CHECK (price >= 0),
    tax_class_id  UUID NOT NULL REFERENCES tax_classes(id),
    diet          TEXT NOT NULL CHECK (diet IN ('veg','non_veg','vegan','egg')),
    spice_level   SMALLINT NOT NULL DEFAULT 0 CHECK (spice_level BETWEEN 0 AND 5),
    prep_minutes  INT NOT NULL DEFAULT 15 CHECK (prep_minutes BETWEEN 1 AND 240),
    image_url     TEXT NOT NULL DEFAULT '',
    available     BOOLEAN NOT NULL DEFAULT true,
    price_version INT NOT NULL DEFAULT 1,
    sort          INT NOT NULL DEFAULT 0,
    archived_at   TIMESTAMPTZ,
    created_at    TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at    TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX menu_items_category ON menu_items (category_id);
CREATE INDEX menu_items_outlet ON menu_items (outlet_id) WHERE archived_at IS NULL;

CREATE TABLE modifier_groups (
    id          UUID PRIMARY KEY DEFAULT uuid_generate_v7(),
    outlet_id   UUID NOT NULL REFERENCES outlets(id),
    item_id     UUID NOT NULL REFERENCES menu_items(id),
    name        TEXT NOT NULL CHECK (length(name) BETWEEN 1 AND 80),
    min_select  INT NOT NULL DEFAULT 0,
    max_select  INT NOT NULL DEFAULT 1,
    sort        INT NOT NULL DEFAULT 0,
    archived_at TIMESTAMPTZ,
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT modifier_group_bounds CHECK (min_select >= 0 AND max_select >= 1 AND min_select <= max_select AND max_select <= 50)
);
CREATE INDEX modifier_groups_item ON modifier_groups (item_id);

CREATE TABLE modifiers (
    id          UUID PRIMARY KEY DEFAULT uuid_generate_v7(),
    outlet_id   UUID NOT NULL REFERENCES outlets(id),
    group_id    UUID NOT NULL REFERENCES modifier_groups(id),
    name        TEXT NOT NULL CHECK (length(name) BETWEEN 1 AND 80),
    price_delta BIGINT NOT NULL DEFAULT 0,
    available   BOOLEAN NOT NULL DEFAULT true,
    sort        INT NOT NULL DEFAULT 0,
    archived_at TIMESTAMPTZ,
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at  TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX modifiers_group ON modifiers (group_id);

-- ---------------------------------------------------------------- ordering

CREATE TABLE orders (
    id                 UUID PRIMARY KEY DEFAULT uuid_generate_v7(),
    outlet_id          UUID NOT NULL REFERENCES outlets(id),
    session_id         UUID NOT NULL REFERENCES table_sessions(id),
    round_no           INT,
    source             TEXT NOT NULL CHECK (source IN ('guest','waiter')),
    placed_by_device   UUID REFERENCES guest_devices(id),
    placed_by_staff    UUID REFERENCES staff_users(id),
    status             TEXT NOT NULL CHECK (status IN ('pending_pin','confirmed','expired','completed')),
    idempotency_key    TEXT NOT NULL CHECK (length(idempotency_key) BETWEEN 1 AND 128),
    confirmed_at       TIMESTAMPTZ,
    expires_at         TIMESTAMPTZ,
    allergies_snapshot JSONB,
    allergy_ack_by     UUID REFERENCES devices(id),
    allergy_ack_at     TIMESTAMPTZ,
    created_at         TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at         TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT order_placer CHECK (
        (source = 'guest'  AND placed_by_device IS NOT NULL AND placed_by_staff IS NULL) OR
        (source = 'waiter' AND placed_by_staff  IS NOT NULL AND placed_by_device IS NULL)),
    CONSTRAINT order_round_when_confirmed CHECK ((status IN ('confirmed','completed')) = (round_no IS NOT NULL AND confirmed_at IS NOT NULL)),
    UNIQUE (session_id, round_no)
);
CREATE UNIQUE INDEX orders_device_idempotency ON orders (placed_by_device, idempotency_key) WHERE placed_by_device IS NOT NULL;
CREATE UNIQUE INDEX orders_staff_idempotency ON orders (placed_by_staff, idempotency_key) WHERE placed_by_staff IS NOT NULL;
CREATE INDEX orders_open_kitchen ON orders (outlet_id, confirmed_at) WHERE status = 'confirmed';

CREATE TABLE order_items (
    id                    UUID PRIMARY KEY DEFAULT uuid_generate_v7(),
    outlet_id             UUID NOT NULL REFERENCES outlets(id),
    order_id              UUID NOT NULL REFERENCES orders(id),
    menu_item_id          UUID NOT NULL REFERENCES menu_items(id),
    name_snapshot         TEXT NOT NULL,
    unit_price            BIGINT NOT NULL CHECK (unit_price >= 0),
    qty                   INT NOT NULL CHECK (qty BETWEEN 1 AND 99),
    tax_class_id          UUID NOT NULL REFERENCES tax_classes(id),
    tax_rate_bp           INT NOT NULL CHECK (tax_rate_bp BETWEEN 0 AND 10000),
    prep_minutes_snapshot INT NOT NULL,
    note                  TEXT NOT NULL DEFAULT '' CHECK (length(note) <= 200),
    status                TEXT NOT NULL DEFAULT 'pending' CHECK (status IN ('pending','sent','preparing','ready','served','voided')),
    void_reason           TEXT,
    voided_by             UUID REFERENCES staff_users(id),
    void_approved_by      UUID REFERENCES staff_users(id),
    sent_at               TIMESTAMPTZ,
    preparing_at          TIMESTAMPTZ,
    ready_at              TIMESTAMPTZ,
    served_at             TIMESTAMPTZ,
    voided_at             TIMESTAMPTZ,
    created_at            TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at            TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT void_has_reason CHECK (status <> 'voided' OR (void_reason IS NOT NULL AND voided_at IS NOT NULL))
);
CREATE INDEX order_items_order ON order_items (order_id);

CREATE TABLE order_item_modifiers (
    id            UUID PRIMARY KEY DEFAULT uuid_generate_v7(),
    outlet_id     UUID NOT NULL REFERENCES outlets(id),
    order_item_id UUID NOT NULL REFERENCES order_items(id),
    modifier_id   UUID NOT NULL REFERENCES modifiers(id),
    name_snapshot TEXT NOT NULL,
    price_delta   BIGINT NOT NULL,
    created_at    TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at    TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX order_item_modifiers_item ON order_item_modifiers (order_item_id);

CREATE TABLE service_requests (
    id          UUID PRIMARY KEY DEFAULT uuid_generate_v7(),
    outlet_id   UUID NOT NULL REFERENCES outlets(id),
    session_id  UUID NOT NULL REFERENCES table_sessions(id),
    kind        TEXT NOT NULL CHECK (kind IN ('call_waiter','bill')),
    status      TEXT NOT NULL DEFAULT 'open' CHECK (status IN ('open','resolved')),
    resolved_by UUID REFERENCES staff_users(id),
    resolved_at TIMESTAMPTZ,
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at  TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX service_requests_open ON service_requests (session_id) WHERE status = 'open';

-- ---------------------------------------------------------------- billing

CREATE TABLE discounts (
    id          UUID PRIMARY KEY DEFAULT uuid_generate_v7(),
    outlet_id   UUID NOT NULL REFERENCES outlets(id),
    session_id  UUID NOT NULL REFERENCES table_sessions(id),
    kind        TEXT NOT NULL CHECK (kind IN ('amount','percent')),
    -- amount: minor units; percent: basis points
    value       BIGINT NOT NULL CHECK (value > 0),
    reason      TEXT NOT NULL CHECK (length(reason) BETWEEN 1 AND 200),
    created_by  UUID NOT NULL REFERENCES staff_users(id),
    approved_by UUID NOT NULL REFERENCES staff_users(id),
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT percent_max CHECK (kind <> 'percent' OR value <= 10000)
);
CREATE INDEX discounts_session ON discounts (session_id);

CREATE TABLE payments (
    id          UUID PRIMARY KEY DEFAULT uuid_generate_v7(),
    outlet_id   UUID NOT NULL REFERENCES outlets(id),
    session_id  UUID NOT NULL REFERENCES table_sessions(id),
    method      TEXT NOT NULL CHECK (method IN ('cash','card','upi','other')),
    amount      BIGINT NOT NULL CHECK (amount > 0),
    reference   TEXT NOT NULL DEFAULT '' CHECK (length(reference) <= 120),
    recorded_by UUID NOT NULL REFERENCES staff_users(id),
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at  TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX payments_session ON payments (session_id);

-- Gapless bill numbering: the counter row is locked and incremented in the closing transaction.
CREATE TABLE bill_counters (
    id             UUID PRIMARY KEY DEFAULT uuid_generate_v7(),
    outlet_id      UUID NOT NULL REFERENCES outlets(id),
    financial_year TEXT NOT NULL CHECK (financial_year ~ '^[0-9]{4}-[0-9]{2}$'),
    last_no        BIGINT NOT NULL DEFAULT 0,
    created_at     TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at     TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (outlet_id, financial_year)
);

CREATE TABLE bills (
    id             UUID PRIMARY KEY DEFAULT uuid_generate_v7(),
    outlet_id      UUID NOT NULL REFERENCES outlets(id),
    session_id     UUID NOT NULL UNIQUE REFERENCES table_sessions(id),
    bill_no        BIGINT NOT NULL CHECK (bill_no > 0),
    financial_year TEXT NOT NULL CHECK (financial_year ~ '^[0-9]{4}-[0-9]{2}$'),
    snapshot       JSONB NOT NULL,
    subtotal       BIGINT NOT NULL,
    discount_total BIGINT NOT NULL,
    tax_total      BIGINT NOT NULL,
    round_off      BIGINT NOT NULL,
    grand_total    BIGINT NOT NULL,
    paid_total     BIGINT NOT NULL,
    created_at     TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at     TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (outlet_id, financial_year, bill_no)
);

-- ---------------------------------------------------------------- events, audit, idempotency

CREATE TABLE outbox_events (
    seq          BIGSERIAL PRIMARY KEY,
    id           UUID NOT NULL DEFAULT uuid_generate_v7() UNIQUE,
    outlet_id    UUID NOT NULL REFERENCES outlets(id),
    topic        TEXT NOT NULL,
    type         TEXT NOT NULL,
    payload      JSONB NOT NULL,
    published_at TIMESTAMPTZ,
    created_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at   TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX outbox_events_created ON outbox_events (created_at);
CREATE INDEX outbox_events_unpublished ON outbox_events (seq) WHERE published_at IS NULL;

-- +goose StatementBegin
CREATE FUNCTION outbox_notify() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    -- Delivered at commit, so listeners never see uncommitted events.
    PERFORM pg_notify('outbox_events', NEW.seq::text);
    RETURN NEW;
END
$$;
-- +goose StatementEnd
CREATE TRIGGER outbox_events_notify AFTER INSERT ON outbox_events FOR EACH ROW EXECUTE FUNCTION outbox_notify();

CREATE TABLE audit_log (
    id         UUID PRIMARY KEY DEFAULT uuid_generate_v7(),
    outlet_id  UUID NOT NULL REFERENCES outlets(id),
    actor_type TEXT NOT NULL CHECK (actor_type IN ('staff','device','guest','system')),
    actor_id   UUID,
    device_id  UUID,
    action     TEXT NOT NULL,
    entity     TEXT NOT NULL,
    entity_id  UUID,
    before     JSONB,
    after      JSONB,
    ip         INET,
    request_id TEXT NOT NULL DEFAULT '',
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX audit_log_outlet_created ON audit_log (outlet_id, created_at);
CREATE INDEX audit_log_entity ON audit_log (entity, entity_id);
CREATE INDEX audit_log_actor ON audit_log (actor_id);

-- +goose StatementBegin
CREATE FUNCTION audit_log_append_only() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    RAISE EXCEPTION 'audit_log is append-only (% not allowed)', TG_OP USING ERRCODE = 'insufficient_privilege';
END
$$;
-- +goose StatementEnd
CREATE TRIGGER audit_log_no_update BEFORE UPDATE OR DELETE ON audit_log FOR EACH ROW EXECUTE FUNCTION audit_log_append_only();
CREATE TRIGGER audit_log_no_truncate BEFORE TRUNCATE ON audit_log FOR EACH STATEMENT EXECUTE FUNCTION audit_log_append_only();
REVOKE UPDATE, DELETE, TRUNCATE ON audit_log FROM PUBLIC;

CREATE TABLE idempotency_keys (
    id            UUID PRIMARY KEY DEFAULT uuid_generate_v7(),
    outlet_id     UUID NOT NULL REFERENCES outlets(id),
    scope         TEXT NOT NULL,
    key           TEXT NOT NULL CHECK (length(key) BETWEEN 1 AND 128),
    request_hash  BYTEA NOT NULL,
    status_code   INT,
    response_body BYTEA,
    created_at    TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at    TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (scope, key)
);
CREATE INDEX idempotency_keys_created ON idempotency_keys (created_at);

-- updated_at maintenance on every table that is ever updated
-- +goose StatementBegin
DO $$
DECLARE t text;
BEGIN
    FOREACH t IN ARRAY ARRAY[
        'outlets','staff_users','devices','staff_refresh_tokens','areas','dining_tables','guest_devices',
        'table_sessions','seat_requests','session_devices','tax_classes','menu_categories','menu_items',
        'modifier_groups','modifiers','orders','order_items','order_item_modifiers','service_requests',
        'discounts','payments','bill_counters','bills','outbox_events','idempotency_keys']
    LOOP
        EXECUTE format('CREATE TRIGGER %I_updated_at BEFORE UPDATE ON %I FOR EACH ROW EXECUTE FUNCTION set_updated_at()', t, t);
    END LOOP;
END
$$;
-- +goose StatementEnd

-- +goose Down
DROP TABLE IF EXISTS idempotency_keys, audit_log, outbox_events, bills, bill_counters, payments, discounts,
    service_requests, order_item_modifiers, order_items, orders, modifiers, modifier_groups, menu_items,
    menu_categories, tax_classes, session_devices, seat_requests, table_sessions, guest_devices,
    dining_tables, areas, staff_refresh_tokens, devices, staff_users, outlets CASCADE;
DROP FUNCTION IF EXISTS audit_log_append_only(), outbox_notify(), set_updated_at(), uuid_generate_v7();
