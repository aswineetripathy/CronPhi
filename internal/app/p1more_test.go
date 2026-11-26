package app_test

// Remaining P1: round approval after Request bill (B-04), dietary tags (C-24), table assignment
// and the "My tables" data (W-36, W-04), the audit log viewer (A-08) and two kitchen screens in
// sync (K-11).

import (
	"fmt"
	"slices"
	"strings"
	"testing"
)

func statuses(orders []any) []string {
	var out []string
	for _, o := range orders {
		out = append(out, o.(map[string]any)["status"].(string))
	}
	return out
}

func kdsTickets(t *testing.T, kds *client) []any {
	t.Helper()
	return kds.must(200, "GET", "/api/v1/kds/tickets", nil)["tickets"].([]any)
}

func TestRoundApprovalAfterRequestBill(t *testing.T) {
	f := newFixture(t)
	w, e := f.waiter, f.e
	kds := e.client("Device " + f.admin.must(201, "POST", "/api/v1/admin/devices", map[string]any{"kind": "kds", "name": "K"})["device_token"].(string))
	guest := f.guest()
	sid, pin := f.seat(t, guest, "T1", 2)
	guest.must(201, "POST", "/api/v1/guest/sessions/"+sid+"/orders", map[string]any{"items": []any{f.colaLine(1)}, "pin": pin}, "Idempotency-Key", "r1")
	guest.must(201, "POST", "/api/v1/guest/sessions/"+sid+"/service-requests", map[string]any{"kind": "bill"})
	before := num(billOf(t, w, sid)["subtotal"])
	gWS := e.ws(guest.authz, "", true)
	gWS.next("ready")
	staffWS := e.ws(w.authz, "", false)
	staffWS.next("ready")

	// A round after Request bill waits: not in the kitchen, not on the bill (B-04).
	r := guest.do("POST", "/api/v1/guest/sessions/"+sid+"/orders", map[string]any{"items": []any{f.dosaLine(1)}}, "Idempotency-Key", "r2")
	if r.Status != 202 || r.json(t)["status"] != "awaiting_approval" {
		t.Fatalf("round after Request bill: %d %s", r.Status, r.Body)
	}
	waiting := r.json(t)["order"].(map[string]any)
	if waiting["status"] != "pending_approval" || waiting["round_no"] != nil {
		t.Fatalf("waiting round %v", waiting)
	}
	if again := guest.do("POST", "/api/v1/guest/sessions/"+sid+"/orders", map[string]any{"items": []any{f.dosaLine(1)}}, "Idempotency-Key", "r2"); again.Status != 202 || again.json(t)["replayed"] != true {
		t.Fatalf("a retry should replay: %d %s", again.Status, again.Body)
	}
	if ev := staffWS.next("order.pending_approval"); data(ev)["id"] != waiting["id"] {
		t.Fatalf("waiter alert %v", ev)
	}
	if num(billOf(t, w, sid)["subtotal"]) != before || len(kdsTickets(t, kds)) != 1 {
		t.Fatal("a waiting round must not reach the bill or the kitchen")
	}
	ss := w.must(200, "GET", "/api/v1/staff/sessions/"+sid, nil)
	if len(ss["awaiting_approval"].([]any)) != 1 {
		t.Fatalf("waiter should see it: %v", ss["awaiting_approval"])
	}
	fl := w.must(200, "GET", "/api/v1/staff/floor", nil)
	if !strings.Contains(fmt.Sprint(fl["needs_action"]), "kind:round_approval") || !strings.Contains(fmt.Sprint(fl["areas"]), "awaiting_approval:1") {
		t.Fatalf("floor should flag it: %v", fl["needs_action"])
	}
	if gv := guest.must(200, "GET", "/api/v1/guest/sessions/"+sid, nil); fmt.Sprint(statuses(gv["my_pending"].([]any))) != "[pending_approval]" {
		t.Fatalf("guest should see it waiting: %v", gv["my_pending"])
	}

	// Approve: it becomes round 2, on the bill and in the kitchen; the guest's screen updates.
	ap := w.must(200, "POST", "/api/v1/staff/orders/"+waiting["id"].(string)+"/approve", nil)
	if ap["round_no"].(float64) != 2 || ap["status"] != "confirmed" || ap["items"].([]any)[0].(map[string]any)["status"] != "sent" {
		t.Fatalf("approved %v", ap)
	}
	if ev := gWS.next("order.confirmed"); data(ev)["id"] != waiting["id"] {
		t.Fatalf("guest update %v", ev)
	}
	if num(billOf(t, w, sid)["subtotal"]) != before+23000 || len(kdsTickets(t, kds)) != 2 {
		t.Fatal("the approved round should be on the bill and in the kitchen")
	}
	if r := w.do("POST", "/api/v1/staff/orders/"+waiting["id"].(string)+"/approve", nil); r.Status != 409 || r.errCode(t) != "not_awaiting_approval" {
		t.Fatalf("approving twice: %d %s", r.Status, r.Body)
	}

	// Reject, with a reason the guest sees; a retry of the same order says so.
	r3 := guest.must(202, "POST", "/api/v1/guest/sessions/"+sid+"/orders", map[string]any{"items": []any{f.colaLine(2)}}, "Idempotency-Key", "r3")
	id3 := r3["order"].(map[string]any)["id"].(string)
	w.must(204, "POST", "/api/v1/staff/orders/"+id3+"/reject", map[string]any{"reason": "Kitchen is closing"})
	if ev := gWS.next("order.rejected"); data(ev)["reason"] != "Kitchen is closing" {
		t.Fatalf("guest told %v", ev)
	}
	gv := guest.must(200, "GET", "/api/v1/guest/sessions/"+sid, nil)
	mine := gv["my_pending"].([]any)
	if len(mine) != 1 || mine[0].(map[string]any)["status"] != "rejected" || mine[0].(map[string]any)["reject_reason"] != "Kitchen is closing" {
		t.Fatalf("guest should see the decline: %v", mine)
	}
	if r := guest.do("POST", "/api/v1/guest/sessions/"+sid+"/orders", map[string]any{"items": []any{f.colaLine(2)}}, "Idempotency-Key", "r3"); r.Status != 409 || r.errCode(t) != "round_rejected" {
		t.Fatalf("retrying a declined order: %d %s", r.Status, r.Body)
	}

	// A dish taken off the menu meanwhile can't be approved.
	r4 := guest.must(202, "POST", "/api/v1/guest/sessions/"+sid+"/orders", map[string]any{"items": []any{f.colaLine(1)}}, "Idempotency-Key", "r4")
	id4 := r4["order"].(map[string]any)["id"].(string)
	f.admin.must(200, "PATCH", "/api/v1/admin/menu/items/"+f.cola["id"].(string), map[string]any{"available": false})
	if r := w.do("POST", "/api/v1/staff/orders/"+id4+"/approve", nil); r.Status != 409 || r.errCode(t) != "items_unavailable" || !strings.Contains(string(r.Body), "Cola") {
		t.Fatalf("approving an 86'd dish: %d %s", r.Status, r.Body)
	}
	f.admin.must(200, "PATCH", "/api/v1/admin/menu/items/"+f.cola["id"].(string), map[string]any{"available": true})

	// A new phone at the table still enters the PIN first, then waits for approval too.
	g2 := f.guest()
	g2.must(200, "POST", "/api/v1/guest/sessions/"+sid+"/join", nil)
	if r := g2.do("POST", "/api/v1/guest/sessions/"+sid+"/orders", map[string]any{"items": []any{f.dosaLine(1)}}, "Idempotency-Key", "p1"); r.Status != 202 || r.json(t)["status"] != "pin_required" {
		t.Fatalf("unverified phone: %d %s", r.Status, r.Body)
	}
	if r := g2.do("POST", "/api/v1/guest/sessions/"+sid+"/orders", map[string]any{"items": []any{f.dosaLine(1)}, "pin": pin}, "Idempotency-Key", "p1"); r.Status != 202 || r.json(t)["status"] != "awaiting_approval" {
		t.Fatalf("after the PIN it should wait for approval: %d %s", r.Status, r.Body)
	}

	// The waiter's own orders go straight through.
	if r := w.do("POST", "/api/v1/staff/sessions/"+sid+"/orders", map[string]any{"items": []any{map[string]any{"menu_item_id": f.cola["id"], "qty": 1}}}, "Idempotency-Key", "w1"); r.Status != 201 {
		t.Fatalf("waiter order after Request bill: %d %s", r.Status, r.Body)
	}

	// Closing the table drops rounds still waiting.
	w.must(201, "POST", "/api/v1/staff/sessions/"+sid+"/payments", map[string]any{"method": "cash", "amount": num(billOf(t, w, sid)["balance"])})
	w.must(200, "POST", "/api/v1/staff/sessions/"+sid+"/close", nil)
	var left int
	if err := e.app.DB.Pool.QueryRow(t.Context(), "SELECT count(*) FROM orders WHERE session_id = $1 AND status = 'pending_approval'", sid).Scan(&left); err != nil || left != 0 {
		t.Fatalf("waiting rounds after close: %d %v", left, err)
	}
}

func TestDietaryTags(t *testing.T) {
	f := newFixture(t)
	w := f.waiter
	kds := f.e.client("Device " + f.admin.must(201, "POST", "/api/v1/admin/devices", map[string]any{"kind": "kds", "name": "K"})["device_token"].(string))
	guest := f.guest()
	sid, pin := f.seat(t, guest, "T1", 2)

	// The outlet's tags come with the menu (C-24); defaults until an admin changes them.
	if m := guest.must(200, "GET", "/api/v1/menu", nil); fmt.Sprint(m["dietary_tags"]) != "[Jain No onion No garlic No egg]" {
		t.Fatalf("menu tags %v", m["dietary_tags"])
	}
	line := f.dosaLine(1)
	line["tags"] = []string{"jain", "No garlic", "Jain"}
	ord := guest.must(201, "POST", "/api/v1/guest/sessions/"+sid+"/orders",
		map[string]any{"items": []any{line, f.colaLine(1)}, "tags": []string{"no egg"}, "pin": pin}, "Idempotency-Key", "t1")["order"].(map[string]any)
	it := ord["items"].([]any)
	if fmt.Sprint(ord["tags"]) != "[No egg]" || fmt.Sprint(it[0].(map[string]any)["tags"]) != "[Jain No garlic]" || fmt.Sprint(it[1].(map[string]any)["tags"]) != "[]" {
		t.Fatalf("tags in the outlet's spelling, without repeats: %v / %v", ord["tags"], it)
	}
	tk := kdsTickets(t, kds)[0].(map[string]any)
	if fmt.Sprint(tk["tags"]) != "[No egg]" || fmt.Sprint(tk["items"].([]any)[0].(map[string]any)["tags"]) != "[Jain No garlic]" {
		t.Fatalf("the kitchen should see them: %v", tk)
	}
	if r := w.must(200, "GET", "/api/v1/staff/sessions/"+sid, nil)["rounds"].([]any)[0].(map[string]any); fmt.Sprint(r["tags"]) != "[No egg]" {
		t.Fatalf("waiter view %v", r["tags"])
	}

	// Unknown tags are refused, on a line or on the round.
	bad := f.colaLine(1)
	bad["tags"] = []string{"Keto"}
	r := guest.do("POST", "/api/v1/guest/sessions/"+sid+"/orders", map[string]any{"items": []any{bad}}, "Idempotency-Key", "t2")
	if r.Status != 422 || !strings.Contains(string(r.Body), `"reason":"invalid_tags"`) {
		t.Fatalf("unknown line tag: %d %s", r.Status, r.Body)
	}
	if r := guest.do("POST", "/api/v1/guest/sessions/"+sid+"/orders", map[string]any{"items": []any{f.colaLine(1)}, "tags": []string{"Keto"}}, "Idempotency-Key", "t3"); r.Status != 400 {
		t.Fatalf("unknown round tag: %d %s", r.Status, r.Body)
	}

	// An admin edits the list; open menus see it at once, and the old copy on orders stays.
	if r := f.admin.do("PATCH", "/api/v1/admin/settings", map[string]any{"settings": map[string]any{"dietary_tags": []string{"Jain", "jain"}}}); r.Status != 400 {
		t.Fatalf("duplicate tags: %d", r.Status)
	}
	f.admin.must(200, "PATCH", "/api/v1/admin/settings", map[string]any{"settings": map[string]any{"dietary_tags": []string{"Jain", " Satvik "}}})
	if m := guest.must(200, "GET", "/api/v1/menu", nil); fmt.Sprint(m["dietary_tags"]) != "[Jain Satvik]" {
		t.Fatalf("menu after the change %v", m["dietary_tags"])
	}
	if r := guest.do("POST", "/api/v1/guest/sessions/"+sid+"/orders", map[string]any{"items": []any{f.colaLine(1)}, "tags": []string{"No egg"}}, "Idempotency-Key", "t4"); r.Status != 400 {
		t.Fatalf("a removed tag: %d", r.Status)
	}
	if tk := kdsTickets(t, kds)[0].(map[string]any); fmt.Sprint(tk["tags"]) != "[No egg]" {
		t.Fatalf("existing orders keep their tags: %v", tk["tags"])
	}
}

func TestTableAssignment(t *testing.T) {
	f := newFixture(t)
	w := f.waiter
	mgrID, _, mgr := f.manager(t)
	tid := func(n string) string { return f.tables[n]["id"].(string) }
	assignedTo := func(c *client) map[string]string {
		out := map[string]string{}
		for _, a := range c.must(200, "GET", "/api/v1/staff/floor", nil)["areas"].([]any) {
			for _, tt := range a.(map[string]any)["tables"].([]any) {
				tile := tt.(map[string]any)
				if s, ok := tile["assigned_to"].(map[string]any); ok {
					out[tile["number"].(string)] = s["name"].(string)
				}
			}
		}
		return out
	}
	staff := w.must(200, "GET", "/api/v1/staff/floor-staff", nil)["staff"].([]any)
	if !strings.Contains(fmt.Sprint(staff), "name:Ravi") || !strings.Contains(fmt.Sprint(staff), "name:Meera") {
		t.Fatalf("floor staff %v", staff)
	}
	ws := f.e.ws(mgr.authz, "", false)
	ws.next("ready")

	// A waiter takes tables for themselves (W-36); the floor shows it (W-04's "My tables").
	w.must(204, "POST", "/api/v1/staff/assignments", map[string]any{"table_ids": []string{tid("T1"), tid("T2")}, "staff_id": f.waiterID})
	if ev := ws.next("tables.assigned"); data(ev)["staff_name"] != "Ravi" {
		t.Fatalf("live update %v", ev)
	}
	if a := assignedTo(w); fmt.Sprint(a) != "map[T1:Ravi T2:Ravi]" {
		t.Fatalf("assigned %v", a)
	}
	// …but can't assign someone else, or take or drop a colleague's table.
	if r := w.do("POST", "/api/v1/staff/assignments", map[string]any{"table_ids": []string{tid("T3")}, "staff_id": mgrID}); r.Status != 403 {
		t.Fatalf("waiter assigning a colleague: %d", r.Status)
	}
	mgr.must(204, "POST", "/api/v1/staff/assignments", map[string]any{"table_ids": []string{tid("T2"), tid("T3")}, "staff_id": mgrID})
	if r := w.do("POST", "/api/v1/staff/assignments", map[string]any{"table_ids": []string{tid("T2")}, "staff_id": nil}); r.Status != 409 || r.errCode(t) != "assigned_to_other" {
		t.Fatalf("waiter dropping a colleague's table: %d %s", r.Status, r.Body)
	}
	if r := w.do("POST", "/api/v1/staff/assignments", map[string]any{"table_ids": []string{tid("T3")}, "staff_id": f.waiterID}); r.Status != 409 {
		t.Fatalf("waiter taking a colleague's table: %d", r.Status)
	}
	w.must(204, "POST", "/api/v1/staff/assignments", map[string]any{"table_ids": []string{tid("T1")}, "staff_id": nil})
	if a := assignedTo(w); fmt.Sprint(a) != "map[T2:Meera T3:Meera]" {
		t.Fatalf("after changes %v", a)
	}
	// Only waiters and managers can be assigned; unknown tables are refused.
	chef := f.admin.must(201, "POST", "/api/v1/admin/staff", map[string]any{"name": "Chef", "phone": "+919800000055", "roles": []string{"chef"}})
	if r := mgr.do("POST", "/api/v1/staff/assignments", map[string]any{"table_ids": []string{tid("T4")}, "staff_id": chef["staff"].(map[string]any)["id"]}); r.Status != 400 {
		t.Fatalf("assigning a chef: %d", r.Status)
	}
	if r := mgr.do("POST", "/api/v1/staff/assignments", map[string]any{"table_ids": []string{"00000000-0000-7000-8000-000000000000"}, "staff_id": mgrID}); r.Status != 404 {
		t.Fatalf("unknown table: %d", r.Status)
	}
	// New shift: a manager clears everything.
	if r := w.do("POST", "/api/v1/staff/assignments/clear", nil); r.Status != 403 {
		t.Fatalf("waiter clearing: %d", r.Status)
	}
	if c := mgr.must(200, "POST", "/api/v1/staff/assignments/clear", nil); c["cleared"].(float64) != 2 || len(assignedTo(w)) != 0 {
		t.Fatalf("clear %v", c)
	}
}

func TestAuditLogViewer(t *testing.T) {
	f := newFixture(t)
	w, ad := f.waiter, f.admin
	guest := f.guest()
	sid, pin := f.seat(t, guest, "T1", 2)
	ord := guest.must(201, "POST", "/api/v1/guest/sessions/"+sid+"/orders", map[string]any{"items": []any{f.colaLine(1)}, "pin": pin}, "Idempotency-Key", "a1")
	w.must(204, "POST", "/api/v1/staff/order-items/"+itemIDs(ord["order"].(map[string]any))[0]+"/void", map[string]any{"reason": "Spilled"})
	w.must(204, "POST", "/api/v1/staff/assignments", map[string]any{"table_ids": []string{f.tables["T2"]["id"].(string)}, "staff_id": f.waiterID})

	page := func(q string) map[string]any { return ad.must(200, "GET", "/api/v1/admin/audit"+q, nil) }
	all := page("")["entries"].([]any)
	var actions []string
	for _, e := range all {
		actions = append(actions, e.(map[string]any)["action"].(string))
	}
	for _, a := range []string{"session.opened", "order.confirmed", "order_item.voided", "table.assigned", "staff.login"} {
		if !slices.Contains(actions, a) {
			t.Fatalf("missing %s in %v", a, actions)
		}
	}
	// Newest first, with who did it and on which table.
	if all[0].(map[string]any)["action"] != "table.assigned" {
		t.Fatalf("newest first: %v", actions)
	}
	for _, e := range all {
		m := e.(map[string]any)
		if m["action"] == "order_item.voided" && (m["table_number"] != "T1" || m["actor"].(map[string]any)["name"] != "Ravi") {
			t.Fatalf("void entry %v", m)
		}
	}
	// By table: everything that happened at T1 and nothing else.
	t1 := page("?table_id=" + f.tables["T1"]["id"].(string))["entries"].([]any)
	got := map[string]bool{}
	for _, e := range t1 {
		m := e.(map[string]any)
		if m["table_number"] != "T1" {
			t.Fatalf("table filter leaked %v", m)
		}
		got[m["action"].(string)] = true
	}
	if !got["session.opened"] || !got["order.confirmed"] || !got["order_item.voided"] || !got["seat_request.created"] {
		t.Fatalf("T1 history %v", got)
	}
	// By staff, by action (exact or a whole family), by date.
	for _, e := range page("?staff_id=" + f.waiterID)["entries"].([]any) {
		if a := e.(map[string]any)["actor"].(map[string]any); a["id"] != f.waiterID {
			t.Fatalf("staff filter leaked %v", a)
		}
	}
	if v := page("?action=order_item.voided")["entries"].([]any); len(v) != 1 {
		t.Fatalf("exact action %v", v)
	}
	for _, e := range page("?action=session.")["entries"].([]any) {
		if !strings.HasPrefix(e.(map[string]any)["action"].(string), "session.") {
			t.Fatal("action prefix leaked")
		}
	}
	if v := page("?from=2020-01-01&to=2020-01-02")["entries"].([]any); len(v) != 0 {
		t.Fatalf("an old day should be empty: %d", len(v))
	}
	if acts := ad.must(200, "GET", "/api/v1/admin/audit/actions", nil)["actions"].([]any); !slices.Contains(acts, any("order_item.voided")) {
		t.Fatalf("actions %v", acts)
	}

	// Pages of 100: no gaps, no repeats.
	for i := range 110 {
		staff := any(nil)
		if i%2 == 0 {
			staff = f.waiterID
		}
		w.must(204, "POST", "/api/v1/staff/assignments", map[string]any{"table_ids": []string{f.tables["T3"]["id"].(string)}, "staff_id": staff})
	}
	p1 := page("?action=table.assigned")
	p2 := page("?action=table.assigned&before=" + p1["next"].(string))
	if len(p1["entries"].([]any)) != 100 || len(p2["entries"].([]any)) != 11 || p2["next"] != nil {
		t.Fatalf("paging %d + %d, next %v", len(p1["entries"].([]any)), len(p2["entries"].([]any)), p2["next"])
	}
	seen := map[string]bool{}
	for _, e := range append(p1["entries"].([]any), p2["entries"].([]any)...) {
		id := e.(map[string]any)["id"].(string)
		if seen[id] {
			t.Fatal("an entry appeared on two pages")
		}
		seen[id] = true
	}
	for _, bad := range []string{"?from=yesterday", "?from=2026-11-02&to=2026-11-01", "?before=nonsense", "?table_id=nope"} {
		if r := ad.do("GET", "/api/v1/admin/audit"+bad, nil); r.Status != 400 {
			t.Fatalf("%s: %d", bad, r.Status)
		}
	}
}

func TestTwoKitchenScreensStayInSync(t *testing.T) {
	f := newFixture(t)
	e := f.e
	tok := func(name string) string {
		return "Device " + f.admin.must(201, "POST", "/api/v1/admin/devices", map[string]any{"kind": "kds", "name": name})["device_token"].(string)
	}
	a, b := e.client(tok("Pass")), e.client(tok("Grill"))
	wsA, wsB := e.ws(a.authz, "", false), e.ws(b.authz, "", false)
	wsA.next("ready")
	wsB.next("ready")
	guest := f.guest()
	sid, pin := f.seat(t, guest, "T1", 2)
	ord := guest.must(201, "POST", "/api/v1/guest/sessions/"+sid+"/orders", map[string]any{"items": []any{f.dosaLine(1), f.colaLine(1)}, "pin": pin}, "Idempotency-Key", "k1")
	oid := ord["order"].(map[string]any)["id"]
	// Every item, drinks included, goes to every kitchen screen (K-11).
	for _, ws := range []*wsClient{wsA, wsB} {
		if ev := ws.next("order.confirmed"); data(ev)["id"] != oid || len(data(ev)["items"].([]any)) != 2 {
			t.Fatalf("ticket %v", ev)
		}
	}
	// One screen starts the dosa; the other sees it at once, and both boards agree.
	dosa := itemIDs(ord["order"].(map[string]any))[0]
	a.must(204, "POST", "/api/v1/kds/order-items/status", map[string]any{"item_ids": []string{dosa}, "status": "preparing"})
	if ev := wsB.next("order_item.status_changed"); data(ev)["status"] != "preparing" {
		t.Fatalf("other screen %v", ev)
	}
	ta, tb := kdsTickets(t, a), kdsTickets(t, b)
	if fmt.Sprint(ta) != fmt.Sprint(tb) || ta[0].(map[string]any)["column"] != "preparing" {
		t.Fatalf("boards differ:\n%v\n%v", ta, tb)
	}
}

func TestTablesInNaturalOrder(t *testing.T) {
	f := newFixture(t)
	area := f.tables["T1"]["area_id"]
	for _, n := range []string{"T10", "T2a", "Bar", "t11", "T9"} {
		f.admin.must(201, "POST", "/api/v1/admin/tables", map[string]any{"number": n, "area_id": area, "capacity": 2})
	}
	var got []string
	for _, tt := range f.waiter.must(200, "GET", "/api/v1/staff/floor", nil)["areas"].([]any)[0].(map[string]any)["tables"].([]any) {
		got = append(got, tt.(map[string]any)["number"].(string))
	}
	if want := "[Bar T1 T2 T2a T3 T4 T5 T9 T10 t11]"; fmt.Sprint(got) != want {
		t.Fatalf("floor order %v, want %s", got, want)
	}
	var picker []string
	for _, tt := range f.guest().must(200, "GET", "/api/v1/guest/tables", nil)["areas"].([]any)[0].(map[string]any)["tables"].([]any) {
		picker = append(picker, tt.(map[string]any)["number"].(string))
	}
	if fmt.Sprint(picker) != fmt.Sprint(got) {
		t.Fatalf("guest picker order %v", picker)
	}
}

func TestKitchenDropsClosedTables(t *testing.T) {
	f := newFixture(t)
	w := f.waiter
	kds := f.e.client("Device " + f.admin.must(201, "POST", "/api/v1/admin/devices", map[string]any{"kind": "kds", "name": "K"})["device_token"].(string))
	ws := f.e.ws(kds.authz, "", false)
	ws.next("ready")
	board := func(view string) []any {
		return kds.must(200, "GET", "/api/v1/kds/tickets"+view, nil)["tickets"].([]any)
	}
	// T1: one round done (in the Done column), one still new; T2 stays open throughout.
	g1 := f.guest()
	s1, p1 := f.seat(t, g1, "T1", 2)
	o1 := g1.must(201, "POST", "/api/v1/guest/sessions/"+s1+"/orders", map[string]any{"items": []any{f.colaLine(1)}, "pin": p1}, "Idempotency-Key", "k1")
	kds.must(204, "POST", "/api/v1/kds/order-items/status", map[string]any{"item_ids": itemIDs(o1["order"].(map[string]any)), "status": "preparing"})
	kds.must(204, "POST", "/api/v1/kds/order-items/status", map[string]any{"item_ids": itemIDs(o1["order"].(map[string]any)), "status": "ready"})
	o2 := g1.must(201, "POST", "/api/v1/guest/sessions/"+s1+"/orders", map[string]any{"items": []any{f.colaLine(1)}}, "Idempotency-Key", "k2")
	g2 := f.guest()
	s2, p2 := f.seat(t, g2, "T2", 2)
	g2.must(201, "POST", "/api/v1/guest/sessions/"+s2+"/orders", map[string]any{"items": []any{f.colaLine(1)}, "pin": p2}, "Idempotency-Key", "k3")
	cols := map[string]string{}
	for _, tk := range board("") {
		m := tk.(map[string]any)
		cols[fmt.Sprintf("%s/%v", m["table_number"], m["round_no"])] = m["column"].(string)
	}
	if fmt.Sprint(cols) != "map[T1/1:done T1/2:new T2/1:new]" {
		t.Fatalf("before closing %v", cols)
	}
	if len(board("?view=recall")) != 1 {
		t.Fatal("the done ticket should be recallable while the table is open")
	}

	// T1 pays and closes: every T1 ticket leaves the kitchen screen at once, live.
	w.must(201, "POST", "/api/v1/staff/sessions/"+s1+"/payments", map[string]any{"method": "cash", "amount": num(billOf(t, w, s1)["balance"])})
	w.must(200, "POST", "/api/v1/staff/sessions/"+s1+"/close", nil)
	if ev := ws.next("session.closed"); data(ev)["session_id"] != s1 {
		t.Fatalf("the kitchen should hear about the close: %v", ev)
	}
	left := board("")
	if len(left) != 1 || left[0].(map[string]any)["table_number"] != "T2" {
		t.Fatalf("after closing T1 the board should show only T2: %v", left)
	}
	if r := board("?view=recall"); len(r) != 0 {
		t.Fatalf("a closed table's tickets can't be recalled: %v", r)
	}
	// A kitchen screen that hadn't refreshed can't act on them either.
	if r := kds.do("POST", "/api/v1/kds/order-items/status", map[string]any{"item_ids": itemIDs(o2["order"].(map[string]any)), "status": "preparing"}); r.Status != 409 || r.errCode(t) != "session_closed" {
		t.Fatalf("start on a closed table: %d %s", r.Status, r.Body)
	}
}

func TestWalkInCannotSkipAWaitingGuest(t *testing.T) {
	f := newFixture(t)
	w := f.waiter
	state := func(table string, body map[string]any) resp {
		fl := w.must(200, "GET", "/api/v1/staff/floor", nil)
		for _, a := range fl["areas"].([]any) {
			for _, tt := range a.(map[string]any)["tables"].([]any) {
				if tile := tt.(map[string]any); tile["number"] == table {
					body["version"] = tile["version"]
				}
			}
		}
		return w.do("PATCH", "/api/v1/staff/tables/"+f.tables[table]["id"].(string)+"/state", body)
	}
	// A guest at T1 asks for the table from their phone.
	g := f.guest()
	req := g.must(201, "POST", "/api/v1/guest/seat-requests", map[string]any{"qr_code": f.tables["T1"]["qr_code"], "party_size": 2})
	// Seating a walk-in there instead is refused: it would strand the guest on the waiting screen.
	if r := state("T1", map[string]any{"state": "booked", "party_size": 2}); r.Status != 409 || r.errCode(t) != "seat_request_pending" ||
		!strings.Contains(string(r.Body), "T1") {
		t.Fatalf("walk-in over a waiting guest: %d %s", r.Status, r.Body)
	}
	// Confirming the guest's own request still works, and their phone is in the session.
	res := w.must(200, "POST", "/api/v1/staff/seat-requests/"+req["id"].(string)+"/confirm", map[string]any{})
	sid := res["session"].(map[string]any)["id"].(string)
	if s := g.must(200, "GET", "/api/v1/guest/seat-requests/"+req["id"].(string), nil); s["status"] != "confirmed" || s["session_id"] != sid {
		t.Fatalf("guest's request %v", s)
	}
	g.must(200, "GET", "/api/v1/guest/sessions/"+sid, nil)
	// At T2 the waiter rejects the request first; then a walk-in can be seated.
	g2 := f.guest()
	req2 := g2.must(201, "POST", "/api/v1/guest/seat-requests", map[string]any{"qr_code": f.tables["T2"]["qr_code"], "party_size": 4})
	w.must(200, "POST", "/api/v1/staff/seat-requests/"+req2["id"].(string)+"/reject", map[string]any{"reason": "Table is being cleaned"})
	if r := state("T2", map[string]any{"state": "booked", "party_size": 3}); r.Status != 200 {
		t.Fatalf("walk-in after rejecting: %d %s", r.Status, r.Body)
	}
}
