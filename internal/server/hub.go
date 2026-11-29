package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/coder/websocket"

	"github.com/Zeyad-Azima/CodingAgentCenter/internal/ids"
	"github.com/Zeyad-Azima/CodingAgentCenter/internal/model"
)

// agentConn is one connected device.
type agentConn struct {
	deviceID string
	conn     *websocket.Conn
	wmu      sync.Mutex
	pending  map[string]chan model.Envelope
	pmu      sync.Mutex
}

// Hub tracks connected agents and correlates requests with responses.
type Hub struct {
	mu     sync.RWMutex
	agents map[string]*agentConn
}

func NewHub() *Hub { return &Hub{agents: map[string]*agentConn{}} }

func (h *Hub) Online(deviceID string) bool {
	h.mu.RLock()
	defer h.mu.RUnlock()
	_, ok := h.agents[deviceID]
	return ok
}

func (h *Hub) add(a *agentConn) {
	h.mu.Lock()
	if old, ok := h.agents[a.deviceID]; ok {
		old.conn.Close(websocket.StatusPolicyViolation, "replaced by a newer connection")
	}
	h.agents[a.deviceID] = a
	h.mu.Unlock()
}

func (h *Hub) remove(a *agentConn) {
	h.mu.Lock()
	if cur, ok := h.agents[a.deviceID]; ok && cur == a {
		delete(h.agents, a.deviceID)
	}
	h.mu.Unlock()
	a.pmu.Lock()
	for id, ch := range a.pending {
		ch <- model.Envelope{Type: "response", ID: id, Error: "agent disconnected"}
		delete(a.pending, id)
	}
	a.pmu.Unlock()
}

func (a *agentConn) write(ctx context.Context, env model.Envelope) error {
	b, _ := json.Marshal(env)
	a.wmu.Lock()
	defer a.wmu.Unlock()
	wctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	return a.conn.Write(wctx, websocket.MessageText, b)
}

func (a *agentConn) deliver(env model.Envelope) {
	a.pmu.Lock()
	ch, ok := a.pending[env.ID]
	if ok {
		delete(a.pending, env.ID)
	}
	a.pmu.Unlock()
	if ok {
		ch <- env
	}
}

// ErrOffline is returned when the target device is not connected.
var ErrOffline = errors.New("device is offline")

// Call sends a request to a device and waits for the response payload.
func (h *Hub) Call(ctx context.Context, deviceID, op string, req any, out any, timeout time.Duration) error {
	h.mu.RLock()
	a, ok := h.agents[deviceID]
	h.mu.RUnlock()
	if !ok {
		return ErrOffline
	}
	id := ids.Token(8)
	ch := make(chan model.Envelope, 1)
	a.pmu.Lock()
	a.pending[id] = ch
	a.pmu.Unlock()
	payload, _ := json.Marshal(req)
	if err := a.write(ctx, model.Envelope{Type: "request", ID: id, Op: op, Payload: payload}); err != nil {
		a.pmu.Lock()
		delete(a.pending, id)
		a.pmu.Unlock()
		return err
	}
	select {
	case env := <-ch:
		if env.Error != "" {
			return errors.New(env.Error)
		}
		if out != nil {
			return json.Unmarshal(env.Payload, out)
		}
		return nil
	case <-time.After(timeout):
		a.pmu.Lock()
		delete(a.pending, id)
		a.pmu.Unlock()
		return fmt.Errorf("device did not answer within %s", timeout)
	case <-ctx.Done():
		return ctx.Err()
	}
}
