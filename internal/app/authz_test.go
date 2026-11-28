package app_test

// Security review: server-side authorisation on every endpoint (PRD section 2: "permissions are
// checked on the server for every request") and outlet isolation (10.2: "by ownership (outlet,
// session, device)").

import (
	"context"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/aswineetripathy/cronphi/internal/platform/crypto"
	"github.com/aswineetripathy/cronphi/internal/platform/db/dbgen"
)

// Who may call what. Anything not listed for a principal must be refused with 401/403.
var (
	anyone     = []string{"anon", "guest", "kds", "waiter", "chef", "manager", "admin", "adminNoMFA"}
	staffAll   = []string{"waiter", "chef", "manager", "admin", "adminNoMFA"}
	floorStaff = []string{"waiter", "manager", "admin", "adminNoMFA"} // admin(s) here also hold the manager role
	kitchen    = []string{"kds", "chef"}
	guestOnly  = []string{"guest"}
	adminOnly  = []string{"admin"}
	managers   = []string{"manager", "admin", "adminNoMFA"} // admin(s) here also hold the manager role
	signedIn   = []string{"guest", "kds", "waiter", "chef", "manager", "admin", "adminNoMFA"}
)

var matrix = map[string][]string{
	"GET /healthz":                                     anyone,
	"GET /readyz":                                      anyone,
	"POST /api/v1/staff/auth/login":                    anyone,
	"POST /api/v1/staff/auth/refresh":                  anyone,
	"POST /api/v1/staff/auth/logout":                   anyone,
	"POST /api/v1/guest/devices":                       anyone,
	"GET /api/v1/staff/me":                             staffAll,
	"GET /ws":                                          signedIn,
	"GET /api/v1/events":                               signedIn,
	"GET /api/v1/menu":                                 signedIn,
	"PATCH /api/v1/staff/menu-items/{id}/availability": {"kds", "waiter", "chef", "manager", "admin", "adminNoMFA"},

	"GET /api/v1/guest/tables/{qr_code}":            guestOnly,
	"GET /api/v1/guest/tables":                      guestOnly,
	"POST /api/v1/guest/seat-requests":              guestOnly,
	"GET /api/v1/guest/seat-requests/{id}":          guestOnly,
	"POST /api/v1/guest/sessions/{id}/join":         guestOnly,
	"PUT /api/v1/guest/sessions/{id}/allergies":     guestOnly,
	"POST /api/v1/guest/sessions/{id}/orders/quote": guestOnly,
	"POST /api/v1/guest/sessions/{id}/orders":       guestOnly,
	"POST /api/v1/guest/sessions/{id}/verify":       guestOnly,
	"POST /api/v1/guest/tables/{table_id}/join":     guestOnly,
	"GET /api/v1/guest/sessions/{id}":               guestOnly,
	"GET /api/v1/guest/sessions/{id}/bill":          guestOnly,
	"GET /api/v1/guest/sessions/{id}/bill.pdf":      guestOnly,

	"GET /api/v1/staff/floor":                                     floorStaff,
	"POST /api/v1/staff/seat-requests/{id}/confirm":               floorStaff,
	"POST /api/v1/staff/seat-requests/{id}/reject":                floorStaff,
	"POST /api/v1/staff/seat-requests/{id}/move":                  floorStaff,
	"PATCH /api/v1/staff/tables/{id}/state":                       floorStaff,
	"GET /api/v1/staff/sessions/{id}":                             floorStaff,
	"PUT /api/v1/staff/sessions/{id}/allergies":                   floorStaff,
	"POST /api/v1/staff/sessions/{id}/pin/regenerate":             floorStaff,
	"POST /api/v1/staff/sessions/{id}/devices/{device_id}/unlock": floorStaff,
	"POST /api/v1/staff/sessions/{id}/devices/{device_id}/remove": floorStaff,
	"POST /api/v1/staff/sessions/{id}/orders":                     floorStaff,
	"POST /api/v1/staff/order-items/serve":                        floorStaff,
	"POST /api/v1/staff/order-items/{id}/void":                    floorStaff,
	"GET /api/v1/staff/managers":                                  floorStaff,
	"POST /api/v1/staff/sessions/{id}/payments":                   floorStaff,
	"POST /api/v1/staff/sessions/{id}/close":                      floorStaff,
	"GET /api/v1/staff/sessions/{id}/bill":                        floorStaff,
	"GET /api/v1/staff/sessions/{id}/bill.pdf":                    floorStaff,

	"GET /api/v1/kds/tickets":                  kitchen,
	"POST /api/v1/kds/orders/{id}/ack-allergy": kitchen,
	"POST /api/v1/kds/order-items/status":      kitchen,
	"POST /api/v1/kds/orders/{id}/recall":      kitchen,
	"POST /api/v1/kds/heartbeat":               {"kds"},

	"GET /api/v1/admin/menu":                                 adminOnly,
	"GET /api/v1/admin/tax-classes":                          adminOnly,
	"POST /api/v1/admin/tax-classes":                         adminOnly,
	"PATCH /api/v1/admin/tax-classes/{id}":                   adminOnly,
	"DELETE /api/v1/admin/tax-classes/{id}":                  adminOnly,
	"GET /api/v1/admin/menu/categories":                      adminOnly,
	"POST /api/v1/admin/menu/categories":                     adminOnly,
	"PATCH /api/v1/admin/menu/categories/{id}":               adminOnly,
	"DELETE /api/v1/admin/menu/categories/{id}":              adminOnly,
	"POST /api/v1/admin/menu/items":                          adminOnly,
	"GET /api/v1/admin/menu/items/{id}":                      adminOnly,
	"PATCH /api/v1/admin/menu/items/{id}":                    adminOnly,
	"DELETE /api/v1/admin/menu/items/{id}":                   adminOnly,
	"POST /api/v1/admin/menu/items/{id}/modifier-groups":     adminOnly,
	"PATCH /api/v1/admin/menu/modifier-groups/{id}":          adminOnly,
	"DELETE /api/v1/admin/menu/modifier-groups/{id}":         adminOnly,
	"POST /api/v1/admin/menu/modifier-groups/{id}/modifiers": adminOnly,
	"PATCH /api/v1/admin/menu/modifiers/{id}":                adminOnly,
	"DELETE /api/v1/admin/menu/modifiers/{id}":               adminOnly,
	"GET /api/v1/admin/areas":                                adminOnly,
	"POST /api/v1/admin/areas":                               adminOnly,
	"PATCH /api/v1/admin/areas/{id}":                         adminOnly,
	"DELETE /api/v1/admin/areas/{id}":                        adminOnly,
	"GET /api/v1/admin/tables":                               adminOnly,
	"POST /api/v1/admin/tables":                              adminOnly,
	"GET /api/v1/admin/tables/qr-cards.pdf":                  adminOnly,
	"GET /api/v1/admin/tables/{id}":                          adminOnly,
	"PATCH /api/v1/admin/tables/{id}":                        adminOnly,
	"DELETE /api/v1/admin/tables/{id}":                       adminOnly,
	"POST /api/v1/admin/tables/{id}/qr/regenerate":           adminOnly,
	"GET /api/v1/admin/tables/{id}/qr.png":                   adminOnly,
	"GET /api/v1/admin/settings":                             adminOnly,
	"PATCH /api/v1/admin/settings":                           adminOnly,
	"GET /api/v1/admin/staff":                                adminOnly,
	"POST /api/v1/admin/staff":                               adminOnly,
	"PATCH /api/v1/admin/staff/{id}":                         adminOnly,
	"POST /api/v1/admin/staff/{id}/reset-pin":                adminOnly,
	"POST /api/v1/admin/staff/{id}/reset-password":           adminOnly,
	"POST /api/v1/admin/staff/{id}/reset-totp":               adminOnly,
	"GET /api/v1/admin/devices":                              adminOnly,
	"POST /api/v1/admin/devices":                             adminOnly,
	"POST /api/v1/admin/devices/{id}/revoke":                 adminOnly,
	"GET /api/v1/admin/training":                             adminOnly,
	"POST /api/v1/admin/training/reset":                      adminOnly,
	"GET /api/v1/staff/auth/training":                        anyone,
	"GET /api/v1/outlet":                                     signedIn,

	"POST /api/v1/staff/sessions/{id}/discounts":                      floorStaff,
	"POST /api/v1/staff/sessions/{id}/discounts/{discount_id}/remove": floorStaff,
	"POST /api/v1/staff/sessions/{id}/split":                          floorStaff,
	"POST /api/v1/staff/sessions/{id}/move":                           floorStaff,
	"POST /api/v1/staff/sessions/{id}/merge":                          floorStaff,
	"POST /api/v1/staff/sessions/{id}/bill-requested":                 floorStaff,
	"POST /api/v1/staff/service-requests/{id}/resolve":                floorStaff,
	"POST /api/v1/guest/sessions/{id}/service-requests":               guestOnly,
	"GET /api/v1/admin/reports/{name}":                                adminOnly,
	"POST /api/v1/staff/orders/{id}/approve":                          floorStaff,
	"POST /api/v1/staff/orders/{id}/reject":                           floorStaff,
	"GET /api/v1/staff/floor-staff":                                   floorStaff,
	"POST /api/v1/staff/assignments":                                  floorStaff,
	"POST /api/v1/staff/assignments/clear":                            managers,
	"GET /api/v1/admin/audit":                                         adminOnly,
	"GET /api/v1/admin/audit/actions":                                 adminOnly,
	"POST /api/v1/guest/sessions/{id}/game-ticket":                    guestOnly,
	"GET /games/healthz":                                              anyone,
	"GET /games/ws":                                                   anyone,
}

// registeredRoutes finds every mux.Handle/HandleFunc pattern in the source, so a new route that is
// missing from the matrix fails this test.
func registeredRoutes(t *testing.T) []string {
	t.Helper()
	root, _ := filepath.Abs("../..")
	var routes []string
	err := filepath.WalkDir(filepath.Join(root, "internal"), func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(p, ".go") || strings.HasSuffix(p, "_test.go") {
			return err
		}
		f, err := parser.ParseFile(token.NewFileSet(), p, nil, 0)
		if err != nil {
			return err
		}
		ast.Inspect(f, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok || len(call.Args) == 0 {
				return true
			}
			sel, ok := call.Fun.(*ast.SelectorExpr)
			if !ok || (sel.Sel.Name != "Handle" && sel.Sel.Name != "HandleFunc") {
				return true
			}
			if id, ok := sel.X.(*ast.Ident); !ok || id.Name != "mux" {
				return true
			}
			if lit, ok := call.Args[0].(*ast.BasicLit); ok {
				if s, err := strconv.Unquote(lit.Value); err == nil {
					routes = append(routes, s)
				}
			}
			return true
		})
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return routes
}

func TestAuthorizationMatrix(t *testing.T) {
	f := newFixture(t)
	e := f.e

	// Every registered route (except the catch-alls) has an explicit expectation, and vice versa.
	reg := registeredRoutes(t)
	for _, r := range reg {
		if r == "/" || r == "GET /" {
			continue
		}
		if _, ok := matrix[r]; !ok {
			t.Errorf("route %q has no authorisation expectation in the matrix", r)
		}
	}
	for r := range matrix {
		if !slices.Contains(reg, r) {
			t.Errorf("matrix lists %q but no such route is registered", r)
		}
	}

	// Principals.
	mk := func(name string, roles []string, phone string) *client {
		w := f.admin.must(201, "POST", "/api/v1/admin/staff", map[string]any{"name": name, "phone": phone, "roles": roles})
		l := e.client("").must(200, "POST", "/api/v1/staff/auth/login", map[string]any{"phone": phone, "pin": w["secrets"].(map[string]any)["pin"]})
		return e.client("Bearer " + l["access_token"].(string))
	}
	noMFA := e.client("").must(200, "POST", "/api/v1/staff/auth/login", map[string]any{"email": "admin@example.test", "password": "correct-horse-battery"})
	kdsDev := f.admin.must(201, "POST", "/api/v1/admin/devices", map[string]any{"kind": "kds", "name": "K"})
	guest := f.guest()
	sid, _ := f.seat(t, guest, "T1", 2)
	who := map[string]*client{
		"anon":       e.client(""),
		"guest":      guest,
		"kds":        e.client("Device " + kdsDev["device_token"].(string)),
		"waiter":     f.waiter,
		"chef":       mk("Chef", []string{"chef"}, "+919811111111"),
		"manager":    mk("Manager", []string{"manager"}, "+919822222222"),
		"admin":      e.adminClientAt(30 * time.Second),
		"adminNoMFA": e.client("Bearer " + noMFA["access_token"].(string)),
	}

	fake := uuid.NewString()
	fill := func(route string) (string, string) {
		method, path, _ := strings.Cut(route, " ")
		path = strings.ReplaceAll(path, "/guest/sessions/{id}", "/guest/sessions/"+sid) // the guest's own session
		path = strings.ReplaceAll(path, "{qr_code}", f.tables["T1"]["qr_code"].(string))
		path = strings.ReplaceAll(path, "{device_id}", fake)
		path = strings.ReplaceAll(path, "{discount_id}", fake)
		path = strings.ReplaceAll(path, "{name}", "daily-sales")
		path = strings.ReplaceAll(path, "{id}", fake)
		return method, path
	}
	for route, allowed := range matrix {
		if route == "GET /ws" {
			continue // WebSocket upgrade: covered by the events tests
		}
		method, path := fill(route)
		for name, c := range who {
			r := c.do(method, path, map[string]any{})
			denied := r.Status == 401 || r.Status == 403
			if slices.Contains(allowed, name) {
				// Allowed callers may still get 400/404/409…, but never an auth refusal — except
				// where the body says it's about something else (e.g. a manager approval).
				if denied && !strings.Contains(string(r.Body), "manager_approval_required") && !strings.Contains(string(r.Body), "totp_required") &&
					!strings.Contains(string(r.Body), "invalid_credentials") && !strings.Contains(string(r.Body), "refresh_invalid") {
					t.Errorf("%s as %s: refused %d %s", route, name, r.Status, r.Body)
				}
			} else if !denied {
				t.Errorf("%s as %s: expected 401/403, got %d %.120s", route, name, r.Status, r.Body)
			} else if name == "anon" && r.Status != 401 {
				t.Errorf("%s anonymous: expected 401, got %d", route, r.Status)
			}
		}
	}
}

// A second outlet's staff can't see or touch the first outlet's tables, sessions or items, even with
// their real ids (10.2 ownership checks).
func TestOutletIsolation(t *testing.T) {
	f := newFixture(t)
	e := f.e
	ctx := context.Background()
	q := e.app.DB.Q()

	other, err := q.CreateOutlet(ctx, dbgen.CreateOutletParams{Name: "Other Café", Currency: "INR", Timezone: "Asia/Kolkata", Settings: []byte("{}")})
	if err != nil {
		t.Fatal(err)
	}
	pinHash, _ := crypto.HashSecret("482913")
	phone := "+919833333333"
	if _, err := q.CreateStaff(ctx, dbgen.CreateStaffParams{OutletID: other.ID, Name: "Other waiter", Phone: &phone, PinHash: &pinHash, Roles: []string{"waiter", "manager"}}); err != nil {
		t.Fatal(err)
	}
	l := e.client("").must(200, "POST", "/api/v1/staff/auth/login", map[string]any{"outlet_id": other.ID, "phone": phone, "pin": "482913"})
	stranger := e.client("Bearer " + l["access_token"].(string))

	guest := f.guest()
	sid, pin := f.seat(t, guest, "T1", 2)
	ord := guest.must(201, "POST", "/api/v1/guest/sessions/"+sid+"/orders", map[string]any{"items": []any{f.colaLine(1)}, "pin": pin}, "Idempotency-Key", "iso")
	item := itemIDs(ord["order"].(map[string]any))[0]
	t1 := f.tables["T1"]["id"].(string)

	for _, c := range []struct{ method, path string }{
		{"GET", "/api/v1/staff/sessions/" + sid},
		{"GET", "/api/v1/staff/sessions/" + sid + "/bill"},
		{"POST", "/api/v1/staff/sessions/" + sid + "/pin/regenerate"},
		{"POST", "/api/v1/staff/sessions/" + sid + "/payments"},
		{"POST", "/api/v1/staff/sessions/" + sid + "/close"},
		{"POST", "/api/v1/staff/sessions/" + sid + "/orders"},
		{"POST", "/api/v1/staff/order-items/" + item + "/void"},
		{"PATCH", "/api/v1/staff/tables/" + t1 + "/state"},
	} {
		body := map[string]any{}
		switch {
		case strings.HasSuffix(c.path, "/payments"):
			body = map[string]any{"method": "cash", "amount": 100}
		case strings.HasSuffix(c.path, "/orders"):
			body = map[string]any{"items": []any{f.colaLine(1)}}
		case strings.HasSuffix(c.path, "/void"):
			body = map[string]any{"reason": "x"}
		case strings.HasSuffix(c.path, "/state"):
			body = map[string]any{"state": "reserved", "version": 2}
		}
		r := stranger.do(c.method, c.path, body, "Idempotency-Key", uuid.NewString())
		if r.Status < 400 || r.Status == 500 {
			t.Errorf("%s %s from another outlet: %d %s", c.method, c.path, r.Status, r.Body)
		}
	}
	if r := stranger.do("POST", "/api/v1/staff/order-items/serve", map[string]any{"item_ids": []string{item}}); r.Status != 404 {
		t.Errorf("serve another outlet's item: %d", r.Status)
	}
	if fl := stranger.must(200, "GET", "/api/v1/staff/floor", nil); len(fl["areas"].([]any)) != 0 {
		t.Errorf("another outlet's floor leaked: %v", fl["areas"])
	}
	// The other outlet's guest device can't reach this outlet's table by its QR code.
	gd := e.client("").must(201, "POST", "/api/v1/guest/devices", map[string]any{"outlet_id": other.ID})
	og := e.client("Device " + gd["device_token"].(string))
	if r := og.do("GET", "/api/v1/guest/tables/"+f.tables["T1"]["qr_code"].(string), nil); r.Status != 404 {
		t.Errorf("guest of another outlet read a table: %d", r.Status)
	}
	if r := og.do("POST", "/api/v1/guest/sessions/"+sid+"/join", nil); r.Status != 404 {
		t.Errorf("guest of another outlet joined a session: %d %s", r.Status, r.Body)
	}
}

// Secrets shown once (staff PIN, TOTP secret, device token) must never be persisted by the
// idempotency cache, even when the client sends an Idempotency-Key.
func TestSecretsNeverCached(t *testing.T) {
	f := newFixture(t)
	ad := f.admin
	st := ad.must(201, "POST", "/api/v1/admin/staff", map[string]any{"name": "Kiran", "phone": "+919844444444", "email": "kiran@example.test", "password": "a-long-password", "roles": []string{"admin"}}, "Idempotency-Key", "s1")
	pin := st["secrets"].(map[string]any)["pin"].(string)
	totp := st["secrets"].(map[string]any)["totp_secret"].(string)
	id := st["staff"].(map[string]any)["id"].(string)
	reset := ad.must(200, "POST", "/api/v1/admin/staff/"+id+"/reset-pin", nil, "Idempotency-Key", "s2")
	dev := ad.must(201, "POST", "/api/v1/admin/devices", map[string]any{"kind": "kds", "name": "K"}, "Idempotency-Key", "s3")
	// A normal create is still cached (the middleware still works).
	ad.must(201, "POST", "/api/v1/admin/areas", map[string]any{"name": "Patio"}, "Idempotency-Key", "s4")

	rows, err := f.e.app.DB.Pool.Query(context.Background(), "SELECT key, convert_from(coalesce(response_body, ''), 'UTF8') FROM idempotency_keys")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	keys := map[string]string{}
	for rows.Next() {
		var k, body string
		if err := rows.Scan(&k, &body); err != nil {
			t.Fatal(err)
		}
		keys[k] = body
	}
	for _, secret := range []string{pin, totp, reset["pin"].(string), dev["device_token"].(string)} {
		for k, body := range keys {
			if strings.Contains(body, secret) {
				t.Fatalf("secret persisted by idempotency key %s", k)
			}
		}
	}
	if _, ok := keys["s4"]; !ok {
		t.Fatal("ordinary creates should still be cached")
	}
	for _, k := range []string{"s1", "s2", "s3"} {
		if _, ok := keys[k]; ok {
			t.Fatalf("secret-bearing route %s went through the cache", k)
		}
	}
}
