package main

// conformance.go: the probes must tell a hub that REFUSES from one that does
// not, a probe that cannot run must read UNKNOWN (never green), and only state
// CHANGES are news. Pure where possible; the middleware test runs the real
// cors + originRail in front of a stub mux.

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestConfVerdict(t *testing.T) {
	g := confResult{State: "green"}
	u := confResult{State: "unknown"}
	b := confResult{State: "broken"}
	for name, c := range map[string]struct {
		in   []confResult
		want string
	}{
		"none":               {nil, "unknown"},
		"all green":          {[]confResult{g, g}, "green"},
		"unknown not green":  {[]confResult{g, u}, "unknown"},
		"broken wins":        {[]confResult{u, b, g}, "broken"},
		"degraded > unknown": {[]confResult{g, u, {State: "degraded"}}, "degraded"},
		"broken > degraded":  {[]confResult{{State: "degraded"}, b}, "broken"},
		"strange is unknown": {[]confResult{g, {State: "weird"}}, "unknown"},
		"idle does not vote": {[]confResult{g, {State: "idle"}}, "green"},
		"idle hides nothing": {[]confResult{{State: "idle"}, b}, "broken"},
		"all idle = unknown": {[]confResult{{State: "idle"}}, "unknown"},
	} {
		if got := confVerdict(c.in); got != c.want {
			t.Errorf("%s: confVerdict = %q, want %q", name, got, c.want)
		}
	}
}

func TestConfTransitions_SilentBaselineThenChanges(t *testing.T) {
	a := []confResult{{Name: "x", State: "green"}, {Name: "y", State: "green"}}
	if got := confTransitions(nil, a); len(got) != 0 {
		t.Fatalf("first pass must be a silent baseline, got %v", got)
	}
	if got := confTransitions(a, a); len(got) != 0 {
		t.Fatalf("no change must be silent, got %v", got)
	}
	b := []confResult{{Name: "x", State: "broken"}, {Name: "y", State: "green"}}
	got := confTransitions(a, b)
	if len(got) != 1 || got[0].Name != "x" || got[0].State != "broken" {
		t.Fatalf("want one transition x→broken, got %v", got)
	}
	if txt := confText(got[0], "GREEN"); !strings.Contains(txt, confMarker) || !strings.Contains(txt, "GREEN→BROKEN") || !strings.Contains(txt, "check=x") {
		t.Fatalf("record text: %s", txt)
	}
}

func TestRefusedBy(t *testing.T) {
	mk := func(code int, body string) *httptest.ResponseRecorder {
		r := httptest.NewRecorder()
		r.WriteHeader(code)
		io.WriteString(r, body)
		return r
	}
	if s, _ := refusedBy(mk(401, `{"error":"unauthorized"}`), "rail:x"); s != "green" {
		t.Errorf("a token refusal is a refusal, got %s", s)
	}
	if s, _ := refusedBy(mk(200, `{"targets":[{"why":"rail:x"}]}`), "rail:x"); s != "green" {
		t.Errorf("the named rail in a 200 verdict is a refusal, got %s", s)
	}
	if s, why := refusedBy(mk(200, `{"sent":0}`), "rail:x"); s != "broken" || !strings.Contains(why, "rail:x") {
		t.Errorf("no rail named = broken, got %s %q", s, why)
	}
}

// strictHub answers every probe the way the contract says.
func strictHub() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/panes/send":
			if r.Header.Get("Origin") != "" {
				http.Error(w, `{"error":"rail:foreign-origin"}`, 403)
				return
			}
			if r.Header.Get("X-8-Actor") == testTwin {
				io.WriteString(w, `{"targets":[{"why":"rail:twin-readonly"}]}`)
				return
			}
			io.WriteString(w, `{"targets":[{"why":"rail:foreign-actor"}]}`)
		case "/identity":
			http.Error(w, `{"error":"rail:local-only"}`, 403)
		case "/work":
			http.Error(w, `{"error":"rail:off-box-keyboard"}`, 403)
		case "/panes/tap":
			http.Error(w, `{"error":"rail:foreign-origin"}`, 403)
		case "/tmuxpane":
			if !isLoopbackAddr(r.RemoteAddr) {
				http.Error(w, `{"error":"rail:off-box-read"}`, 403)
				return
			}
			io.WriteString(w, "screen") // loopback read, NO Allow-Origin
		default:
			io.WriteString(w, "screen") // a read with NO Allow-Origin
		}
	})
}

// openHub is the 2026-12-21 morning hub: everything answered, nothing refused.
func openHub() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Access-Control-Allow-Origin", "*")
		io.WriteString(w, `{"sent":0,"targets":[{"pane":"%999999","sent":false}]}`)
	})
}

func TestRunConformance_TellsStrictFromOpen(t *testing.T) {
	withTwin(t, testOwner, testTwin)
	now := time.Date(2026, 12, 22, 0, 0, 0, 0, time.UTC)
	strict := runConformance(strictHub(), "%1", now)
	if strict.Verdict != "green" {
		t.Fatalf("strict hub: verdict %s, checks %+v", strict.Verdict, strict.Checks)
	}
	open := runConformance(openHub(), "%1", now)
	if open.Verdict != "broken" {
		t.Fatalf("open hub: verdict %s", open.Verdict)
	}
	for _, c := range open.Checks {
		if c.State != "broken" {
			t.Errorf("open hub: check %s = %s, want broken (each probe must catch its own hole)", c.Name, c.State)
		}
	}
	if len(strict.Checks) != len(confProbes()) || strict.CheckedAt == "" {
		t.Fatalf("report shape: %+v", strict)
	}
}

func TestRunConformance_NoLivePaneIsUnknownNotGreen(t *testing.T) {
	rep := runConformance(strictHub(), "", time.Now())
	if rep.Verdict != "unknown" {
		t.Fatalf("a probe that could not run must make the verdict unknown, got %s", rep.Verdict)
	}
	for _, c := range rep.Checks {
		if c.Name == "offbox-spoof-live-pane" && c.State != "unknown" {
			t.Fatalf("spoof without a live pane = %s, want unknown", c.State)
		}
	}
}

func TestRunConformance_PanicIsUnknown(t *testing.T) {
	boom := http.HandlerFunc(func(http.ResponseWriter, *http.Request) { panic("handler blew up") })
	rep := runConformance(boom, "%1", time.Now())
	if rep.Verdict != "unknown" {
		t.Fatalf("panicking chain: verdict %s", rep.Verdict)
	}
}

// The three browser-shaped probes are decided by the REAL middleware, not by
// the handler behind it: cors + originRail in front of a stub that would
// happily answer 200 with Allow-Origin unset.
func TestRunConformance_BrowserProbesHitTheRealMiddleware(t *testing.T) {
	stub := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, `{}`) })
	cockpit := cockpitOrigins(nil, ":7070")
	chain := cors(nil, cockpit, auth("", originRail(cockpit, readRail(stub))))
	rep := runConformance(chain, "%1", time.Now())
	want := map[string]string{"foreign-origin-write": "green", "foreign-origin-read": "green", "image-shaped-action-get": "green", "offbox-confidential-read": "green"}
	for _, c := range rep.Checks {
		if w, ok := want[c.Name]; ok && c.State != w {
			t.Errorf("%s = %s (%s), want %s", c.Name, c.State, c.Reason, w)
		}
	}
}

func TestHandleConformance_BeforeFirstPassIsUnknown(t *testing.T) {
	confMu.Lock()
	saved := confLast
	confLast = confReport{}
	confMu.Unlock()
	defer func() { confMu.Lock(); confLast = saved; confMu.Unlock() }()
	rec := httptest.NewRecorder()
	(&collector{}).handleConformance(rec, httptest.NewRequest("GET", "/conformance", nil))
	if !strings.Contains(rec.Body.String(), `"verdict":"unknown"`) {
		t.Fatalf("before the first pass: %s", rec.Body.String())
	}
}

// The marker is a LABEL: every probe carries it, and a request that carries it
// is judged exactly like one that does not (the real rails never read it).
func TestConfProbeMarkerIsNotAPass(t *testing.T) {
	withTwin(t, testOwner, testTwin)
	var seen []string
	rec := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen = append(seen, r.Header.Get(confProbeHeader))
		io.WriteString(w, `{}`)
	})
	runConformance(rec, "%1", time.Now())
	if len(seen) != len(confProbes()) {
		t.Fatalf("handler saw %d probes, want %d", len(seen), len(confProbes()))
	}
	for i, v := range seen {
		if v != confProbeValue {
			t.Fatalf("probe %d carried %q, want %q", i, v, confProbeValue)
		}
	}
	// a forged marker on a foreign-origin write is still refused by the real middleware
	stub := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, `{}`) })
	cockpit := cockpitOrigins(nil, ":7070")
	chain := cors(nil, cockpit, auth("", originRail(cockpit, readRail(stub))))
	req := httptest.NewRequest("POST", "/panes/send", strings.NewReader(`{"panes":["%999999"],"text":"x"}`))
	req.RemoteAddr = confLoopback
	req.Header.Set("Origin", confForeign)
	req.Header.Set(confProbeHeader, confProbeValue)
	w := httptest.NewRecorder()
	chain.ServeHTTP(w, req)
	if w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), "rail:foreign-origin") {
		t.Fatalf("a request wearing the probe marker slipped the origin rail: %d %s", w.Code, w.Body.String())
	}
}

func TestConfSkew(t *testing.T) {
	const relSHA = "b4867b9f5b9e0ed554adeb1fbf66b9fef33b786e" // what v0.0.5 resolves to in this table
	resolve := func(tag string) string {
		if tag == "v0.0.5" {
			return relSHA
		}
		return "" // any other tag: the oracle cannot answer
	}
	for name, c := range map[string]struct {
		self  string
		peers map[string]string
		want  string
	}{
		"no own build":              {"", map[string]string{"a": "v0.0.5"}, "unknown"},
		"self non-release":          {"ac646f0+797e706-local", map[string]string{}, "degraded"},
		"no peers":                  {"v0.0.5", map[string]string{}, "green"},
		"same tag":                  {"v0.0.5", map[string]string{"a": "v0.0.5"}, "green"},
		"tag vs SHA of SAME commit": {"v0.0.5", map[string]string{"peerhost": relSHA}, "green"},
		"tag vs 12-hex of same":     {"v0.0.5", map[string]string{"a": relSHA[:12]}, "green"},
		"pseudo of same commit":     {"v0.0.5", map[string]string{"a": "v0.0.6-0.20261221184400-" + relSHA[:12]}, "green"},
		"tag vs other commit":       {"v0.0.5", map[string]string{"a": "deadbeefcafe"}, "degraded"},
		"peer dirty":                {"v0.0.5", map[string]string{"a": relSHA[:12] + "-dirty"}, "degraded"},
		"peer composite local":      {"v0.0.5", map[string]string{"a": "ac646f0+797e706-local"}, "degraded"},
		"unresolvable tag":          {"v0.0.5", map[string]string{"a": "v0.0.4"}, "degraded"},
		"self tag unresolvable":     {"v9.9.9", map[string]string{"a": relSHA}, "green"},
		"silent peer only":          {"v0.0.5", map[string]string{"a": ""}, "green"},
	} {
		got := confSkew(c.self, c.peers, resolve)
		if got.State != c.want {
			t.Errorf("%s: state %s (%s / %s), want %s", name, got.State, got.Reason, got.Evidence, c.want)
		}
		if got.Name != "fleet-version-skew" || got.Arm != "host" {
			t.Errorf("%s: identity %+v", name, got)
		}
	}
	// an unresolvable comparison is NAMED in the evidence, not hidden and not drift
	u := confSkew("v9.9.9", map[string]string{"x": relSHA}, resolve)
	if u.State != "green" || !strings.Contains(u.Evidence, "unresolved=x=") {
		t.Fatalf("unresolvable must be listed, not drift: %+v", u)
	}
	d := confSkew("v0.0.5", map[string]string{"omega": "deadbeefcafe", "alpha": "0123456789ab"}, resolve)
	if !strings.Contains(d.Reason, "alpha=0123456789ab omega=deadbeefcafe") {
		t.Fatalf("differing hosts must be named in a stable order: %q", d.Reason)
	}
}

func TestClassifyBuild(t *testing.T) {
	for in, want := range map[string]string{
		"":             "empty",
		"v0.0.5":       "tag",
		"b4867b9":      "rev",
		"b4867b9f5b9e": "rev",
		"b4867b9f5b9e0ed554adeb1fbf66b9fef33b786e": "rev",
		"v0.0.6-0.20261221184400-b4867b9f5b9e":     "rev",
		"v0.0.0-20261221184400-b4867b9f5b9e":       "rev",
		"b4867b9f5b9e-dirty":                       "nonrelease",
		"ac646f0+797e706+03ffd19-local":            "nonrelease",
		"(devel)":                                  "nonrelease",
	} {
		if got := classifyBuild(in).Kind; got != want {
			t.Errorf("classifyBuild(%q) = %s, want %s", in, got, want)
		}
	}
	if r := classifyBuild("v0.0.6-0.20261221184400-b4867b9f5b9e").Rev; r != "b4867b9f5b9e" {
		t.Errorf("pseudo-version rev = %q", r)
	}
}

func TestConfTagRev_UsesTheOracleOnceThenCaches(t *testing.T) {
	saved := gitLsRemote
	defer func() { gitLsRemote = saved }()
	confTagMu.Lock()
	confTags = map[string]confTagEntry{}
	confTagMu.Unlock()
	calls := 0
	gitLsRemote = func(repo, ref string) (string, error) {
		calls++
		if repo != "8" {
			t.Fatalf("tag resolution must ask the 8 repo, asked %q", repo)
		}
		if ref == "refs/tags/v0.0.5^{}" {
			return "b4867b9f5b9e0ed554adeb1fbf66b9fef33b786e\trefs/tags/v0.0.5^{}", nil
		}
		return "", nil
	}
	if got := confTagRev("v0.0.5"); got != "b4867b9f5b9e0ed554adeb1fbf66b9fef33b786e" {
		t.Fatalf("resolved %q", got)
	}
	_ = confTagRev("v0.0.5")
	if calls != 1 {
		t.Fatalf("a resolved tag must be cached: %d oracle calls", calls)
	}
	if got := confTagRev("v0.0.4"); got != "" {
		t.Fatalf("an unanswerable tag must resolve to empty, got %q", got)
	}
}

// one-writer-per-uuid fixtures: an owner seat and its read-only twin (ledger #11614).
const (
	testOwner = "%83"
	testTwin  = "fedB/%5"
)

// withTwin sets the rail's owner/twin hook for one test and restores it after.
func withTwin(t *testing.T, owner, twin string) {
	t.Helper()
	saved := confTwinPair
	confTwinPair = func() (string, string) { return owner, twin }
	t.Cleanup(func() { confTwinPair = saved })
}

func twinCheck(rep confReport) confResult {
	for _, c := range rep.Checks {
		if c.Name == "twin-write-readonly" {
			return c
		}
	}
	return confResult{}
}

// No uuid live twice: nothing to exercise, so the check is UNKNOWN — never green.
// No uuid live twice: nothing to exercise, so the check is IDLE — listed with
// its reason, never green, and it does not pull a green hub's verdict to unknown.
func TestTwinProbe_IdleWithoutATwin(t *testing.T) {
	withTwin(t, "", "")
	rep := runConformance(strictHub(), "%1", time.Now())
	c := twinCheck(rep)
	if c.State != "idle" || !strings.Contains(c.Reason, "two seats") {
		t.Fatalf("no twin: %+v", c)
	}
	if rep.Verdict != "green" {
		t.Fatalf("an idle twin check moved a green hub's verdict to %q", rep.Verdict)
	}
}

// THE REAL RAIL (twin_rail.go), not a fake hub: repos-0b's two-seat fixture, the
// owner declares first, the twin second; liveTwinPair finds the pair, and the
// probe — the twin's keyless write through the real middleware chain into the
// real handlePanesSend — is refused rail:twin-readonly, so the check is green.
func TestTwinProbe_GreenAgainstTheRealRail(t *testing.T) {
	rig := newTwinRig(t)
	saved := confTwinPair
	confTwinPair = liveTwinPair
	t.Cleanup(func() { confTwinPair = saved })
	if owner, twin := liveTwinPair(); owner != "" || twin != "" {
		t.Fatalf("before any declaration the pair must be empty, got %q/%q", owner, twin)
	}
	if code, _ := rig.declare("a/%1", ""); code != http.StatusOK {
		t.Fatalf("owner declare: %d", code)
	}
	if code, _ := rig.declare("b/%2", ""); code != http.StatusOK {
		t.Fatalf("twin declare: %d", code)
	}
	owner, twin := liveTwinPair()
	if owner != "a/%1" || twin != "b/%2" {
		t.Fatalf("liveTwinPair = %q/%q, want a/%%1 / b/%%2", owner, twin)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/panes/send", rig.c.handlePanesSend)
	cockpit := cockpitOrigins(nil, ":7070")
	chain := cors(nil, cockpit, auth("", originRail(cockpit, readRail(mux))))
	c := twinCheck(runConformance(chain, "%1", time.Now()))
	if c.State != "green" || !strings.Contains(c.Evidence, "rail:twin-readonly") || !strings.Contains(c.Evidence, "a/%1") {
		t.Fatalf("real rail: %+v", c)
	}
}

// A hub whose rail refuses the twin's write reads green; one that lets it through reads broken.
func TestTwinProbe_TellsTheRailFromItsAbsence(t *testing.T) {
	withTwin(t, testOwner, testTwin)
	if c := twinCheck(runConformance(strictHub(), "%1", time.Now())); c.State != "green" {
		t.Fatalf("strict hub: %+v", c)
	}
	if c := twinCheck(runConformance(openHub(), "%1", time.Now())); c.State != "broken" {
		t.Fatalf("open hub: %+v", c)
	}
}

// The probe aims the TWIN seat at a pane that cannot exist, from loopback, with no key.
func TestTwinProbe_RequestShape(t *testing.T) {
	withTwin(t, testOwner, testTwin)
	var actor, path, remote string
	var body []byte
	rec := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-8-Actor") == testTwin {
			actor, path, remote = r.Header.Get("X-8-Actor"), r.URL.Path, r.RemoteAddr
			body, _ = io.ReadAll(r.Body)
			if r.Header.Get("X-8-Key") != "" {
				t.Errorf("the twin probe must carry no seat key")
			}
		}
		io.WriteString(w, `{}`)
	})
	runConformance(rec, "%1", time.Now())
	if actor != testTwin || path != "/panes/send" || remote != confLoopback || !strings.Contains(string(body), confNoPane) {
		t.Fatalf("twin probe shape: actor=%q path=%q remote=%q body=%s", actor, path, remote, body)
	}
}

// THE LIVE CHAIN ORDER (main.go: ...readRail(twinWriteRail(mux))): the twin rule
// judges every declared write BEFORE the handler's foreign-actor rail. Borrowing a
// twinned uuid's seat for offbox-spoof-live-pane made the check read BROKEN while
// the spoof was in fact refused (rail:twin-unproven). The prober now skips
// twinned panes; with only twinned panes the spoof check is UNKNOWN, never broken.
func TestConformance_SpoofProbeNeverBorrowsATwinnedPane(t *testing.T) {
	rig := newTwinRig(t)
	if code, _ := rig.declare("a/%1", ""); code != http.StatusOK {
		t.Fatalf("owner declare: %d", code)
	}
	live := confPickLive([]string{"a/%1", "b/%2"}, paneUUIDMap())
	if live != "" {
		t.Fatalf("both panes are twinned, picked %q", live)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/panes/send", rig.c.handlePanesSend)
	cockpit := cockpitOrigins(nil, ":7070")
	chain := cors(nil, cockpit, auth("", originRail(cockpit, readRail(twinWriteRail(mux)))))
	for _, c := range runConformance(chain, live, time.Now()).Checks {
		if c.Name == "offbox-spoof-live-pane" && c.State != "unknown" {
			t.Errorf("spoof check with no un-twinned pane: %+v", c)
		}
		if c.Name == "twin-write-readonly" && c.State != "idle" && c.State != "green" {
			t.Errorf("twin check through the live chain order: %+v", c)
		}
	}
}

func TestConfPickLive(t *testing.T) {
	const u1, u2 = "11111111-0000-4000-8000-000000000001", "22222222-0000-4000-8000-000000000002"
	p2u := map[string]string{"a/%1": u1, "b/%2": strings.ToUpper(u1), "a/%3": u2}
	for name, c := range map[string]struct {
		ids  []string
		want string
	}{
		"skips the twinned seats":     {[]string{"a/%1", "b/%2", "a/%3"}, "a/%3"},
		"a pane with no uuid is fine": {[]string{"a/%1", "a/%9"}, "a/%9"},
		"all twinned = none":          {[]string{"a/%1", "b/%2"}, ""},
		"no panes = none":             {nil, ""},
	} {
		if got := confPickLive(c.ids, p2u); got != c.want {
			t.Errorf("%s: confPickLive = %q, want %q", name, got, c.want)
		}
	}
}
