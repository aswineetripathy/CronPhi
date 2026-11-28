// Package server is the game server (Play Game PRD section 5): rooms, PINs and the game rules,
// over WebSocket. It keeps everything in memory and never writes to a database. Each room's state
// is owned by one goroutine (room.go); a mutex here guards only the indexes (room names, which
// device is in which room, PIN lockouts).
package server

import (
	"context"
	"crypto/ed25519"
	crand "crypto/rand"
	"encoding/hex"
	"encoding/json"
	"log/slog"
	"math/rand/v2"
	"net/http"
	"sync"
	"time"

	"github.com/coder/websocket"
	"github.com/google/uuid"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"

	"github.com/aswineetripathy/cronphi/internal/games/names"
	"github.com/aswineetripathy/cronphi/internal/games/rules"
	"github.com/aswineetripathy/cronphi/internal/games/ticket"
)

type Config struct {
	PublicKey ed25519.PublicKey
	// GamesEnabled says whether the outlet allows new rooms (admin switch, G-04). Running games
	// finish when it is turned off (PRD 7.3).
	GamesEnabled func(ctx context.Context, outlet uuid.UUID) bool
	// OriginPatterns are extra allowed browser origins; same-origin is always allowed.
	OriginPatterns []string
	Now            func() time.Time
	NewRand        func() *rand.Rand

	TurnTime      time.Duration // G-42: 30 s
	AutoPlayDelay time.Duration // an away player's turn is played this long after it starts (G-43)
	Reconnect     time.Duration // G-43: seat kept 60 s
	Idle          time.Duration // G-60: 5 min without a move
	MaxAge        time.Duration // G-60: 45 min
	Sweep         time.Duration // how often rooms check idle/age
	HelloTimeout  time.Duration
	PingEvery     time.Duration // PRD 6.3: every 20 s
	PongTimeout   time.Duration // no message for 45 s = disconnected

	MaxRooms         int           // G-62: per outlet
	PinFailLimit     int           // G-32: 5 wrong PINs per device …
	PinLock          time.Duration // … lock joining for 5 minutes
	RoomPinFailLimit int           // PRD 7.2: 20 wrong PINs on one room …
	RoomPinLock      time.Duration // … stop joins for 5 minutes
	RatePerSecond    float64       // PRD 7.2: 10 messages per second
}

func Defaults() Config {
	return Config{
		Now: time.Now, NewRand: rules.NewRand,
		TurnTime: 30 * time.Second, AutoPlayDelay: 2 * time.Second, Reconnect: 60 * time.Second,
		Idle: 5 * time.Minute, MaxAge: 45 * time.Minute, Sweep: 5 * time.Second,
		HelloTimeout: 10 * time.Second, PingEvery: 20 * time.Second, PongTimeout: 45 * time.Second,
		MaxRooms: 50, PinFailLimit: 5, PinLock: 5 * time.Minute, RoomPinFailLimit: 20, RoomPinLock: 5 * time.Minute,
		RatePerSecond: 10,
		GamesEnabled:  func(context.Context, uuid.UUID) bool { return true },
	}
}

const maxMessage = 4 << 10 // PRD 7.2: 4 KB per message

// Close codes the client understands.
const (
	codeHelloFirst = 4001 // the first message must be hello
	codeBadTicket  = 4003 // missing, forged or expired ticket: get a new one
	codeReplaced   = 4009 // opened in another tab
	codeTooFast    = 4029
)

var (
	roomsOpen     = promauto.NewGauge(prometheus.GaugeOpts{Name: "games_rooms_open", Help: "Open game rooms."})
	playersOnline = promauto.NewGauge(prometheus.GaugeOpts{Name: "games_connections", Help: "Connected game clients."})
	movesTotal    = promauto.NewCounter(prometheus.CounterOpts{Name: "games_moves_total", Help: "Game moves applied."})
	roomsCreated  = promauto.NewCounter(prometheus.CounterOpts{Name: "games_rooms_created_total", Help: "Rooms created."})
)

type nameKey struct {
	outlet uuid.UUID
	key    string
}

type pinState struct {
	fails       int
	lockedUntil time.Time
}

type Server struct {
	cfg Config

	mu        sync.Mutex
	rooms     map[string]*room
	byName    map[nameKey]*room
	perOutlet map[uuid.UUID]int
	clients   map[uuid.UUID]*client // device → its current connection
	pids      map[uuid.UUID]string  // device → stable player ID
	inRoom    map[uuid.UUID]*room   // device → room (G-61: one at a time)
	pins      map[uuid.UUID]*pinState
}

func New(cfg Config) *Server {
	return &Server{cfg: cfg, rooms: map[string]*room{}, byName: map[nameKey]*room{}, perOutlet: map[uuid.UUID]int{},
		clients: map[uuid.UUID]*client{}, pids: map[uuid.UUID]string{}, inRoom: map[uuid.UUID]*room{}, pins: map[uuid.UUID]*pinState{}}
}

func randomID() string {
	var b [8]byte
	_, _ = crand.Read(b[:])
	return hex.EncodeToString(b[:])
}

// Handler serves GET /games/ws and GET /games/healthz.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /games/healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		_, _ = w.Write([]byte(`{"status":"ok"}`))
	})
	mux.HandleFunc("GET /games/ws", s.serveWS)
	return mux
}

// SessionClosed removes the players of a table that checked out (G-52). Called from the event feed.
func (s *Server) SessionClosed(outlet, session uuid.UUID) {
	s.mu.Lock()
	var rs []*room
	for _, r := range s.rooms {
		if r.outlet == outlet {
			rs = append(rs, r)
		}
	}
	s.mu.Unlock()
	for _, r := range rs {
		r.post(func() { r.sessionClosed(session) })
	}
}

// Stats is for tests and health.
func (s *Server) Stats() (rooms, clients int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.rooms), len(s.clients)
}

// ---------------------------------------------------------------- connections

type client struct {
	s      *Server
	conn   *websocket.Conn
	claims ticket.Claims
	pid    string
	send   chan []byte
	done   chan struct{}
	once   sync.Once

	tokens   float64
	last     time.Time
	tooFast  int
	closeErr struct {
		code   websocket.StatusCode
		reason string
	}
}

// push queues v for the client; a client that can't keep up is disconnected rather than allowed
// to slow down its room.
func (c *client) push(v any) {
	b, err := json.Marshal(v)
	if err != nil {
		slog.Error("games: marshal", "err", err)
		return
	}
	select {
	case c.send <- b:
	case <-c.done:
	default:
		c.kill(websocket.StatusPolicyViolation, "too slow")
	}
}

func (c *client) kill(code websocket.StatusCode, reason string) {
	c.once.Do(func() {
		c.closeErr.code, c.closeErr.reason = code, reason
		close(c.done)
	})
}

func (c *client) allow(now time.Time) bool {
	rate := c.s.cfg.RatePerSecond
	if c.last.IsZero() {
		c.tokens, c.last = rate, now
	}
	c.tokens = min(rate, c.tokens+now.Sub(c.last).Seconds()*rate)
	c.last = now
	if c.tokens < 1 {
		return false
	}
	c.tokens--
	return true
}

func (s *Server) serveWS(w http.ResponseWriter, r *http.Request) {
	conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{OriginPatterns: s.cfg.OriginPatterns})
	if err != nil {
		return
	}
	conn.SetReadLimit(maxMessage)
	ctx, cancel := context.WithCancel(context.WithoutCancel(r.Context()))
	defer cancel()

	// The first message must be hello with a valid ticket (PRD 6.3), never in the URL.
	hctx, hcancel := context.WithTimeout(ctx, s.cfg.HelloTimeout)
	_, data, err := conn.Read(hctx)
	hcancel()
	if err != nil {
		_ = conn.Close(codeHelloFirst, "say hello first")
		return
	}
	var hello inbound
	if json.Unmarshal(data, &hello) != nil || hello.T != "hello" {
		_ = conn.Close(codeHelloFirst, "say hello first")
		return
	}
	claims, err := ticket.Verify(s.cfg.PublicKey, hello.Ticket, s.cfg.Now())
	if err != nil {
		_ = conn.Close(codeBadTicket, "ticket "+err.Error())
		return
	}
	if claims.Nick, _ = names.Nickname(claims.Nick); claims.Nick == "" {
		claims.Nick = "Guest " + claims.Table
	}

	c := &client{s: s, conn: conn, claims: claims, send: make(chan []byte, 64), done: make(chan struct{})}
	s.mu.Lock()
	old := s.clients[claims.Device]
	s.clients[claims.Device] = c
	if s.pids[claims.Device] == "" {
		s.pids[claims.Device] = randomID()
	}
	c.pid = s.pids[claims.Device]
	rm := s.inRoom[claims.Device]
	s.mu.Unlock()
	playersOnline.Inc()
	defer playersOnline.Dec()
	if old != nil {
		old.kill(codeReplaced, "Opened in another tab") // PRD 7.3: the newer connection wins
	}

	go c.writer(ctx)
	c.push(welcomeMsg{T: "welcome", PlayerID: c.pid, Nickname: claims.Nick, Table: claims.Table, InRoom: rm != nil})
	if rm != nil {
		rm.post(func() { rm.reconnect(c) })
	}
	c.readLoop(ctx)

	// Gone: unless a newer connection already replaced this one, the player is away (G-43).
	s.mu.Lock()
	current := s.clients[claims.Device] == c
	if current {
		delete(s.clients, claims.Device)
	}
	rm = s.inRoom[claims.Device]
	s.mu.Unlock()
	if current && rm != nil {
		rm.post(func() { rm.disconnected(c) })
	}
}

func (c *client) writer(ctx context.Context) {
	ping := time.NewTicker(c.s.cfg.PingEvery)
	defer ping.Stop()
	for {
		select {
		case b := <-c.send:
			wctx, cancel := context.WithTimeout(ctx, 10*time.Second)
			err := c.conn.Write(wctx, websocket.MessageText, b)
			cancel()
			if err != nil {
				c.kill(websocket.StatusGoingAway, "write failed")
			}
		case <-ping.C:
			c.push(map[string]string{"t": "ping"})
		case <-c.done:
			_ = c.conn.Close(c.closeErr.code, c.closeErr.reason)
			return
		}
	}
}

func (c *client) readLoop(ctx context.Context) {
	defer c.kill(websocket.StatusNormalClosure, "")
	for {
		rctx, cancel := context.WithTimeout(ctx, c.s.cfg.PongTimeout)
		_, data, err := c.conn.Read(rctx)
		cancel()
		if err != nil {
			return
		}
		select {
		case <-c.done:
			return
		default:
		}
		if !c.allow(c.s.cfg.Now()) {
			if c.tooFast++; c.tooFast > 30 {
				c.kill(codeTooFast, "too many messages")
				return
			}
			c.push(eTooFast)
			continue
		}
		var m inbound
		if json.Unmarshal(data, &m) != nil {
			c.push(eBadMessage)
			continue
		}
		c.s.handle(ctx, c, m)
	}
}

// ---------------------------------------------------------------- requests

func (s *Server) handle(ctx context.Context, c *client, m inbound) {
	dev := c.claims.Device
	switch m.T {
	case "ping":
		c.push(map[string]string{"t": "pong"})
	case "pong":
	case "room.create":
		s.create(ctx, c, m)
	case "room.join":
		s.join(c, m)
	case "room.leave", "room.kick", "room.start", "room.rematch", "room.close", "game.action":
		s.mu.Lock()
		r := s.inRoom[dev]
		s.mu.Unlock()
		if r == nil {
			c.push(eNotInRoom)
			return
		}
		pid := c.pid
		ok := r.post(func() {
			switch m.T {
			case "room.leave":
				r.leave(pid)
			case "room.kick":
				r.kick(c, m.Player)
			case "room.start":
				r.start(c, false)
			case "room.rematch":
				r.start(c, true)
			case "room.close":
				r.closeByHost(c)
			case "game.action":
				r.action(c, m.Version, m.Action)
			}
		})
		if !ok {
			c.push(eNotInRoom)
		}
	default:
		c.push(eBadMessage)
	}
}

func (s *Server) create(ctx context.Context, c *client, m inbound) {
	game, ok := rules.Games[m.Game]
	if !ok {
		c.push(eUnknownGame)
		return
	}
	name, msg := names.RoomName(m.Name)
	if msg != "" {
		c.push(errMsg("bad_name", msg))
		return
	}
	if names.Blocked(name) {
		c.push(eNameBlocked)
		return
	}
	if msg := names.PIN(m.PIN); msg != "" {
		c.push(errMsg("bad_pin", msg))
		return
	}
	outlet := c.claims.Outlet
	if !s.cfg.GamesEnabled(ctx, outlet) {
		c.push(eGamesOff)
		return
	}
	now := s.cfg.Now()
	s.mu.Lock()
	switch {
	case s.inRoom[c.claims.Device] != nil:
		s.mu.Unlock()
		c.push(eInRoom)
		return
	case s.perOutlet[outlet] >= s.cfg.MaxRooms:
		s.mu.Unlock()
		c.push(eTooMany)
		return
	}
	// Creates are handled one at a time under the lock, so of two identical names at the same
	// moment the second is told it's taken (PRD 7.3).
	key := nameKey{outlet, names.Key(name)}
	if s.byName[key] != nil {
		s.mu.Unlock()
		c.push(eNameTaken)
		return
	}
	r := newRoom(s, outlet, name, key, game, m.PIN, now)
	s.rooms[r.id] = r
	s.byName[key] = r
	s.perOutlet[outlet]++
	s.inRoom[c.claims.Device] = r
	s.mu.Unlock()
	roomsOpen.Inc()
	roomsCreated.Inc()
	slog.Info("games: room created", "room", r.id, "game", game.ID())
	go r.run()
	r.post(func() { r.addPlayer(c) })
}

func (s *Server) join(c *client, m inbound) {
	dev := c.claims.Device
	now := s.cfg.Now()
	s.mu.Lock()
	if ps := s.pins[dev]; ps != nil && now.Before(ps.lockedUntil) {
		s.mu.Unlock()
		c.push(ePinLocked)
		return
	}
	if cur := s.inRoom[dev]; cur != nil {
		s.mu.Unlock()
		c.push(eInRoom)
		return
	}
	r := s.byName[nameKey{c.claims.Outlet, names.Key(m.Name)}]
	if r == nil {
		s.mu.Unlock()
		c.push(eRoomNotFound)
		return
	}
	s.inRoom[dev] = r // held while the room decides, so the device can't join two rooms at once
	s.mu.Unlock()

	res := make(chan joinResult, 1)
	var jr joinResult
	if !r.post(func() { res <- r.join(c, m.PIN) }) {
		jr = joinResult{err: &eRoomNotFound}
	} else {
		// A room that closes before getting to the request never answers it.
		select {
		case jr = <-res:
		case <-r.done:
			select {
			case jr = <-res:
			default:
				jr = joinResult{err: &eRoomNotFound}
			}
		}
	}
	if jr.err == nil {
		s.mu.Lock()
		delete(s.pins, dev)
		s.mu.Unlock()
		return
	}
	s.mu.Lock()
	if s.inRoom[dev] == r {
		delete(s.inRoom, dev)
	}
	out := *jr.err
	if jr.wrongPIN {
		ps := s.pins[dev]
		if ps == nil || now.After(ps.lockedUntil) && !ps.lockedUntil.IsZero() {
			ps = &pinState{}
			s.pins[dev] = ps
		}
		ps.fails++
		if ps.fails >= s.cfg.PinFailLimit {
			ps.fails, ps.lockedUntil = 0, now.Add(s.cfg.PinLock)
			out = ePinLocked
		} else {
			out = eWrongPIN(s.cfg.PinFailLimit - ps.fails)
		}
	}
	s.mu.Unlock()
	c.push(out)
}

// forget is called by a room (on its goroutine) when a device leaves it.
func (s *Server) forget(r *room, dev uuid.UUID) {
	s.mu.Lock()
	if s.inRoom[dev] == r {
		delete(s.inRoom, dev)
	}
	s.mu.Unlock()
}

// dropRoom unregisters a closed room.
func (s *Server) dropRoom(r *room, devices []uuid.UUID) {
	s.mu.Lock()
	if s.rooms[r.id] == r {
		delete(s.rooms, r.id)
		if s.byName[r.key] == r {
			delete(s.byName, r.key)
		}
		s.perOutlet[r.outlet]--
		if s.perOutlet[r.outlet] <= 0 {
			delete(s.perOutlet, r.outlet)
		}
		roomsOpen.Dec()
	}
	for _, d := range devices {
		if s.inRoom[d] == r {
			delete(s.inRoom, d)
		}
	}
	s.mu.Unlock()
}
