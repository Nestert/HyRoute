package vless

import "maps"

// Vision normally rejects UDP/443. A Hysteria exit needs that port for
// its own QUIC handshake, even if applications should still use TCP.
// The extra listener shares the per-run credentials and never leaves loopback.
func bindHysteria(cfg map[string]any, r Run) {
	ins := cfg["inbounds"].([]any)
	in := maps.Clone(ins[0].(map[string]any))
	in["tag"], in["port"] = "hysteria-in", r.HysteriaPort
	cfg["inbounds"] = append(ins, in)
}

func enableHysteria443(cfg map[string]any, r Run, out map[string]any) {
	bindHysteria(cfg, r)
	// Keep the default outbound unchanged. Reuse its transport and, for
	// imported Xray paths, the same chain of dialerProxy dependencies.
	clone := maps.Clone(out)
	settings := maps.Clone(out["settings"].(map[string]any))
	settings["flow"] = FlowVisionUDP443
	clone["settings"], clone["tag"] = settings, "hysteria-out"
	cfg["outbounds"] = append(cfg["outbounds"].([]any), clone)
	cfg["routing"] = map[string]any{"rules": []any{map[string]any{
		"type": "field", "network": "udp", "port": "443", "inboundTag": []string{"hysteria-in"}, "outboundTag": "hysteria-out",
	}}}
}

const ordinaryUDPPrefix = "balanced-udp-"

// Sharing the leastLoad pool avoids a second observatory and duplicate
// health probes. Ordinary UDP/443 must never select an upgraded Vision node.
func ordinary443Rule(cfg map[string]any, mixed bool) map[string]any {
	rule := map[string]any{"type": "field", "network": "udp", "port": "443", "inboundTag": []string{"socks-in"}}
	cfg["outbounds"] = append(cfg["outbounds"].([]any), map[string]any{"tag": "reject-udp443", "protocol": "blackhole"})
	if !mixed {
		rule["outboundTag"] = "reject-udp443"
		return rule
	}
	routing := cfg["routing"].(map[string]any)
	balancers := routing["balancers"].([]any)
	ordinary := maps.Clone(balancers[0].(map[string]any))
	ordinary["fallbackTag"] = "reject-udp443"
	ordinary["tag"], ordinary["selector"] = "ordinary-udp", []string{ordinaryUDPPrefix}
	routing["balancers"] = append(balancers, ordinary)
	rule["balancerTag"] = "ordinary-udp"
	return rule
}
