package main

// eight_tmux.go — WHICH tmux server the witness watches (sibling-1 #10854, ring
// #10856). Every tmux call the collector makes (eleven sites: list-panes,
// capture-pane, display-message, send-keys, …) is a child `tmux` with no -L/-S,
// so it talks to the server named by the collector's OWN $TMUX — the one it was
// launched inside. A second federation's hub launched from a unit, a cron or a
// plain shell has no $TMUX and would watch the DEFAULT server: the wrong panes,
// or (on one box with two servers) ids that collide with another witness's.
//
// EIGHT_TMUX_SOCKET names the server explicitly — a socket NAME ("fedB", what
// `tmux -L fedB` means) or an absolute socket PATH — and the collector sets its
// own TMUX env to that socket at start, so every child tmux inherits it and no
// call site changes. Unset = today's behaviour (inherit, else default). The
// resolution is pure and tested; the env mechanism is tmux's own contract
// (socket_path,pid,session in $TMUX; pid and session are ignored for lookups).
//
// N servers: EIGHT_TMUX_SOCKETS (tmux_sockets.go) lists every server ONE witness
// probes; then each tmux call is routed by its pane's socket (socketArgs) and
// $TMUX is set to the FIRST listed server, the one a bare "%N" belongs to.

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// tmuxSocketPath — resolve EIGHT_TMUX_SOCKET's value to a socket path the way
// tmux itself would: an absolute path is used as is; a name lives under
// $TMUX_TMPDIR (else /tmp) in tmux-<uid>/<name>. "" means not set.
func tmuxSocketPath(val, tmpdir string, uid int) string {
	val = strings.TrimSpace(val)
	if val == "" {
		return ""
	}
	if filepath.IsAbs(val) {
		return val
	}
	if tmpdir == "" {
		tmpdir = "/tmp"
	}
	return filepath.Join(tmpdir, "tmux-"+strconv.Itoa(uid), val)
}

// tmuxEnvValue — the $TMUX value that makes a child tmux use this socket.
func tmuxEnvValue(socketPath string) string { return socketPath + ",0,0" }

func init() {
	// The default server: the first of EIGHT_TMUX_SOCKETS, else EIGHT_TMUX_SOCKET.
	// Every routed call carries its own -S; $TMUX is the floor for anything that
	// still inherits (a child shell the collector spawns, a control client).
	if p := defaultSock().Path; p != "" {
		_ = os.Setenv("TMUX", tmuxEnvValue(p))
	}
}
