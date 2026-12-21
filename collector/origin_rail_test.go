package main

// origin_rail_test.go — the foreign-origin rail (higgs #11100): a browser page
// that is not the cockpit cannot WRITE to the hub from loopback; reads and
// non-browser callers are unchanged; the write preflight is scoped.

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestCockpitOriginsDefaultsAndAllowlist(t *testing.T) {
	d := cockpitOrigins(map[string]bool{}, ":7070")
	for _, o := range []string{"http://localhost:8088", "http://127.0.0.1:8088", "http://localhost:7070", "http://127.0.0.1:7070"} {
		if !d[o] {
			t.Fatalf("default cockpit set lacks %s: %v", o, d)
		}
	}
	if d["https://evil.example"] {
		t.Fatalf("default set must not include a stranger")
	}
	// a nonstandard listen carries its own port
	if !cockpitOrigins(map[string]bool{}, "127.0.0.1:7071")["http://127.0.0.1:7071"] {
		t.Fatalf("listen port not carried")
	}
	// an explicit allowlist is exactly the set — no implicit extras
	a := cockpitOrigins(map[string]bool{"https://cockpit.example": true}, ":7070")
	if len(a) != 1 || !a["https://cockpit.example"] {
		t.Fatalf("allowlist not exact: %v", a)
	}
}

func TestOriginForeign(t *testing.T) {
	ck := map[string]bool{"http://localhost:8088": true}
	cases := []struct {
		origin string
		want   bool
	}{
		{"", false},                      // not a browser: judged by the actor rails
		{"http://localhost:8088", false}, // the cockpit
		{" http://localhost:8088 ", false},
		{"https://evil.example", true},
		{"null", true}, // sandboxed frame / file:// page
		{"http://localhost:8089", true},
	}
	for _, c := range cases {
		if got := originForeign(c.origin, ck); got != c.want {
			t.Fatalf("originForeign(%q) = %v, want %v", c.origin, got, c.want)
		}
	}
}

func TestOriginRailRefusesForeignWritesOnly(t *testing.T) {
	ck := cockpitOrigins(map[string]bool{}, ":7070")
	hit := 0
	inner := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { hit++; w.WriteHeader(200) })
	srv := httptest.NewServer(originRail(ck, inner))
	defer srv.Close()
	do := func(method, origin string) *http.Response {
		req, _ := http.NewRequest(method, srv.URL+"/panes/send", strings.NewReader(`{"panes":["%999999"],"text":"x"}`))
		if origin != "" {
			req.Header.Set("Origin", origin)
		}
		resp, err := srv.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp
	}
	// a foreign page's POST: refused before the handler, with the rail named
	if resp := do("POST", "https://evil.example"); resp.StatusCode != 403 || hit != 0 {
		t.Fatalf("foreign POST: code %d hit %d", resp.StatusCode, hit)
	}
	// the cockpit's POST passes
	if resp := do("POST", "http://localhost:8088"); resp.StatusCode != 200 || hit != 1 {
		t.Fatalf("cockpit POST: code %d hit %d", resp.StatusCode, hit)
	}
	// a non-browser POST (no Origin: curl, the wire, a peer) passes — the actor rails judge it
	if resp := do("POST", ""); resp.StatusCode != 200 || hit != 2 {
		t.Fatalf("no-origin POST: code %d hit %d", resp.StatusCode, hit)
	}
	// a foreign page's GET passes (reads are not the keyboard)
	if resp := do("GET", "https://evil.example"); resp.StatusCode != 200 || hit != 3 {
		t.Fatalf("foreign GET: code %d hit %d", resp.StatusCode, hit)
	}
	// "null" origin is foreign
	if resp := do("POST", "null"); resp.StatusCode != 403 || hit != 3 {
		t.Fatalf("null-origin POST: code %d hit %d", resp.StatusCode, hit)
	}
}

func TestCorsScopesWritePreflightKeepsReadsOpen(t *testing.T) {
	ck := cockpitOrigins(map[string]bool{}, ":7070")
	inner := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(200) })
	srv := httptest.NewServer(cors(map[string]bool{}, ck, inner))
	defer srv.Close()
	preflight := func(origin, method string) string {
		req, _ := http.NewRequest(http.MethodOptions, srv.URL+"/panes/send", nil)
		req.Header.Set("Origin", origin)
		req.Header.Set("Access-Control-Request-Method", method)
		resp, err := srv.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != 204 {
			t.Fatalf("preflight code %d", resp.StatusCode)
		}
		return resp.Header.Get("Access-Control-Allow-Origin")
	}
	// a foreign page asking to POST gets NO Allow-Origin: the browser never sends the write
	if got := preflight("https://evil.example", "POST"); got != "" {
		t.Fatalf("foreign write preflight reflected %q", got)
	}
	// the cockpit asking to POST is reflected
	if got := preflight("http://localhost:8088", "POST"); got != "http://localhost:8088" {
		t.Fatalf("cockpit write preflight: %q", got)
	}
	// reads stay open cross-origin by default, exactly as before (dashboards)
	if got := preflight("https://evil.example", "GET"); got != "*" {
		t.Fatalf("read preflight narrowed: %q", got)
	}
	req, _ := http.NewRequest(http.MethodGet, srv.URL+"/social", nil)
	req.Header.Set("Origin", "https://dash.example")
	resp, err := srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.Header.Get("Access-Control-Allow-Origin") != "*" {
		t.Fatalf("plain GET lost its open CORS: %q", resp.Header.Get("Access-Control-Allow-Origin"))
	}
	// with an explicit allowlist, nothing is "*" — the pre-existing scoped mode
	strict := httptest.NewServer(cors(map[string]bool{"https://cockpit.example": true}, cockpitOrigins(map[string]bool{"https://cockpit.example": true}, ":7070"), inner))
	defer strict.Close()
	req2, _ := http.NewRequest(http.MethodGet, strict.URL+"/social", nil)
	req2.Header.Set("Origin", "https://dash.example")
	resp2, err := strict.Client().Do(req2)
	if err != nil {
		t.Fatal(err)
	}
	resp2.Body.Close()
	if resp2.Header.Get("Access-Control-Allow-Origin") != "" {
		t.Fatalf("allowlisted mode reflected a stranger: %q", resp2.Header.Get("Access-Control-Allow-Origin"))
	}
}

// Every keyboard reaches the panes through a POST — /panes/send is only one of
// them (higgs #11105: POST /work flip-to-doing summons; /via act, /relay,
// /act, /run drive). The rail is a middleware precisely so the set of paths is
// "all of them", and a declared X-8-Actor from a foreign page changes nothing.
func TestOriginRailCoversEveryWritePathAndIgnoresClaimedActor(t *testing.T) {
	ck := cockpitOrigins(map[string]bool{}, ":7070")
	hit := map[string]int{}
	inner := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { hit[r.URL.Path]++; w.WriteHeader(200) })
	srv := httptest.NewServer(originRail(ck, inner))
	defer srv.Close()
	for _, p := range []string{"/work", "/panes/send", "/via", "/relay", "/act", "/run", "/focus", "/identity"} {
		req, _ := http.NewRequest(http.MethodPost, srv.URL+p+"?peer=x&to=/act", strings.NewReader(`{"id":1,"status":"doing","by":"operator"}`))
		req.Header.Set("Origin", "https://evil.example")
		req.Header.Set("X-8-Actor", "higgs") // a page may claim any mind: CORS allows the header
		resp, err := srv.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != 403 || hit[p] != 0 {
			t.Fatalf("%s from a foreign page: code %d, handler hits %d", p, resp.StatusCode, hit[p])
		}
	}
	// the same writes from the cockpit all reach their handlers
	for _, p := range []string{"/work", "/panes/send", "/via"} {
		req, _ := http.NewRequest(http.MethodPost, srv.URL+p, strings.NewReader(`{}`))
		req.Header.Set("Origin", "http://127.0.0.1:8088")
		resp, err := srv.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != 200 || hit[p] != 1 {
			t.Fatalf("%s from the cockpit: code %d hits %d", p, resp.StatusCode, hit[p])
		}
	}
}

// The cockpit set is EXPLICIT on purpose (higgs #11105 (2)): agents on this
// host serve pages on arbitrary localhost ports and the seat browsers visit
// them, so "any local port" would make each of those a trusted keyboard. A
// cockpit on another port is one env away: -origins / EIGHT_ORIGINS.
func TestOriginRailLocalhostOtherPortIsForeignUnlessListed(t *testing.T) {
	ck := cockpitOrigins(map[string]bool{}, ":7070")
	for _, o := range []string{"http://localhost:5173", "http://127.0.0.1:3000", "http://[::1]:8088", "https://localhost:8088"} {
		if !originForeign(o, ck) {
			t.Fatalf("%s must be foreign by default", o)
		}
	}
	listed := cockpitOrigins(map[string]bool{"http://localhost:5173": true}, ":7070")
	if originForeign("http://localhost:5173", listed) {
		t.Fatalf("a listed origin must be the cockpit")
	}
	if !originForeign("http://localhost:8088", listed) {
		t.Fatalf("an explicit allowlist replaces the defaults, it does not extend them")
	}
}

// sibling-1's eleven-origin table (ledger #11115), carried verbatim. Under
// this PR's EXPLICIT cockpit set three "any local port" rows flip to foreign
// (https://localhost, http://[::1]:8088, HTTP://LOCALHOST:8088/) — a browser
// sends a normalised lowercase Origin without a trailing slash, and only the
// listed origins are the cockpit; everything else is a page from somewhere.
func TestOriginForeignElevenOriginTable(t *testing.T) {
	ck := cockpitOrigins(map[string]bool{}, ":7070")
	rows := []struct {
		origin string
		want   bool
	}{
		{"", false},                      // curl, the wire, same-origin
		{"http://localhost:8088", false}, // the cockpit
		{"http://127.0.0.1:8088", false},
		{"https://localhost", true},      // any-local-port: foreign under the explicit set
		{"http://[::1]:8088", true},      // not listed by default (add via -origins)
		{"HTTP://LOCALHOST:8088/", true}, // not a browser-normalised Origin
		{"https://evil.example", true},
		{"http://localhost.evil.example", true},
		{"http://10.0.0.5:8088", true},
		{"null", true},
		{"file://", true},
	}
	for _, r := range rows {
		if got := originForeign(r.origin, ck); got != r.want {
			t.Fatalf("originForeign(%q) = %v, want %v", r.origin, got, r.want)
		}
	}
}
