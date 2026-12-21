package main

// The relay hop carries identity and respects posture (relay_actor.go). Pure
// cores first, then the peer side through an httptest server, then the hub-side
// roster gate — no tmux, no live peer. higgs #11113: the forwarded actor is NEVER
// the hub-side name, so no caller can ride the relay as a peer-local identity.

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestRelayActorHeader_AlwaysTheLabel(t *testing.T) {
	for hub, want := range map[string]string{"hubA": "relay/hubA", "  hubA  ": "relay/hubA", "": "relay/unknown", "  ": "relay/unknown"} {
		if got := relayActorHeader(hub); got != want {
			t.Errorf("relayActorHeader(%q) = %q, want %q", hub, got, want)
		}
	}
	if relayByHeader("  mind-a (00000000) fed-A %1 ") != "mind-a (00000000) fed-A %1" || relayByHeader("") != "" {
		t.Fatal("relayByHeader must trim and pass the caller through for the witness only")
	}
}

func TestRelayCallerAllowed_PeerSide(t *testing.T) {
	cases := []struct {
		actor    string
		loopback bool
		mode     string
		handled  bool
		foreign  bool
	}{
		{"relay/hubA", true, "drive", true, false}, // the operator at a remote cockpit, host consented
		{"relay/hubA", true, "view", true, true},   // pixels cross, input does not
		{"relay/hubA", true, "off", true, true},    // nothing crosses
		{"relay/hubA", true, "", true, true},       // unadvertised = fail closed
		{"relay/hubA", false, "drive", true, true}, // the label from the LAN is a stranger
		{"relay/unknown", true, "drive", true, false},
		{"%3", true, "drive", false, false}, // not a relay actor: the normal rails decide
		{"mind-a (00000000) fed-A %1", true, "drive", false, false},
		{"", true, "drive", false, false},
	}
	for _, c := range cases {
		h, f := relayCallerAllowed(c.actor, c.loopback, c.mode)
		if h != c.handled || f != c.foreign {
			t.Errorf("relayCallerAllowed(%q, loopback=%v, %q) = (%v,%v), want (%v,%v)", c.actor, c.loopback, c.mode, h, f, c.handled, c.foreign)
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

// Peer side: a pulled command arrives on the peer's loopback as the relay label
// — never the hub-side name — with the hub and the original caller as witness
// headers. A caller asserting a peer-local identity on the hub cannot ride it.
func TestRelayExecute_NeverForwardsTheName(t *testing.T) {
	type seen struct{ actor, relay, by, ctype, method string }
	var got []seen
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = append(got, seen{r.Header.Get("X-8-Actor"), r.Header.Get("X-8-Relay"), r.Header.Get("X-8-Relay-By"), r.Header.Get("Content-Type"), r.Method})
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer srv.Close()

	relayExecute(srv.URL, srv.Client(), relayCmd{ID: "1", Method: "post", Path: "/panes/send", Body: json.RawMessage(`{"panes":["%1"],"text":"x"}`), By: "%3", Hub: "hubA"})
	relayExecute(srv.URL, srv.Client(), relayCmd{ID: "2", Method: "get", Path: "/health", By: "mind-a (00000000) fed-A %1", Hub: "hubA"})
	relayExecute(srv.URL, srv.Client(), relayCmd{ID: "3", Method: "get", Path: "/health"})

	if len(got) != 3 {
		t.Fatalf("peer saw %d requests, want 3", len(got))
	}
	if got[0].actor != "relay/hubA" || got[0].by != "%3" || got[0].relay != "hubA" || got[0].ctype != "application/json" || got[0].method != "POST" {
		t.Fatalf("an asserted pane id must arrive as the relay label with the name in X-8-Relay-By only: %+v", got[0])
	}
	if got[1].actor != "relay/hubA" || got[1].by != "mind-a (00000000) fed-A %1" || got[1].method != "GET" {
		t.Fatalf("a declared hub caller must still arrive as the relay label: %+v", got[1])
	}
	if got[2].actor != "relay/unknown" || got[2].relay != "" || got[2].by != "" {
		t.Fatalf("no hub, no caller: label still never empty, no witness headers: %+v", got[2])
	}
}

// The peer's own identity rail never admits a relay label, with or without a
// peer-local pane or mind name appended — admission is relayCallerAllowed only.
func TestRelayLabel_IsForeignToHubActor(t *testing.T) {
	resolve := func(label string) string {
		if label == "mind-a" {
			return "00000000-0000-4000-8000-000000000001"
		}
		return ""
	}
	live := map[string]bool{"%3": true}
	uuids := map[string]bool{"00000000-0000-4000-8000-000000000001": true}
	for _, actor := range []string{"relay/hubA", "relay/unknown", "relay/hubA/%3", "relay/hubA/mind-a", "relay/hubA/00000000-0000-4000-8000-000000000001"} {
		if hubActor(actor, live, uuids, map[string]bool{}, resolve) {
			t.Fatalf("%q must never pass as a mind of this hub", actor)
		}
	}
	// and the very names it wraps DO pass, which is why they are never forwarded
	if !hubActor("%3", live, uuids, map[string]bool{}, resolve) || !hubActor("mind-a", live, uuids, map[string]bool{}, resolve) {
		t.Fatal("sanity: the raw peer-local names are minds here — forwarding them verbatim was the hole")
	}
}
