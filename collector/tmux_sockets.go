package main

// tmux_sockets.go — ONE binary, N tmux servers (ring #11039 → #11067, Rishi's
// GO #11080). A federation is a STATE inside one witness, not a binary per fed.
//
// Today every tmux call the collector makes talks to ONE server: the one named
// by its own $TMUX (eight_tmux.go sets it from EIGHT_TMUX_SOCKET at start). A
// second federation on the same box therefore needed a second collector, a
// second ledger and a second canvas — and a pane id like "%81" exists on BOTH
// servers, so nothing could tell them apart (repos-0b #11055, pmf #11062).
//
// EIGHT_TMUX_SOCKETS=<name>[,<name>...] names every server this witness probes
// (a socket NAME as `tmux -L <name>` means it, or an absolute socket PATH).
// Unset, the registry has exactly one entry — EIGHT_TMUX_SOCKET's server, else
// the inherited/default one — and EVERY id, argv and reply is byte-identical to
// today's (the one-socket install changes nothing).
//
// With two or more sockets a pane is KNOWN by "<socket>/%N" everywhere the
// collector speaks (/panes, /identity, /panes/send targets and verdicts, the
// ledger's by-pane views): the socket is part of the pane's identity, the way
// "<host>/%N" already names a peer's pane (splitPaneHost, #1267). A bare "%N"
// on a multi-socket hub is the DEFAULT (first-listed) server's pane — stated in
// the reply, never guessed silently.
//
// Routing is in ONE place: socketArgs rewrites a tmux argv so the "-t <pane>"
// target's own server gets a "-S <path>" and the pane its server-local id.
// tmuxOut/tmuxRun apply it, so the thirty-odd call sites keep their shape and a
// raw exec.Command(tb, …) is the only way to get it wrong (none remain).
//
// The RAIL (panes_rails.go rail:foreign-socket): a declared actor seated on one
// server never types into another server's pane; an undeclared loopback caller
// (the operator at the cockpit) may, but only by naming the socket explicitly;
// fan-out never crosses a socket. Pure, tested, and shipped in the same change
// that first lets one binary see a second socket — the gate is the binary.

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// tmuxSock is one tmux server this witness probes.
type tmuxSock struct {
	Name string // socket name ("fedB"); "" = the inherited/default server
	Path string // socket path for -S; "" = inherit $TMUX, else tmux's default
}

// tmuxSocksFrom — PURE: the registry from the env values. The list wins; else a
// single EIGHT_TMUX_SOCKET; else one unnamed entry (inherit). Names repeat never;
// an absolute path is known by its basename.
func tmuxSocksFrom(list, single, tmpdir string, uid int) []tmuxSock {
	var out []tmuxSock
	seen := map[string]bool{}
	for _, v := range strings.Split(list, ",") {
		v = strings.TrimSpace(v)
		if v == "" {
			continue
		}
		name := v
		if filepath.IsAbs(v) {
			name = filepath.Base(v)
		}
		if name == "" || seen[name] {
			continue
		}
		seen[name] = true
		out = append(out, tmuxSock{Name: name, Path: tmuxSocketPath(v, tmpdir, uid)})
	}
	if len(out) > 0 {
		return out
	}
	if p := tmuxSocketPath(single, tmpdir, uid); p != "" {
		name := strings.TrimSpace(single)
		if filepath.IsAbs(name) {
			name = filepath.Base(name)
		}
		return []tmuxSock{{Name: name, Path: p}}
	}
	return []tmuxSock{{}}
}

// tmuxSocks — the live registry. Replaceable in tests (like tmuxBin).
var tmuxSocks = tmuxSocksEnv

func tmuxSocksEnv() []tmuxSock {
	return tmuxSocksFrom(os.Getenv("EIGHT_TMUX_SOCKETS"), os.Getenv("EIGHT_TMUX_SOCKET"), os.Getenv("TMUX_TMPDIR"), os.Getuid())
}

// multiSocket — does this witness probe more than one server? Only then do ids
// carry a socket prefix and the socket rail has anything to decide.
func multiSocket() bool { return len(tmuxSocks()) > 1 }

// defaultSock — the first-listed server: where a bare "%N" lives.
func defaultSock() tmuxSock { return tmuxSocks()[0] }

// socketNames — for /health and the reply notes.
func socketNames() []string {
	var out []string
	for _, s := range tmuxSocks() {
		out = append(out, s.Name)
	}
	return out
}

// sockArgs — the argv prefix that aims a tmux child at this server.
func sockArgs(s tmuxSock) []string {
	if s.Path == "" {
		return nil
	}
	return []string{"-S", s.Path}
}

// qualifyPane — the id a pane is KNOWN by on this witness: bare on a one-socket
// install, "<socket>/%N" on a multi-socket one.
func qualifyPane(s tmuxSock, id string) string {
	if !multiSocket() || s.Name == "" {
		return id
	}
	return s.Name + "/" + id
}

// paneSocket — which server owns a target. A bare id (no "/") is the default
// server's; "<socket>/<local>" is that socket's when the name is registered.
// known=false means the prefix names something that is NOT a socket here (a
// peer host, a typo) — the caller decides what that is.
func paneSocket(id string) (s tmuxSock, local string, known bool) {
	i := strings.LastIndex(id, "/")
	if i < 0 {
		return defaultSock(), id, true
	}
	name, local := id[:i], id[i+1:]
	for _, s := range tmuxSocks() {
		if s.Name != "" && s.Name == name {
			return s, local, true
		}
	}
	return tmuxSock{}, "", false
}

// socketOf — the socket NAME of a target ("" for the unnamed default server or
// an unknown prefix).
func socketOf(id string) string {
	if s, _, ok := paneSocket(id); ok {
		return s.Name
	}
	return ""
}

// canonPane — one spelling per pane: on a multi-socket hub a bare "%N" becomes
// "<default>/%N" so maps keyed by tmuxPanes() ids match; on a one-socket hub a
// "<thisSocket>/%N" folds back to "%N". Unknown prefixes pass through untouched.
func canonPane(id string) string {
	s, local, ok := paneSocket(id)
	if !ok {
		return id
	}
	return qualifyPane(s, local)
}

// isSocketPaneID — "%N" or "<socket>/%N" with a registered socket.
func isSocketPaneID(id string) bool {
	s, local, ok := paneSocket(id)
	_ = s
	return ok && isPaneID(local)
}

// socketArgs — PURE: route a tmux argv to the server that owns its "-t" target.
// On a multi-socket witness the target becomes its server-local id and that
// server's -S is prepended; an argv without a pane target goes to the default
// server. A ONE-socket witness gets the exact argv the call site wrote (the
// server is chosen by $TMUX, eight_tmux.go, as today); only a target spelled
// with the socket's own name is folded back to the bare id.
func socketArgs(args []string) []string {
	s := defaultSock()
	out := make([]string, 0, len(args)+2)
	for i := 0; i < len(args); i++ {
		if args[i] == "-t" && i+1 < len(args) {
			if sk, local, ok := paneSocket(args[i+1]); ok {
				s = sk
				out = append(out, "-t", local)
				i++
				continue
			}
		}
		out = append(out, args[i])
	}
	if !multiSocket() {
		return out
	}
	return append(sockArgs(s), out...)
}

// tmuxOutOn — run one tmux command against ONE named server, bounded like
// tmuxOut. On a one-socket witness the server is $TMUX's, as everywhere else.
func tmuxOutOn(s tmuxSock, tb string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	if multiSocket() {
		args = append(sockArgs(s), args...)
	}
	return exec.CommandContext(ctx, tb, args...).Output()
}

// tmuxEachSocket — run a listing (list-panes/list-windows) on EVERY server and
// hand each non-empty line to fn with the server it came from, so the caller
// qualifies the ids it parses. A server that is down contributes nothing.
func tmuxEachSocket(tb string, args []string, fn func(s tmuxSock, line string)) {
	for _, s := range tmuxSocks() {
		out, err := tmuxOutOn(s, tb, args...)
		if err != nil {
			continue
		}
		for _, ln := range strings.Split(strings.TrimSpace(string(out)), "\n") {
			if strings.TrimSpace(ln) != "" {
				fn(s, ln)
			}
		}
	}
}

// tmuxPanePids — every live pane (qualified id) → its pane_pid, across servers.
// The one listing the identity, inbox, lineage, mind, panes and roles views all
// used to run on their own.
func tmuxPanePids(tb string) map[string]string {
	out := map[string]string{}
	if tb == "" {
		return out
	}
	tmuxEachSocket(tb, []string{"list-panes", "-a", "-F", "#{pane_id}|#{pane_pid}"}, func(s tmuxSock, ln string) {
		if id, pid, ok := strings.Cut(ln, "|"); ok && strings.HasPrefix(id, "%") {
			out[qualifyPane(s, id)] = strings.TrimSpace(pid)
		}
	})
	return out
}
