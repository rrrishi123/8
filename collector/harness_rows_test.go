package main

// harness rows (#11073): the table is measured, launchers resolve through their
// child, and a row never buys a transcript walk it cannot win. All PURE.

import "testing"

func TestHarnessKind_Rows(t *testing.T) {
	cases := map[string]string{
		"claude":                    "claude-code",
		"/usr/local/bin/claude.exe": "claude-code",
		"node":                      "claude-code",
		"codex":                     "codex",
		"grok":                      "grok",
		"cursor-agent":              "grok", // measured 2026-12-21: the Grok TUI under the cursor comm
		"antigravity":               "antigravity",
		"Antigravity":               "antigravity",
		"agent-host-2.0.":           "", // a LAUNCHER — the harness is its child (resolveLauncherCmd)
		"zsh":                       "",
		"pilot":                     "",
		"docker":                    "",
		"":                          "",
	}
	for cmd, want := range cases {
		if got := harnessKind(cmd); got != want {
			t.Errorf("harnessKind(%q) = %q, want %q", cmd, got, want)
		}
	}
}

func TestHarnessLauncher(t *testing.T) {
	for cmd, want := range map[string]bool{"agent-host-2.0.": true, "agent-host": true, "/x/Agent-Host-3": true, "claude": false, "zsh": false, "": false} {
		if got := harnessLauncher(cmd); got != want {
			t.Errorf("harnessLauncher(%q) = %v, want %v", cmd, got, want)
		}
	}
}

func TestResolveLauncherCmd(t *testing.T) {
	// a launcher resolves to the FIRST child that is a harness; anything else stays itself
	if got := resolveLauncherCmd("agent-host-2.0.", []string{"zsh", "grok"}); got != "grok" {
		t.Fatalf("launcher with grok child -> %q, want grok", got)
	}
	if got := resolveLauncherCmd("agent-host-2.0.", []string{"cursor-agent"}); got != "cursor-agent" || harnessKind(got) != "grok" {
		t.Fatalf("launcher with cursor-agent child -> %q (kind %q)", got, harnessKind(got))
	}
	if got := resolveLauncherCmd("agent-host-2.0.", nil); got != "agent-host-2.0." {
		t.Fatalf("launcher with no children must stay itself, got %q", got)
	}
	if got := resolveLauncherCmd("agent-host-2.0.", []string{"zsh", "node"}); got != "node" {
		t.Fatalf("launcher fronting a node (claude) child -> %q, want node", got)
	}
	// a non-launcher is NEVER rewritten, whatever its children are
	if got := resolveLauncherCmd("zsh", []string{"grok"}); got != "zsh" {
		t.Fatalf("a shell with a grok child is still a shell, got %q", got)
	}
	if got := resolveLauncherCmd("claude", []string{"codex"}); got != "claude" {
		t.Fatalf("claude is claude, got %q", got)
	}
}

func TestTranscriptResolvable(t *testing.T) {
	for kind, want := range map[string]bool{"claude-code": true, "codex": true, "grok": false, "antigravity": false, "": false} {
		if got := transcriptResolvable(kind); got != want {
			t.Errorf("transcriptResolvable(%q) = %v, want %v", kind, got, want)
		}
	}
}

// A mind without a screen spec classifies as "unknown": the idle guard refuses a
// guarded send, only force reaches it. That is the contract a new row ships under.
func TestNewRows_ClassifyUnknownUntilSpecMeasured(t *testing.T) {
	for _, cmd := range []string{"grok", "cursor-agent", "antigravity"} {
		if state, _ := classifyScreen("anything\n❯ \n", cmd); state != "unknown" {
			t.Errorf("classifyScreen(%q) = %q, want unknown (no harnessSpec measured yet)", cmd, state)
		}
	}
	if state, _ := classifyScreen("", "zsh"); state != "shell" {
		t.Errorf("a shell is still a shell, got %q", state)
	}
}
