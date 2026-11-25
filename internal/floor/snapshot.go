package floor

import (
	"context"
	"encoding/json"
	"sort"
	"time"

	"github.com/google/uuid"

	"github.com/aswineetripathy/cronphi/internal/platform/db/dbgen"
)

// ---------------------------------------------------------------- waiter floor (W-01..W-03, W-05)

type Snapshot struct {
	// Seq is the event cursor: connect to /ws?since=<seq> after loading the snapshot.
	Seq          int64             `json:"seq"`
	GeneratedAt  time.Time         `json:"generated_at"`
	Areas        []SnapshotArea    `json:"areas"`
	NeedsAction  []ActionItem      `json:"needs_action"`
	SeatRequests []SeatRequestView `json:"seat_requests"`
}

type SnapshotArea struct {
	ID     uuid.UUID   `json:"id"`
	Name   string      `json:"name"`
	Tables []TableTile `json:"tables"`
}

type TableTile struct {
	ID          uuid.UUID       `json:"id"`
	Number      string          `json:"number"`
	Capacity    int32           `json:"capacity"`
	State       string          `json:"state"`
	Version     int32           `json:"version"`
	Reservation json.RawMessage `json:"reservation"`
	Session     *TileSession    `json:"session"`
	Badges      Badges          `json:"badges"`
}

type TileSession struct {
	ID              uuid.UUID `json:"id"`
	PartySize       int32     `json:"party_size"`
	Status          string    `json:"status"`
	SeatedAt        time.Time `json:"seated_at"`
	VerifiedDevices int       `json:"verified_devices"`
	HasAllergies    bool      `json:"has_allergies"`
}

type Badges struct {
	SeatRequests     int  `json:"seat_requests"`
	PINLockouts      int  `json:"pin_lockouts"`
	PendingPINOrders int  `json:"pending_pin_orders"`
	BillRequested    bool `json:"bill_requested"`
}

// ActionItem is one entry of the "Needs action" list, oldest first (W-03).
type ActionItem struct {
	Kind        string     `json:"kind"` // seat_request | pin_lockout | pending_pin | bill_requested
	ID          uuid.UUID  `json:"id"`
	TableID     uuid.UUID  `json:"table_id"`
	TableNumber string     `json:"table_number"`
	SessionID   *uuid.UUID `json:"session_id,omitempty"`
	DeviceID    *uuid.UUID `json:"device_id,omitempty"`
	Since       time.Time  `json:"since"`
}

// Floor returns every table's live state for the waiter screen. The event cursor is read first, so
// anything that changes while the snapshot is assembled is replayed after it.
func (s *Service) Floor(ctx context.Context, outletID uuid.UUID) (Snapshot, error) {
	q := s.db.Q()
	seq, err := q.MaxOutboxSeq(ctx)
	if err != nil {
		return Snapshot{}, err
	}
	snap := Snapshot{Seq: seq, GeneratedAt: time.Now().UTC(), Areas: []SnapshotArea{}, NeedsAction: []ActionItem{}, SeatRequests: []SeatRequestView{}}

	tables, err := q.ListTables(ctx, outletID)
	if err != nil {
		return snap, err
	}
	sessions, err := q.ListOpenSessions(ctx, outletID)
	if err != nil {
		return snap, err
	}
	devStats, err := q.ListOpenSessionDeviceStats(ctx, outletID)
	if err != nil {
		return snap, err
	}
	pending, err := q.ListPendingPinOrders(ctx, outletID)
	if err != nil {
		return snap, err
	}
	lockouts, err := q.ListActiveLockouts(ctx, outletID)
	if err != nil {
		return snap, err
	}
	requests, err := q.ListPendingSeatRequests(ctx, outletID)
	if err != nil {
		return snap, err
	}

	numbers := map[uuid.UUID]string{}
	for _, t := range tables {
		numbers[t.ID] = t.Number
	}
	sessByTable := map[uuid.UUID]dbgen.TableSession{}
	for _, se := range sessions {
		sessByTable[se.TableID] = se
	}
	verified := map[uuid.UUID]int{}
	for _, d := range devStats {
		verified[d.SessionID] = int(d.Verified)
	}
	badges := map[uuid.UUID]*Badges{}
	badge := func(tableID uuid.UUID) *Badges {
		b := badges[tableID]
		if b == nil {
			b = &Badges{}
			badges[tableID] = b
		}
		return b
	}
	now := time.Now()
	for _, r := range requests {
		badge(r.TableID).SeatRequests++
		v := seatRequestView(dbgen.SeatRequest{
			ID: r.ID, OutletID: r.OutletID, TableID: r.TableID, GuestDeviceID: r.GuestDeviceID, PartySize: r.PartySize, GuestName: r.GuestName,
			Status: r.Status, Reason: r.Reason, ExpiresAt: r.ExpiresAt, CreatedAt: r.CreatedAt,
		}, now)
		v.TableNumber = r.TableNumber
		snap.SeatRequests = append(snap.SeatRequests, v)
		snap.NeedsAction = append(snap.NeedsAction, ActionItem{Kind: "seat_request", ID: r.ID, TableID: r.TableID, TableNumber: r.TableNumber, Since: r.CreatedAt})
	}
	for _, l := range lockouts {
		badge(l.TableID).PINLockouts++
		sid, did := l.SessionID, l.GuestDeviceID
		snap.NeedsAction = append(snap.NeedsAction, ActionItem{Kind: "pin_lockout", ID: did, TableID: l.TableID, TableNumber: numbers[l.TableID], SessionID: &sid, DeviceID: &did, Since: l.UpdatedAt})
	}
	for _, o := range pending {
		badge(o.TableID).PendingPINOrders++
		sid := o.SessionID
		snap.NeedsAction = append(snap.NeedsAction, ActionItem{Kind: "pending_pin", ID: o.ID, TableID: o.TableID, TableNumber: numbers[o.TableID], SessionID: &sid, DeviceID: o.PlacedByDevice, Since: o.CreatedAt})
	}
	for _, se := range sessions {
		if se.Status == SessionBillRequested {
			badge(se.TableID).BillRequested = true
			sid := se.ID
			snap.NeedsAction = append(snap.NeedsAction, ActionItem{Kind: "bill_requested", ID: se.ID, TableID: se.TableID, TableNumber: numbers[se.TableID], SessionID: &sid, Since: se.UpdatedAt})
		}
	}
	sort.SliceStable(snap.NeedsAction, func(i, j int) bool { return snap.NeedsAction[i].Since.Before(snap.NeedsAction[j].Since) })

	var cur *SnapshotArea
	for _, t := range tables {
		if cur == nil || cur.ID != t.AreaID {
			snap.Areas = append(snap.Areas, SnapshotArea{ID: t.AreaID, Name: t.AreaName, Tables: []TableTile{}})
			cur = &snap.Areas[len(snap.Areas)-1]
		}
		tile := TableTile{ID: t.ID, Number: t.Number, Capacity: t.Capacity, State: t.State, Version: t.Version, Reservation: rawOrNull(t.Reservation)}
		if se, ok := sessByTable[t.ID]; ok {
			tile.Session = &TileSession{ID: se.ID, PartySize: se.PartySize, Status: se.Status, SeatedAt: se.CreatedAt,
				VerifiedDevices: verified[se.ID], HasAllergies: AllergyText(se.Allergies) != ""}
		}
		if b := badges[t.ID]; b != nil {
			tile.Badges = *b
		}
		cur.Tables = append(cur.Tables, tile)
	}
	return snap, nil
}

// ---------------------------------------------------------------- guest table picker (C-02)

type PickerArea struct {
	Name   string        `json:"name"`
	Tables []PickerTable `json:"tables"`
}

type PickerTable struct {
	ID            uuid.UUID `json:"id"`
	Number        string    `json:"number"`
	SessionActive bool      `json:"session_active"`
}

func (s *Service) GuestTables(ctx context.Context, outletID uuid.UUID) ([]PickerArea, error) {
	rows, err := s.db.Q().ListGuestTables(ctx, outletID)
	if err != nil {
		return nil, err
	}
	out := []PickerArea{}
	var last uuid.UUID
	for _, r := range rows {
		if len(out) == 0 || r.AreaID != last {
			out = append(out, PickerArea{Name: r.AreaName, Tables: []PickerTable{}})
			last = r.AreaID
		}
		a := &out[len(out)-1]
		a.Tables = append(a.Tables, PickerTable{ID: r.ID, Number: r.Number, SessionActive: r.SessionActive})
	}
	return out, nil
}
