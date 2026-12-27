package hysteria

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/lardan099/hyroute/internal/socks5"
)

// Three rounds of two full timeouts would exceed CheckProfile's 45 seconds,
// even without the direct checks and the pauses between retries.
func TestProbeSharedTimeout(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var dials atomic.Int32
		c := socks5.Client{Dial: func(ctx context.Context) (net.Conn, error) {
			dials.Add(1)
			<-ctx.Done()
			return nil, ctx.Err()
		}}
		s := &Supervisor{ProbeURLs: []string{"http://one.test", "http://two.test", "http://three.test"}}
		start := time.Now()
		err := s.probeTunnel(t.Context(), c)
		if !errors.Is(err, context.DeadlineExceeded) || dials.Load() != 3 || time.Since(start) != vlessProbeTimeout {
			t.Fatalf("dials=%d elapsed=%v err=%v", dials.Load(), time.Since(start), err)
		}
	})
}

func TestProbeCancelBeforeFallback(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var dials atomic.Int32
		c := socks5.Client{Dial: func(ctx context.Context) (net.Conn, error) {
			dials.Add(1)
			<-ctx.Done()
			return nil, ctx.Err()
		}}
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		time.AfterFunc(time.Second, cancel)
		if err := (&Supervisor{}).probeTunnel(ctx, c); !errors.Is(err, context.Canceled) || dials.Load() != 1 {
			t.Fatalf("dials=%d err=%v", dials.Load(), err)
		}
	})
}

// A quick fallback failure must not discard the primary's later result.
func TestProbeKeepsSlowPrimary(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var dials atomic.Int32
		var primaryDone atomic.Bool
		primaryErr := errors.New("primary")
		c := socks5.Client{Dial: func(ctx context.Context) (net.Conn, error) {
			if dials.Add(1) == 1 {
				defer primaryDone.Store(true)
				select {
				case <-time.After(vlessProbeTimeout * 3 / 4):
					return nil, primaryErr
				case <-ctx.Done():
					return nil, ctx.Err()
				}
			}
			if primaryDone.Load() {
				t.Error("no fallback while the first request was pending")
			}
			return nil, errors.New("fallback")
		}}
		s := &Supervisor{ProbeURLs: []string{"http://one.test", "http://two.test"}}
		if err := s.probeTunnel(t.Context(), c); !errors.Is(err, primaryErr) || dials.Load() != 2 {
			t.Fatalf("dials=%d err=%v", dials.Load(), err)
		}
	})
}

func TestProbeRequiresCompleteStatusLine(t *testing.T) {
	srv := &socks5.Server{}
	if err := srv.Listen("127.0.0.1:0"); err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	c := socks5.Client{Server: srv.Addr()}
	for _, tc := range []struct {
		line string
		ok   bool
	}{
		{"HTTP/", false},
		{"HTTP/1.1 204", false},
		{"HTTP/1.1 oops\r\n", false},
		{"HTTP/1.1 204 No Content\r\n", true},
		{"HTTP/1.0 503 Busy\r\n", true},
	} {
		web := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			conn, _, err := w.(http.Hijacker).Hijack()
			if err != nil {
				t.Error(err)
				return
			}
			defer conn.Close()
			_, _ = io.WriteString(conn, tc.line)
		}))
		err := probeHTTP(t.Context(), c, web.URL)
		web.Close()
		if (err == nil) != tc.ok || err != nil && !errors.Is(err, errNoHTTP) {
			t.Errorf("%q: %v", tc.line, err)
		}
	}
}
