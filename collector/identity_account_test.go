package main

import "testing"

func TestAccountFromProcessEnv(t *testing.T) {
	if got := configDirFromEnvLine("claude --resume x TERM=tmux-256color CLAUDE_CONFIG_DIR=/tmp/acct-b/.claude-work HOME=/tmp/acct-b"); got != "/tmp/acct-b/.claude-work" {
		t.Fatalf("configDirFromEnvLine = %q", got)
	}
	if got := configDirFromEnvLine("claude TERM=xterm HOME=/tmp/acct-a"); got != "" {
		t.Fatalf("no var must be empty, got %q", got)
	}
	for in, want := range map[string]string{"": "default", "/tmp/acct-b/.claude-work": ".claude-work", "/tmp/acct-b/.claude-work/": ".claude-work", "work": "work"} {
		if got := accountLabel(in); got != want {
			t.Errorf("accountLabel(%q) = %q, want %q", in, got, want)
		}
	}
	ps := "  101 claude TERM=xterm HOME=/tmp/acct-a\n 202 claude --resume y CLAUDE_CONFIG_DIR=/tmp/acct-b/.claude-work TMUX=/tmp/x,1,0\nnot-a-pid garbage\n\n"
	got := parsePsAccounts(ps)
	if got["101"] != "default" || got["202"] != ".claude-work" || len(got) != 2 {
		t.Fatalf("parsePsAccounts = %v", got)
	}
}
