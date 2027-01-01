package app

import (
	"github.com/lardan099/hyroute/internal/hysteria"
	"github.com/lardan099/hyroute/internal/subscription"
)

type MergeStats = subscription.MergeStats

func connKey(p hysteria.Profile) string {
	return subscription.ConnectionKey(p)
}

func profileConnKey(p hysteria.Profile) string {
	return connKey(p) + "\x00" + p.Via
}

func mergeSubscription(list []hysteria.Profile, source string, fresh []hysteria.Profile, keep func(id string) bool, newID func() string) ([]hysteria.Profile, MergeStats) {
	return subscription.Merge(list, source, fresh, keep, newID)
}
