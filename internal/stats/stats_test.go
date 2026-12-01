package stats_test

import (
	"context"
	"testing"
	"time"

	"github.com/varomnrg/folio/internal/stats"
	"github.com/varomnrg/folio/internal/store"
)

func open(t *testing.T, dir string) *store.Store {
	t.Helper()
	st, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	return st
}

func seed(t *testing.T, st *store.Store) {
	t.Helper()
	if _, err := st.DB().Exec(`INSERT INTO artifacts(slug, title, current_ver, created_at, updated_at) VALUES ('a', 't', 1, 1, 1)`); err != nil {
		t.Fatal(err)
	}
}

func TestS68_CountsSurviveRestartAndKeyDoesNot(t *testing.T) {
	dir := t.TempDir()
	st := open(t, dir)
	seed(t, st)
	c := stats.For(st)
	c.Record("a", "10.0.0.1", "Firefox", "")
	c.Record("a", "10.0.0.1", "Firefox", "")
	if err := c.Flush(context.Background()); err != nil { // what shutdown does
		t.Fatal(err)
	}
	st.Close()

	st = open(t, dir)
	defer st.Close()
	c = stats.For(st)
	c.Record("a", "10.0.0.1", "Firefox", "") // same visitor after restart: counted again, key is new
	rep, err := c.Report(context.Background(), "a")
	if err != nil {
		t.Fatal(err)
	}
	if rep.Views30 != 3 || rep.Visitors30 != 2 {
		t.Fatalf("after restart: views %d visitors %d", rep.Views30, rep.Visitors30)
	}
}

func TestDayRolloverReplacesUniqueSet(t *testing.T) {
	st := open(t, t.TempDir())
	defer st.Close()
	seed(t, st)
	now := time.Date(2026, 11, 29, 23, 59, 0, 0, time.UTC)
	st.SetClock(func() time.Time { return now })
	c := stats.For(st)
	c.Record("a", "10.0.0.1", "Firefox", "")
	now = now.Add(2 * time.Minute)
	c.Record("a", "10.0.0.1", "Firefox", "")
	rep, _ := c.Report(context.Background(), "a")
	if rep.Visitors30 != 2 || rep.Views30 != 2 {
		t.Fatalf("views %d visitors %d", rep.Views30, rep.Visitors30)
	}
}

func TestReferrerAndAgents(t *testing.T) {
	own := map[string]bool{"folio.test": true}
	for ref, want := range map[string]string{"": "", "https://WWW.Example.com/p?q=1": "example.com", "https://folio.test/x": "", "::bad": ""} {
		if got := stats.Referrer(ref, own); got != want {
			t.Errorf("%q: %q", ref, got)
		}
	}
	if !stats.IsBot("curl/8") || !stats.IsBot("TelegramBot") || stats.IsBot("Mozilla/5.0 Firefox") {
		t.Error("bot list")
	}
	if !stats.IsPhone("Mozilla/5.0 (Linux; Android 14)") || stats.IsPhone("X11; Linux") {
		t.Error("phone")
	}
}
