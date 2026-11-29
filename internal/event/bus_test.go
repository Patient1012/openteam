package event_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/Patient1012/openteam/internal/event"
)

func TestBusPublishToSubscribers(t *testing.T) {
	bus := event.NewBus()
	first := bus.Subscribe(4)
	second := bus.Subscribe(4)
	defer bus.Close()

	e := event.New(event.AgentStarted)
	if err := bus.Publish(context.Background(), e); err != nil {
		t.Fatalf("publish: %v", err)
	}
	for name, sub := range map[string]*event.Subscription{"first": first, "second": second} {
		select {
		case got := <-sub.C():
			if got.Type != event.AgentStarted {
				t.Fatalf("%s: wrong event type %q", name, got.Type)
			}
		case <-time.After(time.Second):
			t.Fatalf("%s: event not delivered", name)
		}
	}
}

func TestBusCancelStopsDelivery(t *testing.T) {
	bus := event.NewBus()
	sub := bus.Subscribe(1)
	sub.Cancel()
	sub.Cancel() // idempotent

	if err := bus.Publish(context.Background(), event.New(event.TaskCompleted)); err != nil {
		t.Fatalf("publish: %v", err)
	}
	select {
	case e := <-sub.C():
		t.Fatalf("cancelled subscriber received %v", e)
	case <-sub.Done():
	default:
		t.Fatal("Done should be closed after cancel")
	}
}

func TestBusClose(t *testing.T) {
	bus := event.NewBus()
	sub := bus.Subscribe(1)
	bus.Close()
	bus.Close() // idempotent

	if err := bus.Publish(context.Background(), event.New(event.AgentStarted)); !errors.Is(err, event.ErrBusClosed) {
		t.Fatalf("expected ErrBusClosed, got %v", err)
	}
	select {
	case <-sub.Done():
	default:
		t.Fatal("Done should be closed after bus close")
	}
	sub.Cancel() // must be safe after the bus closed the subscription
	late := bus.Subscribe(1)
	select {
	case <-late.Done():
	default:
		t.Fatal("subscribing to closed bus should return cancelled subscription")
	}
}

func TestBusPublishRespectsContext(t *testing.T) {
	bus := event.NewBus()
	sub := bus.Subscribe(0) // no reader, unbuffered
	defer bus.Close()
	defer sub.Cancel()
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if err := bus.Publish(ctx, event.New(event.MessageStarted)); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected deadline exceeded, got %v", err)
	}
}
