package main

import (
	"strings"
	"testing"
	"time"
)

func TestRebornDue(t *testing.T) {
	now := time.Date(2026, 11, 30, 15, 0, 0, 0, time.UTC)
	cases := []struct {
		name       string
		lastReborn time.Time
		want       bool
	}{
		{"first boot ever (no prior mark)", time.Time{}, true},
		{"restart hours after the last one", now.Add(-3 * time.Hour), true},
		{"restart just past the guard", now.Add(-rebornMinGap - time.Second), true},
		{"crash-loop: a mark seconds ago", now.Add(-5 * time.Second), false},
		{"exactly at the guard boundary", now.Add(-rebornMinGap), true},
	}
	for _, c := range cases {
		if got := rebornDue(c.lastReborn, now); got != c.want {
			t.Errorf("%s: rebornDue = %v, want %v", c.name, got, c.want)
		}
	}
}

func TestRebornText(t *testing.T) {
	// an unstamped build and a real gap
	got := rebornText("", ":7070", 862, 70*time.Hour)
	if !strings.Contains(got, "build=unstamped") {
		t.Errorf("empty build must render as unstamped: %q", got)
	}
	if !strings.Contains(got, "pid=862") || !strings.Contains(got, "listen=:7070") {
		t.Errorf("pid/listen must appear: %q", got)
	}
	if !strings.Contains(got, "previous witnessed act 70h0m0s ago") {
		t.Errorf("gap must be rendered: %q", got)
	}
	// a stamped build and an empty ledger (no prior act)
	got = rebornText("fca53b4", ":7070", 1, 0)
	if !strings.Contains(got, "build=fca53b4") {
		t.Errorf("stamped build must appear verbatim: %q", got)
	}
	if !strings.Contains(got, "no prior act on the ledger") {
		t.Errorf("zero gap must read as no prior act: %q", got)
	}
}

func TestScanReborn(t *testing.T) {
	t0 := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	rfc := func(d time.Duration) string { return t0.Add(d).UTC().Format(time.RFC3339) }
	items := []workItem{
		{ID: 10, Kind: "task", By: "%6", TS: rfc(0)},
		{ID: 11, Kind: "record", By: rebornBy, TS: rfc(1 * time.Minute), Text: "[8-witness] collector reborn — build=x pid=1 listen=:7070; ..."},
		{ID: 12, Kind: "record", By: "allocator", TS: rfc(2 * time.Minute), Text: "[allocator] re-routed #10"},
		{ID: 9, Kind: "task", By: "%7", TS: "not-a-time"}, // unparseable TS ignored
		{ID: 13, Kind: "record", By: rebornBy, TS: rfc(90 * time.Minute), Text: "[8-witness] collector reborn — newer"},
	}
	now := t0.Add(2 * time.Hour)
	max, lastAct, lastReborn := scanReborn(items)
	if max != 13 {
		t.Errorf("max id = %d, want 13", max)
	}
	if want := t0.Add(90 * time.Minute); !lastAct.Equal(want) {
		t.Errorf("lastAct = %v, want %v", lastAct, want)
	}
	if want := t0.Add(90 * time.Minute); !lastReborn.Equal(want) {
		t.Errorf("lastReborn = %v, want %v (the newer reborn mark)", lastReborn, want)
	}
	// with the newest reborn 30m old, a fresh boot is due
	if !rebornDue(lastReborn, now) {
		t.Errorf("a boot 30m after the last reborn must be due")
	}
	// no reborn marks at all -> zero time -> always due
	_, _, none := scanReborn([]workItem{{ID: 1, Kind: "task", By: "%6", TS: rfc(0)}})
	if !none.IsZero() {
		t.Errorf("no reborn mark must leave lastReborn zero, got %v", none)
	}
}
