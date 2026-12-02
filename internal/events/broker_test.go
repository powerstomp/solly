package events

import (
	"context"
	"sync"
	"testing"
	"time"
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

	b.Publish(TypeChatMessage, ChatMessagePayload{Room: "indie", Sender: "bob", Body: "hi"})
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

func TestBrokerCoalescing(t *testing.T) {
	b := NewBroker()
	defer b.Close()

	ch, unsub := b.Subscribe(8)
	defer unsub()

	b.Coalesce(TypeSearchUpdated, "s1", SearchUpdatedPayload{SearchID: "s1", HitCount: 1})
	b.Coalesce(TypeSearchUpdated, "s2", SearchUpdatedPayload{SearchID: "s2", HitCount: 5})
	b.Coalesce(TypeSearchUpdated, "s1", SearchUpdatedPayload{SearchID: "s1", HitCount: 12})

	if got := b.CoalescedCount(); got != 1 {
		t.Fatalf("CoalescedCount() = %d, want 1", got)
	}

	flushed := b.Flush()
	if flushed != 2 {
		t.Fatalf("Flush() = %d, want 2", flushed)
	}

	ev1 := <-ch
	ev2 := <-ch
	p1 := ev1.Payload.(SearchUpdatedPayload)
	p2 := ev2.Payload.(SearchUpdatedPayload)
	if p1.SearchID != "s1" || p1.HitCount != 12 {
		t.Fatalf("unexpected first flushed payload: %+v", p1)
	}
	if p2.SearchID != "s2" || p2.HitCount != 5 {
		t.Fatalf("unexpected second flushed payload: %+v", p2)
	}
}

func TestBrokerSubscribeContextAndClose(t *testing.T) {
	b := NewBroker()
	ctx, cancel := context.WithCancel(context.Background())

	ch := b.SubscribeContext(ctx, SubscribeOptions{BufSize: 2})
	if b.SubscriberCount() != 1 {
		t.Fatalf("expected 1 subscriber, got %d", b.SubscriberCount())
	}

	cancel()
	select {
	case _, ok := <-ch:
		if ok {
			t.Fatal("expected channel close after context cancel")
		}
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for context unsubscribe")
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
}

func TestBrokerConcurrentPublishAndUnsubscribe(t *testing.T) {
	b := NewBroker()
	defer b.Close()

	var wg sync.WaitGroup
	for i := range 8 {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			for j := range 50 {
				ch, unsub := b.SubscribeWithOptions(SubscribeOptions{
					BufSize:    4,
					DropPolicy: DropOldest,
				})
				b.Publish(TypeTransfersTick, worker*100+j)
				b.Coalesce(TypeSearchUpdated, "shared", worker*100+j)
				if j%5 == 0 {
					b.Flush()
				}
				select {
				case <-ch:
				default:
				}
				unsub()
			}
		}(i)
	}
	wg.Wait()
}
