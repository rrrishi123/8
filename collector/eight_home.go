package main

// eight_home.go — ONE home for the witness's state (#10596 T-A, #10784).
//
// $HOME/.8 was hard-coded in 54 sites. Two collectors on one box (a second
// federation's hub in the fedB env, T-FB) would therefore SHARE the ledger,
// inbox, allowlist, wait files, manifest and stream taps — the split-brain
// philo measured at the file layer, and one that no identity change fixes.
// Every path now goes through eightHome()/eightPath(); EIGHT_HOME moves the
// whole state directory, default unchanged ($HOME/.8). The injected budget
// tap receives the stream dir at injection time (it runs in the MIND's
// process, whose env is not ours). scripts/*.sh honour the same variable.
// TestEightHomeIsolates greps this package for the literal so it cannot creep
// back in — the leak-guard spirit, applied to our own state.

import (
	"os"
	"path/filepath"
	"strings"
)

// eightHome — EIGHT_HOME, else $HOME/.8. Resolved at use (never at init) so a
// test that re-points HOME/EIGHT_HOME never writes into the real state.
func eightHome() string {
	if v := strings.TrimSpace(os.Getenv("EIGHT_HOME")); v != "" {
		return v
	}
	return os.ExpandEnv("$HOME/.8")
}

// eightPath — a path under the witness's home. rel may name a file, a dir or a
// glob pattern; Join cleans it, so callers that need a trailing slash add it.
func eightPath(rel string) string { return filepath.Join(eightHome(), rel) }
