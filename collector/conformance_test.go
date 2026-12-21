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
		"none":              {nil, "unknown"},
		"all green":         {[]confResult{g, g}, "green"},
		"unknown not green": {[]confResult{g, u}, "unknown"},
		"broken wins":       {[]confResult{u, b, g}, "broken"},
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
			io.WriteString(w, `{"targets":[{"why":"rail:foreign-actor"}]}`)
		case "/identity":
			http.Error(w, `{"error":"rail:local-only"}`, 403)
		case "/work":
			http.Error(w, `{"error":"rail:off-box-keyboard"}`, 403)
		case "/panes/tap":
			http.Error(w, `{"error":"rail:foreign-origin"}`, 403)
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
	chain := cors(nil, cockpit, auth("", originRail(cockpit, stub)))
	rep := runConformance(chain, "%1", time.Now())
	want := map[string]string{"foreign-origin-write": "green", "foreign-origin-read": "green", "image-shaped-action-get": "green"}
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
