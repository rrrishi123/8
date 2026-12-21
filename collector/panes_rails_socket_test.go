package main

// panes_rails_socket_test.go — rail:foreign-socket is a PURE table rail; this
// pins the contract the one-binary-N-sockets design ships under (ring #11062
// [7], #11067).

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// The LEDGER is the second keyboard (pmf #11114): an assignee or notify target
// ends in sendToPane with no caller in hand, so the socket rail is applied at
// POST /work while the caller is still known. Two fake servers, a seated actor
// on the first.
func TestRail_ForeignSocket_LedgerWriteThroat(t *testing.T) {
	home := isolateHome(t, t.TempDir())
	if err := os.MkdirAll(filepath.Join(home, ".8"), 0o755); err != nil {
		t.Fatal(err)
	}
	script := filepath.Join(home, "tmux-two")
	if err := os.WriteFile(script, []byte(twoServerTmux), 0o700); err != nil {
		t.Fatal(err)
	}
	oldTmux := tmuxBin
	tmuxBin = func() string { return script }
	t.Cleanup(func() { tmuxBin = oldTmux })
	withSockets(t, []tmuxSock{{Name: "a", Path: filepath.Join(home, "sockA")}, {Name: "b", Path: filepath.Join(home, "sockB")}})
	c := &collector{}
	post := func(body, actor, remote string) (int, string) {
		req := httptest.NewRequest(http.MethodPost, "/work", strings.NewReader(body))
		req.RemoteAddr = remote
		if actor != "" {
			req.Header.Set("X-8-Actor", actor)
		}
		rr := httptest.NewRecorder()
		c.handleWork(rr, req)
		var m map[string]any
		_ = json.Unmarshal(rr.Body.Bytes(), &m)
		why, _ := m["error"].(string)
		return rr.Code, why
	}
	const seatA = "%1" // the seat on server a (bare: the default server's)
	// a seated actor routing work to the OTHER server: refused, nothing inscribed
	if code, why := post(`{"text":"cross","by":"mind-a","assignee":"b/%2"}`, seatA, "127.0.0.1:1"); code != http.StatusForbidden || why != "rail:foreign-socket" {
		t.Fatalf("seated actor assigning across sockets: code=%d why=%q", code, why)
	}
	if code, why := post(`{"text":"cross-notify","by":"mind-a","notify":"b/%2"}`, seatA, "127.0.0.1:1"); code != http.StatusForbidden || why != "rail:foreign-socket" {
		t.Fatalf("seated actor notifying across sockets: code=%d why=%q", code, why)
	}
	// a declared but seat-less actor naming the socket explicitly: still refused (pmf #11114 verify-me)
	if code, why := post(`{"text":"ghost","by":"ghost","assignee":"b/%2"}`, "ghost-with-no-seat", "127.0.0.1:1"); code != http.StatusForbidden || why != "rail:foreign-socket" {
		t.Fatalf("declared seat-less actor: code=%d why=%q", code, why)
	}
	// its own server: fine
	if code, _ := post(`{"text":"own","by":"mind-a","assignee":"a/%1"}`, seatA, "127.0.0.1:1"); code != http.StatusOK {
		t.Fatalf("own-server assignee: code=%d", code)
	}
	// the cockpit (undeclared, loopback) crosses only by NAMING the socket
	if code, _ := post(`{"text":"cockpit","assignee":"b/%2"}`, "", "127.0.0.1:1"); code != http.StatusOK {
		t.Fatalf("cockpit naming the socket: code=%d", code)
	}
	// the adjust path (reassign an existing item) is the same throat
	var items []workItem
	b, _ := os.ReadFile(workFile())
	_ = json.Unmarshal(b, &items)
	if len(items) == 0 {
		t.Fatal("expected inscribed items")
	}
	if code, why := post(`{"id":1,"assignee":"b/%2"}`, seatA, "127.0.0.1:1"); code != http.StatusForbidden || why != "rail:foreign-socket" {
		t.Fatalf("seated actor reassigning across sockets: code=%d why=%q", code, why)
	}
	// nothing crossed was inscribed
	b, _ = os.ReadFile(workFile())
	_ = json.Unmarshal(b, &items)
	for _, it := range items {
		if (it.Assignee == "b/%2" || it.Notify == "b/%2") && it.By != "operator" {
			t.Fatalf("a crossing route was inscribed: %+v", it)
		}
	}
}

func TestRail_ForeignSocket(t *testing.T) {
	sock := map[string]string{"kosaten1/%7": "kosaten1", "kosaten1/%8": "kosaten1", "fedB/%2": "fedB", "fedB/%3": "fedB"}
	cmd := map[string]string{"kosaten1/%7": "claude", "kosaten1/%8": "claude", "fedB/%2": "claude", "fedB/%3": "claude"}
	whyOf := func(d []railVerdict) map[string]string {
		m := map[string]string{}
		for _, v := range d {
			m[v.Pane] = v.Why
		}
		return m
	}

	// a DECLARED, seated actor on kosaten1 never crosses — explicit or fan-out,
	// qualified or bare — while its own server stays open to it
	rc := railCtx{self: "kosaten1/%7", cmdOf: cmd, sockOf: sock, callerSock: "kosaten1", explicit: true}
	ok, denied := applyRails([]string{"kosaten1/%8", "fedB/%2", "fedB/%3"}, rc)
	if len(ok) != 1 || ok[0] != "kosaten1/%8" {
		t.Fatalf("seated actor: ok=%v", ok)
	}
	if w := whyOf(denied); w["fedB/%2"] != "rail:foreign-socket" || w["fedB/%3"] != "rail:foreign-socket" {
		t.Fatalf("seated actor crossing: %v", w)
	}
	// a declared but seat-less actor (self unknown) is still a declared actor: never crosses
	rc = railCtx{cmdOf: cmd, sockOf: sock, callerSock: "kosaten1", explicit: true}
	if _, denied = applyRails([]string{"fedB/%2"}, rc); whyOf(denied)["fedB/%2"] != "rail:foreign-socket" {
		t.Fatalf("declared seat-less actor crossed: %v", denied)
	}
	// an UNDECLARED loopback caller (the cockpit) crosses only by NAMING the socket, explicitly
	rc = railCtx{cmdOf: cmd, sockOf: sock, callerSock: "kosaten1", loopback: true, explicit: true}
	if ok, denied = applyRails([]string{"fedB/%2", "kosaten1/%7"}, rc); len(ok) != 2 || len(denied) != 0 {
		t.Fatalf("cockpit explicit qualified: ok=%v denied=%v", ok, denied)
	}
	rc.explicit = false // fan-out never crosses
	if _, denied = applyRails([]string{"fedB/%2"}, rc); whyOf(denied)["fedB/%2"] != "rail:foreign-socket" {
		t.Fatalf("cockpit fan-out crossed: %v", denied)
	}
	// a one-socket witness (sockOf nil) never sees this rail
	rc = railCtx{self: "%7", cmdOf: map[string]string{"%8": "claude"}, explicit: true}
	if ok, denied = applyRails([]string{"%8"}, rc); len(ok) != 1 || len(denied) != 0 {
		t.Fatalf("one socket: ok=%v denied=%v", ok, denied)
	}
	// a pane the field does not know passes here (paneAlive refuses it next)
	rc = railCtx{self: "kosaten1/%7", cmdOf: cmd, sockOf: sock, callerSock: "kosaten1", explicit: true}
	if ok, _ = applyRails([]string{"fedB/%999"}, rc); len(ok) != 1 {
		t.Fatalf("unknown pane must pass to paneAlive, got %v", ok)
	}
	// order: foreign-actor outranks foreign-socket; foreign-socket outranks self/pilot/not-a-mind
	rc = railCtx{self: "kosaten1/%7", cmdOf: cmd, sockOf: sock, callerSock: "kosaten1", explicit: true, foreign: true}
	if _, denied = applyRails([]string{"fedB/%2"}, rc); whyOf(denied)["fedB/%2"] != "rail:foreign-actor" {
		t.Fatalf("foreign actor first: %v", denied)
	}
	cmd["fedB/%2"] = "zsh"
	rc = railCtx{self: "kosaten1/%7", cmdOf: cmd, sockOf: sock, callerSock: "kosaten1", explicit: true}
	if _, denied = applyRails([]string{"fedB/%2"}, rc); whyOf(denied)["fedB/%2"] != "rail:foreign-socket" {
		t.Fatalf("socket before not-a-mind: %v", denied)
	}
}

// PROOF OF SEAT (repos-0b #11137): a caller who merely NAMES a live far-side
// seat in X-8-Actor is not placed on that server; the seat's own key is. Two
// fake servers; "b/%2" is a live mind on b whose key the hub minted.
func TestRail_ForeignSocket_SeatMustBeProven(t *testing.T) {
	home := isolateHome(t, t.TempDir())
	if err := os.MkdirAll(filepath.Join(home, ".8"), 0o755); err != nil {
		t.Fatal(err)
	}
	script := filepath.Join(home, "tmux-two")
	if err := os.WriteFile(script, []byte(twoServerTmux), 0o700); err != nil {
		t.Fatal(err)
	}
	oldTmux := tmuxBin
	tmuxBin = func() string { return script }
	t.Cleanup(func() { tmuxBin = oldTmux })
	withSockets(t, []tmuxSock{{Name: "a", Path: filepath.Join(home, "sockA")}, {Name: "b", Path: filepath.Join(home, "sockB")}})
	const uuidB = "00000000-0000-4000-8000-0000000000b2" // a fixture uuid in the repo's zero-prefixed shape (leak guard)
	oldMap := paneUUIDMap
	paneUUIDMap = func() map[string]string { return map[string]string{"b/%2": uuidB} }
	t.Cleanup(func() { paneUUIDMap = oldMap })
	oldKeys := keys
	keys = &keyring{now: time.Now, file: func() string { return "" }}
	t.Cleanup(func() { keys = oldKeys })
	seatKey := keys.mint(uuidB).Key

	c := &collector{}
	send := func(actor, key string, panes ...string) []railVerdict {
		body, _ := json.Marshal(map[string]any{"panes": panes, "text": "x"})
		req := httptest.NewRequest(http.MethodPost, "/panes/send", strings.NewReader(string(body)))
		req.RemoteAddr = "127.0.0.1:1"
		req.Header.Set("X-8-Actor", actor)
		if key != "" {
			req.Header.Set("X-8-Key", key)
		}
		rr := httptest.NewRecorder()
		c.handlePanesSend(rr, req)
		var m struct{ Targets []railVerdict }
		_ = json.Unmarshal(rr.Body.Bytes(), &m)
		return m.Targets
	}
	whyOf := func(vs []railVerdict, pane string) string {
		for _, v := range vs {
			if v.Pane == pane {
				return v.Why
			}
		}
		return "<absent>"
	}
	// "b/%5" is a LIVE pane on b (a shell): the socket rail outranks not-a-mind,
	// so which rail names the denial tells which side of the socket the caller
	// was placed on. A caller NAMING the far-side seat without its key is a
	// declared actor on the default server: the far-side target crosses.
	if got := whyOf(send("b/%2", "", "b/%5"), "b/%5"); got != "rail:foreign-socket" {
		t.Fatalf("claimed far-side seat without key: why=%q", got)
	}
	// the same seat PROVEN by its key: on its own server, the target does not
	// cross — the next rail (not-a-mind, a shell) is the one that bites
	if got := whyOf(send("b/%2", seatKey, "b/%5"), "b/%5"); got != "rail:not-a-mind" {
		t.Fatalf("proven seat on its own server: why=%q", got)
	}
	// a wrong key is no proof
	if got := whyOf(send("b/%2", "deadbeef", "b/%5"), "b/%5"); got != "rail:foreign-socket" {
		t.Fatalf("wrong key: why=%q", got)
	}
	// and a proven seat still never crosses to the OTHER server
	if got := whyOf(send("b/%2", seatKey, "a/%1"), "a/%1"); got != "rail:foreign-socket" {
		t.Fatalf("proven seat crossing: why=%q", got)
	}
	// the ledger throat asks the same proof (key in the body counts)
	post := func(body, actor string) (int, string) {
		req := httptest.NewRequest(http.MethodPost, "/work", strings.NewReader(body))
		req.RemoteAddr = "127.0.0.1:1"
		req.Header.Set("X-8-Actor", actor)
		rr := httptest.NewRecorder()
		c.handleWork(rr, req)
		var m map[string]any
		_ = json.Unmarshal(rr.Body.Bytes(), &m)
		why, _ := m["error"].(string)
		return rr.Code, why
	}
	if code, why := post(`{"text":"t","by":"mind-b","assignee":"b/%5"}`, "b/%2"); code != http.StatusForbidden || why != "rail:foreign-socket" {
		t.Fatalf("ledger: claimed seat without key: code=%d why=%q", code, why)
	}
	if code, _ := post(`{"text":"t","by":"mind-b","assignee":"b/%5","key":"`+seatKey+`"}`, "b/%2"); code != http.StatusOK {
		t.Fatalf("ledger: proven seat on its own server: code=%d", code)
	}
}

// rail:off-box-keyboard (higgs #11166, pmf #11169): on a token-less hub, an
// off-loopback caller may post text but may not assign, notify or flip to doing;
// with a token the hub's auth() has proven it and the rail stands aside.
func TestRail_OffBoxKeyboard(t *testing.T) {
	home := isolateHome(t, t.TempDir())
	if err := os.MkdirAll(filepath.Join(home, ".8"), 0o755); err != nil {
		t.Fatal(err)
	}
	oldAuth := hubAuthOn
	hubAuthOn = false
	t.Cleanup(func() { hubAuthOn = oldAuth })
	c := &collector{}
	post := func(body, remote string) (int, string) {
		req := httptest.NewRequest(http.MethodPost, "/work", strings.NewReader(body))
		req.RemoteAddr = remote
		rr := httptest.NewRecorder()
		c.handleWork(rr, req)
		var m map[string]any
		_ = json.Unmarshal(rr.Body.Bytes(), &m)
		why, _ := m["error"].(string)
		return rr.Code, why
	}
	const offBox, local = "10.0.0.9:4242", "127.0.0.1:4242"
	// text alone from the tailnet: a record, allowed as today
	if code, _ := post(`{"text":"a note from a peer","by":"peer-mind"}`, offBox); code != http.StatusOK {
		t.Fatalf("off-box text post: code=%d", code)
	}
	// routing work to a pane from the tailnet: the keyboard, refused
	if code, why := post(`{"text":"do this","by":"peer-mind","assignee":"%7"}`, offBox); code != http.StatusForbidden || why != "rail:off-box-keyboard" {
		t.Fatalf("off-box assignee: code=%d why=%q", code, why)
	}
	if code, why := post(`{"text":"ping me","by":"peer-mind","notify":"%7"}`, offBox); code != http.StatusForbidden || why != "rail:off-box-keyboard" {
		t.Fatalf("off-box notify: code=%d why=%q", code, why)
	}
	// flipping to doing from the tailnet (the operator flip summons): refused
	if code, why := post(`{"id":1,"status":"doing"}`, offBox); code != http.StatusForbidden || why != "rail:off-box-keyboard" {
		t.Fatalf("off-box flip to doing: code=%d why=%q", code, why)
	}
	// the same from loopback: as today (assignee %7 is unresolvable here, paneAlive judges later)
	if code, why := post(`{"text":"local","by":"operator","assignee":"%7"}`, local); code != http.StatusOK {
		t.Fatalf("loopback assignee: code=%d why=%q", code, why)
	}
	// with a hub token, auth() proved the off-box caller: the rail stands aside
	hubAuthOn = true
	if code, why := post(`{"text":"tokened","by":"peer-mind","assignee":"%7"}`, offBox); code != http.StatusOK {
		t.Fatalf("off-box with token: code=%d why=%q", code, why)
	}
}

// hubActor and callerPane accept the socket-qualified spelling and fold a bare
// id to the default server's, so a mind signing "%82" on a two-socket hub is
// still a mind of this hub.
func TestHubActor_SocketIds(t *testing.T) {
	withSockets(t, []tmuxSock{{Name: "kosaten1", Path: "/tmp/tmux-504/kosaten1"}, {Name: "fedB", Path: "/tmp/tmux-504/fedB"}})
	live := map[string]bool{"kosaten1/%82": true, "fedB/%3": true}
	none := func(string) string { return "" }
	if !hubActor("%82", live, nil, nil, none) || !hubActor("kosaten1/%82", live, nil, nil, none) || !hubActor("fedB/%3", live, nil, nil, none) {
		t.Fatal("a live pane id, bare or qualified, names a mind of this hub")
	}
	if hubActor("%3", live, nil, nil, none) || hubActor("peerhost/%3", live, nil, nil, none) {
		t.Fatal("a bare id of another server, or a peer's, is foreign here")
	}
	if callerPane("%82") != "kosaten1/%82" || callerPane("fedB/%3") != "fedB/%3" {
		t.Fatalf("callerPane: %q %q", callerPane("%82"), callerPane("fedB/%3"))
	}
}
