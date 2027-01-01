package app

import (
	"slices"
	"time"

	"github.com/lardan099/hyroute/internal/release"
	"github.com/lardan099/hyroute/internal/store"
)

// nextSubscriptionAt also drives the next update shown in the UI. Reimport
// old profiles with the new parser even if their normal interval just began.
// Application downgrades and development builds do not force a refresh.
func (c *Controller) nextSubscriptionAt(s store.Subscription, now time.Time) time.Time {
	next := nextAt(s)
	if next.IsZero() || s.UpdatedWith == c.Version || IsDev(c.Version) || release.Compare(c.Version, s.UpdatedWith) <= 0 {
		return next
	}
	if s.LastError != "" && s.RetryWith == c.Version {
		return s.LastAttempt.Add(subRetry)
	}
	return now
}

// Recheck under the per-subscription lock: an import, manual refresh or
// schedule change may have completed while another panel was responding.
func (c *Controller) updateScheduled(id string, started time.Time, startup bool) {
	defer c.lockSub(id)()
	c.mu.Lock()
	i := slices.IndexFunc(c.subs, func(s store.Subscription) bool { return s.ID == id })
	if i < 0 {
		c.mu.Unlock()
		return
	}
	s := c.subs[i]
	c.mu.Unlock()
	if startup && s.Interval == "startup" {
		if !s.Enabled || s.LastAttempt.After(started) {
			return
		}
	} else if !c.due(s, time.Now(), started) {
		return
	}
	c.fetchAndApply(s, time.Time{})
}
