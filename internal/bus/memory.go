package bus

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"
)

// MemoryBus is a buffered in-process Queue implementation for single-binary mode and unit tests.
type MemoryBus struct {
	mu      sync.RWMutex
	lanes   map[Lane]chan Envelope
	closed  atomic.Bool
	seq     atomic.Uint64
	bufSize int
}

// NewMemoryBus creates a MemoryBus with per-lane channel capacity bufSize.
func NewMemoryBus(bufSize int) *MemoryBus {
	if bufSize <= 0 {
		bufSize = 4096
	}
	return &MemoryBus{
		lanes: map[Lane]chan Envelope{
			LaneRealtime: make(chan Envelope, bufSize),
			LaneBatch:    make(chan Envelope, bufSize),
		},
		bufSize: bufSize,
	}
}

func (m *MemoryBus) laneChan(lane Lane) chan Envelope {
	m.mu.RLock()
	ch, ok := m.lanes[lane]
	m.mu.RUnlock()
	if ok {
		return ch
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if ch, ok = m.lanes[lane]; !ok {
		ch = make(chan Envelope, m.bufSize)
		m.lanes[lane] = ch
	}
	return ch
}

// Publish enqueues env onto lane, respecting ctx cancellation.
func (m *MemoryBus) Publish(ctx context.Context, lane Lane, env Envelope) error {
	if m.closed.Load() {
		return errors.New("bus: closed")
	}
	if env.ID == "" {
		env.ID = fmt.Sprintf("mem-%d", m.seq.Add(1))
	}
	if env.CreatedAt.IsZero() {
		env.CreatedAt = time.Now().UTC()
	}
	ch := m.laneChan(lane)
	select {
	case ch <- env:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Consume blocks reading envelopes from lane and invoking handler until ctx is canceled or Close is called.
func (m *MemoryBus) Consume(ctx context.Context, lane Lane, _ string, handler Handler) error {
	ch := m.laneChan(lane)
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case env, ok := <-ch:
			if !ok {
				return nil
			}
			if err := handler(ctx, env); err != nil {
				slog.WarnContext(ctx, "bus memory handler failed", "lane", lane, "kind", env.Kind, "error", err)
			}
		}
	}
}

// Close stops accepting new publishes and closes all lane channels.
func (m *MemoryBus) Close() error {
	if !m.closed.CompareAndSwap(false, true) {
		return nil
	}
	m.mu.Lock()
	for _, ch := range m.lanes {
		close(ch)
	}
	m.mu.Unlock()
	return nil
}
