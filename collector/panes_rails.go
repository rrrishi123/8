package main

// panes_rails.go — the HARD rails of /panes/send (#10559 → #10561).
//
// The ring's finding: the rails ("never type into a pilot", "never into my own
// seat", "never fan out onto a work pane") lived in prose and memory, so every
// mind re-derived them as a MENU each time it meant "everyone" — and one seat
// froze 34h on that menu. An invariant you can select is not an invariant. So
// the rails move here, into the mechanism, where they are enforced silently and
// cannot be picked: a denied target comes back {pane, sent:false, why:"rail:…"}
// so the breach is OBSERVABLE, never silent and never a question.
//
//   rail:self          the caller's own seat (resolved from X-8-Actor) — never
//                      type over your own stop, even when you list yourself.
//   rail:pilot         a pilot/castle REPL — its protocol is JSON, not prose; a
//                      typed prompt is garbage to it and may be an act.
//   rail:not-a-mind    a bare shell / docker / ssh pane — the text would RUN.
//   rail:not-opted-in  fan-out ("all" / empty) only reaches minds in the
//                      allocator allowlist (~/.8/allocator-allowlist.txt); an
//                      EXPLICIT panes[] is the operator's choice and is not
//                      filtered by the registry. With no registry at all the
//                      fan-out is unfiltered (a one-pane install keeps working)
//                      and the reply says so.
//
// INTENT ("everyone" → which set) stays judgment: the default is "live minds,
// minus rails, minus self", act, and the per-pane reply is the undo surface.
// applyRails is PURE so the rails are tested without tmux.

import (
	"path/filepath"
	"strings"
)

// railVerdict is one target's fate in a /panes/send reply.
type railVerdict struct {
	Pane string `json:"pane"`
	Sent bool   `json:"sent"`
	Why  string `json:"why,omitempty"` // rail:<name> when denied by an invariant; "" otherwise
}

// railCtx is what the rails need to know about the field at send time.
type railCtx struct {
	self     string            // the caller's own pane id; "" = unknown (no self rail)
	cmdOf    map[string]string // pane id -> pane_current_command for every live pane
	optedIn  func(string) bool // pane -> allowlisted? nil = no registry (fan-out unfiltered)
	explicit bool              // the caller named its panes (vs "all"/empty fan-out)
	foreign  bool              // R2 (#10755): the X-8-Actor is not a mind of THIS hub — every target is denied
}

// pilotCmd — is this pane running a pilot (or its castle REPL)? Kept apart from
// harnessKind on purpose: a pilot is a seat but NOT a summonable mind, and every
// harnessKind caller means "mind".
func pilotCmd(cmd string) bool {
	switch strings.ToLower(filepath.Base(cmd)) {
	case "pilot", "pilot.exe", "castle", "castle.exe":
		return true
	}
	return false
}

// applyRails splits targets into the panes that may be driven and the ones an
// invariant denies (with why). Order of rails is fixed; the first that bites
// names the denial. A pane unknown to cmdOf passes here — sendPane's own
// paneAlive check is the next guard and refuses a dead id.
func applyRails(targets []string, rc railCtx) (ok []string, denied []railVerdict) {
	for _, p := range targets {
		cmd, known := rc.cmdOf[p]
		switch {
		case rc.foreign:
			denied = append(denied, railVerdict{Pane: p, Why: "rail:foreign-actor"})
		case rc.self != "" && p == rc.self:
			denied = append(denied, railVerdict{Pane: p, Why: "rail:self"})
		case known && pilotCmd(cmd):
			denied = append(denied, railVerdict{Pane: p, Why: "rail:pilot"})
		case known && harnessKind(cmd) == "":
			denied = append(denied, railVerdict{Pane: p, Why: "rail:not-a-mind"})
		case !rc.explicit && rc.optedIn != nil && !rc.optedIn(p):
			denied = append(denied, railVerdict{Pane: p, Why: "rail:not-opted-in"})
		default:
			ok = append(ok, p)
		}
	}
	return ok, denied
}

// hubActor — R2 (#10755): does this X-8-Actor name a mind of THIS hub? A pane id
// that exists on this tmux server, a declared name/alias/role that folds to a
// uuid, or a uuid that is live here (or declared here). Anything else — a peer,
// a stranger, a misspelling, a mind of another hub on the same box — is FOREIGN
// and /panes/send may not drive this hub's keyboards for it (the §5 line as a
// rail). KNOWN LIMIT, stated: two copies of one uuid on one box share the name,
// so a fed-B twin signing the plain name passes — identity must become
// uuid@account (philo #10773) before the rail can tell twins apart. Pure.
func hubActor(actor string, livePanes map[string]bool, liveUUIDs map[string]bool, declaredHere map[string]bool, resolve func(string) string) bool {
	actor = strings.TrimSpace(actor)
	if actor == "" {
		return false
	}
	if isPaneID(actor) {
		return livePanes[actor]
	}
	u := resolve(actor)
	if u == "" && len(actor) >= 32 && strings.Count(actor, "-") >= 4 {
		u = actor
	}
	if u == "" {
		return false
	}
	return liveUUIDs[u] || declaredHere[u]
}

// callerPane resolves the X-8-Actor of a request to the caller's own pane id:
// a bare "%N" is itself; a declared name or alias goes uuid → live pane. "" when
// undeclared or seat-less — then there is no self rail (honest, not guessed).
func callerPane(actor string) string {
	actor = strings.TrimSpace(actor)
	if actor == "" {
		return ""
	}
	if isPaneID(actor) {
		return actor
	}
	return paneForUUID(declaredUUID(actor))
}
