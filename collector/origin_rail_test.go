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
	// an explicit allowlist ADDS to the defaults (v0.0.5.1, higgs #11528): a
	// second cockpit is named, the first is not unseated
	a := cockpitOrigins(map[string]bool{"https://cockpit.example": true}, ":7070")
	if !a["https://cockpit.example"] {
		t.Fatalf("allowlisted origin missing: %v", a)
	}
	for _, o := range []string{"http://localhost:8088", "http://127.0.0.1:8088", "http://localhost:7070", "http://127.0.0.1:7070"} {
		if !a[o] {
			t.Fatalf("an allowlist must not drop the default %s: %v", o, a)
		}
	}
	if len(a) != 5 {
		t.Fatalf("allowlist + defaults = 5 origins, got %d: %v", len(a), a)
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
	// the PUBLIC read set stays open cross-origin by default (fleet.html on
	// other hosts); every other read is reflected for the cockpit only
	// (higgs #11126 (1): /tmuxpane, /work, /social carry confidential text)
	get := func(path, origin string) string {
		req, _ := http.NewRequest(http.MethodGet, srv.URL+path, nil)
		req.Header.Set("Origin", origin)
		resp, err := srv.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp.Header.Get("Access-Control-Allow-Origin")
	}
	for _, p := range []string{"/health", "/budget", "/nodes", "/hostres", "/container", "/peers", "/ready"} {
		if got := get(p, "https://dash.example"); got != "*" {
			t.Fatalf("public read %s lost its open CORS: %q", p, got)
		}
	}
	for _, p := range []string{"/social", "/work", "/tmuxpane", "/tmuxsummary", "/attention", "/identity", "/panes", "/db", "/manifest"} {
		if got := get(p, "https://dash.example"); got != "" {
			t.Fatalf("confidential read %s reflected a stranger: %q", p, got)
		}
		if got := get(p, "http://localhost:8088"); got != "http://localhost:8088" {
			t.Fatalf("confidential read %s not reflected for the cockpit: %q", p, got)
		}
	}
	// a non-public read preflight is never "*"
	if got := preflight("https://evil.example", "GET"); got != "" {
		t.Fatalf("non-public read preflight reflected a stranger: %q", got)
	}
	// with an explicit allowlist (v0.0.5.1, higgs #11528): the PUBLIC read set
	// is STILL "*" (fleet.html on another host keeps reading this hub), a
	// stranger still gets nothing on a confidential read, and BOTH the listed
	// origin and the default cockpit are reflected
	allow := map[string]bool{"https://cockpit.example": true}
	strict := httptest.NewServer(cors(allow, cockpitOrigins(allow, ":7070"), inner))
	defer strict.Close()
	sget := func(path, origin string) string {
		req, _ := http.NewRequest(http.MethodGet, strict.URL+path, nil)
		req.Header.Set("Origin", origin)
		resp, err := strict.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp.Header.Get("Access-Control-Allow-Origin")
	}
	if got := sget("/health", "https://dash.example"); got != "*" {
		t.Fatalf("allowlisted mode must keep the public read open: %q", got)
	}
	if got := sget("/tmuxpane", "https://dash.example"); got != "" {
		t.Fatalf("allowlisted mode reflected a stranger on a confidential read: %q", got)
	}
	if got := sget("/tmuxpane", "https://cockpit.example"); got != "https://cockpit.example" {
		t.Fatalf("listed origin not reflected: %q", got)
	}
	if got := sget("/tmuxpane", "http://localhost:8088"); got != "http://localhost:8088" {
		t.Fatalf("the default cockpit must survive an allowlist: %q", got)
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
	if originForeign("http://localhost:8088", listed) {
		t.Fatalf("an allowlist extends the defaults: :8088 stays the cockpit (v0.0.5.1, higgs #11528)")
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

// GET KEYBOARDS (sibling-1 #11127, higgs #11126 (2)): an <img src> or a
// navigation carries NO Origin, so the Origin rule cannot see it — the action
// paths are therefore railed for EVERY method, and the browser's own Fetch
// Metadata (sent on every request by Chromium and Firefox, loopback included)
// tells the non-fetch shapes apart. curl and the wire send no Sec-Fetch-* and
// pass; the cockpit's fetch() passes; every browser shape that is not the
// cockpit's fetch is refused, nothing runs.
func TestOriginRailGuardsActionPathsForEveryMethod(t *testing.T) {
	ck := cockpitOrigins(map[string]bool{}, ":7070")
	hit := map[string]int{}
	inner := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { hit[r.URL.Path]++; w.WriteHeader(200) })
	srv := httptest.NewServer(originRail(ck, inner))
	defer srv.Close()
	get := func(path string, hdr map[string]string) int {
		req, _ := http.NewRequest(http.MethodGet, srv.URL+path+"?pane=%25999999&keys=x&enter=1", nil)
		for k, v := range hdr {
			req.Header.Set(k, v)
		}
		resp, err := srv.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp.StatusCode
	}
	actions := []string{"/tmuxsend", "/panes/tap", "/act", "/work/next", "/work/playlist", "/daemonsignal", "/adapters/fire", "/nvimopen", "/dedup", "/matrix", "/sessions"}
	browserShapes := []map[string]string{
		{"Sec-Fetch-Mode": "no-cors", "Sec-Fetch-Site": "same-site", "Sec-Fetch-Dest": "image"}, // <img> from a page on another local port
		{"Sec-Fetch-Mode": "navigate", "Sec-Fetch-Site": "cross-site", "Sec-Fetch-Dest": "document"},
		{"Sec-Fetch-Mode": "cors", "Sec-Fetch-Site": "cross-site", "Origin": "https://evil.example"},
		{"Origin": "https://evil.example"}, // a browser without Fetch Metadata still sends Origin on fetch
		{"Sec-Fetch-Mode": "no-cors", "Sec-Fetch-Site": "cross-site"},
	}
	for _, p := range actions {
		for i, h := range browserShapes {
			if code := get(p, h); code != 403 || hit[p] != 0 {
				t.Fatalf("%s browser shape %d: code %d, handler hits %d", p, i, code, hit[p])
			}
		}
		// curl / the wire: no Fetch Metadata, no Origin -> the actor rails judge it
		if code := get(p, nil); code != 200 || hit[p] != 1 {
			t.Fatalf("%s from curl: code %d hits %d", p, code, hit[p])
		}
		// the cockpit's own fetch()
		if code := get(p, map[string]string{"Origin": "http://localhost:8088", "Sec-Fetch-Mode": "cors", "Sec-Fetch-Site": "same-site"}); code != 200 || hit[p] != 2 {
			t.Fatalf("%s from the cockpit fetch: code %d hits %d", p, code, hit[p])
		}
	}
	// a plain READ outside the action list passes the rail even from a
	// cross-site page — cors() decides what that page may read of it
	if code := get("/social", map[string]string{"Sec-Fetch-Mode": "cors", "Sec-Fetch-Site": "cross-site", "Origin": "https://evil.example"}); code != 200 {
		t.Fatalf("non-action read refused at the rail: %d", code)
	}
	// websocket upgrades to non-action paths (the feed) are not refused here
	if code := get("/feed", map[string]string{"Sec-Fetch-Mode": "websocket", "Sec-Fetch-Site": "same-site"}); code != 200 {
		t.Fatalf("feed websocket shape refused: %d", code)
	}
}

// /tmuxsend is POST-only now: the one keyboard nothing in the cockpit or the
// wire calls with GET, so a GET — from anywhere, Fetch Metadata or not — does
// not type.
func TestTmuxSendIsPostOnly(t *testing.T) {
	c := &collector{}
	rec := httptest.NewRecorder()
	c.handleTmuxSend(rec, httptest.NewRequest(http.MethodGet, "/tmuxsend?pane=%25999999&keys=x&enter=1", nil))
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("GET /tmuxsend -> %d, want 405", rec.Code)
	}
}

// rail:off-box-read (repos-0b #11344, higgs #11341): on a tokenless hub a caller
// off loopback may read the PUBLIC set and nothing else; loopback reads, writes,
// preflights and a tokened hub are untouched. Off-box is simulated by RemoteAddr
// (httptest.NewRequest defaults to a loopback-less fixed address, so it is set
// explicitly both ways).
func TestReadRailOffBoxNoToken(t *testing.T) {
	oldAuth := hubAuthOn
	t.Cleanup(func() { hubAuthOn = oldAuth })
	hit := 0
	inner := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { hit++; w.WriteHeader(200) })
	h := readRail(inner)
	do := func(method, path, remote string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, nil)
		req.RemoteAddr = remote
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}
	const off, on = "100.64.0.9:51515", "127.0.0.1:51515"

	hubAuthOn = false
	// the hole: an off-box curl of a pane screen — refused before the handler, rail named
	if rec := do("GET", "/tmuxpane?pane=%25999999", off); rec.Code != 403 || hit != 0 || !strings.Contains(rec.Body.String(), "rail:off-box-read") {
		t.Fatalf("off-box GET /tmuxpane: code %d hit %d body %s", rec.Code, hit, rec.Body)
	}
	for _, p := range []string{"/work", "/social", "/identity", "/panes", "/db", "/manifest", "/feed", "/stream", "/tmuxsummary", "/attention"} {
		if rec := do("GET", p, off); rec.Code != 403 || hit != 0 {
			t.Fatalf("off-box GET %s: code %d hit %d", p, rec.Code, hit)
		}
	}
	if rec := do("HEAD", "/work", off); rec.Code != 403 || hit != 0 {
		t.Fatalf("off-box HEAD is a read too: code %d hit %d", rec.Code, hit)
	}
	// the public set stays readable from anywhere (peers' probes, fleet.html)
	for _, p := range []string{"/health", "/ready", "/budget", "/nodes", "/hostres", "/container", "/peers"} {
		before := hit
		if rec := do("GET", p, off); rec.Code != 200 || hit != before+1 {
			t.Fatalf("off-box GET %s (public): code %d hit %d", p, rec.Code, hit)
		}
	}
	// not reads: a preflight and a write pass here (the actor rails judge the write downstream)
	before := hit
	if rec := do("OPTIONS", "/work", off); rec.Code != 200 || hit != before+1 {
		t.Fatalf("off-box OPTIONS: code %d hit %d", rec.Code, hit)
	}
	if rec := do("POST", "/work", off); rec.Code != 200 || hit != before+2 {
		t.Fatalf("off-box POST: code %d hit %d", rec.Code, hit)
	}
	// loopback reads anything, as today (the cockpit, the wire, a mind's curl)
	before = hit
	if rec := do("GET", "/tmuxpane?pane=%25999999", on); rec.Code != 200 || hit != before+1 {
		t.Fatalf("loopback GET /tmuxpane: code %d hit %d", rec.Code, hit)
	}
	if rec := do("GET", "/work", "[::1]:4242"); rec.Code != 200 || hit != before+2 {
		t.Fatalf("IPv6 loopback GET /work: code %d hit %d", rec.Code, hit)
	}
	// an unparsable remote is a stranger shape, not loopback
	if rec := do("GET", "/work", ""); rec.Code != 403 || hit != before+2 {
		t.Fatalf("blank RemoteAddr must not pass as loopback: code %d hit %d", rec.Code, hit)
	}
	// a tokened hub: auth() already judged the caller; the read rail stands down
	hubAuthOn = true
	before = hit
	if rec := do("GET", "/tmuxpane?pane=%25999999", off); rec.Code != 200 || hit != before+1 {
		t.Fatalf("tokened hub off-box GET: code %d hit %d", rec.Code, hit)
	}
}
