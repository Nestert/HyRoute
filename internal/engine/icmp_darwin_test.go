//go:build darwin

package engine

import (
	"log/slog"
	"net"
	"net/netip"
	"testing"
)

func TestBuildICMP(t *testing.T) {
	echo := []byte{0, 0, 0x55, 0xaa, 0x12, 0x34, 0, 1, 'h', 'i'}
	b := buildICMPv4(netip.MustParseAddr("1.1.1.1"), tunAddr4, echo)
	if len(b) != 30 || fold16(sum16(b[:20], 0)) != 0xffff || string(b[20:]) != string(echo) {
		t.Fatalf("v4 % x", b)
	}
	echo6 := []byte{129, 0, 0, 0, 0x12, 0x34, 0, 1, 'h', 'i'}
	b = buildICMPv6(netip.MustParseAddr("2001:db8::1"), tunAddr6, echo6)
	// The checksum over the pseudo-header and the message folds to ones.
	var pseudo [40]byte
	copy(pseudo[0:], b[8:40])
	pseudo[35] = byte(len(echo6))
	pseudo[39] = protoICMPv6
	if fold16(sum16(b[40:], sum16(pseudo[:], 0))) != 0xffff {
		t.Fatalf("v6 checksum % x", b)
	}
	f := &icmpForwarder{}
	if f.handle([]byte{0x45}) || !f.handle(buildICMPv4(tunAddr4, netip.MustParseAddr("1.1.1.1"), []byte{3, 0, 0, 0, 0, 0, 0, 0})) {
		t.Fatal("handle: short is not ICMP; a non-echo ICMP is taken and dropped")
	}
}

// A terminal receive error retires just this socket, even if the physical
// interface has not changed. A late reader must not retire its replacement.
func TestICMPReaderExit(t *testing.T) {
	e := &Engine{log: slog.New(slog.DiscardHandler)}
	f := &icmpForwarder{e: e}
	for i := range f.socks {
		s := &icmpSock{idx: 1, fd: -1, v6: i == 1, closed: make(chan struct{})}
		f.socks[i] = s
		f.read(s) // EBADF
		if f.socks[i] != nil {
			t.Errorf("family %d kept a dead socket", i)
		}
		next := &icmpSock{idx: 2, fd: -1, v6: i == 1, closed: make(chan struct{})}
		f.socks[i] = next
		s.close()
		f.read(s)
		if f.socks[i] != next {
			t.Errorf("family %d lost its replacement", i)
		}
	}
	f.close()
}

// Use only the loopback interface. No packets are sent.
func TestICMPAfterClose(t *testing.T) {
	lo, err := net.InterfaceByName("lo0")
	if err != nil {
		t.Skip(err)
	}
	e := &Engine{log: slog.New(slog.DiscardHandler)}
	e.bound4.Store(int32(lo.Index))
	f := &icmpForwarder{e: e}
	defer f.close()
	open := func() *icmpSock {
		f.mu.Lock()
		defer f.mu.Unlock()
		return f.sockLocked(false)
	}
	if open() == nil {
		t.Skip("ICMP datagram socket unavailable")
	}
	f.close()
	if open() != nil {
		t.Error("reopened ICMP socket after teardown")
	}
}
