package sse

import (
	"encoding/json"
	"fmt"
	"net/http"
	"sync"
	"time"
)

const (
	maxStreamsPerSession = 4
	critBufferSize       = 64
	heartbeatInterval    = 20 * time.Second
)

type Event struct {
	Type string `json:"type"`
	Data any    `json:"data"`
}

type client struct {
	id         uint64
	sessionKey string
	topics     []string
	critCh     chan []byte
	progMu     sync.Mutex
	progLatest map[string][]byte
	progSig    chan struct{}
	done       chan struct{}
	closeOnce  sync.Once
}

func (c *client) close() {
	c.closeOnce.Do(func() {
		close(c.done)
	})
}

func (c *client) sendCritical(frame []byte) {
	select {
	case <-c.done:
		return
	default:
	}
	select {
	case c.critCh <- frame:
	default:
		// Wedged consumer: disconnect so client reconnects and receives a fresh authoritative snapshot
		c.close()
	}
}

func (c *client) sendProgress(coalesceKey string, frame []byte) {
	select {
	case <-c.done:
		return
	default:
	}
	c.progMu.Lock()
	c.progLatest[coalesceKey] = frame
	c.progMu.Unlock()
	select {
	case c.progSig <- struct{}{}:
	default:
	}
}

func (c *client) drainProgress() [][]byte {
	c.progMu.Lock()
	if len(c.progLatest) == 0 {
		c.progMu.Unlock()
		return nil
	}
	frames := make([][]byte, 0, len(c.progLatest))
	for k, v := range c.progLatest {
		frames = append(frames, v)
		delete(c.progLatest, k)
	}
	c.progMu.Unlock()
	return frames
}

type Hub struct {
	mu       sync.RWMutex
	nextID   uint64
	topics   map[string]map[uint64]*client
	sessions map[string][]*client
}

func NewHub() *Hub {
	return &Hub{
		topics:   make(map[string]map[uint64]*client),
		sessions: make(map[string][]*client),
	}
}

func (h *Hub) subscribeTopics(topics []string, sessionKey string) *client {
	h.mu.Lock()
	defer h.mu.Unlock()

	h.nextID++
	c := &client{
		id:         h.nextID,
		sessionKey: sessionKey,
		topics:     append([]string(nil), topics...),
		critCh:     make(chan []byte, critBufferSize),
		progLatest: make(map[string][]byte),
		progSig:    make(chan struct{}, 1),
		done:       make(chan struct{}),
	}

	for _, topic := range c.topics {
		if topic == "" {
			continue
		}
		if h.topics[topic] == nil {
			h.topics[topic] = make(map[uint64]*client)
		}
		h.topics[topic][c.id] = c
	}

	if sessionKey != "" {
		list := append(h.sessions[sessionKey], c)
		for len(list) > maxStreamsPerSession {
			oldest := list[0]
			list = list[1:]
			oldest.close()
		}
		h.sessions[sessionKey] = list
	}
	return c
}

func (h *Hub) unsubscribe(c *client) {
	h.mu.Lock()
	defer h.mu.Unlock()

	for _, topic := range c.topics {
		if m, ok := h.topics[topic]; ok {
			delete(m, c.id)
			if len(m) == 0 {
				delete(h.topics, topic)
			}
		}
	}
	if c.sessionKey != "" {
		list := h.sessions[c.sessionKey]
		filtered := list[:0]
		for _, item := range list {
			if item.id != c.id {
				filtered = append(filtered, item)
			}
		}
		if len(filtered) == 0 {
			delete(h.sessions, c.sessionKey)
		} else {
			h.sessions[c.sessionKey] = filtered
		}
	}
	c.close()
}

func (h *Hub) targetsFor(topic string) []*client {
	h.mu.RLock()
	subs := h.topics[topic]
	if len(subs) == 0 {
		h.mu.RUnlock()
		return nil
	}
	targets := make([]*client, 0, len(subs))
	for _, c := range subs {
		targets = append(targets, c)
	}
	h.mu.RUnlock()
	return targets
}

func marshalFrame(evt Event) ([]byte, bool) {
	payload, err := json.Marshal(evt.Data)
	if err != nil {
		return nil, false
	}
	return []byte(fmt.Sprintf("event: %s\ndata: %s\n\n", evt.Type, payload)), true
}

// Publish sends a critical SSE event (never dropped by progress noise).
func (h *Hub) Publish(topic string, evt Event) {
	frame, ok := marshalFrame(evt)
	if !ok {
		return
	}
	for _, c := range h.targetsFor(topic) {
		c.sendCritical(frame)
	}
}

// PublishProgress sends a coalesced progress event keyed by coalesceKey (e.g., upload_id).
func (h *Hub) PublishProgress(topic, coalesceKey string, evt Event) {
	frame, ok := marshalFrame(evt)
	if !ok {
		return
	}
	for _, c := range h.targetsFor(topic) {
		c.sendProgress(coalesceKey, frame)
	}
}

// PublishSpace notifies the space topic and strictly the owning workspace user's topic (NEVER a global admin broadcast).
// For lifecycle events (revoked, space_updated), also notifies upload-only guests via space-lifecycle:<id>.
func (h *Hub) PublishSpace(ownerID, spaceID string, evt Event) {
	if evt.Type == "file_progress" {
		key := spaceID
		if m, ok := evt.Data.(map[string]any); ok {
			if uid, ok := m["upload_id"].(string); ok && uid != "" {
				key = uid
			}
		}
		h.PublishProgress("space:"+spaceID, key, evt)
		if ownerID != "" {
			h.PublishProgress("user:"+ownerID, "user:"+key, Event{
				Type: evt.Type,
				Data: map[string]any{
					"space_id": spaceID,
					"payload":  evt.Data,
				},
			})
		}
		return
	}

	h.Publish("space:"+spaceID, evt)
	if evt.Type == "revoked" || evt.Type == "space_updated" || evt.Type == "batch_closed" {
		h.Publish("space-lifecycle:"+spaceID, evt)
	}
	if ownerID != "" {
		h.Publish("user:"+ownerID, Event{
			Type: evt.Type,
			Data: map[string]any{
				"space_id": spaceID,
				"payload":  evt.Data,
			},
		})
	}
}

// DisconnectTopic sends an optional final critical event and closes all clients subscribed to topic.
func (h *Hub) DisconnectTopic(topic string, finalEvt *Event) {
	if topic == "" {
		return
	}
	var frame []byte
	var hasFrame bool
	if finalEvt != nil && finalEvt.Type != "" {
		frame, hasFrame = marshalFrame(*finalEvt)
	}
	for _, c := range h.targetsFor(topic) {
		if hasFrame {
			c.sendCritical(frame)
		}
		c.close()
	}
}

// DisconnectUser immediately terminates all live workspace SSE streams for a specific user account.
func (h *Hub) DisconnectUser(userID string) {
	if userID == "" {
		return
	}
	evt := Event{Type: "session_revoked", Data: map[string]any{"user_id": userID}}
	h.DisconnectTopic("user:"+userID, &evt)
}

// DisconnectOwnerGuests terminates all guest SSE streams belonging to spaces owned by userID.
func (h *Hub) DisconnectOwnerGuests(userID string) {
	if userID == "" {
		return
	}
	evt := Event{Type: "revoked", Data: map[string]any{"reason": "owner_unavailable"}}
	h.DisconnectTopic("owner-guests:"+userID, &evt)
}

// DisconnectSession terminates all SSE streams bound to a specific sessionKey (e.g. "user:<uid>:<sid>").
func (h *Hub) DisconnectSession(sessionKey string) {
	if sessionKey == "" {
		return
	}
	h.mu.RLock()
	list := append([]*client(nil), h.sessions[sessionKey]...)
	h.mu.RUnlock()
	evt := Event{Type: "session_revoked", Data: map[string]any{}}
	frame, ok := marshalFrame(evt)
	for _, c := range list {
		if ok {
			c.sendCritical(frame)
		}
		c.close()
	}
}

// DisconnectSpace notifies and closes all guest SSE streams listening on a specific space.
func (h *Hub) DisconnectSpace(spaceID string) {
	if spaceID == "" {
		return
	}
	evt := Event{Type: "revoked", Data: map[string]any{"space_id": spaceID}}
	h.DisconnectTopic("space:"+spaceID, &evt)
	h.DisconnectTopic("space-lifecycle:"+spaceID, &evt)
}

// PublishTokenEvent notifies listeners holding a specific capability token (e.g. pause/resume/revoke/rotate).
func (h *Hub) PublishTokenEvent(tokenID string, evt Event) {
	if tokenID == "" {
		return
	}
	h.Publish("token:"+tokenID, evt)
}

// ServeHTTP streams SSE events for a single topic, sending an initial snapshot first.
func (h *Hub) ServeHTTP(w http.ResponseWriter, r *http.Request, topic, sessionKey string, initial Event) {
	h.ServeHTTPTopics(w, r, []string{topic}, sessionKey, initial)
}

// ServeHTTPTopics streams SSE events across multiple topics with critical-before-progress prioritization.
func (h *Hub) ServeHTTPTopics(w http.ResponseWriter, r *http.Request, topics []string, sessionKey string, initial Event) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache, no-store, no-transform")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")

	c := h.subscribeTopics(topics, sessionKey)
	defer h.unsubscribe(c)

	if initial.Type != "" {
		if frame, ok := marshalFrame(initial); ok {
			_, _ = w.Write(frame)
			flusher.Flush()
		}
	}

	ticker := time.NewTicker(heartbeatInterval)
	defer ticker.Stop()

	for {
		// Always prioritize critical events before draining coalesced progress frames
		select {
		case frame := <-c.critCh:
			if _, err := w.Write(frame); err != nil {
				return
			}
			flusher.Flush()
			continue
		default:
		}

		select {
		case <-r.Context().Done():
			return
		case <-c.done:
			// Drain any final queued critical frames (e.g. revoked / session_revoked) before closing stream
			for {
				select {
				case frame := <-c.critCh:
					if _, err := w.Write(frame); err != nil {
						return
					}
					flusher.Flush()
				default:
					return
				}
			}
		case frame := <-c.critCh:
			if _, err := w.Write(frame); err != nil {
				return
			}
			flusher.Flush()
		case <-c.progSig:
			for _, frame := range c.drainProgress() {
				if _, err := w.Write(frame); err != nil {
					return
				}
			}
			flusher.Flush()
		case <-ticker.C:
			if _, err := w.Write([]byte(": keepalive\n\n")); err != nil {
				return
			}
			flusher.Flush()
		}
	}
}
