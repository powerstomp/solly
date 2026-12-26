package events

import (
	"context"
	"sync"
	"testing"
	"testing/synctest"
)

func TestBrokerPublishSubscribeLifecycle(t *testing.T) {
	b := NewBroker()
	defer b.Close()

	ch1, unsub1 := b.Subscribe(4)
	ch2, unsub2 := b.Subscribe(4)

	if got := b.SubscriberCount(); got != 2 {
		t.Fatalf("SubscriberCount() = %d, want 2", got)
	}

	b.Publish(TypeConnStatus, ConnStatusPayload{State: "online", Username: "alice"})

	ev1 := <-ch1
	ev2 := <-ch2
	if ev1.ID != 1 || ev2.ID != 1 {
		t.Fatalf("expected matching event ID 1, got %d and %d", ev1.ID, ev2.ID)
	}
	if ev1.Type != TypeConnStatus {
		t.Fatalf("expected type %q, got %q", TypeConnStatus, ev1.Type)
	}

	// Unsubscribe must be idempotent and close the channel.
	unsub1()
	unsub1()

	if _, ok := <-ch1; ok {
		t.Fatal("expected ch1 to be closed after unsubscribe")
	}
	if got := b.SubscriberCount(); got != 1 {
		t.Fatalf("SubscriberCount() = %d, want 1", got)
	}

	b.Publish(TypeChatMessage, ChatMessagePayload{Kind: ChatKindRoom, Channel: "indie", Sender: "bob", Body: "hi"})
	ev2 = <-ch2
	if ev2.ID != 2 || ev2.Type != TypeChatMessage {
		t.Fatalf("unexpected second event: %+v", ev2)
	}

	unsub2()
	if got := b.SubscriberCount(); got != 0 {
		t.Fatalf("SubscriberCount() = %d, want 0", got)
	}
}

func TestBrokerDropSemantics(t *testing.T) {
	b := NewBroker()
	defer b.Close()

	slowNewest, unsubNewest := b.SubscribeWithOptions(SubscribeOptions{
		BufSize:    2,
		DropPolicy: DropNewest,
	})
	defer unsubNewest()

	slowOldest, unsubOldest := b.SubscribeWithOptions(SubscribeOptions{
		BufSize:    2,
		DropPolicy: DropOldest,
	})
	defer unsubOldest()

	for i := 1; i <= 4; i++ {
		b.Publish(TypeTransfersTick, i)
	}

	if got := b.PublishedCount(); got != 4 {
		t.Fatalf("PublishedCount() = %d, want 4", got)
	}
	if got := b.DroppedCount(); got != 2 {
		t.Fatalf("DroppedCount() = %d, want 2 (only DropNewest fails delivery)", got)
	}

	// DropNewest kept events 1 and 2.
	if got := (<-slowNewest).Payload.(int); got != 1 {
		t.Fatalf("DropNewest[0] = %d, want 1", got)
	}
	if got := (<-slowNewest).Payload.(int); got != 2 {
		t.Fatalf("DropNewest[1] = %d, want 2", got)
	}

	// DropOldest kept events 3 and 4.
	if got := (<-slowOldest).Payload.(int); got != 3 {
		t.Fatalf("DropOldest[0] = %d, want 3", got)
	}
	if got := (<-slowOldest).Payload.(int); got != 4 {
		t.Fatalf("DropOldest[1] = %d, want 4", got)
	}
}

func TestBrokerSubscribeContextAndClose(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		b := NewBroker()
		ctx, cancel := context.WithCancel(t.Context())

		ch := b.SubscribeContext(ctx, SubscribeOptions{BufSize: 2})
		if b.SubscriberCount() != 1 {
			t.Fatalf("expected 1 subscriber, got %d", b.SubscriberCount())
		}

		cancel()
		synctest.Wait()
		if _, ok := <-ch; ok {
			t.Fatal("expected channel close after context cancel")
		}

		ch2, _ := b.Subscribe(2)
		b.Close()
		if _, ok := <-ch2; ok {
			t.Fatal("expected ch2 closed after Broker.Close")
		}

		// Subscribing or publishing after Close must not panic.
		b.Publish(TypeConnStatus, nil)
		closedCh, unsub := b.Subscribe(2)
		unsub()
		if _, ok := <-closedCh; ok {
			t.Fatal("expected closed channel after Broker.Close")
		}
	})
}

func TestBrokerConcurrentPublishAndUnsubscribe(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		b := NewBroker()
		defer b.Close()

		var wg sync.WaitGroup
		for i := range 8 {
			wg.Go(func() {
				for j := range 50 {
					ch, unsub := b.SubscribeWithOptions(SubscribeOptions{
						BufSize:    4,
						DropPolicy: DropOldest,
					})
					b.Publish(TypeTransfersTick, i*100+j)
					select {
					case <-ch:
					default:
					}
					unsub()
				}
			})
		}
		wg.Wait()
	})
}
