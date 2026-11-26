// Command loadtest simulates a full dinner service against a running server and checks the
// PRD 10.1 targets: order confirmed → shown on every KDS within p95 2 s / p99 5 s, API p95 under
// 300 ms, at 100 tables, 600 guest phones, 20 waiter devices and 6 kitchen screens, with no
// confirmed order missing from any kitchen screen.
//
// It needs an empty outlet (fresh bootstrap) and its admin credentials:
//
//	loadtest -base http://127.0.0.1:18282 -admin-email owner@load.test -admin-password … -totp-secret …
//
// Every simulated device behaves like the real apps: guests reload their session view on live
// events, waiters refresh the floor and serve ready food, kitchen screens reload the board on events
// and one chef acknowledges allergies and moves tickets through Start and Done.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"math/rand/v2"
	"net/http"
	"os"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"

	"github.com/aswineetripathy/cronphi/internal/platform/crypto"
)

type config struct {
	base, wsBase                    string
	adminEmail, adminPass, totp     string
	tables, phonesPerTable, waiters int
	kds                             int
	duration                        time.Duration
	orderEvery                      time.Duration // mean time between a phone's rounds
	p95KDS, p99KDS, p95API          time.Duration
}

func main() {
	var c config
	flag.StringVar(&c.base, "base", "http://127.0.0.1:18282", "server base URL")
	flag.StringVar(&c.adminEmail, "admin-email", "", "bootstrap admin email")
	flag.StringVar(&c.adminPass, "admin-password", "", "bootstrap admin password")
	flag.StringVar(&c.totp, "totp-secret", "", "bootstrap admin TOTP secret")
	flag.IntVar(&c.tables, "tables", 100, "tables")
	flag.IntVar(&c.phonesPerTable, "phones", 6, "guest phones per table")
	flag.IntVar(&c.waiters, "waiters", 20, "waiter devices")
	flag.IntVar(&c.kds, "kds", 6, "kitchen screens")
	flag.DurationVar(&c.duration, "duration", 3*time.Minute, "length of the service after everyone is seated")
	flag.DurationVar(&c.orderEvery, "order-every", 75*time.Second, "mean time between rounds per phone")
	flag.DurationVar(&c.p95KDS, "p95-kds", 2*time.Second, "target: order → KDS p95")
	flag.DurationVar(&c.p99KDS, "p99-kds", 5*time.Second, "target: order → KDS p99")
	flag.DurationVar(&c.p95API, "p95-api", 300*time.Millisecond, "target: API p95")
	flag.Parse()
	c.wsBase = "ws" + strings.TrimPrefix(c.base, "http")
	if c.adminEmail == "" || c.adminPass == "" || c.totp == "" {
		fmt.Fprintln(os.Stderr, "-admin-email, -admin-password and -totp-secret are required")
		os.Exit(2)
	}
	ok, err := run(c)
	if err != nil {
		fmt.Fprintln(os.Stderr, "loadtest:", err)
		os.Exit(1)
	}
	if !ok {
		os.Exit(1)
	}
}

// ---------------------------------------------------------------- metrics

type metrics struct {
	mu      sync.Mutex
	lat     map[string][]time.Duration
	errs    map[string]int
	samples map[string]string // first error body per endpoint
}

func newMetrics() *metrics {
	return &metrics{lat: map[string][]time.Duration{}, errs: map[string]int{}, samples: map[string]string{}}
}

func (m *metrics) add(name string, d time.Duration, err error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.lat[name] = append(m.lat[name], d)
	if err != nil {
		m.errs[name]++
		if _, ok := m.samples[name]; !ok {
			m.samples[name] = err.Error()
		}
	}
}

func pct(xs []time.Duration, p float64) time.Duration {
	if len(xs) == 0 {
		return 0
	}
	s := slices.Clone(xs)
	slices.Sort(s)
	i := int(float64(len(s)-1) * p)
	return s[i]
}

// ---------------------------------------------------------------- HTTP

type client struct {
	c    *config
	http *http.Client
	auth string
	m    *metrics
}

type apiError struct {
	status int
	body   string
}

func (e *apiError) Error() string { return fmt.Sprintf("%d %s", e.status, e.body) }

// call sends a request; name groups it in the report (the API route).
func (cl *client) call(ctx context.Context, name, method, path string, body any, out any, hdr ...string) error {
	var rd io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, cl.c.base+path, rd)
	if err != nil {
		return err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if cl.auth != "" {
		req.Header.Set("Authorization", cl.auth)
	}
	for i := 0; i+1 < len(hdr); i += 2 {
		req.Header.Set(hdr[i], hdr[i+1])
	}
	start := time.Now()
	res, err := cl.http.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return err // our own shutdown cancelled it: not a server error, not a sample
		}
		cl.m.add(name, time.Since(start), err)
		return err
	}
	b, _ := io.ReadAll(res.Body)
	res.Body.Close()
	d := time.Since(start)
	if res.StatusCode >= 400 {
		e := &apiError{status: res.StatusCode, body: string(b)}
		cl.m.add(name, d, e)
		return e
	}
	cl.m.add(name, d, nil)
	if out != nil && len(b) > 0 {
		return json.Unmarshal(b, out)
	}
	return nil
}

func (cl *client) with(auth string) *client { c := *cl; c.auth = auth; return &c }

// ---------------------------------------------------------------- live connections

type wsMsg struct {
	Type string          `json:"type"`
	Seq  int64           `json:"seq"`
	Data json.RawMessage `json:"data"`
}

// live keeps a WebSocket open like the apps do: replay from since after any close.
func live(ctx context.Context, c *config, auth string, onMsg func(wsMsg), connected *atomic.Int64, reconnects *atomic.Int64) {
	var since int64 = -1
	first := true
	for ctx.Err() == nil {
		url := c.wsBase + "/ws"
		if since >= 0 {
			url += fmt.Sprintf("?since=%d", since)
		}
		dctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		conn, _, err := websocket.Dial(dctx, url, &websocket.DialOptions{
			HTTPHeader: http.Header{"Authorization": []string{auth}}, Subprotocols: []string{"cronphi.v1"},
		})
		cancel()
		if err != nil {
			select {
			case <-ctx.Done():
				return
			case <-time.After(500 * time.Millisecond):
			}
			continue
		}
		conn.SetReadLimit(1 << 20)
		if first {
			connected.Add(1)
			first = false
		} else {
			reconnects.Add(1)
		}
		for {
			_, b, err := conn.Read(ctx)
			if err != nil {
				conn.CloseNow()
				break
			}
			var m wsMsg
			if json.Unmarshal(b, &m) != nil {
				continue
			}
			if m.Seq > since {
				since = m.Seq
			}
			onMsg(m)
		}
	}
}

// debounced runs fn at most once per window after the latest trigger (like the apps' reloads).
func debounced(ctx context.Context, window time.Duration, fn func()) func() {
	ch := make(chan struct{}, 1)
	go func() {
		for {
			select {
			case <-ctx.Done():
				return
			case <-ch:
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(window):
			}
			fn()
		}
	}()
	return func() {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
}

// ---------------------------------------------------------------- the run

type menuItem struct {
	ID             string `json:"id"`
	PriceVersion   int    `json:"price_version"`
	ModifierGroups []struct {
		Min       int `json:"min"`
		Modifiers []struct {
			ID string `json:"id"`
		} `json:"modifiers"`
	} `json:"modifier_groups"`
}

type sentOrder struct {
	start     time.Time
	confirmed time.Time
}

type kdsSeen struct {
	mu   sync.Mutex
	seen map[string][]time.Time // order id → receipt time per KDS screen
}

func run(c config) (bool, error) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	m := newMetrics()
	tr := &http.Transport{MaxIdleConns: 4000, MaxIdleConnsPerHost: 4000, IdleConnTimeout: 90 * time.Second}
	base := &client{c: &c, http: &http.Client{Transport: tr, Timeout: 30 * time.Second}, m: m}

	// ---- admin login and seeding
	fmt.Println("seeding outlet…")
	code, err := crypto.TOTPCode(c.totp, time.Now())
	if err != nil {
		return false, err
	}
	var login struct {
		AccessToken string `json:"access_token"`
	}
	if err := base.call(ctx, "setup", "POST", "/api/v1/staff/auth/login", map[string]any{"email": c.adminEmail, "password": c.adminPass, "totp_code": code}, &login); err != nil {
		return false, fmt.Errorf("admin login: %w", err)
	}
	admin := base.with("Bearer " + login.AccessToken)
	type idObj struct {
		ID     string `json:"id"`
		QRCode string `json:"qr_code"`
	}
	var food, drinks idObj
	must := func(err error) {
		if err != nil {
			panic(err)
		}
	}
	must(admin.call(ctx, "setup", "POST", "/api/v1/admin/tax-classes", map[string]any{"name": "Food", "rate_bp": 500}, &food))
	must(admin.call(ctx, "setup", "POST", "/api/v1/admin/tax-classes", map[string]any{"name": "Drinks", "rate_bp": 1800}, &drinks))
	for ci, cat := range []string{"Starters", "Mains", "Breads", "Desserts", "Drinks"} {
		var cobj idObj
		must(admin.call(ctx, "setup", "POST", "/api/v1/admin/menu/categories", map[string]any{"name": cat, "sort": ci}, &cobj))
		for i := 0; i < 8; i++ {
			tax := food.ID
			if cat == "Drinks" {
				tax = drinks.ID
			}
			var it idObj
			must(admin.call(ctx, "setup", "POST", "/api/v1/admin/menu/items", map[string]any{
				"category_id": cobj.ID, "name": fmt.Sprintf("%s %d", cat, i+1), "description": "A dish for the load test",
				"price": 8000 + 1500*i, "tax_class_id": tax, "diet": "veg", "prep_minutes": 5 + i,
			}, &it))
			if i%3 == 0 { // some items have a required size choice
				var g idObj
				must(admin.call(ctx, "setup", "POST", "/api/v1/admin/menu/items/"+it.ID+"/modifier-groups", map[string]any{"name": "Size", "min": 1, "max": 1}, &g))
				must(admin.call(ctx, "setup", "POST", "/api/v1/admin/menu/modifier-groups/"+g.ID+"/modifiers", map[string]any{"name": "Regular", "price_delta": 0}, nil))
				must(admin.call(ctx, "setup", "POST", "/api/v1/admin/menu/modifier-groups/"+g.ID+"/modifiers", map[string]any{"name": "Large", "price_delta": 4000}, nil))
			}
		}
	}
	var area idObj
	must(admin.call(ctx, "setup", "POST", "/api/v1/admin/areas", map[string]any{"name": "Floor"}, &area))
	tables := make([]idObj, c.tables)
	for i := range tables {
		must(admin.call(ctx, "setup", "POST", "/api/v1/admin/tables", map[string]any{"number": fmt.Sprintf("T%d", i+1), "area_id": area.ID, "capacity": c.phonesPerTable}, &tables[i]))
	}
	waiters := make([]*client, c.waiters)
	for i := range waiters {
		var w struct {
			Secrets struct {
				PIN string `json:"pin"`
			} `json:"secrets"`
		}
		phone := fmt.Sprintf("+9190000%05d", i)
		must(admin.call(ctx, "setup", "POST", "/api/v1/admin/staff", map[string]any{"name": fmt.Sprintf("Waiter %d", i+1), "phone": phone, "roles": []string{"waiter"}}, &w))
		var l struct {
			AccessToken string `json:"access_token"`
		}
		must(base.call(ctx, "setup", "POST", "/api/v1/staff/auth/login", map[string]any{"phone": phone, "pin": w.Secrets.PIN}, &l))
		waiters[i] = base.with("Bearer " + l.AccessToken)
	}
	kdsClients := make([]*client, c.kds)
	for i := range kdsClients {
		var d struct {
			Token string `json:"device_token"`
		}
		must(admin.call(ctx, "setup", "POST", "/api/v1/admin/devices", map[string]any{"kind": "kds", "name": fmt.Sprintf("Kitchen %d", i+1)}, &d))
		kdsClients[i] = base.with("Device " + d.Token)
	}
	var menu struct {
		Categories []struct {
			Items []menuItem `json:"items"`
		} `json:"categories"`
	}
	must(admin.call(ctx, "setup", "GET", "/api/v1/menu", nil, &menu))
	var items []menuItem
	for _, cat := range menu.Categories {
		items = append(items, cat.Items...)
	}

	// ---- live connections: kitchens and waiters
	var wsConnected, wsReconnects atomic.Int64
	seen := &kdsSeen{seen: map[string][]time.Time{}}
	var sentMu sync.Mutex
	sent := map[string]sentOrder{}
	svcCtx, stopSvc := context.WithCancel(ctx)
	var wg sync.WaitGroup

	for i, k := range kdsClients {
		k := k
		reload := debounced(svcCtx, 150*time.Millisecond, func() { _ = k.call(svcCtx, "GET /kds/tickets", "GET", "/api/v1/kds/tickets", nil, nil) })
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			live(svcCtx, &c, k.auth, func(msg wsMsg) {
				if msg.Type == "order.confirmed" {
					var d struct {
						ID string `json:"id"`
					}
					_ = json.Unmarshal(msg.Data, &d)
					seen.mu.Lock()
					seen.seen[d.ID] = append(seen.seen[d.ID], time.Now())
					seen.mu.Unlock()
				}
				if msg.Type != "ready" && msg.Type != "pong" {
					reload()
				}
			}, &wsConnected, &wsReconnects)
		}(i)
		// Heartbeat like the KDS app.
		wg.Add(1)
		go func() {
			defer wg.Done()
			for svcCtx.Err() == nil {
				_ = k.call(svcCtx, "POST /kds/heartbeat", "POST", "/api/v1/kds/heartbeat", nil, nil)
				sleep(svcCtx, 15*time.Second)
			}
		}()
	}
	// One chef works the tickets on the first screen.
	wg.Add(1)
	go func() {
		defer wg.Done()
		chef(svcCtx, kdsClients[0])
	}()

	for _, w := range waiters {
		w := w
		reload := debounced(svcCtx, 200*time.Millisecond, func() { _ = w.call(svcCtx, "GET /staff/floor", "GET", "/api/v1/staff/floor", nil, nil) })
		wg.Add(1)
		go func() {
			defer wg.Done()
			live(svcCtx, &c, w.auth, func(msg wsMsg) {
				if msg.Type != "ready" && msg.Type != "pong" {
					reload()
				}
			}, &wsConnected, &wsReconnects)
		}()
	}
	// Waiters serve ready food.
	for i, w := range waiters {
		wg.Add(1)
		go func(i int, w *client) {
			defer wg.Done()
			serveLoop(svcCtx, w, i, len(waiters))
		}(i, w)
	}

	// ---- seat every table: first phone requests, a waiter confirms, the rest join
	fmt.Printf("seating %d tables with %d phones each…\n", c.tables, c.phonesPerTable)
	type phone struct {
		cl        *client
		sessionID string
		pin       string
	}
	phones := make([][]*phone, c.tables)
	var seatWG sync.WaitGroup
	sem := make(chan struct{}, 20)
	var seatErr atomic.Value
	for ti := range tables {
		seatWG.Add(1)
		go func(ti int) {
			defer seatWG.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			t := tables[ti]
			ps := make([]*phone, c.phonesPerTable)
			for pi := range ps {
				var d struct {
					Token string `json:"device_token"`
				}
				if err := base.call(ctx, "POST /guest/devices", "POST", "/api/v1/guest/devices", map[string]any{"qr_code": t.QRCode}, &d); err != nil {
					seatErr.Store(err)
					return
				}
				ps[pi] = &phone{cl: base.with("Device " + d.Token)}
			}
			var sr struct {
				ID string `json:"id"`
			}
			if err := ps[0].cl.call(ctx, "POST /guest/seat-requests", "POST", "/api/v1/guest/seat-requests", map[string]any{"qr_code": t.QRCode, "party_size": c.phonesPerTable}, &sr); err != nil {
				seatErr.Store(err)
				return
			}
			var res struct {
				Session struct {
					ID  string `json:"id"`
					PIN string `json:"pin"`
				} `json:"session"`
			}
			if err := waiters[ti%len(waiters)].call(ctx, "POST /staff/seat-requests/confirm", "POST", "/api/v1/staff/seat-requests/"+sr.ID+"/confirm", map[string]any{}, &res); err != nil {
				seatErr.Store(err)
				return
			}
			if ti%4 == 0 { // a quarter of the tables declare allergies
				_ = ps[0].cl.call(ctx, "PUT /guest/sessions/allergies", "PUT", "/api/v1/guest/sessions/"+res.Session.ID+"/allergies", map[string]any{"allergies": "peanuts"}, nil)
			}
			for pi, p := range ps {
				p.sessionID, p.pin = res.Session.ID, res.Session.PIN
				if pi > 0 {
					if err := p.cl.call(ctx, "POST /guest/sessions/join", "POST", "/api/v1/guest/sessions/"+p.sessionID+"/join", nil, nil); err != nil {
						seatErr.Store(err)
						return
					}
				}
			}
			phones[ti] = ps
		}(ti)
	}
	seatWG.Wait()
	if e := seatErr.Load(); e != nil {
		stopSvc()
		return false, fmt.Errorf("seating: %v", e)
	}

	// ---- every phone opens its live connection and orders through the service
	fmt.Printf("service running for %s (each phone orders about every %s)…\n", c.duration, c.orderEvery)
	var orders, orderErrs atomic.Int64
	deadline := time.Now().Add(c.duration)
	// Guests stop ordering at the deadline, even in the middle of a wait between rounds.
	guestCtx, stopGuests := context.WithDeadline(svcCtx, deadline)
	defer stopGuests()
	var guestWG sync.WaitGroup
	for _, ps := range phones {
		for _, p := range ps {
			p := p
			reload := debounced(svcCtx, 250*time.Millisecond, func() {
				_ = p.cl.call(svcCtx, "GET /guest/sessions", "GET", "/api/v1/guest/sessions/"+p.sessionID, nil, nil)
			})
			wg.Add(1)
			go func() {
				defer wg.Done()
				live(svcCtx, &c, p.cl.auth, func(msg wsMsg) {
					if msg.Type != "ready" && msg.Type != "pong" {
						reload()
					}
				}, &wsConnected, &wsReconnects)
			}()
			guestWG.Add(1)
			go func() {
				defer guestWG.Done()
				_ = p.cl.call(guestCtx, "GET /menu", "GET", "/api/v1/menu", nil, nil)
				sleep(guestCtx, time.Duration(rand.Int64N(int64(c.orderEvery))))
				verified := false
				for n := 0; guestCtx.Err() == nil; n++ {
					cart := randomCart(items)
					_ = p.cl.call(guestCtx, "POST /guest/orders/quote", "POST", "/api/v1/guest/sessions/"+p.sessionID+"/orders/quote", map[string]any{"items": cart}, nil)
					if guestCtx.Err() != nil {
						break
					}
					body := map[string]any{"items": cart}
					if !verified {
						body["pin"] = p.pin
					}
					key := fmt.Sprintf("%p-%d", p, n)
					start := time.Now()
					var res struct {
						Status string `json:"status"`
						Order  struct {
							ID string `json:"id"`
						} `json:"order"`
					}
					// The order itself is never cut off by the deadline: it uses the service context.
					err := p.cl.call(svcCtx, "POST /guest/orders", "POST", "/api/v1/guest/sessions/"+p.sessionID+"/orders", body, &res, "Idempotency-Key", key)
					if err == nil && res.Status == "confirmed" {
						verified = true
						orders.Add(1)
						sentMu.Lock()
						sent[res.Order.ID] = sentOrder{start: start, confirmed: time.Now()}
						sentMu.Unlock()
					} else if svcCtx.Err() == nil {
						orderErrs.Add(1)
					}
					// Exponential gaps around the mean: bursty like a real service.
					sleep(guestCtx, time.Duration(rand.ExpFloat64()*float64(c.orderEvery)))
				}
			}()
		}
	}
	guestWG.Wait()
	// Let the last events arrive, then stop.
	sleep(ctx, 6*time.Second)
	stopSvc()
	wg.Wait()

	// ---- report
	return report(c, m, sent, seen, orders.Load(), orderErrs.Load(), wsConnected.Load(), wsReconnects.Load()), nil
}

func randomCart(items []menuItem) []map[string]any {
	n := 1 + rand.IntN(3)
	cart := make([]map[string]any, 0, n)
	for i := 0; i < n; i++ {
		it := items[rand.IntN(len(items))]
		mods := []string{}
		for _, g := range it.ModifierGroups {
			if g.Min > 0 && len(g.Modifiers) > 0 {
				mods = append(mods, g.Modifiers[rand.IntN(len(g.Modifiers))].ID)
			}
		}
		cart = append(cart, map[string]any{"menu_item_id": it.ID, "qty": 1 + rand.IntN(2), "modifier_ids": mods, "note": "", "price_version": it.PriceVersion})
	}
	return cart
}

func sleep(ctx context.Context, d time.Duration) {
	select {
	case <-ctx.Done():
	case <-time.After(d):
	}
}

// chef acknowledges allergies and moves tickets: Start after ~5 s, Done after ~15 s.
func chef(ctx context.Context, k *client) {
	for ctx.Err() == nil {
		sleep(ctx, time.Second)
		var board struct {
			Tickets []struct {
				OrderID     string    `json:"order_id"`
				NeedsAck    bool      `json:"needs_ack"`
				ConfirmedAt time.Time `json:"confirmed_at"`
				Items       []struct {
					ID     string `json:"id"`
					Status string `json:"status"`
				} `json:"items"`
			} `json:"tickets"`
		}
		if err := k.call(ctx, "GET /kds/tickets", "GET", "/api/v1/kds/tickets", nil, &board); err != nil {
			continue
		}
		var start, done []string
		for _, t := range board.Tickets {
			age := time.Since(t.ConfirmedAt)
			if t.NeedsAck {
				_ = k.call(ctx, "POST /kds/ack-allergy", "POST", "/api/v1/kds/orders/"+t.OrderID+"/ack-allergy", nil, nil)
			}
			for _, it := range t.Items {
				switch {
				case it.Status == "sent" && age > 5*time.Second:
					start = append(start, it.ID)
				case it.Status == "preparing" && age > 15*time.Second:
					done = append(done, it.ID)
				}
			}
		}
		for _, batch := range [][2]any{{start, "preparing"}, {done, "ready"}} {
			ids := batch[0].([]string)
			for len(ids) > 0 {
				n := min(len(ids), 100)
				_ = k.call(ctx, "POST /kds/order-items/status", "POST", "/api/v1/kds/order-items/status", map[string]any{"item_ids": ids[:n], "status": batch[1]}, nil)
				ids = ids[n:]
			}
		}
	}
}

// serveLoop: each waiter looks at the floor every few seconds and serves ready food at its tables.
func serveLoop(ctx context.Context, w *client, idx, of int) {
	for ctx.Err() == nil {
		sleep(ctx, time.Duration(2000+rand.IntN(2000))*time.Millisecond)
		var fl struct {
			NeedsAction []struct {
				Kind    string `json:"kind"`
				TableID string `json:"table_id"`
			} `json:"needs_action"`
			Areas []struct {
				Tables []struct {
					ID      string `json:"id"`
					Session *struct {
						ID string `json:"id"`
					} `json:"session"`
				} `json:"tables"`
			} `json:"areas"`
		}
		if err := w.call(ctx, "GET /staff/floor", "GET", "/api/v1/staff/floor", nil, &fl); err != nil {
			continue
		}
		sessions := map[string]string{}
		for _, a := range fl.Areas {
			for _, t := range a.Tables {
				if t.Session != nil {
					sessions[t.ID] = t.Session.ID
				}
			}
		}
		for _, a := range fl.NeedsAction {
			// Each table belongs to one waiter, so they don't race each other for the same food.
			if a.Kind != "items_ready" || int(fnv(a.TableID)%uint32(of)) != idx {
				continue
			}
			sid := sessions[a.TableID]
			if sid == "" {
				continue
			}
			var ss struct {
				Rounds []struct {
					Items []struct {
						ID     string `json:"id"`
						Status string `json:"status"`
					} `json:"items"`
				} `json:"rounds"`
			}
			if err := w.call(ctx, "GET /staff/sessions", "GET", "/api/v1/staff/sessions/"+sid, nil, &ss); err != nil {
				continue
			}
			var ready []string
			for _, r := range ss.Rounds {
				for _, it := range r.Items {
					if it.Status == "ready" {
						ready = append(ready, it.ID)
					}
				}
			}
			if len(ready) > 0 {
				err := w.call(ctx, "POST /staff/order-items/serve", "POST", "/api/v1/staff/order-items/serve", map[string]any{"item_ids": ready}, nil)
				var ae *apiError
				if errors.As(err, &ae) && ae.status == 409 {
					continue // another waiter served it first: expected
				}
			}
		}
	}
}

func report(c config, m *metrics, sent map[string]sentOrder, seen *kdsSeen, orders, orderErrs, wsConn, wsRe int64) bool {
	ok := true
	fmt.Println()
	fmt.Println("== API latency (setup excluded) ==")
	fmt.Printf("%-36s %7s %7s %8s %8s %8s %8s\n", "endpoint", "count", "errors", "p50", "p95", "p99", "max")
	names := make([]string, 0, len(m.lat))
	for n := range m.lat {
		if n != "setup" {
			names = append(names, n)
		}
	}
	sort.Strings(names)
	var all []time.Duration
	for _, n := range names {
		xs := m.lat[n]
		all = append(all, xs...)
		flagMark := ""
		if pct(xs, 0.95) > c.p95API {
			flagMark = "  << over target"
		}
		fmt.Printf("%-36s %7d %7d %8s %8s %8s %8s%s\n", n, len(xs), m.errs[n], r(pct(xs, .5)), r(pct(xs, .95)), r(pct(xs, .99)), r(pct(xs, 1)), flagMark)
	}
	apiP95 := pct(all, 0.95)
	fmt.Printf("%-36s %7d %7s %8s %8s %8s %8s\n", "ALL", len(all), "", r(pct(all, .5)), r(apiP95), r(pct(all, .99)), r(pct(all, 1)))
	for n, s := range m.samples {
		if n != "setup" && !strings.Contains(n, "serve") {
			fmt.Printf("  first error on %s: %.200s\n", n, s)
		}
	}

	var kdsLat []time.Duration
	missing := 0
	seen.mu.Lock()
	for id, so := range sent {
		recv := seen.seen[id]
		if len(recv) < c.kds {
			missing++
		}
		for _, t := range recv {
			kdsLat = append(kdsLat, t.Sub(so.start))
		}
	}
	seen.mu.Unlock()
	kp95, kp99 := pct(kdsLat, .95), pct(kdsLat, .99)

	check := func(name string, pass bool, detail string) {
		mark := "PASS"
		if !pass {
			mark, ok = "FAIL", false
		}
		fmt.Printf("%-4s  %-48s %s\n", mark, name, detail)
	}
	fmt.Println()
	fmt.Println("== PRD 10.1 targets ==")
	expectedWS := int64(c.kds + c.waiters + c.tables*c.phonesPerTable)
	check("live connections", wsConn == expectedWS, fmt.Sprintf("%d of %d connected (%d reconnects, mostly PIN resubscribes)", wsConn, expectedWS, wsRe))
	check("orders placed", orders > 0 && orderErrs == 0, fmt.Sprintf("%d confirmed, %d failed", orders, orderErrs))
	check(fmt.Sprintf("order → every KDS p95 < %s", c.p95KDS), kp95 < c.p95KDS, fmt.Sprintf("p50 %s  p95 %s  p99 %s  max %s  (%d deliveries)", r(pct(kdsLat, .5)), r(kp95), r(kp99), r(pct(kdsLat, 1)), len(kdsLat)))
	check(fmt.Sprintf("order → every KDS p99 < %s", c.p99KDS), kp99 < c.p99KDS, "")
	check("no confirmed order missing from any KDS", missing == 0, fmt.Sprintf("%d missing", missing))
	check(fmt.Sprintf("API p95 < %s (all endpoints)", c.p95API), apiP95 < c.p95API, r(apiP95))
	return ok
}

func r(d time.Duration) string { return d.Round(100 * time.Microsecond).String() }

func fnv(s string) uint32 {
	h := uint32(2166136261)
	for i := 0; i < len(s); i++ {
		h ^= uint32(s[i])
		h *= 16777619
	}
	return h
}
