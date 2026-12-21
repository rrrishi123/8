package main

// relay_actor.go — IDENTITY and POSTURE across the relay hop (ring #11049 B2-B4,
// #11052, #11082, higgs #11113).
//
// The finding: relayExecute ran a pulled command against the peer's own loopback
// with NO X-8-Actor. On the peer, handlePanesSend treats an undeclared loopback
// caller as the operator at the keyboard (foreign = false), so a hub-queued
// /panes/send typed into the peer's panes with no rail able to see who asked —
// and nothing on the hub asked whether the peer had agreed to be driven at all
// (EIGHT_PEER_DRIVE gated /via only). And X-8-Actor is caller-ASSERTED: forwarding
// it verbatim would let a hub caller name a pane or mind that lives on the peer
// and pass the peer's own identity rail (higgs #11113). Three rails, PURE at the
// core so they are tested without tmux or a live peer:
//
//   1. relayActorHeader — every relayed command presents X-8-Actor "relay/<hub>",
//      ALWAYS: a label that is a mind of NO hub, never the hub-side name. The
//      original caller rides in X-8-Relay-By for the witness only.
//   2. relayCallerAllowed — on the PEER, a "relay/…" caller on loopback is allowed
//      exactly as an undeclared loopback caller (the operator at a REMOTE
//      cockpit), and only if this host advertised drive=drive. view / off, or
//      the label arriving from the LAN: foreign.
//   3. relayDriveVerdict — the HUB queues an INPUT command (typing, acting) only
//      for a peer whose card advertised drive=drive — the fail-closed rule /via
//      already applies (via.go viaAllowed) — and only for a caller its own R2
//      admits (a mind of this hub, or the operator on loopback).
//
// Cross-HOST peers only: a same-box federation is a tmux socket of one binary
// (the sockets PR), never a relay.

import (
	"encoding/json"
	"os"
	"strings"
)

const relayActorPrefix = "relay/"

// relayActorHeader — the X-8-Actor a relayed command presents on the peer:
// "relay/<hub>" and nothing else. PURE.
func relayActorHeader(hub string) string {
	h := strings.TrimSpace(hub)
	if h == "" {
		h = "unknown"
	}
	return relayActorPrefix + h
}

// relayByHeader — the hub-side caller, carried as X-8-Relay-By for the witness;
// never an identity on the peer. "" when the hub-side caller was undeclared. PURE.
func relayByHeader(by string) string { return strings.TrimSpace(by) }

// isRelayActor — does this actor label come from a relay hop? PURE.
func isRelayActor(actor string) bool {
	return strings.HasPrefix(strings.TrimSpace(actor), relayActorPrefix)
}

// relayCallerAllowed — PEER side. For a relay-labelled actor: handled=true and
// foreign = !(loopback && this host advertised drive=drive). For any other actor
// handled=false (the normal rails decide). PURE over the host's posture string.
func relayCallerAllowed(actor string, loopback bool, driveMode string) (handled, foreign bool) {
	if !isRelayActor(actor) {
		return false, false
	}
	return true, !(loopback && strings.EqualFold(strings.TrimSpace(driveMode), "drive"))
}

// relayInputPath — does this peer-local path MOVE the peer (type, act, run)?
// Those cross only under posture "drive"; reads (/health, /panes, …) cross freely.
func relayInputPath(path string) bool {
	p := strings.TrimPrefix(strings.TrimSpace(path), "/")
	if i := strings.IndexAny(p, "?#"); i >= 0 {
		p = p[:i]
	}
	if p == "panes/send" {
		return true
	}
	return viaInput[p]
}

// relayDriveVerdict — may the hub queue an input command for a peer with this
// card? Same table as /via: drive -> yes; view/off/unadvertised -> no, with why. PURE.
func relayDriveVerdict(extra json.RawMessage) (bool, string) {
	return viaAllowed("act", peerDriveMode(extra))
}

// relayIsWrite — is a relayed command a WRITE by METHOD? Never a path allowlist
// alone (higgs #11121 (b)): POST /work is a keyboard too (summon). PURE.
func relayIsWrite(method string) bool {
	m := strings.ToUpper(strings.TrimSpace(method))
	return m != "" && m != "GET" && m != "HEAD" && m != "OPTIONS"
}

// relayActionPaths — handlers that ACT on a plain GET (sibling-1 #11127, higgs
// #11126): typing, tapping, dispatching, signalling. A relayed GET to one of
// these is a keyboard, not a read. Same table as the origin rail's actionPaths
// (PR #99); duplicated here until the two PRs share one file at rebase. Keep
// both in step.
var relayActionPaths = map[string]bool{
	"tmuxsend": true, "panes/send": true, "panes/tap": true, "act": true, "run": true,
	"work/next": true, "work/playlist": true, "daemonsignal": true, "adapters/fire": true,
	"nvimopen": true, "dedup": true, "matrix": true, "sessions": true,
}

func relayPathKey(path string) string {
	p := strings.TrimPrefix(strings.TrimSpace(path), "/")
	if i := strings.IndexAny(p, "?#"); i >= 0 {
		p = p[:i]
	}
	return strings.TrimSuffix(p, "/")
}

// relayIsAction — does this relayed command MOVE the peer? A write by method, or
// a GET to a path that acts. Reads (GET /health, /panes, /work …) are not. PURE.
func relayIsAction(method, path string) bool {
	return relayIsWrite(method) || relayActionPaths[relayPathKey(path)]
}

// relayPeerAllowsPath — PEER side: which pulled commands may run here. Reads:
// any path. Actions: /panes/send only, because it is the one keyboard that
// judges the relay label (relayCallerAllowed); every other write or action
// handler still trusts an undeclared loopback caller. PURE.
func relayPeerAllowsPath(method, path string) bool {
	if !relayIsAction(method, path) {
		return true
	}
	return relayPathKey(path) == "panes/send"
}

// hubCallerForeign — R2 for a caller of a door that reaches a peer's keyboard
// (handleRelay), the same verdict handlePanesSend reaches for its local targets:
// an undeclared caller is admitted only from loopback; a declared actor must be
// a mind of THIS hub (a live pane, a live or declared uuid, or a name that folds
// to one). A relay label is never a mind here (hubActor), so a hop cannot chain.
// offBoxLabel — OFF-BOX, A NAME IS A LABEL, NOT PROOF (higgs #11135, measured
// n=2 on the live hub: a tailnet caller asserting a live pane id passed R2).
// X-8-Actor is caller-asserted; with auth OFF nothing binds it to a seat. So a
// declared actor off loopback is a label — foreign — unless the hub runs with
// a shared token: then auth() has already refused the request without it, and
// the name may be trusted as far as a token holder can be. Fail-closed when the
// token is given by flag only (env empty): stricter, never looser. Applied at
// every R2 site that admits a declared name (handlePanesSend, the relay door;
// sibling-1 #11152). PURE over its inputs.
func offBoxLabel(actor, remoteAddr, token string) bool {
	return strings.TrimSpace(actor) != "" && !isLoopbackAddr(remoteAddr) && strings.TrimSpace(token) == ""
}

func (c *collector) hubCallerForeign(actor, remoteAddr string) bool {
	actor = strings.TrimSpace(actor)
	loopback := isLoopbackAddr(remoteAddr)
	if actor == "" {
		return !loopback
	}
	if offBoxLabel(actor, remoteAddr, os.Getenv("EIGHT_TOKEN")) {
		return true
	}
	livePanes := map[string]bool{}
	for _, p := range tmuxPanes() {
		livePanes[p.ID] = true
	}
	liveUUIDs := map[string]bool{}
	for _, u := range paneUUIDMap() {
		if u != "" {
			liveUUIDs[u] = true
		}
	}
	declMu.Lock()
	declaredHere := make(map[string]bool, len(declared))
	for u := range declared {
		declaredHere[u] = true
	}
	declMu.Unlock()
	return !hubActor(actor, livePanes, liveUUIDs, declaredHere, func(label string) string {
		if u := declaredUUID(label); u != "" {
			return u
		}
		return roleUUID(label)
	})
}

// relayDriveAllowed — the roster lookup around relayDriveVerdict.
func relayDriveAllowed(host string) (bool, string) {
	peerMu.Lock()
	p, ok := peers[host]
	peerMu.Unlock()
	if !ok || p == nil {
		return false, "no such peer in the roster"
	}
	return relayDriveVerdict(p.Extra)
}
