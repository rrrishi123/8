package main

import (
	"testing"
	"time"
)

// The 2026-12-03 incident as a fixture: last unified record 14:24Z, 5h reset 17:10Z,
// read 21h later while worker-transport records kept arriving.
func staleBudget() *budget {
	return &budget{
		ObservedAt: "2026-12-03T14:24:49.687Z", Source: "26867.req.jsonl", Claim: "five_hour", Overage: "rejected",
		Windows: map[string]budgetWindow{
			"5h": {Utilization: 0.93, Status: "allowed_warning", ResetAt: "2026-12-03T17:10:00Z"},
			"7d": {Utilization: 0.66, Status: "allowed", ResetAt: "2026-12-07T07:00:00Z"},
		},
		Cap: 0.95,
	}
}

func TestBudgetVerdictExpiresDeadWindow(t *testing.T) {
	now := time.Date(2026, 12, 4, 14, 44, 0, 0, time.UTC)
	b := budgetVerdict(staleBudget(), "", now)
	if !b.Expired {
		t.Fatalf("5h window reset 21h ago must be expired: %+v", b)
	}
	if w := b.Windows["5h"]; w.Utilization != 0 || w.Status != "expired" || w.ResetInS >= 0 {
		t.Fatalf("expired 5h must read utilization 0 / status expired / negative reset_in_s, got %+v", w)
	}
	if w := b.Windows["7d"]; w.Utilization != 0.66 || w.Status != "allowed" || w.ResetInS <= 0 {
		t.Fatalf("live 7d window must be untouched, got %+v", w)
	}
	if b.Overage != "expired" {
		t.Fatalf("a stale overage=rejected must not survive the reset, got %q", b.Overage)
	}
	if b.Blind {
		t.Fatalf("no newer traffic → not blind")
	}
	if b.Note == "" {
		t.Fatalf("expired must be said in the note")
	}
}

func TestBudgetVerdictBlindOnWorkerTraffic(t *testing.T) {
	now := time.Date(2026, 12, 4, 14, 44, 0, 0, time.UTC)
	b := budgetVerdict(staleBudget(), "2026-12-04T14:32:53.690Z", now)
	if !b.Blind || b.BlindSince != "2026-12-03T14:24:49.687Z" || b.NewestRecord != "2026-12-04T14:32:53.690Z" {
		t.Fatalf("newer non-unified traffic must flag blind since the last unified record: %+v", b)
	}
	if !b.Expired {
		t.Fatalf("blind and expired are independent; both hold here")
	}
}

func TestBudgetVerdictLeavesLiveReadingAlone(t *testing.T) {
	now := time.Date(2026, 12, 3, 15, 0, 0, 0, time.UTC) // 36 min after observation, 2h before reset
	b := budgetVerdict(staleBudget(), "2026-12-03T14:24:49.687Z", now)
	if b.Expired || b.Blind {
		t.Fatalf("a fresh reading inside its window is neither expired nor blind: %+v", b)
	}
	if w := b.Windows["5h"]; w.Utilization != 0.93 || w.Status != "allowed_warning" || w.ResetInS <= 0 {
		t.Fatalf("live window must keep its numbers, got %+v", w)
	}
	if b.Overage != "rejected" || b.Note != "" {
		t.Fatalf("live reading must keep overage and carry no note, got overage=%q note=%q", b.Overage, b.Note)
	}
}

func TestBudgetVerdictNotBlindOnSecondsNewerTraffic(t *testing.T) {
	// 2026-12-04T21:09Z: a fresh headered record, then an MCP-proxy record 4s later —
	// that is normal traffic, not blindness.
	b := staleBudget()
	b.ObservedAt = "2026-12-04T21:09:47.692Z"
	b.Windows = map[string]budgetWindow{"7d": {Utilization: 0.08, Status: "allowed", ResetAt: "2026-12-07T07:00:00Z"}}
	now := time.Date(2026, 12, 4, 21, 9, 53, 0, time.UTC)
	budgetVerdict(b, "2026-12-04T21:09:51.847Z", now)
	if b.Blind || b.Note != "" {
		t.Fatalf("4s of newer non-headered traffic must not read blind: %+v", b)
	}
	// 31 minutes of newer traffic with nothing headered: blind
	budgetVerdict(b, "2026-12-04T21:41:00Z", now.Add(32*time.Minute))
	if !b.Blind {
		t.Fatalf("31m of headerless traffic after the last headered record must read blind: %+v", b)
	}
}

func TestGapExceeds(t *testing.T) {
	if gapExceeds("2026-12-04T21:09:47.692Z", "2026-12-04T21:09:51.847Z", 30*time.Minute) {
		t.Fatal("4s is not > 30m")
	}
	if !gapExceeds("2026-12-03T14:24:49.687Z", "2026-12-04T14:32:53.690Z", 30*time.Minute) {
		t.Fatal("24h is > 30m")
	}
	if gapExceeds("garbage", "2026-12-04T14:32:53.690Z", time.Second) {
		t.Fatal("unparsable never claims a gap")
	}
}

func TestBudgetVerdictObservedAfterResetIsLive(t *testing.T) {
	// a record observed AFTER its window's reset_at (header lag) is a live reading
	b := staleBudget()
	b.ObservedAt = "2026-12-03T17:10:30Z"
	now := time.Date(2026, 12, 3, 17, 20, 0, 0, time.UTC)
	budgetVerdict(b, "", now)
	if b.Expired || b.Windows["5h"].Status == "expired" {
		t.Fatalf("observation after reset must not expire: %+v", b)
	}
}

func TestBudgetVerdictNilSafe(t *testing.T) {
	if budgetVerdict(nil, "x", time.Now()) != nil {
		t.Fatal("nil in, nil out")
	}
}

func TestPlanTierFromConfig(t *testing.T) {
	cfg := []byte(`{"oauthAccount":{"accountUuid":"not-returned","emailAddress":"not-returned","organizationRateLimitTier":"default_claude_max_20x","userRateLimitTier":null},"oauthToken":"never-read"}`)
	if got := planTierFromConfig(cfg); got != "default_claude_max_20x" {
		t.Fatalf("tier = %q", got)
	}
	if got := planTierFromConfig([]byte(`{"oauthAccount":{"organizationRateLimitTier":"org","userRateLimitTier":"user"}}`)); got != "user" {
		t.Fatalf("user tier wins when set, got %q", got)
	}
	if got := planTierFromConfig([]byte(`not json`)); got != "" {
		t.Fatalf("garbage → empty, got %q", got)
	}
	if got := planTierFromConfig([]byte(`{}`)); got != "" {
		t.Fatalf("missing → empty, got %q", got)
	}
}
