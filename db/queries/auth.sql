-- ------------------------------------------------------------ staff

-- name: GetStaffByEmail :one
SELECT * FROM staff_users WHERE outlet_id = $1 AND email = $2;

-- name: GetStaffByPhone :one
SELECT * FROM staff_users WHERE outlet_id = $1 AND phone = $2;

-- name: GetStaff :one
SELECT * FROM staff_users WHERE outlet_id = $1 AND id = $2;

-- name: GetStaffForUpdate :one
SELECT * FROM staff_users WHERE outlet_id = $1 AND id = $2 FOR UPDATE;

-- name: ListStaff :many
SELECT * FROM staff_users WHERE outlet_id = $1 ORDER BY name, id;

-- name: CreateStaff :one
INSERT INTO staff_users (outlet_id, name, phone, email, password_hash, pin_hash, roles, totp_secret_encrypted)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
RETURNING *;

-- name: UpdateStaffProfile :one
UPDATE staff_users
SET name = $3, phone = $4, email = $5, roles = $6, active = $7
WHERE outlet_id = $1 AND id = $2
RETURNING *;

-- name: SetStaffPassword :exec
UPDATE staff_users SET password_hash = $3 WHERE outlet_id = $1 AND id = $2;

-- name: SetStaffPin :exec
UPDATE staff_users SET pin_hash = $3, failed_login_count = 0, locked_until = NULL WHERE outlet_id = $1 AND id = $2;

-- name: SetStaffTotp :exec
UPDATE staff_users SET totp_secret_encrypted = $3, totp_last_step = 0 WHERE outlet_id = $1 AND id = $2;

-- name: AdvanceTotpStep :execrows
-- Accepts a TOTP time step only once (replay protection).
UPDATE staff_users SET totp_last_step = $2 WHERE id = $1 AND totp_last_step < $2;

-- name: RecordStaffLoginFailure :one
UPDATE staff_users
SET failed_login_count = failed_login_count + 1,
    locked_until = CASE
        WHEN failed_login_count + 1 >= sqlc.arg(max_attempts)::int
        THEN now() + make_interval(secs => sqlc.arg(lock_seconds)::int)
        ELSE locked_until END
WHERE id = $1
RETURNING failed_login_count, locked_until;

-- name: RecordStaffLoginSuccess :exec
UPDATE staff_users SET failed_login_count = 0, locked_until = NULL, last_login_at = now() WHERE id = $1;

-- name: CountActiveAdmins :one
SELECT count(*) FROM staff_users WHERE outlet_id = $1 AND active AND 'admin' = ANY(roles);

-- ------------------------------------------------------------ refresh tokens

-- name: CreateRefreshToken :one
INSERT INTO staff_refresh_tokens (outlet_id, staff_id, family_id, token_hash, device_id, mfa, expires_at)
VALUES ($1, $2, $3, $4, $5, $6, $7)
RETURNING *;

-- name: GetRefreshTokenForUpdate :one
SELECT * FROM staff_refresh_tokens WHERE token_hash = $1 FOR UPDATE;

-- name: MarkRefreshTokenUsed :exec
UPDATE staff_refresh_tokens SET used_at = now() WHERE id = $1;

-- name: RevokeRefreshFamily :exec
UPDATE staff_refresh_tokens SET revoked_at = now() WHERE family_id = $1 AND revoked_at IS NULL;

-- name: RevokeStaffRefreshTokens :exec
UPDATE staff_refresh_tokens SET revoked_at = now() WHERE staff_id = $1 AND revoked_at IS NULL;

-- name: DeleteExpiredRefreshTokens :execrows
DELETE FROM staff_refresh_tokens WHERE expires_at < now() - interval '1 day';

-- ------------------------------------------------------------ registered devices (waiter, kds, admin)

-- name: CreateDevice :one
INSERT INTO devices (outlet_id, kind, name, token_hash, created_by)
VALUES ($1, $2, $3, $4, $5)
RETURNING *;

-- name: ListDevices :many
SELECT * FROM devices WHERE outlet_id = $1 ORDER BY created_at;

-- name: GetDevice :one
SELECT * FROM devices WHERE outlet_id = $1 AND id = $2;

-- name: GetDeviceByTokenHash :one
SELECT * FROM devices WHERE token_hash = $1;

-- name: RevokeDevice :one
UPDATE devices SET revoked_at = now()
WHERE outlet_id = $1 AND id = $2 AND revoked_at IS NULL
RETURNING *;

-- name: TouchDevice :exec
UPDATE devices SET last_seen_at = now()
WHERE id = $1 AND (last_seen_at IS NULL OR last_seen_at < now() - interval '1 minute');

-- ------------------------------------------------------------ guest devices

-- name: CreateGuestDevice :one
INSERT INTO guest_devices (outlet_id, token_hash, user_agent)
VALUES ($1, $2, $3)
RETURNING *;

-- name: GetGuestDeviceByTokenHash :one
SELECT * FROM guest_devices WHERE token_hash = $1;

-- name: TouchGuestDevice :exec
UPDATE guest_devices SET last_seen_at = now()
WHERE id = $1 AND last_seen_at < now() - interval '1 minute';

-- name: ListGuestDeviceTopics :many
-- Sessions (only once the device is PIN-verified) and pending seat requests a guest device may receive
-- live events for. An unverified device must not see the table's orders or bill.
SELECT ('session:' || sd.session_id::text)::text AS topic
FROM session_devices sd
JOIN table_sessions ts ON ts.id = sd.session_id
WHERE sd.guest_device_id = $1 AND sd.removed_at IS NULL AND sd.verified_at IS NOT NULL AND ts.status <> 'closed'
UNION ALL
SELECT ('seatreq:' || sr.id::text)::text AS topic
FROM seat_requests sr
WHERE sr.guest_device_id = $1 AND sr.status = 'pending' AND sr.expires_at > now();
