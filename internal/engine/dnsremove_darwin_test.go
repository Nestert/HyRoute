package engine

import (
	"errors"
	"log/slog"
	"net/netip"
	"slices"
	"testing"

	"github.com/lardan099/hyroute/internal/sysdns"
	"golang.org/x/net/route"
	"golang.org/x/sys/unix"
)

// Exercise only the reconciler. No real interface, routes or commands.
func TestDNSRouteDeleteRetry(t *testing.T) {
	for _, tc := range []string{"disable", "change network", "return", "return after removal", "removed elsewhere", "read error"} {
		t.Run(tc, func(t *testing.T) {
			a, b := netip.MustParseAddr("192.168.1.1"), netip.MustParseAddr("fd00::2")
			info := sysdns.Info{All: map[netip.Addr]bool{a: true}}
			e := &Engine{Core: &Core{}, log: slog.New(slog.DiscardHandler), dnsCapture: true, routes6: true}
			e.SysDNS = NewSysDNSView(func() (sysdns.Info, error) { return info, nil }, nil)
			e.SysDNS.Refresh()
			deletes := 0
			var calls []string
			change := func(op string, ip netip.Addr) error {
				calls = append(calls, op+" "+ip.String())
				if op == "delete" {
					deletes++
					if deletes == 1 {
						return errors.New("route temporarily busy")
					}
				}
				return nil
			}
			reads := 0
			read := func() (map[netip.Addr]bool, error) {
				reads++
				if tc == "read error" && reads == 1 {
					return nil, errors.New("routing table busy")
				}
				return map[netip.Addr]bool{a: tc != "removed elsewhere" && tc != "return after removal"}, nil
			}
			step := func(want ...string) {
				t.Helper()
				calls = nil
				e.reconcileDNSRoutesLocked(change, read)
				if !slices.Equal(calls, want) {
					t.Errorf("changes %v, want %v", calls, want)
				}
			}
			step("add " + a.String())
			if tc == "change network" {
				info.All = map[netip.Addr]bool{b: true}
				e.SysDNS.Refresh()
				step("delete "+a.String(), "add "+b.String())
			} else {
				e.dnsCapture = false
				step("delete " + a.String())
			}
			switch tc {
			case "return":
				e.dnsCapture = true
				step() // do not add again or delete the wanted route
			case "return after removal":
				e.dnsCapture = true
				step("add " + a.String())
			case "removed elsewhere":
				step() // never delete another interface's replacement
			case "read error":
				step() // do not guess whether we still own it
				step("delete " + a.String())
			default:
				step("delete " + a.String())
			}
			step()
			wantReads := 1
			if tc == "read error" {
				wantReads++
			}
			if len(e.dnsDeletePending) != 0 || reads != wantReads {
				t.Fatalf("pending %v after %d reads", e.dnsDeletePending, reads)
			}
		})
	}
}

func TestInterfaceHosts(t *testing.T) {
	v4, v6 := netip.MustParseAddr("10.0.0.1"), netip.MustParseAddr("fd00::1")
	entry := func(index, flags int, dst route.Addr) route.Message {
		return &route.RouteMessage{Index: index, Flags: unix.RTF_UP | flags, Addrs: []route.Addr{dst}}
	}
	const host = unix.RTF_HOST
	msgs := []route.Message{
		entry(7, host, &route.Inet4Addr{IP: v4.As4()}),
		entry(7, host, &route.Inet6Addr{IP: v6.As16()}),
		entry(8, host, &route.Inet4Addr{IP: [4]byte{10, 0, 0, 2}}),
		entry(7, 0, &route.Inet4Addr{IP: [4]byte{10, 0, 0, 3}}),
		entry(7, host|rtfIfScope, &route.Inet4Addr{IP: [4]byte{10, 0, 0, 4}}),
		entry(7, host|unix.RTF_GATEWAY, &route.Inet4Addr{IP: [4]byte{10, 0, 0, 5}}),
		&route.RouteMessage{Index: 7, Flags: host},
	}
	if got := interfaceHosts(msgs, 7); len(got) != 2 || !got[v4] || !got[v6] {
		t.Fatalf("wrong routes: %v", got)
	}
}
