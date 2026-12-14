package main

import (
	"path/filepath"
	"testing"
)

// The hub's config root follows ITS process env: CLAUDE_CONFIG_DIR when set
// (T-FB's :7071 runs with ~/.claude-work), else $HOME/.claude — never a
// hard-coded account A root (higgs #10913, pmf #10914).
func TestConfigDirResolve(t *testing.T) {
	if got := configDirResolve("", "/h"); got != filepath.Join("/h", ".claude") {
		t.Fatalf("unset: %q", got)
	}
	if got := configDirResolve("/h/.claude-work", "/h"); got != "/h/.claude-work" {
		t.Fatalf("set: %q", got)
	}
}

func TestClaudePathFollowsEnv(t *testing.T) {
	home := isolateHome(t, t.TempDir())
	if got := claudePath("sessions"); got != filepath.Join(home, ".claude", "sessions") {
		t.Fatalf("default root: %q", got)
	}
	work := filepath.Join(home, ".claude-work")
	t.Setenv("CLAUDE_CONFIG_DIR", work)
	if got := claudePath("projects"); got != filepath.Join(work, "projects") {
		t.Fatalf("env root: %q", got)
	}
	// sessionIDFor reads under the same root: a fed-B session file is found
	// by the fed-B hub and invisible to a hub on the default root.
	if sessionIDFor("4242") != "" {
		t.Fatal("no file yet")
	}
}
