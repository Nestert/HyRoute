package app

import (
	"errors"
	"reflect"
	"testing"

	"github.com/lardan099/hyroute/internal/rules"
	"github.com/lardan099/hyroute/internal/store"
)

func TestChromeHelperAfterDomainMigration(t *testing.T) {
	c := browserCtl(t)
	p := c.Prefs()
	p.BrowserRulesMigrated = true
	if err := c.SavePrefs(p); err != nil {
		t.Fatal(err)
	}
	legacy := rules.Rule{ID: "legacy", Name: BrowserRulePrefix + "example.com [google chrome]",
		Apps:    []rules.AppMatch{{Pattern: "google chrome"}, {Pattern: "google chrome Helper"}},
		Domains: []string{".example.com"}, Action: rules.Block}
	manual := legacy
	manual.ID, manual.Name = "manual", "Chrome"
	edited := legacy
	edited.ID, edited.Apps = "edited", []rules.AppMatch{{Pattern: "google chrome"}, {Pattern: "other"}}
	global := rules.Rule{ID: "global", Domains: []string{"new.example"}, Action: rules.Direct}
	cfg := rules.Config{DefaultAction: rules.Direct, Rules: []rules.Rule{manual, edited, global, legacy}}
	if _, err := c.SaveRulesIn(EditGuard{}, cfg); err != nil {
		t.Fatal(err)
	}
	other, err := c.CreateRuleset(RulesetInput{Name: "Резерв", Config: &cfg}, SourceUser)
	if err != nil {
		t.Fatal(err)
	}
	before := c.Settings().Rules
	failure := errors.New("write failed")
	c.Store.TestRulesetsWrite = func(bool) error { return failure }
	if _, err := c.MigrateBrowserRules(); !errors.Is(err, failure) || c.Prefs().ChromeHelperMigrated {
		t.Fatalf("premature completion: %v", err)
	}
	c.Store.TestRulesetsWrite = nil
	if n, err := c.MigrateBrowserRules(); n != 2 || err != nil {
		t.Fatalf("retry: %d %v", n, err)
	}
	if b, err := c.Store.ReadRaw(store.ChromeHelperBackup); err != nil || !b.Exists {
		t.Fatalf("no backup: %v", err)
	}
	restarted, _ := newCtlAt(t, c.Store)
	saved, err := c.Store.LoadRulesets()
	if err != nil {
		t.Fatal(err)
	}
	for _, profile := range []rules.Config{restarted.Settings().Config, saved.Find(other.View.ID).Config} {
		if len(profile.Rules) != 4 || !reflect.DeepEqual(profile.Rules[:3], before[:3]) ||
			profile.Rules[3].ID != legacy.ID || browserWinner(profile, "", browserProc("Google Chrome Helper (Aperitif)"), "www.example.com") != 3 {
			t.Fatalf("unexpected migration: %+v", profile.Rules)
		}
	}
	if n, err := restarted.MigrateBrowserRules(); err != nil || n != 0 || !restarted.Prefs().ChromeHelperMigrated {
		t.Fatalf("restart: %d %v", n, err)
	}
}

// The window starts the native host as Google Chrome, but the sockets can
// belong to either of the network helper executables.
func TestBrowserChromeNetworkHelper(t *testing.T) {
	c := browserCtl(t)
	edit := BrowserEdit{App: "Google Chrome", Page: "www.example.com", Sites: []string{".example.com"}}
	for _, to := range []string{"block", "direct", "vpn"} {
		edit.To = to
		res, err := c.BrowserAdd(edit)
		if err != nil || len(res.Lost) != 0 {
			t.Fatalf("%s: %+v %v", to, res, err)
		}
		cfg := c.Settings().Config
		for _, name := range []string{"Google Chrome", "Google Chrome Helper", "Google Chrome Helper (Aperitif)"} {
			route := c.browserRoute(cfg, "", browserProc(name), edit.Page)
			if route.Index < 0 || route.To != to {
				t.Errorf("%s: %s, got %+v", to, name, route)
			}
		}
		for _, name := range []string{"Google Chrome Helper Fake", "Other Helper (Aperitif)", "Google Chrome Helper (Aperitif Renderer)"} {
			if browserWinner(cfg, "", browserProc(name), edit.Page) >= 0 {
				t.Errorf("matched %s", name)
			}
		}
	}
}

func TestBrowserChromeRepeatLegacyScope(t *testing.T) {
	c := browserCtl(t)
	edit := BrowserEdit{App: "google chrome", Page: "www.example.com", Sites: []string{".example.com"}, To: "block"}
	original, err := c.BrowserAdd(edit)
	if err != nil {
		t.Fatal(err)
	}
	cfg := c.Settings().Config
	old := &cfg.Rules[0]
	id := old.ID
	old.Apps = []rules.AppMatch{{Pattern: "google chrome"}, {Pattern: "google chrome Helper"}}
	// A manually edited scope is not the old extension rule.
	manual := *old
	manual.ID, manual.Apps, manual.Domains = newID(), []rules.AppMatch{{Pattern: "google chrome"}, {Pattern: "other helper"}}, []string{".elsewhere.example"}
	cfg.Rules = append(cfg.Rules, manual)
	if _, err := c.SaveRulesIn(EditGuard{}, cfg); err != nil {
		t.Fatal(err)
	}
	rev := c.SettingsRev()
	got, err := c.BrowserAdd(edit)
	if err != nil || got.Same != 1 || got.Rev == rev || len(got.Lost) != 0 {
		t.Fatalf("repeat %+v %v", got, err)
	}
	rs := c.Settings().Rules
	if len(rs) != 2 || rs[0].ID != id || rs[0].Name != original.Rule || len(rs[0].Domains) != 1 || rs[1].ID != manual.ID || len(rs[1].Apps) != 2 || rs[1].Apps[1].Pattern != "other helper" {
		t.Fatalf("unexpected rules %+v", rs)
	}
	if i := browserWinner(c.Settings().Config, "", browserProc("Google Chrome Helper (Aperitif)"), edit.Page); i != 0 {
		t.Fatalf("helper matched %d", i)
	}
	if again, err := c.BrowserAdd(edit); err != nil || again.Rev != got.Rev {
		t.Fatalf("redundant save: %+v %v", again, err)
	}
	if _, err := c.BrowserRemove(edit); err != nil {
		t.Fatal(err)
	}
	if rs := c.Settings().Rules; len(rs) != 1 || rs[0].ID != manual.ID {
		t.Fatalf("remove: %+v", rs)
	}
}

// The update must also work when a higher rule only catches the new helper.
// Removing a legacy rule should work without first having to upgrade it.
func TestBrowserChromeLegacyEdit(t *testing.T) {
	for _, op := range []string{"repeat", "remove"} {
		t.Run(op, func(t *testing.T) {
			c := browserCtl(t)
			edit := BrowserEdit{App: "google chrome", Page: "www.example.com", Sites: []string{".example.com"}, To: "direct"}
			if _, err := c.BrowserAdd(edit); err != nil {
				t.Fatal(err)
			}
			cfg := c.Settings().Config
			cfg.Rules[0].Apps = []rules.AppMatch{{Pattern: "google chrome"}, {Pattern: "google chrome Helper"}}
			helper := "Google Chrome Helper (Aperitif)"
			above := rules.Rule{Name: "VPN", Action: rules.Tunnel, Apps: []rules.AppMatch{{Pattern: helper}}}
			cfg.Rules = append([]rules.Rule{above}, cfg.Rules...)
			if _, err := c.SaveRulesIn(EditGuard{}, cfg); err != nil {
				t.Fatal(err)
			}
			if op == "remove" {
				if _, err := c.BrowserRemove(edit); err != nil {
					t.Fatal(err)
				}
				if rs := c.Settings().Rules; len(rs) != 1 || rs[0].Name != above.Name {
					t.Fatalf("remove: %+v", rs)
				}
				return
			}
			got, err := c.BrowserAdd(edit)
			if err != nil || got.Raised != above.Name || len(got.Lost) != 0 {
				t.Fatalf("repeat: %+v %v", got, err)
			}
			if route := c.browserRoute(c.Settings().Config, "", browserProc(helper), edit.Page); route.To != edit.To {
				t.Fatalf("wrong helper route: %+v", route)
			}
		})
	}
}
