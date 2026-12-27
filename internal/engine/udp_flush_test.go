package engine

import (
	"context"
	"net/netip"
	"testing"
	"time"

	"github.com/lardan099/hyroute/internal/divert"
	"github.com/lardan099/hyroute/internal/flows"
	"github.com/lardan099/hyroute/internal/rules"
)

type udpFlushTunnel struct {
	*fakeTunnel
	afterFirst func()
}

func (f *udpFlushTunnel) NoteTraffic(sent, recv int64) {
	f.fakeTunnel.NoteTraffic(sent, recv)
	if sent > 0 && f.sent.Load() == 1 {
		f.afterFirst()
	}
}

// A new packet arrives between two writes from the startup queue.
// Observe the order at a real loopback SOCKS5 relay.
func TestUDPAssociateFlushOrder(t *testing.T) {
	relay := newSocksRelay(t, nil)
	h := newHarness(t, rules.Config{DefaultAction: rules.Tunnel}, Options{})
	h.tun.client = relay.client()
	tun := &udpFlushTunnel{fakeTunnel: h.tun}
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	s := &udpSession{c: h.c, local: netip.MustParseAddrPort(L), tun: tun, cancel: cancel}
	defer s.close()
	dst := netip.MustParseAddrPort("203.0.113.1:3478")
	rec := new(flows.Record)
	send := func(id byte) { s.send([]byte{id}, dst, new(divert.Address), rec, time.Now()) }
	send(1)
	send(2)
	tun.afterFirst = func() { send(3) }
	s.connect(ctx)
	send(4)
	got := relay.waitRelay(t, 4)
	for i, p := range got {
		if len(p.payload) != 1 || p.payload[0] != byte(i+1) {
			t.Fatalf("packet %d got %v, want %d", i+1, p.payload, i+1)
		}
	}
	if rec.Sent.Load() != 4 || h.c.UDPDropped.Load() != 0 {
		t.Fatal("wrong packet accounting")
	}
}

// Reading must not wait for a busy queue to drain, and a close during
// the flush must not be overwritten by a transition back to ready.
func TestUDPAssociateFlushClose(t *testing.T) {
	relay := newSocksRelay(t, echoReply)
	h := newHarness(t, rules.Config{DefaultAction: rules.Tunnel}, Options{})
	h.tun.client = relay.client()
	tun := &udpFlushTunnel{fakeTunnel: h.tun}
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	s := &udpSession{c: h.c, local: netip.MustParseAddrPort(L), tun: tun, cancel: cancel}
	defer s.close()
	dst := netip.MustParseAddrPort("203.0.113.1:3478")
	rec := new(flows.Record)
	send := func() { s.send([]byte{1}, dst, new(divert.Address), rec, time.Now()) }
	send()
	tun.afterFirst = func() {
		for range sessionQueueMax + 1 {
			send()
		}
		if h.c.UDPDropped.Load() != 1 {
			t.Fatal("startup queue limit not enforced")
		}
		if i := h.next(t); i.addr.Outbound() || len(i.pkt.Payload()) != 1 {
			t.Fatal("missing early reply")
		}
		s.close()
	}
	s.connect(ctx)
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.state != sessClosed || s.queue != nil || rec.Sent.Load() != 1 {
		t.Fatalf("state=%v queue=%d sent=%d", s.state, len(s.queue), rec.Sent.Load())
	}
}
