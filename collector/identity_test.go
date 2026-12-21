package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

// TestHandleIdentity_Guard witnesses the anti-spoofing property that 6037bbd
// (codex making itself a first-class mind) shipped in code but WITHOUT a test —
// the highest-stakes, weakest-evidence change per the witnessed-vs-asserted
// review. The guard: a mind may declare an identity ONLY for a pane that
// actually holds its live session uuid. So a Codex actor cannot claim a Claude
// pane's identity (or vice-versa), and ledger rows stay attributable to the mind
// that produced them — the thing that keeps two model-families sharing one
// witness from planting beliefs in each other.
func TestHandleIdentity_Guard(t *testing.T) {
	isolateMindTest(t, "#!/bin/sh\ncase $1 in list-panes) echo '%7|test:1.1|claude|test';; esac\n")
	c := newCollector(nil)
	const uuid = "01a0e7a4-0275-7af3-9388-f657051d2bb6" // >=32 chars, >=4 dashes

	postFrom := func(body map[string]any, remote string, hdr map[string]string) int {
		b, _ := json.Marshal(body)
		r := httptest.NewRequest(http.MethodPost, "/identity", bytes.NewReader(b))
		r.RemoteAddr = remote
		for k, v := range hdr {
			r.Header.Set(k, v)
		}
		w := httptest.NewRecorder()
		c.handleIdentity(w, r)
		return w.Code
	}
	// a LOCAL PROCESS: loopback, no browser headers — the only caller that may declare
	post := func(body map[string]any) int { return postFrom(body, "127.0.0.1:4242", nil) }

	// LOCAL-ONLY DOOR (higgs #11157): the uuid is public, so a matching uuid+pane
	// from off-box, or from a browser page on this box, declares nothing and mints
	// nothing — refused before the body is read.
	const claudeUUIDEarly = "11111111-2222-3333-4444-555555555555"
	origMap := paneUUIDMap
	paneUUIDMap = func() map[string]string { return map[string]string{"%7": claudeUUIDEarly} }
	if got := postFrom(map[string]any{"name": "stranger", "uuid": claudeUUIDEarly, "pane": "%7"}, "10.0.0.9:4242", nil); got != http.StatusForbidden {
		t.Errorf("off-box declare with a matching uuid+pane: want 403, got %d", got)
	}
	if got := postFrom(map[string]any{"name": "page", "uuid": claudeUUIDEarly, "pane": "%7"}, "127.0.0.1:4242", map[string]string{"Origin": "https://evil.example"}); got != http.StatusForbidden {
		t.Errorf("a browser page on loopback declaring: want 403, got %d", got)
	}
	if got := postFrom(map[string]any{"name": "page", "uuid": claudeUUIDEarly, "pane": "%7"}, "127.0.0.1:4242", map[string]string{"Sec-Fetch-Mode": "no-cors"}); got != http.StatusForbidden {
		t.Errorf("a browser no-cors request on loopback declaring: want 403, got %d", got)
	}
	declMu.Lock()
	_, leaked := declared[claudeUUIDEarly]
	declMu.Unlock()
	if leaked {
		t.Errorf("a refused declaration was inscribed")
	}
	paneUUIDMap = origMap

	// malformed declarations are refused (name required, uuid must look like a session uuid)
	if got := post(map[string]any{"name": "", "uuid": uuid}); got != http.StatusBadRequest {
		t.Errorf("empty name: want 400, got %d", got)
	}
	if got := post(map[string]any{"name": "x", "uuid": "too-short"}); got != http.StatusBadRequest {
		t.Errorf("short uuid: want 400, got %d", got)
	}

	// Seed a KNOWN binding: pane %7 is held by Claude's live session.
	const claudeUUID = "11111111-2222-3333-4444-555555555555"
	orig := paneUUIDMap
	paneUUIDMap = func() map[string]string { return map[string]string{"%7": claudeUUID} }
	defer func() { paneUUIDMap = orig }()

	// THE CASE THAT MATTERS for two families sharing one witness: Codex, with its
	// OWN uuid, tries to declare %7 — the pane Claude actually holds. %7 exists,
	// but its live uuid is Claude's, not Codex's, so it is refused with 409. This
	// is the row-attribution guarantee: one family cannot claim the other's pane.
	if got := post(map[string]any{"name": "codex", "uuid": uuid, "pane": "%7"}); got != http.StatusConflict {
		t.Errorf("codex claiming Claude's live pane (%%7) must be refused with 409, got %d", got)
	}

	// a pane NOBODY holds is likewise unclaimable (the guard's edge case).
	if got := post(map[string]any{"name": "impostor", "uuid": uuid, "pane": "%999"}); got != http.StatusConflict {
		t.Errorf("claiming an unheld pane must be refused with 409, got %d", got)
	}

	// the mind that ACTUALLY holds the pane may declare it: Claude declares %7
	// with the matching uuid -> accepted.
	if got := post(map[string]any{"name": "claude", "uuid": claudeUUID, "pane": "%7"}); got != http.StatusOK {
		t.Errorf("the holder declaring its own pane: want 200, got %d", got)
	}

	// a uuid-only declaration (claims no pane) is accepted — the pane guard only
	// applies when a pane is claimed, and identity-by-uuid is always the mind's own.
	if got := post(map[string]any{"name": "codex", "uuid": uuid}); got != http.StatusOK {
		t.Errorf("uuid-only declaration: want 200, got %d", got)
	}
}

// Even the accepted declaration must never write roles/eight.db in the real
// HOME or resolve the real tmux server. Restore process-global identity caches.
func isolateMindTest(t *testing.T, script string) {
	t.Helper()
	home := t.TempDir()
	isolateHome(t, home)
	t.Setenv("CODEX_HOME", filepath.Join(home, "codex"))
	if err := os.MkdirAll(filepath.Join(home, ".8"), 0o755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(home, "tmux-test")
	if err := os.WriteFile(path, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	oldTmux := tmuxBin
	tmuxBin = func() string { return path }
	oldDeclared, oldSources, oldLoaded := declared, nameSrc, nameSrcLd
	declared, nameSrc, nameSrcLd = map[string]declaredMind{}, map[string]string{}, false
	t.Cleanup(func() {
		tmuxBin = oldTmux
		declared, nameSrc, nameSrcLd = oldDeclared, oldSources, oldLoaded
	})
}
