package server

import (
	"testing"
	"time"
)

// A stream whose buffer is full is closed rather than silently losing events:
// the client reconnects, and the web UI reloads on every reconnect.
func TestSlowStreamIsClosedInsteadOfDroppingEvents(t *testing.T) {
	hub := NewSSEHub()
	ch, unsub := hub.Subscribe("u1", nil)
	defer unsub() // safe after the hub closed it

	for i := 0; i < cap(ch)+5; i++ {
		hub.Broadcast("issue.updated", "p1", i)
	}

	got := 0
	timeout := time.After(2 * time.Second)
	for {
		select {
		case _, open := <-ch:
			if !open {
				if got != cap(ch) {
					t.Fatalf("got %d buffered events before close, want %d", got, cap(ch))
				}
				hub.Broadcast("issue.updated", "p1", "after") // must not panic on the closed stream
				return
			}
			got++
		case <-timeout:
			t.Fatalf("stream still open after its buffer overflowed (%d events read)", got)
		}
	}
}
