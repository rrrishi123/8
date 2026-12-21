package main

import (
	"strings"
	"testing"
	"time"
)

// rail:unproven-peer — typing is queued for a peer only when its last beat was
// judged by the hub's token, or when the operator confirmed with the exact word.
func TestRelayProvenAllowed_Roster(t *testing.T) {
	peerMu.Lock()
	previous := peers
	peers = map[string]*peer{
		"proven-host":   {Host: "proven-host", Proven: true, lastBeat: time.Now()},
		"unproven-host": {Host: "unproven-host", Proven: false, lastBeat: time.Now()},
	}
	peerMu.Unlock()
	t.Cleanup(func() {
		peerMu.Lock()
		peers = previous
		peerMu.Unlock()
	})
	cases := []struct {
		host, confirm string
		want          bool
	}{
		{"proven-host", "", true},           // judged by the token: silent rail
		{"proven-host", "unproven", true},   // a confirm on a proven peer is harmless
		{"unproven-host", "", false},        // UNVERIFIED lane, no word from the operator
		{"unproven-host", "yes", false},     // the word must be exact
		{"unproven-host", "true", false},    // a stray boolean-ish value is not the operator's decision
		{"unproven-host", "unproven", true}, // the operator saw the label and said so
		{"unproven-host", " unproven ", true},
		{"nobody", "", true}, // unknown host: the relay's own gates and the peer's rails judge next, as today
	}
	for _, c := range cases {
		ok, why := relayProvenAllowed(c.host, c.confirm)
		if ok != c.want {
			t.Errorf("relayProvenAllowed(%q, %q) = %v (%s), want %v", c.host, c.confirm, ok, why, c.want)
		}
		if !ok && !strings.Contains(why, "UNVERIFIED") {
			t.Errorf("a denial must say the lane is UNVERIFIED so a card can show it: %q", why)
		}
		if ok && why != "" {
			t.Errorf("an allowance carries no reason: %q", why)
		}
	}
}
