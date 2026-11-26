package app_test

// Phase 3: rolling deploys and restarts during service (PRD 10.1 "zero-downtime rolling deploys;
// WebSocket clients reconnect and replay", 10.5 "backend restarts during service: no confirmed
// order is lost because confirmation commits before any event is sent").

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

// kdsStream follows one kitchen screen across instances the way the KDS app does: on any close it
// reconnects (here: to another instance) with ?since=<last seq> and drops seqs it already applied.
type kdsStream struct {
	t     *testing.T
	e     *env
	auth  string
	ws    *wsClient
	last  int64
	seen  map[string]int // order id → times applied
	order []int64
}

func (k *kdsStream) connect(base string) {
	q := ""
	if k.last > 0 {
		q = fmt.Sprintf("?since=%d", k.last)
	}
	k.ws = k.e.wsTo(base, k.auth, q, false)
}

// drain applies messages until the socket closes or idle passes without anything new.
func (k *kdsStream) drain(idle time.Duration) (closed bool) {
	for {
		select {
		case m, ok := <-k.ws.msgs:
			if !ok {
				return true
			}
			seq, _ := m["seq"].(float64)
			if m["type"] == "ready" || m["type"] == "pong" {
				if int64(seq) > k.last {
					k.last = int64(seq)
				}
				continue
			}
			if int64(seq) <= k.last {
				continue // already applied
			}
			k.last = int64(seq)
			k.order = append(k.order, int64(seq))
			if m["type"] == "order.confirmed" {
				k.seen[data(m)["id"].(string)]++
			}
		case <-time.After(idle):
			return false
		}
	}
}

func TestRollingRestartLosesNothing(t *testing.T) {
	f := newFixture(t)
	e := f.e
	b, c := e.newInstance(), e.newInstance()
	a := e.srv.URL

	// The kitchen screen is on instance B; orders go to instance A (multi-instance fan-out).
	kdsDev := f.admin.must(201, "POST", "/api/v1/admin/devices", map[string]any{"kind": "kds", "name": "Kitchen"})
	k := &kdsStream{t: t, e: e, auth: "Device " + kdsDev["device_token"].(string), seen: map[string]int{}}
	k.connect(b.srv.URL)
	k.drain(200 * time.Millisecond)

	guest := f.guest()
	sid, pin := f.seat(t, guest, "T1", 2)
	waiterC := f.waiter.on(c.srv.URL)

	var confirmed []string
	place := func(i int, base string) {
		key := fmt.Sprintf("rolling-%d", i)
		body := map[string]any{"items": []any{f.colaLine(1)}, "pin": pin}
		for attempt := 0; attempt < 2; attempt++ {
			r, err := tryDo(guest.on(base), "POST", "/api/v1/guest/sessions/"+sid+"/orders", body, "Idempotency-Key", key)
			if err == nil && (r.Status == 201 || r.Status == 200) {
				confirmed = append(confirmed, r.json(t)["order"].(map[string]any)["id"].(string))
				return
			}
			// Instance gone mid-request: retry the same order, same key, on a healthy instance.
			base = c.srv.URL
		}
		t.Fatalf("order %d could not be placed", i)
	}

	for i := 0; i < 5; i++ {
		place(i, a)
	}
	if k.drain(500*time.Millisecond) || len(k.seen) != 5 {
		t.Fatalf("KDS on instance B saw %d of 5 orders placed on A", len(k.seen))
	}

	// Rolling deploy, step 1: B stops. Its kitchen screen gets "going away" while orders keep coming.
	b.stop()
	if !k.drain(2 * time.Second) {
		t.Fatal("KDS socket on the stopped instance should close")
	}
	for i := 5; i < 10; i++ {
		place(i, a) // the kitchen is offline for these
	}
	k.connect(c.srv.URL) // reconnect elsewhere and replay from the cursor
	k.drain(500 * time.Millisecond)

	// Step 2: A (taking the orders) stops mid-service; phones retry on C with the same keys.
	e.srv.CloseClientConnections()
	e.srv.Close()
	for i := 10; i < 15; i++ {
		place(i, a)
	}
	k.drain(500 * time.Millisecond)

	// Every confirmed order reached the kitchen exactly once, in seq order, with no duplicate orders.
	if len(confirmed) != 15 {
		t.Fatalf("confirmed %d of 15", len(confirmed))
	}
	for _, id := range confirmed {
		if k.seen[id] != 1 {
			t.Fatalf("order %s reached the KDS %d times", id, k.seen[id])
		}
	}
	for i := 1; i < len(k.order); i++ {
		if k.order[i] <= k.order[i-1] {
			t.Fatalf("events out of order: %v", k.order)
		}
	}
	ss := waiterC.must(200, "GET", "/api/v1/staff/sessions/"+sid, nil)
	if n := len(ss["rounds"].([]any)); n != 15 {
		t.Fatalf("session has %d rounds, want 15 (no duplicates from retries)", n)
	}
}

func tryDo(c *client, method, path string, body any, hdr ...string) (resp, error) {
	return c.doErr(method, path, body, hdr...)
}

// Staff training mode: a separate training outlet mirrors the live menu and floor; practice never
// reaches the live kitchen, floor or bill numbers, and a reset cuts the old trainees off.
func TestTrainingMode(t *testing.T) {
	f := newFixture(t)
	e, ad := f.e, f.admin
	liveKDS := f.admin.must(201, "POST", "/api/v1/admin/devices", map[string]any{"kind": "kds", "name": "Live kitchen"})
	liveKitchen := e.client("Device " + liveKDS["device_token"].(string))
	liveWS := e.ws(liveKitchen.authz, "", false)
	liveWS.next("ready")

	if r := ad.do("GET", "/api/v1/admin/training", nil); r.Status != 404 {
		t.Fatalf("no training outlet yet: %d", r.Status)
	}
	info := ad.must(201, "POST", "/api/v1/admin/training/reset", nil)
	trainID := info["outlet_id"].(string)
	if len(info["tables"].([]any)) != 5 || info["kds_token"] == nil || info["waiter"].(map[string]any)["pin"] == nil {
		t.Fatalf("reset info %v", info)
	}
	if cur := ad.must(200, "GET", "/api/v1/admin/training", nil); cur["outlet_id"] != trainID || cur["kds_token"] != nil || cur["waiter"].(map[string]any)["pin"] != nil {
		t.Fatalf("current training outlet must not repeat secrets: %v", cur)
	}
	// The login screen finds it; the live outlet is still "the" outlet for everything else.
	if tl := e.client("").must(200, "GET", "/api/v1/staff/auth/training", nil); tl["outlet_id"] != trainID {
		t.Fatalf("training lookup %v", tl)
	}
	if gd := e.client("").must(201, "POST", "/api/v1/guest/devices", nil); gd["outlet_id"] == trainID {
		t.Fatal("a guest without a QR code must land in the live outlet")
	}

	// A trainee waiter practises a full meal on a training table.
	login := func(who string) *client {
		w := info[who].(map[string]any)
		l := e.client("").must(200, "POST", "/api/v1/staff/auth/login", map[string]any{"outlet_id": trainID, "phone": w["phone"], "pin": w["pin"]})
		return e.client("Bearer " + l["access_token"].(string))
	}
	trainee := login("waiter")
	if o := trainee.must(200, "GET", "/api/v1/outlet", nil); o["training"] != true {
		t.Fatalf("trainee should see training mode: %v", o)
	}
	if o := f.waiter.must(200, "GET", "/api/v1/outlet", nil); o["training"] != false {
		t.Fatalf("live staff must not see training mode: %v", o)
	}
	qr := strings.TrimPrefix(info["tables"].([]any)[0].(map[string]any)["qr_url"].(string), "https://order.example.test/t/")
	gd := e.client("").must(201, "POST", "/api/v1/guest/devices", map[string]any{"qr_code": qr})
	if gd["outlet_id"] != trainID {
		t.Fatal("a training table's QR code must lead to the training outlet")
	}
	guest := e.client("Device " + gd["device_token"].(string))
	sr := guest.must(201, "POST", "/api/v1/guest/seat-requests", map[string]any{"qr_code": qr, "party_size": 2})
	seated := trainee.must(200, "POST", "/api/v1/staff/seat-requests/"+sr["id"].(string)+"/confirm", nil)
	sid, pin := seated["session"].(map[string]any)["id"].(string), seated["session"].(map[string]any)["pin"].(string)
	menu := guest.must(200, "GET", "/api/v1/menu", nil)
	var cola map[string]any
	for _, c := range menu["categories"].([]any) {
		for _, it := range c.(map[string]any)["items"].([]any) {
			if it.(map[string]any)["name"] == "Cola" {
				cola = it.(map[string]any)
			}
		}
	}
	if cola == nil || cola["id"] == f.cola["id"] {
		t.Fatal("the training menu should be a copy with its own ids")
	}
	guest.must(201, "POST", "/api/v1/guest/sessions/"+sid+"/orders", map[string]any{"items": []any{
		map[string]any{"menu_item_id": cola["id"], "qty": 1, "price_version": cola["price_version"]}}, "pin": pin}, "Idempotency-Key", "train-1")

	// The live kitchen never hears of it; the training kitchen screen does.
	liveWS.quiet("order.confirmed", 300*time.Millisecond)
	if b := liveKitchen.must(200, "GET", "/api/v1/kds/tickets", nil); len(b["tickets"].([]any)) != 0 {
		t.Fatal("practice order reached the live kitchen")
	}
	trainKDS := e.client("Device " + info["kds_token"].(string))
	if b := trainKDS.must(200, "GET", "/api/v1/kds/tickets", nil); len(b["tickets"].([]any)) != 1 {
		t.Fatalf("training kitchen should show the practice ticket: %v", b)
	}

	// Practice bills have their own numbers and say so; the live counter is untouched.
	trainee.must(201, "POST", "/api/v1/staff/sessions/"+sid+"/payments", map[string]any{"method": "cash", "amount": 10600})
	closed := trainee.must(200, "POST", "/api/v1/staff/sessions/"+sid+"/close", nil)
	if closed["training"] != true || !strings.HasSuffix(closed["number"].(string), "/000001") {
		t.Fatalf("training bill %v", closed)
	}
	walk := f.waiter.must(200, "PATCH", "/api/v1/staff/tables/"+f.tables["T1"]["id"].(string)+"/state", map[string]any{"state": "booked", "version": 1, "party_size": 2})
	live := f.waiter.must(200, "POST", "/api/v1/staff/sessions/"+walk["session"].(map[string]any)["id"].(string)+"/close", nil)
	if !strings.HasSuffix(live["number"].(string), "/000001") || live["training"] != nil {
		t.Fatalf("live numbering must be independent of training: %v", live)
	}

	// Reset: a fresh training outlet; the old trainee, device and outlet stop working.
	again := ad.must(201, "POST", "/api/v1/admin/training/reset", nil)
	if again["outlet_id"] == trainID {
		t.Fatal("reset should create a new training outlet")
	}
	if r := trainee.do("GET", "/api/v1/staff/me", nil); r.Status != 401 {
		t.Fatalf("old trainee still signed in: %d", r.Status)
	}
	if r := trainKDS.do("GET", "/api/v1/kds/tickets", nil); r.Status != 401 {
		t.Fatalf("old training KDS still works: %d", r.Status)
	}
	old := info["waiter"].(map[string]any)
	if r := e.client("").do("POST", "/api/v1/staff/auth/login", map[string]any{"outlet_id": trainID, "phone": old["phone"], "pin": old["pin"]}); r.Status != 400 {
		t.Fatalf("login to the archived training outlet: %d %s", r.Status, r.Body)
	}
	if tl := e.client("").must(200, "GET", "/api/v1/staff/auth/training", nil); tl["outlet_id"] != again["outlet_id"] {
		t.Fatal("login lookup should point at the new training outlet")
	}
}

// The cached guest menu never hides a change: immediately on the instance that made it, and on
// other instances as soon as the event arrives (before the event reaches any client).
func TestMenuCacheInvalidation(t *testing.T) {
	f := newFixture(t)
	e := f.e
	b := e.newInstance()
	guest := f.guest()
	onB := guest.on(b.srv.URL)
	available := func(c *client) bool {
		m := c.must(200, "GET", "/api/v1/menu", nil)
		for _, cat := range m["categories"].([]any) {
			for _, it := range cat.(map[string]any)["items"].([]any) {
				if it.(map[string]any)["id"] == f.cola["id"] {
					return it.(map[string]any)["available"].(bool)
				}
			}
		}
		t.Fatal("cola missing from the menu")
		return false
	}
	// Warm both caches.
	if !available(guest) || !available(onB) {
		t.Fatal("cola should start available")
	}
	// The guest on B watches live events and reloads the menu when one arrives, like the app does.
	bWS := e.wsTo(b.srv.URL, guest.authz, "", false)
	bWS.next("ready")
	f.waiter.must(200, "PATCH", "/api/v1/staff/menu-items/"+f.cola["id"].(string)+"/availability", map[string]any{"available": false})
	if available(guest) {
		t.Fatal("same instance served a stale menu right after the write")
	}
	bWS.next("menu_item.availability_changed")
	if available(onB) {
		t.Fatal("another instance served a stale menu after the event reached its client")
	}
}
