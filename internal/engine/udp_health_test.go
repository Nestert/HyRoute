package engine

import (
	"net/netip"
	"testing"
	"time"

	"github.com/lardan099/hyroute/internal/groups"
	"github.com/lardan099/hyroute/internal/rules"
	"github.com/lardan099/hyroute/internal/socks5"
)

// Keep the application's source and destination fixed and use a separate
// loopback SOCKS5 server for each member.
func udpHealthRig(t *testing.T, target string, strategy groups.Strategy, fallback ...string) (*groupRig, func(string, string)) {
	t.Helper()
	const dst = "203.0.113.1:3478"
	relay := func(id string) *socks5.Client {
		return newSocksRelay(t, func(_ socks5.Addr, p []byte) []byte {
			return []byte(id + ":" + string(p))
		}).client()
	}
	cfg := rules.Config{DefaultAction: rules.Direct, Rules: []rules.Rule{
		{Name: "game", App: &rules.AppMatch{Pattern: "game.exe"}, Protocol: "udp", Action: rules.Tunnel, Profile: target, Fallback: fallback},
	}}
	g := newGroupRig(t, cfg, Options{NoDefaultExclusions: true}, []string{"a", "b"},
		groups.Group{ID: grp1, Name: "G", Strategy: strategy, Members: []string{"a", "b"}, SwitchAfterErrors: 2})
	g.tuns["a"].client, g.tuns["b"].client = relay("a"), relay("b")
	g.own(17, L, dst, 400)
	return g, func(msg, want string) {
		t.Helper()
		g.sendUDP(L, dst, []byte(msg))
		if i := g.next(t); i.addr.Outbound() || string(i.pkt.Payload()) != want+":"+msg {
			t.Fatalf("want reply from %s, got %q outbound=%v", want, i.pkt.Payload(), i.addr.Outbound())
		}
		if v := lastRecord(t, g.c); v.Profile != want {
			t.Fatalf("%s: recorded %q, want %q", msg, v.Profile, want)
		}
	}
}

// A profile can still have its local SOCKS relay while the next hop is down.
func TestUDPHealthFailover(t *testing.T) {
	for _, tc := range []struct {
		name, target string
		fallback     []string
		strategy     groups.Strategy
	}{
		{"rule", "a", []string{"b"}, groups.Failover},
		{"group", grp1, nil, groups.Failover},
		{"round robin", grp1, nil, groups.RoundRobin},
	} {
		t.Run(tc.name, func(t *testing.T) {
			g, send := udpHealthRig(t, tc.target, tc.strategy, tc.fallback...)
			send("start", "a")
			g.rt.NoteProbe("b", time.Millisecond, nil)
			send("healthy", "a")
			for range groups.ProbeFailLimit {
				g.rt.NoteProbe("a", 0, errFail)
			}
			g.rt.NoteProbe("b", time.Millisecond, nil)
			if !g.c.usable("a", true) || g.rt.ServerHealthy("a") {
				t.Fatal("expected a connected but degraded endpoint")
			}
			send("degraded", "b")
			g.rt.NoteProbe("a", time.Millisecond, nil)
			g.advance(groups.RevertAfter + time.Second)
			send("stay", "b")
		})
	}
}

func TestUDPHealthNoAlternative(t *testing.T) {
	t.Run("both penalised", func(t *testing.T) {
		g, send := udpHealthRig(t, grp1, groups.RoundRobin)
		send("start", "a")
		g.penalise("b")
		g.penalise("a")
		send("both", "a")
		g.rt.NoteDial("b", "x:1", nil)
		send("recovered", "b")
	})
	t.Run("waiting for UDP", func(t *testing.T) {
		g, send := udpHealthRig(t, grp1, groups.RoundRobin)
		send("start", "a")
		g.tuns["b"].udp.Store(false)
		g.penalise("a")
		send("no UDP", "a")
		g.tuns["b"].udp.Store(true)
		g.c.UDPReady()
		send("ready", "b")
	})
	t.Run("owner lookup expired", func(t *testing.T) {
		g, send := udpHealthRig(t, grp1, groups.Failover)
		send("start", "a")
		g.c.Conns.Close(400<<16 | uint64(netip.MustParseAddrPort(L).Port()))
		g.penalise("a")
		send("next", "b")
		if v := lastRecord(t, g.c); v.PID != 400 || v.Process != "game.exe" {
			t.Fatalf("lost process: %+v", v)
		}
	})
	t.Run("different owner", func(t *testing.T) {
		g, send := udpHealthRig(t, grp1, groups.Failover)
		send("start", "a")
		dst := lastRecord(t, g.c).Dst
		g.own(17, L, dst, 200)
		g.penalise("a")
		g.sendUDP(L, dst, []byte("other"))
		if i := g.next(t); !i.addr.Outbound() || lastRecord(t, g.c).PID != 200 {
			t.Fatal("ignored the new owner")
		}
	})
	t.Run("no direct fallback", func(t *testing.T) {
		g, send := udpHealthRig(t, grp1, groups.Failover)
		send("start", "a")
		g.c.Rules.Swap(mustCompile(t, rules.Config{DefaultAction: rules.Direct}))
		g.penalise("a")
		send("keep tunnel", "a")
	})
}
