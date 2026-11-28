package floor

import (
	"context"
	"encoding/json"
	"sort"
	"time"

	"github.com/google/uuid"

	"github.com/aswineetripathy/cronphi/internal/platform/db"
	"github.com/aswineetripathy/cronphi/internal/platform/db/dbgen"
	"github.com/aswineetripathy/cronphi/internal/platform/httpx"
	"github.com/aswineetripathy/cronphi/internal/platform/outlet"
)

// ---------------------------------------------------------------- waiter floor (W-01..W-03, W-05)

type Snapshot struct {
	// Seq is the event cursor: connect to /ws?since=<seq> after loading the snapshot.
	Seq          int64             `json:"seq"`
	GeneratedAt  time.Time         `json:"generated_at"`
	Areas        []SnapshotArea    `json:"areas"`
	NeedsAction  []ActionItem      `json:"needs_action"`
	SeatRequests []SeatRequestView `json:"seat_requests"`
	Kitchen      KitchenStatus     `json:"kitchen"`
}

// KitchenStatus drives the waiter's "Kitchen screen offline" warning (10.5).
type KitchenStatus struct {
	Online   bool       `json:"online"`
	LastSeen *time.Time `json:"last_seen"`
}

// kitchenOfflineAfter: the KDS heartbeats every 15 s.
const kitchenOfflineAfter = 60 * time.Second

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
	// AssignedTo is the waiter this table is assigned to (W-36), for the "My tables" filter (W-04).
	AssignedTo *AssignedStaff `json:"assigned_to"`
}

type AssignedStaff struct {
	ID   uuid.UUID `json:"id"`
	Name string    `json:"name"`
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
	ReadyItems       int `json:"ready_items"`
	CallWaiter       int `json:"call_waiter"`
	SeatRequests     int `json:"seat_requests"`
	PINLockouts      int `json:"pin_lockouts"`
	PendingPINOrders int `json:"pending_pin_orders"`
	// AwaitingApproval: guest rounds placed after Request bill waiting for a waiter (B-04).
	AwaitingApproval int  `json:"awaiting_approval"`
	BillRequested    bool `json:"bill_requested"`
}

// ActionItem is one entry of the "Needs action" list, oldest first (W-03).
type ActionItem struct {
	Kind        string     `json:"kind"` // seat_request | items_ready | call_waiter | pin_lockout | pending_pin | round_approval | bill_requested | open_after_closing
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
	ready, err := q.ListReadyItemsByTable(ctx, outletID)
	if err != nil {
		return snap, err
	}
	calls, err := q.ListOpenServiceRequests(ctx, outletID)
	if err != nil {
		return snap, err
	}
	approvals, err := q.ListPendingApprovalOrders(ctx, outletID)
	if err != nil {
		return snap, err
	}
	assigned, err := q.ListAssignments(ctx, outletID)
	if err != nil {
		return snap, err
	}
	assignedTo := map[uuid.UUID]*AssignedStaff{}
	for _, a := range assigned {
		assignedTo[a.TableID] = &AssignedStaff{ID: a.StaffID, Name: a.StaffName}
	}
	if ls, err := q.KitchenLastSeen(ctx, outletID); err != nil {
		return snap, err
	} else if ls.After(time.Unix(0, 0)) { // epoch = no kitchen screen has ever checked in
		snap.Kitchen = KitchenStatus{Online: time.Since(ls) < kitchenOfflineAfter, LastSeen: &ls}
	}
	o, err := q.GetOutlet(ctx, outletID)
	if err != nil {
		return snap, err
	}
	st, err := outlet.ParseSettings(o.Settings)
	if err != nil {
		return snap, err
	}
	loc, err := time.LoadLocation(o.Timezone)
	if err != nil {
		loc = time.UTC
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
	for _, o := range approvals {
		badge(o.TableID).AwaitingApproval++
		sid := o.SessionID
		snap.NeedsAction = append(snap.NeedsAction, ActionItem{Kind: "round_approval", ID: o.ID, TableID: o.TableID, TableNumber: numbers[o.TableID], SessionID: &sid, Since: o.CreatedAt})
	}
	for _, r := range ready {
		badge(r.TableID).ReadyItems = int(r.N)
		snap.NeedsAction = append(snap.NeedsAction, ActionItem{Kind: "items_ready", ID: r.TableID, TableID: r.TableID, TableNumber: numbers[r.TableID], Since: r.Since})
	}
	for _, c := range calls {
		if c.Kind != "call_waiter" {
			continue // a bill request shows as the session's Bill requested state
		}
		badge(c.TableID).CallWaiter++
		sid := c.SessionID
		snap.NeedsAction = append(snap.NeedsAction, ActionItem{Kind: "call_waiter", ID: c.ID, TableID: c.TableID, TableNumber: numbers[c.TableID], SessionID: &sid, Since: c.CreatedAt})
	}
	afterClosing := pastClosing(st.ClosingTime, now.In(loc))
	for _, se := range sessions {
		// At closing time managers get the list of open sessions; nothing closes by itself (10.5).
		if afterClosing || now.Sub(se.CreatedAt) > 12*time.Hour {
			sid := se.ID
			snap.NeedsAction = append(snap.NeedsAction, ActionItem{Kind: "open_after_closing", ID: se.ID, TableID: se.TableID, TableNumber: numbers[se.TableID], SessionID: &sid, Since: se.CreatedAt})
		}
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
		tile := TableTile{ID: t.ID, Number: t.Number, Capacity: t.Capacity, State: t.State, Version: t.Version, Reservation: rawOrNull(t.Reservation),
			AssignedTo: assignedTo[t.ID]}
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
	// Games: PLAY GAME is offered for this table from the picker (same rule as the table page:
	// games on, and a dish on its way). Playing still needs the table PIN.
	Games bool `json:"games"`
}

func (s *Service) GuestTables(ctx context.Context, outletID uuid.UUID) ([]PickerArea, error) {
	q := s.db.Q()
	rows, err := q.ListGuestTables(ctx, outletID)
	if err != nil {
		return nil, err
	}
	games, err := s.tablesWithGames(ctx, q, outletID)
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
		a.Tables = append(a.Tables, PickerTable{ID: r.ID, Number: r.Number, SessionActive: r.SessionActive,
			Games: r.SessionActive && games[r.ID]})
	}
	return out, nil
}

// tablesWithGames: the tables where PLAY GAME is offered now (nil when games are off).
func (s *Service) tablesWithGames(ctx context.Context, q *dbgen.Queries, outletID uuid.UUID) (map[uuid.UUID]bool, error) {
	if !s.GamesConfigured {
		return nil, nil
	}
	st, err := Settings(ctx, q, outletID)
	if err != nil || !st.GamesEnabled {
		return nil, err
	}
	ids, err := q.ListTablesWithFoodWaiting(ctx, outletID)
	if err != nil {
		return nil, err
	}
	out := make(map[uuid.UUID]bool, len(ids))
	for _, id := range ids {
		out[id] = true
	}
	return out, nil
}

// GamesSession: the open session of tableID when PLAY GAME is offered for it, for a phone that
// picked the table from the list to play (the PIN is checked next, before anything else).
func (s *Service) GamesSession(ctx context.Context, outletID, tableID uuid.UUID) (uuid.UUID, error) {
	q := s.db.Q()
	sess, err := q.GetOpenSessionByTable(ctx, tableID)
	if err != nil || sess.OutletID != outletID {
		if err != nil && !db.IsNotFound(err) {
			return uuid.Nil, err
		}
		return uuid.Nil, httpx.Conflict("games_unavailable", "Games aren't available at this table right now")
	}
	games, err := s.tablesWithGames(ctx, q, outletID)
	if err != nil {
		return uuid.Nil, err
	}
	if !games[tableID] {
		return uuid.Nil, httpx.Conflict("games_unavailable", "Games aren't available at this table right now")
	}
	return sess.ID, nil
}

// pastClosing reports whether local time t is within 6 h after the outlet's closing time (HH:MM),
// handling closing times after midnight.
func pastClosing(closing string, t time.Time) bool {
	c, err := time.Parse("15:04", closing)
	if err != nil {
		return false
	}
	closeMin := c.Hour()*60 + c.Minute()
	nowMin := t.Hour()*60 + t.Minute()
	diff := (nowMin - closeMin + 24*60) % (24 * 60)
	return diff < 6*60
}
