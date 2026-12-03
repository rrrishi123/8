package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// swap the package-level peer and limits maps for the test and restore after.
func isolateLimits(t *testing.T) {
	t.Helper()
	peerMu.Lock()
	prevPeers := peers
	peers = map[string]*peer{}
	peerMu.Unlock()
	limitsMu.Lock()
	prevLimits := limitsByHost
	limitsByHost = map[string]*limitsRec{}
	limitsMu.Unlock()
	t.Cleanup(func() {
		peerMu.Lock()
		peers = prevPeers
		peerMu.Unlock()
		limitsMu.Lock()
		limitsByHost = prevLimits
		limitsMu.Unlock()
	})
}

const goodLimits = `{"limits":{"provider":"grok","plan":"premium","observed_at":"2026-12-03T03:20:00+05:30",
  "windows":{"7d":{"utilization":0.224,"reset_at":"2026-12-08T15:37:00+05:30","shared":true}},
  "extra_credits_usd":0}}`

func TestLimitsParseAllowlistAndRules(t *testing.T) {
	rl, ok := parseReportedLimits(json.RawMessage(goodLimits))
	if !ok || rl.Provider != "grok" || rl.Plan != "premium" || rl.Windows["7d"].Utilization == nil || *rl.Windows["7d"].Utilization != 0.224 || !rl.Windows["7d"].Shared || rl.ExtraCreditsUSD == nil {
		t.Fatalf("good report must parse in full: ok=%v %+v", ok, rl)
	}
	// unknown keys are dropped, not carried: the shape has no field for them.
	leaky := `{"limits":{"provider":"grok","token":"sk-x-should-never-land","inbox_uuid":"9dd9a9c9","windows":{"7d":{"utilization":null}}}}`
	rl, ok = parseReportedLimits(json.RawMessage(leaky))
	if !ok {
		t.Fatal("unknown keys are dropped, not a violation")
	}
	b, _ := json.Marshal(rl)
	if strings.Contains(string(b), "sk-x") || strings.Contains(string(b), "9dd9a9c9") {
		t.Fatalf("unknown keys leaked through: %s", b)
	}
	if rl.Windows["7d"].Utilization != nil {
		t.Fatal("null utilization must stay null, never 0")
	}
	// violations drop the whole object
	bad := map[string]string{
		"utilization>1":      `{"limits":{"windows":{"7d":{"utilization":1.5}}}}`,
		"utilization<0":      `{"limits":{"windows":{"7d":{"utilization":-0.1}}}}`,
		"reset_at no offset": `{"limits":{"windows":{"7d":{"reset_at":"2026-12-08 15:37"}}}}`,
		"observed_at junk":   `{"limits":{"observed_at":"yesterday"}}`,
		"string too long":    `{"limits":{"plan":"` + strings.Repeat("p", limitsMaxStr+1) + `"}}`,
		"negative credits":   `{"limits":{"extra_credits_usd":-1}}`,
		"not an object":      `{"limits":[1,2,3]}`,
		"too big":            `{"limits":{"provider":"x","plan":"` + strings.Repeat("y", limitsMaxBytes) + `"}}`,
	}
	for name, in := range bad {
		if _, ok := parseReportedLimits(json.RawMessage(in)); ok {
			t.Errorf("%s: must be rejected", name)
		}
	}
	// absent is not a report
	for _, in := range []string{``, `{}`, `{"budget":{"claude_5h":0.1}}`, `{"limits":null}`} {
		if _, ok := parseReportedLimits(json.RawMessage(in)); ok {
			t.Errorf("absent limits %q must not parse as a report", in)
		}
	}
}

func TestLimitsIngestKeepsLastGood(t *testing.T) {
	isolateLimits(t)
	t0 := time.Date(2026, 12, 3, 8, 0, 0, 0, time.UTC)
	if !limitsIngest("box", "seer@box", json.RawMessage(goodLimits), t0) {
		t.Fatal("good report must ingest")
	}
	// an invalid follow-up and a beat without limits both leave the last good in place
	if limitsIngest("box", "seer@box", json.RawMessage(`{"limits":{"windows":{"7d":{"utilization":7}}}}`), t0.Add(time.Minute)) {
		t.Fatal("invalid report must not ingest")
	}
	if limitsIngest("box", "seer@box", json.RawMessage(`{"addr":"http://x"}`), t0.Add(2*time.Minute)) {
		t.Fatal("beat without limits must not ingest")
	}
	limitsMu.Lock()
	rec := limitsByHost["box"]
	limitsMu.Unlock()
	if rec == nil || !rec.ReceivedAt.Equal(t0) || rec.ReportedBy != "seer@box" || *rec.Windows["7d"].Utilization != 0.224 {
		t.Fatalf("last good must be kept with its original received_at: %+v", rec)
	}
}

func TestLimitsStatusLifecycle(t *testing.T) {
	rl, _ := parseReportedLimits(json.RawMessage(goodLimits))
	received := time.Date(2026, 12, 2, 21, 50, 12, 0, time.UTC)
	rec := &limitsRec{reportedLimits: rl, ReportedBy: "seer@box", ReceivedAt: received}

	// never: nothing held since start
	if v := limitsStatus(nil, false, received); v.Status != "never" || v.Utilization != nil || !v.DisplayOnly || v.Source != limitsSource {
		t.Fatalf("nil rec must read never: %+v", v)
	}
	// fresh: peer beating, 40s after receipt
	v := limitsStatus(rec, false, received.Add(40*time.Second))
	if v.Status != "fresh" || v.AgeS != 40 || v.Window != "7d" || v.Utilization == nil || *v.Utilization != 0.224 || v.ResetAt != "2026-12-08T15:37:00+05:30" || v.ReportedBy != "seer@box" {
		t.Fatalf("fresh row wrong: %+v", v)
	}
	if v.Windows["7d"].ResetInS <= 0 {
		t.Fatalf("reset_in_s must be computed from the hub clock: %+v", v.Windows["7d"])
	}
	// stale: beat stopped 11 minutes ago — last known figure kept, age shown
	v = limitsStatus(rec, true, received.Add(11*time.Minute))
	if v.Status != "stale" || v.Utilization == nil || *v.Utilization != 0.224 || v.AgeS != 660 || v.Note != "last known" {
		t.Fatalf("stale row wrong: %+v", v)
	}
	// expired: the window rolled over while silent — figure withdrawn (null)
	after := time.Date(2026, 12, 8, 10, 8, 0, 0, time.UTC) // 15:38 IST, one minute past reset
	v = limitsStatus(rec, true, after)
	if v.Status != "expired" || v.Utilization != nil || v.ResetAt == "" {
		t.Fatalf("expired row wrong: %+v", v)
	}
	// a fresh report RECEIVED after the reset describes the new window: not expired
	rec2 := &limitsRec{reportedLimits: rl, ReportedBy: "seer@box", ReceivedAt: after}
	if v := limitsStatus(rec2, false, after.Add(time.Second)); v.Status != "fresh" {
		t.Fatalf("report after reset must be fresh, got %+v", v)
	}
	// nothing gating is ever emitted
	b, _ := json.Marshal(v)
	for _, k := range []string{`"gated"`, `"phase"`, `"five_h_util"`, `"playlist_allowed"`} {
		if strings.Contains(string(b), k) {
			t.Errorf("display must not carry gating field %s: %s", k, b)
		}
	}
}

func TestLimitsRowsAcrossRosterAndReports(t *testing.T) {
	now := time.Date(2026, 12, 3, 8, 0, 0, 0, time.UTC)
	rl, _ := parseReportedLimits(json.RawMessage(goodLimits))
	rec := &limitsRec{reportedLimits: rl, ReceivedAt: now.Add(-time.Minute)}
	hosts := []limitsHost{
		{Host: "box", Stale: false, Rec: rec}, // beating + reported → fresh
		{Host: "lin", Stale: false, Rec: nil}, // beating, never reported → never
		{Host: "old", Stale: true, Rec: rec},  // pruned from /peers but once reported → stale
	}
	rows := limitsRows(hosts, now)
	if len(rows) != 3 {
		t.Fatalf("one row per host, got %d", len(rows))
	}
	by := map[string]watcherRow{}
	for _, r := range rows {
		by[r.Name] = r
	}
	if r := by["box"]; r.Kind != "peer" || r.State != "async" || !r.Live || r.Pane != "" || r.Limits == nil || r.Limits.Status != "fresh" {
		t.Errorf("box row wrong: %+v %+v", r, r.Limits)
	}
	if r := by["lin"]; !r.Live || r.Limits == nil || r.Limits.Status != "never" {
		t.Errorf("lin row wrong: %+v %+v", r, r.Limits)
	}
	if r := by["old"]; r.Live || r.Limits == nil || r.Limits.Status != "stale" {
		t.Errorf("old row wrong: %+v %+v", r, r.Limits)
	}
	// /budget providers: only reporters, and never over a measured provider
	prov := map[string]any{"claude": "measured", "box": "measured-too"}
	limitsProviders(hosts, now, prov)
	if prov["box"] != "measured-too" {
		t.Error("a measured provider must never be overwritten by a self-report")
	}
	if _, has := prov["lin"]; has {
		t.Error("a host that never reported has no provider entry")
	}
	if v, ok := prov["old"].(limitsView); !ok || v.Status != "stale" {
		t.Errorf("reporter must appear under its host name: %+v", prov["old"])
	}
}

// Over HTTP: a beat carrying extra.limits lands on /watchers and /budget; a later
// beat without limits (the budget-carrying sibling beater) does NOT refresh it.
func TestLimitsBeatToWatchersAndBudget(t *testing.T) {
	isolateLimits(t)
	t.Setenv("HOME", t.TempDir())
	c := newCollector(nil)
	post := func(body string) {
		req := httptest.NewRequest(http.MethodPost, "/peers", strings.NewReader(body))
		req.Header.Set("X-8-Actor", "seer@box")
		req.RemoteAddr = "127.0.0.1:5555"
		rr := httptest.NewRecorder()
		c.handlePeers(rr, req)
		if rr.Code != 200 {
			t.Fatalf("beat refused: %d %s", rr.Code, rr.Body.String())
		}
	}
	post(`{"host":"box","extra":` + goodLimits + `}`) // goodLimits is the whole extra object
	limitsMu.Lock()
	first := limitsByHost["box"]
	limitsMu.Unlock()
	if first == nil || first.ReportedBy != "seer@box" {
		t.Fatalf("beat must ingest limits with the actor header as reporter: %+v", first)
	}
	// sibling beater: same host, budget only. Must not touch the report's received_at.
	post(`{"host":"box","extra":{"budget":{"claude_5h":0.1}}}`)
	limitsMu.Lock()
	second := limitsByHost["box"]
	limitsMu.Unlock()
	if second == nil || !second.ReceivedAt.Equal(first.ReceivedAt) {
		t.Fatalf("a beat without limits must not refresh the report: %+v vs %+v", first, second)
	}

	rr := httptest.NewRecorder()
	c.handleWatchers(rr, httptest.NewRequest(http.MethodGet, "/watchers", nil))
	var wv struct {
		Watchers []watcherRow `json:"watchers"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &wv); err != nil {
		t.Fatal(err)
	}
	var row *watcherRow
	for i := range wv.Watchers {
		if wv.Watchers[i].Name == "box" {
			row = &wv.Watchers[i]
		}
	}
	if row == nil || row.Kind != "peer" || !row.Live || row.Limits == nil || row.Limits.Status != "fresh" || row.Limits.Utilization == nil || *row.Limits.Utilization != 0.224 {
		t.Fatalf("watchers must carry the peer row with fresh limits: %+v", row)
	}

	rr = httptest.NewRecorder()
	c.handleBudget(rr, httptest.NewRequest(http.MethodGet, "/budget", nil))
	var bv struct {
		Providers map[string]json.RawMessage `json:"providers"`
		Allowed   bool                       `json:"playlist_allowed"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &bv); err != nil {
		t.Fatal(err)
	}
	var pv limitsView
	if err := json.Unmarshal(bv.Providers["box"], &pv); err != nil || pv.Status != "fresh" || !pv.DisplayOnly {
		t.Fatalf("providers.box must be the self-reported view: %s", bv.Providers["box"])
	}
	if !bv.Allowed {
		t.Fatal("a self-report must never gate the playlist")
	}
}
