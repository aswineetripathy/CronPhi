package app_test

// Play Game While You Wait (Play Game PRD): the backend's ticket endpoint and its pass-through to a
// real game server, with the game server following the outbox (checkout, admin switch).

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/google/uuid"

	"github.com/aswineetripathy/cronphi/internal/games/feed"
	"github.com/aswineetripathy/cronphi/internal/games/server"
	"github.com/aswineetripathy/cronphi/internal/platform/config"
)

type gameConn struct {
	t    *testing.T
	conn *websocket.Conn
}

func dialGames(t *testing.T, base, tk string) *gameConn {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	conn, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(base, "http")+"/games/ws", nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.CloseNow() })
	g := &gameConn{t: t, conn: conn}
	g.send(map[string]any{"t": "hello", "ticket": tk})
	return g
}

func (g *gameConn) send(m map[string]any) {
	b, _ := json.Marshal(m)
	if err := g.conn.Write(context.Background(), websocket.MessageText, b); err != nil {
		g.t.Fatal(err)
	}
}

func (g *gameConn) next(typ string) map[string]any {
	g.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	for {
		_, data, err := g.conn.Read(ctx)
		if err != nil {
			g.t.Fatalf("waiting for %s: %v", typ, err)
		}
		var m map[string]any
		_ = json.Unmarshal(data, &m)
		if m["t"] == typ {
			return m
		}
	}
}

func TestPlayGameTicketsAndGameServer(t *testing.T) {
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	// The game server, behind the backend's /games/ pass-through, following the same database.
	gcfg := server.Defaults()
	gcfg.PublicKey = pub
	var gs *server.Server
	var upstream *url.URL
	gts := httptest.NewUnstartedServer(nil)
	upstream, _ = url.Parse("http://" + gts.Listener.Addr().String())
	f := newFixture(t, func(c *config.Config) { c.GameTicketKey, c.GamesUpstream = priv, upstream })
	fd := feed.New(f.e.db, func(o, s uuid.UUID) { gs.SessionClosed(o, s) })
	gcfg.GamesEnabled = fd.GamesEnabled
	gs = server.New(gcfg)
	gts.Config.Handler = gs.Handler()
	gts.Start()
	t.Cleanup(gts.Close)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go func() { _ = fd.Run(ctx) }()
	time.Sleep(100 * time.Millisecond) // the feed starts from the newest event

	w := f.waiter
	guest := f.guest()
	sr := guest.must(201, "POST", "/api/v1/guest/seat-requests", map[string]any{"qr_code": f.tables["T3"]["qr_code"], "party_size": 2, "guest_name": "Asha"})
	sess := w.must(200, "POST", "/api/v1/staff/seat-requests/"+sr["id"].(string)+"/confirm", map[string]any{})["session"].(map[string]any)
	sid, pin := sess["id"].(string), sess["pin"].(string)

	// The guest's session says games are on and carries their name for the nickname (G-10).
	gv := guest.must(200, "GET", "/api/v1/guest/sessions/"+sid, nil)
	if gv["games"].(map[string]any)["enabled"] != true || gv["guest_name"] != "Asha" {
		t.Fatalf("guest session games fields: %v %v", gv["games"], gv["guest_name"])
	}
	// Only a PIN-verified phone gets a ticket (PRD 7.2).
	if r := guest.do("POST", "/api/v1/guest/sessions/"+sid+"/game-ticket", map[string]any{"nickname": "Asha"}); r.Status != 403 {
		t.Fatalf("unverified: %d %s", r.Status, r.Body)
	}
	guest.must(201, "POST", "/api/v1/guest/sessions/"+sid+"/orders", map[string]any{"items": []any{f.colaLine(1)}, "pin": pin}, "Idempotency-Key", "g1")
	for _, bad := range []string{"A", "ThirteenChars", "shithead"} {
		if r := guest.do("POST", "/api/v1/guest/sessions/"+sid+"/game-ticket", map[string]any{"nickname": bad}); r.Status != 400 {
			t.Fatalf("nickname %q: %d", bad, r.Status)
		}
	}
	tr := guest.must(200, "POST", "/api/v1/guest/sessions/"+sid+"/game-ticket", map[string]any{"nickname": "  Asha  "})
	if tr["nickname"] != "Asha" || tr["table"] != "T3" || !strings.HasPrefix(tr["ticket"].(string), "g1.") {
		t.Fatalf("ticket %v", tr)
	}
	exp, _ := time.Parse(time.RFC3339, tr["expires_at"].(string))
	if d := time.Until(exp); d < 119*time.Minute || d > 121*time.Minute {
		t.Fatalf("tickets last two hours: %v", d)
	}

	// Through the backend's pass-through: the game server checks the ticket and lets her in.
	if r := f.e.client("").do("GET", "/games/healthz", nil); r.Status != 200 {
		t.Fatalf("games health via the backend: %d", r.Status)
	}
	g := dialGames(t, f.e.srv.URL, tr["ticket"].(string))
	if wm := g.next("welcome"); wm["nickname"] != "Asha" || wm["table"] != "T3" {
		t.Fatalf("welcome %v", wm)
	}
	g.send(map[string]any{"t": "room.create", "game": "four_in_a_row", "name": "Table Three", "pin": "4827"})
	if rs := g.next("room.state"); rs["room"].(map[string]any)["name"] != "Table Three" {
		t.Fatalf("room %v", rs)
	}

	// G-52: the table pays and closes; the game server hears it from the outbox and removes her.
	w.must(201, "POST", "/api/v1/staff/sessions/"+sid+"/payments", map[string]any{"method": "cash", "amount": num(billOf(t, w, sid)["balance"])})
	w.must(200, "POST", "/api/v1/staff/sessions/"+sid+"/close", nil)
	if k := g.next("kicked"); k["message"] != "Your table has checked out" {
		t.Fatalf("checkout %v", k)
	}
	if r := guest.do("POST", "/api/v1/guest/sessions/"+sid+"/game-ticket", map[string]any{"nickname": "Asha"}); r.Status != 409 {
		t.Fatalf("ticket after checkout: %d", r.Status)
	}

	// G-04: the admin turns games off: no button, no tickets, and the game server refuses new
	// rooms at once (it hears the settings change).
	g2 := f.guest()
	sid2, pin2 := f.seat(t, g2, "T4", 2)
	g2.must(201, "POST", "/api/v1/guest/sessions/"+sid2+"/orders", map[string]any{"items": []any{f.colaLine(1)}, "pin": pin2}, "Idempotency-Key", "g2")
	tk2 := g2.must(200, "POST", "/api/v1/guest/sessions/"+sid2+"/game-ticket", map[string]any{"nickname": "Ravi"})["ticket"].(string)
	f.admin.must(200, "PATCH", "/api/v1/admin/settings", map[string]any{"settings": map[string]any{"games_enabled": false}})
	if gv := g2.must(200, "GET", "/api/v1/guest/sessions/"+sid2, nil); gv["games"].(map[string]any)["enabled"] != false {
		t.Fatal("games should be off for guests")
	}
	if r := g2.do("POST", "/api/v1/guest/sessions/"+sid2+"/game-ticket", map[string]any{"nickname": "Ravi"}); r.Status != 409 || r.errCode(t) != "games_off" {
		t.Fatalf("ticket while off: %d %s", r.Status, r.Body)
	}
	c2 := dialGames(t, f.e.srv.URL, tk2)
	c2.next("welcome")
	deadline := time.Now().Add(5 * time.Second)
	for {
		c2.send(map[string]any{"t": "room.create", "game": "four_in_a_row", "name": "Late Game", "pin": "4827"})
		m := c2.next("error")
		if m["code"] == "games_off" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("create while off: %v", m)
		}
		time.Sleep(100 * time.Millisecond)
	}
}

func TestGamesUnavailableWithoutConfiguration(t *testing.T) {
	f := newFixture(t) // no ticket key, no game server
	guest := f.guest()
	sid, pin := f.seat(t, guest, "T1", 2)
	guest.must(201, "POST", "/api/v1/guest/sessions/"+sid+"/orders", map[string]any{"items": []any{f.colaLine(1)}, "pin": pin}, "Idempotency-Key", "u1")
	if gv := guest.must(200, "GET", "/api/v1/guest/sessions/"+sid, nil); gv["games"].(map[string]any)["enabled"] != false {
		t.Fatal("no PLAY GAME without a ticket key")
	}
	if r := guest.do("POST", "/api/v1/guest/sessions/"+sid+"/game-ticket", map[string]any{"nickname": "Asha"}); r.Status != 503 || r.errCode(t) != "games_unavailable" {
		t.Fatalf("ticket without a key: %d %s", r.Status, r.Body)
	}
	if r := f.e.client("").do("GET", "/games/healthz", nil); r.Status != 503 {
		t.Fatalf("health without a game server: %d", r.Status)
	}
}
