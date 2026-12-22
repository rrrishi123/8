package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// The retract door (DELETE /manifest) after the review of #115 (ledger
// #11509/#11510): refused off-box on a tokenless hub; a declared caller
// retracts only the intents declared under its own actor, whatever name the
// query carries; the undeclared loopback hand (the operator) retracts by name.
func TestManifestIntentDoor_OffBoxAndActorKeyed(t *testing.T) {
	oldAuth := hubAuthOn
	t.Cleanup(func() { hubAuthOn = oldAuth })
	hubAuthOn = false
	c := newCollector(nil)
	declare := func(actor, agent string) {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, "/manifest", strings.NewReader(`{"agent":"`+agent+`","why":"w"}`))
		req.RemoteAddr = "127.0.0.1:40000"
		if actor != "" {
			req.Header.Set("X-8-Actor", actor)
		}
		rr := httptest.NewRecorder()
		c.handleManifest(rr, req)
		if rr.Code != http.StatusOK {
			t.Fatalf("declare %q/%q: %d %s", actor, agent, rr.Code, rr.Body.String())
		}
	}
	del := func(remote, actor, query string) (int, map[string]any) {
		t.Helper()
		req := httptest.NewRequest(http.MethodDelete, "/manifest"+query, nil)
		req.RemoteAddr = remote
		if actor != "" {
			req.Header.Set("X-8-Actor", actor)
		}
		rr := httptest.NewRecorder()
		c.handleManifest(rr, req)
		var out map[string]any
		_ = json.Unmarshal(rr.Body.Bytes(), &out)
		return rr.Code, out
	}
	pending := func() []pendAttr {
		c.tmu.Lock()
		defer c.tmu.Unlock()
		return append([]pendAttr(nil), c.pendOpen...)
	}
	const mindA = "sibling-1 %82 (818c3f5e) fed-A"
	const mindB = "pmf (e125a3b2) fed-A %13"
	declare(mindA, "sibling-1 %82") // a declared mind, under its actor
	declare(mindB, "pmf")           // another
	declare("", "operator-hand")    // the undeclared operator at the cockpit
	if p := pending(); len(p) != 3 || p[0].Actor != mindA || p[1].Actor != mindB || p[2].Actor != "" {
		t.Fatalf("declarations record their actor: %+v", p)
	}

	// 1. off-box on a tokenless hub: refused, nothing retracted, even naming a real agent
	if code, out := del("100.64.0.9:40000", "", "?agent=pmf"); code != http.StatusForbidden || out["error"] != "rail:off-box-keyboard" {
		t.Fatalf("off-box stranger: %d %v", code, out)
	}
	if code, _ := del("100.64.0.9:40000", mindB, ""); code != http.StatusForbidden {
		t.Fatalf("off-box even with a declared actor header: %d", code)
	}
	if len(pending()) != 3 {
		t.Fatal("the stranger retracted something")
	}
	// 2. a declared caller naming ANOTHER mind's agent retracts nothing of theirs — only its own
	code, out := del("127.0.0.1:40000", mindA, "?agent=pmf")
	if code != http.StatusOK || int(out["retracted"].(float64)) != 1 || out["keyed_on"] != "actor" {
		t.Fatalf("declared caller is keyed on its actor, not the query: %d %v", code, out)
	}
	if p := pending(); len(p) != 2 || p[0].Actor != mindB || p[1].Agent != "operator-hand" {
		t.Fatalf("only sibling-1's own intent went: %+v", p)
	}
	// 3. the undeclared loopback hand retracts by name (the operator); an empty call is a 400
	if code, _ := del("127.0.0.1:40000", "", ""); code != http.StatusBadRequest {
		t.Fatalf("undeclared with no name: %d", code)
	}
	code, out = del("127.0.0.1:40000", "", "?agent=operator-hand")
	if code != http.StatusOK || int(out["retracted"].(float64)) != 1 || out["keyed_on"] != "agent" {
		t.Fatalf("operator by name: %d %v", code, out)
	}
	if p := pending(); len(p) != 1 || p[0].Actor != mindB {
		t.Fatalf("pmf's intent is the one left: %+v", p)
	}
	// 4. with a token on the hub the off-box rail stands down (auth() judged already)
	hubAuthOn = true
	if code, out := del("100.64.0.9:40000", mindB, ""); code != http.StatusOK || int(out["retracted"].(float64)) != 1 {
		t.Fatalf("tokened hub, declared caller off-box: %d %v", code, out)
	}
	if len(pending()) != 0 {
		t.Fatal("pmf retracted its own word")
	}
}

func TestRetractPendBy(t *testing.T) {
	pend := []pendAttr{{Agent: "x", Actor: "A"}, {Agent: "y", Actor: "B"}, {Agent: "x", Actor: ""}, {Agent: "z", Actor: "A"}}
	rest, n := retractPendBy(pend, "A", "y") // declared: by actor, the query name ignored
	if n != 2 || len(rest) != 2 || rest[0].Agent != "y" || rest[1].Agent != "x" {
		t.Fatalf("by actor: n=%d rest=%+v", n, rest)
	}
	rest, n = retractPendBy(pend, "", "x") // undeclared: by name
	if n != 2 || len(rest) != 2 || rest[0].Agent != "y" || rest[1].Agent != "z" {
		t.Fatalf("by name: n=%d rest=%+v", n, rest)
	}
	if _, n := retractPendBy(pend, "C", "x"); n != 0 {
		t.Fatal("a declared actor with no intents retracts nothing, whatever name it gives")
	}
	if len(pend) != 4 {
		t.Fatal("pure: the caller's slice is untouched")
	}
}
