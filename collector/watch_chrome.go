package main

import (
	"os/exec"
	"strconv"
	"strings"
)

// ── chrome seat guard for `8 watch` ─────────────────────────────────────────
//
// Until now watch supervised the collector, the wire and a SEEN firefox seat; the
// chrome/CDP seat (:9333, channel broker :4446) had no guard at all. When a tmux
// kill took the seat down (2026-12-03) it stayed down for three days: /health kept
// listing sessions [fox,chrome] (a registration, not liveness), brokerHealLoop only
// re-wires onto a browser that is already live, and nothing ran `8 up` again. The
// human noticed before any mind did. Same contract as the firefox guard: relaunch
// ONLY a seat this watch has seen alive on :9333 — never start a browser the
// operator didn't — and judge death by the PROCESS, not by a busy socket.

// chromeSeatLine parses one `ps -axo pid=,command=` line. It matches only the seat
// PARENT (the pack launches `<bin> --remote-debugging-port=9333 ...`; helpers carry
// --type=) and returns the binary that runs it. The binary comes from the command
// line, not from discovery, so a relaunch keeps the operator's engine choice
// (EIGHT_ENGINE=chromium on a host that also has Chrome) even when this watch's
// environment lacks that variable. Paths may contain spaces ("Google Chrome.app"),
// so the binary is everything before the first " --" flag, not the first field.
func chromeSeatLine(ln string) (pid int, bin string, ok bool) {
	ln = strings.TrimSpace(ln)
	if !hasFlag(ln, "--remote-debugging-port", "9333") || strings.Contains(ln, "--type=") {
		return 0, "", false
	}
	f := strings.SplitN(ln, " ", 2)
	if len(f) < 2 {
		return 0, "", false
	}
	pid, err := strconv.Atoi(f[0])
	if err != nil || pid <= 0 {
		return 0, "", false
	}
	cmd := strings.TrimSpace(f[1])
	bin = cmd
	if i := strings.Index(cmd, " --"); i >= 0 {
		bin = cmd[:i]
	}
	return pid, bin, true
}

// chromeSeat — the live chrome seat parent on :9333 (pid, binary), or 0 when gone.
func chromeSeat() (int, string) {
	out, err := exec.Command("ps", "-axo", "pid=,command=").Output()
	if err != nil {
		return 0, ""
	}
	for _, ln := range strings.Split(string(out), "\n") {
		if pid, bin, ok := chromeSeatLine(ln); ok {
			return pid, bin
		}
	}
	return 0, ""
}

// chromeGuard — the pure per-tick verdict (testable without the loop).
//
//	seen  — this watch has seen the seat alive AND answering on :9333 at least once
//	alive — the seat parent process exists on this tick
//	ready — :9333 accepts connections on this tick
//	gone  — consecutive ticks the process has been missing before this one
//
// A seat never seen is never started (dormant hosts stay dormant). A seen seat that
// is missing for TWO consecutive ticks (~30s) is relaunched — one tick of grace so an
// operator restarting the browser by hand is not raced by a second instance on the
// same profile. After a relaunch the count resets, so a seat that keeps dying is
// retried every two ticks, never in a tight loop.
func chromeGuard(seen, alive, ready bool, gone int) (relaunch, nowSeen bool, nowGone int) {
	if alive {
		return false, seen || ready, 0
	}
	if !seen {
		return false, false, 0
	}
	gone++
	if gone >= 2 {
		return true, true, 0
	}
	return false, true, gone
}

// hasFlag reports whether the command line carries --name=value as a WHOLE token:
// a plain substring test on "--remote-debugging-port=9333" also matched =93331, so
// a stray browser on such a port would have read as the seat parent and masked a
// dead :9333 (reviewer nit on #76 — it failed toward inaction, never a double start).
func hasFlag(cmdline, name, value string) bool {
	for _, tok := range strings.Fields(cmdline) {
		if tok == name+"="+value {
			return true
		}
	}
	return false
}
