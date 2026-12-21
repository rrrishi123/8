package main

// relay_proven.go — rail:unproven-peer at the RELAY throat (higgs, ledger
// #11434 follow-up (2); the data flag is #108's peer.Proven).
//
// On a tokenless hub any tailnet source may beat as any host (peers.go takes
// no proof of its own), so a forged peer can advertise plausible tabs and
// panes; a prompt an operator types into such a row is QUEUED on that host's
// relay and handed to whoever beats as it. The relay drive gate does not help
// — the forger advertises drive=drive itself. So the write throat asks the one
// question that tells a forger from a host: was this peer's last beat judged by
// the hub's token? If not, typing to it needs the OPERATOR'S explicit word:
// {"confirm":"unproven"}, which the cockpit sends only after it has shown the
// UNVERIFIED label and the operator said yes. Reads, the peer's own pull and
// every other rail are untouched; on a tokened hub every peer is proven and
// this rail is silent. Denied targets are REPORTED with why, never dropped.

import "strings"

// relayConfirmUnproven is the exact confirm word a caller sends to type into an
// unproven peer's panes anyway. A word, not a bool, so an accidental `true`
// from an unrelated flag cannot stand in for the operator's decision.
const relayConfirmUnproven = "unproven"

// relayProvenAllowed — may a write be queued for peer `host`? PURE over the
// roster. Unknown host: allowed here (the relay's own gates and the peer's
// rails judge next, as today). Proven peer: allowed. Unproven peer: allowed
// only with the explicit confirm word; otherwise denied with the why a card
// can show.
func relayProvenAllowed(host, confirm string) (bool, string) {
	peerMu.Lock()
	p, known := peers[host]
	proven := known && p.Proven
	peerMu.Unlock()
	if !known || proven {
		return true, ""
	}
	if strings.TrimSpace(confirm) == relayConfirmUnproven {
		return true, ""
	}
	return false, "the peer's last beat was not judged by this hub's token (peers.go Proven) — the lane is UNVERIFIED; resend with {\"confirm\":\"unproven\"} once the operator has seen the label"
}
