package server

import (
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/aswineetripathy/cronphi/internal/games/rules"
)

// Room states (PRD 6.1).
const (
	stLobby    = "lobby"
	stPlaying  = "playing"
	stFinished = "finished"
	stClosed   = "closed"
)

type player struct {
	pid     string
	device  uuid.UUID
	session uuid.UUID
	table   string
	nick    string
	c       *client // nil while away
	awayGen int     // bumps on each disconnect, so an old removal timer can tell it's stale
	seat    int     // -1 outside a game
}

type rosterSeat struct {
	pid, nick, table string
	active           bool
}

type room struct {
	s      *Server
	id     string
	outlet uuid.UUID
	name   string
	key    nameKey
	game   rules.Game
	pin    string

	inbox chan func()
	done  chan struct{}

	// Owned by the room's goroutine.
	state       string
	players     []*player // join order; players[0] is the host (G-44)
	st          rules.State
	roster      []rosterSeat // seat → who sat there this game
	version     int
	deadline    time.Time
	turnGen     int
	created     time.Time
	lastMove    time.Time
	pinFails    int
	joinsLocked time.Time
}

func newRoom(s *Server, outlet uuid.UUID, name string, key nameKey, game rules.Game, pin string, now time.Time) *room {
	return &room{s: s, id: randomID(), outlet: outlet, name: name, key: key, game: game, pin: pin,
		inbox: make(chan func(), 256), done: make(chan struct{}), state: stLobby, created: now, lastMove: now}
}

// post runs f on the room's goroutine; false if the room has closed.
func (r *room) post(f func()) bool {
	select {
	case r.inbox <- f:
		return true
	case <-r.done:
		return false
	}
}

// after runs f on the room's goroutine after d (timers fire on their own goroutine).
func (r *room) after(d time.Duration, f func()) {
	time.AfterFunc(d, func() { r.post(f) })
}

func (r *room) run() {
	sweep := time.NewTicker(r.s.cfg.Sweep)
	defer sweep.Stop()
	for {
		select {
		case f := <-r.inbox:
			f()
		case <-sweep.C:
			r.sweep()
		case <-r.done:
			return
		}
	}
}

func (r *room) now() time.Time { return r.s.cfg.Now() }

func (r *room) find(pid string) *player {
	for _, p := range r.players {
		if p.pid == pid {
			return p
		}
	}
	return nil
}

func (r *room) host() *player {
	if len(r.players) == 0 {
		return nil
	}
	return r.players[0]
}

func (r *room) isHost(c *client) bool { h := r.host(); return h != nil && h.pid == c.pid }

// uniqueNick adds a number to a nickname already used in the room (G-33): "Asha 2".
func (r *room) uniqueNick(n string) string {
	taken := func(x string) bool {
		for _, p := range r.players {
			if strings.EqualFold(p.nick, x) {
				return true
			}
		}
		return false
	}
	if !taken(n) {
		return n
	}
	for i := 2; ; i++ {
		if x := fmt.Sprintf("%s %d", n, i); !taken(x) {
			return x
		}
	}
}

func (r *room) addPlayer(c *client) {
	if r.state == stClosed {
		return
	}
	r.players = append(r.players, &player{pid: c.pid, device: c.claims.Device, session: c.claims.Session, table: c.claims.Table,
		nick: r.uniqueNick(c.claims.Nick), c: c, seat: -1})
	r.lastMove = r.now()
	r.broadcast()
}

type joinResult struct {
	err      *errorMsg
	wrongPIN bool
}

func (r *room) join(c *client, pin string) joinResult {
	now := r.now()
	switch {
	case r.state == stClosed:
		return joinResult{err: &eRoomNotFound}
	case now.Before(r.joinsLocked):
		return joinResult{err: &eJoinsLocked}
	case r.state != stLobby:
		return joinResult{err: &eStarted}
	case len(r.players) >= r.game.MaxPlayers():
		return joinResult{err: &eRoomFull}
	}
	// Constant-time compare (PRD 6.3).
	if len(pin) != len(r.pin) || subtle.ConstantTimeCompare([]byte(pin), []byte(r.pin)) != 1 {
		r.pinFails++
		if r.pinFails >= r.s.cfg.RoomPinFailLimit {
			// PRD 7.2: too many wrong PINs on this room from any devices; the host sees why.
			r.pinFails, r.joinsLocked = 0, now.Add(r.s.cfg.RoomPinLock)
			slog.Info("games: room joins locked", "room", r.id)
			r.broadcast()
		}
		return joinResult{err: &errorMsg{}, wrongPIN: true}
	}
	r.addPlayer(c)
	return joinResult{}
}

// remove takes p out of the room and tells them why (unless reason is "").
func (r *room) remove(p *player, reason string) {
	found := false
	for i, q := range r.players {
		if q == p {
			r.players = append(r.players[:i], r.players[i+1:]...)
			found = true
			break
		}
	}
	if !found {
		return
	}
	r.s.forget(r, p.device)
	if p.c != nil && reason != "" {
		p.c.push(closed("kicked", reason))
	}
	if r.state == stPlaying && p.seat >= 0 {
		r.roster[p.seat].active = false
		r.st.Remove(p.seat) // their cards go back into the draw pile; one left wins (6.1)
		r.afterChange()
	}
	p.seat = -1
	if len(r.players) == 0 {
		r.close("empty")
		return
	}
	r.broadcast()
}

func (r *room) leave(pid string) {
	if p := r.find(pid); p != nil {
		r.remove(p, "left")
	}
}

func (r *room) kick(c *client, target string) {
	switch {
	case !r.isHost(c):
		c.push(eNotHost)
	case r.state != stLobby: // G-41: lobby only
		c.push(eStarted)
	case target == c.pid:
		c.push(eNoSuchPlayer)
	default:
		if p := r.find(target); p != nil {
			r.remove(p, "removed")
		} else {
			c.push(eNoSuchPlayer)
		}
	}
}

// start begins a game (host taps Start, G-40) or a new one with the same players (Play again, G-45).
func (r *room) start(c *client, rematch bool) {
	switch {
	case !r.isHost(c):
		c.push(eNotHost)
		return
	case !rematch && r.state != stLobby, rematch && r.state != stFinished:
		c.push(eNotPlaying)
		return
	case len(r.players) < r.game.MinPlayers():
		c.push(eNotEnough)
		return
	}
	r.roster = make([]rosterSeat, len(r.players))
	for i, p := range r.players {
		p.seat = i
		r.roster[i] = rosterSeat{pid: p.pid, nick: p.nick, table: p.table, active: true}
	}
	r.st = r.game.New(len(r.players), r.s.cfg.NewRand())
	r.state = stPlaying
	r.lastMove = r.now()
	slog.Info("games: game started", "room", r.id, "players", len(r.players))
	r.afterChange()
	r.broadcast()
}

func (r *room) closeByHost(c *client) {
	if !r.isHost(c) {
		c.push(eNotHost)
		return
	}
	r.close("host_closed")
}

func (r *room) action(c *client, version int, a json.RawMessage) {
	p := r.find(c.pid)
	switch {
	case p == nil:
		c.push(eNotInRoom)
		return
	case r.state != stPlaying || p.seat < 0:
		c.push(eNotPlaying)
		return
	case version != r.version:
		c.push(eStale) // the client just waits for the next state (PRD 6.3)
		return
	}
	if err := r.st.Act(p.seat, a); err != nil {
		var me *rules.MoveError
		if errors.As(err, &me) {
			c.push(errMsg(me.Code, me.Message))
		} else {
			c.push(eBadMessage)
		}
		return
	}
	movesTotal.Inc()
	r.lastMove = r.now()
	r.afterChange()
}

// afterChange bumps the version, ends the game or restarts the turn timer, and sends everyone
// their copy of the state.
func (r *room) afterChange() {
	r.version++
	r.turnGen++
	if res := r.st.Result(); res.Finished {
		r.state = stFinished
		r.deadline = time.Time{}
		defer r.broadcast() // the room's state changed too: the host now sees Play again / Close room
	} else {
		gen := r.turnGen
		r.deadline = r.now().Add(r.s.cfg.TurnTime)
		r.after(r.s.cfg.TurnTime, func() { r.timeout(gen) })
		// An away player's turn is played for them after a short pause (G-43), unless they're
		// back by then.
		if t := r.st.Turn(); t >= 0 {
			if p := r.bySeat(t); p == nil || p.c == nil {
				r.after(r.s.cfg.AutoPlayDelay, func() {
					if q := r.bySeat(t); q == nil || q.c == nil {
						r.timeout(gen)
					}
				})
			}
		}
	}
	r.sendGame()
}

func (r *room) timeout(gen int) {
	if gen != r.turnGen || r.state != stPlaying {
		return
	}
	if t := r.st.Turn(); t >= 0 {
		r.st.Default(t) // G-42: the default move (section 4)
		r.lastMove = r.now()
		r.afterChange()
	}
}

func (r *room) bySeat(seat int) *player {
	for _, p := range r.players {
		if p.seat == seat {
			return p
		}
	}
	return nil
}

func (r *room) reconnect(c *client) {
	p := r.find(c.pid)
	if p == nil || r.state == stClosed {
		return
	}
	p.c = c
	r.broadcast()
	if r.state == stPlaying || r.state == stFinished {
		r.sendGameTo(p)
	}
}

func (r *room) disconnected(c *client) {
	p := r.find(c.pid)
	if p == nil || p.c != c {
		return
	}
	p.c = nil
	p.awayGen++
	gen := p.awayGen
	// G-43: the seat is kept for 60 s; then the player is removed.
	r.after(r.s.cfg.Reconnect, func() {
		if q := r.find(p.pid); q == p && p.c == nil && p.awayGen == gen {
			r.remove(p, "timed_out")
		}
	})
	if r.state == stPlaying && r.st.Turn() == p.seat {
		tg := r.turnGen
		r.after(r.s.cfg.AutoPlayDelay, func() {
			if p.c == nil {
				r.timeout(tg)
			}
		})
	}
	r.broadcast()
}

func (r *room) sessionClosed(session uuid.UUID) {
	for _, p := range append([]*player(nil), r.players...) {
		if p.session == session && r.state != stClosed {
			r.remove(p, "checked_out") // G-52
		}
	}
}

func (r *room) sweep() {
	if r.state == stClosed {
		return
	}
	now := r.now()
	switch {
	case now.Sub(r.created) >= r.s.cfg.MaxAge:
		r.close("expired")
	case now.Sub(r.lastMove) >= r.s.cfg.Idle:
		r.close("idle")
	}
}

func (r *room) close(reason string) {
	if r.state == stClosed {
		return
	}
	r.state = stClosed
	r.turnGen++
	devices := make([]uuid.UUID, 0, len(r.players))
	for _, p := range r.players {
		devices = append(devices, p.device)
		if p.c != nil {
			p.c.push(closed("room.closed", reason))
		}
	}
	r.players = nil
	r.s.dropRoom(r, devices)
	slog.Info("games: room closed", "room", r.id, "reason", reason)
	close(r.done)
}

// ---------------------------------------------------------------- what each player is sent

func (r *room) view(forPID string) roomView {
	v := roomView{ID: r.id, Name: r.name, Game: r.game.ID(), GameTitle: r.game.Title(), State: r.state,
		MinPlayers: r.game.MinPlayers(), MaxPlayers: r.game.MaxPlayers(), Players: make([]playerView, 0, len(r.players)),
		JoinsLocked: r.now().Before(r.joinsLocked)}
	if h := r.host(); h != nil {
		v.Host = h.pid
		if h.pid == forPID {
			v.PIN = r.pin // only the host's own copy carries the PIN
		}
	}
	for i, p := range r.players {
		v.Players = append(v.Players, playerView{ID: p.pid, Nickname: p.nick, Table: p.table, Host: i == 0, Connected: p.c != nil})
	}
	return v
}

// broadcast sends every connected player the room (lobby list, host, who is away).
func (r *room) broadcast() {
	for _, p := range r.players {
		if p.c != nil {
			p.c.push(roomStateMsg{T: "room.state", Room: r.view(p.pid), You: p.pid})
		}
	}
}

func (r *room) sendGame() {
	for _, p := range r.players {
		r.sendGameTo(p)
	}
}

func (r *room) sendGameTo(p *player) {
	if p.c == nil || r.st == nil {
		return
	}
	m := gameStateMsg{T: "game.state", Version: r.version, Game: r.game.ID(), YourSeat: p.seat,
		TurnSeconds: int(r.s.cfg.TurnTime / time.Second), View: r.st.View(p.seat), Seats: make([]seatView, len(r.roster))}
	for i, s := range r.roster {
		m.Seats[i] = seatView{Seat: i, ID: s.pid, Nickname: s.nick, Table: s.table, Active: s.active}
	}
	res := r.st.Result()
	m.Finished, m.Draw = res.Finished, res.Draw
	if res.Finished {
		if res.Winner >= 0 {
			w := res.Winner
			m.Winner = &w
		}
	} else if t := r.st.Turn(); t >= 0 {
		m.Turn = &t
		m.TurnMS = max(0, r.deadline.Sub(r.now()).Milliseconds())
	}
	p.c.push(m)
}
