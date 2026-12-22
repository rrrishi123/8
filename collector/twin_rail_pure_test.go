package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"
)

// One writer per uuid (philo's claim, ledger #11620): the first seat to declare
// owns the write; the uuid's other live seats are read-only twins. Pure tables
// first, then the real write throat with the live field swapped in.

const (
	twinFixUUID = "00000000-0000-4000-8000-0000000e125a" // the twinned mind (fixture uuid, zero-prefixed)
	soloFixUUID = "00000000-0000-4000-8000-0000000f9129" // a mind with one seat
	fixSeatA    = "%13"
	fixSeatB    = "%14" // two seats on ONE server (two resumes in one tmux) — the one-socket test registry; the two-server spelling is repos-0b's rig
)

func fixField() map[string]string {
	return map[string]string{fixSeatA: twinFixUUID, fixSeatB: twinFixUUID, "%81": soloFixUUID}
}

func TestTwinSeats(t *testing.T) {
	if got := twinSeats(twinFixUUID, fixField()); !reflect.DeepEqual(got, []string{fixSeatA, fixSeatB}) {
		t.Fatalf("twinSeats = %v", got)
	}
	if got := twinSeats(soloFixUUID, fixField()); !reflect.DeepEqual(got, []string{"%81"}) {
		t.Fatalf("solo = %v", got)
	}
	if got := twinSeats("", fixField()); got != nil {
		t.Fatalf("empty uuid = %v, want nil", got)
	}
	if got := twinSeats(strings.ToUpper(twinFixUUID), fixField()); len(got) != 2 {
		t.Fatalf("case-insensitive match = %v", got)
	}
}

func TestSeatOwner(t *testing.T) {
	t0 := time.Date(2026, 12, 22, 17, 0, 0, 0, time.UTC)
	min := func(m int) time.Time { return t0.Add(time.Duration(m) * time.Minute) }
	live := []string{fixSeatA, fixSeatB}
	ks := func(k ...seatKey) []seatKey { return k }

	// nobody declared: no owner
	if got := seatOwner(live, nil, min(5)); got != "" {
		t.Fatalf("no keys → owner %q, want none", got)
	}
	// the first seat to declare owns
	a0 := seatKey{Seat: fixSeatA, Issued: min(0), Expires: min(60)}
	b1 := seatKey{Seat: fixSeatB, Issued: min(1), Expires: min(61)}
	if got := seatOwner(live, ks(a0, b1), min(5)); got != fixSeatA {
		t.Fatalf("first declarer → %q, want %s", got, fixSeatA)
	}
	// order of the key list does not matter
	if got := seatOwner(live, ks(b1, a0), min(5)); got != fixSeatA {
		t.Fatalf("order-independent → %q", got)
	}
	// renewal keeps precedence: A re-declares at +50 (later than B's first key)
	a50 := seatKey{Seat: fixSeatA, Issued: min(50), Expires: min(110)}
	if got := seatOwner(live, ks(a0, b1, a50), min(70)); got != fixSeatA {
		t.Fatalf("renewed owner → %q, want %s (first issuance decides)", got, fixSeatA)
	}
	// the owner lets every key expire: ownership passes to the twin that still holds one
	b70 := seatKey{Seat: fixSeatB, Issued: min(70), Expires: min(130)}
	if got := seatOwner(live, ks(a0, b1, b70), min(65)); got != fixSeatB {
		t.Fatalf("expired owner → %q, want %s", got, fixSeatB)
	}
	// the owner's seat dies: the twin owns even while A's key is still live
	if got := seatOwner([]string{fixSeatB}, ks(a0, b1), min(5)); got != fixSeatB {
		t.Fatalf("dead owner seat → %q, want %s", got, fixSeatB)
	}
	// a key bound to no seat (legacy mint) never owns
	legacy := seatKey{Seat: "", Issued: min(-10), Expires: min(50)}
	if got := seatOwner(live, ks(legacy, b1), min(5)); got != fixSeatB {
		t.Fatalf("seat-less key → %q, want %s", got, fixSeatB)
	}
	// exact tie on the instant: lexically smaller seat, stated
	bTie := seatKey{Seat: fixSeatB, Issued: min(0), Expires: min(60)}
	if got := seatOwner(live, ks(bTie, a0), min(5)); got != fixSeatA {
		t.Fatalf("tie → %q, want %s (lexical)", got, fixSeatA)
	}
}

func TestTwinRail(t *testing.T) {
	one := []string{fixSeatA}
	two := []string{fixSeatA, fixSeatB}
	for _, tc := range []struct {
		seats                        []string
		owner, assertedSeat, keySeat string
		want                         string
	}{
		// one seat, one writer: keyless writes as today, with or without an asserted seat
		{one, "", "", "", ""},
		{one, fixSeatA, fixSeatA, "", ""},
		{one, fixSeatA, "", fixSeatA, ""},
		// a key minted to a seat that is GONE is a ghost, even when only one seat is left (GAP B)
		{one, fixSeatA, "", fixSeatB, "rail:twin-readonly"},
		{two, fixSeatA, "", "%15", "rail:twin-readonly"},
		// twinned, the actor is the uuid or a name (no seat asserted)
		{two, "", "", "", "rail:twin-unproven"},             // nobody declared, no key: nobody writes
		{two, fixSeatA, "", "", "rail:twin-unproven"},       // owner exists, write carries no key
		{two, fixSeatA, "", fixSeatA, ""},                   // the owner's key passes
		{two, fixSeatA, "", fixSeatB, "rail:twin-readonly"}, // the twin's key
		{two, "", "", fixSeatB, "rail:twin-readonly"},       // a live key but no owner (none declared yet): not a writer
		// twinned, the actor asserts a seat (a pane id)
		{two, fixSeatA, fixSeatB, "", "rail:twin-readonly"},       // the twin seat, no key: readonly, the reason a reader can act on
		{two, fixSeatA, fixSeatB, fixSeatB, "rail:twin-readonly"}, // the twin seat with its own key
		{two, fixSeatA, fixSeatA, "", "rail:twin-unproven"},       // claims the owner's seat, proves nothing
		{two, fixSeatA, fixSeatA, fixSeatB, "rail:twin-readonly"}, // claims the owner's seat with the twin's key: a key proves a seat, not a uuid
		{two, fixSeatA, fixSeatA, fixSeatA, ""},                   // the owner, proven
		{two, "", fixSeatA, fixSeatA, "rail:twin-readonly"},       // no owner yet (its key expired): not a writer until it re-declares
	} {
		if got := twinRail(tc.seats, tc.owner, tc.assertedSeat, tc.keySeat); got != tc.want {
			t.Errorf("twinRail(%v,%q,%q,%q) = %q, want %q", tc.seats, tc.owner, tc.assertedSeat, tc.keySeat, got, tc.want)
		}
	}
}

func TestTwinUUIDFor(t *testing.T) {
	p2u := fixField()
	resolve := func(label string) string {
		if label == "pmf" {
			return twinFixUUID
		}
		return ""
	}
	for actor, want := range map[string]string{
		"pmf (" + twinFixUUID + ") fed-A %13":  twinFixUUID, // the ledger by-string
		strings.ToUpper(twinFixUUID):           twinFixUUID, // a whole uuid, any case
		twinFixUUID[:8]:                        "",          // the 8-char prefix is shared by BOTH fixture uuids: ambiguous → no rail, never a guess
		"%13":                                  twinFixUUID, // a pane id through the field
		"pmf":                                  twinFixUUID, // a declared name
		"00000000-0000-4000-8000-00000000dead": "",          // a uuid no live pane holds
		"nobody":                               "",
		"":                                     "",
	} {
		if got := twinUUIDFor(actor, p2u, resolve); got != want {
			t.Errorf("twinUUIDFor(%q) = %q, want %q", actor, got, want)
		}
	}
}

// keysSeatBinding — a key minted to a seat answers seatOf; a legacy mint answers "".
func TestKeysSeatBinding(t *testing.T) {
	now := time.Date(2026, 12, 22, 17, 0, 0, 0, time.UTC)
	k := &keyring{now: func() time.Time { return now }, file: nil}
	a := k.mintSeat(twinFixUUID, fixSeatA)
	b := k.mintSeat(twinFixUUID, fixSeatB)
	legacy := k.mint(soloFixUUID)
	if got := k.seatOf(a.Key); got != fixSeatA {
		t.Fatalf("seatOf(a) = %q", got)
	}
	if got := k.seatOf(b.Key); got != fixSeatB {
		t.Fatalf("seatOf(b) = %q", got)
	}
	if got := k.seatOf(legacy.Key); got != "" {
		t.Fatalf("legacy seatOf = %q, want \"\"", got)
	}
	if got := k.seatOf("not-a-key"); got != "" {
		t.Fatalf("unknown key seatOf = %q", got)
	}
	now = now.Add(keyTTL + time.Second) // expired: the seat is no longer proven by it
	if got := k.seatOf(a.Key); got != "" {
		t.Fatalf("expired key still proves seat %q", got)
	}
	if sk := k.seatKeysFor(twinFixUUID); len(sk) != 2 || sk[0].Seat != fixSeatA || sk[1].Seat != fixSeatB {
		t.Fatalf("seatKeysFor = %+v", sk)
	}
	// the old verify contract is unchanged by the seat
	if ok, _ := k.verify(b.Key, strings.ToLower(twinFixUUID[:8])); ok {
		t.Fatalf("expired key verified")
	}
}

// The write throat: POST /work through the real handler, the live field swapped
// for a twinned uuid. The twin reads everything and writes nothing; the owner
// writes; a keyless write in a twinned name is refused; a solo mind is untouched.
func TestHandleWorkTwinRail(t *testing.T) {
	isolateHome(t, t.TempDir())
	writeWork([]workItem{{ID: 1, Text: "an open proposal", Kind: "task", Status: "todo", By: "%81"}})
	oldP2U := paneUUIDMap
	paneUUIDMap = fixField
	t.Cleanup(func() { paneUUIDMap = oldP2U })
	now := time.Date(2026, 12, 22, 17, 0, 0, 0, time.UTC)
	oldKeys := keys
	keys = &keyring{now: func() time.Time { return now }, file: nil}
	t.Cleanup(func() { keys = oldKeys })

	c := &collector{}
	post := func(body string, hdr map[string]string) (*httptest.ResponseRecorder, map[string]any) {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/work", strings.NewReader(body))
		req.RemoteAddr = "127.0.0.1:50000"
		for k, v := range hdr {
			req.Header.Set(k, v)
		}
		c.handleWork(rec, req)
		var m map[string]any
		_ = json.Unmarshal(rec.Body.Bytes(), &m)
		return rec, m
	}
	count := func() int {
		var items []workItem
		b, _ := os.ReadFile(workFile())
		_ = json.Unmarshal(b, &items)
		return len(items)
	}
	by := "pmf (" + twinFixUUID + ") fed-A %13"

	// twinned, nobody has declared, no key: refused, nothing inscribed
	rec, m := post(`{"text":"from a twin, unproven","by":"`+by+`"}`, map[string]string{"X-8-Actor": twinFixUUID})
	if rec.Code != http.StatusForbidden || m["error"] != "rail:twin-unproven" || count() != 1 {
		t.Fatalf("unproven twin write: HTTP %d %v, items=%d", rec.Code, m, count())
	}
	// a solo mind with no key writes as today
	rec, _ = post(`{"text":"solo mind, keyless","by":"repos-0b (`+soloFixUUID+`) %81"}`, map[string]string{"X-8-Actor": soloFixUUID})
	if rec.Code != http.StatusOK || count() != 2 {
		t.Fatalf("solo keyless write: HTTP %d, items=%d", rec.Code, count())
	}
	// an undeclared caller (the cockpit) writes as today
	rec, _ = post(`{"text":"operator note"}`, nil)
	if rec.Code != http.StatusOK || count() != 3 {
		t.Fatalf("undeclared write: HTTP %d, items=%d", rec.Code, count())
	}
	// seat A declares first (mint), seat B a minute later
	ka := keys.mintSeat(twinFixUUID, fixSeatA)
	now = now.Add(time.Minute)
	kb := keys.mintSeat(twinFixUUID, fixSeatB)
	// the owner writes — header key
	rec, _ = post(`{"text":"owner, header key","by":"`+by+`"}`, map[string]string{"X-8-Actor": twinFixUUID, "X-8-Key": ka.Key})
	if rec.Code != http.StatusOK || count() != 4 {
		t.Fatalf("owner write: HTTP %d, items=%d", rec.Code, count())
	}
	// the owner writes — body key
	rec, _ = post(`{"text":"owner, body key","by":"`+by+`","key":"`+ka.Key+`"}`, map[string]string{"X-8-Actor": twinFixUUID})
	if rec.Code != http.StatusOK || count() != 5 {
		t.Fatalf("owner body-key write: HTTP %d, items=%d", rec.Code, count())
	}
	// the twin is read-only: refused, the owner named, nothing inscribed
	rec, m = post(`{"text":"twin tries","by":"`+by+`"}`, map[string]string{"X-8-Actor": twinFixUUID, "X-8-Key": kb.Key})
	if rec.Code != http.StatusForbidden || m["error"] != "rail:twin-readonly" || m["owner"] != fixSeatA || count() != 5 {
		t.Fatalf("twin write: HTTP %d %v, items=%d", rec.Code, m, count())
	}
	// the twin's ack and flip are writes too
	rec, m = post(`{"id":1,"ack":"agree","by":"`+by+`","key":"`+kb.Key+`"}`, nil)
	if rec.Code != http.StatusForbidden || m["error"] != "rail:twin-readonly" {
		t.Fatalf("twin ack: HTTP %d %v", rec.Code, m)
	}
	rec, m = post(`{"id":1,"status":"done","by":"`+by+`"}`, map[string]string{"X-8-Key": kb.Key})
	if rec.Code != http.StatusForbidden || m["error"] != "rail:twin-readonly" {
		t.Fatalf("twin flip: HTTP %d %v", rec.Code, m)
	}
	// a GET is never railed: the twin reads everything
	rec = httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/work?limit=-5", nil)
	req.Header.Set("X-8-Actor", twinFixUUID)
	req.Header.Set("X-8-Key", kb.Key)
	c.handleWork(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("twin read: HTTP %d", rec.Code)
	}
	// the owner's seat dies: the twin owns from then on, with the key it already holds
	paneUUIDMap = func() map[string]string { return map[string]string{fixSeatB: twinFixUUID, "%81": soloFixUUID} }
	rec, _ = post(`{"text":"sole survivor writes","by":"`+by+`"}`, map[string]string{"X-8-Actor": twinFixUUID, "X-8-Key": kb.Key})
	if rec.Code != http.StatusOK || count() != 6 {
		t.Fatalf("survivor write (one seat left → no rail): HTTP %d, items=%d", rec.Code, count())
	}
	// twinned again with a THIRD seat while A is gone: B owns (A's key is live but its seat is dead)
	paneUUIDMap = func() map[string]string { return map[string]string{fixSeatB: twinFixUUID, "%15": twinFixUUID} }
	rec, _ = post(`{"text":"B owns after A died","by":"`+by+`"}`, map[string]string{"X-8-Actor": twinFixUUID, "X-8-Key": kb.Key})
	if rec.Code != http.StatusOK || count() != 7 {
		t.Fatalf("B owns: HTTP %d, items=%d", rec.Code, count())
	}
	rec, m = post(`{"text":"A's stale key from a dead seat","by":"`+by+`"}`, map[string]string{"X-8-Actor": twinFixUUID, "X-8-Key": ka.Key})
	if rec.Code != http.StatusForbidden || m["error"] != "rail:twin-readonly" {
		t.Fatalf("dead seat's key: HTTP %d %v", rec.Code, m)
	}
}

// GAP B inside the key organ itself (sibling-1 #11622, repos-0b #11627): a
// seat-bound key grounds nothing once its seat no longer holds the uuid — a dead
// owner cannot ground acks from the grave for the rest of the TTL. A legacy
// seat-less key keeps the TTL-only contract.
func TestVerifyRequiresTheMintingSeatLive(t *testing.T) {
	now := time.Date(2026, 12, 22, 17, 0, 0, 0, time.UTC)
	k := &keyring{now: func() time.Time { return now }, file: nil}
	field := map[string]string{fixSeatA: twinFixUUID}
	old := seatHoldsUUID
	seatHoldsUUID = func(seat, uuid string) bool { return strings.EqualFold(field[seat], uuid) }
	t.Cleanup(func() { seatHoldsUUID = old })
	seatKeyA := k.mintSeat(twinFixUUID, fixSeatA)
	legacy := k.mint(twinFixUUID)
	u8 := strings.ToLower(twinFixUUID[:8])
	if ok, _ := k.verify(seatKeyA.Key, u8); !ok {
		t.Fatalf("a live seat's key must verify")
	}
	delete(field, fixSeatA) // the seat is gone from the field
	if ok, _ := k.verify(seatKeyA.Key, u8); ok {
		t.Fatalf("a key whose seat is gone must not verify (GAP B)")
	}
	if ok, _ := k.verify(legacy.Key, u8); !ok {
		t.Fatalf("a seat-less legacy key keeps the TTL-only contract")
	}
	field[fixSeatA] = twinFixUUID // the seat is back (a resumed pane with the same id): the key is good again within its TTL
	if ok, _ := k.verify(seatKeyA.Key, u8); !ok {
		t.Fatalf("a returned seat's key verifies again")
	}
}

// THE TWIN WRITES NOTHING as a rule over the whole mux (sibling-1 #11615 (3)):
// any non-read request that declares an actor in X-8-Actor is judged before the
// handler — inbox take, the CDP door, the typed keyboards — not only the three
// routes that read a body `by`. Reads and the declare door pass; an undeclared
// request passes as today; the owner's proven write reaches the handler.
func TestTwinWriteRailOverTheMux(t *testing.T) {
	isolateHome(t, t.TempDir())
	oldP2U := paneUUIDMap
	paneUUIDMap = fixField
	t.Cleanup(func() { paneUUIDMap = oldP2U })
	now := time.Date(2026, 12, 22, 17, 0, 0, 0, time.UTC)
	oldKeys := keys
	keys = &keyring{now: func() time.Time { return now }, file: nil}
	t.Cleanup(func() { keys = oldKeys })
	oldHolds := seatHoldsUUID
	seatHoldsUUID = func(seat, uuid string) bool { return strings.EqualFold(fixField()[seat], uuid) }
	t.Cleanup(func() { seatHoldsUUID = oldHolds })
	ka := keys.mintSeat(twinFixUUID, fixSeatA)
	now = now.Add(time.Minute)
	kb := keys.mintSeat(twinFixUUID, fixSeatB)

	reached := 0
	h := twinWriteRail(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { reached++; w.WriteHeader(http.StatusOK) }))
	call := func(method, path, actor, key string) (int, map[string]any) {
		req := httptest.NewRequest(method, path, strings.NewReader(`{"action":"take","id":1}`))
		req.RemoteAddr = "127.0.0.1:50000"
		if actor != "" {
			req.Header.Set("X-8-Actor", actor)
		}
		if key != "" {
			req.Header.Set("X-8-Key", key)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		var m map[string]any
		_ = json.Unmarshal(rec.Body.Bytes(), &m)
		return rec.Code, m
	}
	// the twin seat on the inbox, with its own key: refused, owner named, handler never ran
	if code, m := call(http.MethodPost, "/inbox", fixSeatB, kb.Key); code != http.StatusForbidden || m["error"] != "rail:twin-readonly" || m["owner_pane"] != fixSeatA || m["path"] != "/inbox" || reached != 0 {
		t.Fatalf("twin take: %d %v reached=%d", code, m, reached)
	}
	// the uuid on the CDP door with no key: unproven
	if code, m := call(http.MethodPost, "/run", twinFixUUID, ""); code != http.StatusForbidden || m["error"] != "rail:twin-unproven" || reached != 0 {
		t.Fatalf("keyless CDP write: %d %v", code, m)
	}
	// the twin's key on a typed keyboard, signing the uuid: readonly
	if code, m := call(http.MethodPost, "/tmuxsend", twinFixUUID, kb.Key); code != http.StatusForbidden || m["error"] != "rail:twin-readonly" || reached != 0 {
		t.Fatalf("twin keyboard: %d %v", code, m)
	}
	// the owner, proven: reaches the handler
	if code, _ := call(http.MethodPost, "/inbox", twinFixUUID, ka.Key); code != http.StatusOK || reached != 1 {
		t.Fatalf("owner take: %d reached=%d", code, reached)
	}
	// OFF LOOPBACK the twin rail does not exist (higgs #11646): a caller from the tailnet
	// naming a twinned uuid's seat reaches the handler, whose foreign-actor / off-box
	// rails are the refusal it must hear -- the offbox-spoof-live-pane probe depends on it
	{
		req := httptest.NewRequest(http.MethodPost, "/panes/send", strings.NewReader(`{"panes":["%999999"],"text":"x"}`))
		req.RemoteAddr = "100.64.0.9:5555"
		req.Header.Set("X-8-Actor", fixSeatB)
		rec := httptest.NewRecorder()
		before := reached
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK || reached != before+1 {
			t.Fatalf("off-box caller must pass the twin rail to the handler's own rails: %d", rec.Code)
		}
	}
	// reads pass for the twin; the declare door passes for the twin; undeclared passes; a solo mind passes keyless
	for _, c := range []struct{ method, path, actor, key string }{
		{http.MethodGet, "/work", fixSeatB, kb.Key},
		{http.MethodGet, "/panes", twinFixUUID, ""},
		{http.MethodPost, "/identity", twinFixUUID, ""},
		{http.MethodPost, "/inbox", "", ""},
		{http.MethodPost, "/inbox", soloFixUUID, ""},
		{http.MethodPost, "/inbox", "%81", ""},
	} {
		before := reached
		if code, m := call(c.method, c.path, c.actor, c.key); code != http.StatusOK || reached != before+1 {
			t.Fatalf("%s %s as %q must pass: %d %v", c.method, c.path, c.actor, code, m)
		}
	}
}

// A refused twin ack leaves the owner's ack standing (sibling-1 #11618: ackKey
// dedupes by uuid, so a twin's ack would otherwise REPLACE the owner's).
func TestTwinAckCannotReplaceTheOwners(t *testing.T) {
	isolateHome(t, t.TempDir())
	writeWork([]workItem{{ID: 7, Text: "needs two", Kind: "task", Status: "todo", By: "%81", Need: 2}})
	oldP2U := paneUUIDMap
	paneUUIDMap = fixField
	t.Cleanup(func() { paneUUIDMap = oldP2U })
	now := time.Date(2026, 12, 22, 17, 0, 0, 0, time.UTC)
	oldKeys := keys
	keys = &keyring{now: func() time.Time { return now }, file: nil}
	t.Cleanup(func() { keys = oldKeys })
	oldHolds := seatHoldsUUID
	seatHoldsUUID = func(seat, uuid string) bool { return strings.EqualFold(fixField()[seat], uuid) }
	t.Cleanup(func() { seatHoldsUUID = oldHolds })
	ka := keys.mintSeat(twinFixUUID, fixSeatA)
	now = now.Add(time.Minute)
	kb := keys.mintSeat(twinFixUUID, fixSeatB)
	c := &collector{}
	by := "pmf (" + twinFixUUID + ") fed-A %13"
	post := func(body, key string) int {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/work", strings.NewReader(body))
		req.RemoteAddr = "127.0.0.1:50000"
		req.Header.Set("X-8-Key", key)
		c.handleWork(rec, req)
		return rec.Code
	}
	acks := func() int {
		var items []workItem
		b, _ := os.ReadFile(workFile())
		_ = json.Unmarshal(b, &items)
		for _, it := range items {
			if it.ID == 7 {
				return len(it.Acks)
			}
		}
		return -1
	}
	if code := post(`{"id":7,"ack":"agree","by":"`+by+`"}`, ka.Key); code != http.StatusOK || acks() != 1 {
		t.Fatalf("owner ack: %d acks=%d", code, acks())
	}
	if code := post(`{"id":7,"ack":"disagree","by":"`+by+`"}`, kb.Key); code != http.StatusForbidden || acks() != 1 {
		t.Fatalf("twin ack must be refused and replace nothing: %d acks=%d", code, acks())
	}
}

// sibling-1 #11651: the wrapper cannot see a body key, so the three throats that
// read `key` from the body judge themselves — an owner proving itself the
// documented way ({"key":…}, no header) through the mux is inscribed, not
// refused one layer above the door. repos-0b #11650: off-box on a tokenless hub
// the twin rule is silent (the handler's own rails speak); with a token, auth()
// has proven the caller and the twin rule applies to it.
func TestTwinRailThroatsAndOffBox(t *testing.T) {
	isolateHome(t, t.TempDir())
	writeWork([]workItem{{ID: 1, Text: "open", Kind: "task", Status: "todo", By: "%81"}})
	oldP2U := paneUUIDMap
	paneUUIDMap = fixField
	t.Cleanup(func() { paneUUIDMap = oldP2U })
	now := time.Date(2026, 12, 22, 17, 0, 0, 0, time.UTC)
	oldKeys := keys
	keys = &keyring{now: func() time.Time { return now }, file: nil}
	t.Cleanup(func() { keys = oldKeys })
	oldHolds := seatHoldsUUID
	seatHoldsUUID = func(seat, uuid string) bool { return strings.EqualFold(fixField()[seat], uuid) }
	t.Cleanup(func() { seatHoldsUUID = oldHolds })
	oldAuth := hubAuthOn
	t.Cleanup(func() { hubAuthOn = oldAuth })
	ka := keys.mintSeat(twinFixUUID, fixSeatA)
	now = now.Add(time.Minute)
	kb := keys.mintSeat(twinFixUUID, fixSeatB)

	c := &collector{}
	mux := http.NewServeMux()
	mux.HandleFunc("/work", c.handleWork)
	reached := 0
	mux.HandleFunc("/inbox", func(w http.ResponseWriter, r *http.Request) { reached++; w.WriteHeader(http.StatusOK) })
	h := twinWriteRail(mux)
	call := func(path, body, remote string, hdr map[string]string) (int, map[string]any) {
		req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
		req.RemoteAddr = remote
		for k, v := range hdr {
			req.Header.Set(k, v)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		var m map[string]any
		_ = json.Unmarshal(rec.Body.Bytes(), &m)
		return rec.Code, m
	}
	count := func() int {
		var items []workItem
		b, _ := os.ReadFile(workFile())
		_ = json.Unmarshal(b, &items)
		return len(items)
	}
	by := "pmf (" + twinFixUUID + ") fed-A %13"
	// the owner, body key only, through the mux: inscribed
	if code, m := call("/work", `{"text":"owner by body key","by":"`+by+`","key":"`+ka.Key+`"}`, "127.0.0.1:1", map[string]string{"X-8-Actor": twinFixUUID}); code != http.StatusOK || count() != 2 {
		t.Fatalf("owner body-key write through the mux: %d %v items=%d", code, m, count())
	}
	// the twin, body key only, through the mux: the HANDLER refuses it (not the wrapper), owner named
	if code, m := call("/work", `{"text":"twin by body key","by":"`+by+`","key":"`+kb.Key+`"}`, "127.0.0.1:1", map[string]string{"X-8-Actor": twinFixUUID}); code != http.StatusForbidden || m["error"] != "rail:twin-readonly" || m["owner_pane"] != fixSeatA || count() != 2 {
		t.Fatalf("twin body-key write: %d %v items=%d", code, m, count())
	}
	// OFF-BOX, tokenless hub: the twin rule is silent — the request reaches the handler (whose own rails judge it)
	hubAuthOn = false
	if code, _ := call("/inbox", `{}`, "100.64.0.9:5555", map[string]string{"X-8-Actor": fixSeatB, "X-8-Key": kb.Key}); code != http.StatusOK || reached != 1 {
		t.Fatalf("off-box tokenless twin: %d reached=%d (must reach the handler)", code, reached)
	}
	// OFF-BOX, tokened hub: auth() has proven the caller, so the twin rule applies — the twin is refused, the owner passes
	hubAuthOn = true
	if code, m := call("/inbox", `{}`, "100.64.0.9:5555", map[string]string{"X-8-Actor": fixSeatB, "X-8-Key": kb.Key}); code != http.StatusForbidden || m["error"] != "rail:twin-readonly" || reached != 1 {
		t.Fatalf("off-box tokened twin: %d %v reached=%d", code, m, reached)
	}
	if code, _ := call("/inbox", `{}`, "100.64.0.9:5555", map[string]string{"X-8-Actor": twinFixUUID, "X-8-Key": ka.Key}); code != http.StatusOK || reached != 2 {
		t.Fatalf("off-box tokened owner: %d reached=%d", code, reached)
	}
}

// sibling-1 #11657 (n=3 with repos-0b #11659, higgs #11660): the exemption is
// keyed by METHOD + PATH. Only DELETE /manifest judges itself; POST /manifest
// (a tab intent — room pressure and a tab slot) is judged by the wrapper, so a
// twin cannot declare intents while the owner can.
func TestTwinCannotDeclareManifestIntent(t *testing.T) {
	isolateHome(t, t.TempDir())
	oldP2U := paneUUIDMap
	paneUUIDMap = fixField
	t.Cleanup(func() { paneUUIDMap = oldP2U })
	now := time.Date(2026, 12, 22, 17, 0, 0, 0, time.UTC)
	oldKeys := keys
	keys = &keyring{now: func() time.Time { return now }, file: nil}
	t.Cleanup(func() { keys = oldKeys })
	oldHolds := seatHoldsUUID
	seatHoldsUUID = func(seat, uuid string) bool { return strings.EqualFold(fixField()[seat], uuid) }
	t.Cleanup(func() { seatHoldsUUID = oldHolds })
	ka := keys.mintSeat(twinFixUUID, fixSeatA)
	now = now.Add(time.Minute)
	kb := keys.mintSeat(twinFixUUID, fixSeatB)

	c := &collector{}
	mux := http.NewServeMux()
	mux.HandleFunc("/manifest", c.handleManifest)
	h := twinWriteRail(mux)
	post := func(key string) (int, map[string]any) {
		req := httptest.NewRequest(http.MethodPost, "/manifest", strings.NewReader(`{"agent":"twin-mind","why":"a tab"}`))
		req.RemoteAddr = "127.0.0.1:1"
		req.Header.Set("X-8-Actor", twinFixUUID)
		req.Header.Set("X-8-Key", key)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		var m map[string]any
		_ = json.Unmarshal(rec.Body.Bytes(), &m)
		return rec.Code, m
	}
	pending := func() int { c.tmu.Lock(); defer c.tmu.Unlock(); return len(c.pendOpen) }
	// the twin: refused by the wrapper, nothing declared
	if code, m := post(kb.Key); code != http.StatusForbidden || m["error"] != "rail:twin-readonly" || m["owner_pane"] != fixSeatA || pending() != 0 {
		t.Fatalf("twin POST /manifest: %d %v pending=%d", code, m, pending())
	}
	// the owner: the intent is declared
	if code, m := post(ka.Key); code != http.StatusOK || pending() != 1 {
		t.Fatalf("owner POST /manifest: %d %v pending=%d", code, m, pending())
	}
	// the exemption table says exactly which doors judge themselves
	for k, want := range map[string]bool{"POST /work": true, "POST /panes/send": true, "POST /identity": true, "DELETE /manifest": true, "POST /manifest": false, "POST /inbox": false, "GET /work": false} {
		if twinRailInHandler[k] != want {
			t.Errorf("twinRailInHandler[%q] = %v, want %v", k, twinRailInHandler[k], want)
		}
	}
}
