//go:build darwin

package engine

import (
	"errors"
	"log/slog"
	"net/netip"
	"slices"
	"testing"

	"golang.org/x/net/route"
	"golang.org/x/sys/unix"
)

func TestServerRouteRemoval(t *testing.T) {
	for _, ip := range []netip.Addr{netip.MustParseAddr("192.0.2.9"), netip.MustParseAddr("2001:db8::9")} {
		for _, mode := range []string{"removed", "read failed", "another interface", "another gateway", "absent", "returned", "new gateway", "old route gone", "replaced while changing", "stop"} {
			t.Run(ip.String()+"/"+mode, func(t *testing.T) {
				old := defaultRoute{Index: 1, Name: "a", Gateway: netip.MustParseAddr("192.0.2.1")}
				other := netip.MustParseAddr("192.0.2.2")
				if ip.Is6() {
					old.Gateway = netip.MustParseAddr("fe80::1")
					other = netip.MustParseAddr("fe80::2")
				}
				e := &Engine{log: slog.New(slog.DiscardHandler), hostRoutes: map[netip.Addr]defaultRoute{ip: old}, def4: old, def6: old}
				installed := map[netip.Addr]defaultRoute{ip: old}
				reads := 0
				read := func() (map[netip.Addr]defaultRoute, error) {
					reads++
					if mode == "read failed" && reads == 1 {
						return nil, errors.New("route dump interrupted")
					}
					return installed, nil
				}
				var calls []string
				first := true
				command := func(_ string, args ...string) error {
					if args[5] != ip.String() {
						t.Fatal(args)
					}
					calls = append(calls, args[2])
					if first {
						first = false
						return errors.New("temporarily unavailable")
					}
					if args[2] == "delete" {
						if !slices.Equal(args, hostRouteArgs("delete", ip, old)) || installed[ip] != old {
							t.Fatalf("deleted a replacement: %v", args)
						}
						delete(installed, ip)
					}
					if args[2] == "add" {
						if installed[ip].Index != 0 {
							return errors.New("File exists")
						}
						if !slices.Equal(args, hostRouteArgs("add", ip, e.def4)) {
							t.Fatal(args)
						}
						installed[ip] = e.def4
					}
					return nil
				}
				sync := func(changed bool) { e.reconcileHostRoutesLocked(changed, e.serverIPs, command, read) }
				if mode == "stop" {
					e.clearHostRoutesLocked(command, read)
					if !slices.Equal(calls, []string{"delete", "delete"}) || len(installed) != 0 {
						t.Fatal(calls, installed)
					}
					return
				}
				initial := []string{"delete"}
				if mode == "new gateway" || mode == "replaced while changing" || mode == "old route gone" {
					initial = append(initial, "add")
					if mode == "old route gone" {
						delete(installed, ip)
					}
					e.serverIPs = []netip.Addr{ip}
					e.def4.Gateway = other
					e.def6 = e.def4
				}
				sync(true)
				if !slices.Equal(calls, initial) || reads != 0 {
					t.Fatal(calls, reads)
				}
				calls = nil
				var want []string
				switch mode {
				case "removed", "read failed":
					want = []string{"delete"}
				case "another interface":
					installed[ip] = defaultRoute{Index: 2, Name: "b", Gateway: old.Gateway}
				case "another gateway":
					installed[ip] = defaultRoute{Index: 1, Name: "a", Gateway: other}
				case "absent":
					delete(installed, ip)
				case "returned":
					e.serverIPs = []netip.Addr{ip}
				case "new gateway":
					want = []string{"delete", "add"}
				case "replaced while changing":
					installed[ip] = defaultRoute{Index: 2, Name: "b", Gateway: other}
					want = []string{"add"}
				}
				if mode == "read failed" {
					sync(false)
					if len(calls) > 0 || reads != 1 {
						t.Fatal(calls, reads)
					}
				}
				sync(mode == "returned")
				if !slices.Equal(calls, want) || len(e.pendingHostDeletes) > 0 {
					t.Fatal(calls, want, e.pendingHostDeletes)
				}
				if (mode == "returned" || mode == "new gateway" || mode == "old route gone") && e.hostRoutes[ip] != e.def4 {
					t.Fatal(e.hostRoutes)
				}
				calls = nil
				before := reads
				sync(false)
				if mode == "replaced while changing" {
					if !slices.Equal(calls, []string{"add"}) {
						t.Fatal(calls)
					}
				} else if len(calls) > 0 {
					t.Fatal(calls)
				}
				if reads != before {
					t.Fatal("steady state read the route table again")
				}
			})
		}
	}
}

func TestServerRouteSnapshot(t *testing.T) {
	const flags = unix.RTF_UP | unix.RTF_HOST | unix.RTF_STATIC
	ip := netip.MustParseAddr("192.0.2.9")
	gw := netip.MustParseAddr("192.0.2.1")
	ip6 := netip.MustParseAddr("2001:db8::9")
	gw6 := netip.MustParseAddr("fe80::1")
	names := map[int]string{1: "a"}
	msg := &route.RouteMessage{Index: 1, Flags: flags | unix.RTF_GATEWAY, Addrs: []route.Addr{&route.Inet4Addr{IP: ip.As4()}, &route.Inet4Addr{IP: gw.As4()}}}
	get := func() map[netip.Addr]defaultRoute { return serverRouteSnapshot([]route.Message{msg}, names) }
	if got := get()[ip]; got != (defaultRoute{1, "a", gw}) {
		t.Fatal(got)
	}
	for _, f := range []int{flags | rtfIfScope, flags &^ unix.RTF_STATIC, flags &^ unix.RTF_HOST, flags &^ unix.RTF_UP, flags | unix.RTF_LLINFO, flags | unix.RTF_REJECT, flags | unix.RTF_BLACKHOLE} {
		msg.Flags = f
		if len(get()) > 0 {
			t.Fatal(f)
		}
	}
	msg.Flags = flags | unix.RTF_GATEWAY
	msg.Addrs = []route.Addr{&route.Inet6Addr{IP: ip6.As16()}, &route.Inet6Addr{IP: gw6.As16(), ZoneID: 1}}
	if got := get()[ip6]; got != (defaultRoute{1, "a", gw6}) {
		t.Fatal(got)
	}
	msg.Addrs[1] = &route.LinkAddr{Index: 1}
	if len(get()) > 0 {
		t.Fatal("unknown gateway")
	}
	msg.Flags = flags
	if got := get()[ip6]; got != (defaultRoute{Index: 1, Name: "a"}) {
		t.Fatal(got)
	}
	msg.Index = 2
	if len(get()) > 0 {
		t.Fatal("unknown interface")
	}
}
