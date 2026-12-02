// Package stats counts artifact views without tracking anyone. Counts live in memory and are
// flushed into daily totals; the only visitor-derived value is an HMAC under a random key that is
// kept in memory and replaced at UTC midnight, so it never reaches disk and cannot link days.
package stats

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/varomnrg/folio/internal/store"
)

// MaxDomains is how many referring domains one artifact tracks per day; the rest count as "other".
const MaxDomains = 20

// maxSeen bounds the in-memory unique-visitor set per day (about 10 MB).
const maxSeen = 200_000

// Window is the number of days reports cover.
const Window = 30

var botWords = []string{"bot", "crawl", "spider", "preview", "facebookexternalhit", "slackbot", "telegrambot",
	"whatsapp", "discord", "curl", "wget", "python", "go-http-client"}

// IsBot reports whether the User-Agent looks like a bot or link-preview fetcher.
func IsBot(ua string) bool {
	ua = strings.ToLower(ua)
	for _, w := range botWords {
		if strings.Contains(ua, w) {
			return true
		}
	}
	return false
}

// IsPhone reports whether the User-Agent is a phone.
func IsPhone(ua string) bool {
	return strings.Contains(ua, "Mobi") || strings.Contains(ua, "Android") || strings.Contains(ua, "iPhone")
}

// Referrer returns the referring domain: host of ref, lowercased, without "www.", or "" for direct.
func Referrer(ref string, own map[string]bool) string {
	if ref == "" {
		return ""
	}
	u, err := url.Parse(ref)
	if err != nil {
		return ""
	}
	h := strings.TrimPrefix(strings.ToLower(u.Hostname()), "www.")
	if h == "" || own[h] {
		return ""
	}
	return h
}

type tally struct {
	views, visitors, phone, desktop int
	refs                            map[string]int
}

// Counter is the in-memory counter in front of the store.
type Counter struct {
	st *store.Store

	mu      sync.Mutex
	day     string
	key     []byte
	seen    map[string]struct{}
	domains map[string]map[string]struct{} // slug -> domains seen today
	tallies map[string]*tally
	own     map[string]bool
}

var (
	regMu    sync.Mutex
	registry = map[*store.Store]*Counter{}
)

// For returns the one Counter of st, so the web, API and MCP surfaces share it.
func For(st *store.Store) *Counter {
	regMu.Lock()
	defer regMu.Unlock()
	c := registry[st]
	if c == nil {
		c = &Counter{st: st, own: map[string]bool{}}
		c.reset(store.Day(st.Now()))
		registry[st] = c
	}
	return c
}

// OwnSite marks baseURL's host as folio's own, so referrers from it count as direct.
func (c *Counter) OwnSite(baseURL string) {
	if u, err := url.Parse(baseURL); err == nil && u.Hostname() != "" {
		c.mu.Lock()
		c.own[strings.TrimPrefix(strings.ToLower(u.Hostname()), "www.")] = true
		c.mu.Unlock()
	}
}

func (c *Counter) reset(day string) {
	c.day = day
	c.key = make([]byte, 32)
	_, _ = rand.Read(c.key)
	c.seen = map[string]struct{}{}
	c.domains = map[string]map[string]struct{}{}
	c.tallies = map[string]*tally{}
}

type pending struct {
	day     string
	tallies map[string]*tally
}

// takeLocked removes the counts so far and, when the day changed, replaces the key and the set.
func (c *Counter) takeLocked(now time.Time) pending {
	p := pending{day: c.day, tallies: c.tallies}
	c.tallies = map[string]*tally{}
	if d := store.Day(now); d != c.day {
		c.reset(d)
	}
	return p
}

// Record counts one view of slug. Bots are ignored. ip and ua only feed the in-memory hash.
func (c *Counter) Record(slug, ip, ua, referer string) {
	if IsBot(ua) {
		return
	}
	now := c.st.Now()
	c.mu.Lock()
	var old pending
	if store.Day(now) != c.day {
		old = c.takeLocked(now)
	}
	t := c.tallies[slug]
	if t == nil {
		t = &tally{refs: map[string]int{}}
		c.tallies[slug] = t
	}
	t.views++
	if IsPhone(ua) {
		t.phone++
	} else {
		t.desktop++
	}
	m := hmac.New(sha256.New, c.key)
	m.Write([]byte(ip + "\x00" + ua + "\x00" + slug))
	id := string(m.Sum(nil))
	if _, ok := c.seen[id]; !ok {
		// Bounded: past maxSeen a day's new visitors are still counted, just not deduplicated.
		if len(c.seen) < maxSeen {
			c.seen[id] = struct{}{}
		}
		t.visitors++
	}
	if d := Referrer(referer, c.own); d != "" {
		set := c.domains[slug]
		if set == nil {
			set = map[string]struct{}{}
			c.domains[slug] = set
		}
		if _, known := set[d]; !known {
			if len(set) >= MaxDomains {
				d = "other"
			} else {
				set[d] = struct{}{}
			}
		}
		t.refs[d]++
	}
	c.mu.Unlock()
	if len(old.tallies) > 0 {
		_ = c.write(context.Background(), old)
	}
}

func (c *Counter) write(ctx context.Context, p pending) error {
	var first error
	for slug, t := range p.tallies {
		d := store.DayStats{Day: p.day, Views: t.views, Visitors: t.visitors, Phone: t.phone, Desktop: t.desktop}
		if err := c.st.AddStats(ctx, slug, d, t.refs); err != nil && first == nil {
			first = err
		}
	}
	return first
}

// Flush writes the counts so far into the daily totals.
func (c *Counter) Flush(ctx context.Context) error {
	c.mu.Lock()
	p := c.takeLocked(c.st.Now())
	c.mu.Unlock()
	return c.write(ctx, p)
}

// Report is 30 days of daily rows plus totals.
type Report struct {
	Slug       string           `json:"slug"`
	Days       []Day            `json:"days"`
	Views7     int              `json:"views_7d"`
	Views30    int              `json:"views_30d"`
	Visitors7  int              `json:"visitors_7d"`
	Visitors30 int              `json:"visitors_30d"`
	Phone      int              `json:"phone_30d"`
	Desktop    int              `json:"desktop_30d"`
	Referrers  []store.RefStats `json:"referrers"`
}

// Day is one chart column.
type Day struct {
	store.DayStats
	Level int `json:"-"` // bar height class, 0 to 20
}

// Report flushes and returns slug's last 30 days (today included), zero days filled in.
func (c *Counter) Report(ctx context.Context, slug string) (Report, error) {
	if err := c.Flush(ctx); err != nil {
		return Report{}, err
	}
	today := c.st.Now().UTC()
	from := store.Day(today.AddDate(0, 0, -(Window - 1)))
	rows, err := c.st.DayStatsSince(ctx, slug, from)
	if err != nil {
		return Report{}, err
	}
	by := map[string]store.DayStats{}
	for _, r := range rows {
		by[r.Day] = r
	}
	r := Report{Slug: slug, Days: make([]Day, 0, Window)}
	peak := 0
	for i := Window - 1; i >= 0; i-- {
		day := store.Day(today.AddDate(0, 0, -i))
		d, ok := by[day]
		if !ok {
			d = store.DayStats{Day: day}
		}
		r.Days = append(r.Days, Day{DayStats: d})
		peak = max(peak, d.Views)
		r.Views30 += d.Views
		r.Visitors30 += d.Visitors
		r.Phone += d.Phone
		r.Desktop += d.Desktop
		if i < 7 {
			r.Views7 += d.Views
			r.Visitors7 += d.Visitors
		}
	}
	for i := range r.Days {
		if v := r.Days[i].Views; v > 0 {
			r.Days[i].Level = max(1, (v*20+peak/2)/peak)
		}
	}
	r.Referrers, err = c.st.ReferrersSince(ctx, slug, from)
	if r.Referrers == nil {
		r.Referrers = []store.RefStats{}
	}
	return r, err
}

// Overview is the analytics overview across many artifacts (D69).
type Overview struct {
	Days      []Day
	Range     int // days covered, today included
	Views     int
	Visitors  int // summed per artifact and day: one person opening two pages counts twice
	Phone     int
	Desktop   int
	Top       []store.TopArtifact
	Referrers []store.RefStats
}

// OverviewRanges are the offered ranges; anything else becomes Window.
var OverviewRanges = []int{7, 30, 90}

// Overview flushes and returns the totals of owner's artifacts over the last days days.
func (c *Counter) Overview(ctx context.Context, owner int64, days int) (Overview, error) {
	if days != 7 && days != 30 && days != 90 {
		days = Window
	}
	if err := c.Flush(ctx); err != nil {
		return Overview{}, err
	}
	today := c.st.Now().UTC()
	from := store.Day(today.AddDate(0, 0, -(days - 1)))
	rows, err := c.st.OverviewDays(ctx, owner, from)
	if err != nil {
		return Overview{}, err
	}
	by := map[string]store.DayStats{}
	for _, r := range rows {
		by[r.Day] = r
	}
	o := Overview{Range: days, Days: make([]Day, 0, days)}
	peak := 0
	for i := days - 1; i >= 0; i-- {
		day := store.Day(today.AddDate(0, 0, -i))
		d, ok := by[day]
		if !ok {
			d = store.DayStats{Day: day}
		}
		o.Days = append(o.Days, Day{DayStats: d})
		peak = max(peak, d.Views)
		o.Views += d.Views
		o.Visitors += d.Visitors
		o.Phone += d.Phone
		o.Desktop += d.Desktop
	}
	for i := range o.Days {
		if v := o.Days[i].Views; v > 0 {
			o.Days[i].Level = max(1, (v*20+peak/2)/peak)
		}
	}
	if o.Top, err = c.st.OverviewTop(ctx, owner, from, 10); err != nil {
		return Overview{}, err
	}
	o.Referrers, err = c.st.OverviewReferrers(ctx, owner, from)
	return o, err
}
