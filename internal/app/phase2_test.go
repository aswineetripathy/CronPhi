package app_test

// Phase 2 exit criterion: "Full meal from QR scan to paid bill with add-ons", plus the kitchen,
// void, recall, payment and closing rules (PRD sections 4, 7, 8, W-31..W-43).

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/aswineetripathy/cronphi/internal/billing"
)

func ticketFor(t *testing.T, board map[string]any, orderID string) map[string]any {
	t.Helper()
	for _, x := range board["tickets"].([]any) {
		if x.(map[string]any)["order_id"] == orderID {
			return x.(map[string]any)
		}
	}
	return nil
}

func itemIDs(order map[string]any) []string {
	var ids []string
	for _, it := range order["items"].([]any) {
		ids = append(ids, it.(map[string]any)["id"].(string))
	}
	return ids
}

func TestFullMealEndToEnd(t *testing.T) {
	f := newFixture(t)
	e, waiter := f.e, f.waiter
	ctx := context.Background()
	staffWS := e.ws(waiter.authz, "", false)
	staffWS.next("ready")
	kdsDev := f.admin.must(201, "POST", "/api/v1/admin/devices", map[string]any{"kind": "kds", "name": "Kitchen"})
	kds := e.client("Device " + kdsDev["device_token"].(string))
	kdsWS := e.ws(kds.authz, "", false)
	kdsWS.next("ready")
	mgr := f.admin.must(201, "POST", "/api/v1/admin/staff", map[string]any{"name": "Meera", "phone": "+919800000077", "roles": []string{"manager"}})
	mgrID, mgrPIN := mgr["staff"].(map[string]any)["id"].(string), mgr["secrets"].(map[string]any)["pin"].(string)

	// The kitchen screen checks in; the waiter's floor shows it on line (10.5).
	kds.must(204, "POST", "/api/v1/kds/heartbeat", nil)
	if fl := waiter.must(200, "GET", "/api/v1/staff/floor", nil); fl["kitchen"].(map[string]any)["online"] != true {
		t.Fatalf("kitchen should be online: %v", fl["kitchen"])
	}

	// ---- QR scan → seated → round 1 with allergies.
	guest := f.guest()
	sid, pin := f.seat(t, guest, "T1", 2)
	guest.must(200, "PUT", "/api/v1/guest/sessions/"+sid+"/allergies", map[string]any{"allergies": "peanuts"})
	r1 := guest.must(201, "POST", "/api/v1/guest/sessions/"+sid+"/orders",
		map[string]any{"items": []any{f.dosaLine(1), f.colaLine(1)}, "pin": pin}, "Idempotency-Key", "r1")["order"].(map[string]any)
	r1ID := r1["id"].(string)
	dosaItem, colaItem := itemIDs(r1)[0], itemIDs(r1)[1]
	if ev := kdsWS.next("order.confirmed"); data(ev)["allergies"] != "peanuts" {
		t.Fatalf("kitchen ticket event %v", ev)
	}

	// ---- KDS board: New column, allergy band, timer target = slowest item (K-01, K-02, K-05).
	board := kds.must(200, "GET", "/api/v1/kds/tickets", nil)
	tk := ticketFor(t, board, r1ID)
	if tk == nil || tk["column"] != "new" || tk["table_number"] != "T1" || tk["round_no"].(float64) != 1 || tk["needs_ack"] != true ||
		tk["allergies"] != "peanuts" || tk["target_minutes"].(float64) != 15 || tk["party_size"].(float64) != 2 {
		t.Fatalf("ticket %v", tk)
	}

	// Start is refused until the allergy is acknowledged (K-03).
	r := kds.do("POST", "/api/v1/kds/order-items/status", map[string]any{"item_ids": []string{dosaItem}, "status": "preparing"})
	if r.Status != 409 || r.errCode(t) != "allergy_ack_required" {
		t.Fatalf("start before ack: %d %s", r.Status, r.Body)
	}
	kds.must(204, "POST", "/api/v1/kds/orders/"+r1ID+"/ack-allergy", nil)
	staffWS.next("order.allergy_acknowledged")

	// Done straight from Sent is not a listed transition (section 4) → 409.
	r = kds.do("POST", "/api/v1/kds/order-items/status", map[string]any{"item_ids": []string{dosaItem}, "status": "ready"})
	if r.Status != 409 || r.errCode(t) != "invalid_transition" {
		t.Fatalf("sent → ready: %d %s", r.Status, r.Body)
	}
	// Start all (K-04); a double tap is harmless.
	kds.must(204, "POST", "/api/v1/kds/order-items/status", map[string]any{"item_ids": []string{dosaItem, colaItem}, "status": "preparing"})
	kds.must(204, "POST", "/api/v1/kds/order-items/status", map[string]any{"item_ids": []string{dosaItem, colaItem}, "status": "preparing"})
	if tk := ticketFor(t, kds.must(200, "GET", "/api/v1/kds/tickets", nil), r1ID); tk["column"] != "preparing" {
		t.Fatalf("column after start: %v", tk["column"])
	}
	if gs := guest.must(200, "GET", "/api/v1/guest/sessions/"+sid, nil); !strings.Contains(fmt.Sprint(gs["rounds"]), "status:preparing") {
		t.Fatalf("guest should see Preparing: %v", gs["rounds"])
	}

	// ---- Done → waiter alerted (W-31), floor badge and needs-action (W-02, W-03).
	kds.must(204, "POST", "/api/v1/kds/order-items/status", map[string]any{"item_ids": []string{dosaItem}, "status": "ready"})
	for {
		ev := staffWS.next("order_item.status_changed")
		if data(ev)["status"] == "ready" {
			if fmt.Sprint(data(ev)["items"]) != "[1 × Masala Dosa]" || data(ev)["table_number"] != "T1" {
				t.Fatalf("ready alert %v", ev)
			}
			break
		}
	}
	fl := waiter.must(200, "GET", "/api/v1/staff/floor", nil)
	if !strings.Contains(fmt.Sprint(fl["needs_action"]), "items_ready") || !strings.Contains(fmt.Sprint(fl["areas"]), "ready_items:1") {
		t.Fatalf("floor should show 1 ready item: %v", fl["needs_action"])
	}
	// Served (W-31); serving something still cooking is refused.
	r = waiter.do("POST", "/api/v1/staff/order-items/serve", map[string]any{"item_ids": []string{dosaItem, colaItem}})
	if r.Status != 409 {
		t.Fatalf("serving a preparing item: %d", r.Status)
	}
	waiter.must(204, "POST", "/api/v1/staff/order-items/serve", map[string]any{"item_ids": []string{dosaItem}})
	kds.must(204, "POST", "/api/v1/kds/order-items/status", map[string]any{"item_ids": []string{colaItem}, "status": "ready"})
	waiter.must(204, "POST", "/api/v1/staff/order-items/serve", map[string]any{"item_ids": []string{colaItem}})
	staffWS.next("order.completed")
	if tk := ticketFor(t, kds.must(200, "GET", "/api/v1/kds/tickets", nil), r1ID); tk["column"] != "done" || tk["done_at"] == nil {
		t.Fatalf("round 1 should be in Done: %v", tk)
	}

	// ---- Add-on round 2 linked to round 1 on the KDS (K-06).
	r2 := guest.must(201, "POST", "/api/v1/guest/sessions/"+sid+"/orders",
		map[string]any{"items": []any{f.colaLine(2), f.dosaLine(1, f.small)}}, "Idempotency-Key", "r2")["order"].(map[string]any)
	r2ID := r2["id"].(string)
	r2Cola, r2Dosa := itemIDs(r2)[0], itemIDs(r2)[1]
	tk = ticketFor(t, kds.must(200, "GET", "/api/v1/kds/tickets", nil), r2ID)
	if tk["add_on"] != true || tk["follows_order_id"] != r1ID {
		t.Fatalf("add-on ticket %v", tk)
	}
	kds.must(204, "POST", "/api/v1/kds/orders/"+r2ID+"/ack-allergy", nil)

	// ---- A NEW ALLERGY after sending re-flags open tickets for acknowledgement (10.5).
	guest.must(200, "PUT", "/api/v1/guest/sessions/"+sid+"/allergies", map[string]any{"allergies": "peanuts, sesame"})
	kdsWS.next("order.allergy_changed")
	board = kds.must(200, "GET", "/api/v1/kds/tickets", nil)
	if tk := ticketFor(t, board, r2ID); tk["needs_ack"] != true || tk["new_allergy"] != true || tk["allergies"] != "peanuts, sesame" {
		t.Fatalf("open ticket should need a fresh ack: %v", tk)
	}
	if tk := ticketFor(t, board, r1ID); tk["needs_ack"] != false || tk["allergies"] != "peanuts" {
		t.Fatalf("finished round must keep its snapshot: %v", tk)
	}
	kds.must(204, "POST", "/api/v1/kds/orders/"+r2ID+"/ack-allergy", nil)

	// ---- Voids (W-33): Sent by a waiter; Preparing needs a manager's PIN.
	r = waiter.do("POST", "/api/v1/staff/order-items/"+r2Cola+"/void", map[string]any{})
	if r.Status != 400 {
		t.Fatalf("void without reason: %d", r.Status)
	}
	waiter.must(204, "POST", "/api/v1/staff/order-items/"+r2Cola+"/void", map[string]any{"reason": "Guest changed mind"})
	if ev := kdsWS.next("order_item.voided"); data(ev)["reason"] != "Guest changed mind" || data(ev)["name"] != "Cola" {
		t.Fatalf("KDS VOID alert %v", ev)
	}
	kds.must(204, "POST", "/api/v1/kds/order-items/status", map[string]any{"item_ids": []string{r2Dosa}, "status": "preparing"})
	r = waiter.do("POST", "/api/v1/staff/order-items/"+r2Dosa+"/void", map[string]any{"reason": "Too slow"})
	if r.Status != 403 || r.errCode(t) != "manager_approval_required" {
		t.Fatalf("void while cooking without approval: %d %s", r.Status, r.Body)
	}
	wrongPIN := fmt.Sprintf("%06d", (atoi(mgrPIN)+1)%1000000)
	r = waiter.do("POST", "/api/v1/staff/order-items/"+r2Dosa+"/void", map[string]any{"reason": "Too slow", "approver_id": mgrID, "approver_pin": wrongPIN})
	if r.Status != 403 || r.errCode(t) != "approval_failed" {
		t.Fatalf("wrong manager PIN: %d %s", r.Status, r.Body)
	}
	waiter.must(204, "POST", "/api/v1/staff/order-items/"+r2Dosa+"/void", map[string]any{"reason": "Too slow", "approver_id": mgrID, "approver_pin": mgrPIN})
	var approvedBy string
	if err := e.app.DB.Pool.QueryRow(ctx, "SELECT void_approved_by::text FROM order_items WHERE id = $1", r2Dosa).Scan(&approvedBy); err != nil || approvedBy != mgrID {
		t.Fatalf("void_approved_by %q %v", approvedBy, err)
	}
	// Voided items stay on the ticket struck through for 60 s, then go; a fully voided ticket too (K-07).
	tk = ticketFor(t, kds.must(200, "GET", "/api/v1/kds/tickets", nil), r2ID)
	if tk["column"] != "voided" || !strings.Contains(fmt.Sprint(tk["items"]), "void_reason:Too slow") {
		t.Fatalf("voided ticket %v", tk)
	}
	if _, err := e.app.DB.Pool.Exec(ctx, "UPDATE order_items SET voided_at = now() - interval '61 seconds' WHERE order_id = $1", r2ID); err != nil {
		t.Fatal(err)
	}
	if tk := ticketFor(t, kds.must(200, "GET", "/api/v1/kds/tickets", nil), r2ID); tk != nil {
		t.Fatalf("fully voided ticket should be gone after 60 s: %v", tk)
	}
	// Served items can't be voided directly (dish sent back → recall first).
	if r := waiter.do("POST", "/api/v1/staff/order-items/"+dosaItem+"/void", map[string]any{"reason": "x"}); r.Status != 409 {
		t.Fatalf("void served: %d", r.Status)
	}

	// ---- Recall (K-08): the dish is sent back; waiter and guest are told; reason logged.
	recall := kds.must(200, "GET", "/api/v1/kds/tickets?view=recall", nil)
	if tk := ticketFor(t, recall, r1ID); tk == nil {
		t.Fatalf("round 1 should be in the recall list: %v", recall)
	}
	if r := kds.do("POST", "/api/v1/kds/orders/"+r1ID+"/recall", map[string]any{"reason": ""}); r.Status != 400 {
		t.Fatalf("recall without reason: %d", r.Status)
	}
	kds.must(204, "POST", "/api/v1/kds/orders/"+r1ID+"/recall", map[string]any{"reason": "Dosa sent back cold", "item_ids": []string{dosaItem}})
	if ev := staffWS.next("order.recalled"); data(ev)["reason"] != "Dosa sent back cold" {
		t.Fatalf("recall event %v", ev)
	}
	kds.must(204, "POST", "/api/v1/kds/order-items/status", map[string]any{"item_ids": []string{dosaItem}, "status": "ready"})
	waiter.must(204, "POST", "/api/v1/staff/order-items/serve", map[string]any{"item_ids": []string{dosaItem}})

	// ---- Bill: voids at ₹0; 230 + 90 = 320 → food 11.50, drinks 16.20 → 347.70 → ₹348 (8.1).
	ss := waiter.must(200, "GET", "/api/v1/staff/sessions/"+sid, nil)
	bill := ss["bill"].(map[string]any)
	if bill["subtotal"].(float64) != 32000 || bill["grand_total"].(float64) != 34800 || bill["balance"].(float64) != 34800 {
		t.Fatalf("bill %v", bill)
	}
	if strings.Count(fmt.Sprint(bill["lines"]), "voided:true") != 2 {
		t.Fatalf("voided lines must stay on the bill at 0: %v", bill["lines"])
	}
	if r := waiter.do("GET", "/api/v1/staff/sessions/"+sid+"/bill.pdf", nil); r.Status != 200 || !strings.HasPrefix(string(r.Body), "%PDF") {
		t.Fatalf("print running bill: %d", r.Status)
	}

	// ---- Closing rules (W-43): an unsettled bill needs a manager and a reason.
	if r := waiter.do("POST", "/api/v1/staff/sessions/"+sid+"/close", nil); r.Status != 400 {
		t.Fatalf("close unpaid without reason: %d %s", r.Status, r.Body)
	}
	if r := waiter.do("POST", "/api/v1/staff/sessions/"+sid+"/close", map[string]any{"reason": "walkout"}); r.Status != 403 {
		t.Fatalf("waiter closing unpaid: %d", r.Status)
	}

	// ---- Payments (W-42): partial, never more than the balance, then nothing due.
	if r := waiter.do("POST", "/api/v1/staff/sessions/"+sid+"/payments", map[string]any{"method": "cash", "amount": 40000}); r.Status != 422 || r.errCode(t) != "overpayment" {
		t.Fatalf("overpayment: %d %s", r.Status, r.Body)
	}
	if r := waiter.do("POST", "/api/v1/staff/sessions/"+sid+"/payments", map[string]any{"method": "bitcoin", "amount": 100}); r.Status != 400 {
		t.Fatalf("bad method: %d", r.Status)
	}
	p1 := waiter.must(201, "POST", "/api/v1/staff/sessions/"+sid+"/payments", map[string]any{"method": "cash", "amount": 20000}, "Idempotency-Key", "pay-1")
	again := waiter.do("POST", "/api/v1/staff/sessions/"+sid+"/payments", map[string]any{"method": "cash", "amount": 20000}, "Idempotency-Key", "pay-1")
	if again.Header.Get("Idempotent-Replayed") != "true" {
		t.Fatal("a retried payment must not be recorded twice")
	}
	if p1["bill"].(map[string]any)["balance"].(float64) != 14800 {
		t.Fatalf("after partial payment %v", p1["bill"])
	}
	waiter.must(201, "POST", "/api/v1/staff/sessions/"+sid+"/payments", map[string]any{"method": "upi", "amount": 14800, "reference": "UPI-REF-1"})
	if r := waiter.do("POST", "/api/v1/staff/sessions/"+sid+"/payments", map[string]any{"method": "cash", "amount": 1}); r.Status != 409 || r.errCode(t) != "nothing_due" {
		t.Fatalf("payment on a settled bill: %d %s", r.Status, r.Body)
	}

	// ---- Close: bill number, table Empty, PIN dead, phones get the final bill (W-43, C-43, 8.1).
	gWS := e.ws(guest.authz, "", true)
	gWS.next("ready")
	closed := waiter.must(200, "POST", "/api/v1/staff/sessions/"+sid+"/close", nil)
	fy := billing.FinancialYear(time.Now().In(mustLoc(t, "Asia/Kolkata")))
	if closed["number"] != fy+"/000001" || closed["final"] != true || closed["unpaid"] != false || closed["allergies"] != "peanuts, sesame" {
		t.Fatalf("closed bill %v", closed)
	}
	if ev := gWS.next("session.closed"); data(ev)["bill_number"] != fy+"/000001" {
		t.Fatalf("guest close event %v", ev)
	}
	staffWS.next("session.closed")
	if r := waiter.do("POST", "/api/v1/staff/sessions/"+sid+"/close", nil); r.Status != 409 {
		t.Fatalf("double close: %d", r.Status)
	}
	final := guest.must(200, "GET", "/api/v1/guest/sessions/"+sid+"/bill", nil)
	if final["number"] != fy+"/000001" || final["allergies"] != nil || final["bill"].(map[string]any)["grand_total"].(float64) != 34800 {
		t.Fatalf("guest final bill %v", final)
	}
	if r := guest.do("GET", "/api/v1/guest/sessions/"+sid+"/bill.pdf", nil); r.Status != 200 || !strings.HasPrefix(string(r.Body), "%PDF") {
		t.Fatalf("guest PDF: %d", r.Status)
	}
	if gv := guest.must(200, "GET", "/api/v1/guest/sessions/"+sid, nil); gv["session"].(map[string]any)["status"] != "closed" || gv["session"].(map[string]any)["allergies"] != nil {
		t.Fatalf("closed session must not show allergies to guests: %v", gv["session"])
	}
	// Nowhere in the guest's view, including each round's own snapshot (10.2); staff still see it.
	if r := guest.do("GET", "/api/v1/guest/sessions/"+sid, nil); r.Status != 200 || strings.Contains(string(r.Body), "peanuts") {
		t.Fatalf("closed session leaks allergy text to the guest: %d %s", r.Status, r.Body)
	}
	if r := waiter.do("GET", "/api/v1/staff/sessions/"+sid, nil); r.Status != 200 || !strings.Contains(string(r.Body), "peanuts") {
		t.Fatalf("staff lost the allergy on a closed session: %d", r.Status)
	}
	if r := f.guest().do("GET", "/api/v1/guest/sessions/"+sid+"/bill", nil); r.Status != 404 {
		t.Fatalf("a phone that wasn't at the table read the bill: %d", r.Status)
	}
	if r := guest.do("POST", "/api/v1/guest/sessions/"+sid+"/orders", map[string]any{"items": []any{f.colaLine(1)}}, "Idempotency-Key", "late"); r.Status != 409 {
		t.Fatalf("ordering on a closed session: %d", r.Status)
	}
	if tbl := waiter.must(200, "GET", "/api/v1/staff/floor", nil); !strings.Contains(fmt.Sprint(tbl["areas"]), "number:T1 reservation:<nil> session:<nil> state:empty") {
		t.Fatalf("T1 should be Empty with no session: %v", tbl["areas"])
	}
	if ss := waiter.must(200, "GET", "/api/v1/staff/sessions/"+sid, nil); ss["bill_number"] != fy+"/000001" || len(ss["payments"].([]any)) != 2 {
		t.Fatalf("staff view after close %v", ss)
	}

	// ---- Immutability (8.1 rule 8): bills and payments can't change; only the allergy purge may.
	if _, err := e.app.DB.Pool.Exec(ctx, "UPDATE bills SET grand_total = 1"); err == nil {
		t.Fatal("bill was updated")
	}
	if _, err := e.app.DB.Pool.Exec(ctx, "DELETE FROM payments"); err == nil {
		t.Fatal("payment was deleted")
	}
	if _, err := e.app.DB.Pool.Exec(ctx, "UPDATE bills SET snapshot = snapshot - 'allergies' WHERE session_id = $1", sid); err != nil {
		t.Fatalf("allergy purge must be allowed: %v", err)
	}

	// ---- Walkout (10.5): a manager closes an unpaid bill with a reason; kept as unpaid.
	walk := waiter.must(200, "PATCH", "/api/v1/staff/tables/"+f.tables["T2"]["id"].(string)+"/state", map[string]any{"state": "booked", "version": 1, "party_size": 2})
	wsid := walk["session"].(map[string]any)["id"].(string)
	waiter.must(201, "POST", "/api/v1/staff/sessions/"+wsid+"/orders", map[string]any{"items": []any{f.colaLine(1)}}, "Idempotency-Key", "w1")
	wc := waiter.must(200, "POST", "/api/v1/staff/sessions/"+wsid+"/close", map[string]any{"reason": "walkout", "approver_id": mgrID, "approver_pin": mgrPIN})
	if wc["number"] != fy+"/000002" || wc["unpaid"] != true || wc["close_reason"] != "walkout" || wc["closed_by"] != mgrID {
		t.Fatalf("walkout close %v", wc)
	}
}

func mustLoc(t *testing.T, name string) *time.Location {
	l, err := time.LoadLocation(name)
	if err != nil {
		t.Fatal(err)
	}
	return l
}

// Bill numbers are sequential per outlet per financial year with no gaps, even when tables close
// at the same moment (8.1 rule 8).
func TestBillNumbersAreGapless(t *testing.T) {
	f := newFixture(t)
	var sids []string
	for _, n := range []string{"T1", "T2", "T3", "T4", "T5"} {
		r := f.waiter.must(200, "PATCH", "/api/v1/staff/tables/"+f.tables[n]["id"].(string)+"/state", map[string]any{"state": "booked", "version": 1, "party_size": 2})
		sids = append(sids, r["session"].(map[string]any)["id"].(string))
	}
	// One session can't be closed (unsettled, no manager): its failed attempt must not burn a number.
	f.waiter.must(201, "POST", "/api/v1/staff/sessions/"+sids[0]+"/orders", map[string]any{"items": []any{f.colaLine(1)}}, "Idempotency-Key", "k")
	var mu sync.Mutex
	i := 0
	statuses := parallel(len(sids), func() resp {
		mu.Lock()
		sid := sids[i]
		i++
		mu.Unlock()
		return f.waiter.do("POST", "/api/v1/staff/sessions/"+sid+"/close", nil)
	})
	if count(statuses, 200) != 4 {
		t.Fatalf("closes: %v", statuses)
	}
	rows, err := f.e.app.DB.Pool.Query(context.Background(), "SELECT bill_no FROM bills ORDER BY bill_no")
	if err != nil {
		t.Fatal(err)
	}
	var got []int64
	for rows.Next() {
		var n int64
		if err := rows.Scan(&n); err != nil {
			t.Fatal(err)
		}
		got = append(got, n)
	}
	if fmt.Sprint(got) != "[1 2 3 4]" {
		t.Fatalf("bill numbers %v, want [1 2 3 4]", got)
	}
}
