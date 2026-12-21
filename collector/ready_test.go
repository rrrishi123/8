package main

// ready_test.go — lever (a): the readiness door is O(1) and loopback-only, the
// ledger verdict is a stat unless the file changed, and the watch's probe
// prefers the door and falls back to the old TCP /health.

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// shortSock — a unix socket path short enough for Darwin's ~104-byte limit
// (t.TempDir() paths are not).
func shortSock(t *testing.T) string {
	t.Helper()
	d, err := os.MkdirTemp("", "8r")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(d) })
	return filepath.Join(d, "r.sock")
}

func TestLedgerCorruptStateIsStatGated(t *testing.T) {
	isolateHome(t, t.TempDir())
	if err := os.MkdirAll(eightHome(), 0o755); err != nil {
		t.Fatal(err)
	}
	wf := workFile()
	ledgerCorruptReset()
	// corrupt on disk -> reported, parsed once
	if err := os.WriteFile(wf, []byte(`[{"id":1,`), 0o600); err != nil {
		t.Fatal(err)
	}
	if lc, why := ledgerCorruptState(); !lc || why == "" {
		t.Fatalf("corrupt file not reported: %v %q", lc, why)
	}
	n := ledgerCorruptParses()
	if n != 1 {
		t.Fatalf("parses after first call = %d, want 1", n)
	}
	// unchanged file -> no re-parse, same verdict
	for i := 0; i < 50; i++ {
		if lc, _ := ledgerCorruptState(); !lc {
			t.Fatalf("verdict flipped on an unchanged file")
		}
	}
	if ledgerCorruptParses() != 1 {
		t.Fatalf("unchanged file was re-parsed: %d", ledgerCorruptParses())
	}
	// repaired on disk (new size + mtime) -> disk truth wins, parsed once more
	if err := os.WriteFile(wf, []byte(`[{"id":1,"text":"ok"}]`), 0o600); err != nil {
		t.Fatal(err)
	}
	later := time.Now().Add(2 * time.Second)
	_ = os.Chtimes(wf, later, later)
	if lc, why := ledgerCorruptState(); lc {
		t.Fatalf("repaired file still reported corrupt: %q", why)
	}
	if ledgerCorruptParses() != 2 {
		t.Fatalf("repair not re-parsed exactly once: %d", ledgerCorruptParses())
	}
	// absent / empty file -> clean, never parsed
	ledgerCorruptReset()
	_ = os.Remove(wf)
	if lc, _ := ledgerCorruptState(); lc || ledgerCorruptParses() != 0 {
		t.Fatalf("absent file: lc=%v parses=%d", lc, ledgerCorruptParses())
	}
}

func TestHandleReadyIsO1JSON(t *testing.T) {
	isolateHome(t, t.TempDir())
	c := &collector{}
	rec := httptest.NewRecorder()
	c.handleReady(rec, httptest.NewRequest(http.MethodGet, "/ready", nil))
	if rec.Code != 200 {
		t.Fatalf("code %d", rec.Code)
	}
	var m map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &m); err != nil {
		t.Fatalf("not JSON: %v", err)
	}
	if m["ready"] != true {
		t.Fatalf("ready != true: %v", m)
	}
	for _, k := range []string{"build", "uptime_s", "ledger_corrupt", "goroutines"} {
		if _, ok := m[k]; !ok {
			t.Fatalf("missing %s: %v", k, m)
		}
	}
}

func TestServeReadyUnixAndProbeFallback(t *testing.T) {
	isolateHome(t, t.TempDir())
	sock := shortSock(t)
	t.Setenv("EIGHT_READY_SOCK", sock)
	if readySockPath("127.0.0.1:7070") != sock {
		t.Fatalf("EIGHT_READY_SOCK not honoured: %s", readySockPath("127.0.0.1:7070"))
	}
	c := &collector{}
	if err := c.serveReady(sock); err != nil {
		t.Fatalf("serveReady: %v", err)
	}
	// the door answers /ready and /health over the socket, 0600
	cl := unixClient(sock, 2*time.Second)
	for _, p := range []string{"/ready", "/health"} {
		resp, err := cl.Get("http://ready" + p)
		if err != nil {
			t.Fatalf("GET %s over unix: %v", p, err)
		}
		resp.Body.Close()
		if resp.StatusCode != 200 {
			t.Fatalf("%s -> %d", p, resp.StatusCode)
		}
	}
	if fi, err := os.Stat(sock); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("socket mode: %v %v", fi, err)
	}
	// the watch's probe prefers the door ...
	ready, how, _ := readyProbe("127.0.0.1:1") // TCP side unreachable on purpose
	if !ready || how != "unix" {
		t.Fatalf("probe via door: ready=%v how=%s", ready, how)
	}
	// ... and falls back to TCP /health when the door is absent (an old collector)
	tcp := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/health" {
			w.WriteHeader(200)
			return
		}
		w.WriteHeader(404)
	}))
	defer tcp.Close()
	_ = os.Remove(sock)
	ready, how, _ = readyProbe(tcp.Listener.Addr().String())
	if !ready || how != "tcp" {
		t.Fatalf("probe via tcp fallback: ready=%v how=%s", ready, how)
	}
	// neither -> unready, and the reason names the failure
	ready, how, _ = readyProbe("127.0.0.1:1")
	if ready || how == "" {
		t.Fatalf("expected unready with a reason, got ready=%v how=%q", ready, how)
	}
}

// serveReady on an unusable path reports the error instead of dying: the main
// listener must never depend on the door.
func TestServeReadyBadPathIsAnError(t *testing.T) {
	c := &collector{}
	if err := c.serveReady(filepath.Join(t.TempDir(), "no", "such", "dir", "r.sock")); err == nil {
		t.Fatalf("expected an error for an unusable socket path")
	}
}

// The probe path NEVER parses (pmf #11107): after a ledger write, /ready
// reports the memo as stale and a background refresh brings it current; the
// synchronous call itself does not parse.
func TestHandleReadyNeverParsesOnTheProbePath(t *testing.T) {
	isolateHome(t, t.TempDir())
	if err := os.MkdirAll(eightHome(), 0o755); err != nil {
		t.Fatal(err)
	}
	ledgerCorruptReset()
	if err := os.WriteFile(workFile(), []byte(`[{"id":1,`), 0o600); err != nil {
		t.Fatal(err)
	}
	c := &collector{}
	rec := httptest.NewRecorder()
	c.handleReady(rec, httptest.NewRequest(http.MethodGet, "/ready", nil))
	var m map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &m); err != nil {
		t.Fatal(err)
	}
	if m["ledger_stale"] != true {
		t.Fatalf("first read after a write must be stale: %v", m)
	}
	// the background refresh lands; the next read is current and reports the corruption
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) && ledgerCorruptParses() < 1 {
		time.Sleep(10 * time.Millisecond)
	}
	if ledgerCorruptParses() != 1 {
		t.Fatalf("background refresh did not parse exactly once: %d", ledgerCorruptParses())
	}
	rec = httptest.NewRecorder()
	c.handleReady(rec, httptest.NewRequest(http.MethodGet, "/ready", nil))
	if err := json.Unmarshal(rec.Body.Bytes(), &m); err != nil {
		t.Fatal(err)
	}
	if m["ledger_stale"] != false || m["ledger_corrupt"] == nil {
		t.Fatalf("second read must be current and corrupt: %v", m)
	}
	// repeated reads of an unchanged file never parse again
	for i := 0; i < 20; i++ {
		c.handleReady(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/ready", nil))
	}
	if ledgerCorruptParses() != 1 {
		t.Fatalf("unchanged file re-parsed from the probe path: %d", ledgerCorruptParses())
	}
}

// The door is keyed by EIGHT_HOME AND the listen port (sibling-1 #11140): two
// collectors under one home (the :7199 fleet-ci smoke beside the :7070 hub)
// get two doors, and the watch probes the door of the address it supervises,
// so the smoke can never answer for a dead hub.
func TestReadySockPathKeyedByListen(t *testing.T) {
	isolateHome(t, t.TempDir())
	t.Setenv("EIGHT_READY_SOCK", "")
	hub, smoke := readySockPath(":7070"), readySockPath("127.0.0.1:7199")
	if hub == smoke {
		t.Fatalf("two listen addrs share one door: %s", hub)
	}
	if filepath.Base(hub) != "ready-7070.sock" || filepath.Base(smoke) != "ready-7199.sock" {
		t.Fatalf("door names: %s %s", hub, smoke)
	}
	if filepath.Dir(hub) != eightHome() {
		t.Fatalf("door not under EIGHT_HOME: %s", hub)
	}
	// ":7070" and "127.0.0.1:7070" (how the watch spells the same collector) agree
	if readySockPath(":7070") != readySockPath("127.0.0.1:7070") {
		t.Fatalf("listen and probe spellings disagree")
	}
	if readySockPath("") == "" || filepath.Base(readySockPath("")) != "ready-7070.sock" {
		t.Fatalf("empty listen must fall back to the default port's door")
	}
}
