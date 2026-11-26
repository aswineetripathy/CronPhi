-- +goose Up
-- Staff training mode (PRD 11.1 phase 3): practice happens in a separate training outlet that mirrors
-- a live outlet's menu and floor. Everything is outlet-scoped, so practice orders can never reach
-- the live kitchen, floor or bills. A reset archives the old training outlet and makes a new one.
ALTER TABLE outlets
    ADD COLUMN kind        TEXT NOT NULL DEFAULT 'live' CHECK (kind IN ('live', 'training')),
    ADD COLUMN parent_id   UUID REFERENCES outlets(id),
    ADD COLUMN archived_at TIMESTAMPTZ,
    ADD CONSTRAINT outlet_training_has_parent CHECK ((kind = 'training') = (parent_id IS NOT NULL));
CREATE UNIQUE INDEX outlets_one_active_training ON outlets (parent_id) WHERE archived_at IS NULL;

-- +goose Down
DROP INDEX IF EXISTS outlets_one_active_training;
ALTER TABLE outlets DROP CONSTRAINT IF EXISTS outlet_training_has_parent,
    DROP COLUMN IF EXISTS archived_at, DROP COLUMN IF EXISTS parent_id, DROP COLUMN IF EXISTS kind;
