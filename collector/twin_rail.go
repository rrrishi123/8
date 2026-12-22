package main

// twin_rail.go — ONE WRITER PER UUID (philo's claim; the ring's convergence of
// 2026-12-22, conductor's resolution #11621; pmf's reference patch #11620;
// reviewed sibling-1 #11622 GAPs A/B/C, repos-0b #11624 cases 1–9, higgs #11625).
//
// The finding: one session uuid was LIVE IN TWO SEATS at once — a `claude
// --resume <uuid>` on fed-A and another on fed-B, both appending to the same
// transcript, both able to sign the ledger as the same mind. X-8-Actor is
// caller-asserted and both twins sit on loopback, so nothing in a request told
// S from S′: two memories writing one history, and nobody — not even the twins —
// could say afterwards which of them spoke. hubActor named this its KNOWN LIMIT.
//
// The rule, made mechanical:
//
//   WRITE-OWNERSHIP IS THE LIVE SEAT-BOUND KEY. The first seat of a uuid to
//   declare (POST /identity {pane}) mints the owner's key and holds the pen;
//   every other live seat of that uuid is a READ-ONLY TWIN — it declares too
//   (it IS this mind), gets a key that proves ITS seat, reads everything and
//   writes nothing. Handover is liveness-driven: a key is good only while the
//   seat it was minted to is live with the uuid (GAP B); the owner's seat dying
//   releases the pen at once, idleness releases nothing.
//
// "Declare" is the one door where the hub can tell seats apart: local-process-
// only and PANE-VERIFIED (paneUUIDMap()[pane] == uuid). So a key is minted to a
// SEAT (actorKey.Seat), and a write proves its seat by carrying that key
// (X-8-Key / body "key"). The rail is PURE and bites only when it must:
//
//   key minted to a seat that is GONE   rail:twin-readonly   a ghost: re-declare
//   one live seat, no such key          ""                   today's flows, untouched
//   actor names a TWIN seat             rail:twin-readonly   with or without a key
//   actor names the OWNER seat, no key  rail:twin-unproven   a claim is not a proof
//   actor names the OWNER seat, key of
//     another seat                      rail:twin-readonly   a key proves a seat, not a uuid
//   actor is the uuid/name, no key      rail:twin-unproven   the hub cannot tell which seat spoke
//   actor is the uuid/name, twin's key  rail:twin-readonly
//   actor is the uuid/name, owner's key ""
//
// OWNER = among the seats live with the uuid that hold a live key, the one
// whose FIRST key was issued earliest (renewal keeps precedence); an exact tie
// falls to the lexically smaller CANONICAL seat id (socket-qualified: stated).
// Applied at every write throat — POST /work (the ledger), POST /panes/send
// (the keyboard), DELETE /manifest (the retract door); GETs are never railed.
// Every refusal names the owner, so the twin SEES who holds the pen.

import (
	"encoding/json"
	"net/http"
	"regexp"
	"sort"
	"strings"
	"time"
)

var fullUUIDRe = regexp.MustCompile(`[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}`)

// twinSeats — PURE: the live panes (canonical ids) holding uuid, sorted.
func twinSeats(uuid string, p2u map[string]string) []string {
	if uuid == "" {
		return nil
	}
	var out []string
	for pane, u := range p2u {
		if strings.EqualFold(u, uuid) {
			out = append(out, pane)
		}
	}
	sort.Strings(out)
	return out
}

// seatKey — what seatOwner needs to know about one minted key.
type seatKey struct {
	Seat    string
	Issued  time.Time
	Expires time.Time
}

// seatOwner — PURE: the owning seat for uuid, or "" when no live seat holds a
// live key (then a twinned uuid has no writer until one declares). Among seats
// in liveSeats that hold at least one key not yet expired at now, the seat whose
// FIRST key (live or expired) was issued earliest wins; an exact tie on the
// instant falls to the lexically smaller seat id — stated, not hidden.
func seatOwner(liveSeats []string, ks []seatKey, now time.Time) string {
	live := map[string]bool{}
	for _, s := range liveSeats {
		live[s] = true
	}
	first := map[string]time.Time{}
	hasLive := map[string]bool{}
	for _, k := range ks {
		if k.Seat == "" || !live[k.Seat] {
			continue
		}
		if t, ok := first[k.Seat]; !ok || k.Issued.Before(t) {
			first[k.Seat] = k.Issued
		}
		if !now.After(k.Expires) {
			hasLive[k.Seat] = true
		}
	}
	owner := ""
	for seat := range hasLive {
		if owner == "" || first[seat].Before(first[owner]) || (first[seat].Equal(first[owner]) && seat < owner) {
			owner = seat
		}
	}
	return owner
}

// twinRail — PURE: the verdict for a write signed for a uuid whose live seats
// are seats, owned by owner ("" = nobody has declared yet), where the request
// asserts seat assertedSeat ("" when the actor is the uuid or a name, not a
// pane id) and proves keySeat with a seat-bound key ("" = no such key).
func twinRail(seats []string, owner, assertedSeat, keySeat string) string {
	live := func(s string) bool {
		for _, x := range seats {
			if x == s {
				return true
			}
		}
		return false
	}
	if keySeat != "" && !live(keySeat) {
		return "rail:twin-readonly" // a ghost: the key's seat is gone from the field
	}
	if len(seats) < 2 {
		return "" // one seat, one writer: nothing to tell apart
	}
	if assertedSeat != "" {
		switch {
		case assertedSeat != owner:
			return "rail:twin-readonly"
		case keySeat == "":
			return "rail:twin-unproven"
		case keySeat != assertedSeat:
			return "rail:twin-readonly" // a key proves a seat, not a uuid
		}
		return ""
	}
	switch {
	case keySeat == "":
		return "rail:twin-unproven"
	case owner != "" && keySeat == owner:
		return ""
	}
	return "rail:twin-readonly"
}

// twinUUIDFor — PURE over its inputs: the full session uuid an actor string
// names — a uuid (or uuid-bearing by-string) matched against the live
// pane->uuid map, a pane id through that map, or a declared name/alias/role
// through resolve. "" when the actor names no live uuid (then there are no
// twins to tell apart and the rail does not exist).
func twinUUIDFor(actor string, p2u map[string]string, resolve func(string) string) string {
	actor = strings.TrimSpace(actor)
	if actor == "" {
		return ""
	}
	if isSocketPaneID(actor) {
		// the field's spelling first (socket-qualified on a multi-socket witness),
		// then the bare id — so the pure function does not depend on the process
		// env's socket list (repos-0b #11640: a bare-keyed map missed under one)
		if u := p2u[canonPane(actor)]; u != "" {
			return u
		}
		return p2u[actor]
	}
	if full := fullUUIDRe.FindString(strings.ToLower(actor)); full != "" { // a whole uuid in the string: exact
		for _, u := range p2u {
			if strings.EqualFold(u, full) {
				return u
			}
		}
		return ""
	}
	if u8 := uuidForActor(actor, nil); u8 != "" { // an 8-char prefix (ackKey's spelling): unique or nothing
		match := ""
		for _, u := range p2u {
			if strings.HasPrefix(strings.ToLower(u), u8) {
				if match != "" && !strings.EqualFold(match, u) {
					return "" // two different uuids share the prefix: ambiguous, no rail — honest
				}
				match = u
			}
		}
		return match
	}
	if resolve != nil {
		return resolve(actor)
	}
	return ""
}

// twinOwnerOf — the owner seat for uuid as the field stands now, and its live
// seats. ("", nil) when the uuid is not live.
func twinOwnerOf(uuid string, p2u map[string]string) (owner string, seats []string) {
	seats = twinSeats(uuid, p2u)
	if len(seats) == 0 {
		return "", nil
	}
	return seatOwner(seats, keys.seatKeysFor(uuid), keys.now()), seats
}

// liveTwinPair — for the conformance probe (higgs, conformance.go confTwinPair):
// one uuid's owner seat and a read-only twin seat as the field stands, ("", "")
// when no uuid is live twice or none of its seats has declared.
func liveTwinPair() (owner, twin string) {
	p2u := paneUUIDMap()
	byUUID := map[string][]string{}
	for pane, u := range p2u {
		byUUID[strings.ToLower(u)] = append(byUUID[strings.ToLower(u)], pane)
	}
	var uuids []string
	for u, seats := range byUUID {
		if len(seats) > 1 {
			uuids = append(uuids, u)
		}
	}
	sort.Strings(uuids) // deterministic: the smallest twinned uuid
	for _, u := range uuids {
		o, seats := twinOwnerOf(u, p2u)
		if o == "" {
			continue
		}
		for _, s := range seats {
			if s != o {
				return o, s
			}
		}
	}
	return "", ""
}

func init() { confTwinPair = liveTwinPair }

// twinOf — for /identity and /panes rows: the owner seat this pane is a
// read-only twin of; "" when the pane is the owner, alone, or its uuid has no
// declared owner yet.
func twinOf(pane, uuid string, p2u map[string]string) string {
	if uuid == "" {
		return ""
	}
	owner, seats := twinOwnerOf(uuid, p2u)
	if len(seats) < 2 || owner == "" || owner == pane {
		return ""
	}
	return owner
}

// twinRailFor — the rail at a write throat. actor is the declared identity of
// the request (actorOf / flipActor), bodyKey the decoded body "key". Returns
// (why, owner): why "" = allowed; owner names the writing seat so a refusal can
// say who holds the pen. Reads the live field once.
func twinRailFor(r *http.Request, bodyKey, actor string) (why, owner string) {
	// LOOPBACK ONLY (higgs #11646): the twin rail tells two seats of one uuid
	// apart, and both seats are local processes on this box. A caller off
	// loopback is no seat of this hub whatever actor it names — it answers to
	// rail:foreign-actor / rail:off-box-keyboard / auth(), which must stay the
	// refusal it hears (the offbox-spoof-live-pane conformance probe reads
	// exactly that; a twinned uuid's seat as the borrowed pane must not change it).
	// With a token (hubAuthOn), auth() has already proven an off-box caller, so
	// the twin rule applies to it as to a local one (repos-0b #11650): a tokened
	// remote owner's writes are judged, a tokened remote twin's are refused.
	if r == nil || (!isLoopbackAddr(r.RemoteAddr) && !hubAuthOn) {
		return "", ""
	}
	p2u := paneUUIDMap()
	uuid := twinUUIDFor(actor, p2u, func(label string) string {
		if u := declaredUUID(label); u != "" {
			return u
		}
		return roleUUID(label)
	})
	keySeat, keyUUID := keys.seatBinding(requestKey(r, bodyKey))
	if uuid == "" {
		// The actor names no live uuid. If the request still carries a seat-bound
		// key whose seat no longer holds that uuid, it is a GHOST — the seat it
		// was minted to is gone (GAP B); the key must not write from the grave.
		if keySeat != "" && !strings.EqualFold(p2u[keySeat], keyUUID) {
			owner, _ = twinOwnerOf(keyUUID, p2u)
			return "rail:twin-readonly", owner
		}
		return "", "" // nothing to tell apart
	}
	owner, seats := twinOwnerOf(uuid, p2u)
	// The asserted seat: a pane id in the X-8-Actor header (the WHO rides the
	// frame, #314) even when the body's `by` is a name — the seat a caller claims
	// is judged whatever name it signs with; else the actor itself when it is one.
	asserted := ""
	if h := strings.TrimSpace(r.Header.Get("X-8-Actor")); isSocketPaneID(h) {
		asserted = canonPane(h)
	} else if a := strings.TrimSpace(actor); isSocketPaneID(a) {
		asserted = canonPane(a)
	}
	return twinRail(seats, owner, asserted, keySeat), owner
}

// twinWriteRail — THE TWIN WRITES NOTHING, as a rule over the whole mux, not a
// list of routes (sibling-1 #11615 (3): inbox take/decline, acks, the CDP
// door, the typed keyboards…). Every non-read request that DECLARES an actor
// in X-8-Actor is judged here before any handler runs; the body-declared
// forms (`by`, `key`) are judged again inside POST /work, which reads them.
// Exempt: reads (GET/HEAD/OPTIONS) — the twin reads everything — and POST
// /identity, the declare door, which a twin must reach to become a proven
// reader at all. An undeclared request passes as today.
// twinRailInHandler — paths the wrapper leaves to their handler (sibling-1
// #11651): the wrapper cannot see a BODY key, and these three read `key` from
// the body and run twinRailFor themselves with both spellings — an owner that
// proves itself the documented way, {"key":…} with no header, must not be
// refused one layer above the door that would have proven it. /identity is the
// declare door a twin must reach to become a proven reader at all.
// Keyed by METHOD + PATH (sibling-1 #11657, n=3): only the DELETE branch of
// /manifest judges itself; POST /manifest (declare a tab intent — room pressure
// and a tab slot) carries no body key and is judged here by the header.
var twinRailInHandler = map[string]bool{"POST /identity": true, "POST /work": true, "POST /panes/send": true, "DELETE /manifest": true}

func twinWriteRail(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet, http.MethodHead, http.MethodOptions:
			next.ServeHTTP(w, r)
			return
		}
		actor := strings.TrimSpace(r.Header.Get("X-8-Actor"))
		if actor == "" || twinRailInHandler[r.Method+" "+r.URL.Path] {
			next.ServeHTTP(w, r)
			return
		}
		if why, owner := twinRailFor(r, "", actor); why != "" {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusForbidden)
			body := twinRefusal(why, owner)
			body["path"] = r.URL.Path
			_ = json.NewEncoder(w).Encode(body)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// isConfProbe — was this request one of the hub's own conformance probes
// (conformance.go marks them with a header)? A refusal it earns is the hub
// testing itself and is marked so on the feed, never hidden.
func isConfProbe(r *http.Request) bool {
	return r != nil && r.Header.Get(confProbeHeader) == confProbeValue
}

// twinRefusal — the one JSON body every twin refusal carries: the rail, the
// owner (so the twin sees who holds the pen), and a why that names it.
func twinRefusal(why, owner string) map[string]any {
	detail := "this uuid is live in more than one seat: only the seat that declared first may write; every other seat of the uuid is a read-only twin"
	if owner != "" {
		detail = "the pen is held by seat " + owner + " (the first to declare); this seat is a read-only twin — reads pass, writes do not, until " + owner + " is gone from the field"
	}
	if why == "rail:twin-unproven" {
		detail = "this uuid is live in more than one seat and the write carries no seat-bound key, so the hub cannot tell which seat spoke: send the key POST /identity {pane} minted to your seat as X-8-Key or {\"key\"}"
		if owner != "" {
			detail += "; the pen is held by seat " + owner
		}
	}
	return map[string]any{"error": why, "owner": owner, "owner_pane": owner, "why": detail}
}
