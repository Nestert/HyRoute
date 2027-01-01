package app

import (
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"

	"golang.org/x/net/http2"
)

// A panel whose cleartext port speaks only HTTP/2 answers the connection
// with its server preface at once: an HTTP/1.x request reads it as a
// malformed response, and the request is retried over h2c.
func TestSubscriptionH2CPanel(t *testing.T) {
	const body = "hy2://test@example.com:443#Test\n"
	handler := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Write([]byte(body))
	})
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	server := new(http2.Server)
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			// ServeConn writes its HTTP/2 server preface (a SETTINGS
			// frame) at once, before reading the client: an HTTP/1.x
			// request on the same port reads it as a malformed
			// response, exactly as an h2c panel answers.
			go server.ServeConn(conn, &http2.ServeConnOpts{Handler: handler})
		}
	}()

	c, _ := newCtl(t)
	request, err := http.NewRequest(http.MethodGet, "http://"+ln.Addr().String()+"/sub", nil)
	if err != nil {
		t.Fatal(err)
	}
	res, _, err := c.requestSubscription(request, false)
	if err != nil {
		t.Fatalf("requestSubscription: %v", err)
	}
	if string(res.Body) != body {
		t.Fatalf("body = %q", res.Body)
	}
}

func TestH2CMismatch(t *testing.T) {
	if !h2cMismatch(errors.New(`net/http: HTTP/1.x transport connection broken: malformed HTTP response "\x00\x00\x12\x04"`)) {
		t.Fatal("an HTTP/2 preface answer is not recognized")
	}
	if !h2cMismatch(errors.New(`Get "http://example.test": readLoopPeekFailLocked: %!w(<nil>)`)) {
		t.Fatal("an unsolicited server preface is not recognized")
	}
	if h2cMismatch(errors.New("readLoopPeekFailLocked: i/o timeout")) {
		t.Fatal("a read timeout is not a server preface")
	}
	if h2cMismatch(errors.New("connection refused")) {
		t.Fatal("an ordinary error must not match")
	}
}

func TestH2CSubscriptionRedirectUsesTLS(t *testing.T) {
	target := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.TLS == nil {
			t.Error("redirected request has no TLS session")
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer target.Close()

	original := directTransport
	directTransport = original.Clone()
	directTransport.TLSClientConfig = target.Client().Transport.(*http.Transport).TLSClientConfig.Clone()
	defer func() {
		directTransport.CloseIdleConnections()
		directTransport = original
	}()

	panel := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.ProtoMajor != 2 || r.TLS != nil {
			t.Errorf("expected h2c, got %s, TLS=%v", r.Proto, r.TLS != nil)
		}
		http.Redirect(w, r, target.URL, http.StatusFound)
	}))
	panel.Config.Protocols = new(http.Protocols)
	panel.Config.Protocols.SetUnencryptedHTTP2(true)
	panel.Start()
	defer panel.Close()

	resp, err := h2cClient().Get(panel.URL)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK || resp.TLS == nil {
		t.Fatalf("redirect: %s, TLS=%v", resp.Status, resp.TLS != nil)
	}
}
