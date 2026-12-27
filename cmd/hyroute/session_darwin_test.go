//go:build darwin && cgo

package main

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/lardan099/hyroute/internal/uirpc"
)

func sessionPipe(t *testing.T, tag any) (net.Conn, *uirpc.Peer) {
	t.Helper()
	c, s := net.Pipe()
	t.Cleanup(func() { c.Close(); s.Close() })
	peer := uirpc.New(s, s)
	peer.OnCall = func(method string, _ []json.RawMessage) (any, error) {
		if method != "ServiceVersion" {
			return nil, errors.New("unexpected request")
		}
		if err, ok := tag.(error); ok {
			return nil, err
		}
		return tag, nil
	}
	go peer.Run()
	return c, peer
}

func TestWindowSessionVersion(t *testing.T) {
	oldVersion, oldBuild := version, build
	version, build = "v1.3.50", "new"
	t.Cleanup(func() { version, build = oldVersion, oldBuild })
	const current, stale, newer = "v1.3.50 new", "v1.3.49 old", "v1.3.51 future"
	for _, tc := range []struct {
		name           string
		first, second  any
		installs       int
		update, accept bool
	}{
		{"current", current, nil, 0, false, true},
		{"missing", nil, current, 1, false, true},
		{"upgrade", stale, current, 1, false, true},
		{"other build", "v1.3.50 old", current, 1, false, true},
		{"still old", stale, stale, 1, false, false},
		{"stale first install", nil, stale, 1, false, false},
		{"cancelled", stale, nil, 1, false, false},
		{"newer", newer, nil, 0, true, false},
		{"newer after install", nil, newer, 1, true, false},
		{"broken reply", map[string]bool{"old": true}, nil, 0, false, false},
		{"empty reply", "", nil, 0, false, false},
		{"no build", "v1.3.49", nil, 0, false, false},
		{"failed call", errors.New("service offline"), nil, 0, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var c net.Conn
			var peers []*uirpc.Peer
			open := func(tag any) net.Conn { c, p := sessionPipe(t, tag); peers = append(peers, p); return c }
			if tc.first != nil {
				c = open(tc.first)
			}
			installs, updates := 0, 0
			install := func() (net.Conn, error) {
				installs++
				if installs > 1 {
					t.Fatal("asked to install twice")
				}
				if tc.second == nil {
					return nil, errors.New("cancelled")
				}
				return open(tc.second), nil
			}
			update := func(app, svc string) error {
				updates++
				if app != "app" || svc != "v1.3.51" {
					t.Fatalf("unexpected update %q %q", app, svc)
				}
				return errors.New("update requested")
			}
			b, err := windowSession("app", c, install, update)
			if (b != nil) != tc.accept || (err == nil) != tc.accept || installs != tc.installs || (updates == 1) != tc.update {
				t.Fatalf("connected=%t installs=%d updates=%d err=%v", b != nil, installs, updates, err)
			}
			for i, peer := range peers {
				if i == len(peers)-1 && b != nil {
					break
				}
				select {
				case <-peer.Done():
				case <-time.After(time.Second):
					t.Fatal("inactive connection left open")
				}
			}
		})
	}
}

func TestWindowSessionHandlers(t *testing.T) {
	c, p := sessionPipe(t, version+" "+build)
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		for range 12 {
			if err := p.Notify("status"); err != nil {
				done <- err
				return
			}
			_, err := p.Call(ctx, "show")
			if err == nil || !strings.Contains(err.Error(), "окно ещё открывается") {
				done <- errors.New("window handler missing")
				return
			}
		}
		done <- nil
	}()
	b, err := windowSession("", c, nil, nil)
	if err != nil || b == nil {
		t.Fatalf("window startup: %v", err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	// An update after acceptance must reach the new bridge. The following
	// call is dispatched only after the event is processed.
	if err := p.Notify("service.updated", "unregistered"); err != nil {
		t.Fatal(err)
	}
	if _, err := p.Call(ctx, "show"); !b.closing.Load() || ctx.Err() != nil {
		t.Fatalf("update event not delivered: %v", err)
	}
}

func TestWindowSessionBeforeVersion(t *testing.T) {
	for _, denied := range []bool{false, true} {
		c, s := net.Pipe()
		t.Cleanup(func() { c.Close(); s.Close() })
		p := uirpc.New(s, s)
		p.OnCall = func(string, []json.RawMessage) (any, error) {
			if denied {
				p.Notify("refused", "отказано")
				p.Notify("refused", "второе сообщение")
				return nil, errors.New("no handler")
			}
			p.Notify("service.updated", "unregistered")
			return version + " " + build, nil
		}
		go p.Run()
		b, err := windowSession("", c, nil, nil)
		if denied {
			if err == nil || err.Error() != "отказано" || b != nil {
				t.Fatalf("first refusal lost: %v", err)
			}
		} else if err != nil || b == nil || b.closing.Load() {
			t.Fatalf("received an update before version check: %v", err)
		}
	}
}
