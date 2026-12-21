package main

// fleet_panes_test.go — the AGGREGATOR organ for panes (#11371 (6)) pinned:
// the projection is bounded and visible about its cut; a beat that lacks the
// organ never erases a fresh one; /panes/fleet lists every host with ids that
// splitPaneHost reads back; a fake two-server tmux is the local lane.

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestProjectFleetPanes_BoundedAndVisibleAboutTheCut(t *testing.T) {
	rows := make([]fleetPane, 0, 300)
	for i := 299; i >= 0; i-- { // reverse order in: stable sort by id must put them in order
		rows = append(rows, fleetPane{ID: fmt.Sprintf("fedB/%%%04d", i), Cmd: "claude",
			Title: strings.Repeat("é", 100), UUID8: "00000000-0000-4000-8000-0000000000b2"})
	}
	at := time.Date(2026, 12, 21, 19, 0, 0, 0, time.UTC)
	o := projectFleetPanes(rows, fleetPanesMax, at)
	if o.Total != 300 {
		t.Fatalf("total must say how many the host really has: %d", o.Total)
	}
	if len(o.Panes) != fleetPanesMax {
		t.Fatalf("rows per beat = %d, want %d", len(o.Panes), fleetPanesMax)
	}
	if o.Panes[0].ID != "fedB/%0000" || o.Panes[fleetPanesMax-1].ID != fmt.Sprintf("fedB/%%%04d", fleetPanesMax-1) {
		t.Fatalf("stable order by id, first %q last %q", o.Panes[0].ID, o.Panes[fleetPanesMax-1].ID)
	}
	if n := len([]rune(o.Panes[0].Title)); n != fleetTitleMax {
		t.Fatalf("title cut to %d runes, got %d (rune-safe, not bytes)", fleetTitleMax, n)
	}
	if o.Panes[0].UUID8 != "00000000" {
		t.Fatalf("uuid travels as its 8-char prefix, got %q", o.Panes[0].UUID8)
	}
	if o.At != "2026-12-21T19:00:00Z" {
		t.Fatalf("at = %q", o.At)
	}
	if rows[0].ID != "fedB/%0299" {
		t.Fatal("projection must not reorder the caller's slice")
	}
	// unbounded (max 0) and an empty host are both well-formed
	if e := projectFleetPanes(nil, 0, at); e.Total != 0 || e.Panes == nil || len(e.Panes) != 0 {
		t.Fatalf("empty host organ = %+v", e)
	}
}

func TestPanesPopulated(t *testing.T) {
	cases := []struct {
		raw  string
		want bool
	}{
		{"", false},
		{"null", false},
		{"{}", false}, // a beater that does not know the organ
		{`{"budget":{}}`, false},
		{`{"total":0,"panes":[]}`, true}, // an EMPTY host is a fact, not a missing sensor
		{`{"total":3,"panes":[{"id":"%1"}]}`, true},
		{`not json`, false},
	}
	for _, c := range cases {
		if got := panesPopulated(json.RawMessage(c.raw)); got != c.want {
			t.Errorf("panesPopulated(%q) = %v, want %v", c.raw, got, c.want)
		}
	}
}

func TestFleetPanes_MergeCarryForwardAndQualifiedIds(t *testing.T) {
	isolateHome(t, t.TempDir())
	// the local lane: a fake tmux with two servers, so the test never reads this host
	dir := t.TempDir()
	script := filepath.Join(dir, "tmux-two")
	if err := os.WriteFile(script, []byte(twoServerTmux), 0o700); err != nil {
		t.Fatal(err)
	}
	oldBin := tmuxBin
	tmuxBin = func() string { return script }
	t.Cleanup(func() { tmuxBin = oldBin })
	withSockets(t, []tmuxSock{{Name: "a", Path: filepath.Join(dir, "sockA")}, {Name: "b", Path: filepath.Join(dir, "sockB")}})
	t.Setenv("PEER_HOST", "hubhost")

	peerMu.Lock()
	previous := peers
	peers = map[string]*peer{}
	peerMu.Unlock()
	t.Cleanup(func() {
		peerMu.Lock()
		peers = previous
		peerMu.Unlock()
	})
	c := newCollector(nil)

	post := func(body string) {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, "/peers", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.RemoteAddr = "127.0.0.1:40000"
		rec := httptest.NewRecorder()
		c.handlePeers(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("POST /peers %d: %s", rec.Code, rec.Body.String())
		}
	}
	fleet := func() map[string]fleetHost {
		t.Helper()
		rec := httptest.NewRecorder()
		c.handleFleetPanes(rec, httptest.NewRequest(http.MethodGet, "/panes/fleet", nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("GET /panes/fleet %d: %s", rec.Code, rec.Body.String())
		}
		var out struct {
			Hosts []fleetHost `json:"hosts"`
			N     int         `json:"n"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		if out.N != len(out.Hosts) || len(out.Hosts) == 0 || !out.Hosts[0].Local {
			t.Fatalf("this host first, n honest: %+v", out)
		}
		m := map[string]fleetHost{}
		for _, h := range out.Hosts {
			m[h.Host] = h
		}
		return m
	}

	// 1. a collector-shaped beat carries the organ (socket-qualified ids, as that host prints them)
	post(`{"host":"peerhost","manifest":{"total":1,"live":1,"tabs":[{"uid":1}]},` +
		`"extra":{"build":"b4867b9","budget":{"claude_5h":0.1}},` +
		`"panes":{"total":2,"at":"2026-12-21T19:00:00Z","panes":[` +
		`{"id":"fedB/%7","socket":"fedB","cmd":"claude","harness":"claude-code","state":"idle","canonical_name":"philo","uuid8":"7261eb6b"},` +
		`{"id":"%3","cmd":"codex","harness":"codex","state":"typing"}]}}`)
	m := fleet()
	local, ok := m["hubhost"]
	if !ok || !local.Local || !local.PanesOrgan || local.Total != 3 || len(local.Panes) != 3 {
		t.Fatalf("local lane from the fake two-server tmux: %+v", local)
	}
	if local.Panes[0].ID != "a/%1" || local.Panes[1].ID != "b/%2" || local.Panes[0].Harness != "claude-code" || local.Panes[1].Harness != "codex" {
		t.Fatalf("local rows keep this host's own spelling and harness: %+v", local.Panes)
	}
	ph, ok := m["peerhost"]
	if !ok || !ph.PanesOrgan || ph.Stale || ph.Total != 2 || len(ph.Panes) != 2 || ph.Build != "b4867b9" {
		t.Fatalf("remote lane: %+v", ph)
	}
	if ph.Proven || !local.Proven { // this test runs on a tokenless hub: remote lanes are UNVERIFIED, the local lane is its own tmux
		t.Fatalf("proven on a tokenless hub: remote=%v local=%v", ph.Proven, local.Proven)
	}
	if ph.Panes[0].ID != "peerhost/fedB/%7" || ph.Panes[1].ID != "peerhost/%3" {
		t.Fatalf("remote ids are host-qualified as listed: %+v", ph.Panes)
	}
	if ph.Panes[0].Canonical != "philo" || ph.Panes[0].UUID8 != "7261eb6b" || ph.Panes[0].Socket != "fedB" {
		t.Fatalf("remote row fields travel: %+v", ph.Panes[0])
	}
	// the ids drive through the existing host partition unchanged
	for _, want := range []struct{ id, host, pane string }{{"peerhost/fedB/%7", "peerhost", "%7"}, {"peerhost/%3", "peerhost", "%3"}} {
		host, pane, q := splitPaneHost(want.id)
		if !q || host != want.host || pane != want.pane {
			t.Fatalf("splitPaneHost(%q) = %q %q %v", want.id, host, pane, q)
		}
	}
	if ph.Addr == "" {
		t.Fatal("the host's own collector address rides on the lane, for the rows a cut leaves out")
	}

	// 2. a shell beater that predates the organ (budget only) must NOT erase a fresh organ
	post(`{"host":"peerhost","extra":{"build":"b4867b9","budget":{"claude_5h":0.2}}}`)
	ph = fleet()["peerhost"]
	if !ph.PanesOrgan || ph.Total != 2 || len(ph.Panes) != 2 {
		t.Fatalf("panes organ carried forward across a beat that lacked it: %+v", ph)
	}

	// 3. once the organ's own beat is older than peerStaleAfter, a bare beat ages it out —
	//    the HOST stays visible, labelled as having no organ (Invariant 0: shown, not hidden)
	peerMu.Lock()
	peers["peerhost"].panesAt = time.Now().Add(-peerStaleAfter - time.Second)
	peerMu.Unlock()
	post(`{"host":"peerhost","extra":{"budget":{"claude_5h":0.3}}}`)
	ph, ok = fleet()["peerhost"]
	if !ok || ph.PanesOrgan || ph.Total != 0 || len(ph.Panes) != 0 || ph.Panes == nil {
		t.Fatalf("aged-out organ: host still listed, organ false, panes empty not null: %+v", ph)
	}

	// 4. a host silent past peerStaleAfter shows stale=true; past peerDropAfter it is left out
	post(`{"host":"quiet","panes":{"total":0,"panes":[]}}`)
	peerMu.Lock()
	peers["quiet"].lastBeat = time.Now().Add(-peerStaleAfter - time.Second)
	peerMu.Unlock()
	q, ok := fleet()["quiet"]
	if !ok || !q.Stale || !q.PanesOrgan || q.AgeS < int(peerStaleAfter.Seconds()) {
		t.Fatalf("stale host stays visible and flagged: %+v", q)
	}
	peerMu.Lock()
	peers["quiet"].lastBeat = time.Now().Add(-peerDropAfter - time.Second)
	peerMu.Unlock()
	if _, ok := fleet()["quiet"]; ok {
		t.Fatal("a host dead past peerDropAfter is not rendered as a ghost")
	}
	peerMu.Lock()
	_, stillThere := peers["quiet"]
	peerMu.Unlock()
	if !stillThere {
		t.Fatal("/panes/fleet is a READ: it must not prune the roster (/peers does)")
	}

	// 5. the door is GET only
	rec := httptest.NewRecorder()
	c.handleFleetPanes(rec, httptest.NewRequest(http.MethodPost, "/panes/fleet", strings.NewReader("{}")))
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("POST /panes/fleet = %d", rec.Code)
	}
}

func TestPeerHeartbeat_CarriesPanesOrgan(t *testing.T) {
	isolateHome(t, t.TempDir())
	dir := t.TempDir()
	script := filepath.Join(dir, "tmux-two")
	if err := os.WriteFile(script, []byte(twoServerTmux), 0o700); err != nil {
		t.Fatal(err)
	}
	oldBin := tmuxBin
	tmuxBin = func() string { return script }
	t.Cleanup(func() { tmuxBin = oldBin })
	withSockets(t, []tmuxSock{{Name: "a", Path: filepath.Join(dir, "sockA")}, {Name: "b", Path: filepath.Join(dir, "sockB")}})
	c := newCollector(nil)
	p, err := c.peerHeartbeat("peerhost")
	if err != nil {
		t.Fatal(err)
	}
	if !panesPopulated(p.Panes) {
		t.Fatalf("a collector's beat carries the panes organ: %s", p.Panes)
	}
	var o fleetPanesOrgan
	if err := json.Unmarshal(p.Panes, &o); err != nil {
		t.Fatal(err)
	}
	if o.Total != 3 || len(o.Panes) != 3 || o.Panes[0].ID != "a/%1" || o.Panes[2].Cmd != "zsh" {
		t.Fatalf("beat organ = %+v", o)
	}
	for _, fp := range o.Panes { // the projection never carries a path or a full uuid off the host
		if strings.HasPrefix(fp.Title, "/") || len(fp.UUID8) > 8 {
			t.Fatalf("row leaks: %+v", fp)
		}
	}
}

// A lane is PROVEN only when the hub's token judged its beat (peers.go
// peer.Proven). The body cannot claim it: a beat that says "proven":true on a
// tokenless hub is still UNVERIFIED on /peers and on /panes/fleet; when the hub
// carries a token, auth() has judged every beat that reaches handlePeers, so
// the same beat is proven. The local lane is always proven (its own tmux).
func TestFleetPanes_ProvenFollowsTheHubTokenNotTheBody(t *testing.T) {
	isolateHome(t, t.TempDir())
	withSockets(t, []tmuxSock{{Name: "nosuch", Path: filepath.Join(t.TempDir(), "nosuch")}})
	oldAuth := hubAuthOn
	t.Cleanup(func() { hubAuthOn = oldAuth })
	peerMu.Lock()
	previous := peers
	peers = map[string]*peer{}
	peerMu.Unlock()
	t.Cleanup(func() {
		peerMu.Lock()
		peers = previous
		peerMu.Unlock()
	})
	c := newCollector(nil)
	beat := func() {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, "/peers", strings.NewReader(`{"host":"claimant","proven":true,"panes":{"total":1,"panes":[{"id":"%1","cmd":"claude"}]}}`))
		req.Header.Set("Content-Type", "application/json")
		req.RemoteAddr = "100.64.0.9:40000" // a tailnet-shaped source
		rec := httptest.NewRecorder()
		c.handlePeers(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("POST /peers %d: %s", rec.Code, rec.Body.String())
		}
	}
	read := func() (roster bool, lane bool, local bool) {
		t.Helper()
		rec := httptest.NewRecorder()
		c.handlePeers(rec, httptest.NewRequest(http.MethodGet, "/peers", nil))
		var r struct {
			Peers []struct {
				Host   string `json:"host"`
				Proven bool   `json:"proven"`
			} `json:"peers"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &r); err != nil || len(r.Peers) != 1 || r.Peers[0].Host != "claimant" {
			t.Fatalf("roster: %v %s", err, rec.Body.String())
		}
		rec = httptest.NewRecorder()
		c.handleFleetPanes(rec, httptest.NewRequest(http.MethodGet, "/panes/fleet", nil))
		var f struct {
			Hosts []fleetHost `json:"hosts"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &f); err != nil || len(f.Hosts) != 2 {
			t.Fatalf("fleet: %v %s", err, rec.Body.String())
		}
		for _, h := range f.Hosts {
			if h.Local {
				local = h.Proven
			} else {
				lane = h.Proven
			}
		}
		return r.Peers[0].Proven, lane, local
	}
	hubAuthOn = false // today's default: the claim in the body is ignored, the lane is UNVERIFIED
	beat()
	if roster, lane, local := read(); roster || lane || !local {
		t.Fatalf("tokenless hub: roster=%v lane=%v local=%v, want false false true", roster, lane, local)
	}
	hubAuthOn = true // a tokened hub: auth() judged the beat before it reached handlePeers
	beat()
	if roster, lane, local := read(); !roster || !lane || !local {
		t.Fatalf("tokened hub: roster=%v lane=%v local=%v, want true true true", roster, lane, local)
	}
}
