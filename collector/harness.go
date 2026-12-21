package main

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// harnessKind — which CLI-AI a pane's current command is. PURE. The rows are
// MEASURED comms (a tmux pane_current_command is the 15-char comm of the pane's
// top process on macOS), one row per harness the ring has seen running:
//
//	claude-code  claude / claude.exe / node        (Claude Code; node = legacy npm
//	                                                install — see harnessAmbiguous)
//	codex        codex                             (OpenAI Codex CLI)
//	grok         grok                              (the Grok TUI, "Grok … · always-approve")
//	cursor       cursor-agent                      (Cursor's agent TUI; paints the same
//	                                                "Grok …" screen as grok (#11073) but
//	                                                is its OWN harness on the cockpit
//	                                                (#11364) — distinct label, same
//	                                                mute card until a spec is measured)
//	antigravity  antigravity                       (Gemini-style TUI, "Gemini 4 …")
//	gemini       gemini / gemini.js under node     (Google Gemini CLI — a node script,
//	                                                so its COMM is node; resolved by
//	                                                measuredComm from the script name)
//
// A row makes the pane a MIND: present on /panes and /identity, counted by the
// allocator, reachable by /panes/send. It does NOT by itself make the pane's
// screen readable (harnessSpecs) or its transcript findable (transcriptResolvable)
// — a kind without those is a present, mute card; guarded sends stay refused
// (classifyScreen = "unknown") and only an operator's force reaches it.
// grok/gemini CLIs launched under a different comm get a row when one is measured.
func harnessKind(cmd string) string {
	switch strings.ToLower(filepath.Base(cmd)) {
	case "codex", "codex.exe":
		return "codex"
	case "claude", "claude.exe", "claude-code", "node":
		return "claude-code"
	case "grok", "grok.exe":
		return "grok"
	case "cursor-agent", "cursor-agent.exe":
		return "cursor"
	case "antigravity", "antigravity.exe":
		return "antigravity"
	case "gemini", "gemini.exe":
		return "gemini"
	}
	return ""
}

// harnessAmbiguous — a comm that names an INTERPRETER, not a harness: node fronts
// Claude Code (legacy npm installs) and the Gemini CLI alike (#!/usr/bin/env node,
// measured 2026-12-21 #11368), so the comm alone cannot say which. Such a pane is
// resolved through its child's measured comm (measuredComm), exactly as a
// launcher is; unresolved it stays node -> claude-code, the historical reading. PURE.
func harnessAmbiguous(cmd string) bool {
	switch strings.ToLower(filepath.Base(cmd)) {
	case "node", "node.exe":
		return true
	}
	return false
}

// measuredComm — the comm a child process should be KNOWN by, from one ps line
// "comm args…". An interpreter is named by its SCRIPT when that script is a
// harness: "node …/gemini-cli/bundle/gemini.js" -> gemini. Anything else keeps
// its comm. PURE: the ps line is injected so this is tested without ps.
func measuredComm(line string) string {
	f := strings.Fields(strings.TrimSpace(line))
	if len(f) == 0 {
		return ""
	}
	comm := filepath.Base(f[0])
	if harnessAmbiguous(comm) {
		for _, a := range f[1:] {
			if strings.HasPrefix(a, "-") {
				continue
			}
			b := strings.ToLower(filepath.Base(a))
			b = strings.TrimSuffix(strings.TrimSuffix(b, ".js"), ".mjs")
			if b == "gemini" {
				return "gemini"
			}
		}
	}
	return comm
}

// harnessLauncher — a comm that only LAUNCHES a harness, so the harness is the
// pane process's CHILD, not the pane command. Measured: "agent-host-2.0." (the
// comm is truncated by the kernel) fronts grok on one server and cursor-agent on
// another (#11073). PURE.
func harnessLauncher(cmd string) bool {
	return strings.HasPrefix(strings.ToLower(filepath.Base(cmd)), "agent-host")
}

// resolveLauncherCmd — the command a pane should be KNOWN by: itself, unless it
// is a launcher whose child comm names a harness — then that child's comm. The
// original launcher name is kept by the caller for honesty (tmuxPaneRec.Launcher).
// PURE: the child comms are injected so this is tested without ps.
func resolveLauncherCmd(cmd string, childComms []string) string {
	if harnessAmbiguous(cmd) { // node: the child's measured comm says gemini, or it stays node
		for _, c := range childComms {
			if c == "gemini" {
				return c
			}
		}
		return cmd
	}
	if !harnessLauncher(cmd) {
		return cmd
	}
	for _, c := range childComms {
		if harnessKind(c) != "" {
			return c
		}
	}
	return cmd
}

// transcriptResolvable — kinds whose transcript the identity chain can actually
// find (identity.go: claude project dirs, codex rollouts). For any other kind the
// chain's content-scan fallback would read EVERY transcript in the pane's project
// dir every epoch tick and never match (#11046/#11047: ~1GB per tick per pane), so
// loops that only exist to read a transcript skip those kinds. PURE.
func transcriptResolvable(kind string) bool {
	return kind == "claude-code" || kind == "codex"
}

// launcherChildComms — the comms of a pane process's direct children (one pgrep,
// one ps), cached per pane pid so the 1.5s pane loop never forks for it twice a
// minute. Only launcher panes ask.
var (
	launcherMu    sync.Mutex
	launcherCache = map[string]launcherEntry{}
)

type launcherEntry struct {
	comms []string
	at    time.Time
}

func launcherChildComms(panePid string) []string {
	if panePid == "" {
		return nil
	}
	launcherMu.Lock()
	e, ok := launcherCache[panePid]
	launcherMu.Unlock()
	if ok && time.Since(e.at) < time.Minute {
		return e.comms
	}
	var comms []string
	if out, err := exec.Command("pgrep", "-P", panePid).Output(); err == nil {
		if kids := strings.Fields(string(out)); len(kids) > 0 {
			if ps, err := exec.Command("ps", "-o", "comm=,args=", "-p", strings.Join(kids, ",")).Output(); err == nil {
				for _, ln := range strings.Split(strings.TrimSpace(string(ps)), "\n") {
					if c := measuredComm(ln); c != "" { // comm, or the script a node interpreter runs (gemini)
						comms = append(comms, c)
					}
				}
			}
		}
	}
	launcherMu.Lock()
	launcherCache[panePid] = launcherEntry{comms: comms, at: time.Now()}
	launcherMu.Unlock()
	return comms
}

func paneKind(pane string) string {
	pane = canonPane(pane) // one spelling per pane (tmux_sockets.go)
	for _, p := range tmuxPanes() {
		if p.ID == pane {
			return harnessKind(p.Cmd)
		}
	}
	return ""
}

// The live Codex process holds its actual rollout open, including after resume
// or /new. This avoids newest-file guesses and stale %N -> uuid registry files.
func codexSessionProbe(pid string) string {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "lsof", "-a", "-p", pid, "-Fn").Output()
	if err != nil {
		return ""
	}
	for _, line := range strings.Split(string(out), "\n") {
		if !strings.HasPrefix(line, "n") {
			continue
		}
		path := strings.TrimPrefix(line, "n")
		if strings.HasPrefix(filepath.Base(path), "rollout-") && strings.HasSuffix(path, ".jsonl") {
			if id := codexSessionFile(path); id != "" {
				return id
			}
		}
	}
	return ""
}

func codexSessionFile(path string) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	// Only the session metadata header, never conversation contents.
	b, _ := io.ReadAll(io.LimitReader(f, 64<<10))
	line := strings.SplitN(string(b), "\n", 2)[0]
	var rec struct {
		Type    string `json:"type"`
		Payload struct {
			ID string `json:"id"`
		} `json:"payload"`
	}
	if json.Unmarshal([]byte(line), &rec) != nil || rec.Type != "session_meta" || len(rec.Payload.ID) != 36 {
		return ""
	}
	return rec.Payload.ID
}

func (c *collector) budgetAllowsPane(pane string) bool {
	if paneKind(pane) == "codex" {
		cx, _ := codexReading()
		return cx == nil || cx["gated"] != true
	}
	return c.budgetAllows()
}

// codexSessionForPID — cached codexSessionProbe. A live Codex keeps the same
// rollout open until /new or a resume, so re-running lsof on it every scan (the
// Oct-12 inspector-port storm, reincarnated for Codex) buys nothing. A found id
// lives codexSessTTL; a blank (rollout not open yet) is retried after
// codexSessBlankTTL; entries not asked about for codexSessGC are dropped, which
// is how dead pids leave the map.
const (
	codexSessTTL      = 60 * time.Second
	codexSessBlankTTL = 5 * time.Second
	codexSessGC       = 10 * time.Minute
)

type codexSessEntry struct {
	id string
	at time.Time
}

var (
	cxMu       sync.Mutex
	cxCache    = map[string]codexSessEntry{}
	codexProbe = codexSessionProbe // swapped in tests
)

func codexSessionForPID(pid string) string {
	now := time.Now()
	cxMu.Lock()
	for p, v := range cxCache { // tiny map; dead pids leave here
		if now.Sub(v.at) > codexSessGC {
			delete(cxCache, p)
		}
	}
	if e, ok := cxCache[pid]; ok {
		ttl := codexSessTTL
		if e.id == "" {
			ttl = codexSessBlankTTL
		}
		if now.Sub(e.at) < ttl {
			cxMu.Unlock()
			return e.id
		}
	}
	cxMu.Unlock()
	id := codexProbe(pid)
	cxMu.Lock()
	cxCache[pid] = codexSessEntry{id: id, at: time.Now()}
	cxMu.Unlock()
	return id
}
