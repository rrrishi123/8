package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// The SECOND door to a peer's keyboard (higgs, ledger #11455): POST /relay?peer=
// queues a write the peer runs on its own loopback. It must ask the same question
// handlePanesSend's remote loop asks — was this peer's beat judged by the hub's
// token? — and refuse an unproven peer without the operator's word.
func TestRelayDoor_UnprovenPeerNeedsTheWord(t *testing.T) {
	isolateHome(t, t.TempDir())
	peerMu.Lock()
	previous := peers
	peers = map[string]*peer{
		"proven-host":   {Host: "proven-host", Proven: true, Extra: json.RawMessage(`{"drive":"drive"}`), lastBeat: time.Now()},
		"unproven-host": {Host: "unproven-host", Proven: false, Extra: json.RawMessage(`{"drive":"drive"}`), lastBeat: time.Now()},
	}
	peerMu.Unlock()
	t.Cleanup(func() {
		peerMu.Lock()
		peers = previous
		peerMu.Unlock()
		relayDrain("proven-host")
		relayDrain("unproven-host")
	})
	c := newCollector(nil)
	post := func(host, body string) (int, map[string]any) {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, "/relay?peer="+host, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.RemoteAddr = "127.0.0.1:40000" // the operator on loopback, undeclared — admitted by hubCallerForeign
		rec := httptest.NewRecorder()
		c.handleRelay(rec, req)
		var out map[string]any
		_ = json.Unmarshal(rec.Body.Bytes(), &out)
		return rec.Code, out
	}
	write := `{"method":"post","path":"/panes/send","body":{"panes":["%999999"],"text":"hello"}}`

	// an unproven peer, no word: refused, with the why a card can show
	code, out := post("unproven-host", write)
	if code != http.StatusForbidden || out["error"] != "rail:unproven-peer" || !strings.Contains(out["why"].(string), "UNVERIFIED") {
		t.Fatalf("unproven peer without the word: %d %v", code, out)
	}
	if len(relayDrain("unproven-host")) != 0 {
		t.Fatal("a refused write must leave nothing on the peer's queue")
	}
	// the wrong word is no word
	if code, out := post("unproven-host", `{"method":"post","path":"/panes/send","confirm":"yes","body":{}}`); code != http.StatusForbidden {
		t.Fatalf("wrong word: %d %v", code, out)
	}
	// the operator's exact word: queued, and the word itself does not ride to the peer
	code, out = post("unproven-host", `{"method":"post","path":"/panes/send","confirm":"unproven","body":{"panes":["%999999"],"text":"hello"}}`)
	if code != http.StatusOK || out["ok"] != true {
		t.Fatalf("unproven peer with the word: %d %v", code, out)
	}
	q := relayDrain("unproven-host")
	if len(q) != 1 || q[0].Path != "/panes/send" || q[0].Confirm != "" {
		t.Fatalf("queued command: %+v", q)
	}
	// a proven peer: silent rail
	if code, out := post("proven-host", write); code != http.StatusOK {
		t.Fatalf("proven peer: %d %v", code, out)
	}
	if len(relayDrain("proven-host")) != 1 {
		t.Fatal("the proven peer's write was queued")
	}
	// a READ to an unproven peer is untouched: the rail is a write rail
	if code, out := post("unproven-host", `{"method":"get","path":"/health"}`); code != http.StatusOK {
		t.Fatalf("read to an unproven peer: %d %v", code, out)
	}
	relayDrain("unproven-host")
}
