package main

// The relay hop carries identity and respects posture (relay_actor.go). Pure
// cores first, then the peer side through an httptest server, then the hub-side
// roster gate — no tmux, no live peer.

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestRelayActorHeader(t *testing.T) {
	cases := []struct{ by, hub, want string }{
		{"pmf (00000000) fed-A %1", "hubA", "pmf (00000000) fed-A %1"}, // a declared caller keeps its name
		{"  spaced  ", "hubA", "spaced"},
		{"", "hubA", "relay/hubA"}, // undeclared on the hub -> a label that is a mind of no hub
		{"", "", "relay/unknown"},  // no hub name either: still never empty
		{"", "  ", "relay/unknown"},
	}
	for _, c := range cases {
		if got := relayActorHeader(c.by, c.hub); got != c.want {
			t.Errorf("relayActorHeader(%q,%q) = %q, want %q", c.by, c.hub, got, c.want)
		}
	}
}

func TestRelayInputPath(t *testing.T) {
	for path, want := range map[string]bool{
		"/panes/send": true, "panes/send": true, "/panes/send?x=1": true,
		"/act": true, "/run": true,
		"/health": false, "/panes": false, "/manifest": false, "": false, "/panes/sendx": false,
	} {
		if got := relayInputPath(path); got != want {
			t.Errorf("relayInputPath(%q) = %v, want %v", path, got, want)
		}
	}
}

func TestRelayDriveVerdict_FailClosed(t *testing.T) {
	cases := []struct {
		extra string
		want  bool
	}{
		{`{"drive":"drive"}`, true},
		{`{"drive":"view"}`, false},
		{`{"drive":"off"}`, false},
		{`{"budget":{}}`, false}, // unadvertised: an older build never said drive=drive
		{``, false},
		{`not json`, false},
	}
	for _, c := range cases {
		ok, why := relayDriveVerdict(json.RawMessage(c.extra))
		if ok != c.want {
			t.Errorf("relayDriveVerdict(%s) = %v (%q), want %v", c.extra, ok, why, c.want)
		}
		if !ok && why == "" {
			t.Errorf("relayDriveVerdict(%s): a refusal must say why", c.extra)
		}
	}
}

func TestRelayDriveAllowed_Roster(t *testing.T) {
	host := "relay-actor-test-peer"
	peerMu.Lock()
	peers[host] = &peer{Host: host, Extra: json.RawMessage(`{"drive":"view"}`), lastBeat: time.Now()}
	peerMu.Unlock()
	t.Cleanup(func() { peerMu.Lock(); delete(peers, host); peerMu.Unlock() })

	if ok, why := relayDriveAllowed(host); ok || !strings.Contains(why, "view") {
		t.Fatalf("a view-only peer must not be typed into: ok=%v why=%q", ok, why)
	}
	if ok, why := relayDriveAllowed("no-such-peer"); ok || why == "" {
		t.Fatalf("an unknown host is refused with why: ok=%v why=%q", ok, why)
	}
	peerMu.Lock()
	peers[host].Extra = json.RawMessage(`{"drive":"drive"}`)
	peerMu.Unlock()
	if ok, why := relayDriveAllowed(host); !ok {
		t.Fatalf("a peer that advertised drive=drive may be typed into, got %q", why)
	}
}

// Peer side: a pulled command arrives on the peer's loopback WITH the hub-side
// actor (or the relay label) and the hub's name — never as an anonymous caller.
func TestRelayExecute_CarriesIdentity(t *testing.T) {
	type seen struct{ actor, relay, ctype, method string }
	var got []seen
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = append(got, seen{r.Header.Get("X-8-Actor"), r.Header.Get("X-8-Relay"), r.Header.Get("Content-Type"), r.Method})
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer srv.Close()

	relayExecute(srv.URL, srv.Client(), relayCmd{ID: "1", Method: "post", Path: "/panes/send", Body: json.RawMessage(`{"panes":["%1"],"text":"x"}`), By: "mind-a (00000000) fed-A %1", Hub: "hubA"})
	relayExecute(srv.URL, srv.Client(), relayCmd{ID: "2", Method: "get", Path: "/health", Hub: "hubA"})
	relayExecute(srv.URL, srv.Client(), relayCmd{ID: "3", Method: "get", Path: "/health"})

	if len(got) != 3 {
		t.Fatalf("peer saw %d requests, want 3", len(got))
	}
	if got[0].actor != "mind-a (00000000) fed-A %1" || got[0].relay != "hubA" || got[0].ctype != "application/json" || got[0].method != "POST" {
		t.Fatalf("declared caller not carried: %+v", got[0])
	}
	if got[1].actor != "relay/hubA" || got[1].relay != "hubA" || got[1].method != "GET" {
		t.Fatalf("undeclared hub caller must become relay/<hub>: %+v", got[1])
	}
	if got[2].actor != "relay/unknown" || got[2].relay != "" {
		t.Fatalf("no hub name: actor still never empty, no X-8-Relay: %+v", got[2])
	}
}

// The peer's own rail sees the relay label as FOREIGN: it is a mind of no hub.
func TestRelayLabel_IsForeignOnThePeer(t *testing.T) {
	resolve := func(string) string { return "" }
	for _, actor := range []string{"relay/hubA", "relay/unknown"} {
		if hubActor(actor, map[string]bool{"%1": true}, map[string]bool{}, map[string]bool{}, resolve) {
			t.Fatalf("%q must never pass as a mind of this hub", actor)
		}
	}
}
