package main

// pane_roots_test.go — lever (f) delta: the pane's own account root, the
// tail-only memoised read, and the pane->transcript memo.

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestParsePsConfigDirsAndPaneRootFor(t *testing.T) {
	out := "  4242 claude --resume x HOME=/h CLAUDE_CONFIG_DIR=/h/.claude-work TERM=xterm\n" +
		"  4300 -zsh HOME=/h TERM=xterm\n" +
		"  junk line\n"
	d := parsePsConfigDirs(out)
	if d["4242"] != "/h/.claude-work" || d["4300"] != "" {
		t.Fatalf("parse: %v", d)
	}
	if _, ok := d["junk"]; ok {
		t.Fatalf("junk parsed: %v", d)
	}
	if paneRootFor("", "/proc/root") != "/proc/root" {
		t.Fatalf("empty dir must be the process root")
	}
	if paneRootFor("/h/.claude-work", "/proc/root") != "/h/.claude-work" {
		t.Fatalf("set dir must win")
	}
}

func TestSessionDirsForPrefersKnownPaneRoot(t *testing.T) {
	isolateHome(t, t.TempDir())
	paneRootsReset()
	// unknown pid: #93's own-then-default roots, no ps
	base := sessionDirsFor("9999")
	if len(base) == 0 || !strings.HasSuffix(base[0], filepath.Join(".claude", "sessions")) {
		t.Fatalf("base dirs: %v", base)
	}
	// known pid under another account: its sessions dir comes first
	paneConfigDirSet("4242", filepath.Join(os.Getenv("HOME"), ".claude-work"))
	got := sessionDirsFor("4242")
	if len(got) != len(base)+1 || got[0] != filepath.Join(os.Getenv("HOME"), ".claude-work", "sessions") {
		t.Fatalf("known pid dirs: %v", got)
	}
	// a known pid with NO config dir adds nothing
	paneConfigDirSet("4300", "")
	if g := sessionDirsFor("4300"); len(g) != len(base) {
		t.Fatalf("default pid grew the list: %v", g)
	}
}

func TestTailNormReadsOnlyTheTailAndMemoises(t *testing.T) {
	paneRootsReset()
	dir := t.TempDir()
	p := filepath.Join(dir, "t.jsonl")
	head := bytes.Repeat([]byte("x"), 2<<20) // 2MB of filler
	// marker only in the FIRST 1MB: must not be visible (tail-only semantics,
	// identical to the previous trim-after-read behaviour)
	early := append([]byte("EARLYMARKERabc123 "), head...)
	if err := os.WriteFile(p, early, 0o600); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(tailNorm(p), "earlymarkerabc123") {
		t.Fatalf("marker from the first 1MB leaked into the tail")
	}
	if tailReadCount() != 1 {
		t.Fatalf("reads after first call = %d", tailReadCount())
	}
	// unchanged file -> served from the memo, no read
	for i := 0; i < 20; i++ {
		tailNorm(p)
	}
	if tailReadCount() != 1 {
		t.Fatalf("unchanged file was re-read: %d", tailReadCount())
	}
	// appended (size changes) -> re-read, and the new tail marker is visible
	f, _ := os.OpenFile(p, os.O_APPEND|os.O_WRONLY, 0o600)
	f.WriteString(" LATEMARKERxyz789")
	f.Close()
	if !strings.Contains(tailNorm(p), "latemarkerxyz789") {
		t.Fatalf("appended marker not seen")
	}
	if tailReadCount() != 2 {
		t.Fatalf("append not re-read exactly once: %d", tailReadCount())
	}
	// a missing file is "" without panicking
	if tailNorm(filepath.Join(dir, "nope.jsonl")) != "" {
		t.Fatalf("missing file must be empty")
	}
}

func TestPaneTranscriptMemoInvalidates(t *testing.T) {
	paneRootsReset()
	p := filepath.Join(t.TempDir(), "a.jsonl")
	if err := os.WriteFile(p, []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	paneTranscriptRemember("%7", "100", p)
	if got, mt, ok := paneTranscriptCached("%7", "100"); !ok || got != p || mt.IsZero() {
		t.Fatalf("fresh memo not served: %v %v %v", got, mt, ok)
	}
	if _, _, ok := paneTranscriptCached("%7", "101"); ok {
		t.Fatalf("pid change must invalidate")
	}
	if _, _, ok := paneTranscriptCached("%8", "100"); ok {
		t.Fatalf("other pane must miss")
	}
	paneTranscriptRemember("%9", "100", "") // a miss is recorded but never served
	if _, _, ok := paneTranscriptCached("%9", "100"); ok {
		t.Fatalf("a recorded miss was served")
	}
	_ = os.Remove(p)
	if _, _, ok := paneTranscriptCached("%7", "100"); ok {
		t.Fatalf("vanished file must invalidate")
	}
}

// The resolver looks under the PANE's account root, not the hub process's: a
// pane whose process carries CLAUDE_CONFIG_DIR=<work> finds its transcript
// under <work>/projects even though the hub runs under the default root — and
// a pane with no such env still resolves under the hub's own root (#93).
func TestPaneTranscriptUsesPaneAccountRoot(t *testing.T) {
	isolateMindTest(t, `#!/bin/sh
case "$1" in
  display-message)
    case "$5" in
      '#{pane_pid}') echo 4242;;
      '#{pane_current_path}') echo /w;;
    esac;;
  capture-pane) cat "$HOME/screen";;
  list-panes) echo '%1|test:0.0|claude|t';;
esac
`)
	paneRootsReset()
	home := os.Getenv("HOME")
	screen := strings.Repeat("the quick brown fox jumps over the lazy dog 0123456789 ", 6)
	if err := os.WriteFile(filepath.Join(home, "screen"), []byte(screen), 0o600); err != nil {
		t.Fatal(err)
	}
	mk := func(root string) string {
		d := filepath.Join(root, "projects", projectDirFor("/w"))
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
		p := filepath.Join(d, "00000000-0000-4000-8000-00000000000a.jsonl")
		if err := os.WriteFile(p, []byte(`{"type":"assistant","text":"`+screen+`"}`+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	defRoot := claudeConfigDir() // the hub's own root under the isolated HOME
	workRoot := filepath.Join(home, ".claude-work")
	pDef := mk(defRoot)
	pWork := mk(workRoot)

	tb := tmuxBin()
	// pane process carries no CLAUDE_CONFIG_DIR -> hub's own root (#93 behaviour)
	paneConfigDirSet("4242", "")
	if got, _ := paneTranscript(tb, "%1"); got != pDef {
		t.Fatalf("default-root pane resolved to %q, want %q", got, pDef)
	}
	// pane process under the work account -> its own root, never the default's twin
	paneRootsReset()
	paneConfigDirSet("4242", workRoot)
	if got, _ := paneTranscript(tb, "%1"); got != pWork {
		t.Fatalf("work-root pane resolved to %q, want %q", got, pWork)
	}
	// second call within the TTL is served from the memo: no new tail reads
	before := tailReadCount()
	if got, _ := paneTranscript(tb, "%1"); got != pWork {
		t.Fatalf("memoised resolution changed: %q", got)
	}
	if tailReadCount() != before {
		t.Fatalf("memoised pane re-walked the directory: %d -> %d", before, tailReadCount())
	}
}

// The tail memo is bounded by BYTES (pmf #11107): with a small budget, adding
// tails evicts the least recently used ones; the newest always stays.
func TestTailNormByteBudgetEvictsLRU(t *testing.T) {
	paneRootsReset()
	old := tailBudget
	tailBudget = 3000 // bytes of normalised text
	t.Cleanup(func() { tailBudget = old; paneRootsReset() })
	dir := t.TempDir()
	mk := func(name string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, bytes.Repeat([]byte("a"), 1500), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	a, b, c := mk("a.jsonl"), mk("b.jsonl"), mk("c.jsonl")
	tailNorm(a)
	tailNorm(b) // 3000 held: at budget
	tailNorm(a) // touch a: b is now least recently used
	tailNorm(c) // 4500 > budget -> evict b, keep a and c
	tailMu.Lock()
	_, hasA := tailCache[a]
	_, hasB := tailCache[b]
	_, hasC := tailCache[c]
	held := tailBytesHeld
	tailMu.Unlock()
	if !hasA || hasB || !hasC || held != 3000 {
		t.Fatalf("eviction: a=%v b=%v c=%v held=%d", hasA, hasB, hasC, held)
	}
	// re-reading the evicted one costs a read, the kept ones do not
	before := tailReadCount()
	tailNorm(a)
	tailNorm(c)
	if tailReadCount() != before {
		t.Fatalf("kept tails were re-read")
	}
	tailNorm(b)
	if tailReadCount() != before+1 {
		t.Fatalf("evicted tail not re-read exactly once")
	}
}
