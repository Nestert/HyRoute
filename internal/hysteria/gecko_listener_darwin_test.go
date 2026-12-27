package hysteria

import (
	"errors"
	"net"
	"syscall"
	"testing"
)

// Reserving the IPv6 side is deterministic. Waiting for an ephemeral
// bind to collide with the pool would make this check probabilistic.
func TestGeckoListenerReservesBothFamilies(t *testing.T) {
	c := geckoListener(t)
	a := c.LocalAddr().(*net.UDPAddr)
	if !a.IP.IsLoopback() || a.IP.To4() == nil {
		t.Fatal("expected IPv4 loopback")
	}
	other, err := net.ListenUDP("udp6", &net.UDPAddr{IP: net.IPv6loopback, Port: a.Port})
	if err == nil {
		other.Close()
		t.Fatal("IPv6 loopback port left available for a dual-stack socket")
	}
	if !errors.Is(err, syscall.EADDRINUSE) {
		t.Fatal(err)
	}
}
