package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// T11 (higgs #10509/#10535): POST /work answered {ok:true,id:0} for an UNWRITTEN
// body — a false SENT receipt. The write boundary must be truthful: a 2xx carries
// a real id and the tip moved; anything that inscribes nothing is a 4xx and the
// tip is unchanged. Every S2 receipt (ack.ref = ledger id) rests on this floor.
func TestWorkPostNeverAcksNothing(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	if err := os.MkdirAll(filepath.Join(home, ".8"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeWork([]workItem{{ID: 1, Text: "seed", Status: "todo", By: "%12", Kind: "task"}})
	c := newCollector(nil)
	post := func(body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/work", strings.NewReader(body))
		req.RemoteAddr = "127.0.0.1:4242"
		rec := httptest.NewRecorder()
		c.handleWork(rec, req)
		return rec
	}
	tip := func() int64 {
		b, _ := os.ReadFile(workFile())
		var items []workItem
		_ = json.Unmarshal(b, &items)
		return items[len(items)-1].ID
	}
	before := tip()
	for _, bad := range []string{``, `{bad json`, `{"text":"","by":"x"}`, `{"text":"   ","by":"x"}`, `{"id":999,"status":"done","by":"x"}`, `{"id":1}`} {
		rec := post(bad)
		if rec.Code != http.StatusBadRequest {
			t.Errorf("body %q: want 400, got %d body %s", bad, rec.Code, rec.Body.String())
		}
		if strings.Contains(rec.Body.String(), `"ok":true`) {
			t.Errorf("body %q: a false receipt escaped: %s", bad, rec.Body.String())
		}
		if tip() != before {
			t.Fatalf("body %q moved the tip %d -> %d", bad, before, tip())
		}
	}
	rec := post(`{"text":"a real act","by":"%12"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("valid post: want 200, got %d %s", rec.Code, rec.Body.String())
	}
	var out struct {
		OK bool  `json:"ok"`
		ID int64 `json:"id"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	if !out.OK || out.ID != before+1 || tip() != before+1 {
		t.Fatalf("valid post must carry the real new id and move the tip: %+v tip=%d", out, tip())
	}
}
