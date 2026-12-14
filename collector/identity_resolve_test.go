package main

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// canon — the comparison form for every expected path: jsonlForUUID returns
// canonical paths (symlinks resolved), and t.TempDir() itself may sit behind a
// symlink (macOS /var → /private/var).
func canon(t *testing.T, p string) string {
	r, err := filepath.EvalSymlinks(p)
	if err != nil {
		t.Fatalf("EvalSymlinks(%s): %v", p, err)
	}
	return r
}

func mkJsonl(t *testing.T, dir, uuid, body string, mtime time.Time) string {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(dir, uuid+".jsonl")
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(p, mtime, mtime); err != nil {
		t.Fatal(err)
	}
	return p
}

const resolveUUID = "11111111-1111-1111-1111-111111111111"

// F1 (#10677): one uuid, two DISTINCT project-dir files (a forked transcript) —
// the LIVE one is the newest-modified, never the lexically-first glob hit. The
// first dir name sorts before the second ('-' < 'D'), so hits[0] would be the old one.
func TestJsonlForUUIDPicksNewestNotLexical(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("CODEX_HOME", filepath.Join(home, "codex"))
	old := time.Now().Add(-100 * 24 * time.Hour)
	now := time.Now()
	first := mkJsonl(t, filepath.Join(home, ".claude", "projects", "-work-u--8-proj"), resolveUUID, "{\"sessionId\":\"x\"}\n", old)
	second := mkJsonl(t, filepath.Join(home, ".claude", "projects", "-work-u-Desktop-repos-8-proj"), resolveUUID, "{\"sessionId\":\"x\"}\n{\"type\":\"message\"}\n", now)

	cands := jsonlCandidatesForUUID(resolveUUID)
	if len(cands) != 2 {
		t.Fatalf("candidates = %v, want 2 distinct files — real ambiguity must be visible", cands)
	}
	if got := jsonlForUUID(resolveUUID); got != canon(t, second) {
		t.Fatalf("jsonlForUUID = %s, want the newer %s (lexical-first would return %s)", got, second, first)
	}
	// liveness, not dir name: flip the mtimes and the pick flips
	if err := os.Chtimes(second, old, old); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(first, now, now); err != nil {
		t.Fatal(err)
	}
	if got := jsonlForUUID(resolveUUID); got != canon(t, first) {
		t.Fatalf("after mtime flip = %s, want %s", got, first)
	}
}

// The live alias case (#10695): the dotted-launch-dir path is a SYMLINK to the
// real file. An alias is NOT ambiguity: exactly one canonical candidate, and the
// pick is the real file — never the link path.
func TestJsonlCandidatesCollapseSymlinkAlias(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("CODEX_HOME", filepath.Join(home, "codex"))
	real := mkJsonl(t, filepath.Join(home, ".claude", "projects", "-work-u-Desktop-repos-8-proj"), resolveUUID, "{\"sessionId\":\"x\"}\n", time.Now())
	linkDir := filepath.Join(home, ".claude", "projects", "-work-u--8-proj")
	if err := os.MkdirAll(linkDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(real, filepath.Join(linkDir, resolveUUID+".jsonl")); err != nil {
		t.Fatal(err)
	}
	cands := jsonlCandidatesForUUID(resolveUUID)
	if len(cands) != 1 || cands[0] != canon(t, real) {
		t.Fatalf("candidates = %v, want exactly the one real file %s (the symlink is an alias, not a second transcript)", cands, real)
	}
	if got := jsonlForUUID(resolveUUID); got != canon(t, real) {
		t.Fatalf("jsonlForUUID = %s, want the real file, not the link path", got)
	}
}

// Single and none: a lone candidate is returned (canonical); an unknown uuid
// resolves to "" — the child-session detector (no durable transcript) relies on it.
func TestJsonlForUUIDSingleAndNone(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("CODEX_HOME", filepath.Join(home, "codex"))
	if jsonlForUUID("") != "" || len(jsonlCandidatesForUUID("")) != 0 {
		t.Fatal("empty uuid must resolve to nothing")
	}
	if jsonlForUUID("deadbeef-0000-0000-0000-000000000000") != "" {
		t.Fatal("unknown uuid must resolve to \"\" — the no-durable-transcript signal")
	}
	p := mkJsonl(t, filepath.Join(home, ".claude", "projects", "-work-u-Desktop-repos"), "abc", "{}\n", time.Now())
	if got := jsonlForUUID("abc"); got != canon(t, p) {
		t.Fatalf("single candidate = %q, want %q", got, p)
	}
	if n := len(jsonlCandidatesForUUID("abc")); n != 1 {
		t.Fatalf("single candidate count = %d", n)
	}
}

// F2 (#10677): CC's project-dir name replaces '.' as well as '/' — observed as
// -<home>--8-<proj> for ~/.8/<proj>. The old derivation kept the dot.
func TestProjectDirFor(t *testing.T) {
	for cwd, want := range map[string]string{
		"/work/u/Desktop/repos":   "-work-u-Desktop-repos",
		"/work/u/.8/proj":         "-work-u--8-proj",
		"/work/u/Desktop/repos/8": "-work-u-Desktop-repos-8",
		"/opt/mind/work":          "-opt-mind-work",
	} {
		if got := projectDirFor(cwd); got != want {
			t.Errorf("projectDirFor(%q) = %q, want %q", cwd, got, want)
		}
	}
}
