package main

// twin_rail_test.go — ONE WRITER PER UUID, the SEAT half (ring #11616/#11618;
// philo's claim, helped not taken). Two live panes carry ONE session uuid on
// two tmux servers — the live shape today (ten uuids on this Mac run in
// default/%N and fedB/%M). The FIRST seat to declare owns the pen; the second
// is a READ-ONLY TWIN: it reads everything, writes nothing, and every refusal
// names the owner so the twin SEES who holds the pen.
//
// TEST-FIRST: these cases are the contract pmf's reference patch in
// panes_rails must meet; they are RED until it lands (by design). Field and
// rail names proposed here (twin_of, owner_pane, rail:twin-readonly) are the
// ones higgs's conformance probe (#11614) and sibling-1's ledger-throat cases
// (#11615) use; change them in one place if the patch chooses others.
//
// Fixture: a fake tmux with pane %1 on server a (the default, bare ids) and
// pane %2 on server b ("b/%2"), BOTH claude, both carrying uuid twinUUID.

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

const twinUUID = "00000000-0000-4000-8000-0000000000aa" // a fixture uuid (leak-guard ALLOW shape), no real session

const twinTmux = `#!/bin/sh
sock=""
if [ "$1" = "-S" ]; then sock="$2"; shift 2; fi
cmd="$1"; fmt="$4"
[ "$cmd" = "list-panes" ] || exit 1
case "$sock" in
  */sockA) case "$fmt" in *pane_pid*) echo "%1|101";; *) echo "%1|a:0.0|claude|owner-seat";; esac;;
  */sockB) case "$fmt" in *pane_pid*) echo "%2|202";; *) echo "%2|b:0.0|claude|twin-seat";; esac;;
  *) exit 1;;
esac
`

// twinTmuxOwnerGone: server a has no panes any more — the owner's seat vanished.
const twinTmuxOwnerGone = `#!/bin/sh
sock=""
if [ "$1" = "-S" ]; then sock="$2"; shift 2; fi
cmd="$1"; fmt="$4"
[ "$cmd" = "list-panes" ] || exit 1
case "$sock" in
  */sockA) exit 0;;
  */sockB) case "$fmt" in *pane_pid*) echo "%2|202";; *) echo "%2|b:0.0|claude|twin-seat";; esac;;
  *) exit 1;;
esac
`

type twinRig struct {
	t      *testing.T
	c      *collector
	home   string
	script string
}

func newTwinRig(t *testing.T) *twinRig {
	t.Helper()
	home := isolateHome(t, t.TempDir())
	if err := os.MkdirAll(filepath.Join(home, ".8"), 0o755); err != nil {
		t.Fatal(err)
	}
	script := filepath.Join(home, "tmux-twin")
	if err := os.WriteFile(script, []byte(twinTmux), 0o700); err != nil {
		t.Fatal(err)
	}
	oldTmux := tmuxBin
	tmuxBin = func() string { return script }
	t.Cleanup(func() { tmuxBin = oldTmux })
	withSockets(t, []tmuxSock{{Name: "a", Path: filepath.Join(home, "sockA")}, {Name: "b", Path: filepath.Join(home, "sockB")}})
	oldMap := paneUUIDMap
	paneUUIDMap = func() map[string]string { return map[string]string{"%1": twinUUID, "b/%2": twinUUID} }
	t.Cleanup(func() { paneUUIDMap = oldMap })
	declMu.Lock()
	oldDecl := declared
	declared = map[string]declaredMind{}
	declMu.Unlock()
	t.Cleanup(func() { declMu.Lock(); declared = oldDecl; declMu.Unlock() })
	oldKeys := keys // a fresh, file-less keyring (the idiom of panes_rails_socket_test.go)
	keys = &keyring{now: time.Now, file: func() string { return "" }}
	t.Cleanup(func() { keys = oldKeys })
	return &twinRig{t: t, c: &collector{}, home: home, script: script}
}

// ownerGone swaps the fake tmux for one where server a lists no panes.
func (r *twinRig) ownerGone() {
	if err := os.WriteFile(r.script, []byte(twinTmuxOwnerGone), 0o700); err != nil {
		r.t.Fatal(err)
	}
	old := paneUUIDMap
	paneUUIDMap = func() map[string]string { return map[string]string{"b/%2": twinUUID} }
	r.t.Cleanup(func() { paneUUIDMap = old })
}

func (r *twinRig) declare(pane, extra string) (int, map[string]any) {
	body := `{"uuid":"` + twinUUID + `","name":"twin-mind","pane":"` + pane + `"` + extra + `}`
	req := httptest.NewRequest(http.MethodPost, "/identity", strings.NewReader(body))
	req.RemoteAddr = "127.0.0.1:4242"
	rec := httptest.NewRecorder()
	r.c.handleIdentity(rec, req)
	var m map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &m)
	return rec.Code, m
}

func (r *twinRig) identityRows() map[string]map[string]any {
	req := httptest.NewRequest(http.MethodGet, "/identity", nil)
	req.RemoteAddr = "127.0.0.1:4242"
	rec := httptest.NewRecorder()
	r.c.handleIdentity(rec, req)
	var m map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &m)
	out := map[string]map[string]any{}
	for _, k := range []string{"panes", "rows", "identity"} {
		if rows, ok := m[k].([]any); ok {
			for _, x := range rows {
				if row, ok := x.(map[string]any); ok {
					if p, _ := row["pane"].(string); p != "" {
						out[p] = row
					}
				}
			}
		}
	}
	return out
}

func (r *twinRig) write(method, path, body, actor, key string) (int, map[string]any) {
	var req *http.Request
	if body != "" {
		req = httptest.NewRequest(method, path, strings.NewReader(body))
	} else {
		req = httptest.NewRequest(method, path, nil)
	}
	req.RemoteAddr = "127.0.0.1:4242"
	if actor != "" {
		req.Header.Set("X-8-Actor", actor)
	}
	if key != "" {
		req.Header.Set("X-8-Key", key)
	}
	rec := httptest.NewRecorder()
	switch path {
	case "/work":
		r.c.handleWork(rec, req)
	case "/panes/send":
		r.c.handlePanesSend(rec, req)
	case "/manifest":
		r.c.handleManifest(rec, req)
	case "/panes":
		r.c.handlePanes(rec, req)
	default:
		r.t.Fatalf("no handler wired for %s", path)
	}
	var m map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &m)
	return rec.Code, m
}

func keyOf(m map[string]any) string { k, _ := m["key"].(string); return k }

// (1) FIRST SEAT OWNS: the first declaration binds the pen to that SEAT
// (socket + pane), says so in the response, and mints the owner's key.
func TestTwinRail_FirstSeatOwns(t *testing.T) {
	r := newTwinRig(t)
	code, m := r.declare("%1", "")
	if code != http.StatusOK || keyOf(m) == "" {
		t.Fatalf("owner declare: code=%d body=%v", code, m)
	}
	if op, _ := m["owner_pane"].(string); op != "%1" {
		t.Fatalf("the first declaring seat must be named the owner: owner_pane=%q (body %v)", op, m)
	}
	if _, twin := m["twin_of"]; twin {
		t.Fatalf("the owner is nobody's twin: %v", m)
	}
	rows := r.identityRows()
	if row := rows["%1"]; row == nil || row["twin_of"] != nil {
		t.Fatalf("/identity must list %%1 as the owner (no twin_of): %v", row)
	}
}

// (2) THE TWIN DECLARES AS A READER: accepted (it IS this mind), listed as
// twin_of the owner on /identity and /panes, and given a key that proves the
// TWIN seat — never the owner's.
func TestTwinRail_SecondSeatIsAReadOnlyTwin(t *testing.T) {
	r := newTwinRig(t)
	if code, _ := r.declare("%1", ""); code != http.StatusOK {
		t.Fatalf("owner declare: %d", code)
	}
	code, m := r.declare("b/%2", "")
	if code != http.StatusOK {
		t.Fatalf("the twin's declaration is accepted as a reader, got %d: %v", code, m)
	}
	if tw, _ := m["twin_of"].(string); tw != "%1" {
		t.Fatalf("the twin must be told whose twin it is: twin_of=%q (body %v)", tw, m)
	}
	if keyOf(m) == "" {
		t.Fatalf("a twin still gets a key (it proves the twin seat for reads and for its own refusals): %v", m)
	}
	rows := r.identityRows()
	if row := rows["b/%2"]; row == nil || row["twin_of"] != "%1" {
		t.Fatalf("/identity must list b/%%2 as twin_of %%1: %v", row)
	}
	if row := rows["%1"]; row == nil || row["twin_of"] != nil {
		t.Fatalf("the owner row must stay the owner: %v", row)
	}
	_, panes := r.write(http.MethodGet, "/panes", "", "", "")
	found := false
	if list, ok := panes["panes"].([]any); ok {
		for _, x := range list {
			if row, ok := x.(map[string]any); ok && row["id"] == "b/%2" {
				found = true
				if row["twin_of"] != "%1" {
					t.Fatalf("/panes must carry twin_of on the twin's row: %v", row)
				}
			}
		}
	}
	if !found {
		t.Fatalf("twin pane b/%%2 missing from /panes: %v", panes)
	}
}

// (3) THE TWIN READS EVERYTHING AND WRITES NOTHING: every write door refuses
// with ONE named rail and a why that names the owner; nothing is inscribed.
func TestTwinRail_TwinWritesRefusedWithTheOwnerNamed(t *testing.T) {
	r := newTwinRig(t)
	_, owner := r.declare("%1", "")
	_, twin := r.declare("b/%2", "")
	k1, k2 := keyOf(owner), keyOf(twin)
	if k1 == "" || k2 == "" {
		t.Fatalf("keys: owner=%q twin=%q", k1, k2)
	}
	// reads pass for the twin
	if code, _ := r.write(http.MethodGet, "/work", "", "b/%2", k2); code != http.StatusOK {
		t.Fatalf("twin GET /work: %d", code)
	}
	if code, _ := r.write(http.MethodGet, "/panes", "", "b/%2", k2); code != http.StatusOK {
		t.Fatalf("twin GET /panes: %d", code)
	}
	// writes are refused, each naming the rail and the owner
	refused := func(what string, code int, m map[string]any) {
		t.Helper()
		why, _ := m["error"].(string)
		detail, _ := m["why"].(string)
		if code != http.StatusForbidden || why != "rail:twin-readonly" {
			t.Fatalf("%s by the twin must be 403 rail:twin-readonly, got %d %q (%v)", what, code, why, m)
		}
		if !strings.Contains(detail, "%1") {
			t.Fatalf("%s: the refusal must name the owner seat so the twin sees who holds the pen: %q", what, detail)
		}
	}
	code, m := r.write(http.MethodPost, "/work", `{"text":"a line from the twin","by":"twin-mind"}`, "b/%2", k2)
	refused("POST /work (text)", code, m)
	code, m = r.write(http.MethodPost, "/panes/send", `{"panes":["%999999"],"text":"typed by the twin"}`, "b/%2", k2)
	if code == http.StatusOK { // the pane door reports per-target verdicts; the rail may land there instead of a 403
		if ts, ok := m["targets"].([]any); ok && len(ts) > 0 {
			if row, ok := ts[0].(map[string]any); ok {
				if w, _ := row["why"].(string); !strings.HasPrefix(w, "rail:twin-readonly") {
					t.Fatalf("POST /panes/send by the twin: target verdict %v, want rail:twin-readonly", row)
				}
			}
		} else {
			t.Fatalf("POST /panes/send by the twin returned 200 with no refused target: %v", m)
		}
	} else {
		refused("POST /panes/send", code, m)
	}
	code, m = r.write(http.MethodDelete, "/manifest?agent=twin-mind", "", "b/%2", k2)
	refused("DELETE /manifest", code, m)
	// nothing of the twin's was inscribed
	b, _ := os.ReadFile(workFile())
	if strings.Contains(string(b), "a line from the twin") {
		t.Fatalf("a refused write must inscribe nothing: %s", b)
	}
}

// (4) THE OWNER WRITES: the same write, proven by the owner's key from the
// owner's seat, passes the twin rail (and then meets the rails of today).
func TestTwinRail_OwnerWritePasses(t *testing.T) {
	r := newTwinRig(t)
	_, owner := r.declare("%1", "")
	r.declare("b/%2", "")
	code, m := r.write(http.MethodPost, "/work", `{"text":"a line from the owner","by":"twin-mind"}`, "%1", keyOf(owner))
	if code != http.StatusOK {
		t.Fatalf("owner POST /work: %d %v", code, m)
	}
	b, _ := os.ReadFile(workFile())
	if !strings.Contains(string(b), "a line from the owner") {
		t.Fatalf("the owner's line must be inscribed: %s", b)
	}
}

// (5) A KEY PROVES A SEAT, NOT A UUID: the twin's valid key presented from the
// OWNER's pane id, or the owner's key from the twin's, proves nothing — a
// write with a mismatched seat/key pair is refused, never promoted.
func TestTwinRail_KeyBindsToTheSeatNotTheUUID(t *testing.T) {
	r := newTwinRig(t)
	_, owner := r.declare("%1", "")
	_, twin := r.declare("b/%2", "")
	// the twin borrows the owner's pane id but holds only its own key
	code, m := r.write(http.MethodPost, "/work", `{"text":"borrowed seat","by":"twin-mind"}`, "%1", keyOf(twin))
	if code == http.StatusOK {
		t.Fatalf("a write claiming the owner's seat with the TWIN's key must not pass: %v", m)
	}
	// the owner's key presented from the twin's seat is not the owner writing either
	code, m = r.write(http.MethodPost, "/work", `{"text":"borrowed key","by":"twin-mind"}`, "b/%2", keyOf(owner))
	if code == http.StatusOK {
		t.Fatalf("the owner's key from the twin's seat must not pass: %v", m)
	}
	b, _ := os.ReadFile(workFile())
	if strings.Contains(string(b), "borrowed") {
		t.Fatalf("nothing borrowed may be inscribed: %s", b)
	}
}

// (6) NO SILENT STEAL: while the owner's pane is live, a louder declaration
// from the twin — even one that asks for the pen — stays a twin.
func TestTwinRail_NoStealWhileOwnerLive(t *testing.T) {
	r := newTwinRig(t)
	r.declare("%1", "")
	code, m := r.declare("b/%2", `,"own":true`)
	if code != http.StatusOK && code != http.StatusConflict {
		t.Fatalf("a steal attempt is answered, not errored: %d %v", code, m)
	}
	if op, _ := m["owner_pane"].(string); op == "b/%2" {
		t.Fatalf("the pen moved to the twin while the owner is live: %v", m)
	}
	rows := r.identityRows()
	if row := rows["%1"]; row == nil || row["twin_of"] != nil {
		t.Fatalf("the owner must still be the owner: %v", row)
	}
}

// (7) HANDOVER ON EVIDENCE: once the owner's pane is GONE from the field, the
// next declaring seat takes the pen; the old owner's key proves nothing now.
func TestTwinRail_HandoverWhenOwnerPaneIsGone(t *testing.T) {
	r := newTwinRig(t)
	_, owner := r.declare("%1", "")
	r.declare("b/%2", "")
	r.ownerGone()
	code, m := r.declare("b/%2", "")
	if code != http.StatusOK {
		t.Fatalf("declare after the owner vanished: %d %v", code, m)
	}
	if op, _ := m["owner_pane"].(string); op != "b/%2" {
		t.Fatalf("with the owner's pane gone the next seat owns: owner_pane=%q (%v)", op, m)
	}
	if _, twin := m["twin_of"]; twin {
		t.Fatalf("the new owner is nobody's twin: %v", m)
	}
	code, _ = r.write(http.MethodPost, "/work", `{"text":"ghost of the old owner","by":"twin-mind"}`, "%1", keyOf(owner))
	if code == http.StatusOK {
		t.Fatalf("a vanished owner's key must not still write")
	}
}

// (8) EXPLICIT RELEASE: the owner may hand the pen over, witnessed; the twin's
// next declaration owns.
func TestTwinRail_OwnerReleasesThePen(t *testing.T) {
	r := newTwinRig(t)
	_, owner := r.declare("%1", "")
	r.declare("b/%2", "")
	code, m := r.declare("%1", `,"release":true,"key":"`+keyOf(owner)+`"`)
	if code != http.StatusOK {
		t.Fatalf("release: %d %v", code, m)
	}
	code, m = r.declare("b/%2", "")
	if op, _ := m["owner_pane"].(string); code != http.StatusOK || op != "b/%2" {
		t.Fatalf("after a release the twin's declaration owns: %d %v", code, m)
	}
}

// (9) ONE SOCKET, ONE SEAT PER UUID: with a single server nothing changes — a
// repeated declaration from the same pane stays the owner and no twin appears.
func TestTwinRail_OneSocketUnchanged(t *testing.T) {
	r := newTwinRig(t)
	withSockets(t, []tmuxSock{{Name: "a", Path: filepath.Join(r.home, "sockA")}})
	old := paneUUIDMap
	paneUUIDMap = func() map[string]string { return map[string]string{"%1": twinUUID} }
	t.Cleanup(func() { paneUUIDMap = old })
	for i := 0; i < 2; i++ {
		code, m := r.declare("%1", "")
		if code != http.StatusOK {
			t.Fatalf("declare #%d: %d %v", i+1, code, m)
		}
		if _, twin := m["twin_of"]; twin {
			t.Fatalf("a re-declaration from the same seat is not a twin: %v", m)
		}
	}
}

// (10) OFF-BOX STAYS OFF: the twin door does not loosen the local-only door —
// a stranger declaring a live uuid from the tailnet is refused before anything.
func TestTwinRail_OffBoxDeclareStillLocalOnly(t *testing.T) {
	r := newTwinRig(t)
	req := httptest.NewRequest(http.MethodPost, "/identity", strings.NewReader(`{"uuid":"`+twinUUID+`","name":"stranger","pane":"%1"}`))
	req.RemoteAddr = "100.64.0.9:5555"
	rec := httptest.NewRecorder()
	r.c.handleIdentity(rec, req)
	var m map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &m)
	if rec.Code != http.StatusForbidden || m["error"] != "rail:local-only" {
		t.Fatalf("off-box declare: %d %v", rec.Code, m)
	}
}
