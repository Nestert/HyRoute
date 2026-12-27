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
		}, nil)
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

// The first packet can arrive before the first network maintenance tick.
// Install local DNS host routes for both ready families during Start.
func TestDNSRoutesAtStart(t *testing.T) {
	v4, v6 := netip.MustParseAddr("192.168.1.1"), netip.MustParseAddr("fd00::1")
	e := &Engine{Core: &Core{}, log: slog.New(slog.DiscardHandler), dnsCapture: true,
		dev: &tunDevice{name: "utunTest", v6: true}, def6: defaultRoute{Index: 1, Name: "en0"}}
	e.SysDNS = NewSysDNSView(func() (sysdns.Info, error) {
		return sysdns.Info{All: map[netip.Addr]bool{v4: true, v6: true}}, nil
	}, nil)
	e.SysDNS.Refresh()
	var hosts []string
	if err := e.routeAllLocked(func(_ string, args ...string) error {
		if i := slices.Index(args, "-host"); i >= 0 && args[2] == "add" {
			hosts = append(hosts, args[i+1])
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(hosts, []string{v4.String(), v6.String()}) {
		t.Fatalf("DNS routes at start: %v", hosts)
	}
}
