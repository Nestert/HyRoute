package vless

import (
	"encoding/json"
	"net/netip"
	"testing"
)

func TestVisionChainRouting(t *testing.T) {
	entry := Node{Host: "entry.test", Port: 443, Settings: Settings{ID: testID, Flow: FlowVision, Security: "tls"}}
	other := entry
	other.Settings.Flow = ""
	run := Run{Host: entry.Host, Port: entry.Port, SOCKSListen: "127.0.0.1:20001", HysteriaPort: 20002, SOCKSUsername: "user", SOCKSPassword: "pass"}
	dial := netip.MustParseAddr("192.0.2.1")
	for _, tc := range []struct {
		name string
		b    *Balance
		ips  []netip.Addr
	}{
		{"single", nil, nil},
		{"path", &Balance{Chain: []Node{entry, other}}, []netip.Addr{dial}},
		{"vision", &Balance{Nodes: []Node{entry, entry}}, []netip.Addr{dial, dial}},
		{"mixed", &Balance{Nodes: []Node{entry, other}, BlockBitTorrent: true}, []netip.Addr{dial, dial}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var raw []byte
			var err error
			if tc.b == nil {
				raw, err = Config(entry.Settings, run)
			} else {
				raw, err = BalanceConfig(*tc.b, tc.ips, run)
			}
			if err != nil {
				t.Fatal(err)
			}
			var cfg struct {
				Inbounds []struct {
					Tag, Listen string
					Port        int
				}
				Outbounds []struct {
					Tag, Protocol  string
					Settings       struct{ Flow string }
					StreamSettings struct{ Sockopt struct{ DialerProxy string } }
				}
				Routing struct {
					Rules []struct {
						InboundTag                              []string
						OutboundTag, BalancerTag, Network, Port string
					}
					Balancers []struct {
						Selector    []string
						FallbackTag string
					}
				}
			}
			if err := json.Unmarshal(raw, &cfg); err != nil {
				t.Fatal(err)
			}
			if len(cfg.Inbounds) != 2 || cfg.Inbounds[0].Port != 20001 || cfg.Inbounds[1].Port != 20002 || cfg.Inbounds[1].Listen != "127.0.0.1" {
				t.Fatal("missing chain listener")
			}
			rules := cfg.Routing.Rules
			out := cfg.Outbounds
			if tc.name == "mixed" {
				if rules[0].OutboundTag != "block" {
					t.Fatal("lost BitTorrent block")
				}
				rules = rules[1:]
			}
			r := rules[0]
			if r.Network != "udp" || r.Port != "443" || len(r.InboundTag) != 1 {
				t.Fatal("exception not limited to UDP/443")
			}
			switch tc.name {
			case "single", "path":
				last := out[len(out)-1]
				if out[0].Settings.Flow != FlowVision || last.Settings.Flow != FlowVisionUDP443 || r.InboundTag[0] != "hysteria-in" || r.OutboundTag != last.Tag {
					t.Fatal("wrong Vision flow")
				}
				if tc.name == "path" && last.StreamSettings.Sockopt.DialerProxy != "hop-1" {
					t.Fatal("lost hop")
				}
			case "mixed", "vision":
				if r.InboundTag[0] != "socks-in" || rules[1].BalancerTag != "balance" || out[0].Settings.Flow != FlowVisionUDP443 {
					t.Fatal("invalid balance routing")
				}
				if tc.name == "mixed" {
					b := cfg.Routing.Balancers[1]
					if r.BalancerTag != "ordinary-udp" || b.Selector[0] != ordinaryUDPPrefix || b.FallbackTag != "reject-udp443" || out[1].Tag != ordinaryUDPPrefix+"1" {
						t.Fatal("mixed pool leaked Vision exception")
					}
				} else if r.OutboundTag != "reject-udp443" || out[len(out)-1].Protocol != "blackhole" {
					t.Fatal("ordinary UDP/443 must remain blocked")
				}
			}
		})
	}
}
