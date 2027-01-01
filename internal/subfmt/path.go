package subfmt

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"

	"github.com/lardan099/hyroute/internal/vless"
)

// XrayPath is one selectable exit and its dependencies. LinkIndex preserves
// the provider's order when ordinary servers and paths are interleaved.
type XrayPath struct {
	Name      string
	LinkIndex int
	Chain     []vless.Node
}

type pathHead struct {
	Tag, Protocol string
	Stream        struct {
		Socket struct {
			Dialer json.RawMessage `json:"dialerProxy"`
		} `json:"sockopt"`
	} `json:"streamSettings"`
	Settings struct{ Fragment, Redirect json.RawMessage }
}

func (r *Result) xrayPaths(name string, obs []json.RawMessage, budget *int) bool {
	heads := make([]pathHead, len(obs))
	byTag := make(map[string]int)
	used := make(map[string]bool)
	refs := make([]string, len(obs))
	fail := func(msg string) bool { r.fail(name, errors.New(msg)); return true }
	for i, raw := range obs {
		h := &heads[i]
		if json.Unmarshal(raw, h) != nil {
			continue
		}
		h.Protocol = strings.ToLower(h.Protocol)
		if h.Tag != "" {
			if _, exists := byTag[h.Tag]; exists {
				byTag[h.Tag] = -1
			} else {
				byTag[h.Tag] = i
			}
		}
		if ref := h.Stream.Socket.Dialer; len(ref) > 0 {
			if json.Unmarshal(ref, &refs[i]) != nil {
				return fail("неверный dialerProxy в цепочке Xray")
			}
			if refs[i] != "" {
				used[refs[i]] = true
			}
		}
	}
	if len(used) == 0 {
		return false
	}
	for tag := range used {
		if j, ok := byTag[tag]; !ok || j < 0 {
			return fail("входной сервер dialerProxy отсутствует или его тег неоднозначен")
		}
	}
	// Validate every component, including cycles with no root. Do not
	// accidentally expose a helper as a directly selectable profile.
	var roots []int
	for i, h := range heads {
		if !used[h.Tag] && !service(h.Protocol) {
			roots = append(roots, i)
		}
		for j, depth := i, 1; refs[j] != ""; depth++ {
			j = byTag[refs[j]]
			if j == i {
				return fail("цикл dialerProxy в цепочке Xray")
			}
			if depth >= vless.MaxChainNodes {
				return fail("слишком длинная цепочка Xray или цикл dialerProxy")
			}
		}
	}
	if len(roots) == 0 {
		return fail("нет выходного сервера цепочки Xray")
	}
	for _, i := range roots {
		if refs[i] == "" {
			continue
		}
		for j := i; ; j = byTag[refs[j]] {
			*budget -= len(obs[j])
			if *budget < 0 {
				return fail("слишком большой суммарный размер цепочек Xray")
			}
			if refs[j] == "" {
				break
			}
		}
	}
	for _, i := range roots {
		label := firstNonEmpty(name, heads[i].Tag)
		if len(roots) > 1 {
			label = firstNonEmpty(heads[i].Tag, name)
		}
		if refs[i] == "" {
			r.xray(heads[i].Protocol, label, obs[i])
			continue
		}
		var chain []vless.Node
		valid := true
		for j := i; ; j = byTag[refs[j]] {
			h := heads[j]
			if h.Protocol == "freedom" && len(chain) > 0 && refs[j] == "" {
				// Older panels use a freedom outbound solely for TCP fragmentation.
				if len(h.Settings.Fragment) == 0 || len(h.Settings.Redirect) > 0 {
					r.fail(label, errors.New("в цепочке поддерживается только freedom с fragment без перенаправления"))
					valid = false
					break
				}
				f, err := legacyFragment(h.Settings.Fragment)
				n := &chain[len(chain)-1]
				if err != nil || n.Settings.TCPFragment != (vless.TCPFragment{}) {
					r.warn(label, "sockopt: неверные или конфликтующие параметры fragment")
				} else {
					n.Settings.TCPFragment = f
				}
				break
			}
			if !slices.Contains([]string{"vless", "vmess", "shadowsocks", "trojan"}, h.Protocol) {
				r.fail(label, errors.New("неподдерживаемый протокол в цепочке Xray"))
				valid = false
				break
			}
			var node vless.Node
			r.xrayOutbound(h.Protocol, label, obs[j], &node)
			if node.Protocol == "" {
				valid = false
				break
			}
			chain = append(chain, node)
			if refs[j] == "" {
				break
			}
		}
		if !valid {
			continue
		}
		if len(chain) == 1 && chain[0].Protocol == "vless" {
			n := chain[0]
			r.vlessLink(label, n.Host, n.Port, n.Settings)
			continue
		}
		b := vless.Balance{Chain: chain}
		if err := b.Validate(); err != nil {
			r.fail(label, err)
			continue
		}
		r.Paths = append(r.Paths, XrayPath{Name: orUnnamed(label), LinkIndex: len(r.Links), Chain: chain})
	}
	return true
}

func legacyFragment(raw json.RawMessage) (vless.TCPFragment, error) {
	var f vless.TCPFragment
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	dec.DisallowUnknownFields()
	if dec.Decode(&f) != nil || f == (vless.TCPFragment{}) {
		return f, errors.New("неверный fragment")
	}
	return f, f.Validate()
}
