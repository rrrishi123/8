package main

// origin_rail.go — RAIL: FOREIGN ORIGIN (higgs #11100, conductor #11101).
//
// GO-1 put the foreign-ACTOR rail live (R2, #10755): a caller that is not a
// mind of this hub drives nothing. But an UNDECLARED caller is foreign only
// when it is not on loopback (handlePanesSend) — the cockpit and the operator
// at the keyboard are undeclared loopback callers and must keep working. A web
// page in ANY browser on this machine also reaches the hub FROM loopback, so a
// site loaded in the seat Chromium, the Firefox seat or the operator's own
// browser could POST /panes/send and type into every idle pane; with the hub
// at "cors origins *" the browser let it (measured by no-op probe: foreign
// Origin, no actor -> no rail fired).
//
// The browser tells us who it is: the Origin header. A request whose Origin is
// not a COCKPIT origin is foreign whatever its RemoteAddr says, and whatever
// X-8-Actor it claims (CORS lets a page set that header). The rail sits
// INSIDE the witness (refusals are seen, not hidden) and refuses every
// state-changing method; reads pass (a foreign page cannot read them anyway
// once the write preflight is scoped, and read-only dashboards served from
// other origins keep working exactly as today).
//
// Cockpit origins: the -origins / EIGHT_ORIGINS allowlist when set; else the
// local cockpit (vite :8088) and the hub's own listen origins (a UI served by
// the collector itself via -web-dir). Requests with NO Origin (curl, the
// http-mcp wire, a peer's collector, the supervisor) are not browsers and are
// judged by the actor rails as before.

import (
	"encoding/json"
	"net/http"
	"strings"
)

// listenPort — ":7070" / "127.0.0.1:7071" -> "7070" / "7071"; "" when none.
func listenPort(listen string) string {
	if i := strings.LastIndex(listen, ":"); i >= 0 {
		return strings.TrimSpace(listen[i+1:])
	}
	return ""
}

// cockpitOrigins — PURE: the browser origins allowed to WRITE to this hub.
func cockpitOrigins(allow map[string]bool, listen string) map[string]bool {
	// The defaults are ALWAYS the cockpit: localhost/127.0.0.1 on :8088 (the
	// served web) and on the hub's own listen port (its UI). An allowlist
	// (-origins / EIGHT_ORIGINS) ADDS to them — it names a second cockpit, it
	// does not unseat the first. Until v0.0.5.1 a non-empty allowlist REPLACED
	// the defaults, so EIGHT_ORIGINS=http://localhost:8090 (set for a preview
	// build) blinded the real cockpit on :8088 (higgs #11528).
	out := map[string]bool{}
	port := listenPort(listen)
	for _, h := range []string{"localhost", "127.0.0.1"} {
		out["http://"+h+":8088"] = true
		if port != "" {
			out["http://"+h+":"+port] = true
		}
	}
	for o := range allow {
		out[o] = true
	}
	return out
}

// originForeign — PURE: the request carries an Origin that is not a cockpit
// origin. "" (not a browser) is never foreign here; "null" (a sandboxed frame,
// a file:// page) always is.
func originForeign(origin string, cockpit map[string]bool) bool {
	origin = strings.TrimSpace(origin)
	if origin == "" {
		return false
	}
	return !cockpit[origin]
}

// writeMethod — a method that can change state here. OPTIONS is the preflight
// (cors answers it); GET/HEAD are reads.
func writeMethod(m string) bool {
	switch m {
	case http.MethodGet, http.MethodHead, http.MethodOptions:
		return false
	}
	return true
}

// actionPaths — KEYBOARDS AND LEVERS REACHABLE BY GET (sibling-1 #11127,
// higgs #11126 (2)): handlers that act on a plain GET with query params —
// /tmuxsend types, /panes/tap evaluates JS in a pane's inspector, /work/next
// summons, /work/playlist and /dedup write or close, /daemonsignal signals,
// /adapters/fire and /nvimopen exec, /matrix and /sessions send keys. The
// cockpit calls several of these with fetch() GETs today, so they cannot
// simply become POST-only; instead the rail applies to them for EVERY method.
var actionPaths = map[string]bool{
	"/tmuxsend": true, "/panes/tap": true, "/act": true, "/work/next": true,
	"/work/playlist": true, "/daemonsignal": true, "/adapters/fire": true,
	"/nvimopen": true, "/dedup": true, "/matrix": true, "/sessions": true,
}

// publicReadPaths — the only reads a page from ANY origin may read
// cross-origin (what web/public/fleet.html polls on other hosts): liveness,
// budget, nodes, host resources, containers, peers. Every other read —
// /tmuxpane (3000 lines of any pane's scrollback), /tmuxsummary, /attention,
// /work, /social, /identity, /panes, /db, /manifest — is readable cross-origin
// by the cockpit only (higgs #11126 (1): pane screens carry tokens, Slack
// text, customer data).
var publicReadPaths = map[string]bool{
	"/health": true, "/ready": true, "/budget": true, "/nodes": true,
	"/hostres": true, "/container": true, "/peers": true,
}

// browserNonFetch — PURE: Fetch Metadata says this request was not a script's
// fetch()/XHR but an <img>, <script>, <iframe>, form or navigation — the shapes
// that carry NO Origin header, so the Origin rule cannot see them. Chromium and
// Firefox send Sec-Fetch-Mode on every request, loopback included; a client
// that sends none (curl, the wire, a peer collector) is not a browser and
// passes here — the actor rails judge it.
func browserNonFetch(mode string) bool {
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case "", "cors", "same-origin":
		return false
	}
	return true // no-cors, navigate, nested-navigate, websocket, ...
}

// crossSite — PURE: Fetch Metadata says the request came from another site.
func crossSite(site string) bool {
	return strings.EqualFold(strings.TrimSpace(site), "cross-site")
}

// originRail — middleware: a WRITE, or a GET to an ACTION path, from a browser
// that is not the cockpit is refused 403 {"error":"rail:foreign-origin"}
// before any handler runs. "Not the cockpit" is any of: a foreign Origin; a
// cross-site request; a non-fetch browser request (image/navigation shapes,
// which carry no Origin). Mounted inside witnessEvery so the refusal is a
// witnessed act like every other call. Reads outside the action list pass
// here; cors() decides what a foreign page may READ of them, and readRail
// (below) what a caller OFF THE BOX may read of them on a tokenless hub.
// offBoxRead — rail:off-box-read (repos-0b #11344, higgs #11341): the READ
// complement of the origin rail. originRail judges BROWSERS by Origin and Fetch
// Metadata and leaves reads to cors(), which a curl on the tailnet ignores; the
// actor rails (R2, offBoxKeyboard) judge WRITES. So on a hub WITHOUT a token an
// off-box non-browser GET of /tmuxpane, /tmuxsummary, /attention, /work,
// /social, /identity, /panes, /db, /manifest, /feed or /stream returned the
// content — pane screens leaving the box, their confidentiality resting on a
// token the live hub does not set (measured 19:12Z, #11341). The rule mirrors
// offBoxKeyboard: no token + not loopback + a read of a non-public path. With a
// token, auth() already refused the stranger and a caller that reached here has
// proven itself. publicReadPaths (liveness, budget, nodes, host resources,
// containers, peers) stay readable from anywhere, so peers' /health probes and
// fleet.html keep working. A hub's /via forwards the CALLER's token to the peer
// (via.go), so cross-host pane viewing survives exactly when the viewed hub is
// tokened — and is loopback-only when it is not. OPTIONS (preflight) and writes
// are not reads and pass here. PURE over the request and the token flag.
func offBoxRead(r *http.Request) bool {
	if hubAuthOn || isLoopbackAddr(r.RemoteAddr) {
		return false
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		return false
	}
	return !publicReadPaths[r.URL.Path]
}

// readRail — middleware: an off-box read of a non-public path on a tokenless
// hub is refused 403 {"error":"rail:off-box-read"} before any handler runs.
// Mounted inside originRail (so inside witnessEvery): the refusal is a
// witnessed act like every other call.
func readRail(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if offBoxRead(r) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusForbidden)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"error": "rail:off-box-read",
				"why":   "this hub runs without a token: reads other than the public set (/health /ready /budget /nodes /hostres /container /peers) are loopback-only (set -token / EIGHT_TOKEN to read them from another host)",
				"path":  r.URL.Path,
			})
			return
		}
		h.ServeHTTP(w, r)
	})
}

func originRail(cockpit map[string]bool, h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		guarded := writeMethod(r.Method) || actionPaths[r.URL.Path]
		if guarded {
			foreign := originForeign(r.Header.Get("Origin"), cockpit) ||
				crossSite(r.Header.Get("Sec-Fetch-Site")) ||
				browserNonFetch(r.Header.Get("Sec-Fetch-Mode"))
			if foreign {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusForbidden)
				_ = json.NewEncoder(w).Encode(map[string]any{
					"error": "rail:foreign-origin",
					"why":   "a browser page that is not the cockpit may not drive this hub (set -origins / EIGHT_ORIGINS to allow one; fetch() from the cockpit origin, not an image or navigation)",
					"path":  r.URL.Path,
				})
				return
			}
		}
		h.ServeHTTP(w, r)
	})
}
