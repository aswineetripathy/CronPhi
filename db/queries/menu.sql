-- ------------------------------------------------------------ tax classes

-- name: ListTaxClasses :many
SELECT * FROM tax_classes WHERE outlet_id = $1 AND archived_at IS NULL ORDER BY name;

-- name: GetTaxClass :one
SELECT * FROM tax_classes WHERE outlet_id = $1 AND id = $2 AND archived_at IS NULL;

-- name: CreateTaxClass :one
INSERT INTO tax_classes (outlet_id, name, rate_bp) VALUES ($1, $2, $3) RETURNING *;

-- name: UpdateTaxClass :one
UPDATE tax_classes SET name = $3, rate_bp = $4
WHERE outlet_id = $1 AND id = $2 AND archived_at IS NULL
RETURNING *;

-- name: ArchiveTaxClass :one
UPDATE tax_classes SET archived_at = now()
WHERE outlet_id = $1 AND id = $2 AND archived_at IS NULL
RETURNING *;

-- name: CountItemsUsingTaxClass :one
SELECT count(*) FROM menu_items WHERE tax_class_id = $1 AND archived_at IS NULL;

-- ------------------------------------------------------------ categories

-- name: ListCategories :many
SELECT * FROM menu_categories WHERE outlet_id = $1 AND archived_at IS NULL ORDER BY sort, name, id;

-- name: GetCategory :one
SELECT * FROM menu_categories WHERE outlet_id = $1 AND id = $2 AND archived_at IS NULL;

-- name: CreateCategory :one
INSERT INTO menu_categories (outlet_id, name, sort, available_from, available_to)
VALUES ($1, $2, $3, $4, $5)
RETURNING *;

-- name: UpdateCategory :one
UPDATE menu_categories SET name = $3, sort = $4, available_from = $5, available_to = $6
WHERE outlet_id = $1 AND id = $2 AND archived_at IS NULL
RETURNING *;

-- name: ArchiveCategory :one
UPDATE menu_categories SET archived_at = now()
WHERE outlet_id = $1 AND id = $2 AND archived_at IS NULL
RETURNING *;

-- name: CountItemsInCategory :one
SELECT count(*) FROM menu_items WHERE category_id = $1 AND archived_at IS NULL;

-- ------------------------------------------------------------ items

-- name: ListItems :many
SELECT * FROM menu_items WHERE outlet_id = $1 AND archived_at IS NULL ORDER BY sort, name, id;

-- name: GetItem :one
SELECT * FROM menu_items WHERE outlet_id = $1 AND id = $2 AND archived_at IS NULL;

-- name: GetItemForUpdate :one
SELECT * FROM menu_items WHERE outlet_id = $1 AND id = $2 AND archived_at IS NULL FOR UPDATE;

-- name: CreateItem :one
INSERT INTO menu_items (outlet_id, category_id, name, description, price, tax_class_id, diet,
                        spice_level, prep_minutes, image_url, available, sort)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12)
RETURNING *;

-- name: UpdateItem :one
-- price_version moves whenever anything that changes what the guest pays or can order moves,
-- so carts quoted against an older version are re-quoted (C-35).
UPDATE menu_items
SET category_id = $3, name = $4, description = $5, price = $6, tax_class_id = $7, diet = $8,
    spice_level = $9, prep_minutes = $10, image_url = $11, available = $12, sort = $13,
    price_version = price_version + CASE WHEN price <> $6 OR available <> $12 THEN 1 ELSE 0 END
WHERE outlet_id = $1 AND id = $2 AND archived_at IS NULL
RETURNING *;

-- name: SetItemAvailability :one
UPDATE menu_items
SET available = $3,
    price_version = price_version + CASE WHEN available <> $3 THEN 1 ELSE 0 END
WHERE outlet_id = $1 AND id = $2 AND archived_at IS NULL
RETURNING *;

-- name: BumpItemPriceVersion :exec
UPDATE menu_items SET price_version = price_version + 1 WHERE outlet_id = $1 AND id = $2;

-- name: ArchiveItem :one
UPDATE menu_items SET archived_at = now()
WHERE outlet_id = $1 AND id = $2 AND archived_at IS NULL
RETURNING *;

-- ------------------------------------------------------------ modifier groups

-- name: ListModifierGroups :many
SELECT * FROM modifier_groups WHERE outlet_id = $1 AND archived_at IS NULL ORDER BY sort, name, id;

-- name: ListModifierGroupsForItem :many
SELECT * FROM modifier_groups WHERE outlet_id = $1 AND item_id = $2 AND archived_at IS NULL ORDER BY sort, name, id;

-- name: GetModifierGroup :one
SELECT * FROM modifier_groups WHERE outlet_id = $1 AND id = $2 AND archived_at IS NULL;

-- name: CreateModifierGroup :one
INSERT INTO modifier_groups (outlet_id, item_id, name, min_select, max_select, sort)
VALUES ($1, $2, $3, $4, $5, $6)
RETURNING *;

-- name: UpdateModifierGroup :one
UPDATE modifier_groups SET name = $3, min_select = $4, max_select = $5, sort = $6
WHERE outlet_id = $1 AND id = $2 AND archived_at IS NULL
RETURNING *;

-- name: ArchiveModifierGroup :one
UPDATE modifier_groups SET archived_at = now()
WHERE outlet_id = $1 AND id = $2 AND archived_at IS NULL
RETURNING *;

-- ------------------------------------------------------------ modifiers

-- name: ListModifiers :many
SELECT * FROM modifiers WHERE outlet_id = $1 AND archived_at IS NULL ORDER BY sort, name, id;

-- name: ListModifiersForGroup :many
SELECT * FROM modifiers WHERE outlet_id = $1 AND group_id = $2 AND archived_at IS NULL ORDER BY sort, name, id;

-- name: GetModifier :one
SELECT * FROM modifiers WHERE outlet_id = $1 AND id = $2 AND archived_at IS NULL;

-- name: CreateModifier :one
INSERT INTO modifiers (outlet_id, group_id, name, price_delta, available, sort)
VALUES ($1, $2, $3, $4, $5, $6)
RETURNING *;

-- name: UpdateModifier :one
UPDATE modifiers SET name = $3, price_delta = $4, available = $5, sort = $6
WHERE outlet_id = $1 AND id = $2 AND archived_at IS NULL
RETURNING *;

-- name: ArchiveModifier :one
UPDATE modifiers SET archived_at = now()
WHERE outlet_id = $1 AND id = $2 AND archived_at IS NULL
RETURNING *;
