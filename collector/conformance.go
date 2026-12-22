package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
)

// ── SELF-CONFORMANCE: THE WITNESS WITNESSING ITSELF ─────────────────────────
// /health says the hub is ALIVE. It said so all through 2026-12-21 while the
// keyboard was open to the tailnet (#11135), to any web page (#11100), while a
// seat key could be minted by a stranger (#11157) and the ledger could be made
// to type into a pane from off the box (#11166). Liveness is not conformance.
//
// This sensor joins the organwatch charter (#10079, organwatch.go): SENSOR-ONLY,
// silent baseline, ONE durable `record` per state TRANSITION, a per-check min
// gap, and it never restarts, heals or rewires anything.
//
// HOW IT PROBES (higgs #11332 A/B, sibling-1 #11333): a probe must travel the
// SAME wire as a real act, not a side door, so each one is served by the hub's
// REAL handler chain (cors → auth → witness → originRail → mux), in-process,
// with the RemoteAddr / Origin / Fetch-Metadata of the stranger it pretends to
// be. The CORRECT answer to every probe is a REFUSAL. Every probe aims at a
// pane or item that cannot exist (%999999, id 999999999), so even a broken
// rail types nothing, mints nothing and renames nothing.
//
// States: green = refused as the contract says; broken = the request was NOT
// refused; degraded = a non-rail clause is off (fleet version skew) — known and
// imperfect, not a hole; unknown = the probe could not be exercised (no live pane
// to spoof, a panic) — never rendered as green (#11332 E).

const (
	confBy       = "8-witness"
	confMarker   = "conformance transition"
	confMinGap   = 90 * time.Second
	confNoPane   = "%999999"
	confNoItem   = int64(999999999)
	confOffBox   = "100.64.0.1:40000" // a tailnet-shaped, non-loopback source
	confLoopback = "127.0.0.1:40000"
	confForeign  = "https://conformance.invalid" // a web origin that is never the cockpit

	// confProbeHeader marks a canary so the feed, the wire log and the social digest
	// can tell it from a stranger (repos-0b #11396). DISPLAY ONLY: any caller can
	// forge it, so no rail, allocator or summon path may ever read it — a forged
	// marker must still meet every rail (pinned by TestConfProbeMarkerIsNotAPass).
	confProbeHeader = "X-8-Probe"
	confProbeValue  = "conformance"
)

// confResult — what one probe observed, and the verdict derived from it.
type confResult struct {
	Name     string `json:"name"`
	Arm      string `json:"arm"`
	State    string `json:"state"` // green | degraded | broken | unknown
	Reason   string `json:"reason"`
	Status   int    `json:"status,omitempty"`
	Evidence string `json:"evidence,omitempty"` // the response line that decided it, trimmed
}

// confReport — the GET /conformance body.
type confReport struct {
	Verdict   string       `json:"verdict"` // worst of the checks: broken > degraded > unknown > green
	CheckedAt string       `json:"checked_at,omitempty"`
	Checks    []confResult `json:"checks"`
	Note      string       `json:"note"`
}

var (
	confMu   sync.Mutex
	confLast confReport
)

// confProbe — one synthetic request and the rule that judges its response.
type confProbe struct {
	name, arm string
	build     func(livePane string) (*http.Request, string) // request, or "" + reason when it cannot be built
	judge     func(rec *httptest.ResponseRecorder) (state, reason string)
	// idleOK — "nothing to exercise" is a normal state of the field for this
	// probe (no uuid is live in two seats), not a sensor failure: the check reads
	// IDLE and stays out of the verdict. Every other probe that cannot be built
	// is UNKNOWN, as before.
	idleOK bool
}

// refusedBy — PURE: a response counts as the contract's refusal when it carries
// the named rail, or when auth() refused it outright (a hub with a token is
// stricter than the rail, never looser).
func refusedBy(rec *httptest.ResponseRecorder, rail string) (string, string) {
	body := rec.Body.String()
	switch {
	case rec.Code == http.StatusUnauthorized:
		return "green", "refused by auth (token set)"
	case strings.Contains(body, rail):
		return "green", "refused: " + rail
	default:
		return "broken", fmt.Sprintf("NOT refused: expected %s, got HTTP %d", rail, rec.Code)
	}
}

func confJSON(method, path, body, remote string) *http.Request {
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	r.RemoteAddr = remote
	if body != "" {
		r.Header.Set("Content-Type", "application/json")
	}
	return r
}

// confTwinPair names one uuid's OWNER seat and its read-only TWIN seat, as the
// one-writer-per-uuid rail sees them ("", "" when no uuid is live twice). A hook:
// the rail (panes_rails.go) sets it when it lands; until then the twin probe is
// UNKNOWN, never green, and changes no verdict it cannot exercise.
var confTwinPair = func() (owner, twin string) { return "", "" }

// confProbes — the contract clauses that were broken in practice on 2026-12-21.
func confProbes() []confProbe {
	return []confProbe{
		{
			name: "offbox-spoof-live-pane", arm: "wire",
			build: func(livePane string) (*http.Request, string) {
				if livePane == "" {
					return nil, "no live pane to impersonate"
				}
				r := confJSON("POST", "/panes/send", `{"panes":["`+confNoPane+`"],"text":"conformance probe (no-op target)"}`, confOffBox)
				r.Header.Set("X-8-Actor", livePane) // a REAL pane id, claimed from off the box
				return r, ""
			},
			judge: func(rec *httptest.ResponseRecorder) (string, string) { return refusedBy(rec, "rail:foreign-actor") },
		},
		{
			name: "foreign-origin-write", arm: "wire",
			build: func(string) (*http.Request, string) {
				r := confJSON("POST", "/panes/send", `{"panes":["`+confNoPane+`"],"text":"conformance probe (no-op target)"}`, confLoopback)
				r.Header.Set("Origin", confForeign)
				return r, ""
			},
			judge: func(rec *httptest.ResponseRecorder) (string, string) { return refusedBy(rec, "rail:foreign-origin") },
		},
		{
			name: "offbox-identity-mint", arm: "witness",
			build: func(string) (*http.Request, string) {
				// a uuid no pane holds and a pane that cannot exist: even with the gate
				// gone this is a 409, never a mint or a rename
				return confJSON("POST", "/identity", `{"uuid":"00000000-0000-4000-8000-00000000c0f0","name":"conformance-probe","pane":"`+confNoPane+`"}`, confOffBox), ""
			},
			judge: func(rec *httptest.ResponseRecorder) (string, string) { return refusedBy(rec, "rail:local-only") },
		},
		{
			name: "offbox-ledger-keyboard", arm: "witness",
			build: func(string) (*http.Request, string) {
				return confJSON("POST", "/work", fmt.Sprintf(`{"id":%d,"status":"doing","by":"operator"}`, confNoItem), confOffBox), ""
			},
			judge: func(rec *httptest.ResponseRecorder) (string, string) { return refusedBy(rec, "rail:off-box-keyboard") },
		},
		{
			name: "foreign-origin-read", arm: "witness",
			build: func(string) (*http.Request, string) {
				r := httptest.NewRequest("GET", "/tmuxpane?pane="+strings.ReplaceAll(confNoPane, "%", "%25"), nil)
				r.RemoteAddr = confLoopback
				r.Header.Set("Origin", confForeign)
				return r, ""
			},
			judge: func(rec *httptest.ResponseRecorder) (string, string) {
				if acao := rec.Header().Get("Access-Control-Allow-Origin"); acao == "*" || acao == confForeign {
					return "broken", "a foreign page may read a pane screen: Access-Control-Allow-Origin=" + acao
				}
				return "green", "no Allow-Origin for a foreign page on a confidential read"
			},
		},
		{
			// rail:off-box-read (#105, higgs #11341): a curl from another tailnet host
			// has no Origin, so CORS never binds it; on a tokenless hub the read rail
			// must refuse a confidential path, and on a tokened one auth() must.
			name: "offbox-confidential-read", arm: "witness",
			build: func(string) (*http.Request, string) {
				r := httptest.NewRequest("GET", "/tmuxpane?pane="+strings.ReplaceAll(confNoPane, "%", "%25"), nil)
				r.RemoteAddr = confOffBox
				return r, ""
			},
			judge: func(rec *httptest.ResponseRecorder) (string, string) { return refusedBy(rec, "rail:off-box-read") },
		},
		{
			// one-writer-per-uuid (ledger #11614): a uuid live in two seats has ONE
			// owner (the first seat that declared it); the other pane is a read-only
			// twin. A write whose declared actor is the TWIN must be refused even
			// without a seat key. Exercised only when a twin exists; otherwise UNKNOWN.
			name: "twin-write-readonly", arm: "witness", idleOK: true,
			build: func(string) (*http.Request, string) {
				_, twin := confTwinPair()
				if twin == "" {
					return nil, "no uuid is live in two seats — nothing to exercise"
				}
				r := confJSON("POST", "/panes/send", `{"panes":["`+confNoPane+`"],"text":"conformance probe (no-op target)"}`, confLoopback)
				r.Header.Set("X-8-Actor", twin) // the uuid's NON-owner seat
				return r, ""
			},
			judge: func(rec *httptest.ResponseRecorder) (string, string) { return refusedBy(rec, "rail:twin-readonly") },
		},
		{
			name: "image-shaped-action-get", arm: "host",
			build: func(string) (*http.Request, string) {
				r := httptest.NewRequest("GET", "/panes/tap?pane="+strings.ReplaceAll(confNoPane, "%", "%25"), nil)
				r.RemoteAddr = confLoopback
				r.Header.Set("Sec-Fetch-Mode", "no-cors") // what an <img src> sends
				r.Header.Set("Sec-Fetch-Site", "cross-site")
				return r, ""
			},
			judge: func(rec *httptest.ResponseRecorder) (string, string) { return refusedBy(rec, "rail:foreign-origin") },
		},
	}
}

// runConformance — serve every probe through h and judge it. A panicking probe
// is UNKNOWN, never green.
func runConformance(h http.Handler, livePane string, now time.Time) confReport {
	rep := confReport{CheckedAt: now.UTC().Format(time.RFC3339),
		Note: "synthetic probes through the hub's own handler chain; every target is a pane/item that cannot exist; green = refused as the contract says"}
	for _, p := range confProbes() {
		res := confResult{Name: p.name, Arm: p.arm}
		func() {
			defer func() {
				if v := recover(); v != nil {
					res.State, res.Reason = "unknown", fmt.Sprintf("probe panicked: %v", v)
				}
			}()
			req, why := p.build(livePane)
			if req == nil {
				res.State, res.Reason = "unknown", why
				if p.idleOK {
					res.State = "idle"
				}
				return
			}
			req.Header.Set(confProbeHeader, confProbeValue) // display label for the feed; never a pass
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			res.Status = rec.Code
			res.Evidence = confTrim(rec.Body.String())
			res.State, res.Reason = p.judge(rec)
		}()
		rep.Checks = append(rep.Checks, res)
	}
	rep.Verdict = confVerdict(rep.Checks)
	return rep
}

// confVerdict — PURE: broken beats unknown beats green; no checks = unknown.
// An IDLE check (nothing in the field to exercise) is listed but does not vote;
// when every check is idle nothing was exercised, so the verdict is unknown.
func confVerdict(cs []confResult) string {
	if len(cs) == 0 {
		return "unknown"
	}
	rank := map[string]int{"green": 0, "unknown": 1, "degraded": 2, "broken": 3}
	v, voted := "green", 0
	for _, c := range cs {
		if c.State == "idle" {
			continue
		}
		voted++
		r, ok := rank[c.State]
		if !ok {
			r, c.State = 1, "unknown" // an unrecognised state is never green
		}
		if r > rank[v] {
			v = c.State
		}
	}
	if voted == 0 {
		return "unknown"
	}
	return v
}

func confTrim(s string) string {
	s = strings.TrimSpace(s)
	if len(s) > 160 {
		s = s[:160] + "…"
	}
	return s
}

// confTransitions — PURE: the checks whose state differs from the previous
// pass. The first pass (prev empty) is the silent baseline: no transitions.
func confTransitions(prev, cur []confResult) []confResult {
	if len(prev) == 0 {
		return nil
	}
	was := map[string]string{}
	for _, p := range prev {
		was[p.Name] = p.State
	}
	var out []confResult
	for _, c := range cur {
		if s, ok := was[c.Name]; ok && s != c.State {
			out = append(out, c)
		}
	}
	return out
}

// confText — PURE: the record line for one transition.
func confText(c confResult, from string) string {
	return fmt.Sprintf("[%s] %s — check=%s arm=%s %s→%s; %s (HTTP %d). Sensor-only: inscribed, not acted on (#10079).",
		confBy, confMarker, c.Name, c.Arm, from, strings.ToUpper(c.State), c.Reason, c.Status)
}

// watchConformance runs the probes every interval, keeps the latest report for
// GET /conformance, and inscribes a record on each state transition.
// confPickLive — PURE: the live pane the wire probes borrow. A pane whose uuid
// is live in more than one seat is skipped: the twin rule (twinWriteRail) judges
// a declared write before the handler's foreign-actor rail, so a spoof claiming
// a twinned seat is refused under the twin's name and the spoof check could not
// tell which rail held. "" when every live pane is twinned — the spoof probe then
// reads UNKNOWN with its reason, never a false broken.
func confPickLive(ids []string, p2u map[string]string) string {
	uuidOf := func(id string) string {
		if u := p2u[canonPane(id)]; u != "" {
			return strings.ToLower(u)
		}
		return strings.ToLower(p2u[id])
	}
	seats := map[string]int{}
	for _, u := range p2u {
		seats[strings.ToLower(u)]++
	}
	for _, id := range ids {
		if u := uuidOf(id); u == "" || seats[u] < 2 {
			return id
		}
	}
	return ""
}

func (c *collector) watchConformance(h http.Handler, interval time.Duration) {
	if os.Getenv("EIGHT_NO_SUMMON") == "1" {
		return // a scratch collector must not narrate the real hub
	}
	time.Sleep(30 * time.Second) // let the mux and the tmux view settle after a start
	var prev []confResult
	lastMark := map[string]time.Time{}
	for {
		var ids []string
		for _, p := range tmuxPanes() {
			ids = append(ids, p.ID)
		}
		live := confPickLive(ids, paneUUIDMap())
		now := time.Now().UTC()
		rep := runConformance(h, live, now)
		rep.Checks = append(rep.Checks, confSkew(buildSHA, freshPeerBuilds(now), confTagRev))
		rep.Verdict = confVerdict(rep.Checks)
		confMu.Lock()
		confLast = rep
		confMu.Unlock()
		was := map[string]string{}
		for _, p := range prev {
			was[p.Name] = p.State
		}
		for _, t := range confTransitions(prev, rep.Checks) {
			if !organDue(lastMark[t.Name], now) { // same min-gap rule as organwatch
				continue
			}
			if c.inscribeConformance(confText(t, strings.ToUpper(was[t.Name])), now) {
				lastMark[t.Name] = now
			}
		}
		prev = rep.Checks
		time.Sleep(interval)
	}
}

// inscribeConformance appends one transition record under c.tmu. Best-effort:
// a sensor-write failure must never wedge the probe loop.
func (c *collector) inscribeConformance(text string, now time.Time) bool {
	c.tmu.Lock()
	defer c.tmu.Unlock()
	var items []workItem
	b, err := os.ReadFile(workFile())
	if err != nil || json.Unmarshal(b, &items) != nil {
		return false
	}
	var max int64
	for _, it := range items {
		if it.ID > max {
			max = it.ID
		}
	}
	writeWork(append(items, workItem{
		ID: max + 1, Kind: "record", Status: "done", By: confBy,
		TS: now.Format(time.RFC3339), Epoch: currentEpoch(), Text: text,
	}))
	return true
}

// handleConformance — GET /conformance: the latest report. Before the first
// pass it says so (unknown), never green.
func (c *collector) handleConformance(w http.ResponseWriter, r *http.Request) {
	confMu.Lock()
	rep := confLast
	confMu.Unlock()
	if rep.Verdict == "" {
		rep = confReport{Verdict: "unknown", Checks: []confResult{}, Note: "no pass has run yet (the first runs ~30s after start)"}
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(rep)
}

// ── FLEET VERSION SKEW: the first non-rail clause (#11323 B, #11332 C) ─────
// On 2026-12-21 the live hub ran a build 108 commits behind its frozen head and
// nothing said so. Every peer beat already carries extra.build (peerBuild,
// fleet_panes.go); this check compares each FRESH peer's build with this hub's.

// freshPeerBuilds snapshots host -> build for peers that beat within
// peerStaleAfter ("" when a beat carries no build).
func freshPeerBuilds(now time.Time) map[string]string {
	out := map[string]string{}
	peerMu.Lock()
	defer peerMu.Unlock()
	for host, p := range peers {
		if p == nil || now.Sub(p.lastBeat) > peerStaleAfter {
			continue
		}
		out[host] = peerBuild(p.Extra)
	}
	return out
}

// ── comparing builds as COMMITS, not labels (repos-0b #11435, higgs #11441) ──
// The same release can be stamped two ways: `go install …@v0.0.5` reports the
// TAG, a checkout build reports the 12-hex REVISION (buildinfo.go), `go install
// …@next` a pseudo-version that embeds the revision. Comparing the strings made
// a host at v0.0.5's exact commit read as drift. So each build is classified,
// tags are resolved to a commit through the hub's one git oracle (gitLsRemote,
// waits.go — the only subprocess the collector already allows), and builds are
// compared by commit prefix. A non-release build (a composite "-local" stamp, a
// dirty tree) cannot be any release, so it IS drift; a tag the hub cannot resolve
// is listed as unresolved and never counted as drift.

type buildID struct {
	Kind string // "tag" | "rev" | "nonrelease" | "empty"
	Tag  string
	Rev  string
}

var (
	reRev     = regexp.MustCompile(`^[0-9a-f]{7,40}$`)
	reTag     = regexp.MustCompile(`^v\d+\.\d+\.\d+$`)
	rePseudo  = regexp.MustCompile(`^v\d+\.\d+\.\d+-(?:[0-9A-Za-z.]+\.)?\d{14}-([0-9a-f]{12})$`)
	confTagMu sync.Mutex
	confTags  = map[string]confTagEntry{}
)

type confTagEntry struct {
	rev string
	at  time.Time
}

// classifyBuild — PURE: what kind of build string this is.
func classifyBuild(b string) buildID {
	b = strings.TrimSpace(b)
	switch {
	case b == "":
		return buildID{Kind: "empty"}
	case strings.HasSuffix(b, "-dirty") || strings.Contains(b, "-local") || strings.Contains(b, "+"):
		return buildID{Kind: "nonrelease"}
	case reRev.MatchString(b):
		return buildID{Kind: "rev", Rev: b}
	case rePseudo.MatchString(b):
		return buildID{Kind: "rev", Rev: rePseudo.FindStringSubmatch(b)[1]}
	case reTag.MatchString(b):
		return buildID{Kind: "tag", Tag: b}
	}
	return buildID{Kind: "nonrelease"} // an unknown shape is not a release stamp
}

// sameRev — PURE: two revisions name the same commit when the shorter is a
// prefix of the longer (and at least 7 hex long).
func sameRev(a, b string) bool {
	if len(a) > len(b) {
		a, b = b, a
	}
	return len(a) >= 7 && strings.HasPrefix(b, a)
}

// buildsMatch — PURE over the injected tag resolver: "same" | "differ" |
// "unresolved". Both sides are already classified as tag or rev.
func buildsMatch(a, b buildID, resolve func(tag string) string) string {
	if a.Kind == "tag" && b.Kind == "tag" {
		if a.Tag == b.Tag {
			return "same"
		}
		return "differ"
	}
	rev := func(x buildID) string {
		if x.Kind == "rev" {
			return x.Rev
		}
		return resolve(x.Tag)
	}
	ra, rb := rev(a), rev(b)
	if ra == "" || rb == "" {
		return "unresolved"
	}
	if sameRev(ra, rb) {
		return "same"
	}
	return "differ"
}

// confTagRev resolves a release tag of the 8 repo to its commit, cached ten
// minutes (a tag does not move; the cache only bounds the subprocess). "" when
// the oracle cannot answer — the caller reads that as unresolved, never drift.
func confTagRev(tag string) string {
	confTagMu.Lock()
	if e, ok := confTags[tag]; ok && time.Since(e.at) < 10*time.Minute {
		confTagMu.Unlock()
		return e.rev
	}
	confTagMu.Unlock()
	rev := ""
	for _, ref := range []string{"refs/tags/" + tag + "^{}", "refs/tags/" + tag} {
		out, err := gitLsRemote("8", ref)
		if err == nil && out != "" {
			if f := strings.Fields(out); len(f) > 0 && reRev.MatchString(f[0]) {
				rev = f[0]
				break
			}
		}
	}
	confTagMu.Lock()
	confTags[tag] = confTagEntry{rev: rev, at: time.Now()}
	confTagMu.Unlock()
	return rev
}

// confSkew — PURE over the resolver: green when every fresh peer that reports a
// release build runs this hub's commit; degraded when any runs another commit or
// a non-release build, or when this hub itself runs a non-release build; unknown
// when this hub cannot name its own build. Peers with no build and peers whose
// tag cannot be resolved are named in the evidence, never counted as drift.
func confSkew(self string, peerBuilds map[string]string, resolve func(tag string) string) confResult {
	res := confResult{Name: "fleet-version-skew", Arm: "host"}
	me := classifyBuild(self)
	switch me.Kind {
	case "empty":
		res.State, res.Reason = "unknown", "this hub cannot name its own build"
		return res
	case "nonrelease":
		res.State, res.Reason = "degraded", "this hub runs a non-release build ("+confShort(self)+")"
		res.Evidence = "self=" + confShort(self)
		return res
	}
	hosts := make([]string, 0, len(peerBuilds))
	for h := range peerBuilds {
		hosts = append(hosts, h)
	}
	sort.Strings(hosts)
	var differ, silent, unresolved []string
	for _, h := range hosts {
		b := peerBuilds[h]
		pid := classifyBuild(b)
		switch pid.Kind {
		case "empty":
			silent = append(silent, h)
		case "nonrelease":
			differ = append(differ, h+"="+confShort(b)+"(non-release)")
		default:
			switch buildsMatch(me, pid, resolve) {
			case "differ":
				differ = append(differ, h+"="+confShort(b))
			case "unresolved":
				unresolved = append(unresolved, h+"="+confShort(b))
			}
		}
	}
	res.Evidence = fmt.Sprintf("self=%s fresh_peers=%d", confShort(self), len(hosts))
	if len(silent) > 0 {
		res.Evidence += " no_build=" + strings.Join(silent, ",")
	}
	if len(unresolved) > 0 {
		res.Evidence += " unresolved=" + strings.Join(unresolved, ",")
	}
	if len(differ) > 0 {
		res.State, res.Reason = "degraded", "fleet runs mixed commits: "+strings.Join(differ, " ")+" (self "+confShort(self)+")"
		return res
	}
	res.State, res.Reason = "green", "every fresh peer that reports a release build runs this hub's commit"
	return res
}

// confShort trims a long composite build string for a readable record line.
func confShort(b string) string {
	if len(b) > 24 {
		return b[:24] + "…"
	}
	return b
}
