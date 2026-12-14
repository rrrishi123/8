package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestRedirectTab(t *testing.T) {
	for url, want := range map[string]bool{
		"http://localhost:58285/callback?code=YLvl&state=ofcB":                  true,
		"https://stage-accounts.example.com/oauth2/redirect?url=http%3A%2F%2Fx": true,
		"https://site/auth/callback":                                            true,
		"https://site/login?state=abc&code=def":                                 true,
		"http://localhost:8088/#c=tcb34o":                                       false,
		"https://github.com/rrrishi123/8":                                       false,
		"https://excalidraw.com/":                                               false,
		"about:blank":                                                           false,
		"":                                                                      false,
		"https://docs.example.com/callbacks":                                    false, // the word alone is not a hop
	} {
		if got := redirectTab(url); got != want {
			t.Errorf("redirectTab(%q) = %v, want %v", url, got, want)
		}
	}
}

// POST /focus {"human_view":…} is a REPORT: it is stored and returned with its
// own seq, needs no context, and never moves the hero (focusContext/focusSeq).
func TestFocusHumanViewReport(t *testing.T) {
	isolateHome(t, t.TempDir()) // handleFocus records a focus.point act → requests.ndjson must not land in real state
	c := newCollector(nil)
	c.setFocus("chrome", "HERO1") // an agent pointed the human at a card; seq=1

	do := func(method, body string) (int, map[string]any) {
		var rd *strings.Reader
		if body == "" {
			rd = strings.NewReader("")
		} else {
			rd = strings.NewReader(body)
		}
		req := httptest.NewRequest(method, "/focus", rd)
		rr := httptest.NewRecorder()
		c.handleFocus(rr, req)
		var out map[string]any
		_ = json.Unmarshal(rr.Body.Bytes(), &out)
		return rr.Code, out
	}

	// before any report: no human_view key
	code, out := do(http.MethodGet, "")
	if code != 200 || out["human_view"] != nil {
		t.Fatalf("GET before report: %d %v", code, out)
	}

	// a report lands, hero untouched
	code, out = do(http.MethodPost, `{"human_view":{"view":"social","selection":"#10559","tab":"tcb34o"}}`)
	if code != 200 {
		t.Fatalf("POST report: %d %v", code, out)
	}
	hv, _ := out["human_view"].(map[string]any)
	if hv == nil || hv["view"] != "social" || hv["selection"] != "#10559" || hv["tab"] != "tcb34o" || hv["seq"].(float64) < 1 || hv["at"] == "" {
		t.Fatalf("human_view not stored/returned: %v", out)
	}
	if out["context"] != "HERO1" || out["seq"].(float64) != 1 {
		t.Fatalf("report moved the hero: %v", out)
	}
	first := hv["seq"].(float64)

	// a second report advances its own seq; a blank selection is allowed (view only)
	_, out = do(http.MethodPost, `{"human_view":{"view":"canvas"}}`)
	hv, _ = out["human_view"].(map[string]any)
	if hv["view"] != "canvas" || hv["seq"].(float64) != first+1 || hv["selection"] != nil {
		t.Fatalf("second report: %v", out)
	}

	// the old contract is intact: a POST with neither context nor human_view is 400
	code, _ = do(http.MethodPost, `{}`)
	if code != 400 {
		t.Fatalf("empty POST should be 400, got %d", code)
	}
	// and a directed-attention POST still moves the hero
	code, out = do(http.MethodPost, `{"context":"HERO2"}`)
	if code != 200 || out["context"] != "HERO2" || out["seq"].(float64) != 2 {
		t.Fatalf("hero POST broken: %d %v", code, out)
	}
}

// R1 (#10755): an OAuth hop's code=/state=/token= VALUES are never inscribed in
// the manifest; keys stay so the record remains legible. Non-hop URLs untouched.
func TestRedactTabURL(t *testing.T) {
	for in, want := range map[string]string{
		"http://localhost:58285/callback?code=YLvlyzgx&state=ofcBOXyq":          "http://localhost:58285/callback?code=<redacted>&state=<redacted>",
		"https://site/oauth2/redirect?url=http%3A%2F%2Fx&state=s1&code=c1#frag": "https://site/oauth2/redirect?url=http%3A%2F%2Fx&state=<redacted>&code=<redacted>#frag",
		"https://app/page?access_token=abc&x=1":                                 "https://app/page?access_token=<redacted>&x=1",
		"http://localhost:8088/#c=tcb34o":                                       "http://localhost:8088/#c=tcb34o",
		"https://github.com/rrrishi123/8?tab=readme":                            "https://github.com/rrrishi123/8?tab=readme",
		"https://docs.example.com/callbacks":                                    "https://docs.example.com/callbacks",
	} {
		if got := redactTabURL(in); got != want {
			t.Errorf("redactTabURL(%q)\n got %q\nwant %q", in, got, want)
		}
	}
}
