package engine

import (
	"errors"
	"log/slog"
	"slices"
	"testing"
)

func TestScopedRouteRetry(t *testing.T) {
	e := &Engine{log: slog.New(slog.DiscardHandler)}
	e.def4, e.def6 = defaultRoute{Index: 1, Name: "a"}, defaultRoute{Index: 2, Name: "b"}
	fail := true
	var calls []string
	command := func(name string, args ...string) error {
		calls = append(calls, args[2]+" "+args[5])
		if args[5] == "b" {
			return errors.New("File exists")
		}
		if fail {
			return errors.New("temporarily unavailable")
		}
		return nil
	}
	check := func(changed bool, want ...string) {
		t.Helper()
		calls = nil
		e.syncScopedLocked(changed, command)
		if !slices.Equal(calls, want) {
			t.Errorf("calls %v, want %v", calls, want)
		}
	}
	check(true, "add a", "add b")
	check(false, "add a")
	fail = false
	check(false, "add a")
	check(false)
	e.def4, e.def6 = defaultRoute{}, defaultRoute{}
	check(true, "delete a") // the system owns b
	check(false)
}

func TestIPv6PairRetry(t *testing.T) {
	e := &Engine{dev: &tunDevice{v6: true}, log: slog.New(slog.DiscardHandler)}
	fail := true
	both := true
	var calls []string
	command := func(name string, args ...string) error {
		calls = append(calls, args[2]+" "+args[4])
		if both || args[4] == "8000::/1" && fail {
			return errors.New("temporarily unavailable")
		}
		return nil
	}
	check := func(ready bool, want ...string) {
		t.Helper()
		calls = nil
		e.addRoutes6Locked(command)
		if !slices.Equal(calls, want) || e.routes6 != ready {
			t.Errorf("calls %v ready=%t, want %v ready=%t", calls, e.routes6, want, ready)
		}
	}
	check(false)
	e.def6.Index = 1
	check(false, "add ::/1", "add 8000::/1")
	both = false
	check(false, "add ::/1", "add 8000::/1")
	check(false, "add 8000::/1")
	e.def6.Index = 0
	check(false)
	fail = false
	e.def6.Index = 2
	check(true, "add 8000::/1")
	check(true)
}
