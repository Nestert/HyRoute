package vless

import (
	"encoding/json"
	"errors"
	"net/netip"
	"strconv"
	"strings"
)

// The first outbound is the exit selected by Xray. Each dialerProxy uses
// the following outbound. Only the last one opens a socket on this machine.
const MaxChainNodes = 8

func (b Balance) AllNodes() []Node {
	if len(b.Chain) > 0 {
		return b.Chain
	}
	return b.Nodes
}

func (b Balance) DialNodes() []Node {
	if n := len(b.Chain); n > 0 {
		return b.Chain[n-1:]
	}
	return b.Nodes
}

func (b Balance) validatePath() error {
	if len(b.Chain) < 2 || len(b.Chain) > MaxChainNodes || len(b.Nodes) != 0 || b.BlockBitTorrent || b.BlockFallback || b.MaxRTT != 0 || b.Expected != 0 || b.Tolerance != 0 {
		return errors.New("недопустимая цепочка Xray")
	}
	for i, n := range b.Chain {
		if n.Host == "" || strings.ContainsAny(n.Host, " \r\n\t\x00/\\") || n.Port < 1 || n.Port > 65535 || n.Fragment != (TCPFragment{}) {
			return errors.New("некорректный узел цепочки Xray")
		}
		s := n.Settings
		if i < len(b.Chain)-1 {
			if err := s.ValidateChain(); err != nil {
				return err
			}
		}
		if n.Protocol == "" || n.Protocol == "vless" {
			if n.Method != "" {
				return errors.New("неверный метод VLESS")
			}
			if err := s.ValidateFor(n.Host); err != nil {
				return err
			}
			continue
		}
		if i != 0 || s.ID == "" || len(s.ID) > 4096 || s.Flow != "" || s.Encryption != "" {
			return errors.New("для входа в цепочку Xray нужен VLESS")
		}
		switch n.Protocol {
		case "shadowsocks":
			switch n.Method {
			case "aes-128-gcm", "aes-256-gcm", "chacha20-ietf-poly1305", "chacha20-poly1305":
			default:
				return errors.New("неподдерживаемый метод Shadowsocks в цепочке")
			}
		case "trojan":
			if n.Method != "" || s.Security != "tls" && s.Security != "reality" {
				return errors.New("для Trojan в цепочке требуется TLS или REALITY")
			}
		case "vmess":
			switch n.Method {
			case "auto", "aes-128-gcm", "chacha20-poly1305":
			default:
				return errors.New("неподдерживаемый метод VMess в цепочке")
			}
			if err := ValidID(s.ID); err != nil {
				return err
			}
		default:
			return errors.New("неподдерживаемый протокол цепочки Xray")
		}
		// Passwords are not VLESS UUIDs. Check only the shared stream settings.
		s.ID = "stream"
		if err := s.Validate(); err != nil {
			return err
		}
	}
	return nil
}

func (b Balance) pathConfig(ips []netip.Addr, r Run) ([]byte, error) {
	if r.Via == nil && (len(ips) != 1 || !ips[0].IsValid()) || r.Via != nil && len(ips) != 0 {
		return nil, errors.New("для цепочки Xray нужен только адрес входного сервера")
	}
	cfg, err := clientConfig(r, false)
	if err != nil {
		return nil, err
	}
	tag := func(i int) string { return "hop-" + strconv.Itoa(i) }
	var outs []any
	for i, n := range b.Chain {
		last := i == len(b.Chain)-1
		var out map[string]any
		if n.Protocol == "" || n.Protocol == "vless" {
			run := Run{Host: n.Host, Port: n.Port}
			if last {
				run.Via = r.Via
				if r.Via == nil {
					run.Dial = ips[0]
				}
			}
			out, err = outbound(n.Settings, run, tag(i))
			if err != nil {
				return nil, err
			}
		} else {
			out, err = n.exitOutbound(tag(i))
			if err != nil {
				return nil, err
			}
		}
		if !last {
			out["streamSettings"].(map[string]any)["sockopt"] = socketSettings(n.Settings, tag(i+1))
		}
		outs = append(outs, out)
	}
	if r.Via != nil {
		via, err := viaOutbound(*r.Via)
		if err != nil {
			return nil, err
		}
		outs = append(outs, via)
	}
	cfg["outbounds"] = outs
	// Only the exit sees the datagram destination. Preserve every dialerProxy.
	if r.HysteriaPort != 0 && b.Chain[0].Settings.Flow == FlowVision {
		enableHysteria443(cfg, r, outs[0].(map[string]any))
	}
	return json.Marshal(cfg)
}

func (n Node) exitOutbound(tag string) (map[string]any, error) {
	server := map[string]any{"address": n.Host, "port": n.Port}

	switch n.Protocol {
	case "shadowsocks":
		server["method"], server["password"] = n.Method, n.Settings.ID
	case "trojan":
		server["password"] = n.Settings.ID
	case "vmess":
		server["id"], server["security"] = n.Settings.ID, n.Method
	default:
		return nil, errors.New("неизвестный выход цепочки Xray")
	}
	host := n.Host
	if _, err := netip.ParseAddr(host); err == nil {
		host = ""
	}
	return map[string]any{"protocol": n.Protocol, "tag": tag, "settings": server, "streamSettings": stream(n.Settings, host)}, nil
}
