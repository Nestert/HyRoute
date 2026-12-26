package engine

import (
	"sync"
	"testing"
	"time"

	"github.com/lardan099/hyroute/internal/rules"
	"github.com/lardan099/hyroute/internal/socks5"
)

// The same application socket and destination may already be on another
// profile by the time a reply arrives on the old association.
func TestUDPReplyAfterFallback(t *testing.T) {
	release := make(chan struct{})
	unblock := sync.OnceFunc(func() { close(release) })
	defer unblock()
	old := newSocksRelay(t, func(_ socks5.Addr, p []byte) []byte { <-release; return p })
	next := newSocksRelay(t, echoReply)
	cfg := rules.Config{DefaultAction: rules.Direct, Rules: []rules.Rule{
		{Name: "game", App: &rules.AppMatch{Pattern: "game.exe"}, Protocol: "udp", Action: rules.Tunnel, Profile: "a", Fallback: []string{"b"}},
	}}
	h := newHarness(t, cfg, Options{})
	a, b := &fakeTunnel{client: old.client()}, &fakeTunnel{client: next.client()}
	for _, srv := range []*fakeTunnel{a, b} {
		srv.up.Store(true)
		srv.udp.Store(true)
	}
	h.extra["a"], h.extra["b"] = a, b
	const dst = "203.0.113.1:3478"
	h.own(17, L, dst, 400)
	h.sendUDP(L, dst, []byte("late"))
	old.waitRelay(t, 1)
	a.udp.Store(false)
	h.sendUDP(L, dst, []byte("new"))
	i := h.next(t)
	if got := string(i.pkt.Payload()); got != "new" {
		t.Fatal(got)
	}
	waitReceived := func(srv *fakeTunnel, n int64) {
		t.Helper()
		deadline := time.Now().Add(2 * time.Second)
		for srv.recv.Load() < n {
			if time.Now().After(deadline) {
				t.Fatal("reply not accounted to its tunnel")
			}
			time.Sleep(time.Millisecond)
		}
	}
	waitReceived(b, 3)
	current := lastRecord(t, h.c)
	if current.Profile != "b" || current.Recv != 3 {
		t.Fatalf("fallback: %+v", current)
	}
	key := flowKey(L, dst)
	h.c.mu.Lock()
	last := h.c.udp[key].last
	h.c.mu.Unlock()
	unblock()
	i = h.next(t)
	if got := string(i.pkt.Payload()); got != "late" {
		t.Fatal(got)
	}
	waitReceived(a, 4)
	after := lastRecord(t, h.c)
	h.c.mu.Lock()
	refreshed := h.c.udp[key].last.After(last)
	h.c.mu.Unlock()
	if after.Recv != current.Recv || refreshed {
		t.Fatalf("old reply on a changed b: recv %d -> %d, refreshed=%v", current.Recv, after.Recv, refreshed)
	}
}
