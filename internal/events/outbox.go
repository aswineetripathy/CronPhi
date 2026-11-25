// Package events implements live updates: a transactional outbox written in the same
// transaction as each change, a tailer that follows the outbox (Postgres LISTEN/NOTIFY with a
// polling safety net), an in-process WebSocket hub, and replay from seq after reconnects.
package events

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/aswineetripathy/cronphi/internal/platform/db/dbgen"
)

// Topic names (PRD 9.5). Each outbox row targets exactly one topic, so different audiences can
// receive different payloads for the same change (e.g. the PIN only on the staff topic).
func StaffTopic(outletID uuid.UUID) string   { return "outlet:" + outletID.String() + ":staff" }
func KitchenTopic(outletID uuid.UUID) string { return "outlet:" + outletID.String() + ":kitchen" }

// GuestsTopic reaches every guest device of the outlet ("all sessions"), e.g. menu availability.
func GuestsTopic(outletID uuid.UUID) string   { return "outlet:" + outletID.String() + ":guests" }
func SessionTopic(sessionID uuid.UUID) string { return "session:" + sessionID.String() }
func SeatRequestTopic(id uuid.UUID) string    { return "seatreq:" + id.String() }

// DeviceTopic reaches one guest device: its seat requests, its orders waiting for the PIN,
// lockouts, and "subscriptions.changed" when it is verified for or removed from a session.
func DeviceTopic(guestDeviceID uuid.UUID) string { return "device:" + guestDeviceID.String() }

// SubscriptionsChanged tells a guest connection to reconnect (with since) so its topic set is
// recomputed, e.g. it now receives session:{id} after entering the PIN.
const SubscriptionsChanged = "subscriptions.changed"

// Event is one delivered outbox row.
type Event struct {
	Seq       int64           `json:"seq"`
	OutletID  uuid.UUID       `json:"-"`
	Topic     string          `json:"topic"`
	Type      string          `json:"type"`
	Data      json.RawMessage `json:"data"`
	CreatedAt time.Time       `json:"ts"`
}

func fromRow(r dbgen.OutboxEvent) Event {
	return Event{Seq: r.Seq, OutletID: r.OutletID, Topic: r.Topic, Type: r.Type, Data: r.Payload, CreatedAt: r.CreatedAt}
}

// Emit writes eventType with payload to every topic, inside the caller's transaction (q must be
// transactional). The events become visible to clients only if and when that transaction commits.
func Emit(ctx context.Context, q *dbgen.Queries, outletID uuid.UUID, eventType string, payload any, topics ...string) error {
	per := make(map[string]any, len(topics))
	for _, t := range topics {
		per[t] = payload
	}
	return EmitPerTopic(ctx, q, outletID, eventType, per, topics...)
}

// EmitPerTopic is Emit with a payload chosen per topic; order lists the topics in insert order.
func EmitPerTopic(ctx context.Context, q *dbgen.Queries, outletID uuid.UUID, eventType string, payloads map[string]any, order ...string) error {
	if len(order) == 0 {
		return fmt.Errorf("emit %s: no topics", eventType)
	}
	// Hold the outbox lock until commit so seq order equals commit order (see LockOutbox).
	if err := q.LockOutbox(ctx); err != nil {
		return err
	}
	for _, t := range order {
		p, ok := payloads[t]
		if !ok {
			return fmt.Errorf("emit %s: no payload for topic %s", eventType, t)
		}
		b, err := json.Marshal(p)
		if err != nil {
			return fmt.Errorf("emit %s: %w", eventType, err)
		}
		if _, err := q.InsertOutboxEvent(ctx, dbgen.InsertOutboxEventParams{
			OutletID: outletID, Topic: t, Type: eventType, Payload: b,
		}); err != nil {
			return err
		}
	}
	return nil
}
