// Package audit writes the append-only audit log. Entries are written with the same
// transaction (queries) as the change they describe, so a change is never committed unaudited.
package audit

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/google/uuid"

	"github.com/aswineetripathy/cronphi/internal/platform/db/dbgen"
	"github.com/aswineetripathy/cronphi/internal/platform/httpx"
	"github.com/aswineetripathy/cronphi/internal/platform/identity"
)

type Entry struct {
	OutletID uuid.UUID
	Action   string // e.g. "menu_item.updated"
	Entity   string // e.g. "menu_item"
	EntityID uuid.UUID
	Before   any
	After    any
	// Actor overrides the principal in ctx (e.g. a failed login has no principal yet).
	Actor *identity.Principal
}

// Record inserts one audit row. The actor, device, IP and request ID come from ctx unless overridden.
func Record(ctx context.Context, q *dbgen.Queries, e Entry) error {
	p := e.Actor
	if p == nil {
		p = identity.FromContext(ctx)
	}
	params := dbgen.InsertAuditParams{
		OutletID:  e.OutletID,
		ActorType: "system",
		Action:    e.Action,
		Entity:    e.Entity,
		RequestID: httpx.RequestID(ctx),
	}
	if p != nil {
		params.ActorType = p.ActorType()
		if id := p.ActorID(); id != uuid.Nil {
			params.ActorID = &id
		}
		if p.DeviceID != uuid.Nil {
			d := p.DeviceID
			params.DeviceID = &d
		}
	}
	if e.EntityID != uuid.Nil {
		id := e.EntityID
		params.EntityID = &id
	}
	var err error
	if params.Before, err = marshal(e.Before); err != nil {
		return err
	}
	if params.After, err = marshal(e.After); err != nil {
		return err
	}
	if ip := httpx.ClientIP(ctx); ip.IsValid() {
		params.Ip = &ip
	}
	if err := q.InsertAudit(ctx, params); err != nil {
		return fmt.Errorf("audit %s: %w", e.Action, err)
	}
	return nil
}

func marshal(v any) (json.RawMessage, error) {
	if v == nil {
		return nil, nil
	}
	if raw, ok := v.(json.RawMessage); ok {
		return raw, nil
	}
	return json.Marshal(v)
}
