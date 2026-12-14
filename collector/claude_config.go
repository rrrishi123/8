package main

import (
	"os"
	"path/filepath"
)

// claudeConfigDir — the Claude Code config root THIS hub witnesses: the
// process's own CLAUDE_CONFIG_DIR, else $HOME/.claude. One hub = one account:
// a second hub launched with CLAUDE_CONFIG_DIR=~/.claude-work (T-FB, :7071)
// must read ITS account's sessions/ and projects/, not account A's. Before
// this, three roots were hard-coded to $HOME/.claude, so the fed-B witness
// pointed a resumed twin at the fed-A transcript of the same uuid (pmf
// #10914: "wrong twin, not just missing").
func claudeConfigDir() string {
	return configDirResolve(os.Getenv("CLAUDE_CONFIG_DIR"), os.Getenv("HOME"))
}

// configDirResolve — PURE: env value wins when non-empty, else home/.claude.
func configDirResolve(env, home string) string {
	if env != "" {
		if abs, err := filepath.Abs(env); err == nil {
			return abs
		}
		return env
	}
	return filepath.Join(home, ".claude")
}

// claudePath — a path under the hub's own config root.
func claudePath(rel string) string { return filepath.Join(claudeConfigDir(), rel) }
