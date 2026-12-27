package engine

import (
	"log/slog"
	"net/netip"
	"sync/atomic"
	"testing"
	"time"

	"github.com/lardan099/hyroute/internal/rules"
)

// Late DNS callbacks and the packet loop can enter the same UDP flow.
// When the pending workers are busy the synchronous owner lookup must
// still reserve the flow until the first decision is published.
func TestUDPBusyOwnerLookup(t *testing.T) {
	const dst = "192.0.2.9:3478"
	for _, mode := range []string{"full", "owner appeared", "no buffer space", "lookup panic"} {
		t.Run(mode, func(t *testing.T) {
			h := newHarness(t, rules.Config{DefaultAction: rules.Direct}, Options{})
			h.c.Log = slog.New(slog.DiscardHandler)
			if mode == "no buffer space" {
				h.c.pendBytes = pendingMaxBytes
			} else {
				for range cap(h.c.sem) {
					h.c.sem <- struct{}{}
				}
			}
			before := h.c.pendBytes
			entered, release := make(chan struct{}), make(chan struct{})
			var lookups atomic.Int32
			h.c.OwnerFallback = func(uint8, netip.AddrPort, netip.AddrPort) (uint32, bool) {
				if lookups.Add(1) == 1 {
					close(entered)
					<-release
					if mode == "lookup panic" {
						panic("owner lookup interrupted")
					}
				}
				return 200, true
			}
			done := make(chan struct{})
			go func() {
				defer close(done)
				h.sendUDP(L, dst, []byte("1"))
			}()
			select {
			case <-entered:
			case <-time.After(2 * time.Second):
				close(release)
				t.Fatal("owner lookup did not start")
			}
			if mode == "owner appeared" {
				h.own(17, L, dst, 200)
			}
			h.sendUDP(L, dst, []byte("2"))
			close(release)
			<-done
			if h.c.pendBytes != before || len(h.c.pending) != 0 {
				t.Fatalf("pending after lookup: %d bytes, %d keys", h.c.pendBytes, len(h.c.pending))
			}
			want := "12"
			if mode == "lookup panic" {
				if h.c.Panics.Load() != 1 || len(h.out) != 0 || lookups.Load() != 1 {
					t.Fatal("failed batch replayed")
				}
				h.own(17, L, dst, 200)
				h.sendUDP(L, dst, []byte("3"))
				want = "3"
			}
			if mode == "no buffer space" {
				want = "1"
				if n := h.c.PendingFull.Load(); n != 2 {
					t.Errorf("full queue events %d, want the fallback and one drop", n)
				}
			}
			var got string
			for len(h.out) != 0 {
				p := h.next(t)
				got += string(p.pkt.Payload())
			}
			if got != want || lookups.Load() != 1 {
				t.Errorf("datagrams %q, want %q, owner lookups %d", got, want, lookups.Load())
			}
			if n := len(h.c.Flows.Active(time.Now())); n != 1 {
				t.Errorf("got %d active records for one socket", n)
			}
			h.c.Maintain(time.Now().Add(time.Hour))
			if n := len(h.c.Flows.Active(time.Now())); n != 0 {
				t.Errorf("%d active records after expiry", n)
			}
		})
	}
}
