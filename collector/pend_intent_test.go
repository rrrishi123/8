package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// A declared open-intent expires (pendIntentTTL) and can be retracted by the
// agent that declared it (DELETE /manifest?agent=), so an intent that never
// opened cannot label the next tab anyone opens (ledger #11501/#11503).
func TestPendIntent_ExpiresAndRetracts(t *testing.T) {
	now := time.Date(2026, 12, 21, 23, 36, 34, 0, time.UTC)
	pend := []pendAttr{
		{Agent: "old-hand", Why: "an hour ago", At: now.Add(-time.Hour)},
		{Agent: "sibling-1 %82", Why: "stood down", At: now.Add(-pendIntentTTL - time.Second)},
		{Agent: "pmf", Why: "fresh", At: now.Add(-time.Minute)},
		{Agent: "sibling-1 %82", Why: "fresh too", At: now.Add(-2 * time.Second)},
	}
	kept := prunePend(pend, now)
	if len(kept) != 2 || kept[0].Agent != "pmf" || kept[1].Why != "fresh too" {
		t.Fatalf("prune keeps only the young, order kept: %+v", kept)
	}
	if len(pend) != 4 {
		t.Fatal("prune must not mutate the caller's slice")
	}
	rest, n := retractPend(kept, "sibling-1 %82")
	if n != 1 || len(rest) != 1 || rest[0].Agent != "pmf" {
		t.Fatalf("retract drops only that agent's intents: n=%d rest=%+v", n, rest)
	}
	if _, n := retractPend(rest, "nobody"); n != 0 {
		t.Fatal("retracting an unknown agent drops nothing")
	}
	// exactly at the TTL still counts; one second past does not
	edge := []pendAttr{{Agent: "a", At: now.Add(-pendIntentTTL)}, {Agent: "b", At: now.Add(-pendIntentTTL - time.Second)}}
	if k := prunePend(edge, now); len(k) != 1 || k[0].Agent != "a" {
		t.Fatalf("TTL edge: %+v", k)
	}
}

func TestManifestIntent_PostThenDeleteRetracts(t *testing.T) {
	c := newCollector(nil)
	post := func(agent, why string) map[string]any {
		t.Helper()
		rr := httptest.NewRecorder()
		c.handleManifest(rr, httptest.NewRequest(http.MethodPost, "/manifest", strings.NewReader(`{"agent":"`+agent+`","why":"`+why+`"}`)))
		if rr.Code != http.StatusOK {
			t.Fatalf("POST /manifest %d: %s", rr.Code, rr.Body.String())
		}
		var out map[string]any
		_ = json.Unmarshal(rr.Body.Bytes(), &out)
		return out
	}
	out := post("sibling-1 %82", "a benchmark tab that another hand then opened")
	if int(out["expires_in_s"].(float64)) != int(pendIntentTTL.Seconds()) {
		t.Fatalf("the reply names the expiry: %v", out)
	}
	post("pmf", "its own tab")
	c.tmu.Lock()
	n := len(c.pendOpen)
	c.tmu.Unlock()
	if n != 2 {
		t.Fatalf("two intents pending, got %d", n)
	}
	// DELETE without an agent is refused (the operator on loopback, undeclared — the
	// off-box rail and the actor key are pinned in pend_intent_door_test.go)
	rr := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodDelete, "/manifest", nil)
	req.RemoteAddr = "127.0.0.1:40000"
	c.handleManifest(rr, req)
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("DELETE without agent: %d", rr.Code)
	}
	// the agent retracts its own word; the other hand's intent stays
	rr = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodDelete, "/manifest?agent=sibling-1+%2582", nil)
	req.RemoteAddr = "127.0.0.1:40000"
	c.handleManifest(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("DELETE /manifest?agent= %d: %s", rr.Code, rr.Body.String())
	}
	var del struct {
		OK        bool `json:"ok"`
		Retracted int  `json:"retracted"`
		Pending   int  `json:"pending"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &del); err != nil || !del.OK || del.Retracted != 1 || del.Pending != 1 {
		t.Fatalf("retract reply: %s (%v)", rr.Body.String(), err)
	}
	c.tmu.Lock()
	left := append([]pendAttr(nil), c.pendOpen...)
	c.tmu.Unlock()
	if len(left) != 1 || left[0].Agent != "pmf" {
		t.Fatalf("pmf's intent must survive sibling-1's retraction: %+v", left)
	}
	// an expired intent is gone by the time the next POST looks
	c.tmu.Lock()
	c.pendOpen[0].At = time.Now().Add(-pendIntentTTL - time.Minute)
	c.tmu.Unlock()
	post("higgs", "a later tab")
	c.tmu.Lock()
	left = append([]pendAttr(nil), c.pendOpen...)
	c.tmu.Unlock()
	if len(left) != 1 || left[0].Agent != "higgs" {
		t.Fatalf("the stale intent was pruned on the next declaration: %+v", left)
	}
}
