package server

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/google/uuid"

	"github.com/aswineetripathy/cronphi/internal/games/rules"
	"github.com/aswineetripathy/cronphi/internal/games/ticket"
)

type env struct {
	t      *testing.T
	srv    *Server
	ts     *httptest.Server
	priv   ed25519.PrivateKey
	outlet uuid.UUID
}

func fast(c *Config) {
	c.TurnTime = 2 * time.Second
	c.AutoPlayDelay = 150 * time.Millisecond
	c.Reconnect = 600 * time.Millisecond
	c.Sweep = 50 * time.Millisecond
	c.HelloTimeout = time.Second
}

func newEnv(t *testing.T, tweak ...func(*Config)) *env {
	t.Helper()
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	cfg := Defaults()
	cfg.PublicKey = pub
	fast(&cfg)
	for _, f := range tweak {
		f(&cfg)
	}
	s := New(cfg)
	ts := httptest.NewServer(s.Handler())
	t.Cleanup(ts.Close)
	return &env{t: t, srv: s, ts: ts, priv: priv, outlet: uuid.New()}
}

func (e *env) ticket(nick, table string, session, device uuid.UUID) string {
	tk, err := ticket.Sign(e.priv, ticket.Claims{Outlet: e.outlet, Session: session, Device: device, Table: table, Nick: nick,
		Exp: time.Now().Add(time.Hour).Unix()})
	if err != nil {
		e.t.Fatal(err)
	}
	return tk
}

type bot struct {
	t      *testing.T
	conn   *websocket.Conn
	in     chan map[string]any
	closed chan websocket.StatusCode
	pid    string
	device uuid.UUID
	sess   uuid.UUID
	nick   string
	table  string
	game   map[string]any // the latest game.state
	mu     sync.Mutex
}

// guest connects a new device at a table (each guest has their own table session unless shared).
func (e *env) guest(nick, table string, session ...uuid.UUID) *bot {
	s := uuid.New()
	if len(session) > 0 {
		s = session[0]
	}
	b := e.connect(nick, table, s, uuid.New())
	return b
}

func (e *env) connect(nick, table string, session, device uuid.UUID) *bot {
	e.t.Helper()
	b := e.dial(device, session)
	b.nick, b.table = nick, table
	b.send(map[string]any{"t": "hello", "ticket": e.ticket(nick, table, session, device)})
	w := b.next("welcome")
	b.pid = w["player_id"].(string)
	return b
}

func (e *env) dial(device, session uuid.UUID) *bot {
	e.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	conn, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(e.ts.URL, "http")+"/games/ws", nil)
	if err != nil {
		e.t.Fatal(err)
	}
	conn.SetReadLimit(1 << 20)
	b := &bot{t: e.t, conn: conn, in: make(chan map[string]any, 512), closed: make(chan websocket.StatusCode, 1), device: device, sess: session}
	go func() {
		for {
			_, data, err := conn.Read(context.Background())
			if err != nil {
				b.closed <- websocket.CloseStatus(err)
				close(b.in)
				return
			}
			var m map[string]any
			_ = json.Unmarshal(data, &m)
			if m["t"] == "ping" {
				_ = conn.Write(context.Background(), websocket.MessageText, []byte(`{"t":"pong"}`))
				continue
			}
			if m["t"] == "game.state" {
				b.mu.Lock()
				b.game = m
				b.mu.Unlock()
			}
			b.in <- m
		}
	}()
	e.t.Cleanup(func() { _ = conn.CloseNow() })
	return b
}

func (b *bot) send(m map[string]any) {
	b.t.Helper()
	data, _ := json.Marshal(m)
	if err := b.conn.Write(context.Background(), websocket.MessageText, data); err != nil {
		b.t.Fatalf("send %v: %v", m, err)
	}
}

// next waits for a message of type typ, skipping others.
func (b *bot) next(typ string) map[string]any {
	b.t.Helper()
	timeout := time.After(5 * time.Second)
	for {
		select {
		case m, ok := <-b.in:
			if !ok {
				b.t.Fatalf("%s: connection closed waiting for %s", b.nick, typ)
			}
			if m["t"] == typ {
				return m
			}
		case <-timeout:
			b.t.Fatalf("%s: no %s", b.nick, typ)
		}
	}
}

// until waits for a message of type typ that satisfies ok.
func (b *bot) until(typ string, ok func(map[string]any) bool) map[string]any {
	b.t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		m := b.next(typ)
		if ok(m) {
			return m
		}
	}
	b.t.Fatalf("%s: condition on %s never met", b.nick, typ)
	return nil
}

func (b *bot) err(code string) map[string]any {
	b.t.Helper()
	m := b.next("error")
	if m["code"] != code {
		b.t.Fatalf("%s: want error %s, got %v", b.nick, code, m)
	}
	return m
}

func (b *bot) closeCode() websocket.StatusCode {
	b.t.Helper()
	select {
	case c := <-b.closed:
		return c
	case <-time.After(5 * time.Second):
		b.t.Fatalf("%s: still connected", b.nick)
		return 0
	}
}

func (b *bot) latest() map[string]any {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.game
}

func roomOf(m map[string]any) map[string]any { return m["room"].(map[string]any) }

func nicks(m map[string]any) []string {
	var out []string
	for _, p := range roomOf(m)["players"].([]any) {
		out = append(out, p.(map[string]any)["nickname"].(string))
	}
	return out
}

func (e *env) create(host *bot, game, name, pin string) map[string]any {
	e.t.Helper()
	host.send(map[string]any{"t": "room.create", "game": game, "name": name, "pin": pin})
	return host.next("room.state")
}

func (e *env) joinOK(b *bot, name, pin string) map[string]any {
	e.t.Helper()
	b.send(map[string]any{"t": "room.join", "name": name, "pin": pin})
	return b.next("room.state")
}

// ---------------------------------------------------------------- tests

func TestHelloAndTickets(t *testing.T) {
	e := newEnv(t)
	// Anything before hello closes the socket.
	b := e.dial(uuid.New(), uuid.New())
	b.send(map[string]any{"t": "room.join", "name": "x", "pin": "1111"})
	if c := b.closeCode(); c != codeHelloFirst {
		t.Fatalf("no hello: %d", c)
	}
	// A forged or expired ticket is refused.
	b = e.dial(uuid.New(), uuid.New())
	_, other, _ := ed25519.GenerateKey(rand.Reader)
	forged, _ := ticket.Sign(other, ticket.Claims{Outlet: e.outlet, Session: uuid.New(), Device: uuid.New(), Exp: time.Now().Add(time.Hour).Unix()})
	b.send(map[string]any{"t": "hello", "ticket": forged})
	if c := b.closeCode(); c != codeBadTicket {
		t.Fatalf("forged ticket: %d", c)
	}
	b = e.dial(uuid.New(), uuid.New())
	old, _ := ticket.Sign(e.priv, ticket.Claims{Outlet: e.outlet, Session: uuid.New(), Device: uuid.New(), Exp: time.Now().Add(-time.Second).Unix()})
	b.send(map[string]any{"t": "hello", "ticket": old})
	if c := b.closeCode(); c != codeBadTicket {
		t.Fatalf("expired ticket: %d", c)
	}
	// A good one is welcomed, with the nickname and table from the ticket.
	g := e.guest("Asha", "T4")
	if g.pid == "" {
		t.Fatal("player id")
	}
}

func TestCreateJoinAndLobbyRules(t *testing.T) {
	e := newEnv(t)
	host := e.guest("Asha", "T4")
	for _, bad := range []struct{ game, name, pin, code string }{
		{"chess", "Fun Room", "4827", "unknown_game"},
		{rules.ClashID, "ab", "4827", "bad_name"},
		{rules.ClashID, "room#1", "4827", "bad_name"},
		{rules.ClashID, "shitty room", "4827", "name_blocked"},
		{rules.ClashID, "Fun Room", "1234", "bad_pin"},
		{rules.ClashID, "Fun Room", "0000", "bad_pin"},
		{rules.ClashID, "Fun Room", "99", "bad_pin"},
	} {
		host.send(map[string]any{"t": "room.create", "game": bad.game, "name": bad.name, "pin": bad.pin})
		host.err(bad.code)
	}
	rs := e.create(host, rules.ClashID, "  Fun   Room ", "4827")
	r := roomOf(rs)
	if r["name"] != "Fun Room" || r["pin"] != "4827" || r["host"] != host.pid || r["state"] != "lobby" || r["max_players"].(float64) != 6 {
		t.Fatalf("host's lobby: %v", r)
	}
	// G-22: names are unique ignoring case; G-61: one room per device.
	other := e.guest("Ravi", "T7")
	other.send(map[string]any{"t": "room.create", "game": rules.FourRowID, "name": "FUN ROOM", "pin": "5826"})
	other.err("name_taken")
	host.send(map[string]any{"t": "room.create", "game": rules.FourRowID, "name": "Second", "pin": "4827"})
	host.err("already_in_room")

	// G-31 errors; the PIN is never in a guest's copy; a duplicate nickname gets a number (G-33).
	other.send(map[string]any{"t": "room.join", "name": "Nope", "pin": "4827"})
	other.err("room_not_found")
	other.send(map[string]any{"t": "room.join", "name": "fun room", "pin": "4826"})
	if m := other.err("wrong_pin"); m["message"] != "Wrong PIN (4 tries left)" {
		t.Fatalf("wrong PIN wording: %v", m["message"])
	}
	j := e.joinOK(other, "fun room", "4827")
	if roomOf(j)["pin"] != nil || roomOf(j)["host"] != host.pid {
		t.Fatalf("guest's copy: %v", roomOf(j))
	}
	asha2 := e.guest("asha", "T9")
	e.joinOK(asha2, "Fun Room", "4827")
	h := host.until("room.state", func(m map[string]any) bool { return len(nicks(m)) == 3 })
	if fmt.Sprint(nicks(h)) != "[Asha Ravi asha 2]" {
		t.Fatalf("nicknames %v", nicks(h))
	}
	if p := roomOf(h)["players"].([]any)[2].(map[string]any); p["table"] != "T9" || p["host"] != false || p["connected"] != true {
		t.Fatalf("players carry their table: %v", p)
	}
	// Joined players can't join elsewhere, and starts need the host.
	other.send(map[string]any{"t": "room.join", "name": "Fun Room", "pin": "4827"})
	other.err("already_in_room")
	other.send(map[string]any{"t": "room.start"})
	other.err("not_host")
}

func TestPINLockouts(t *testing.T) {
	e := newEnv(t)
	host := e.guest("Asha", "T4")
	e.create(host, rules.ClashID, "Lockout", "4827")
	// G-32: 5 wrong PINs from one device lock it for 5 minutes, even with the right PIN.
	g := e.guest("Ravi", "T5")
	for left := 4; left >= 1; left-- {
		g.send(map[string]any{"t": "room.join", "name": "Lockout", "pin": "1111"})
		if m := g.err("wrong_pin"); int(m["details"].(map[string]any)["tries_left"].(float64)) != left {
			t.Fatalf("tries left %v", m)
		}
	}
	g.send(map[string]any{"t": "room.join", "name": "Lockout", "pin": "1111"})
	g.err("pin_locked")
	g.send(map[string]any{"t": "room.join", "name": "Lockout", "pin": "4827"})
	g.err("pin_locked")
	// PRD 7.2: 20 wrong PINs on one room from any devices stop joins; the host sees it.
	for i := 0; i < 15; i++ {
		x := e.guest(fmt.Sprintf("G%d", i), "T6")
		x.send(map[string]any{"t": "room.join", "name": "Lockout", "pin": "2222"})
		x.err("wrong_pin")
	}
	if m := host.until("room.state", func(m map[string]any) bool { return roomOf(m)["joins_locked"] == true }); m == nil {
		t.Fatal("host should see the lock")
	}
	y := e.guest("Late", "T8")
	y.send(map[string]any{"t": "room.join", "name": "Lockout", "pin": "4827"})
	y.err("joins_locked")
}

// atLeast waits until the bot has seen a game state of at least version v and returns it.
func (b *bot) atLeast(v float64) map[string]any {
	b.t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if g := b.latest(); g != nil && g["version"].(float64) >= v {
			return g
		}
		time.Sleep(2 * time.Millisecond)
	}
	b.t.Fatalf("%s: never saw version %v", b.nick, v)
	return nil
}

// playOut moves for whoever's turn it is until the game ends; pick chooses from that seat's view.
func playOut(t *testing.T, bots []*bot, pick func(view map[string]any) map[string]any) map[string]any {
	t.Helper()
	bySeat := map[int]*bot{}
	for _, b := range bots {
		g := b.atLeast(0)
		bySeat[int(g["your_seat"].(float64))] = b
	}
	g := bots[0].atLeast(0)
	for range 3000 {
		if g["finished"] == true {
			return g
		}
		mover := bySeat[int(g["turn"].(float64))]
		mg := mover.atLeast(g["version"].(float64))
		if mg["finished"] == true {
			return mg
		}
		mover.send(map[string]any{"t": "game.action", "version": mg["version"], "action": pick(mg["view"].(map[string]any))})
		g = bots[0].atLeast(mg["version"].(float64) + 1)
	}
	t.Fatal("game never ended")
	return nil
}

// Bots move far faster than people; the 10-a-second limit has its own test.
func botSpeed(c *Config) { c.RatePerSecond = 1000 }

func TestFourInARowGameRematchAndClose(t *testing.T) {
	e := newEnv(t, botSpeed)
	a, b := e.guest("Asha", "T4"), e.guest("Ravi", "T7")
	e.create(a, rules.FourRowID, "Duel", "4827")
	a.send(map[string]any{"t": "room.start"})
	a.err("not_enough_players")
	e.joinOK(b, "Duel", "4827")
	c := e.guest("Third", "T2")
	c.send(map[string]any{"t": "room.join", "name": "Duel", "pin": "4827"})
	c.err("room_full")
	a.send(map[string]any{"t": "room.start"})
	ga, gb := a.next("game.state"), b.next("game.state")
	if ga["your_seat"] == gb["your_seat"] || ga["turn_seconds"].(float64) != 2 || ga["turn_ms"].(float64) <= 0 {
		t.Fatalf("seats and timer: %v / %v", ga, gb)
	}
	c.send(map[string]any{"t": "room.join", "name": "Duel", "pin": "4827"})
	c.err("game_started")
	// Out of turn, stale version, illegal column.
	turn := int(ga["turn"].(float64))
	idle, mover := b, a
	if int(gb["your_seat"].(float64)) == turn {
		idle, mover = a, b
	}
	idle.send(map[string]any{"t": "game.action", "version": ga["version"], "action": map[string]any{"column": 3}})
	idle.err("not_your_turn")
	mover.send(map[string]any{"t": "game.action", "version": 0, "action": map[string]any{"column": 3}})
	mover.err("stale_version")
	mover.send(map[string]any{"t": "game.action", "version": ga["version"], "action": map[string]any{"column": 9}})
	mover.err("illegal_move")
	// Everyone plays the leftmost open column: someone wins (column 0 fills up, then 1, …).
	end := playOut(t, []*bot{a, b}, func(v map[string]any) map[string]any {
		return map[string]any{"column": v["open"].([]any)[0]}
	})
	if end["winner"] == nil && end["draw"] != true {
		t.Fatalf("finished game: %v", end)
	}
	a.until("room.state", func(m map[string]any) bool { return roomOf(m)["state"] == "finished" })
	// G-45: only the host can play again or close.
	b.send(map[string]any{"t": "room.rematch"})
	b.err("not_host")
	a.send(map[string]any{"t": "room.rematch"})
	if g := a.until("game.state", func(m map[string]any) bool { return m["finished"] == false }); g["version"].(float64) <= end["version"].(float64) {
		t.Fatal("rematch is a new game")
	}
	a.send(map[string]any{"t": "room.close"})
	if m := b.next("room.closed"); m["reason"] != "host_closed" || m["message"] != "The host closed the room" {
		t.Fatalf("closed %v", m)
	}
	// The name is free again.
	e.create(c, rules.FourRowID, "duel", "5826")
}

func TestColourClashSixPlayersToAWinner(t *testing.T) {
	e := newEnv(t, botSpeed)
	var bots []*bot
	host := e.guest("P0", "T1")
	e.create(host, rules.ClashID, "Big Table", "4827")
	bots = append(bots, host)
	for i := 1; i < 6; i++ {
		b := e.guest(fmt.Sprintf("P%d", i), fmt.Sprintf("T%d", i+1))
		e.joinOK(b, "Big Table", "4827")
		bots = append(bots, b)
	}
	host.until("room.state", func(m map[string]any) bool { return len(nicks(m)) == 6 })
	host.send(map[string]any{"t": "room.start"})
	for _, b := range bots {
		g := b.next("game.state")
		v := g["view"].(map[string]any)
		if len(v["hand"].([]any)) != 7 || len(v["counts"].([]any)) != 6 {
			t.Fatalf("deal: %v", v)
		}
	}
	end := playOut(t, bots, func(v map[string]any) map[string]any {
		if p := v["playable"].([]any); len(p) > 0 {
			return map[string]any{"play": p[0], "colour": "red"}
		}
		if v["can_pass"] == true {
			return map[string]any{"pass": true}
		}
		return map[string]any{"draw": true}
	})
	w := int(end["winner"].(float64))
	if end["view"].(map[string]any)["counts"].([]any)[w].(float64) != 0 {
		t.Fatalf("the winner has no cards: %v", end)
	}
}

func TestTimeoutAwayPlayersAndSeatHold(t *testing.T) {
	e := newEnv(t, func(c *Config) { c.TurnTime = 400 * time.Millisecond; c.Reconnect = 1500 * time.Millisecond })
	a, b := e.guest("Asha", "T4"), e.guest("Ravi", "T7")
	e.create(a, rules.FourRowID, "Timers", "4827")
	e.joinOK(b, "Timers", "4827")
	a.send(map[string]any{"t": "room.start"})
	g := a.next("game.state")
	// G-42: nobody moves; the server makes the default move (centre column).
	g2 := a.until("game.state", func(m map[string]any) bool { return m["version"].(float64) > g["version"].(float64) })
	last := g2["view"].(map[string]any)["last"].(map[string]any)
	if last["auto"] != true || last["column"].(float64) != 3 {
		t.Fatalf("default move: %v", last)
	}
	// G-43: Ravi's phone drops; his seat is kept, shown as away, and his turns are auto-played.
	_ = b.conn.CloseNow()
	a.until("room.state", func(m map[string]any) bool {
		for _, p := range roomOf(m)["players"].([]any) {
			if p.(map[string]any)["nickname"] == "Ravi" && p.(map[string]any)["connected"] == false {
				return true
			}
		}
		return false
	})
	// He comes back within the window: same seat, the game resumes on his phone.
	b2 := e.connect("Ravi", "T7", b.sess, b.device)
	if b2.pid != b.pid {
		t.Fatal("same player after reconnecting")
	}
	if g := b2.next("game.state"); g["your_seat"] == nil {
		t.Fatal("reconnected player gets the game")
	}
	// Gone for longer than the hold: removed; with one player left, Asha wins (PRD 6.1).
	_ = b2.conn.CloseNow()
	end := a.until("game.state", func(m map[string]any) bool { return m["finished"] == true })
	if int(end["winner"].(float64)) != int(end["your_seat"].(float64)) {
		t.Fatalf("remaining player wins: %v", end)
	}
	if m := a.until("room.state", func(m map[string]any) bool { return len(nicks(m)) == 1 }); roomOf(m)["state"] != "finished" {
		t.Fatal("room shows the result")
	}
}

func TestReplacedTabHostLeavesKickAndCheckout(t *testing.T) {
	e := newEnv(t)
	shared := uuid.New() // two phones at one table
	a := e.guest("Asha", "T4", shared)
	e.create(a, rules.ClashID, "Hosts", "4827")
	b, c := e.guest("Ravi", "T4", shared), e.guest("Meena", "T9")
	e.joinOK(b, "Hosts", "4827")
	e.joinOK(c, "Hosts", "4827")
	// Same device in another tab: the newer connection wins (PRD 7.3).
	c2 := e.connect("Meena", "T9", c.sess, c.device)
	if code := c.closeCode(); code != codeReplaced {
		t.Fatalf("older tab: %d", code)
	}
	c2.next("room.state")
	// G-41: the host removes a player in the lobby.
	a.send(map[string]any{"t": "room.kick", "player_id": c2.pid})
	if m := c2.next("kicked"); m["reason"] != "removed" {
		t.Fatalf("kicked %v", m)
	}
	// G-44: the host leaves; the next to join becomes host (and sees the PIN).
	a.send(map[string]any{"t": "room.leave"})
	m := b.until("room.state", func(m map[string]any) bool { return roomOf(m)["host"] == b.pid })
	if roomOf(m)["pin"] != "4827" {
		t.Fatal("the new host sees the PIN")
	}
	// G-52: Ravi's table checks out: he is removed with that message, and the empty room closes.
	e.srv.SessionClosed(e.outlet, shared)
	if m := b.next("kicked"); m["message"] != "Your table has checked out" {
		t.Fatalf("checkout %v", m)
	}
	waitRooms(t, e.srv, 0)
}

func waitRooms(t *testing.T, s *Server, n int) {
	t.Helper()
	for range 100 {
		if r, _ := s.Stats(); r == n {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	r, _ := s.Stats()
	t.Fatalf("rooms %d, want %d", r, n)
}

func TestRoomLimitsIdleAgeAndSwitchOff(t *testing.T) {
	enabled := true
	var mu sync.Mutex
	e := newEnv(t, func(c *Config) {
		c.MaxRooms = 2
		c.Idle = 300 * time.Millisecond
		c.MaxAge = time.Hour
		c.GamesEnabled = func(context.Context, uuid.UUID) bool { mu.Lock(); defer mu.Unlock(); return enabled }
	})
	a, b, c := e.guest("A1", "T1"), e.guest("B1", "T2"), e.guest("C1", "T3")
	e.create(a, rules.FourRowID, "Room One", "4827")
	e.create(b, rules.FourRowID, "Room Two", "4827")
	c.send(map[string]any{"t": "room.create", "game": rules.FourRowID, "name": "Room Three", "pin": "4827"})
	c.err("too_many_rooms") // G-62
	// G-60: no moves for the idle limit: the room closes and its name is free.
	if m := a.next("room.closed"); m["reason"] != "idle" {
		t.Fatalf("idle %v", m)
	}
	b.next("room.closed")
	waitRooms(t, e.srv, 0)
	// G-04: switched off: no new rooms.
	mu.Lock()
	enabled = false
	mu.Unlock()
	c.send(map[string]any{"t": "room.create", "game": rules.FourRowID, "name": "Room Three", "pin": "4827"})
	c.err("games_off")
}

func TestMaxAgeAndRateLimit(t *testing.T) {
	e := newEnv(t, func(c *Config) { c.MaxAge = 300 * time.Millisecond })
	a := e.guest("A1", "T1")
	e.create(a, rules.ClashID, "Short Life", "4827")
	if m := a.next("room.closed"); m["reason"] != "expired" {
		t.Fatalf("age limit %v", m)
	}
	// PRD 7.2: more than 10 messages a second are refused.
	for range 25 {
		a.send(map[string]any{"t": "ping"})
	}
	a.err("too_fast")
}

// The PRD 7.1 load: 50 rooms × 6 players = 300 connections; a move reaches every player fast.
func TestLoad300Connections(t *testing.T) {
	if testing.Short() {
		t.Skip("load test")
	}
	e := newEnv(t, func(c *Config) { c.TurnTime = time.Minute })
	type roomBots struct{ bots []*bot }
	rooms := make([]roomBots, 50)
	var wg sync.WaitGroup
	var fail error
	var fmu sync.Mutex
	for i := range rooms {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			defer func() {
				if r := recover(); r != nil {
					fmu.Lock()
					fail = fmt.Errorf("room %d: %v", i, r)
					fmu.Unlock()
				}
			}()
			host := e.guest("H", "T1")
			e.create(host, rules.ClashID, fmt.Sprintf("Load %d", i), "4827")
			rooms[i].bots = []*bot{host}
			for j := 1; j < 6; j++ {
				b := e.guest(fmt.Sprintf("P%d", j), "T2")
				e.joinOK(b, fmt.Sprintf("Load %d", i), "4827")
				rooms[i].bots = append(rooms[i].bots, b)
			}
		}(i)
	}
	wg.Wait()
	if fail != nil {
		t.Fatal(fail)
	}
	if r, c := e.srv.Stats(); r != 50 || c != 300 {
		t.Fatalf("rooms %d, connections %d", r, c)
	}
	for _, r := range rooms {
		r.bots[0].until("room.state", func(m map[string]any) bool { return len(nicks(m)) == 6 })
		r.bots[0].send(map[string]any{"t": "room.start"})
	}
	// In every room, the player to move plays (or draws); time until all six see it.
	var lat []time.Duration
	var lmu sync.Mutex
	for _, r := range rooms {
		wg.Add(1)
		go func(bots []*bot) {
			defer wg.Done()
			bySeat := map[int]*bot{}
			var g map[string]any
			for _, b := range bots {
				g = b.next("game.state")
				bySeat[int(g["your_seat"].(float64))] = b
			}
			for range 5 {
				mover := bySeat[int(g["turn"].(float64))]
				mg := mover.latest()
				v := mg["view"].(map[string]any)
				a := map[string]any{"draw": true}
				if p := v["playable"].([]any); len(p) > 0 {
					a = map[string]any{"play": p[0], "colour": "blue"}
				} else if v["can_pass"] == true {
					a = map[string]any{"pass": true}
				}
				start := time.Now()
				mover.send(map[string]any{"t": "game.action", "version": mg["version"], "action": a})
				for _, b := range bots {
					g = b.until("game.state", func(m map[string]any) bool { return m["version"].(float64) > mg["version"].(float64) })
				}
				lmu.Lock()
				lat = append(lat, time.Since(start))
				lmu.Unlock()
				if g["finished"] == true {
					return
				}
			}
		}(r.bots)
	}
	wg.Wait()
	p95 := percentile(lat, 0.95)
	// PRD 7.1: p95 under 300 ms (a few ms on a normal build). Under the race detector — the main
	// CI run and make test, on a shared runner with every package's tests in parallel — the same
	// moves take tens of times longer, so there latency is a regression budget only; CI enforces
	// the 300 ms target by running this test again without -race.
	budget := 300 * time.Millisecond
	if raceDetector {
		budget = 1500 * time.Millisecond
	}
	t.Logf("%d moves across 50 rooms, all six players updated: p95 %v (limit %v)", len(lat), p95, budget)
	if p95 > budget {
		t.Fatalf("p95 %v over %v", p95, budget)
	}
}

func percentile(d []time.Duration, p float64) time.Duration {
	if len(d) == 0 {
		return 0
	}
	s := append([]time.Duration(nil), d...)
	for i := range s {
		for j := i + 1; j < len(s); j++ {
			if s[j] < s[i] {
				s[i], s[j] = s[j], s[i]
			}
		}
	}
	return s[int(float64(len(s)-1)*p)]
}
