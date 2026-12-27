//go:build darwin

package engine

import (
	"net"
	"net/netip"
	"syscall"

	"golang.org/x/net/route"
	"golang.org/x/sys/unix"
)

// readServerRoutes is used only after a failed route deletion. The route
// table and interface names must both be available before a retry.
func readServerRoutes() (map[netip.Addr]defaultRoute, error) {
	rib, err := route.FetchRIB(syscall.AF_UNSPEC, route.RIBTypeRoute, 0)
	if err != nil {
		return nil, err
	}
	msgs, err := route.ParseRIB(route.RIBTypeRoute, rib)
	if err != nil {
		return nil, err
	}
	ifaces, err := net.Interfaces()
	if err != nil {
		return nil, err
	}
	names := make(map[int]string, len(ifaces))
	for _, i := range ifaces {
		names[i.Index] = i.Name
	}
	return serverRouteSnapshot(msgs, names), nil
}

func serverRouteSnapshot(msgs []route.Message, names map[int]string) map[netip.Addr]defaultRoute {
	const required = unix.RTF_UP | unix.RTF_HOST | unix.RTF_STATIC
	const exclude = rtfIfScope | unix.RTF_LLINFO | unix.RTF_REJECT | unix.RTF_BLACKHOLE
	ip := func(a route.Addr) netip.Addr {
		switch a := a.(type) {
		case *route.Inet4Addr:
			return netip.AddrFrom4(a.IP)
		case *route.Inet6Addr:
			return netip.AddrFrom16(a.IP)
		}
		return netip.Addr{}
	}
	hosts := make(map[netip.Addr]defaultRoute)
	for _, m := range msgs {
		rm, ok := m.(*route.RouteMessage)
		if !ok || rm.Flags&required != required || rm.Flags&exclude != 0 ||
			names[rm.Index] == "" || len(rm.Addrs) <= unix.RTAX_GATEWAY {
			continue
		}
		dst := ip(rm.Addrs[unix.RTAX_DST])
		if !dst.IsValid() {
			continue
		}
		via := defaultRoute{Index: rm.Index, Name: names[rm.Index]}
		if rm.Flags&unix.RTF_GATEWAY != 0 {
			via.Gateway = ip(rm.Addrs[unix.RTAX_GATEWAY])
			if !via.Gateway.IsValid() {
				continue
			}
		}
		hosts[dst] = via
	}
	return hosts
}
