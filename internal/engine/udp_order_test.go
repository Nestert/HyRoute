package engine

import (
	"net/netip"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/lardan099/hyroute/internal/rules"
)

func awaitUDPBarrier(t *testing.T, ch <-chan struct{}) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(3 * time.Second):
		t.Fatal("gate timed out")
	}
}

// Hold the owner worker after publication, before its first SOCKS write.
func TestUDPOwnerQueueOrder(t *testing.T) {
	const dst = "192.0.2.9:3478"
	for _, mode := range []string{"sequential", "mid-drain", "during-replay"} {
		t.Run(mode, func(t *testing.T) {
			h := newHarness(t, rules.Config{DefaultAction: rules.Tunnel}, Options{NoDefaultExclusions: true, IPHelperAfter: time.Microsecond, PendingTimeout: 3 * time.Second})
			h.tun.udp.Store(true)
			relay := newSocksRelay(t, nil)
			h.tun.client = relay.client()
			looking, found, ready, resume := make(chan struct{}), make(chan struct{}), make(chan struct{}), make(chan struct{})
			finish := sync.OnceFunc(func() { close(resume) })
			resolve := sync.OnceFunc(func() { close(found) })
			defer finish()
			defer resolve()
			h.c.OwnerFallback = func(uint8, netip.AddrPort, netip.AddrPort) (uint32, bool) {
				close(looking)
				<-found
				return 400, true
			}
			var paused atomic.Bool
			if mode == "during-replay" {
				h.c.replayHook = func() {
					if paused.CompareAndSwap(false, true) {
						close(ready)
						<-resume
					}
				}
			}
			h.c.Tunnels = func(_ string) Tunnel {
				h.c.mu.Lock()
				published := len(h.c.udp) == 1
				h.c.mu.Unlock()
				if mode != "during-replay" && published && paused.CompareAndSwap(false, true) {
					close(ready)
					<-resume
				}
				return h.tun
			}
			send := func(id string) { h.sendUDP(L, dst, []byte(id)) }
			send("1")
			awaitUDPBarrier(t, looking)
			send("2")
			resolve()
			awaitUDPBarrier(t, ready)
			if mode != "sequential" {
				send("3")
			}
			finish()
			if mode == "sequential" {
				relay.waitRelay(t, 2)
				send("3")
			}
			got := relay.waitRelay(t, 3)
			var order string
			for _, p := range got {
				order += string(p.payload)
			}
			if order != "123" {
				t.Fatalf("packet order %s, expected 123", order)
			}
		})
	}
}
