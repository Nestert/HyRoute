package engine

import (
	"errors"
	"log/slog"
	"net/netip"
	"slices"
	"testing"
)

// A failed host route needs another add, not another stale-route
// cleanup. Neither the gateway nor the server list has to change.
func TestHostRouteRetry(t *testing.T) {
	a, b := netip.MustParseAddr("192.0.2.9"), netip.MustParseAddr("2001:db8::9")
	e := &Engine{
		log:        slog.New(slog.DiscardHandler),
		hostRoutes: map[netip.Addr]defaultRoute{},
		def4:       defaultRoute{Index: 1, Name: "a"},
		def6:       defaultRoute{Index: 2, Name: "b"},
		serverIPs:  []netip.Addr{a, b},
	}
	fail := true
	var calls []string
	run := func(_ string, args ...string) error {
		calls = append(calls, args[2]+" "+args[5]+" "+args[len(args)-1])
		if args[2] == "add" && args[5] == b.String() && fail {
			return errors.New("not ready")
		}
		return nil
	}
	check := func(changed bool, want ...string) {
		t.Helper()
		calls = nil
		e.syncHostRoutesLocked(changed, run)
		slices.Sort(calls)
		slices.Sort(want)
		if !slices.Equal(calls, want) {
			t.Fatalf("calls %v, want %v", calls, want)
		}
	}
	check(true, "delete 192.0.2.9 a", "add 192.0.2.9 a", "delete 2001:db8::9 b", "add 2001:db8::9 b")
	check(false, "add 2001:db8::9 b")
	check(true, "add 2001:db8::9 b") // same list again
	fail = false
	check(false, "add 2001:db8::9 b")
	check(false)
	// Forget a pending route on removal, even if the other server stays.
	e.def6 = defaultRoute{Index: 3, Name: "c"}
	fail = true
	check(true, "delete 2001:db8::9 b", "delete 2001:db8::9 c", "add 2001:db8::9 c")
	// Switch again before the retry succeeds. Only the new gateway is eligible.
	e.def6 = defaultRoute{Index: 4, Name: "d"}
	check(true, "delete 2001:db8::9 d", "add 2001:db8::9 d")
	check(false, "add 2001:db8::9 d")
	e.serverIPs = []netip.Addr{a}
	check(true)
	check(false)
	if len(e.pendingHosts) != 0 || len(e.hostRoutes) != 1 || e.hostRoutes[a] != e.def4 {
		t.Fatalf("pending %v, installed %v", e.pendingHosts, e.hostRoutes)
	}
}
