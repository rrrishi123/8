package main

import "testing"

// Two pane shapes, one ps text (higgs #10913, pmf #10914):
//   - %9-shape: pane pid is a SHELL (ppid = tmux server), claude is its child
//   - %1-shape: pane pid IS claude (ppid = tmux server) — the fedB succession
//     seats, launched as `claude --resume <uuid>` with no shell.
//
// Binding only the parent put the second shape's uuid on the tmux server pid.
const fedbPS = `  PID  PPID ARGS
  600     1 tmux -L fedB new-session -d -s kosaten2
  700   600 -zsh
  701   700 claude --resume 11111111-2222-3333-4444-000000000009 --dangerously-skip-permissions
  800   600 claude --resume 11111111-2222-3333-4444-000000000001 --dangerously-skip-permissions
  900   600 -zsh
  950   600 -zsh
  951   950 claude
  952   951 /bin/sh -c hook-wrapper
`

func TestParsePaneUUIDsBothShapes(t *testing.T) {
	none := func(string) string { return "" }
	uuids, carriers := parsePaneUUIDs(fedbPS, none)
	// shell-wrapped: bind lands on the shell (the pane pid) AND the child
	if uuids["700"] != "11111111-2222-3333-4444-000000000009" || uuids["701"] != uuids["700"] {
		t.Fatalf("shell shape: %v", uuids)
	}
	if carriers["700"] != "701" || carriers["701"] != "701" {
		t.Fatalf("shell carrier: %v", carriers)
	}
	// claude-is-the-pane: bind lands on the pane pid itself; carrier is itself
	if uuids["800"] != "11111111-2222-3333-4444-000000000001" {
		t.Fatalf("seat shape: %v", uuids)
	}
	if carriers["800"] != "800" {
		t.Fatalf("seat carrier: %v", carriers)
	}
	// the tmux server still gets a parent bind (last writer), as before
	if uuids["600"] == "" {
		t.Fatalf("server bind lost: %v", uuids)
	}
	// a bare shell with no claude carries nothing
	if _, ok := uuids["900"]; ok {
		t.Fatalf("bare shell bound: %v", uuids)
	}
	// fresh `claude` under a shell, no --resume, no session file: no uuid yet,
	// but the carrier is the FIRST claude child (951), never the /bin/sh hook
	// wrapper beneath it (952)
	if _, ok := uuids["950"]; ok {
		t.Fatalf("fresh claude bound a uuid: %v", uuids)
	}
	if carriers["950"] != "951" {
		t.Fatalf("carrier fallback: %v", carriers)
	}
}

func TestParsePaneUUIDsSessionFileWins(t *testing.T) {
	// the CLI's own session file is authoritative over a stale argv --resume
	fresh := "00000000-0000-4000-8000-000000000002"
	sess := func(pid string) string {
		if pid == "800" {
			return fresh
		}
		return ""
	}
	uuids, carriers := parsePaneUUIDs(fedbPS, sess)
	if uuids["800"] != fresh || carriers["800"] != "800" {
		t.Fatalf("session file not authoritative: %v %v", uuids, carriers)
	}
	if uuids["700"] != "11111111-2222-3333-4444-000000000009" {
		t.Fatalf("argv fallback lost: %v", uuids)
	}
}
