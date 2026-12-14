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

// claudeRoots — the hub's own root FIRST, then the default root as a fallback
// (pmf #10917): a mixed-account socket degrades to today's behaviour, never to
// nothing. Deduped when they are the same directory. For PID-KEYED reads only
// (sessions/<pid>.json): pids are unique per host, so a cross-root hit is the
// right process or nothing. UUID- or content-keyed reads (projects/) must use
// claudePath() alone — the same uuid under the other root is the other twin
// (sibling-1 #10920). Writes (compose.go) go to the hub's own root.
func claudeRoots() []string {
	own := claudeConfigDir()
	def := filepath.Join(os.Getenv("HOME"), ".claude")
	if own == def {
		return []string{own}
	}
	return []string{own, def}
}

// claudePaths — rel under each root, own first.
func claudePaths(rel string) []string {
	roots := claudeRoots()
	out := make([]string, 0, len(roots))
	for _, r := range roots {
		out = append(out, filepath.Join(r, rel))
	}
	return out
}
