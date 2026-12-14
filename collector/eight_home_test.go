package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// EIGHT_HOME moves the WHOLE state directory: every path helper lands under it
// and nothing is written to the default. The second half is source hygiene —
// the literal "$HOME/.8" must not creep back into this package.
func TestEightHomeIsolates(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home) // the default would be here…
	eh := filepath.Join(t.TempDir(), "state")
	t.Setenv("EIGHT_HOME", eh) // …but EIGHT_HOME wins
	t.Setenv("EIGHT_ALLOCATOR_ALLOWLIST", "")
	for name, p := range map[string]string{
		"workFile": workFile(), "inboxDir": inboxDir(), "allowlist": allowlistPath(),
		"socialSeen": socialSeenFile(), "nodes": nodesFile(), "stream": eightPath("stream"),
	} {
		if !strings.HasPrefix(p, eh+string(os.PathSeparator)) {
			t.Errorf("%s = %q, not under EIGHT_HOME %q", name, p, eh)
		}
	}
	if eightPath("stream")+"/" != eh+"/stream/" {
		t.Errorf("trailing-slash form broken: %q", eightPath("stream")+"/")
	}
	t.Setenv("EIGHT_HOME", "")
	if got := eightHome(); got != filepath.Join(home, ".8") {
		t.Errorf("default home = %q, want %q", got, filepath.Join(home, ".8"))
	}
	// source hygiene: no literal "$HOME/.8" outside eight_home.go
	files, _ := filepath.Glob("*.go")
	for _, f := range files {
		if f == "eight_home.go" || f == "eight_home_test.go" {
			continue
		}
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(b), `"$HOME/.8`) || strings.Contains(string(b), `'/.8/`) {
			t.Errorf("%s: literal home-dir path; use eightHome()/eightPath()", f)
		}
	}
}
