package app

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/lardan099/hyroute/internal/store"
)

func TestUpgradeRefreshSubscriptions(t *testing.T) {
	c, _ := newCtl(t)
	// An old installation has no version fields in subscriptions.json.
	c.Fetch = func(context.Context, string) (FetchResult, error) {
		return FetchResult{Body: []byte(`{"remarks":"country-exit","outbounds":[{"tag":"country-exit","protocol":"vless","settings":{"address":"exit.example","port":443,"id":"test-path-exit"},"streamSettings":{"security":"tls"}}]}`)}, nil
	}
	for _, in := range []SubInput{
		{Name: "day", Enabled: true, Interval: "24h"},
		{Name: "manual", Enabled: true, Interval: "manual"},
		{Name: "off", Enabled: false, Interval: "6h"},
		{Name: "six", Enabled: true, Interval: "6h"},
		{Name: "login", Enabled: true, Interval: "startup"},
	} {
		pv, err := c.PreviewSubscription(subURL + in.Name)
		if err != nil {
			t.Fatal(err)
		}
		in.Token = pv.Token
		if _, err = c.AddSubscription(in); err != nil {
			t.Fatal(err)
		}
	}
	run := func(version string, want int) {
		t.Helper()
		c, _ = newCtlAt(t, c.Store)
		c.Version = version
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		calls := map[string]int{}
		c.Fetch = func(_ context.Context, u string) (FetchResult, error) {
			calls[u]++
			if u == subURL+"login" {
				cancel()
			}
			return FetchResult{Body: []byte(pathDoc)}, nil
		}
		c.RunScheduler(ctx)
		if ctx.Err() != context.Canceled || calls[subURL+"login"] != 1 || calls[subURL+"day"] != want || calls[subURL+"six"] != want || len(calls) != 1+2*want {
			t.Fatalf("unexpected fetch counts on %s: %v", version, calls)
		}
	}
	id := c.Profiles()[0].ID
	run("v1.3.56", 1)
	if ps := c.Profiles(); len(ps) != 5 || ps[0].ID != id || ps[0].Name != "Two hops" || !ps[0].Chain || ps[1].Chain || ps[2].Chain || !ps[3].Chain {
		t.Fatal("upgrade did not apply only automatic subscriptions")
	}
	run("v1.3.56", 0)
	run("v1.3.55", 0)
	run("v1.3.57-dev", 0)
	run("v1.3.57", 1)
	run("v1.3.57", 0)
}

func TestUpgradeRefreshRetry(t *testing.T) {
	c, _ := newCtl(t)
	c.Version = "v1.3.55"
	c.Fetch = func(context.Context, string) (FetchResult, error) { return FetchResult{Body: []byte(pathDoc)}, nil }
	pv, err := c.PreviewSubscription(subURL)
	if err != nil {
		t.Fatal(err)
	}
	sub, err := c.AddSubscription(SubInput{Token: pv.Token, Enabled: true, Interval: "12h"})
	if err != nil {
		t.Fatal(err)
	}
	id := c.Profiles()[0].ID
	attempts := 0
	fail := func(context.Context, string) (FetchResult, error) {
		attempts++
		return FetchResult{}, errors.New("offline")
	}
	c.Fetch = fail
	c.updateScheduled(sub.ID, time.Now(), true)
	if attempts != 0 {
		t.Fatal("fresh import downloaded again")
	}
	c.Version = "v1.3.56"
	c.updateScheduled(sub.ID, time.Now(), true)
	c, _ = newCtlAt(t, c.Store)
	c.Version = "v1.3.56"
	c.Fetch = fail
	c.updateScheduled(sub.ID, time.Now(), true)
	s := c.Subscriptions()[0]
	retry := s.LastAttempt.Add(15 * time.Minute)
	if attempts != 1 || s.LastError == "" || c.Profiles()[0].ID != id || !s.NextAt.Equal(retry) || c.due(s.Subscription, retry.Add(-time.Second), time.Now()) || !c.due(s.Subscription, retry, time.Now()) {
		t.Fatal("failed upgrade lost profiles or ignored retry delay")
	}
	c.Fetch = func(context.Context, string) (FetchResult, error) { return FetchResult{Body: []byte(pathDoc)}, nil }
	if _, err = c.UpdateSubscription(sub.ID); err != nil {
		t.Fatal(err)
	}
	s = c.Subscriptions()[0]
	if s.LastError != "" || s.RetryWith != "" || !s.NextAt.Equal(s.LastUpdate.Add(12*time.Hour)) || c.due(s.Subscription, time.Now(), time.Now()) {
		t.Fatal("normal schedule not restored")
	}
}

func TestUpgradeRefreshRechecksSchedule(t *testing.T) {
	c, _ := newCtl(t)
	c.Version = "v1.3.56"
	c.subs = []store.Subscription{{ID: "a", Enabled: true, Interval: "manual"}, {ID: "b", Interval: "startup"}, {ID: "c", Enabled: true, Interval: "6h", LastAttempt: time.Now(), UpdatedWith: c.Version}}
	c.Fetch = func(context.Context, string) (FetchResult, error) {
		t.Fatal("stale scheduled request")
		return FetchResult{}, nil
	}
	for _, s := range c.subs {
		c.updateScheduled(s.ID, time.Now(), true)
	}
}
