package events

import (
	"sync"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
)

const clientBuffer = 512

var (
	wsConnections = promauto.NewGaugeVec(prometheus.GaugeOpts{
		Name: "ws_connections", Help: "Open WebSocket connections by app type.",
	}, []string{"app"})
	wsSlowClients = promauto.NewCounter(prometheus.CounterOpts{
		Name: "ws_slow_client_disconnects_total", Help: "Clients disconnected because their buffer overflowed.",
	})
)

// client is one live subscriber (a WebSocket connection).
type client struct {
	app    string
	topics []string
	send   chan Event
	// overflow is closed once when the client falls too far behind; the connection must then
	// tell the client to resync instead of silently dropping events.
	overflow     chan struct{}
	overflowOnce sync.Once
}

func newClient(app string, topics []string) *client {
	return &client{app: app, topics: topics, send: make(chan Event, clientBuffer), overflow: make(chan struct{})}
}

// Hub fans events out to the clients subscribed to each topic on this instance.
type Hub struct {
	mu      sync.RWMutex
	byTopic map[string]map[*client]struct{}
}

func NewHub() *Hub { return &Hub{byTopic: map[string]map[*client]struct{}{}} }

func (h *Hub) register(c *client) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, t := range c.topics {
		set := h.byTopic[t]
		if set == nil {
			set = map[*client]struct{}{}
			h.byTopic[t] = set
		}
		set[c] = struct{}{}
	}
	wsConnections.WithLabelValues(c.app).Inc()
}

func (h *Hub) unregister(c *client) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, t := range c.topics {
		if set := h.byTopic[t]; set != nil {
			delete(set, c)
			if len(set) == 0 {
				delete(h.byTopic, t)
			}
		}
	}
	wsConnections.WithLabelValues(c.app).Dec()
}

// Publish delivers ev to every subscriber of its topic without blocking.
func (h *Hub) Publish(ev Event) {
	h.mu.RLock()
	defer h.mu.RUnlock()
	for c := range h.byTopic[ev.Topic] {
		select {
		case c.send <- ev:
		default:
			c.overflowOnce.Do(func() {
				wsSlowClients.Inc()
				close(c.overflow)
			})
		}
	}
}

// Subscribers returns the number of clients on topic (for tests and diagnostics).
func (h *Hub) Subscribers(topic string) int {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return len(h.byTopic[topic])
}
