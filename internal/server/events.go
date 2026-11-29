package server

import (
	"encoding/json"
	"sync"
)

// Event is pushed to dashboards over Server-Sent Events.
type Event struct {
	Type string `json:"type"` // devices | sessions | jobs | job | snapshots | alerts
	Data any    `json:"data,omitempty"`
}

// Broker fans events out to connected dashboards.
type Broker struct {
	mu   sync.Mutex
	subs map[chan []byte]struct{}
}

func NewBroker() *Broker { return &Broker{subs: map[chan []byte]struct{}{}} }

func (b *Broker) Subscribe() chan []byte {
	ch := make(chan []byte, 64)
	b.mu.Lock()
	b.subs[ch] = struct{}{}
	b.mu.Unlock()
	return ch
}

func (b *Broker) Unsubscribe(ch chan []byte) {
	b.mu.Lock()
	delete(b.subs, ch)
	b.mu.Unlock()
}

// Publish sends an event; slow subscribers drop events rather than block.
func (b *Broker) Publish(e Event) {
	msg, _ := json.Marshal(e)
	b.mu.Lock()
	defer b.mu.Unlock()
	for ch := range b.subs {
		select {
		case ch <- msg:
		default:
		}
	}
}
