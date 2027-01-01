package app

import (
	"context"
	"encoding/json"
	"fmt"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/lardan099/hyroute/internal/socks5"
	"github.com/lardan099/hyroute/internal/subscription"
	"github.com/lardan099/hyroute/internal/vless"
)

const pathEntry = `{"tag":"entry","protocol":"vless","settings":{"vnext":[{"address":"entry.example","port":443,"users":[{"id":"test-path-entry"}]}]},
"streamSettings":{"network":"xhttp","security":"tls","tlsSettings":{"serverName":"entry.example","minVersion":"1.2","cipherSuites":"TLS_AES_128_GCM_SHA256"},
"sockopt":{"tcpFastOpen":false,"tcpNoDelay":true,"tcpKeepAliveInterval":15},
"xhttpSettings":{"path":"/path","extra":{"mode":"packet-up","xPaddingBytes":"20-90"}}}}`
const pathExit = `{"tag":"exit","protocol":"vless","settings":{"address":"exit.example","port":443,"id":"test-path-exit"},"streamSettings":{"security":"tls","sockopt":{"dialerProxy":"entry","tcpNoDelay":true}}}`
const pathDoc = `{"remarks":"Two hops","outbounds":[` + pathExit + `,` + pathEntry + `]}`

func TestSubscriptionXrayPath(t *testing.T) {
	c, _ := newCtl(t)
	body := pathDoc
	c.Fetch = func(context.Context, string) (FetchResult, error) {
		return FetchResult{Title: "Example", Body: []byte(body)}, nil
	}
	preview, err := c.PreviewSubscription(subURL)
	if err != nil || preview.Count != 1 || preview.IgnoredN != 0 || len(preview.Warnings) > 0 {
		t.Fatalf("preview %+v %v", preview, err)
	}
	sub, err := c.AddSubscription(SubInput{Token: preview.Token, Enabled: true, Interval: "manual"})
	if err != nil {
		t.Fatal(err)
	}
	ps := c.Profiles()
	if len(ps) != 1 || !ps[0].Chain || ps[0].Name != "Two hops" {
		t.Fatal(ps)
	}
	id := ps[0].ID
	body = strings.Replace(pathDoc, "test-path-entry", "test-path-new", 1)
	if _, err = c.UpdateSubscription(sub.ID); err != nil {
		t.Fatal(err)
	}
	saved, err := c.Store.LoadProfiles()
	if err != nil || saved.Find(id) == nil {
		t.Fatalf("lost subscription ID: %v", err)
	}
	p := *saved.Find(id)
	if p.Balance == nil || len(p.Balance.Chain) != 2 || p.Balance.Chain[1].Settings.ID != "test-path-new" || p.Balance.Chain[0].Settings.ID != "test-path-exit" {
		t.Fatal("lost credentials")
	}
	raw, err := os.ReadFile(filepath.Join(c.Store.Dir, "profiles.json"))
	if err != nil || strings.Contains(string(raw), "test-path-") {
		t.Fatal("plaintext chain credential")
	}
	cleared := p
	cleared.ClearSecrets()
	if cleared.HasSecrets() || !p.HasSecrets() {
		t.Fatal("secret-free backup mutated the original or leaked credentials")
	}
	if _, err := c.ExportURI(id); err == nil {
		t.Fatal("chain exported as a single link")
	}
	b := p.Balance
	if len(b.DialNodes()) != 1 || b.DialNodes()[0].Host != "entry.example" {
		t.Fatal("exit would be resolved directly")
	}
	run := vless.Run{SOCKSListen: "127.0.0.1:31000", SOCKSUsername: "local", SOCKSPassword: "pass"}
	cfg, err := vless.BalanceConfig(*b, []netip.Addr{netip.MustParseAddr("192.0.2.9")}, run)
	if err != nil {
		t.Fatal(err)
	}
	var result struct {
		Outbounds []struct {
			Tag      string
			Settings struct{ Address string }
			Stream   struct {
				Socket struct {
					DialerProxy          string
					TCPNoDelay           bool
					TCPFastOpen          *bool
					TCPKeepAliveInterval int
				} `json:"sockopt"`
				XHTTP struct {
					Mode  string
					Extra map[string]any
				} `json:"xhttpSettings"`
				TLS struct{ MinVersion, CipherSuites string } `json:"tlsSettings"`
			} `json:"streamSettings"`
		}
	}
	if json.Unmarshal(cfg, &result) != nil || len(result.Outbounds) != 2 {
		t.Fatal("bad runtime chain")
	}
	exit, entry := result.Outbounds[0], result.Outbounds[1]
	if exit.Settings.Address != "exit.example" || entry.Settings.Address != "192.0.2.9" || exit.Stream.Socket.DialerProxy != entry.Tag || !exit.Stream.Socket.TCPNoDelay || entry.Stream.Socket.DialerProxy != "" {
		t.Fatal("wrong dial path")
	}
	s := entry.Stream
	if !s.Socket.TCPNoDelay || s.Socket.TCPKeepAliveInterval != 15 || s.Socket.TCPFastOpen == nil || *s.Socket.TCPFastOpen || s.XHTTP.Mode != "packet-up" || s.XHTTP.Extra["xPaddingBytes"] != "20-90" || s.TLS.MinVersion != "1.2" || s.TLS.CipherSuites == "" {
		t.Fatal("lost stream settings")
	}
	run.Via = &socks5.Client{Server: "127.0.0.1:32000", Username: "u", Password: "p"}
	cfg, err = vless.BalanceConfig(*b, nil, run)
	if err != nil || json.Unmarshal(cfg, &result) != nil || len(result.Outbounds) != 3 || result.Outbounds[1].Stream.Socket.DialerProxy != result.Outbounds[2].Tag || result.Outbounds[1].Settings.Address != "entry.example" {
		t.Fatal("local upstream did not wrap the entry")
	}
}

func TestXrayMixedChainExits(t *testing.T) {
	for _, tc := range []struct{ proto, settings string }{
		{"shadowsocks", `{"servers":[{"address":"exit.example","port":1234,"method":"aes-256-gcm","password":"test-ss"}]}`},
		{"vmess", `{"vnext":[{"address":"exit.example","port":443,"users":[{"id":"test-vm","alterId":0,"security":"auto"}]}]}`},
		{"trojan", `{"servers":[{"address":"exit.example","port":443,"password":"test-tr"}]}`},
	} {
		t.Run(tc.proto, func(t *testing.T) {
			doc := fmt.Sprintf(`{"remarks":"Path","outbounds":[%s,{"tag":"exit","protocol":"%s","settings":%s,"streamSettings":{"security":"tls","sockopt":{"dialerProxy":"entry"}}}]}`, pathEntry, tc.proto, tc.settings)
			l, err := subscription.Parse([]byte(doc))
			if err != nil || len(l.Profiles) != 1 || len(l.Warnings) != 0 || l.Profiles[0].Balance == nil {
				t.Fatal(err, l.Warnings)
			}
			b := l.Profiles[0].Balance
			cfg, err := vless.BalanceConfig(*b, []netip.Addr{netip.MustParseAddr("192.0.2.1")}, vless.Run{SOCKSListen: "127.0.0.1:32000"})
			if err != nil || strings.Contains(string(cfg), `"vnext"`) || strings.Contains(string(cfg), `"servers"`) || !strings.Contains(string(cfg), `"protocol":"`+tc.proto+`"`) || !strings.Contains(string(cfg), `"dialerProxy":"hop-1"`) {
				t.Fatalf("not a flat, chained Xray outbound: %v", err)
			}
		})
	}
}

func TestSubscriptionRejectBrokenDialers(t *testing.T) {
	for _, doc := range []string{
		strings.Replace(pathDoc, `"dialerProxy":"entry"`, `"dialerProxy":"missing"`, 1),
		strings.Replace(pathDoc, `"tcpFastOpen":false`, `"dialerProxy":"exit"`, 1),
		strings.Replace(pathDoc, pathEntry, pathEntry+","+pathEntry, 1),
		strings.Replace(pathDoc, `"dialerProxy":"entry"`, `"dialerProxy":"exit"`, 1),
	} {
		if l, err := parseSubscription([]byte(doc)); err == nil || len(l.Profiles) != 0 {
			t.Fatal("broken path imported as direct")
		}
	}
}

func TestNamedXrayModesKeepOrderAndIDs(t *testing.T) {
	single := `{"remarks":"Mode A","outbounds":[` + pathEntry + `]}`
	other := strings.Replace(single, "Mode A", "Mode B", 1)
	parse := func(a, b string) Links {
		l, err := parseSubscription([]byte("[" + a + "," + pathDoc + "," + b + "]"))
		if err != nil || len(l.Profiles) != 3 || len(l.Warnings) != 0 {
			t.Fatal(err)
		}
		return l
	}
	first := parse(single, other)
	if first.Profiles[1].Name != "Two hops" || first.Profiles[0].VLESS.Mode != "packet-up" || first.Profiles[0].VLESS.Sockopt == "" {
		t.Fatal("profile order or settings changed")
	}
	old, _ := mergeSubscription(nil, "sub:test", first.Profiles, func(string) bool { return false }, newID)
	next, _ := mergeSubscription(old, "sub:test", parse(other, single).Profiles, func(string) bool { return false }, newID)
	if len(next) != 3 || next[0].ID != old[2].ID || next[1].ID != old[1].ID || next[2].ID != old[0].ID {
		t.Fatal("lost or swapped modes")
	}
}

func TestXraySharedEntryAndMigration(t *testing.T) {
	middle := strings.ReplaceAll(pathExit, "exit", "middle")
	exit := strings.Replace(pathExit, "entry", "middle", 1)
	other := strings.ReplaceAll(exit, "exit", "second")
	doc := `{"outbounds":[` + strings.Join([]string{middle, exit, pathEntry, other}, ",") + `]}`
	l, err := parseSubscription([]byte(doc))
	if err != nil || len(l.Profiles) != 2 || len(l.Warnings) != 0 {
		t.Fatal(err, l.Warnings)
	}
	for _, p := range l.Profiles {
		b := p.Balance
		if b == nil || len(b.Chain) != 3 || b.Chain[0].Host != p.Name+".example" || b.Chain[1].Host != "middle.example" || b.Chain[2].Host != "entry.example" {
			t.Fatal("broken shared dialer")
		}
	}
	single, err := parseSubscription([]byte(`{"remarks":"old","outbounds":[` + strings.Replace(pathExit, `"dialerProxy":"entry",`, "", 1) + `]}`))
	if err != nil || len(single.Profiles) != 1 {
		t.Fatal(err)
	}
	keep := func(string) bool { return true }
	old, _ := mergeSubscription(nil, "sub:test", single.Profiles, keep, newID)
	next, _ := mergeSubscription(old, "sub:test", l.Profiles, keep, newID)
	if len(next) != 2 || next[0].ID != old[0].ID || next[0].Balance == nil {
		t.Fatal("flattened exit lost its ID")
	}
}

func TestXrayFragmentAndDownload(t *testing.T) {
	entry := strings.Replace(pathEntry, `"tcpFastOpen":false`, `"dialerProxy":"frag","tcpFastOpen":false`, 1)
	entry = strings.Replace(entry, `"extra":{"mode":"packet-up"`, `"mode":"packet-up","extra":{"mode":"auto","downloadSettings":{"network":"xhttp","tlsSettings":{"allowInsecure":false,"minVersion":"1.2"},"sockopt":{"tcpFastOpen":false},"xhttpSettings":{"mode":"stream-up","extra":{"mode":"auto","xPaddingBytes":"1-4"}}}`, 1)
	doc := `{"outbounds":[` + entry + `,{"tag":"frag","protocol":"freedom","settings":{"fragment":{"packets":"tlshello","length":"30-60","interval":"1-2"}}}]}`
	l, err := parseSubscription([]byte(doc))
	if err != nil || len(l.Profiles) != 1 || len(l.Warnings) != 0 {
		t.Fatal(err, l.Warnings)
	}
	s := l.Profiles[0].VLESS
	if s.Mode != "packet-up" || s.TCPFragment.Length != "30-60" || strings.Contains(s.Extra, "auto") || !strings.Contains(s.Extra, `"mode":"stream-up"`) || !strings.Contains(s.Extra, `"tcpFastOpen":false`) || !strings.Contains(s.Extra, `"xPaddingBytes":"1-4"`) {
		t.Fatal("lost XHTTP or fragment settings")
	}
	clean, dropped, err := vless.CleanExtra(`{"downloadSettings":{"tlsSettings":{"allowInsecure":true},"sockopt":{"interface":"unsafe","mark":3},"xhttpSettings":{"extra":{"downloadSettings":{"address":"unsafe"}}}}}`)
	if err != nil || len(dropped) < 3 || strings.Contains(clean, "unsafe") || strings.Contains(clean, "allowInsecure") || strings.Contains(clean, "mark") {
		t.Fatal("unsafe download settings accepted")
	}
}
