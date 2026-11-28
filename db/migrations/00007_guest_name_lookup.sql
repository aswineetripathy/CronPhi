-- +goose Up
-- Play Game G-10: the guest's name from their seat request is the default game nickname, looked
-- up by session and device on the guest session view.
CREATE INDEX seat_requests_session_device ON seat_requests (session_id, guest_device_id);

-- +goose Down
DROP INDEX IF EXISTS seat_requests_session_device;
