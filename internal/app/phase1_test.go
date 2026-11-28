package app_test

// Phase 1 exit criterion: "A guest can be seated and place a confirmed order end to end",
// plus the floor/PIN/ordering edge cases of PRD 10.5.

import (
	"context"
	"fmt"
	"github.com/aswineetripathy/cronphi/internal/platform/config"
	"regexp"
	"strings"
	"testing"
	"time"
)

// fixture is a small menu, a floor and a logged-in waiter.
type fixture struct {
	e        *env
	admin    *client
	waiter   *client
	dosa     map[string]any // item with a required single-choice "Size" group
	cola     map[string]any
	large    string // modifier id
	small    string
	tables   map[string]map[string]any // number → admin table view
	waiterID string
}

func newFixture(t *testing.T, tweak ...func(*config.Config)) *fixture {
	e := setup(t, tweak...)
	f := &fixture{e: e, admin: e.adminClient(), tables: map[string]map[string]any{}}
	ad := f.admin
	food := ad.must(201, "POST", "/api/v1/admin/tax-classes", map[string]any{"name": "Food", "rate_bp": 500})
	drinks := ad.must(201, "POST", "/api/v1/admin/tax-classes", map[string]any{"name": "Packaged drinks", "rate_bp": 1800})
	cat := ad.must(201, "POST", "/api/v1/admin/menu/categories", map[string]any{"name": "All day"})
	dosa := ad.must(201, "POST", "/api/v1/admin/menu/items", map[string]any{
		"category_id": cat["id"], "name": "Masala Dosa", "price": 18000, "tax_class_id": food["id"], "diet": "veg", "prep_minutes": 12,
	})
	g := ad.must(201, "POST", "/api/v1/admin/menu/items/"+dosa["id"].(string)+"/modifier-groups", map[string]any{"name": "Size", "min": 1, "max": 1})
	f.small = ad.must(201, "POST", "/api/v1/admin/menu/modifier-groups/"+g["id"].(string)+"/modifiers", map[string]any{"name": "Regular", "price_delta": 0})["id"].(string)
	f.large = ad.must(201, "POST", "/api/v1/admin/menu/modifier-groups/"+g["id"].(string)+"/modifiers", map[string]any{"name": "Large", "price_delta": 5000})["id"].(string)
	f.dosa = ad.must(200, "GET", "/api/v1/admin/menu/items/"+dosa["id"].(string), nil)
	f.cola = ad.must(201, "POST", "/api/v1/admin/menu/items", map[string]any{
		"category_id": cat["id"], "name": "Cola", "price": 9000, "tax_class_id": drinks["id"], "diet": "vegan",
	})
	area := ad.must(201, "POST", "/api/v1/admin/areas", map[string]any{"name": "Indoor"})
	for _, n := range []string{"T1", "T2", "T3", "T4", "T5"} {
		f.tables[n] = ad.must(201, "POST", "/api/v1/admin/tables", map[string]any{"number": n, "area_id": area["id"], "capacity": 4})
	}
	w := ad.must(201, "POST", "/api/v1/admin/staff", map[string]any{"name": "Ravi", "phone": "+919800000002", "roles": []string{"waiter"}})
	f.waiterID = w["staff"].(map[string]any)["id"].(string)
	lm := e.client("").must(200, "POST", "/api/v1/staff/auth/login", map[string]any{"phone": "+919800000002", "pin": w["secrets"].(map[string]any)["pin"]})
	f.waiter = e.client("Bearer " + lm["access_token"].(string))
	return f
}

func (f *fixture) guest() *client {
	gd := f.e.client("").must(201, "POST", "/api/v1/guest/devices", map[string]any{"qr_code": f.tables["T1"]["qr_code"]})
	return f.e.client("Device " + gd["device_token"].(string))
}

func pv(item map[string]any) float64 { return item["price_version"].(float64) }

// dosaLine is a Large dosa (₹230) unless mods are given.
func (f *fixture) dosaLine(qty int, mods ...string) map[string]any {
	if mods == nil {
		mods = []string{f.large}
	}
	return map[string]any{"menu_item_id": f.dosa["id"], "qty": qty, "modifier_ids": mods, "note": "less oil", "price_version": pv(f.dosa)}
}

func (f *fixture) colaLine(qty int) map[string]any {
	return map[string]any{"menu_item_id": f.cola["id"], "qty": qty, "price_version": pv(f.cola)}
}

func data(m map[string]any) map[string]any { return m["data"].(map[string]any) }

var pinRe = regexp.MustCompile(`^[0-9]{4}$`)

// seat runs the guest → seat request → waiter confirm flow and returns the session id and PIN.
func (f *fixture) seat(t *testing.T, g *client, table string, party int) (string, string) {
	t.Helper()
	r := g.must(201, "POST", "/api/v1/guest/seat-requests", map[string]any{"qr_code": f.tables[table]["qr_code"], "party_size": party})
	res := f.waiter.must(200, "POST", "/api/v1/staff/seat-requests/"+r["id"].(string)+"/confirm", map[string]any{})
	sess := res["session"].(map[string]any)
	return sess["id"].(string), sess["pin"].(string)
}

func TestSeatAndOrderEndToEnd(t *testing.T) {
	f := newFixture(t)
	e, waiter := f.e, f.waiter
	staffWS := e.ws(waiter.authz, "", false)
	staffWS.next("ready")
	kds := f.admin.must(201, "POST", "/api/v1/admin/devices", map[string]any{"kind": "kds", "name": "Kitchen"})
	kdsWS := e.ws("Device "+kds["device_token"].(string), "", false)
	kdsWS.next("ready")

	// 1. Guest scans T1's QR code: the table is free.
	guest := f.guest()
	gWS := e.ws(guest.authz, "", true)
	gWS.next("ready")
	t1 := guest.must(200, "GET", "/api/v1/guest/tables/"+f.tables["T1"]["qr_code"].(string), nil)
	if t1["state"] != "empty" || t1["session_active"] != false || t1["session_id"] != nil {
		t.Fatalf("T1 before: %v", t1)
	}
	picker := guest.must(200, "GET", "/api/v1/guest/tables", nil)["areas"].([]any)
	if len(picker) != 1 || len(picker[0].(map[string]any)["tables"].([]any)) != 5 {
		t.Fatalf("picker %v", picker)
	}

	// 2. Seat request (C-03) → waiter sees it live and on the floor (W-02, W-03).
	sr := guest.must(201, "POST", "/api/v1/guest/seat-requests", map[string]any{"qr_code": f.tables["T1"]["qr_code"], "party_size": 3, "guest_name": "Asha"})
	if sr["status"] != "pending" || sr["table_number"] != "T1" {
		t.Fatalf("seat request %v", sr)
	}
	if ev := staffWS.next("seat_request.created"); data(ev)["request"].(map[string]any)["guest_name"] != "Asha" {
		t.Fatalf("staff event %v", ev)
	}
	gWS.next("seat_request.created")
	fl := waiter.must(200, "GET", "/api/v1/staff/floor", nil)
	tile := fl["areas"].([]any)[0].(map[string]any)["tables"].([]any)[0].(map[string]any)
	if tile["number"] != "T1" || tile["badges"].(map[string]any)["seat_requests"].(float64) != 1 {
		t.Fatalf("floor tile %v", tile)
	}
	if na := fl["needs_action"].([]any); len(na) != 1 || na[0].(map[string]any)["kind"] != "seat_request" {
		t.Fatalf("needs_action %v", na)
	}

	// 3. Waiter confirms (W-11): table Booked, session opened with a 4-digit PIN for staff only.
	res := waiter.must(200, "POST", "/api/v1/staff/seat-requests/"+sr["id"].(string)+"/confirm", nil)
	sess := res["session"].(map[string]any)
	sid, pin := sess["id"].(string), sess["pin"].(string)
	if !pinRe.MatchString(pin) || pin == "1234" || pin == "4321" || strings.Count(pin, pin[:1]) == 4 {
		t.Fatalf("bad PIN %q", pin)
	}
	resolved := gWS.next("seat_request.resolved")
	if data(resolved)["result"] != "confirmed" || data(resolved)["session_id"] != sid {
		t.Fatalf("guest resolution %v", resolved)
	}
	if ts := staffWS.next("table.state_changed"); data(ts)["state"] != "booked" {
		t.Fatalf("table state %v", ts)
	}
	if ev := staffWS.next("session.opened"); data(ev)["pin"] != pin {
		t.Fatalf("staff session.opened must carry the PIN: %v", ev)
	}
	if r := waiter.do("POST", "/api/v1/staff/seat-requests/"+sr["id"].(string)+"/confirm", nil); r.Status != 409 || r.errCode(t) != "seat_request_resolved" ||
		!strings.Contains(string(r.Body), "by Ravi") {
		t.Fatalf("double confirm: %d %s", r.Status, r.Body)
	}

	// 4. Allergies (C-20..C-22) travel word for word.
	guest.must(200, "PUT", "/api/v1/guest/sessions/"+sid+"/allergies", map[string]any{"allergies": "peanuts, shellfish"})
	view := guest.must(200, "GET", "/api/v1/guest/sessions/"+sid, nil)
	if view["verified"] != false || view["bill"] != nil || len(view["rounds"].([]any)) != 0 {
		t.Fatalf("unverified guest must not see rounds or bill: %v", view)
	}

	// 5. Server-priced quote (C-15): Large dosa ×2 = 2 × (180 + 50) = ₹460, cola ₹90.
	cart := []any{f.dosaLine(2), f.colaLine(1)}
	qt := guest.must(200, "POST", "/api/v1/guest/sessions/"+sid+"/orders/quote", map[string]any{"items": cart})
	if qt["subtotal"].(float64) != 55000 || qt["ok"] != true {
		t.Fatalf("quote %v", qt)
	}

	// 6. Place order without the PIN → pin_required; waiter sees "waiting for PIN"; kitchen sees nothing.
	key := "round-1-attempt"
	r := guest.do("POST", "/api/v1/guest/sessions/"+sid+"/orders", map[string]any{"items": cart}, "Idempotency-Key", key)
	if r.Status != 202 || r.json(t)["status"] != "pin_required" {
		t.Fatalf("expected pin_required: %d %s", r.Status, r.Body)
	}
	staffWS.next("order.pending_pin")
	gWS.next("order.pending_pin")
	if fl := waiter.must(200, "GET", "/api/v1/staff/sessions/"+sid, nil); len(fl["waiting_for_pin"].([]any)) != 1 || fl["bill"].(map[string]any)["subtotal"].(float64) != 0 {
		t.Fatalf("waiter table screen (W-23, 8.1 rule 1): %v", fl)
	}
	if r := guest.do("POST", "/api/v1/guest/sessions/"+sid+"/orders", map[string]any{"items": cart}); r.Status != 400 {
		t.Fatalf("missing Idempotency-Key: %d", r.Status)
	}

	// 7. Wrong PIN shows attempts left (C-32).
	wrong := fmt.Sprintf("%04d", (atoi(pin)+1)%10000)
	r = guest.do("POST", "/api/v1/guest/sessions/"+sid+"/orders", map[string]any{"items": cart, "pin": wrong}, "Idempotency-Key", key)
	if r.Status != 422 || r.errCode(t) != "pin_incorrect" || r.json(t)["error"].(map[string]any)["details"].(map[string]any)["attempts_left"].(float64) != 4 {
		t.Fatalf("wrong PIN: %d %s", r.Status, r.Body)
	}

	// 8. Correct PIN confirms the order and verifies the device (C-32).
	r = guest.do("POST", "/api/v1/guest/sessions/"+sid+"/orders", map[string]any{"items": cart, "pin": pin}, "Idempotency-Key", key)
	if r.Status != 201 {
		t.Fatalf("confirm: %d %s", r.Status, r.Body)
	}
	placed := r.json(t)
	order := placed["order"].(map[string]any)
	if placed["status"] != "confirmed" || order["round_no"].(float64) != 1 || order["allergies"] != "peanuts, shellfish" || order["first_from_device"] != true {
		t.Fatalf("confirmed order %v", placed)
	}
	// The device's socket is told to resubscribe (it may now see the session) and closes with 4003.
	gWS.next("subscriptions.changed")
	if _, ok := <-gWS.msgs; ok {
		for range gWS.msgs {
		}
	}

	// 9. The kitchen gets the full ticket with allergies (K-01, K-02); the bill updates (B-02).
	ticket := kdsWS.next("order.confirmed")
	td := data(ticket)
	items := td["items"].([]any)
	first := items[0].(map[string]any)
	if td["table_number"] != "T1" || td["allergies"] != "peanuts, shellfish" || td["party_size"].(float64) != 3 || len(items) != 2 ||
		first["name"] != "Masala Dosa" || first["note"] != "less oil" || first["status"] != "sent" ||
		first["modifiers"].([]any)[0].(map[string]any)["name"] != "Large" {
		t.Fatalf("kitchen ticket %v", td)
	}
	if b := data(staffWS.next("bill.updated")); b["subtotal"].(float64) != 55000 {
		t.Fatalf("bill.updated %v", b)
	}

	// 10. A retry with the same key returns the same order: no duplicate ticket (C-30, 10.5).
	r = guest.do("POST", "/api/v1/guest/sessions/"+sid+"/orders", map[string]any{"items": cart, "pin": pin}, "Idempotency-Key", key)
	if r.Status != 200 || r.json(t)["order"].(map[string]any)["id"] != order["id"] || r.json(t)["replayed"] != true {
		t.Fatalf("replay: %d %s", r.Status, r.Body)
	}
	if r := guest.do("POST", "/api/v1/guest/sessions/"+sid+"/orders", map[string]any{"items": []any{f.colaLine(5)}}, "Idempotency-Key", key); r.Status != 422 || r.errCode(t) != "idempotency_key_reused" {
		t.Fatalf("key reuse with another cart: %d %s", r.Status, r.Body)
	}
	kdsWS.quiet("order.confirmed", 300*time.Millisecond)

	// 11. Add-on round: no PIN, straight to the kitchen as ADD-ON (C-34, B-01..B-03, K-06).
	gWS2 := e.ws(guest.authz, fmt.Sprintf("?since=%d", 0), true)
	gWS2.next("ready")
	r = guest.do("POST", "/api/v1/guest/sessions/"+sid+"/orders", map[string]any{"items": []any{f.colaLine(2)}}, "Idempotency-Key", "round-2")
	if r.Status != 201 || r.json(t)["order"].(map[string]any)["round_no"].(float64) != 2 || r.json(t)["order"].(map[string]any)["add_on"] != true {
		t.Fatalf("add-on: %d %s", r.Status, r.Body)
	}
	if ev := gWS2.next("order.confirmed"); data(ev)["round_no"].(float64) != 2 {
		t.Fatalf("verified guest should get session events: %v", ev)
	}
	if ev := kdsWS.next("order.confirmed"); data(ev)["add_on"] != true {
		t.Fatalf("add-on ticket %v", ev)
	}

	// 12. Running bill (C-41, 8.1): dosa 460 + cola 90 + cola 180 = 730; food 5% of 460 = 23, drinks 18% of 270 = 48.60.
	view = guest.must(200, "GET", "/api/v1/guest/sessions/"+sid, nil)
	bill := view["bill"].(map[string]any)
	if view["verified"] != true || len(view["rounds"].([]any)) != 2 || bill["subtotal"].(float64) != 73000 || bill["tax_total"].(float64) != 7160 ||
		bill["grand_total"].(float64) != 80200 || bill["round_off"].(float64) != 40 {
		t.Fatalf("running bill %v", bill)
	}
	staffView := waiter.must(200, "GET", "/api/v1/staff/sessions/"+sid, nil)
	if staffView["bill"].(map[string]any)["grand_total"] != bill["grand_total"] || staffView["session"].(map[string]any)["pin"] != pin {
		t.Fatalf("waiter must see the same bill and the PIN (W-20, W-40): %v", staffView)
	}

	// 13. Waiter orders on the guest's behalf (W-32): no PIN, attributed to the waiter.
	r = waiter.do("POST", "/api/v1/staff/sessions/"+sid+"/orders", map[string]any{"items": []any{f.dosaLine(1, f.small)}}, "Idempotency-Key", "w-1")
	if r.Status != 201 || r.json(t)["order"].(map[string]any)["source"] != "waiter" || r.json(t)["order"].(map[string]any)["round_no"].(float64) != 3 {
		t.Fatalf("waiter order: %d %s", r.Status, r.Body)
	}

	// 14. Stale cart: price changed, item 86'd, required option missing → 422 with the lines (C-35, C-11).
	f.admin.must(200, "PATCH", "/api/v1/admin/menu/items/"+f.dosa["id"].(string), map[string]any{"price": 20000})
	waiter.must(200, "PATCH", "/api/v1/staff/menu-items/"+f.cola["id"].(string)+"/availability", map[string]any{"available": false})
	r = guest.do("POST", "/api/v1/guest/sessions/"+sid+"/orders", map[string]any{"items": []any{f.dosaLine(1), f.colaLine(1)}}, "Idempotency-Key", "stale")
	lines := r.json(t)["error"].(map[string]any)["details"].(map[string]any)["lines"].([]any)
	if r.Status != 422 || len(lines) != 2 || lines[0].(map[string]any)["reason"] != "price_changed" || lines[1].(map[string]any)["reason"] != "item_unavailable" {
		t.Fatalf("stale cart: %d %s", r.Status, r.Body)
	}
	fresh := f.admin.must(200, "GET", "/api/v1/admin/menu/items/"+f.dosa["id"].(string), nil)
	noSize := map[string]any{"menu_item_id": f.dosa["id"], "qty": 1, "price_version": pv(fresh)}
	r = guest.do("POST", "/api/v1/guest/sessions/"+sid+"/orders", map[string]any{"items": []any{noSize}}, "Idempotency-Key", "no-size")
	if r.Status != 422 || !strings.Contains(string(r.Body), "invalid_modifiers") {
		t.Fatalf("missing required option: %d %s", r.Status, r.Body)
	}
	// Confirmed prices never change (8.1 rule 2).
	if b := guest.must(200, "GET", "/api/v1/guest/sessions/"+sid, nil)["bill"].(map[string]any); b["subtotal"].(float64) != 73000+18000 {
		t.Fatalf("confirmed prices moved: %v", b["subtotal"])
	}

	// The PIN never reached a guest socket.
	if strings.Contains(gWS.rawLog()+gWS2.rawLog(), `"pin":`) {
		t.Fatal("a guest socket received the PIN")
	}
	// Audit trail for the flow.
	var n int
	if err := e.app.DB.Pool.QueryRow(context.Background(),
		"SELECT count(*) FROM audit_log WHERE action IN ('seat_request.confirmed','session.opened','session.device_verified','order.confirmed')").Scan(&n); err != nil || n != 6 {
		t.Fatalf("audit rows %d err %v", n, err)
	}
}

func atoi(s string) int {
	n := 0
	for _, c := range s {
		n = n*10 + int(c-'0')
	}
	return n
}

func TestPINSecurity(t *testing.T) {
	f := newFixture(t)
	e, waiter := f.e, f.waiter
	staffWS := e.ws(waiter.authz, "", false)
	staffWS.next("ready")

	sidA, pinA := f.seat(t, f.guest(), "T1", 2)
	_, pinB := f.seat(t, f.guest(), "T2", 2)
	if pinA == pinB {
		t.Fatal("PINs must be unique among open sessions")
	}

	// A second phone at T1 joins (C-05): browses at once, but needs the PIN to order.
	phone := f.guest()
	tv := phone.must(200, "GET", "/api/v1/guest/tables/"+f.tables["T1"]["qr_code"].(string), nil)
	if tv["session_id"] != sidA {
		t.Fatalf("table view should expose the session to join: %v", tv)
	}
	if r := phone.do("GET", "/api/v1/guest/sessions/"+sidA, nil); r.Status != 403 {
		t.Fatalf("non-member read session: %d", r.Status)
	}
	if j := phone.must(200, "POST", "/api/v1/guest/sessions/"+sidA+"/join", nil); j["verified"] != false {
		t.Fatalf("join %v", j)
	}

	// T2's PIN entered at T1 fails and counts (10.5); five wrong → locked 5 min + waiter alert (C-33).
	cart := map[string]any{"items": []any{f.colaLine(1)}, "pin": pinB}
	var r resp
	for i := 0; i < 5; i++ {
		r = phone.do("POST", "/api/v1/guest/sessions/"+sidA+"/orders", cart, "Idempotency-Key", "p-1")
	}
	if r.Status != 423 || r.errCode(t) != "pin_locked" || r.Header.Get("Retry-After") == "" {
		t.Fatalf("lockout: %d %s", r.Status, r.Body)
	}
	if ev := staffWS.next("session.pin_locked"); data(ev)["session_id"] != sidA || data(ev)["table_number"] != "T1" {
		t.Fatalf("lockout alert %v", ev)
	}
	cart["pin"] = pinA
	if r := phone.do("POST", "/api/v1/guest/sessions/"+sidA+"/orders", cart, "Idempotency-Key", "p-1"); r.Status != 423 {
		t.Fatalf("locked device accepted the right PIN: %d", r.Status)
	}
	fl := waiter.must(200, "GET", "/api/v1/staff/floor", nil)
	if !strings.Contains(fmt.Sprint(fl["needs_action"]), "pin_lockout") {
		t.Fatalf("floor should list the lockout: %v", fl["needs_action"])
	}

	// Waiter unlocks (W-22) and regenerates the PIN (W-21): the old one stops working.
	devID := ""
	for _, d := range waiter.must(200, "GET", "/api/v1/staff/sessions/"+sidA, nil)["session"].(map[string]any)["devices"].([]any) {
		if d.(map[string]any)["failed_pins"].(float64) == 5 {
			devID = d.(map[string]any)["device_id"].(string)
		}
	}
	waiter.must(204, "POST", "/api/v1/staff/sessions/"+sidA+"/devices/"+devID+"/unlock", nil)
	regen := waiter.must(200, "POST", "/api/v1/staff/sessions/"+sidA+"/pin/regenerate", nil)
	newPIN := regen["pin"].(string)
	if newPIN == pinA || regen["pin_version"].(float64) != 2 {
		t.Fatalf("regenerate %v", regen)
	}
	if r := phone.do("POST", "/api/v1/guest/sessions/"+sidA+"/orders", cart, "Idempotency-Key", "p-1"); r.Status != 422 || r.errCode(t) != "pin_incorrect" {
		t.Fatalf("old PIN after regeneration: %d %s", r.Status, r.Body)
	}
	cart["pin"] = newPIN
	if r := phone.do("POST", "/api/v1/guest/sessions/"+sidA+"/orders", cart, "Idempotency-Key", "p-1"); r.Status != 201 {
		t.Fatalf("new PIN: %d %s", r.Status, r.Body)
	}

	// Waiter removes a device (overheard PIN, 10.5): it can no longer read or order.
	waiter.must(204, "POST", "/api/v1/staff/sessions/"+sidA+"/devices/"+devID+"/remove", nil)
	if r := phone.do("GET", "/api/v1/guest/sessions/"+sidA, nil); r.Status != 403 {
		t.Fatalf("removed device read the session: %d", r.Status)
	}

	// 15 wrong across a table's devices regenerates the PIN automatically (10.2). Lower it to 5 here.
	f.admin.must(200, "PATCH", "/api/v1/admin/settings", map[string]any{"settings": map[string]any{"table_pin_regen_attempts": 5}})
	sidC, pinC := f.seat(t, f.guest(), "T3", 2)
	intruder := f.guest()
	intruder.must(200, "POST", "/api/v1/guest/sessions/"+sidC+"/join", nil)
	for i := 0; i < 5; i++ {
		intruder.do("POST", "/api/v1/guest/sessions/"+sidC+"/orders", map[string]any{"items": []any{f.colaLine(1)}, "pin": "0000"}, "Idempotency-Key", "x")
	}
	for {
		ev := staffWS.next("session.pin_regenerated")
		if data(ev)["session_id"] == sidC {
			if data(ev)["automatic"] != true || data(ev)["pin"] == pinC {
				t.Fatalf("auto regeneration %v", ev)
			}
			break
		}
	}
}

func TestTableStatesAndSeatRequests(t *testing.T) {
	f := newFixture(t)
	waiter, e := f.waiter, f.e
	t2 := f.tables["T2"]["id"].(string)

	// Empty → Reserved → Empty (W-12) with optimistic locking (W-13).
	res := waiter.must(200, "PATCH", "/api/v1/staff/tables/"+t2+"/state", map[string]any{"state": "reserved", "version": 1,
		"reservation": map[string]any{"name": "Mehta", "party_size": 6}})
	tbl := res["table"].(map[string]any)
	if tbl["state"] != "reserved" || tbl["version"].(float64) != 2 || tbl["reservation"].(map[string]any)["name"] != "Mehta" {
		t.Fatalf("reserve %v", res)
	}
	r := waiter.do("PATCH", "/api/v1/staff/tables/"+t2+"/state", map[string]any{"state": "empty", "version": 1})
	if r.Status != 409 || r.errCode(t) != "table_version_conflict" || !strings.Contains(string(r.Body), "Table was updated by Ravi just now") {
		t.Fatalf("stale version: %d %s", r.Status, r.Body)
	}

	// A guest asks for the reserved table: confirm asks "Is this the reserved party?" (W-11).
	g := f.guest()
	sr := g.must(201, "POST", "/api/v1/guest/seat-requests", map[string]any{"table_id": t2, "party_size": 6})
	if r := waiter.do("POST", "/api/v1/staff/seat-requests/"+sr["id"].(string)+"/confirm", nil); r.Status != 409 || r.errCode(t) != "reserved_table" {
		t.Fatalf("reserved confirm: %d %s", r.Status, r.Body)
	}
	ok := waiter.must(200, "POST", "/api/v1/staff/seat-requests/"+sr["id"].(string)+"/confirm", map[string]any{"reserved_party": true})
	if ok["request"].(map[string]any)["status"] != "confirmed" {
		t.Fatalf("reserved party seated: %v", ok)
	}
	// Booked → Empty only by closing the session.
	cur := waiter.must(200, "GET", "/api/v1/staff/floor", nil)
	ver := 0.0
	for _, tl := range cur["areas"].([]any)[0].(map[string]any)["tables"].([]any) {
		if tl.(map[string]any)["id"] == t2 {
			ver = tl.(map[string]any)["version"].(float64)
		}
	}
	if r := waiter.do("PATCH", "/api/v1/staff/tables/"+t2+"/state", map[string]any{"state": "empty", "version": ver}); r.Status != 409 || r.errCode(t) != "invalid_transition" {
		t.Fatalf("booked → empty: %d %s", r.Status, r.Body)
	}

	// A booked table cannot be requested: the guest is sent to join instead (C-05).
	other := f.guest()
	if r := other.do("POST", "/api/v1/guest/seat-requests", map[string]any{"table_id": t2, "party_size": 2}); r.Status != 409 || r.errCode(t) != "session_active" {
		t.Fatalf("request on booked table: %d %s", r.Status, r.Body)
	}

	// Two groups ask for T3; the waiter seats one and moves the other to T4 (10.5, W-10).
	a, b := f.guest(), f.guest()
	bWS := e.ws(b.authz, "", true)
	bWS.next("ready")
	ra := a.must(201, "POST", "/api/v1/guest/seat-requests", map[string]any{"qr_code": f.tables["T3"]["qr_code"], "party_size": 2})
	rb := b.must(201, "POST", "/api/v1/guest/seat-requests", map[string]any{"qr_code": f.tables["T3"]["qr_code"], "party_size": 4})
	bWS.next("seat_request.created")
	waiter.must(200, "POST", "/api/v1/staff/seat-requests/"+ra["id"].(string)+"/confirm", nil)
	if ev := bWS.next("seat_request.table_taken"); data(ev)["message"] != "Please see staff" {
		t.Fatalf("table taken %v", ev)
	}
	mv := waiter.must(200, "POST", "/api/v1/staff/seat-requests/"+rb["id"].(string)+"/move", map[string]any{"table_id": f.tables["T4"]["id"]})
	if mv["request"].(map[string]any)["status"] != "moved" || mv["request"].(map[string]any)["moved_to_table_id"] != f.tables["T4"]["id"] {
		t.Fatalf("move %v", mv)
	}
	if ev := bWS.next("seat_request.resolved"); data(ev)["result"] != "moved" || data(ev)["table_number"] != "T4" {
		t.Fatalf("guest moved %v", ev)
	}

	// Reject with a reason (W-10).
	c := f.guest()
	rc := c.must(201, "POST", "/api/v1/guest/seat-requests", map[string]any{"qr_code": f.tables["T5"]["qr_code"], "party_size": 2})
	if r := waiter.do("POST", "/api/v1/staff/seat-requests/"+rc["id"].(string)+"/reject", map[string]any{}); r.Status != 400 {
		t.Fatalf("reject without reason: %d", r.Status)
	}
	waiter.must(200, "POST", "/api/v1/staff/seat-requests/"+rc["id"].(string)+"/reject", map[string]any{"reason": "Table is reserved, please see staff"})
	if got := c.must(200, "GET", "/api/v1/guest/seat-requests/"+rc["id"].(string), nil); got["status"] != "rejected" || got["reason"] != "Table is reserved, please see staff" {
		t.Fatalf("guest view of rejection %v", got)
	}
	if r := a.do("GET", "/api/v1/guest/seat-requests/"+rc["id"].(string), nil); r.Status != 404 {
		t.Fatalf("another device read the request: %d", r.Status)
	}

	// Expiry after 10 minutes (C-06) and of orders waiting 15 minutes for a PIN (section 4).
	d := f.guest()
	rd := d.must(201, "POST", "/api/v1/guest/seat-requests", map[string]any{"qr_code": f.tables["T5"]["qr_code"], "party_size": 2})
	ctx := context.Background()
	if _, err := e.app.DB.Pool.Exec(ctx, "UPDATE seat_requests SET expires_at = now() - interval '1 second' WHERE id = $1", rd["id"]); err != nil {
		t.Fatal(err)
	}
	if got := d.must(200, "GET", "/api/v1/guest/seat-requests/"+rd["id"].(string), nil); got["status"] != "expired" {
		t.Fatalf("lazy expiry %v", got)
	}
	sidA := mv["session"].(map[string]any)["id"].(string)
	b.must(202, "POST", "/api/v1/guest/sessions/"+sidA+"/orders", map[string]any{"items": []any{f.colaLine(1)}}, "Idempotency-Key", "late")
	if _, err := e.app.DB.Pool.Exec(ctx, "UPDATE orders SET expires_at = now() - interval '1 second' WHERE status = 'pending_pin'"); err != nil {
		t.Fatal(err)
	}
	e.app.Sweep(ctx)
	var st string
	if err := e.app.DB.Pool.QueryRow(ctx, "SELECT status FROM seat_requests WHERE id = $1", rd["id"]).Scan(&st); err != nil || st != "expired" {
		t.Fatalf("swept seat request %q %v", st, err)
	}
	if r := b.do("POST", "/api/v1/guest/sessions/"+sidA+"/orders", map[string]any{"items": []any{f.colaLine(1)}}, "Idempotency-Key", "late"); r.Status != 409 || r.errCode(t) != "order_expired" {
		t.Fatalf("expired order retry: %d %s", r.Status, r.Body)
	}

	// Walk-in without a phone (W-12): Empty → Booked opens a session with a PIN.
	t5 := f.tables["T5"]["id"].(string)
	walk := waiter.must(200, "PATCH", "/api/v1/staff/tables/"+t5+"/state", map[string]any{"state": "booked", "version": 1, "party_size": 2})
	if walk["table"].(map[string]any)["state"] != "booked" || !pinRe.MatchString(walk["session"].(map[string]any)["pin"].(string)) {
		t.Fatalf("walk-in %v", walk)
	}
	if r := waiter.do("PATCH", "/api/v1/staff/tables/"+t5+"/state", map[string]any{"state": "booked", "version": 2}); r.Status != 409 {
		t.Fatalf("booking a booked table: %d", r.Status)
	}
}
