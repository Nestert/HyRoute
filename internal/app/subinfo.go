package app

// Panel headers besides the link list (subscription-userinfo & co.): parsed
// defensively (the panel is remote and subscriptions.json user-writable) and
// shown as "осталось 86 ГБ / 12 дней". They never affect routing.

import (
	"errors"
	"fmt"
	"math"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/lardan099/hyroute/internal/store"
	"github.com/lardan099/hyroute/internal/subscription"
)

const (
	lowTrafficPct  = 10 // < 10 % left → low
	expireSoon     = 72 * time.Hour
	staleInfo      = 48 * time.Hour // traffic alert older than this shows its date
	unlimitedTotal = int64(1) << 50 // total ≥ 1 PiB means "no limit"
	maxInfoValue   = subscription.MaxInfoValue
	msExpire       = subscription.MillisecondsExpire
)

// SubInfo is a subscription's traffic and term for the UI.
type SubInfo struct {
	Upload      int64     `json:"upload"`
	Download    int64     `json:"download"`
	Used        int64     `json:"used"`
	Total       int64     `json:"total"`       // limit; 0: unlimited or not reported
	Unlimited   bool      `json:"unlimited"`   // total=0 or ≥ 1 PiB was sent
	Left        int64     `json:"left"`        // Total > 0 only
	Percent     int       `json:"percent"`     // share of Total left 0..100; -1 without a limit
	UsedPct     int       `json:"usedPct"`     // bar fill 0..100 (float64 maths, clamped); 0 without a limit
	Expire      int64     `json:"expire"`      // Unix seconds; 0: no end date
	SecondsLeft int64     `json:"secondsLeft"` // until Expire, negative once past; 0 without a date
	At          time.Time `json:"at,omitzero"` // when the panel reported it; absent when unknown
	Level       string    `json:"level"`       // worse of traffic and expiry: "" | "low" | "out"
	Summary     string    `json:"summary"`     // «Осталось 86 ГБ / 12 дней»
	Details     string    `json:"details"`     // «использовано 14 ГБ из 100 ГБ, до 10.10.2026»
	Warning     string    `json:"warning"`     // all reasons; "" when Level is ""
	UpDown      string    `json:"upDown"`      // «↑ 1.2 ГБ ↓ 12.8 ГБ» (bar tooltip); "" without upload/download

	// The two halves, for the alert policy (subAlertFor); not sent to the UI.
	// The traffic reason is trafficHead + " (" + trafficParen + ")"; an
	// alert may add the figures' date inside the parentheses.
	trafficLevel, expireLevel string
	trafficHead, trafficParen string
	expireReason              string
}

// subInfoAt builds the view of s's info at now (nil without info).
// At = s.InfoAt, or s.LastUpdate when zero (files of v1.0.0); zero when both
// are (restored from a backup made without infoAt): the UI then omits the
// "as of" part and traffic reasons raise no alert.
func subInfoAt(s store.Subscription, now time.Time) *SubInfo {
	u, ok := subscription.ParseUserInfo(s.UserInfo)
	if !ok {
		return nil
	}
	at := s.InfoAt
	if at.IsZero() {
		at = s.LastUpdate
	}
	return newSubInfo(u, at, now)
}

// worse is the worse of two levels.
func worse(a, b string) string {
	if a == "out" || b == "out" {
		return "out"
	}
	if a == "low" || b == "low" {
		return "low"
	}
	return ""
}

// newSubInfo builds the view of u at now (nil when u says nothing to show).
// It never multiplies header values: percentages via float64, the < 10 %
// test by integer division, sizes by division of remainders, used
// saturating. It never panics and keeps Percent in [0,100] or -1, UsedPct
// in [0,100], levels in {"",low,out}, whatever u holds. JS numbers lose
// precision above 2^53, so the UI uses usedPct/upDown and the Go-made
// texts, never arithmetic on the raw byte counts.
func newSubInfo(u subscription.UserInfo, at, now time.Time) *SubInfo {
	// u may come from anywhere (tests, a future caller): the parser's
	// bounds again.
	bound := func(v int64, has *bool) int64 {
		if v < 0 || v > maxInfoValue {
			*has = false
		}
		if !*has {
			return 0
		}
		return v
	}
	u.Upload = bound(u.Upload, &u.HasUpload)
	u.Download = bound(u.Download, &u.HasDownload)
	u.Total = bound(u.Total, &u.HasTotal)
	if u.Expire < 0 || u.Expire >= msExpire {
		u.HasExpire = false
	}
	if !u.HasExpire {
		u.Expire = 0
	}
	upDown := u.HasUpload || u.HasDownload
	if !upDown && !u.HasTotal && u.Expire == 0 {
		return nil
	}

	info := &SubInfo{Upload: u.Upload, Download: u.Download, Percent: -1, At: at, Expire: u.Expire}
	info.Used = u.Upload + u.Download
	if u.Upload > maxInfoValue-u.Download {
		info.Used = maxInfoValue
	}
	limit := u.HasTotal && u.Total > 0 && u.Total < unlimitedTotal
	info.Unlimited = u.HasTotal && !limit
	used := fmtSize(info.Used)
	var tPart, dPart, details []string
	if limit {
		t := u.Total
		info.Total = t
		if info.Used < t {
			info.Left = t - info.Used
		}
		info.Percent = clampPct(math.Floor(float64(info.Left) / float64(t) * 100))
		info.UsedPct = clampPct(math.Round(float64(info.Used) / float64(t) * 100))
		pct := strconv.Itoa(info.Percent) + " %"
		if info.Percent == 0 && info.Left > 0 {
			pct = "<1 %"
		}
		total := fmtSize(t)
		switch {
		case info.Left == 0:
			info.trafficLevel = "out"
			tPart = append(tPart, "трафик закончился")
			info.trafficHead, info.trafficParen = "трафик закончился", "использовано "+used+" из "+total
		case info.Left < t/lowTrafficPct || info.Left == t/lowTrafficPct && t%lowTrafficPct != 0:
			info.trafficLevel = "low"
			info.trafficHead, info.trafficParen = "осталось "+fmtSize(info.Left)+" из "+total, pct
		}
		if info.Left > 0 {
			tPart = append(tPart, "осталось "+fmtSize(info.Left))
		}
		details = append(details, "использовано "+used+" из "+total)
	} else {
		if info.Unlimited {
			tPart = append(tPart, "трафик без лимита")
		}
		if upDown {
			details = append(details, "использовано "+used)
		}
	}

	if u.Expire > 0 {
		nowU := min(max(now.Unix(), -maxInfoValue), maxInfoValue)
		info.SecondsLeft = u.Expire - nowU
		end := fmtDate(u.Expire)
		if info.SecondsLeft > 0 {
			d := fmtLeft(info.SecondsLeft)
			if len(tPart) > 0 && strings.HasPrefix(tPart[0], "осталось") {
				dPart = append(dPart, d)
			} else {
				dPart = append(dPart, "осталось "+d)
			}
			details = append(details, "до "+end)
			if info.SecondsLeft < int64(expireSoon/time.Second) {
				info.expireLevel = "low"
				when := "через " + d
				if info.SecondsLeft < 3600 {
					when = "меньше чем через час"
				}
				info.expireReason = "срок заканчивается " + when + ", " + fmtDateHour(u.Expire)
			}
		} else {
			info.expireLevel = "out"
			info.expireReason = "срок истёк " + end
			dPart = append(dPart, info.expireReason)
			details = append(details, "закончилась "+end)
		}
	}

	info.Summary = capFirst(strings.Join(slices.Concat(tPart, dPart), " / "))
	if info.Summary == "" {
		info.Summary = "Использовано " + used
	}
	info.Details = strings.Join(details, ", ")
	if upDown {
		info.UpDown = "↑ " + fmtSize(u.Upload) + " ↓ " + fmtSize(u.Download)
	}
	info.Level = worse(info.trafficLevel, info.expireLevel)
	var reasons []string
	if info.trafficLevel != "" {
		reasons = append(reasons, info.trafficReason(""))
	}
	if info.expireLevel != "" {
		reasons = append(reasons, info.expireReason)
	}
	info.Warning = strings.Join(reasons, "; ")
	return info
}

// trafficReason is the traffic reason; dated (", данные сервиса на …")
// goes inside its parentheses.
func (i *SubInfo) trafficReason(dated string) string {
	return i.trafficHead + " (" + i.trafficParen + dated + ")"
}

func clampPct(f float64) int {
	if math.IsNaN(f) || f < 0 {
		return 0
	}
	if f > 100 {
		return 100
	}
	return int(f)
}

// capFirst upper-cases the first letter.
func capFirst(s string) string {
	r, n := utf8.DecodeRuneInString(s)
	if n == 0 {
		return s
	}
	return string(unicode.ToUpper(r)) + s[n:]
}

// fmtSize prints n bytes in binary units with Russian labels, always
// truncated to the precision shown (9.96 GiB is «9.9 ГБ», never «10.0 ГБ»),
// so «осталось» never promises more than is left. No step multiplies n
// (only a remainder, below 2^40, by ten).
func fmtSize(n int64) string {
	const mib, gib, tib = int64(1) << 20, int64(1) << 30, int64(1) << 40
	if n <= 0 {
		return "0 ГБ"
	}
	switch g := n / gib; {
	case g >= 1024:
		t := n / tib
		if t < 10 {
			return fmt.Sprintf("%d.%d ТБ", t, (n%tib)*10/tib)
		}
		return fmt.Sprintf("%d ТБ", t)
	case g >= 10:
		return fmt.Sprintf("%d ГБ", g)
	case g >= 1:
		return fmt.Sprintf("%d.%d ГБ", g, (n%gib)*10/gib)
	}
	if m := n / mib; m >= 1 {
		return fmt.Sprintf("%d МБ", m)
	}
	return "<1 МБ"
}

// fmtLeft is the time left in whole days, hours or «меньше часа».
func fmtLeft(sec int64) string {
	switch {
	case sec >= 86400:
		d := sec / 86400
		return strconv.FormatInt(d, 10) + " " + ruPlural(d, "день", "дня", "дней")
	case sec >= 3600:
		return strconv.FormatInt(sec/3600, 10) + " ч"
	}
	return "меньше часа"
}

// ruPlural picks the Russian plural form for n.
func ruPlural(n int64, one, few, many string) string {
	m10, m100 := n%10, n%100
	switch {
	case m10 == 1 && m100 != 11:
		return one
	case m10 >= 2 && m10 <= 4 && (m100 < 10 || m100 >= 20):
		return few
	}
	return many
}

func fmtDate(unix int64) string { return time.Unix(unix, 0).Local().Format("02.01.2006") }

func fmtDateHour(unix int64) string {
	return time.Unix(unix, 0).Local().Format("02.01.2006 в 15:04")
}

// SubAlert is a subscription that needs attention (Status.SubAlerts).
type SubAlert struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Level string `json:"level"` // low | out
	Text  string `json:"text"`  // the counted reasons (with the figures' date when stale)
	// Key changes when the situation does (level, the counted reasons'
	// levels, limit, end date): the UI's «Скрыть» holds until then.
	Key string `json:"key"`
}

// subAlertFor applies the alert policy to one view: the expiry half always
// counts (it is computed live), the traffic half only when info.At is known
// (with «данные сервиса на …» when older than staleInfo). ok is false when
// no half counts. Enabled only switches auto-update and plays no part.
func subAlertFor(s store.Subscription, info *SubInfo, now time.Time) (a SubAlert, ok bool) {
	if info == nil {
		return SubAlert{}, false
	}
	var level, traffic string
	var reasons []string
	if info.trafficLevel != "" && !info.At.IsZero() {
		level, traffic = info.trafficLevel, info.trafficLevel
		dated := ""
		if now.Sub(info.At) > staleInfo {
			dated = ", данные сервиса на " + info.At.Local().Format("02.01.2006")
		}
		reasons = append(reasons, info.trafficReason(dated))
	}
	if info.expireLevel != "" {
		level = worse(level, info.expireLevel)
		reasons = append(reasons, info.expireReason)
	}
	if level == "" {
		return SubAlert{}, false
	}
	return SubAlert{ID: s.ID, Name: s.Name, Level: level, Text: strings.Join(reasons, "; "),
		Key: fmt.Sprintf("%s|t%s|e%s|%d|%d", level, traffic, info.expireLevel, info.Total, info.Expire)}, true
}

// subAlertsLocked lists alerts for c.subs at now, in c.subs order, never
// nil. Every subscription is considered. c.mu held.
func (c *Controller) subAlertsLocked(now time.Time) []SubAlert {
	out := []SubAlert{}
	for _, s := range c.subs {
		if a, ok := subAlertFor(s, subInfoAt(s, now), now); ok {
			out = append(out, a)
		}
	}
	return out
}

// subStatusLocked fills the subscription part of Status. SubsOK: the list
// is authoritative (subscriptions.json loaded; Load runs before the UI
// exists), so the UI may forget dismissals of subscriptions without an
// alert. c.mu held.
func (c *Controller) subStatusLocked(st *Status) {
	st.SubAlerts = c.subAlertsLocked(time.Now())
	st.SubsOK = c.subsBroken == nil
}

// subDiagSuffix is the info part of a subscription's diagnostics line (the
// support link adds nothing to a diagnosis and is not written).
func subDiagSuffix(v SubView) string {
	if v.Info == nil {
		return ""
	}
	var in []string
	if v.Info.Details != "" {
		in = append(in, v.Info.Details)
	}
	if !v.Info.At.IsZero() {
		in = append(in, "данные на "+fmtTime(v.Info.At))
	}
	s := " | " + v.Info.Summary
	if len(in) > 0 {
		s += " (" + strings.Join(in, ", ") + ")"
	}
	return s
}

func panelHeaders(h http.Header) FetchResult {
	info := subscription.ReadPanelHeaders(h)
	return FetchResult{Title: info.Title, UserInfo: info.UserInfo, UpdateHours: info.UpdateHours, Support: info.Support}
}

// fetchedInfo is the view of a download's figures (nil: none).
func fetchedInfo(res FetchResult) *SubInfo {
	u, ok := subscription.ParseUserInfo(res.UserInfo)
	if !ok {
		return nil
	}
	return newSubInfo(u, res.At, time.Now())
}

// previewInfoErr adds what the panel reports to a check whose body did not
// parse (Marzban and Remnawave answer an expired account with 200 and an
// empty list or a web page): «подписка пустая. Сервис сообщает: срок истёк
// 25.09.2026». Wails rejects the promise with a string, so it rides in the
// text.
func previewInfoErr(err error, res FetchResult) error {
	if info := fetchedInfo(res); info != nil && info.Level != "" {
		return fmt.Errorf("%w. Сервис сообщает: %s", err, info.Warning)
	}
	return err
}

// clean normalises the provider data from HTTP and injected fetchers.
func (r FetchResult) clean() FetchResult {
	info := (subscription.PanelInfo{Title: r.Title, UserInfo: r.UserInfo, UpdateHours: r.UpdateHours, Support: r.Support}).Clean()
	r.Title, r.UserInfo, r.UpdateHours, r.Support = info.Title, info.UserInfo, info.UpdateHours, info.Support
	return r
}

// SupportLink returns the support link the panel of subscription id sent,
// checked again: subscriptions.json is user-writable. The UI never passes
// a URL to open.
func (c *Controller) SupportLink(id string) (string, error) {
	c.mu.Lock()
	i := slices.IndexFunc(c.subs, func(s store.Subscription) bool { return s.ID == id })
	var raw string
	if i >= 0 {
		raw = c.subs[i].Support
	}
	c.mu.Unlock()
	switch {
	case i < 0:
		return "", errors.New("подписка не найдена")
	case raw == "":
		return "", errors.New("сервис не указал ссылку на поддержку")
	}
	u := subscription.SafeLink(raw)
	if u == "" {
		return "", errors.New("ссылка сервиса небезопасна, HyRoute её не откроет")
	}
	return u, nil
}
