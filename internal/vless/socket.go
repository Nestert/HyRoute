package vless

import (
	"encoding/json"
	"errors"
	"strings"
)

// SocketOptions never carries a local interface, mark, custom socket option
// or provider-supplied outbound tag. Xray tags are assigned at startup.
type SocketOptions struct {
	NoDelay           *bool `json:"tcpNoDelay,omitempty"`
	FastOpen          *bool `json:"tcpFastOpen,omitempty"`
	KeepAliveInterval *int  `json:"tcpKeepAliveInterval,omitempty"`
	KeepAliveIdle     *int  `json:"tcpKeepAliveIdle,omitempty"`
	UserTimeout       *int  `json:"tcpUserTimeout,omitempty"`
}

func ParseSocketOptions(raw string) (SocketOptions, error) {
	var opt SocketOptions
	if raw == "" {
		return opt, nil
	}
	dec := json.NewDecoder(strings.NewReader(raw))
	dec.DisallowUnknownFields()
	if !json.Valid([]byte(raw)) || dec.Decode(&opt) != nil {
		return opt, errors.New("недопустимые параметры TCP в sockopt")
	}
	for _, v := range []*int{opt.KeepAliveIdle, opt.KeepAliveInterval, opt.UserTimeout} {
		if v != nil && (*v < -1 || *v > 2147483647) {
			return opt, errors.New("недопустимый интервал TCP в sockopt")
		}
	}
	return opt, nil
}

// socketSettings is called only after validation. Decode once more through
// the typed allowlist so old profiles cannot supply arbitrary socket fields.
func socketSettings(s Settings, via string) map[string]any {
	m := map[string]any{}
	if s.Sockopt != "" {
		if opt, err := ParseSocketOptions(s.Sockopt); err == nil {
			b, _ := json.Marshal(opt)
			json.Unmarshal(b, &m)
		}
	}
	if via != "" {
		m["dialerProxy"] = via
	}
	return m
}
