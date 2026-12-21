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
	out := map[string]bool{}
	for o := range allow {
		out[o] = true
	}
	if len(out) > 0 {
		return out
	}
	port := listenPort(listen)
	for _, h := range []string{"localhost", "127.0.0.1"} {
		out["http://"+h+":8088"] = true
		if port != "" {
			out["http://"+h+":"+port] = true
		}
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

// originRail — middleware: a write from a foreign browser origin is refused
// 403 {"error":"rail:foreign-origin"} before any handler runs. Mounted inside
// witnessEvery so the refusal is a witnessed act like every other call.
func originRail(cockpit map[string]bool, h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if writeMethod(r.Method) && originForeign(r.Header.Get("Origin"), cockpit) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusForbidden)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"error": "rail:foreign-origin",
				"why":   "a browser page from an origin that is not the cockpit may not drive this hub (set -origins / EIGHT_ORIGINS to allow one)",
				"path":  r.URL.Path,
			})
			return
		}
		h.ServeHTTP(w, r)
	})
}
