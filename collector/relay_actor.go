package main

// relay_actor.go — IDENTITY and POSTURE across the relay hop (ring #11049 B2-B4,
// #11052, #11082).
//
// The finding: relayExecute ran a pulled command against the peer's own loopback
// with NO X-8-Actor. On the peer, handlePanesSend treats an undeclared loopback
// caller as the operator at the keyboard (foreign = false), so a hub-queued
// /panes/send typed into the peer's panes with NO rail able to see who asked —
// and nothing on the hub asked whether the peer had agreed to be driven at all
// (EIGHT_PEER_DRIVE gated /via only). Two small rails close it, both PURE at the
// core so they are tested without tmux or a live peer:
//
//   1. relayActorHeader — every relayed command carries an X-8-Actor: the hub-side
//      caller's actor, else "relay/<hub>", a label that is a mind of NO hub. The
//      peer's foreign-actor rail (R2, panes_rails.go hubActor) then judges it as
//      a stranger on the LAN, which is what it is. X-8-Relay names the hub.
//   2. relayDriveVerdict — the hub queues an INPUT command (typing, acting) only
//      for a peer whose card ADVERTISED drive=drive — the fail-closed rule /via
//      already applies (via.go viaAllowed). view / off / unadvertised: refused,
//      with why, as a rail verdict the caller can see.
//
// Cross-HOST peers only: a same-box federation is a tmux socket of one binary
// (the sockets PR), never a relay.

import (
	"encoding/json"
	"strings"
)

const relayActorPrefix = "relay/"

// relayActorHeader — the X-8-Actor a relayed command presents on the peer. PURE.
func relayActorHeader(by, hub string) string {
	if a := strings.TrimSpace(by); a != "" {
		return a
	}
	h := strings.TrimSpace(hub)
	if h == "" {
		h = "unknown"
	}
	return relayActorPrefix + h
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
