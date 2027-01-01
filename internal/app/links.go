package app

import "github.com/lardan099/hyroute/internal/subscription"

type Links = subscription.Links

func ParseLinks(text string) Links {
	return subscription.ParseLinks(text)
}
