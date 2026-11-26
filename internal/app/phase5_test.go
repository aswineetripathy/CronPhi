package app_test

// Phase 5 (P1): discounts (W-41), split bill (W-44), move / merge tables (W-35, 10.5),
// call waiter / request bill (C-42), reports (A-07).

import (
	"fmt"
	"strings"
	"testing"
)

func (f *fixture) manager(t *testing.T) (id, pin string, c *client) {
	t.Helper()
	m := f.admin.must(201, "POST", "/api/v1/admin/staff", map[string]any{"name": "Meera", "phone": "+919800000066", "roles": []string{"manager"}})
	id, pin = m["staff"].(map[string]any)["id"].(string), m["secrets"].(map[string]any)["pin"].(string)
	l := f.e.client("").must(200, "POST", "/api/v1/staff/auth/login", map[string]any{"phone": "+919800000066", "pin": pin})
	return id, pin, f.e.client("Bearer " + l["access_token"].(string))
}

func billOf(t *testing.T, c *client, sid string) map[string]any {
	t.Helper()
	return c.must(200, "GET", "/api/v1/staff/sessions/"+sid, nil)["bill"].(map[string]any)
}

func num(v any) int64 { return int64(v.(float64)) }

func TestDiscountsSplitAndReports(t *testing.T) {
	f := newFixture(t)
	w := f.waiter
	mgrID, mgrPIN, mgr := f.manager(t)
	guest := f.guest()
	sid, pin := f.seat(t, guest, "T1", 3)
	ord := guest.must(201, "POST", "/api/v1/guest/sessions/"+sid+"/orders", map[string]any{"items": []any{f.dosaLine(1), f.colaLine(2)}, "pin": pin}, "Idempotency-Key", "d1")
	ids := itemIDs(ord["order"].(map[string]any))
	dosa, colas := ids[0], ids[1]
	// 230 + 180 = 410; food 5% 11.50 + drinks 18% 32.40 = 453.90 → 454.
	if b := billOf(t, w, sid); num(b["grand_total"]) != 45400 {
		t.Fatalf("bill %v", b)
	}

	// ---- Discounts (W-41): manager only, reason required, amount or %.
	r := w.do("POST", "/api/v1/staff/sessions/"+sid+"/discounts", map[string]any{"kind": "percent", "value": 1000, "reason": "Birthday"})
	if r.Status != 403 || r.errCode(t) != "manager_approval_required" {
		t.Fatalf("waiter discount without approval: %d %s", r.Status, r.Body)
	}
	for _, bad := range []map[string]any{
		{"kind": "percent", "value": 10001, "reason": "x", "approver_id": mgrID, "approver_pin": mgrPIN},
		{"kind": "amount", "value": 0, "reason": "x", "approver_id": mgrID, "approver_pin": mgrPIN},
		{"kind": "amount", "value": 100, "reason": "", "approver_id": mgrID, "approver_pin": mgrPIN},
	} {
		if r := w.do("POST", "/api/v1/staff/sessions/"+sid+"/discounts", bad); r.Status != 400 {
			t.Fatalf("bad discount %v accepted: %d", bad, r.Status)
		}
	}
	d := w.must(201, "POST", "/api/v1/staff/sessions/"+sid+"/discounts",
		map[string]any{"kind": "percent", "value": 1000, "reason": "Birthday", "approver_id": mgrID, "approver_pin": mgrPIN})
	// 10% off: food 207 → 10.35, drinks 162 → 29.16; 369 + 39.51 = 408.51 → 409.
	if b := d["bill"].(map[string]any); num(b["discount_total"]) != 4100 || num(b["grand_total"]) != 40900 {
		t.Fatalf("after 10%% discount %v", b)
	}
	discID := d["bill"].(map[string]any)["discounts"].([]any)[0].(map[string]any)["id"].(string)
	gb := guest.must(200, "GET", "/api/v1/guest/sessions/"+sid, nil)["bill"].(map[string]any)
	if num(gb["grand_total"]) != 40900 {
		t.Fatalf("guest should see the discounted bill: %v", gb["grand_total"])
	}
	// A manager can take it off again (the record stays) and add an amount discount directly.
	mgr.must(200, "POST", "/api/v1/staff/sessions/"+sid+"/discounts/"+discID+"/remove", nil)
	if b := billOf(t, w, sid); num(b["grand_total"]) != 45400 || len(b["discounts"].([]any)) != 0 {
		t.Fatalf("after removing the discount %v", b)
	}
	mgr.must(201, "POST", "/api/v1/staff/sessions/"+sid+"/discounts", map[string]any{"kind": "amount", "value": 5000, "reason": "Long wait"})
	b := billOf(t, w, sid)
	total := num(b["grand_total"])
	if num(b["discount_total"]) != 5000 {
		t.Fatalf("amount discount %v", b)
	}

	// ---- Split (W-44): equal shares of what is due; by item of the full total; always exact.
	eq := w.must(200, "POST", "/api/v1/staff/sessions/"+sid+"/split", map[string]any{"mode": "equal", "ways": 3})
	var s int64
	for _, sh := range eq["shares"].([]any) {
		s += num(sh.(map[string]any)["amount"])
	}
	if s != total || len(eq["shares"].([]any)) != 3 {
		t.Fatalf("equal split %v (total %d)", eq, total)
	}
	it := w.must(200, "POST", "/api/v1/staff/sessions/"+sid+"/split", map[string]any{"mode": "items", "groups": [][]string{{dosa}, {colas}}})
	shares := it["shares"].([]any)
	if num(shares[0].(map[string]any)["amount"])+num(shares[1].(map[string]any)["amount"]) != total ||
		fmt.Sprint(shares[1].(map[string]any)["items"]) != "[Cola]" {
		t.Fatalf("item split %v", it)
	}
	if r := w.do("POST", "/api/v1/staff/sessions/"+sid+"/split", map[string]any{"mode": "items", "groups": [][]string{{dosa}, {dosa}}}); r.Status != 422 {
		t.Fatalf("bad item split: %d", r.Status)
	}
	// Each share paid separately; then the bill closes.
	for i, sh := range shares {
		w.must(201, "POST", "/api/v1/staff/sessions/"+sid+"/payments", map[string]any{"method": "upi", "amount": num(sh.(map[string]any)["amount"]), "reference": fmt.Sprintf("Share %d of 2", i+1)})
	}
	closed := w.must(200, "POST", "/api/v1/staff/sessions/"+sid+"/close", nil)

	// ---- A void, for the reports.
	g2 := f.guest()
	sid2, pin2 := f.seat(t, g2, "T2", 2)
	o2 := g2.must(201, "POST", "/api/v1/guest/sessions/"+sid2+"/orders", map[string]any{"items": []any{f.colaLine(1)}, "pin": pin2}, "Idempotency-Key", "v1")
	w.must(204, "POST", "/api/v1/staff/order-items/"+itemIDs(o2["order"].(map[string]any))[0]+"/void", map[string]any{"reason": "Changed mind"})
	w.must(200, "POST", "/api/v1/staff/sessions/"+sid2+"/close", nil)

	// ---- Reports (A-07): JSON and CSV (money in rupees).
	ad := f.admin
	ds := ad.must(200, "GET", "/api/v1/admin/reports/daily-sales", nil)
	row := ds["rows"].([]any)[0].(map[string]any)
	if num(row["bills"]) != 2 || num(row["total"]) != total || num(row["discounts"]) != 5000 || num(row["upi"]) != total {
		t.Fatalf("daily sales %v (closed %v)", row, closed["number"])
	}
	items := ad.must(200, "GET", "/api/v1/admin/reports/item-sales", nil)["rows"].([]any)
	got := map[string]map[string]any{}
	for _, x := range items {
		got[x.(map[string]any)["item"].(string)] = x.(map[string]any)
	}
	if num(got["Masala Dosa"]["qty"]) != 1 || num(got["Masala Dosa"]["gross_revenue"]) != 23000 || num(got["Cola"]["qty"]) != 2 || num(got["Cola"]["voided_qty"]) != 1 {
		t.Fatalf("item sales %v", items)
	}
	vd := ad.must(200, "GET", "/api/v1/admin/reports/voids-discounts", nil)["rows"].([]any)
	if !strings.Contains(fmt.Sprint(vd), "type:void") || !strings.Contains(fmt.Sprint(vd), "amount:5000 approved_by:Meera count:1 staff:Meera type:discount") {
		t.Fatalf("voids and discounts %v", vd)
	}
	tt := ad.must(200, "GET", "/api/v1/admin/reports/table-turns", nil)["rows"].([]any)
	if len(tt) != 2 {
		t.Fatalf("table turns %v", tt)
	}
	ad.must(200, "GET", "/api/v1/admin/reports/prep-times", nil)
	csv := ad.do("GET", "/api/v1/admin/reports/daily-sales?format=csv", nil)
	lines := strings.Split(strings.TrimSpace(string(csv.Body)), "\n")
	if csv.Status != 200 || !strings.HasPrefix(csv.Header.Get("Content-Type"), "text/csv") || len(lines) != 2 ||
		!strings.HasPrefix(lines[0], "day,bills,subtotal") || !strings.Contains(lines[1], fmt.Sprintf(",%d.%02d,", total/100, total%100)) {
		t.Fatalf("CSV %d %q", csv.Status, csv.Body)
	}
	if r := ad.do("GET", "/api/v1/admin/reports/daily-sales?from=2026-12-01&to=2026-11-01", nil); r.Status != 400 {
		t.Fatalf("reversed range: %d", r.Status)
	}
	if r := ad.do("GET", "/api/v1/admin/reports/nope", nil); r.Status != 404 {
		t.Fatalf("unknown report: %d", r.Status)
	}
}

func TestMoveAndMergeTables(t *testing.T) {
	f := newFixture(t)
	w, e := f.waiter, f.e
	kds := e.client("Device " + f.admin.must(201, "POST", "/api/v1/admin/devices", map[string]any{"kind": "kds", "name": "K"})["device_token"].(string))
	tid := func(n string) string { return f.tables[n]["id"].(string) }

	ga := f.guest()
	sa, pinA := f.seat(t, ga, "T1", 2)
	ga.must(200, "PUT", "/api/v1/guest/sessions/"+sa+"/allergies", map[string]any{"allergies": "nuts"})
	ga.must(201, "POST", "/api/v1/guest/sessions/"+sa+"/orders", map[string]any{"items": []any{f.colaLine(1)}, "pin": pinA}, "Idempotency-Key", "a1")
	ga.must(201, "POST", "/api/v1/guest/sessions/"+sa+"/orders", map[string]any{"items": []any{f.colaLine(1)}}, "Idempotency-Key", "a2")

	// ---- Move T1 → T3 (10.5): orders, bill, phones and PIN follow; T1 becomes Empty.
	if r := w.do("POST", "/api/v1/staff/sessions/"+sa+"/move", map[string]any{"table_id": tid("T1")}); r.Status != 409 {
		t.Fatalf("move to own table: %d", r.Status)
	}
	mv := w.must(200, "POST", "/api/v1/staff/sessions/"+sa+"/move", map[string]any{"table_id": tid("T3")})
	if mv["table_number"] != "T3" {
		t.Fatalf("move %v", mv)
	}
	fl := w.must(200, "GET", "/api/v1/staff/floor", nil)
	if !strings.Contains(fmt.Sprint(fl["areas"]), "number:T1 reservation:<nil> session:<nil> state:empty") ||
		!strings.Contains(fmt.Sprint(fl["areas"]), "number:T3") {
		t.Fatalf("floor after move %v", fl["areas"])
	}
	if gv := ga.must(200, "GET", "/api/v1/guest/sessions/"+sa, nil); gv["session"].(map[string]any)["table_number"] != "T3" || len(gv["rounds"].([]any)) != 2 {
		t.Fatalf("guest after move %v", gv["session"])
	}
	// Same PIN, same verified phone: an add-on goes straight through.
	ga.must(201, "POST", "/api/v1/guest/sessions/"+sa+"/orders", map[string]any{"items": []any{f.dosaLine(1)}}, "Idempotency-Key", "a3")
	if sv := w.must(200, "GET", "/api/v1/staff/sessions/"+sa, nil); sv["session"].(map[string]any)["pin"] != pinA {
		t.Fatal("the PIN should follow the session")
	}

	// ---- Merge T2 into T3 (W-35): one bill, rounds renumbered, phones and allergies follow.
	gb := f.guest()
	sb, pinB := f.seat(t, gb, "T2", 3)
	gb.must(200, "PUT", "/api/v1/guest/sessions/"+sb+"/allergies", map[string]any{"allergies": "dairy"})
	gb.must(201, "POST", "/api/v1/guest/sessions/"+sb+"/orders", map[string]any{"items": []any{f.colaLine(2)}, "pin": pinB}, "Idempotency-Key", "b1")
	billA, billB := num(billOf(t, w, sa)["subtotal"]), num(billOf(t, w, sb)["subtotal"])
	bWS := e.ws(gb.authz, "", true)
	bWS.next("ready")

	if r := w.do("POST", "/api/v1/staff/sessions/"+sa+"/merge", map[string]any{"from_session_id": sa}); r.Status != 409 {
		t.Fatalf("merge into itself: %d", r.Status)
	}
	merged := w.must(200, "POST", "/api/v1/staff/sessions/"+sa+"/merge", map[string]any{"from_session_id": sb})
	if merged["allergies"] != "nuts; dairy" || merged["party_size"].(float64) != 5 {
		t.Fatalf("merged session %v", merged)
	}
	ss := w.must(200, "GET", "/api/v1/staff/sessions/"+sa, nil)
	rounds := ss["rounds"].([]any)
	if len(rounds) != 4 || rounds[3].(map[string]any)["round_no"].(float64) != 4 || num(ss["bill"].(map[string]any)["subtotal"]) != billA+billB {
		t.Fatalf("merged rounds/bill: %d rounds, %v", len(rounds), ss["bill"].(map[string]any)["subtotal"])
	}
	if !strings.Contains(fmt.Sprint(w.must(200, "GET", "/api/v1/staff/floor", nil)["areas"]), "number:T2 reservation:<nil> session:<nil> state:empty") {
		t.Fatal("T2 should be Empty after the merge")
	}
	// T2's phone is told to follow, finds the new session, and can order there without a new PIN.
	if ev := bWS.next("subscriptions.changed"); data(ev)["session_id"] != sa {
		t.Fatalf("follow event %v", ev)
	}
	if old := gb.must(200, "GET", "/api/v1/guest/sessions/"+sb, nil); old["merged_into"] != sa {
		t.Fatalf("old session should point at the merged one: %v", old)
	}
	gb.must(201, "POST", "/api/v1/guest/sessions/"+sa+"/orders", map[string]any{"items": []any{f.colaLine(1)}}, "Idempotency-Key", "b2")
	// The kitchen sees every round under T3.
	for _, tk := range kds.must(200, "GET", "/api/v1/kds/tickets", nil)["tickets"].([]any) {
		if tk.(map[string]any)["table_number"] != "T3" {
			t.Fatalf("ticket still on %v", tk.(map[string]any)["table_number"])
		}
	}
	// One bill for both tables.
	due := num(billOf(t, w, sa)["balance"])
	w.must(201, "POST", "/api/v1/staff/sessions/"+sa+"/payments", map[string]any{"method": "cash", "amount": due})
	if c := w.must(200, "POST", "/api/v1/staff/sessions/"+sa+"/close", nil); !strings.HasSuffix(c["number"].(string), "/000001") {
		t.Fatalf("merged bill %v", c["number"])
	}

	// A table that already paid part of its bill can't be merged away.
	gc := f.guest()
	sc, _ := f.seat(t, gc, "T4", 2)
	gd := f.guest()
	sd, pinD := f.seat(t, gd, "T5", 2)
	gd.must(201, "POST", "/api/v1/guest/sessions/"+sd+"/orders", map[string]any{"items": []any{f.colaLine(1)}, "pin": pinD}, "Idempotency-Key", "d1")
	w.must(201, "POST", "/api/v1/staff/sessions/"+sd+"/payments", map[string]any{"method": "cash", "amount": 1000})
	if r := w.do("POST", "/api/v1/staff/sessions/"+sc+"/merge", map[string]any{"from_session_id": sd}); r.Status != 409 || r.errCode(t) != "has_payments" {
		t.Fatalf("merging a part-paid table: %d %s", r.Status, r.Body)
	}
	// Moving onto a booked table is refused.
	if r := w.do("POST", "/api/v1/staff/sessions/"+sc+"/move", map[string]any{"table_id": tid("T5")}); r.Status != 409 {
		t.Fatalf("move onto a booked table: %d", r.Status)
	}
}

func TestCallWaiterAndRequestBill(t *testing.T) {
	f := newFixture(t)
	w, e := f.waiter, f.e
	staffWS := e.ws(w.authz, "", false)
	staffWS.next("ready")
	guest := f.guest()
	sid, pin := f.seat(t, guest, "T1", 2)

	// Only a PIN-verified phone can call (C-42 "verified guest").
	if r := guest.do("POST", "/api/v1/guest/sessions/"+sid+"/service-requests", map[string]any{"kind": "call_waiter"}); r.Status != 403 {
		t.Fatalf("unverified call: %d", r.Status)
	}
	guest.must(201, "POST", "/api/v1/guest/sessions/"+sid+"/orders", map[string]any{"items": []any{f.colaLine(1)}, "pin": pin}, "Idempotency-Key", "c1")

	// Call waiter; a second tap within 60 s is merged.
	first := guest.must(201, "POST", "/api/v1/guest/sessions/"+sid+"/service-requests", map[string]any{"kind": "call_waiter"})
	again := guest.must(200, "POST", "/api/v1/guest/sessions/"+sid+"/service-requests", map[string]any{"kind": "call_waiter"})
	if again["merged"] != true || again["request"].(map[string]any)["id"] != first["request"].(map[string]any)["id"] {
		t.Fatalf("taps within 60 s should merge: %v", again)
	}
	if ev := staffWS.next("service_request.created"); data(ev)["request"].(map[string]any)["kind"] != "call_waiter" {
		t.Fatalf("waiter alert %v", ev)
	}
	fl := w.must(200, "GET", "/api/v1/staff/floor", nil)
	if !strings.Contains(fmt.Sprint(fl["needs_action"]), "kind:call_waiter") || !strings.Contains(fmt.Sprint(fl["areas"]), "call_waiter:1") {
		t.Fatalf("floor should show the call: %v", fl["needs_action"])
	}
	if gv := guest.must(200, "GET", "/api/v1/guest/sessions/"+sid, nil); fmt.Sprint(gv["open_requests"]) != "[call_waiter]" {
		t.Fatalf("guest should see the open call: %v", gv["open_requests"])
	}
	// After 60 s a new tap is a new request.
	if _, err := e.app.DB.Pool.Exec(t.Context(), "UPDATE service_requests SET created_at = now() - interval '61 seconds'"); err != nil {
		t.Fatal(err)
	}
	guest.must(201, "POST", "/api/v1/guest/sessions/"+sid+"/service-requests", map[string]any{"kind": "call_waiter"})
	for _, r := range w.must(200, "GET", "/api/v1/staff/sessions/"+sid, nil)["requests"].([]any) {
		w.must(200, "POST", "/api/v1/staff/service-requests/"+r.(map[string]any)["id"].(string)+"/resolve", nil)
	}
	if fl := w.must(200, "GET", "/api/v1/staff/floor", nil); strings.Contains(fmt.Sprint(fl["needs_action"]), "call_waiter") {
		t.Fatalf("resolved calls should clear: %v", fl["needs_action"])
	}

	// Request bill: guest rounds now wait for the waiter (B-04, see TestRoundApproval); the waiter can resume ordering.
	guest.must(201, "POST", "/api/v1/guest/sessions/"+sid+"/service-requests", map[string]any{"kind": "bill"})
	if fl := w.must(200, "GET", "/api/v1/staff/floor", nil); !strings.Contains(fmt.Sprint(fl["needs_action"]), "kind:bill_requested") {
		t.Fatalf("floor should show the bill request: %v", fl["needs_action"])
	}
	if r := guest.do("POST", "/api/v1/guest/sessions/"+sid+"/orders", map[string]any{"items": []any{f.colaLine(1)}}, "Idempotency-Key", "c2"); r.Status != 202 {
		t.Fatalf("ordering after Request bill should wait for approval: %d %s", r.Status, r.Body)
	}
	w.must(200, "POST", "/api/v1/staff/sessions/"+sid+"/bill-requested", map[string]any{"requested": false})
	if gv := guest.must(200, "GET", "/api/v1/guest/sessions/"+sid, nil); gv["session"].(map[string]any)["status"] != "active" || len(gv["open_requests"].([]any)) != 0 {
		t.Fatalf("after resume %v", gv)
	}
	guest.must(201, "POST", "/api/v1/guest/sessions/"+sid+"/orders", map[string]any{"items": []any{f.colaLine(1)}}, "Idempotency-Key", "c3")
	// The waiter can also request the bill on the table's behalf.
	if s := w.must(200, "POST", "/api/v1/staff/sessions/"+sid+"/bill-requested", map[string]any{"requested": true}); s["status"] != "bill_requested" {
		t.Fatalf("waiter request bill %v", s)
	}
}
