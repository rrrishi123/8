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
