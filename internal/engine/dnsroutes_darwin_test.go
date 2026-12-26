package engine

import (
	"errors"
	"log/slog"
	"net/netip"
	"slices"
	"testing"

	"github.com/lardan099/hyroute/internal/sysdns"
)

// A resolver can be known before IPv6 is available. Adding its route
// may also fail. Neither case should interrupt capture of another one.
func TestDNSRoutesKeepWorkingServer(t *testing.T) {
	a := netip.MustParseAddr("192.168.1.1")
	b := netip.MustParseAddr("fd00::1")
	info := sysdns.Info{All: map[netip.Addr]bool{a: true, b: true}}
	e := &Engine{Core: &Core{}, log: slog.New(slog.DiscardHandler), dnsCapture: true}
	e.SysDNS = NewSysDNSView(func() (sysdns.Info, error) { return info, nil }, nil)
	e.SysDNS.Refresh()

	var calls []string
	fail := true
	sync := func(want ...string) {
		t.Helper()
		calls = nil
		e.reconcileDNSRoutesLocked(func(op string, ip netip.Addr) error {
			calls = append(calls, op+" "+ip.String())
			if op == "add" && ip == b && fail {
				return errors.New("route not ready")
			}
			return nil
		})
		if !slices.Equal(calls, want) {
			t.Errorf("route changes %v, want %v", calls, want)
		}
	}
	sync("add 192.168.1.1")
	sync()
	e.routes6 = true
	sync("add fd00::1")
	fail = false
	sync("add fd00::1")
	sync()
	info.All = map[netip.Addr]bool{b: true}
	e.SysDNS.Refresh()
	sync("delete 192.168.1.1")
	e.dnsCapture = false
	sync("delete fd00::1")
	sync()
}
