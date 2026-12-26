package engine

import (
	"testing"
	"time"

	"github.com/lardan099/hyroute/internal/groups"
	"github.com/lardan099/hyroute/internal/rules"
)

// A continuously sending socket has already used up its retry while
// both targets were unavailable. The next datagram after a server comes
// back should move immediately, even inside the normal retry interval.
func TestUDPReadyRetarget(t *testing.T) {
	for _, tc := range []struct {
		name, target, back string
		fallback           []string
	}{
		{"primary", "a", "a", []string{"b"}}, {"fallback", "a", "b", []string{"b"}}, {"group", grp1, "b", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dst, client := udpEcho(t, 0)
			cfg := rules.Config{DefaultAction: rules.Direct, Rules: []rules.Rule{
				{Name: "game", App: &rules.AppMatch{Pattern: "game.exe"}, Protocol: "udp", Action: rules.Tunnel, Profile: tc.target, Fallback: tc.fallback},
			}}
			g := newGroupRig(t, cfg, Options{NoDefaultExclusions: true}, []string{"a", "b"}, groups.Group{ID: grp1, Name: "G", Strategy: groups.Failover, Members: []string{"a", "b"}})
			for _, srv := range g.tuns {
				srv.client = client
				srv.udp.Store(false)
			}
			g.own(17, L, dst.String(), 400)
			for range 4 {
				g.sendUDP(L, dst.String(), []byte("down"))
			}
			if n := g.c.UDPDropped.Load(); n != 4 {
				t.Fatalf("while down: %d drops", n)
			}
			g.tuns[tc.back].udp.Store(true)
			g.c.UDPReady()
			g.sendUDP(L, dst.String(), []byte("back"))
			if n := g.c.UDPDropped.Load(); n != 4 {
				t.Fatalf("lost first datagram after %s returned: drops %d", tc.back, n)
			}
			if i := g.next(t); i.addr.Outbound() || string(i.pkt.Payload()) != "re:back" {
				t.Fatal("missing tunnel reply")
			}
			if v := lastRecord(t, g.c); v.Profile != tc.back || v.Route != "tunnel" {
				t.Fatalf("wrong target: %+v", v)
			}
		})
	}
}

func TestUDPReadyRetryLimit(t *testing.T) {
	h := newHarness(t, rules.Config{DefaultAction: rules.Direct}, Options{})
	uf := &udpFlow{}
	now := time.Now()
	for i := range 2 {
		if !h.c.retargetDue(uf, now) || h.c.retargetDue(uf, now) {
			t.Fatalf("expected one check at event %d", i)
		}
		if i == 0 {
			h.c.UDPReady()
		}
	}
	if !h.c.retargetDue(uf, now.Add(retargetEvery)) {
		t.Fatal("normal interval did not expire")
	}
}
