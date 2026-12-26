package app

import (
	"fmt"
	"runtime"
	"strings"

	"github.com/lardan099/hyroute/internal/rules"
	"github.com/lardan099/hyroute/internal/store"
)

// MigrateBrowserRules gives old domain rules a Chrome condition before
// the first connection after upgrade. Rules and profiles use the normal
// paired save. The preference is written only after that save succeeds.
func (c *Controller) MigrateBrowserRules() (int, error) {
	c.prefsMu.Lock()
	var post func()
	defer func() {
		c.prefsMu.Unlock()
		if post != nil {
			post()
		}
	}()
	prefs := c.Prefs()
	upgradeHelper := runtime.GOOS == "darwin" && !prefs.ChromeHelperMigrated
	if prefs.BrowserRulesMigrated && !upgradeHelper {
		return 0, nil
	}
	browser := "chrome.exe"
	if runtime.GOOS == "darwin" {
		browser = "google chrome"
	}
	backup := store.BrowserRulesBackup
	if prefs.BrowserRulesMigrated {
		backup = store.ChromeHelperBackup
	}
	migrate := func(cfg *rules.Config) int {
		n := 0
		if !prefs.BrowserRulesMigrated {
			n += scopeBrowserDestinationRules(cfg, browser)
		}
		if upgradeHelper {
			n += upgradeChromeHelper(cfg)
		}
		return n
	}
	c.saveMu.Lock()
	count, post, err := c.scopeSavedBrowserRules(backup, migrate)
	c.saveMu.Unlock()
	if err != nil {
		return 0, err
	}
	prefs.BrowserRulesMigrated = true
	if upgradeHelper {
		prefs.ChromeHelperMigrated = true
	}
	return count, c.savePrefs(prefs)
}

// Only the extension's old, exact two-name scope. Preserve the order of
// rules, even if a higher-priority manual rule covers the helper.
func upgradeChromeHelper(cfg *rules.Config) int {
	const chrome = "google chrome"
	count := 0
	for i := range cfg.Rules {
		r := &cfg.Rules[i]
		if r.App == nil && len(r.Apps) == 2 && len(r.Domains) > 0 && browserRuleFor(*r, chrome) {
			r.Apps = browserAppMatches(chrome)
			count++
		}
	}
	return count
}

// scopeSavedBrowserRules runs under saveMu and prefsMu, before startup
// hooks can connect. A backup of all rules makes the change reversible.
func (c *Controller) scopeSavedBrowserRules(backup string, migrate func(*rules.Config) int) (int, func(), error) {
	c.mu.Lock()
	blocked := c.settingsBroken
	if blocked == nil {
		blocked = c.rulesetsBroken
	}
	if blocked == nil {
		blocked = c.prefsBroken
	}
	st := *c.settings
	st.Config = store.CloneConfig(st.Config)
	profiles := c.rulesets.Clone()
	c.mu.Unlock()
	if blocked != nil {
		return 0, nil, blocked
	}

	count := migrate(&st.Config)
	if profiles != nil {
		for i := range profiles.List {
			profile := &profiles.List[i]
			if profile.ID != profiles.Active && !profile.Newer() && checkRules(profile.Config) == nil {
				count += migrate(&profile.Config)
			}
		}
	}
	if count == 0 {
		return 0, nil, nil
	}

	old, err := c.Store.ReadRaw(backup)
	if err != nil {
		return 0, nil, err
	}
	if !old.Exists {
		b, err := c.ExportBackup(BackupExportOptions{Sections: []string{"rules"}})
		if err != nil {
			return 0, nil, fmt.Errorf("резервная копия правил: %w", err)
		}
		if err := c.Store.WriteRaw(backup, store.RawFile{Exists: true, Data: b}); err != nil {
			return 0, nil, fmt.Errorf("резервная копия правил: %w", err)
		}
	}
	_, post, err := c.commitSettingsLocked(st, profiles)
	if err != nil {
		return 0, nil, err
	}
	return count, post, nil
}

func scopeBrowserDestinationRules(cfg *rules.Config, browser string) int {
	count := 0
	for i := range cfg.Rules {
		r := &cfg.Rules[i]
		if len(r.AllApps()) != 0 || isZapretRule(*r) {
			continue
		}
		for _, domain := range r.AllDomains() {
			if rules.IsAddressItem(domain) {
				continue
			}
			if isBrowserRule(*r) {
				name := strings.TrimSuffix(r.Name, browserHostsSuffix) + browserAppSuffix(browser)
				if browserHostsRule(*r) {
					name += browserHostsSuffix
				}
				r.Name = name
			}
			r.Apps = browserAppMatches(browser)
			count++
			break
		}
	}
	return count
}
