package app_test

// End-to-end tests for the phase 0 exit criteria: "menu and tables editable; events reach a test
// client". They run against a real PostgreSQL named by TEST_DATABASE_URL (the schema is dropped
// and recreated) and are skipped when it is unset.

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	neturl "net/url"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/aswineetripathy/cronphi/internal/admin"
	"github.com/aswineetripathy/cronphi/internal/app"
	"github.com/aswineetripathy/cronphi/internal/platform/config"
	"github.com/aswineetripathy/cronphi/internal/platform/crypto"
	"github.com/aswineetripathy/cronphi/internal/platform/db"
)

type env struct {
	t      *testing.T
	srv    *httptest.Server
	app    *app.App
	secret string // admin TOTP secret
	cfg    *config.Config
	db     *db.DB
}

// instance is an extra server process on the same database (multi-instance and restart tests).
type instance struct {
	srv  *httptest.Server
	stop func() // like SIGTERM: sockets get "going away", then the listener closes
}

func (e *env) newInstance() *instance {
	e.t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	a, err := app.New(ctx, e.cfg, e.db)
	if err != nil {
		e.t.Fatal(err)
	}
	go func() { _ = a.Tailer.Run(ctx) }()
	srv := httptest.NewServer(a.Handler)
	in := &instance{srv: srv}
	var once sync.Once
	in.stop = func() {
		once.Do(func() {
			cancel()
			srv.CloseClientConnections()
			srv.Close()
		})
	}
	e.t.Cleanup(in.stop)
	return in
}

func setup(t *testing.T, tweak ...func(*config.Config)) *env {
	t.Helper()
	url := os.Getenv("TEST_DATABASE_URL")
	if url == "" {
		t.Skip("TEST_DATABASE_URL not set")
	}
	ctx, cancel := context.WithCancel(context.Background())
	d, err := db.Open(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(d.Close)
	t.Cleanup(cancel) // cleanups run in reverse: stop the tailer before closing the pool
	if _, err := d.Pool.Exec(ctx, "DROP SCHEMA public CASCADE; CREATE SCHEMA public"); err != nil {
		t.Fatal(err)
	}
	if err := db.Migrate(ctx, d, "up"); err != nil {
		t.Fatal(err)
	}
	cfg := &config.Config{
		Env: "test", DatabaseURL: url, PublicBaseURL: "https://order.example.test",
		JWTSecret: bytes.Repeat([]byte("j"), 32), EncryptionKey: bytes.Repeat([]byte("e"), 32), LookupKey: bytes.Repeat([]byte("l"), 32),
		AccessTokenTTL: 15 * time.Minute, RefreshTokenTTL: 12 * time.Hour,
	}
	for _, f := range tweak {
		f(cfg)
	}
	a, err := app.New(ctx, cfg, d)
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = a.Tailer.Run(ctx) }()
	srv := httptest.NewServer(a.Handler)
	t.Cleanup(srv.Close)

	res, err := a.Admin.Bootstrap(ctx, admin.BootstrapInput{
		OutletName: "Café Test", Timezone: "Asia/Kolkata", Currency: "INR",
		AdminName: "Asha Admin", AdminEmail: "Admin@Example.test", AdminPassword: "correct-horse-battery",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.Admin.Bootstrap(ctx, admin.BootstrapInput{OutletName: "x", Timezone: "UTC", Currency: "INR", AdminName: "x", AdminEmail: "x@y.z", AdminPassword: "0123456789"}); err == nil {
		t.Fatal("second bootstrap must be refused")
	}
	return &env{t: t, srv: srv, app: a, secret: res.Secrets.TOTPSecret, cfg: cfg, db: d}
}

type client struct {
	e     *env
	authz string
	http  *http.Client
	base  string // another instance's URL; default e.srv
}

// on returns a copy of the client talking to another server instance.
func (c *client) on(base string) *client { cc := *c; cc.base = base; return &cc }

func (e *env) client(authz string) *client {
	jar, _ := cookiejar.New(nil)
	return &client{e: e, authz: authz, http: &http.Client{Jar: jar}}
}

type resp struct {
	Status int
	Header http.Header
	Body   []byte
}

func (r resp) json(t *testing.T) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(r.Body, &m); err != nil {
		t.Fatalf("decode %s: %v", r.Body, err)
	}
	return m
}

func (r resp) errCode(t *testing.T) string {
	t.Helper()
	e, _ := r.json(t)["error"].(map[string]any)
	code, _ := e["code"].(string)
	return code
}

func (c *client) do(method, path string, body any, hdr ...string) resp {
	c.e.t.Helper()
	r, err := c.doErr(method, path, body, hdr...)
	if err != nil {
		c.e.t.Fatal(err)
	}
	return r
}

// doErr returns transport errors instead of failing the test (an instance may have been stopped).
func (c *client) doErr(method, path string, body any, hdr ...string) (resp, error) {
	var rd io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	}
	base := c.base
	if base == "" {
		base = c.e.srv.URL
	}
	req, _ := http.NewRequest(method, base+path, rd)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if c.authz != "" {
		req.Header.Set("Authorization", c.authz)
	}
	for i := 0; i+1 < len(hdr); i += 2 {
		req.Header.Set(hdr[i], hdr[i+1])
	}
	res, err := c.http.Do(req)
	if err != nil {
		return resp{}, err
	}
	defer res.Body.Close()
	b, err := io.ReadAll(res.Body)
	return resp{Status: res.StatusCode, Header: res.Header, Body: b}, err
}

func (c *client) must(status int, method, path string, body any, hdr ...string) map[string]any {
	c.e.t.Helper()
	r := c.do(method, path, body, hdr...)
	if r.Status != status {
		c.e.t.Fatalf("%s %s: status %d, want %d: %s", method, path, r.Status, status, r.Body)
	}
	if len(r.Body) == 0 {
		return nil
	}
	return r.json(c.e.t)
}

func (e *env) totp(offset time.Duration) string {
	code, err := crypto.TOTPCode(e.secret, time.Now().Add(offset))
	if err != nil {
		e.t.Fatal(err)
	}
	return code
}

// adminClient logs in with password + TOTP.
func (e *env) adminClient() *client {
	c := e.client("")
	m := c.must(200, "POST", "/api/v1/staff/auth/login", map[string]any{
		"email": "admin@example.test", "password": "correct-horse-battery", "totp_code": e.totp(0),
	})
	if m["mfa"] != true {
		e.t.Fatalf("admin login without mfa: %v", m)
	}
	c.authz = "Bearer " + m["access_token"].(string)
	return c
}

// ---------------------------------------------------------------- websocket test client

type wsClient struct {
	t    *testing.T
	conn *websocket.Conn
	msgs chan map[string]any

	mu  sync.Mutex
	raw []string // every frame received, for "never saw X" assertions
}

func (w *wsClient) rawLog() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return strings.Join(w.raw, "\n")
}

func (e *env) ws(authz string, query string, viaSubprotocol bool) *wsClient {
	e.t.Helper()
	return e.wsTo(e.srv.URL, authz, query, viaSubprotocol)
}

// wsTo connects to a specific server instance.
func (e *env) wsTo(base, authz string, query string, viaSubprotocol bool) *wsClient {
	e.t.Helper()
	url := "ws" + strings.TrimPrefix(base, "http") + "/ws" + query
	opts := &websocket.DialOptions{Subprotocols: []string{"cronphi.v1"}}
	if viaSubprotocol {
		scheme, cred, _ := strings.Cut(authz, " ")
		opts.Subprotocols = append(opts.Subprotocols, strings.ToLower(scheme)+"."+cred)
	} else {
		opts.HTTPHeader = http.Header{"Authorization": []string{authz}}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	conn, res, err := websocket.Dial(ctx, url, opts)
	if err != nil {
		e.t.Fatalf("dial: %v", err)
	}
	if res.Header.Get("Sec-WebSocket-Protocol") != "cronphi.v1" {
		e.t.Fatalf("subprotocol %q", res.Header.Get("Sec-WebSocket-Protocol"))
	}
	w := &wsClient{t: e.t, conn: conn, msgs: make(chan map[string]any, 100)}
	go func() {
		defer close(w.msgs)
		for {
			_, b, err := conn.Read(context.Background())
			if err != nil {
				return
			}
			w.mu.Lock()
			w.raw = append(w.raw, string(b))
			w.mu.Unlock()
			var m map[string]any
			_ = json.Unmarshal(b, &m)
			w.msgs <- m
		}
	}()
	e.t.Cleanup(func() { conn.CloseNow() })
	return w
}

// next returns the next message whose type matches, failing after a timeout.
func (w *wsClient) next(typ string) map[string]any {
	w.t.Helper()
	deadline := time.After(5 * time.Second)
	for {
		select {
		case m, ok := <-w.msgs:
			if !ok {
				w.t.Fatalf("connection closed while waiting for %s", typ)
			}
			if m["type"] == typ {
				return m
			}
		case <-deadline:
			w.t.Fatalf("timed out waiting for %s", typ)
		}
	}
}

// quiet asserts no message of typ arrives within d.
func (w *wsClient) quiet(typ string, d time.Duration) {
	w.t.Helper()
	deadline := time.After(d)
	for {
		select {
		case m, ok := <-w.msgs:
			if !ok {
				return
			}
			if m["type"] == typ {
				w.t.Fatalf("unexpected %s: %v", typ, m)
			}
		case <-deadline:
			return
		}
	}
}

func seqOf(m map[string]any) int64 { return int64(m["seq"].(float64)) }

// ---------------------------------------------------------------- tests

func TestAuth(t *testing.T) {
	e := setup(t)
	anon := e.client("")

	// Wrong password, then admin-only role without TOTP downgrades to manager.
	r := anon.do("POST", "/api/v1/staff/auth/login", map[string]any{"email": "admin@example.test", "password": "nope-nope-nope"})
	if r.Status != 401 || r.errCode(t) != "invalid_credentials" {
		t.Fatalf("bad password: %d %s", r.Status, r.Body)
	}
	m := anon.must(200, "POST", "/api/v1/staff/auth/login", map[string]any{"email": "admin@example.test", "password": "correct-horse-battery"})
	if m["mfa"] != false || fmt.Sprint(m["staff"].(map[string]any)["roles"]) != "[manager]" {
		t.Fatalf("login without TOTP should drop admin: %v", m)
	}
	mgr := e.client("Bearer " + m["access_token"].(string))
	if r := mgr.do("GET", "/api/v1/admin/settings", nil); r.Status != 403 {
		t.Fatalf("manager without 2FA reached admin: %d", r.Status)
	}
	mgr.must(200, "GET", "/api/v1/staff/me", nil)

	// TOTP login, then the same code cannot be replayed.
	code := e.totp(0)
	c := e.client("")
	c.must(200, "POST", "/api/v1/staff/auth/login", map[string]any{"email": "admin@example.test", "password": "correct-horse-battery", "totp_code": code})
	r = e.client("").do("POST", "/api/v1/staff/auth/login", map[string]any{"email": "admin@example.test", "password": "correct-horse-battery", "totp_code": code})
	if r.Status != 401 || r.errCode(t) != "invalid_totp" {
		t.Fatalf("TOTP replay: %d %s", r.Status, r.Body)
	}

	// Refresh rotates; reusing the old refresh token revokes the family.
	oldCookie := c.http.Jar.Cookies(mustURL(e.srv.URL + "/api/v1/staff/auth/refresh"))
	if len(oldCookie) != 1 {
		t.Fatalf("refresh cookie missing: %v", oldCookie)
	}
	m = c.must(200, "POST", "/api/v1/staff/auth/refresh", nil)
	if m["mfa"] != true {
		t.Fatal("refresh lost mfa")
	}
	thief := e.client("")
	thief.http.Jar.SetCookies(mustURL(e.srv.URL+"/api/v1/staff/auth/refresh"), oldCookie)
	if r := thief.do("POST", "/api/v1/staff/auth/refresh", nil); r.Status != 401 {
		t.Fatalf("reused refresh token accepted: %d", r.Status)
	}
	if r := c.do("POST", "/api/v1/staff/auth/refresh", nil); r.Status != 401 {
		t.Fatalf("family should be revoked after reuse: %d", r.Status)
	}

	// Errors use the single shape; bad auth headers are 401.
	if r := e.client("Bearer garbage").do("GET", "/api/v1/menu", nil); r.Status != 401 || r.errCode(t) != "unauthenticated" {
		t.Fatalf("garbage token: %d %s", r.Status, r.Body)
	}
	if r := anon.do("GET", "/api/v1/menu", nil); r.Status != 401 {
		t.Fatalf("anonymous menu: %d", r.Status)
	}

	// Staff: create a waiter with phone login, then log in with phone + generated PIN.
	ad := e.adminClientAt(30 * time.Second)
	w := ad.must(201, "POST", "/api/v1/admin/staff", map[string]any{"name": "Ravi", "phone": "+919800000001", "roles": []string{"waiter"}})
	pin := w["secrets"].(map[string]any)["pin"].(string)
	wm := anon.must(200, "POST", "/api/v1/staff/auth/login", map[string]any{"phone": "+919800000001", "pin": pin})
	waiter := e.client("Bearer " + wm["access_token"].(string))
	if r := waiter.do("GET", "/api/v1/admin/tables", nil); r.Status != 403 {
		t.Fatalf("waiter reached admin: %d", r.Status)
	}
	// Deactivation takes effect immediately, not after the access token expires.
	ad.must(200, "PATCH", "/api/v1/admin/staff/"+w["staff"].(map[string]any)["id"].(string), map[string]any{"active": false})
	if r := waiter.do("GET", "/api/v1/staff/me", nil); r.Status != 401 {
		t.Fatalf("deactivated staff still authenticated: %d", r.Status)
	}
	// The last admin cannot be removed.
	me := ad.must(200, "GET", "/api/v1/staff/me", nil)
	if r := ad.do("PATCH", "/api/v1/admin/staff/"+me["id"].(string), map[string]any{"roles": []string{"manager"}}); r.Status != 409 {
		t.Fatalf("self-demotion of last admin: %d %s", r.Status, r.Body)
	}

	// Lockout after 5 wrong PINs.
	ad.must(200, "PATCH", "/api/v1/admin/staff/"+w["staff"].(map[string]any)["id"].(string), map[string]any{"active": true})
	var last resp
	for i := 0; i < 5; i++ {
		last = anon.do("POST", "/api/v1/staff/auth/login", map[string]any{"phone": "+919800000001", "pin": "000001"})
	}
	if last.Status != 423 {
		t.Fatalf("expected lockout, got %d %s", last.Status, last.Body)
	}
	if r := anon.do("POST", "/api/v1/staff/auth/login", map[string]any{"phone": "+919800000001", "pin": pin}); r.Status != 423 {
		t.Fatalf("locked account logged in: %d", r.Status)
	}
}

func (e *env) adminClientAt(offset time.Duration) *client {
	c := e.client("")
	m := c.must(200, "POST", "/api/v1/staff/auth/login", map[string]any{
		"email": "admin@example.test", "password": "correct-horse-battery", "totp_code": e.totp(offset),
	})
	c.authz = "Bearer " + m["access_token"].(string)
	return c
}

func mustURL(s string) *neturl.URL { u, _ := neturl.Parse(s); return u }

func TestMenuTablesAndEvents(t *testing.T) {
	e := setup(t)
	ad := e.adminClient()

	// A staff test client subscribed before any change.
	staffWS := e.ws(ad.authz, "", false)
	ready := staffWS.next("ready")
	startSeq := seqOf(ready)

	// Menu: tax class → category → item → modifier group → modifier.
	tax := ad.must(201, "POST", "/api/v1/admin/tax-classes", map[string]any{"name": "Food GST", "rate_bp": 500})
	cat := ad.must(201, "POST", "/api/v1/admin/menu/categories", map[string]any{"name": "Breakfast", "available_from": "08:00", "available_to": "11:00"})
	ev := staffWS.next("menu.updated")
	if ev["data"].(map[string]any)["entity"] != "category" {
		t.Fatalf("event %v", ev)
	}
	item := ad.must(201, "POST", "/api/v1/admin/menu/items", map[string]any{
		"category_id": cat["id"], "name": "Masala Dosa", "description": "Crisp rice crêpe", "price": 18000,
		"tax_class_id": tax["id"], "diet": "veg", "spice_level": 2, "prep_minutes": 12,
	})
	itemID := item["id"].(string)
	staffWS.next("menu.updated")
	grp := ad.must(201, "POST", "/api/v1/admin/menu/items/"+itemID+"/modifier-groups", map[string]any{"name": "Extras", "min": 0, "max": 2})
	ad.must(201, "POST", "/api/v1/admin/menu/modifier-groups/"+grp["id"].(string)+"/modifiers", map[string]any{"name": "Extra chutney", "price_delta": 2000})

	got := ad.must(200, "GET", "/api/v1/admin/menu/items/"+itemID, nil)
	if pv := got["price_version"].(float64); pv != 3 {
		t.Fatalf("group + modifier should bump price_version to 3, got %v", pv)
	}
	if len(got["modifier_groups"].([]any)[0].(map[string]any)["modifiers"].([]any)) != 1 {
		t.Fatalf("item detail: %v", got)
	}

	// Edits: PATCH price, validation errors, constraint errors.
	upd := ad.must(200, "PATCH", "/api/v1/admin/menu/items/"+itemID, map[string]any{"price": 19000})
	if upd["price"].(float64) != 19000 || upd["price_version"].(float64) != 4 {
		t.Fatalf("patch: %v", upd)
	}
	r := ad.do("PATCH", "/api/v1/admin/menu/items/"+itemID, map[string]any{"diet": "carnivore", "price": -5})
	if r.Status != 400 || r.errCode(t) != "validation_failed" {
		t.Fatalf("validation: %d %s", r.Status, r.Body)
	}
	if r := ad.do("PATCH", "/api/v1/admin/menu/items/"+itemID, map[string]any{"name": nil}); r.Status != 400 {
		t.Fatalf("null name: %d", r.Status)
	}
	if r := ad.do("PATCH", "/api/v1/admin/menu/items/"+itemID, map[string]any{"bogus": 1}); r.Status != 400 || r.errCode(t) != "invalid_json" {
		t.Fatalf("unknown field: %d %s", r.Status, r.Body)
	}
	if r := ad.do("DELETE", "/api/v1/admin/menu/categories/"+cat["id"].(string), nil); r.Status != 409 {
		t.Fatalf("delete non-empty category: %d", r.Status)
	}
	if r := ad.do("DELETE", "/api/v1/admin/tax-classes/"+tax["id"].(string), nil); r.Status != 409 {
		t.Fatalf("delete used tax class: %d", r.Status)
	}
	if r := ad.do("POST", "/api/v1/admin/tax-classes", map[string]any{"name": "Food GST", "rate_bp": 500}); r.Status != 409 {
		t.Fatalf("duplicate tax class: %d", r.Status)
	}
	catUpd := ad.must(200, "PATCH", "/api/v1/admin/menu/categories/"+cat["id"].(string), map[string]any{"available_from": nil, "available_to": nil})
	if catUpd["available_from"] != nil {
		t.Fatalf("clearing window: %v", catUpd)
	}

	// Tables: area → table with a random 8-char QR code; QR PNG and printable PDF.
	area := ad.must(201, "POST", "/api/v1/admin/areas", map[string]any{"name": "Terrace", "sort": 2})
	floorEv := staffWS.next("floor.updated")
	if floorEv["data"].(map[string]any)["entity"] != "area" {
		t.Fatalf("floor event %v", floorEv)
	}
	tbl := ad.must(201, "POST", "/api/v1/admin/tables", map[string]any{"number": "T12", "area_id": area["id"], "capacity": 4})
	code := tbl["qr_code"].(string)
	if len(code) != 8 || tbl["qr_url"] != "https://order.example.test/t/"+code || tbl["state"] != "empty" {
		t.Fatalf("table: %v", tbl)
	}
	if r := ad.do("POST", "/api/v1/admin/tables", map[string]any{"number": "T12", "area_id": area["id"], "capacity": 4}); r.Status != 409 || r.errCode(t) != "number_taken" {
		t.Fatalf("duplicate table number: %d %s", r.Status, r.Body)
	}
	ad.must(200, "PATCH", "/api/v1/admin/tables/"+tbl["id"].(string), map[string]any{"capacity": 6})
	if r := ad.do("GET", "/api/v1/admin/tables/"+tbl["id"].(string)+"/qr.png", nil); r.Status != 200 || r.Header.Get("Content-Type") != "image/png" || !bytes.HasPrefix(r.Body, []byte("\x89PNG")) {
		t.Fatalf("qr png: %d %s", r.Status, r.Header.Get("Content-Type"))
	}
	if r := ad.do("GET", "/api/v1/admin/tables/qr-cards.pdf", nil); r.Status != 200 || !bytes.HasPrefix(r.Body, []byte("%PDF")) {
		t.Fatalf("qr pdf: %d", r.Status)
	}

	// Guest device: created from the scanned code, sees the table and the tax-free menu.
	anon := e.client("")
	gd := anon.must(201, "POST", "/api/v1/guest/devices", map[string]any{"qr_code": code})
	guest := e.client("Device " + gd["device_token"].(string))
	gt := guest.must(200, "GET", "/api/v1/guest/tables/"+code, nil)
	if gt["number"] != "T12" || gt["area"] != "Terrace" || gt["session_active"] != false {
		t.Fatalf("guest table: %v", gt)
	}
	menu := guest.must(200, "GET", "/api/v1/menu", nil)
	if _, ok := menu["tax_classes"]; ok {
		t.Fatal("guest menu must not carry tax data")
	}
	if guest.do("GET", "/api/v1/admin/menu", nil).Status != 403 {
		t.Fatal("guest reached admin")
	}

	// Regenerating the QR invalidates the old code.
	regen := ad.must(200, "POST", "/api/v1/admin/tables/"+tbl["id"].(string)+"/qr/regenerate", nil)
	if regen["qr_code"] == code {
		t.Fatal("QR code unchanged")
	}
	if guest.do("GET", "/api/v1/guest/tables/"+code, nil).Status != 404 {
		t.Fatal("old QR code still works")
	}

	// Guest (browser-style subprotocol auth) and KDS receive an 86 from a waiter screen.
	kds := ad.must(201, "POST", "/api/v1/admin/devices", map[string]any{"kind": "kds", "name": "Kitchen 1"})
	kdsAuth := "Device " + kds["device_token"].(string)
	guestWS := e.ws(guest.authz, "", true)
	guestWS.next("ready")
	kdsWS := e.ws(kdsAuth, "", false)
	kdsWS.next("ready")

	e.client(kdsAuth).must(200, "PATCH", "/api/v1/staff/menu-items/"+itemID+"/availability", map[string]any{"available": false})
	for name, w := range map[string]*wsClient{"staff": staffWS, "guest": guestWS, "kds": kdsWS} {
		ev := w.next("menu_item.availability_changed")
		d := ev["data"].(map[string]any)
		if d["item_id"] != itemID || d["available"] != false {
			t.Fatalf("%s got %v", name, ev)
		}
	}
	// Floor events are staff-only.
	ad.must(200, "PATCH", "/api/v1/admin/areas/"+area["id"].(string), map[string]any{"name": "Rooftop"})
	staffWS.next("floor.updated")
	guestWS.quiet("floor.updated", 300*time.Millisecond)

	// A guest cannot 86.
	if guest.do("PATCH", "/api/v1/staff/menu-items/"+itemID+"/availability", map[string]any{"available": true}).Status != 403 {
		t.Fatal("guest changed availability")
	}

	// Reconnect with since=<seq at start>: every missed staff event is replayed in order, then ready.
	replay := e.ws(ad.authz, fmt.Sprintf("?since=%d", startSeq), false)
	var types []string
	prev := startSeq
	for {
		m, ok := <-replay.msgs
		if !ok {
			t.Fatal("replay connection closed")
		}
		if m["type"] == "ready" {
			break
		}
		if s := seqOf(m); s <= prev {
			t.Fatalf("replay out of order: %d after %d", s, prev)
		} else {
			prev = s
		}
		types = append(types, m["type"].(string))
	}
	joined := strings.Join(types, ",")
	for _, want := range []string{"menu.updated", "floor.updated", "menu_item.availability_changed"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("replay missing %s: %s", want, joined)
		}
	}

	// Polling fallback returns the same events and a cursor.
	poll := ad.must(200, "GET", fmt.Sprintf("/api/v1/events?since=%d", startSeq), nil)
	if len(poll["events"].([]any)) != len(types) || poll["resync_required"] != false {
		t.Fatalf("poll returned %d events, ws replayed %d", len(poll["events"].([]any)), len(types))
	}
	// A cursor from the future forces a resync.
	future := ad.must(200, "GET", "/api/v1/events?since=999999999", nil)
	if future["resync_required"] != true {
		t.Fatalf("future cursor: %v", future)
	}

	// Revoked devices are cut off.
	ad.must(200, "POST", "/api/v1/admin/devices/"+kds["device"].(map[string]any)["id"].(string)+"/revoke", nil)
	if r := e.client(kdsAuth).do("GET", "/api/v1/menu", nil); r.Status != 401 || r.errCode(t) != "device_revoked" {
		t.Fatalf("revoked device: %d %s", r.Status, r.Body)
	}

	// Archive table and area; the audit log recorded the changes and refuses edits.
	ad.must(204, "DELETE", "/api/v1/admin/tables/"+tbl["id"].(string), nil)
	ad.must(204, "DELETE", "/api/v1/admin/areas/"+area["id"].(string), nil)
	ctx := context.Background()
	var n int
	if err := e.app.DB.Pool.QueryRow(ctx, "SELECT count(*) FROM audit_log WHERE action LIKE 'menu_%' OR action LIKE 'table.%'").Scan(&n); err != nil || n < 6 {
		t.Fatalf("audit rows %d err %v", n, err)
	}
	if _, err := e.app.DB.Pool.Exec(ctx, "UPDATE audit_log SET action = 'x'"); err == nil {
		t.Fatal("audit_log accepted an UPDATE")
	}
	if _, err := e.app.DB.Pool.Exec(ctx, "DELETE FROM audit_log"); err == nil {
		t.Fatal("audit_log accepted a DELETE")
	}
}

func TestIdempotencyAndSettings(t *testing.T) {
	e := setup(t)
	ad := e.adminClient()

	body := map[string]any{"name": "Indoor"}
	a1 := ad.do("POST", "/api/v1/admin/areas", body, "Idempotency-Key", "k-1")
	a2 := ad.do("POST", "/api/v1/admin/areas", body, "Idempotency-Key", "k-1")
	if a1.Status != 201 || a2.Status != 201 || !bytes.Equal(a1.Body, a2.Body) || a2.Header.Get("Idempotent-Replayed") != "true" {
		t.Fatalf("idempotent retry: %d %d %s / %s", a1.Status, a2.Status, a1.Body, a2.Body)
	}
	if r := ad.do("POST", "/api/v1/admin/areas", map[string]any{"name": "Other"}, "Idempotency-Key", "k-1"); r.Status != 422 {
		t.Fatalf("key reuse with another body: %d", r.Status)
	}
	areas := ad.must(200, "GET", "/api/v1/admin/areas", nil)["areas"].([]any)
	if len(areas) != 1 {
		t.Fatalf("expected exactly one area, got %d", len(areas))
	}

	// Settings: defaults, merge-patch, validation.
	st := ad.must(200, "GET", "/api/v1/admin/settings", nil)
	if st["settings"].(map[string]any)["seat_request_expiry_minutes"].(float64) != 10 {
		t.Fatalf("defaults: %v", st)
	}
	st = ad.must(200, "PATCH", "/api/v1/admin/settings", map[string]any{"gstin": "29abcde1234f1z5", "settings": map[string]any{"pin_lockout_attempts": 6}})
	s := st["settings"].(map[string]any)
	if st["gstin"] != "29ABCDE1234F1Z5" || s["pin_lockout_attempts"].(float64) != 6 || s["seat_request_expiry_minutes"].(float64) != 10 {
		t.Fatalf("patched settings: %v", st)
	}
	for _, bad := range []map[string]any{
		{"gstin": "NOTAGSTIN"},
		{"timezone": "Mars/Base"},
		{"settings": map[string]any{"rounding": "up"}},
		{"settings": map[string]any{"unknown_key": 1}},
	} {
		if r := ad.do("PATCH", "/api/v1/admin/settings", bad); r.Status != 400 {
			t.Fatalf("accepted bad settings %v: %d %s", bad, r.Status, r.Body)
		}
	}
}
