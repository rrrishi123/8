package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

// Frugal cockpit (ring #11347-#11357): the work feed must REACH the whole
// ledger without HOLDING it. ?since=<id> is the delta after the last id a
// client saw; ?before=<id> is the page behind the oldest item it shows. Both
// compose with limit=-N (newest N) and fields=, and `total` counts the cursor
// window before the limit cut. Before this, both were ignored and every
// refresh pulled the full ledger (7.2MB live, measured in #11355).
func TestWorkCursors(t *testing.T) {
	home := t.TempDir()
	isolateHome(t, home)
	if err := os.MkdirAll(filepath.Join(home, ".8"), 0o755); err != nil {
		t.Fatal(err)
	}
	var seed []workItem
	for i := int64(1); i <= 10; i++ {
		st := "done"
		if i > 7 {
			st = "todo"
		}
		seed = append(seed, workItem{ID: i, Text: "item", Status: st, By: "%6", TS: "2026-12-21T19:00:00Z", Kind: "task"})
	}
	writeWork(seed)
	c := newCollector(nil)

	get := func(q string) (ids []int64, total float64, n float64) {
		req := httptest.NewRequest(http.MethodGet, "/work"+q, nil)
		req.RemoteAddr = "127.0.0.1:4242"
		rec := httptest.NewRecorder()
		c.handleWork(rec, req)
		if rec.Code != 200 {
			t.Fatalf("GET /work%s: %d %s", q, rec.Code, rec.Body)
		}
		var m struct {
			N     float64           `json:"n"`
			Total float64           `json:"total"`
			Work  []json.RawMessage `json:"work"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &m); err != nil {
			t.Fatalf("GET /work%s: bad json: %v", q, err)
		}
		for _, raw := range m.Work {
			var it struct {
				ID int64 `json:"id"`
			}
			json.Unmarshal(raw, &it)
			ids = append(ids, it.ID)
		}
		return ids, m.Total, m.N
	}
	eq := func(name string, got, want []int64) {
		t.Helper()
		if len(got) != len(want) {
			t.Fatalf("%s: ids %v, want %v", name, got, want)
		}
		for i := range got {
			if got[i] != want[i] {
				t.Fatalf("%s: ids %v, want %v", name, got, want)
			}
		}
	}

	// bare GET keeps its shape: everything, oldest-first
	ids, total, _ := get("")
	eq("bare", ids, []int64{1, 2, 3, 4, 5, 6, 7, 8, 9, 10})
	if total != 10 {
		t.Fatalf("bare total %v", total)
	}
	// since = the delta (id > since), the 5s refresh
	ids, total, _ = get("?since=7")
	eq("since", ids, []int64{8, 9, 10})
	if total != 3 {
		t.Fatalf("since total %v, want 3 (the window, not the ledger)", total)
	}
	// since at the head = nothing new, an empty window not an error
	if ids, _, n := get("?since=10"); len(ids) != 0 || n != 0 {
		t.Fatalf("since=head: %v n=%v", ids, n)
	}
	// before = the page behind the oldest shown (id < before), newest-N of it via limit=-N
	ids, total, _ = get("?before=8&limit=-3")
	eq("before+tail", ids, []int64{5, 6, 7})
	if total != 7 {
		t.Fatalf("before total %v, want 7 (matched before the limit cut)", total)
	}
	// paging back from that page reaches the start — every item stays reachable
	ids, _, _ = get("?before=5&limit=-3")
	eq("page 2", ids, []int64{2, 3, 4})
	ids, _, _ = get("?before=2&limit=-3")
	eq("page 3", ids, []int64{1})
	// cursors compose with the existing filters and the projection
	ids, _, _ = get("?status=todo&since=8&fields=id,status")
	eq("since+status+fields", ids, []int64{9, 10})
	// a window: since and before together
	ids, _, _ = get("?since=3&before=7")
	eq("window", ids, []int64{4, 5, 6})
	// garbage or non-positive cursors are ignored, never an error
	ids, _, _ = get("?since=abc&before=0")
	eq("ignored", ids, []int64{1, 2, 3, 4, 5, 6, 7, 8, 9, 10})
}
