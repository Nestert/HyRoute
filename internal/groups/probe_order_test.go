package groups

import (
	"context"
	"errors"
	"net"
	"testing"
	"testing/synctest"
	"time"

	"github.com/lardan099/hyroute/internal/socks5"
)

// A blocked automatic probe can finish after a reconnect or a newer
// manual check. Its error must not reset connections on the healthy server.
func TestLateProbe(t *testing.T) {
	for _, action := range []string{"reconnect", "reset", "manual success", "same connection"} {
		t.Run(action, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				g := newRig(t, Group{ID: gid, Name: "G", Strategy: Failover, Members: []string{"a", "b"}})
				g.set(true, "a", "b")
				var resets []string
				g.OnUnhealthy = func(member string) { resets = append(resets, member) }
				release := make(chan struct{})
				started := false
				p := &Prober{
					RT: g.Runtime, Workers: 1,
					Targets: func() ([]string, Probe) { return []string{"a"}, Probe{} },
					Dial: func(context.Context, string, socks5.Addr) (net.Conn, error) {
						started = true
						<-release
						return nil, errors.New("old server offline")
					},
				}
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				go p.Run(ctx)
				synctest.Wait()
				if !started {
					close(release)
					t.Fatal("no probe")
				}
				switch action {
				case "reconnect":
					g.set(false, "a")
					g.set(true, "a")
				case "reset":
					g.ResetSession()
					g.set(true, "a", "b")
				case "manual success":
					g.NoteProbe("a", time.Millisecond, nil)
				case "same connection":
					g.NoteState("a", true)
				}
				close(release)
				synctest.Wait()
				cancel()
				synctest.Wait()
				g.NoteProbe("b", 2*time.Millisecond, nil)
				if action == "same connection" {
					if len(resets) != 1 || g.ServerHealthy("a") {
						t.Fatal("a real failure should trigger fallback")
					}
					return
				}
				if len(resets) != 0 || !g.ServerHealthy("a") {
					t.Errorf("stale result changed routing: reset %v, healthy %v", resets, g.ServerHealthy("a"))
				}
				if h := g.Snapshot(gid, g.usable).Members[0]; h.ProbeError != "" {
					t.Errorf("obsolete error shown: %v", h.ProbeError)
				}
				if action != "manual success" && len(g.DueProbes([]string{"a"}, time.Minute)) != 1 {
					t.Error("the fresh endpoint's immediate probe was lost")
				}
			})
		})
	}
}

func TestProbeFinishOrder(t *testing.T) {
	g := newRig(t, Group{ID: gid, Name: "G", Strategy: Failover, Members: []string{"a", "b"}})
	g.set(true, "a", "b")
	early, late := g.BeginProbe("a"), g.BeginProbe("a")
	if !late(0, errDial) || early(time.Millisecond, nil) {
		t.Fatal("late success overwrote the more recent failure")
	}
	g.NoteProbe("b", time.Millisecond, nil)
	if g.ServerHealthy("a") {
		t.Fatal("a stale success masked an outage")
	}
	fresh := g.BeginProbe("a")
	_ = g.BeginProbe("a") // canceled without a result
	if !fresh(time.Millisecond, nil) || fresh(0, errDial) {
		t.Fatal("a canceled check suppressed a valid result or a result counted twice")
	}
}
