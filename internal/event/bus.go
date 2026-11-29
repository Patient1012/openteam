package event

import (
	"context"
	"errors"
	"sync"
)

// ErrBusClosed is returned when publishing to a closed bus.
var ErrBusClosed = errors.New("event bus is closed")

// Subscription is a view of an event stream. Cancel removes the subscription
// and closes Done; the events channel is never closed by the bus, which avoids
// send-on-closed-channel races with concurrent publishers.
type Subscription struct {
	events chan Event
	done   chan struct{}
	cancel func()
}

// C returns the channel on which events are delivered.
func (s *Subscription) C() <-chan Event {
	return s.events
}

// Done is closed when the subscription is cancelled or the bus is closed.
func (s *Subscription) Done() <-chan struct{} {
	return s.done
}

// Cancel removes the subscription. It is safe to call more than once.
func (s *Subscription) Cancel() {
	s.cancel()
}

// Bus fans typed events out to in-process subscribers.
type Bus struct {
	mu      sync.Mutex
	subs    map[uint64]chan Event
	cancels map[uint64]chan struct{}
	nextID  uint64
	closed  bool
}

// NewBus creates an empty bus.
func NewBus() *Bus {
	return &Bus{
		subs:    make(map[uint64]chan Event),
		cancels: make(map[uint64]chan struct{}),
	}
}

// Subscribe registers a new subscriber with the given channel buffer.
func (b *Bus) Subscribe(buffer int) *Subscription {
	if buffer < 0 {
		buffer = 0
	}
	b.mu.Lock()
	defer b.mu.Unlock()

	id := b.nextID + 1
	b.nextID = id
	events := make(chan Event, buffer)
	done := make(chan struct{})
	if b.closed {
		close(done)
		return &Subscription{events: events, done: done, cancel: func() {}}
	}

	b.subs[id] = events
	b.cancels[id] = done
	var once sync.Once
	cancel := func() {
		once.Do(func() {
			b.mu.Lock()
			defer b.mu.Unlock()
			if _, active := b.cancels[id]; !active {
				return // bus already closed this subscription
			}
			delete(b.subs, id)
			delete(b.cancels, id)
			close(done)
		})
	}
	return &Subscription{events: events, done: done, cancel: cancel}
}

// Publish delivers an event to every current subscriber. Delivery respects ctx
// so a slow subscriber cannot block the core indefinitely.
func (b *Bus) Publish(ctx context.Context, e Event) error {
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return ErrBusClosed
	}
	type target struct {
		events chan Event
		done   <-chan struct{}
	}
	targets := make([]target, 0, len(b.subs))
	for id, ch := range b.subs {
		targets = append(targets, target{events: ch, done: b.cancels[id]})
	}
	b.mu.Unlock()

	for _, t := range targets {
		select {
		case t.events <- e:
		case <-t.done:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return nil
}

// Close stops all subscriptions. Future Subscribe calls return cancelled
// subscriptions and Publish returns ErrBusClosed.
func (b *Bus) Close() {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return
	}
	b.closed = true
	for id, done := range b.cancels {
		delete(b.subs, id)
		delete(b.cancels, id)
		close(done)
	}
}
