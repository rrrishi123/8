package main

import (
	"os"
	"path/filepath"
	"strings"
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

// Own root first, default root as fallback (pmf #10917): a session file under
// $HOME/.claude is still found by a hub on account B when B has none, and a
// file under B's root is found by B and NOT by a hub on the default root.
func TestSessionIDForRootsAndFallback(t *testing.T) {
	home := isolateHome(t, t.TempDir())
	def := filepath.Join(home, ".claude", "sessions")
	work := filepath.Join(home, ".claude-work")
	os.MkdirAll(def, 0o755)
	os.MkdirAll(filepath.Join(work, "sessions"), 0o755)
	os.WriteFile(filepath.Join(def, "100.json"), []byte(`{"pid":100,"sessionId":"00000000-0000-4000-8000-000000000100"}`), 0o644)
	os.WriteFile(filepath.Join(work, "sessions", "200.json"), []byte(`{"pid":200,"sessionId":"00000000-0000-4000-8000-000000000200"}`), 0o644)
	// default-root hub: sees A's file, not B's
	if sessionIDFor("100") != "00000000-0000-4000-8000-000000000100" || sessionIDFor("200") != "" {
		t.Fatalf("default root: %q %q", sessionIDFor("100"), sessionIDFor("200"))
	}
	// account-B hub: own root first (200), falls back to the default root (100)
	t.Setenv("CLAUDE_CONFIG_DIR", work)
	if got := claudeRoots(); len(got) != 2 || got[0] != work {
		t.Fatalf("roots: %v", got)
	}
	if sessionIDFor("200") != "00000000-0000-4000-8000-000000000200" {
		t.Fatalf("own root: %q", sessionIDFor("200"))
	}
	if sessionIDFor("100") != "00000000-0000-4000-8000-000000000100" {
		t.Fatalf("fallback: %q", sessionIDFor("100"))
	}
}

// uuid-keyed lookups NEVER fall back across roots (sibling-1 #10920): a ring
// twin shares its uuid with the account-A copy, so the other root's hit is the
// other twin's transcript. Two roots each holding <uuid>.jsonl: the hub's own
// root wins and the other is never returned; when the own root lacks it, the
// answer is nothing — not the other twin.
func TestTranscriptLookupOwnRootOnly(t *testing.T) {
	home := isolateHome(t, t.TempDir())
	work := filepath.Join(home, ".claude-work")
	const shared = "00000000-0000-4000-8000-000000000300"
	const aOnly = "00000000-0000-4000-8000-000000000301"
	for _, root := range []string{filepath.Join(home, ".claude"), work} {
		pd := filepath.Join(root, "projects", "-x")
		os.MkdirAll(pd, 0o755)
		os.WriteFile(filepath.Join(pd, shared+".jsonl"), []byte("{}\n"), 0o644)
	}
	os.WriteFile(filepath.Join(home, ".claude", "projects", "-x", aOnly+".jsonl"), []byte("{}\n"), 0o644)
	canonWork, _ := filepath.EvalSymlinks(work) // candidates are symlink-resolved (canonicalUnique)
	canonHome, _ := filepath.EvalSymlinks(home)
	// account-B hub: own root's copy, and only it
	t.Setenv("CLAUDE_CONFIG_DIR", work)
	c := jsonlCandidatesForUUID(shared)
	if len(c) != 1 || !strings.HasPrefix(c[0], canonWork) {
		t.Fatalf("B hub, shared uuid: %v", c)
	}
	if c := jsonlCandidatesForUUID(aOnly); len(c) != 0 {
		t.Fatalf("B hub fell back to A's twin: %v", c)
	}
	// default-root hub: A's copy, never B's
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	c = jsonlCandidatesForUUID(shared)
	if len(c) != 1 || !strings.HasPrefix(c[0], filepath.Join(canonHome, ".claude")) {
		t.Fatalf("A hub, shared uuid: %v", c)
	}
}

// Source hygiene (same rule as TestEightHomeIsolates): no literal account-A
// root outside claude_config.go — every read goes through claudePath(s).
func TestNoLiteralClaudeRoot(t *testing.T) {
	files, _ := filepath.Glob("*.go")
	for _, f := range files {
		if f == "claude_config.go" || strings.HasSuffix(f, "_test.go") {
			continue
		}
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(b), `$HOME/.claude/`) || strings.Contains(string(b), `"/.claude/`) {
			t.Errorf("%s: literal claude root; use claudePath()/claudePaths()", f)
		}
	}
}
