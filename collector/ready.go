package main

// ready.go — LEVER (a), ring #11060 / #11080: READINESS ON ITS OWN DOOR.
//
// The supervisor (`collector watch`, up.go) decides life and death from one
// probe: GET /health within 2s, eight misses in a row = SIGTERM (#931). That
// probe shared the PUBLIC listener and the EXPENSIVE handler, so two things
// that have nothing to do with the collector's health could kill a healthy
// one (measured n>=2, Dec 16-17, ring #11005-#11034):
//
//   - the public listener's accept queue (backlog 128) pinned by a tailnet
//     flood of half-open connections -> loopback SYNs dropped -> the probe
//     never connects (7.8s client timeout on Darwin);
//   - /health re-reading and re-parsing the whole work.json (7MB, ~11k
//     records) on EVERY call, so a burst of callers piles up ~1GB of parses and
//     the probe's first byte arrives after the 2s bound.
//
// The fix is two halves, both required: (1) a SECOND listener that only
// loopback can reach — a unix socket under EIGHT_HOME, so a flood on the
// tailnet never touches it and two collectors on one host (:7070 under ~/.8,
// :7071 under ~/.8-work) never share it; (2) an O(1) answer on it — no broker
// list, no tmux, and a ledger verdict that is a stat unless the file changed
// (ledgerCorruptState, ledger.go). The watch probes this door first and falls
// back to the old TCP /health only when the door is absent (an older
// collector), so a new watch supervises an old binary and vice versa.
//
// The socket path is deterministic (eightPath("ready.sock")); EIGHT_READY_SOCK
// overrides it for tests and for an operator who needs a shorter path (unix
// socket paths are limited to ~104 bytes on Darwin).

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"os"
	"runtime"
	"strings"
	"time"
)

var readyStart = time.Now()

// readySockPath — where this collector's readiness door lives.
func readySockPath() string {
	if p := strings.TrimSpace(os.Getenv("EIGHT_READY_SOCK")); p != "" {
		return p
	}
	return eightPath("ready.sock")
}

// handleReady — O(1): nothing here touches tmux, the brokers or the network,
// and the ledger verdict is the MEMO (ledgerCorruptCached): this path never
// parses, not even once per ledger write — a stale memo is reported as such
// and refreshed in the background (pmf #11107).
func (c *collector) handleReady(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	lc, why, stale := ledgerCorruptCached()
	var corrupt any
	if lc {
		corrupt = why
	}
	_ = json.NewEncoder(w).Encode(map[string]any{
		"ready":          true,
		"build":          buildSHA,
		"uptime_s":       int(time.Since(readyStart).Seconds()),
		"ledger_corrupt": corrupt,
		"ledger_stale":   stale,
		"goroutines":     runtime.NumGoroutine(),
	})
}

// serveReady — open the door: a unix-socket HTTP listener serving /ready (and
// /health with the same O(1) answer, so a probe written against the old name
// still works). Mode 0600: the operator's own processes only. A stale socket
// file from a previous life is removed first; the listener runs until the
// process exits.
func (c *collector) serveReady(path string) error {
	_ = os.Remove(path)
	ln, err := net.Listen("unix", path)
	if err != nil {
		return err
	}
	_ = os.Chmod(path, 0o600)
	mux := http.NewServeMux()
	mux.HandleFunc("/ready", c.handleReady)
	mux.HandleFunc("/health", c.handleReady)
	srv := &http.Server{Handler: mux, ReadHeaderTimeout: 2 * time.Second, IdleTimeout: 30 * time.Second}
	go func() { _ = srv.Serve(ln) }()
	return nil
}

// unixClient — an HTTP client that dials one unix socket whatever the URL host says.
func unixClient(sock string, timeout time.Duration) *http.Client {
	return &http.Client{
		Timeout: timeout,
		Transport: &http.Transport{
			DialContext: func(_ context.Context, _, _ string) (net.Conn, error) {
				return net.DialTimeout("unix", sock, timeout)
			},
			DisableKeepAlives: true, // one probe = one connection; a fresh transport per tick must not pool (pmf #11107)
		},
	}
}
