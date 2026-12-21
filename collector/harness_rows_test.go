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
		"cursor-agent":              "cursor", // #11364: its own harness on the cockpit (was folded to grok, #11073)
		"gemini":                    "gemini", // the resolved comm of a node pane running gemini.js (measuredComm)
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
	if got := resolveLauncherCmd("agent-host-2.0.", []string{"cursor-agent"}); got != "cursor-agent" || harnessKind(got) != "cursor" {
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
	// node is AMBIGUOUS (#11368): the Gemini CLI is a node script, so its comm is node
	// and the historical reading is claude-code. A gemini child comm resolves it; nothing else does.
	if got := resolveLauncherCmd("node", []string{"gemini"}); got != "gemini" || harnessKind(got) != "gemini" {
		t.Fatalf("node fronting gemini -> %q (kind %q), want gemini", got, harnessKind(got))
	}
	if got := resolveLauncherCmd("node", []string{"zsh"}); got != "node" || harnessKind(got) != "claude-code" {
		t.Fatalf("node with no gemini child stays node -> claude-code, got %q", got)
	}
	if got := resolveLauncherCmd("node", nil); got != "node" {
		t.Fatalf("node with no children stays node, got %q", got)
	}
}

func TestMeasuredComm(t *testing.T) {
	cases := map[string]string{
		"/usr/local/bin/node /opt/homebrew/lib/node_modules/@google/gemini-cli/bundle/gemini.js --yolo": "gemini",
		"node /opt/homebrew/bin/gemini":                     "gemini",
		"node --max-old-space-size=4096 /x/gemini.mjs":      "gemini",
		"node /x/node_modules/vite/bin/vite.js":             "node", // a dev server is not a harness
		"node":                                              "node",
		"/Users/x/.local/bin/cursor-agent --always-approve": "cursor-agent",
		"/Users/x/.local/bin/grok --leader-socket /tmp/s":   "grok",
		"zsh": "zsh",
		"   ": "",
	}
	for line, want := range cases {
		if got := measuredComm(line); got != want {
			t.Errorf("measuredComm(%q) = %q, want %q", line, got, want)
		}
	}
	for cmd, want := range map[string]bool{"node": true, "/usr/local/bin/node": true, "node.exe": true, "claude": false, "gemini": false, "zsh": false} {
		if got := harnessAmbiguous(cmd); got != want {
			t.Errorf("harnessAmbiguous(%q) = %v, want %v", cmd, got, want)
		}
	}
}

func TestTranscriptResolvable(t *testing.T) {
	for kind, want := range map[string]bool{"claude-code": true, "codex": true, "grok": false, "cursor": false, "gemini": false, "antigravity": false, "": false} {
		if got := transcriptResolvable(kind); got != want {
			t.Errorf("transcriptResolvable(%q) = %v, want %v", kind, got, want)
		}
	}
}

// A mind without a screen spec classifies as "unknown": the idle guard refuses a
// guarded send, only force reaches it. That is the contract a new row ships under.
func TestNewRows_ClassifyUnknownUntilSpecMeasured(t *testing.T) {
	for _, cmd := range []string{"grok", "cursor-agent", "gemini", "antigravity"} {
		if state, _ := classifyScreen("anything\n❯ \n", cmd); state != "unknown" {
			t.Errorf("classifyScreen(%q) = %q, want unknown (no harnessSpec measured yet)", cmd, state)
		}
	}
	if state, _ := classifyScreen("", "zsh"); state != "shell" {
		t.Errorf("a shell is still a shell, got %q", state)
	}
}
