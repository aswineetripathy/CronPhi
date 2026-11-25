package app_test

import (
	"context"
	"sync"
	"testing"
)

// parallel runs fn n times at once and returns the HTTP statuses.
func parallel(n int, fn func() resp) []int {
	var wg sync.WaitGroup
	out := make([]int, n)
	start := make(chan struct{})
	for i := range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			out[i] = fn().Status
		}()
	}
	close(start)
	wg.Wait()
	return out
}

func count(xs []int, v int) int {
	n := 0
	for _, x := range xs {
		if x == v {
			n++
		}
	}
	return n
}

func TestConcurrency(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()

	// Two waiters confirm two groups' requests for the same Empty table at the same moment (9.6):
	// exactly one session opens; the other is told the table is booked.
	g1, g2 := f.guest(), f.guest()
	r1 := g1.must(201, "POST", "/api/v1/guest/seat-requests", map[string]any{"qr_code": f.tables["T1"]["qr_code"], "party_size": 2})
	r2 := g2.must(201, "POST", "/api/v1/guest/seat-requests", map[string]any{"qr_code": f.tables["T1"]["qr_code"], "party_size": 2})
	ids := []string{r1["id"].(string), r2["id"].(string)}
	var mu sync.Mutex
	i := 0
	statuses := parallel(2, func() resp {
		mu.Lock()
		id := ids[i]
		i++
		mu.Unlock()
		return f.waiter.do("POST", "/api/v1/staff/seat-requests/"+id+"/confirm", nil)
	})
	if count(statuses, 200) != 1 || count(statuses, 409) != 1 {
		t.Fatalf("concurrent confirms: %v", statuses)
	}
	var open int
	if err := f.e.app.DB.Pool.QueryRow(ctx, "SELECT count(*) FROM table_sessions WHERE table_id = $1 AND status <> 'closed'", f.tables["T1"]["id"]).Scan(&open); err != nil || open != 1 {
		t.Fatalf("open sessions on T1: %d %v", open, err)
	}

	// Many tables open at once: every PIN is unique among open sessions.
	var reqs []string
	for _, n := range []string{"T2", "T3", "T4", "T5"} {
		g := f.guest()
		reqs = append(reqs, g.must(201, "POST", "/api/v1/guest/seat-requests", map[string]any{"qr_code": f.tables[n]["qr_code"], "party_size": 2})["id"].(string))
	}
	i = 0
	statuses = parallel(len(reqs), func() resp {
		mu.Lock()
		id := reqs[i]
		i++
		mu.Unlock()
		return f.waiter.do("POST", "/api/v1/staff/seat-requests/"+id+"/confirm", nil)
	})
	if count(statuses, 200) != len(reqs) {
		t.Fatalf("parallel seatings: %v", statuses)
	}
	var dup int
	if err := f.e.app.DB.Pool.QueryRow(ctx,
		"SELECT count(*) - count(DISTINCT pin_lookup) FROM table_sessions WHERE status <> 'closed'").Scan(&dup); err != nil || dup != 0 {
		t.Fatalf("duplicate open PINs: %d %v", dup, err)
	}

	// Double tap / network retry of Place order (C-30): ten identical submissions, one order.
	sid, pin := f.seatOpenSession(t, g1, g2)
	cart := map[string]any{"items": []any{f.colaLine(1)}, "pin": pin}
	statuses = parallel(10, func() resp {
		return g1.do("POST", "/api/v1/guest/sessions/"+sid+"/orders", cart, "Idempotency-Key", "double-tap")
	})
	if count(statuses, 201) != 1 || count(statuses, 200) != 9 {
		t.Fatalf("double tap statuses: %v", statuses)
	}
	var orders, items int
	if err := f.e.app.DB.Pool.QueryRow(ctx, "SELECT count(*) FROM orders WHERE session_id = $1", sid).Scan(&orders); err != nil || orders != 1 {
		t.Fatalf("orders after double tap: %d %v", orders, err)
	}
	if err := f.e.app.DB.Pool.QueryRow(ctx, "SELECT count(*) FROM order_items oi JOIN orders o ON o.id = oi.order_id WHERE o.session_id = $1", sid).Scan(&items); err != nil || items != 1 {
		t.Fatalf("items after double tap: %d %v", items, err)
	}

	// Rounds from several devices at once get distinct, gapless round numbers.
	g2.must(201, "POST", "/api/v1/guest/sessions/"+sid+"/orders", map[string]any{"items": []any{f.colaLine(1)}, "pin": pin}, "Idempotency-Key", "g2-verify")
	keys := []string{"a", "b", "c", "d", "e", "f"}
	i = 0
	statuses = parallel(len(keys), func() resp {
		mu.Lock()
		k := keys[i]
		dev := g1
		if i%2 == 1 {
			dev = g2
		}
		i++
		mu.Unlock()
		return dev.do("POST", "/api/v1/guest/sessions/"+sid+"/orders", map[string]any{"items": []any{f.colaLine(1)}}, "Idempotency-Key", k)
	})
	if count(statuses, 201) != len(keys) {
		t.Fatalf("parallel rounds: %v", statuses)
	}
	var maxRound, distinct int
	if err := f.e.app.DB.Pool.QueryRow(ctx, "SELECT max(round_no), count(DISTINCT round_no) FROM orders WHERE session_id = $1", sid).Scan(&maxRound, &distinct); err != nil ||
		maxRound != 2+len(keys) || distinct != 2+len(keys) {
		t.Fatalf("rounds: max %d distinct %d err %v", maxRound, distinct, err)
	}
}

// seatOpenSession returns T1's session (seated above) with g1 and g2 joined.
func (f *fixture) seatOpenSession(t *testing.T, gs ...*client) (string, string) {
	t.Helper()
	tv := gs[0].must(200, "GET", "/api/v1/guest/tables/"+f.tables["T1"]["qr_code"].(string), nil)
	sid := tv["session_id"].(string)
	for _, g := range gs {
		g.must(200, "POST", "/api/v1/guest/sessions/"+sid+"/join", nil)
	}
	pin := f.waiter.must(200, "GET", "/api/v1/staff/sessions/"+sid, nil)["session"].(map[string]any)["pin"].(string)
	return sid, pin
}
