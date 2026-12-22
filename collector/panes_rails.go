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
//   rail:foreign-socket  (tmux_sockets.go) on a witness that probes several tmux
//                      servers, a pane on another server than the caller's own
//                      seat: a DECLARED actor never crosses (fed-A minds do not
//                      type into fed-B keyboards — the #88 line as a rail); an
//                      UNDECLARED loopback caller (the operator at the cockpit)
//                      crosses only by NAMING the socket ("fedB/%N") in an
//                      explicit list; fan-out never crosses. One-socket installs
//                      never see this rail.
//
// INTENT ("everyone" → which set) stays judgment: the default is "live minds,
// minus rails, minus self", act, and the per-pane reply is the undo surface.
// applyRails is PURE so the rails are tested without tmux.

import (
	"net/http"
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
	// rail:foreign-socket (multi-socket hubs only; nil sockOf = one server, no rail)
	sockOf     map[string]string // pane id -> socket name for every live pane
	callerSock string            // the socket the caller's seat is on; the default server's name when undeclared
	loopback   bool              // the caller is UNDECLARED and on loopback (the cockpit / the operator)
}

// crossesSocket — does driving p cross from the caller's server to another?
// Pure. A target the field does not know passes (sendPane's paneAlive refuses
// it next); a target on the caller's own server passes; across servers only an
// undeclared loopback caller passes, and only by naming the socket in an
// explicit list.
func (rc railCtx) crossesSocket(p string) bool {
	if rc.sockOf == nil {
		return false
	}
	target, known := rc.sockOf[p]
	if !known || target == rc.callerSock {
		return false
	}
	if rc.self != "" || !rc.loopback {
		return true // a seated or declared actor never crosses
	}
	return !(rc.explicit && strings.Contains(p, "/"))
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
		case rc.crossesSocket(p):
			denied = append(denied, railVerdict{Pane: p, Why: "rail:foreign-socket"})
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

// seatProven — PROOF OF SEAT for the socket rail (repos-0b #11137, higgs
// #11135): X-8-Actor is caller-asserted, so a caller could NAME a live seat on
// the far server ("fedB/%2") and be placed there by the rail. On a multi-socket
// witness a claimed seat therefore places the caller on its server only when
// the request carries that seat's own ephemeral key (keys.go: minted by POST
// /identity to a pane-verified live session, presented as X-8-Key or the body's
// "key", verified live and bound to the seat's uuid). An unproven claim is
// still a declared actor — it stays on the DEFAULT server and never crosses.
// One-socket witnesses never ask (the rail does not exist there). Pure over
// the request, the key organ and the live pane->uuid map.
func seatProven(r *http.Request, bodyKey, self string) bool {
	key := requestKey(r, bodyKey)
	if key == "" || self == "" {
		return false
	}
	u := paneUUIDMap()[canonPane(self)]
	if len(u) < 8 {
		return false
	}
	ok, _ := keys.verify(key, strings.ToLower(u[:8]))
	return ok
}

// localProcessCaller — PURE over the request: a process on this box talking
// to the hub directly (curl, the wire, a mind's own tool) — loopback, and none
// of the headers every browser attaches (Origin on a fetch/POST, Sec-Fetch-Mode
// on every request). This is the proof of presence POST /identity relies on
// (higgs #11157): the uuid is public, being local is not.
func localProcessCaller(r *http.Request) bool {
	return isLoopbackAddr(r.RemoteAddr) &&
		strings.TrimSpace(r.Header.Get("Origin")) == "" &&
		strings.TrimSpace(r.Header.Get("Sec-Fetch-Mode")) == ""
}

// hubAuthOn — set by main from -token/$EIGHT_TOKEN: when true, auth() already
// refused every tokenless write, so a caller that reached a handler off-box has
// proven itself. When false (auth OFF, local-dev), an off-box caller is a
// stranger on the tailnet whatever X-8-Actor it asserts (higgs #11135).
var hubAuthOn bool

// offBoxKeyboard — rail:off-box-keyboard (higgs #11166, pmf #11169): on a hub
// without a token, a caller off loopback may post text to the ledger but may
// not reach a KEYBOARD through it — route work to a pane (assignee / notify:
// the router, inbox and auto-summon type) or flip an item to doing (the
// operator flip summons). #99's origin rail covers browsers on this box; this
// covers the tailnet. PURE over the request and the token flag.
func offBoxKeyboard(r *http.Request) bool {
	return !hubAuthOn && !isLoopbackAddr(r.RemoteAddr)
}

// callerSockFor — the server the socket rail places this caller on: its
// proven seat's server, else the default server (an unproven or seat-less
// claim, or the cockpit).
func callerSockFor(r *http.Request, bodyKey, self string) string {
	if self != "" && seatProven(r, bodyKey, self) {
		return socketOf(self)
	}
	return defaultSock().Name
}

// socketRailForTarget — rail:foreign-socket at the LEDGER's write throat (pmf
// #11114): routing an item to a pane — an assignee, a notify target — is the
// second keyboard, because the router, the inbox and the auto-summon all end in
// sendToPane with no caller in hand. So the rail is applied where the caller
// still is: a declared actor may not route work to a pane on a server other
// than its own PROVEN seat's (seatProven); an undeclared loopback caller (the
// cockpit) may, by naming the socket ("fedB/%N"). "" = allowed. A one-socket
// witness, an empty target or a name that resolves to no live pane: allowed
// (paneAlive judges those later, as today).
func (c *collector) socketRailForTarget(r *http.Request, bodyKey, target string) string {
	target = strings.TrimSpace(target)
	if !multiSocket() || target == "" {
		return ""
	}
	pane := resolveAssignee(target)
	if pane == "" || !isSocketPaneID(pane) {
		return ""
	}
	pane = canonPane(pane)
	actor := actorOf(r, "")
	rc := railCtx{
		self:     callerPane(actor),
		sockOf:   map[string]string{pane: socketOf(pane)},
		explicit: strings.Contains(target, "/"), // the caller NAMED the socket
	}
	if actor == "" {
		rc.loopback = isLoopbackAddr(r.RemoteAddr)
	}
	rc.callerSock = callerSockFor(r, bodyKey, rc.self)
	if rc.crossesSocket(pane) {
		return "rail:foreign-socket"
	}
	return ""
}

// hubActor — R2 (#10755): does this X-8-Actor name a mind of THIS hub? A pane id
// that exists on this tmux server, a declared name/alias/role that folds to a
// uuid, or a uuid that is live here (or declared here). Anything else — a peer,
// a stranger, a misspelling, a mind of another hub on the same box — is FOREIGN
// and /panes/send may not drive this hub's keyboards for it (the §5 line as a
// rail). Two copies of one uuid on one box share the name, so this rail alone
// cannot tell a fed-B twin from the fed-A seat — that is twin_rail.go's job
// (one writer per uuid: the seat that declared first holds the pen, proven by
// its seat-bound key; every other seat of the uuid is read-only). Pure.
func hubActor(actor string, livePanes map[string]bool, liveUUIDs map[string]bool, declaredHere map[string]bool, resolve func(string) string) bool {
	actor = strings.TrimSpace(actor)
	if actor == "" {
		return false
	}
	if isSocketPaneID(actor) { // "%N" (the default server's) or "<socket>/%N"
		return livePanes[canonPane(actor)]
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
	if isSocketPaneID(actor) {
		return canonPane(actor)
	}
	return paneForUUID(declaredUUID(actor))
}
