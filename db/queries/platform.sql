-- ------------------------------------------------------------ outbox

-- name: LockOutbox :exec
-- Serialises outbox writers until commit so seq order == commit order; a tailer reading
-- "seq > last" therefore never skips an event that commits later with a lower seq.
SELECT pg_advisory_xact_lock(7243100001);

-- name: InsertOutboxEvent :one
INSERT INTO outbox_events (outlet_id, topic, type, payload)
VALUES ($1, $2, $3, $4)
RETURNING seq, created_at;

-- name: ListOutboxAfter :many
SELECT * FROM outbox_events WHERE seq > $1 ORDER BY seq LIMIT $2;

-- name: ListOutboxForReplay :many
SELECT * FROM outbox_events
WHERE outlet_id = $1 AND seq > $2 AND topic = ANY(sqlc.arg(topics)::text[])
ORDER BY seq
LIMIT $3;

-- name: OutboxBounds :one
SELECT COALESCE(min(seq), 0)::bigint AS min_seq, COALESCE(max(seq), 0)::bigint AS max_seq FROM outbox_events;

-- name: MaxOutboxSeq :one
-- Highest committed seq. Used as a client cursor: every event at or below it has committed.
-- (The sequence's last_value would be wrong: it can belong to a transaction that has not committed.)
SELECT COALESCE(max(seq), 0)::bigint FROM outbox_events;

-- name: MarkOutboxPublished :exec
UPDATE outbox_events SET published_at = now()
WHERE seq BETWEEN sqlc.arg(from_seq) AND sqlc.arg(to_seq) AND published_at IS NULL;

-- name: OldestUnpublishedOutbox :one
SELECT created_at FROM outbox_events WHERE published_at IS NULL ORDER BY seq LIMIT 1;

-- name: DeleteOldOutbox :execrows
DELETE FROM outbox_events WHERE created_at < now() - interval '24 hours';

-- ------------------------------------------------------------ audit

-- name: InsertAudit :exec
INSERT INTO audit_log (outlet_id, actor_type, actor_id, device_id, action, entity, entity_id, before, after, ip, request_id)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11);

-- ------------------------------------------------------------ idempotency

-- name: ClaimIdempotencyKey :one
INSERT INTO idempotency_keys (outlet_id, scope, key, request_hash)
VALUES ($1, $2, $3, $4)
ON CONFLICT (scope, key) DO NOTHING
RETURNING id;

-- name: GetIdempotencyKey :one
SELECT * FROM idempotency_keys WHERE scope = $1 AND key = $2;

-- name: CompleteIdempotencyKey :exec
UPDATE idempotency_keys SET status_code = $2, response_body = $3 WHERE id = $1;

-- name: ReleaseIdempotencyKey :exec
DELETE FROM idempotency_keys WHERE id = $1 AND status_code IS NULL;

-- name: DeleteOldIdempotencyKeys :execrows
DELETE FROM idempotency_keys WHERE created_at < now() - interval '24 hours';
