package events

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"
	"github.com/google/uuid"

	"github.com/aswineetripathy/cronphi/internal/platform/db"
	"github.com/aswineetripathy/cronphi/internal/platform/db/dbgen"
	"github.com/aswineetripathy/cronphi/internal/platform/httpx"
	"github.com/aswineetripathy/cronphi/internal/platform/identity"
)

const (
	Subprotocol = "cronphi.v1"

	heartbeatEvery = 20 * time.Second
	silentTimeout  = 45 * time.Second
	writeTimeout   = 10 * time.Second
	maxReplay      = 1000
	recheckEvery   = time.Minute

	// Close codes in the private range. On any of them the client reconnects with ?since=<last seq>.
	closeSlowConsumer = websocket.StatusCode(4001) // fell too far behind
	closeAuthExpired  = websocket.StatusCode(4002) // credential expired or revoked: refresh, then reconnect
	closeResubscribe  = websocket.StatusCode(4003) // allowed topics changed (e.g. guest joined a session)
)

// Authenticator turns an Authorization header value into a principal (auth.Service).
type Authenticator interface {
	Authenticate(ctx context.Context, header string) (*identity.Principal, error)
}

// Server serves GET /ws (WebSocket) and GET /api/v1/events (polling fallback).
type Server struct {
	db             *db.DB
	hub            *Hub
	auth           Authenticator
	originPatterns []string
	// shutdown is cancelled when the process is stopping; connections close with "going away"
	// so clients reconnect (to another instance) and replay from their last seq.
	shutdown context.Context
}

func NewServer(shutdown context.Context, d *db.DB, hub *Hub, a Authenticator, originPatterns []string) *Server {
	return &Server{db: d, hub: hub, auth: a, originPatterns: originPatterns, shutdown: shutdown}
}

func (s *Server) Register(mux *http.ServeMux) {
	mux.Handle("GET /ws", httpx.HandlerFunc(s.serveWS))
	mux.Handle("GET /api/v1/events", identity.Guard(identity.AnyOf(identity.Staff(), identity.KDS(), identity.Guest()), s.poll))
}

// topicsFor lists the topics a principal may receive (PRD 9.5).
func (s *Server) topicsFor(ctx context.Context, p *identity.Principal) (app string, topics []string, err error) {
	switch p.Kind {
	case identity.KindStaff:
		topics = []string{StaffTopic(p.OutletID)}
		if p.HasRole(identity.RoleChef) {
			topics = append(topics, KitchenTopic(p.OutletID))
		}
		return "staff", topics, nil
	case identity.KindDevice:
		if p.DeviceKind == identity.DeviceKDS {
			return "kds", []string{KitchenTopic(p.OutletID)}, nil
		}
	case identity.KindGuest:
		own, err := s.db.Q().ListGuestDeviceTopics(ctx, p.DeviceID)
		if err != nil {
			return "", nil, err
		}
		return "guest", append([]string{GuestsTopic(p.OutletID), DeviceTopic(p.DeviceID)}, own...), nil
	}
	return "", nil, httpx.Forbidden("This credential cannot subscribe to live events")
}

// principalForWS authenticates from the Authorization header (non-browser clients) or, because
// browsers cannot set headers on WebSocket requests, from a subprotocol "bearer.<jwt>" or
// "device.<token>" offered alongside "cronphi.v1".
// It also returns the credential so the connection can be re-checked while it stays open.
func (s *Server) principalForWS(r *http.Request) (*identity.Principal, string, error) {
	if h := r.Header.Get("Authorization"); h != "" {
		p, err := s.auth.Authenticate(r.Context(), h)
		return p, h, err
	}
	for _, v := range r.Header.Values("Sec-WebSocket-Protocol") {
		for _, proto := range strings.Split(v, ",") {
			proto = strings.TrimSpace(proto)
			if scheme, cred, ok := strings.Cut(proto, "."); ok && cred != "" {
				var h string
				switch strings.ToLower(scheme) {
				case "bearer":
					h = "Bearer " + cred
				case "device":
					h = "Device " + cred
				default:
					continue
				}
				p, err := s.auth.Authenticate(r.Context(), h)
				return p, h, err
			}
		}
	}
	return nil, "", httpx.Unauthorized("unauthenticated", "Authentication required")
}

func parseSince(r *http.Request) (int64, bool, error) {
	v := r.URL.Query().Get("since")
	if v == "" {
		return 0, false, nil
	}
	n, err := strconv.ParseInt(v, 10, 64)
	if err != nil || n < 0 {
		return 0, false, httpx.FieldError("since", "must be a non-negative integer")
	}
	return n, true, nil
}

// replay returns events after since for topics, or resync=true when they can no longer be replayed
// (older than the 24 h outbox window, too many, or since is ahead of the server).
func (s *Server) replay(ctx context.Context, outletID uuid.UUID, topics []string, since int64) ([]Event, bool, error) {
	q := s.db.Q()
	b, err := q.OutboxBounds(ctx)
	if err != nil {
		return nil, false, err
	}
	if since > b.MaxSeq || (b.MinSeq > 0 && since < b.MinSeq-1) {
		return nil, true, nil
	}
	rows, err := q.ListOutboxForReplay(ctx, dbgen.ListOutboxForReplayParams{
		OutletID: outletID, Seq: since, Topics: topics, Limit: maxReplay + 1,
	})
	if err != nil {
		return nil, false, err
	}
	if len(rows) > maxReplay {
		return nil, true, nil
	}
	evs := make([]Event, len(rows))
	for i, r := range rows {
		evs[i] = fromRow(r)
	}
	return evs, false, nil
}

type control struct {
	Type   string   `json:"type"`
	Seq    int64    `json:"seq"`
	Topics []string `json:"topics,omitempty"`
}

type wireEvent struct {
	Type  string          `json:"type"`
	Seq   int64           `json:"seq"`
	Topic string          `json:"topic"`
	Data  json.RawMessage `json:"data"`
	TS    time.Time       `json:"ts"`
}

func (s *Server) serveWS(w http.ResponseWriter, r *http.Request) error {
	p, cred, err := s.principalForWS(r)
	if err != nil {
		return err
	}
	since, hasSince, err := parseSince(r)
	if err != nil {
		return err
	}
	app, topics, err := s.topicsFor(r.Context(), p)
	if err != nil {
		return err
	}
	// The http.Server's Read/WriteTimeout deadlines survive the hijack and would cut every socket
	// after a minute; liveness is handled by the heartbeat instead.
	rc := http.NewResponseController(w)
	if err := rc.SetReadDeadline(time.Time{}); err != nil {
		return err
	}
	if err := rc.SetWriteDeadline(time.Time{}); err != nil {
		return err
	}
	conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{
		Subprotocols:   []string{Subprotocol},
		OriginPatterns: s.originPatterns,
	})
	if err != nil {
		return nil // Accept already wrote the HTTP error
	}
	conn.SetReadLimit(4096)

	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	stop := context.AfterFunc(s.shutdown, func() {
		conn.Close(websocket.StatusGoingAway, "server restarting")
	})
	defer stop()

	// Register before reading the replay so nothing committed in between is missed;
	// duplicates are dropped by seq below.
	c := newClient(app, topics)
	s.hub.register(c)
	defer s.hub.unregister(c)

	var lastActivity atomic.Int64
	lastActivity.Store(time.Now().UnixNano())
	go s.readLoop(ctx, cancel, conn, &lastActivity)
	go heartbeat(ctx, cancel, conn, &lastActivity)
	go s.recheck(ctx, conn, cred, topics)

	write := func(v any) error {
		wctx, wcancel := context.WithTimeout(ctx, writeTimeout)
		defer wcancel()
		b, err := json.Marshal(v)
		if err != nil {
			return err
		}
		return conn.Write(wctx, websocket.MessageText, b)
	}

	var sent int64
	if hasSince {
		evs, resync, err := s.replay(ctx, p.OutletID, topics, since)
		if err != nil {
			conn.Close(websocket.StatusInternalError, "replay failed")
			return nil
		}
		sent = since
		if resync {
			cur, err := s.db.Q().MaxOutboxSeq(ctx)
			if err != nil {
				conn.Close(websocket.StatusInternalError, "replay failed")
				return nil
			}
			sent = cur
			if err := write(control{Type: "resync_required", Seq: cur}); err != nil {
				return nil
			}
		}
		for _, ev := range evs {
			if err := write(wireEvent{Type: ev.Type, Seq: ev.Seq, Topic: ev.Topic, Data: ev.Data, TS: ev.CreatedAt}); err != nil {
				return nil
			}
			sent = ev.Seq
		}
	} else {
		cur, err := s.db.Q().MaxOutboxSeq(ctx)
		if err != nil {
			conn.Close(websocket.StatusInternalError, "internal error")
			return nil
		}
		sent = cur
	}
	if err := write(control{Type: "ready", Seq: sent, Topics: topics}); err != nil {
		return nil
	}

	for {
		select {
		case <-ctx.Done():
			conn.Close(websocket.StatusNormalClosure, "")
			return nil
		case <-c.overflow:
			conn.Close(closeSlowConsumer, "too far behind; reconnect with since")
			return nil
		case ev := <-c.send:
			if ev.Seq <= sent && hasSince {
				continue // already replayed
			}
			if err := write(wireEvent{Type: ev.Type, Seq: ev.Seq, Topic: ev.Topic, Data: ev.Data, TS: ev.CreatedAt}); err != nil {
				return nil
			}
			if ev.Seq > sent {
				sent = ev.Seq
			}
			if ev.Type == SubscriptionsChanged {
				// Its topic set changed: the client reconnects with since=<this seq> and the
				// replay covers whatever the new topics carried after it.
				conn.Close(closeResubscribe, "subscriptions changed")
				return nil
			}
		}
	}
}

// recheck re-authenticates the open connection every minute, so an expired access token, a
// deactivated account or a revoked device stops receiving events, and a guest whose sessions
// changed resubscribes.
func (s *Server) recheck(ctx context.Context, conn *websocket.Conn, cred string, topics []string) {
	t := time.NewTicker(recheckEvery)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		p, err := s.auth.Authenticate(ctx, cred)
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			var he *httpx.Error
			if errors.As(err, &he) && he.Status == http.StatusUnauthorized {
				conn.Close(closeAuthExpired, he.Code)
				return
			}
			slog.Warn("ws recheck failed", "err", err)
			continue
		}
		_, now, err := s.topicsFor(ctx, p)
		if err != nil {
			if ctx.Err() == nil {
				slog.Warn("ws topic recheck failed", "err", err)
			}
			continue
		}
		if !sameSet(now, topics) {
			conn.Close(closeResubscribe, "subscriptions changed")
			return
		}
	}
}

func sameSet(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	m := make(map[string]int, len(a))
	for _, x := range a {
		m[x]++
	}
	for _, x := range b {
		if m[x] == 0 {
			return false
		}
		m[x]--
	}
	return true
}

// readLoop consumes client frames (required for pong handling) and answers {"type":"ping"}.
func (s *Server) readLoop(ctx context.Context, cancel context.CancelFunc, conn *websocket.Conn, last *atomic.Int64) {
	defer cancel()
	for {
		_, b, err := conn.Read(ctx)
		if err != nil {
			return
		}
		last.Store(time.Now().UnixNano())
		var msg struct {
			Type string `json:"type"`
		}
		if json.Unmarshal(b, &msg) == nil && msg.Type == "ping" {
			wctx, wcancel := context.WithTimeout(ctx, writeTimeout)
			err := conn.Write(wctx, websocket.MessageText, []byte(`{"type":"pong"}`))
			wcancel()
			if err != nil {
				return
			}
		}
	}
}

// heartbeat pings every 20 s and closes a connection that has been silent for 45 s.
func heartbeat(ctx context.Context, cancel context.CancelFunc, conn *websocket.Conn, last *atomic.Int64) {
	t := time.NewTicker(heartbeatEvery)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		pctx, pcancel := context.WithTimeout(ctx, heartbeatEvery)
		err := conn.Ping(pctx)
		pcancel()
		if err == nil {
			last.Store(time.Now().UnixNano())
		}
		if time.Since(time.Unix(0, last.Load())) > silentTimeout {
			conn.Close(websocket.StatusPolicyViolation, "heartbeat timeout")
			cancel()
			return
		}
		if err != nil && !errors.Is(err, context.DeadlineExceeded) {
			cancel()
			return
		}
	}
}

// poll is the HTTP fallback for clients whose WebSocket is down (polled every 10 s).
func (s *Server) poll(w http.ResponseWriter, r *http.Request) error {
	p := identity.FromContext(r.Context())
	since, hasSince, err := parseSince(r)
	if err != nil {
		return err
	}
	_, topics, err := s.topicsFor(r.Context(), p)
	if err != nil {
		return err
	}
	out := struct {
		Events         []wireEvent `json:"events"`
		ResyncRequired bool        `json:"resync_required"`
		Seq            int64       `json:"seq"`
	}{Events: []wireEvent{}}
	cur, err := s.db.Q().MaxOutboxSeq(r.Context())
	if err != nil {
		return err
	}
	// cur is read before the replay: every event <= cur has committed and is therefore in the replay
	// if relevant, so the returned cursor never skips anything.
	out.Seq = cur
	if hasSince {
		evs, resync, err := s.replay(r.Context(), p.OutletID, topics, since)
		if err != nil {
			return err
		}
		out.ResyncRequired = resync
		if !resync {
			out.Seq = max(out.Seq, since)
		}
		for _, ev := range evs {
			out.Events = append(out.Events, wireEvent{Type: ev.Type, Seq: ev.Seq, Topic: ev.Topic, Data: ev.Data, TS: ev.CreatedAt})
			out.Seq = max(out.Seq, ev.Seq)
		}
	}
	httpx.WriteJSON(w, http.StatusOK, out)
	return nil
}
