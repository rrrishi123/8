package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// ── BUDGET (2026-09-16) — the unified rate limit, read instead of guessed ─────
// Every API response carries anthropic-ratelimit-unified-* headers: the 5h and
// 7d utilization (0..1), allowed|rejected, and the epoch at which each window
// resets. They are ORG-wide, so one tapped pane is a sensor for the whole fleet.
// The four-system was inferring "capped" from a modal on screen; this reads the
// number, exposes it (GET /budget) and gates the playlist on it: dispatch pauses
// when a window is rejected or above EIGHT_BUDGET_CAP (default 0.95) and comes
// back by itself after the reset. Source: ~/.8/stream/<pid>.req.jsonl written
// by the request tap (GET /panes/tap?pane=%N installs it via the inspector).

type budgetWindow struct {
	Utilization float64 `json:"utilization"`
	Status      string  `json:"status"`
	ResetAt     string  `json:"reset_at"`
	ResetInS    int64   `json:"reset_in_s"`
}

type budget struct {
	ObservedAt string                  `json:"observed_at"`
	Source     string                  `json:"source"` // req log file
	Claim      string                  `json:"representative_claim,omitempty"`
	Overage    string                  `json:"overage_status,omitempty"`
	Windows    map[string]budgetWindow `json:"windows"` // 5h, 7d, 7d_oi
	Gated      bool                    `json:"gated"`
	Reason     string                  `json:"reason,omitempty"`
	Cap        float64                 `json:"cap"`
	// the FLIP SWITCH (2026-09-16): heavy experiments/research run while the 5h
	// window is below ResearchCeil (default 0.50); above it the fleet conserves.
	// Distinct from Cap (0.95) which HARD-stops all dispatch. Phase flows to the
	// minds as a work.phase wire frame on every flip.
	Phase        string  `json:"phase"`       // "research" (go) | "conserve" (hold heavy work)
	ResearchOK   bool    `json:"research_ok"` // 5h below the ceiling
	ResearchCeil float64 `json:"research_ceil"`
	WorkClass    string  `json:"work_class,omitempty"` // T17: whose ceiling this is (foursystem|private|…)
	FiveH        float64 `json:"five_h_util"`          // 0 on a weekly-only plan — read research_window/research_util instead
	// HONESTY (2026-12-04, #10389): a reading is only as live as its window.
	// Expired — the primary (5h) window's reset_at is already past: utilization is
	// UNKNOWN, reported as 0 with status "expired", never as the last number.
	// Blind — newer tapped traffic exists but carries no unified headers (the
	// sessions/worker transport): the sensor cannot see; say so instead of serving
	// a stale window as current. Neither state gates or conserves.
	Expired      bool   `json:"expired"`
	Blind        bool   `json:"blind"`
	BlindSince   string `json:"blind_since,omitempty"`   // last unified observation
	NewestRecord string `json:"newest_record,omitempty"` // newest tapped record of any kind
	Plan         string `json:"plan,omitempty"`          // organizationRateLimitTier from the local claude config (non-secret)
	Note         string `json:"note,omitempty"`
	// which window decided the phase (5h | 7d | none), its utilization and the line
	// it was held to. research_ceil above IS that line, whichever rule ran.
	ResearchWindow string  `json:"research_window"`
	ResearchUtil   float64 `json:"research_util"`
	ResearchLine   float64 `json:"research_line"`
}

var (
	budgetMu      sync.Mutex
	budgetLast    *budget
	budgetLastAt  time.Time
	budgetGateLog time.Time
)

// workClass — this collector's work class (T17): the ceiling is set by WHAT the
// account is used for, not one global constant. "foursystem" (hardening the wire)
// carries a high ceiling; a "private" class (work on a separate account) is
// held low so it resumes WITHIN the four-system without starving that account.
// Declared per host via EIGHT_WORK_CLASS (default foursystem).
func workClass() string {
	if c := strings.ToLower(strings.TrimSpace(os.Getenv("EIGHT_WORK_CLASS"))); c != "" {
		return c
	}
	return "foursystem"
}

// researchCeil — the 5h utilization below which the fleet still does discretionary
// (research) work; above it, conserve. Per work class (T17): EIGHT_CEIL_<CLASS>
// wins (e.g. EIGHT_CEIL_FOURSYSTEM=0.9, EIGHT_CEIL_PRIVATE=0.45), then the global
// EIGHT_RESEARCH_CEIL (back-compat + the operator's explicit push ceiling), then a
// class default: the "private" class conserves the account at 0.45, everything else
// 0.5. A host running a differently-named background class sets EIGHT_CEIL_<CLASS>.
func researchCeil() float64 {
	class := workClass()
	if v := os.Getenv("EIGHT_CEIL_" + strings.ToUpper(class)); v != "" {
		if f, err := strconv.ParseFloat(v, 64); err == nil && f > 0 && f <= 1 {
			return f
		}
	}
	if v := os.Getenv("EIGHT_RESEARCH_CEIL"); v != "" {
		if f, err := strconv.ParseFloat(v, 64); err == nil && f > 0 && f <= 1 {
			return f
		}
	}
	switch class {
	case "private":
		return 0.45 // a separate/background account: keep it under half, never starve it
	default:
		return 0.50
	}
}

var lastPhase string

func budgetCap() float64 {
	if v := os.Getenv("EIGHT_BUDGET_CAP"); v != "" {
		if f, err := strconv.ParseFloat(v, 64); err == nil && f > 0 && f <= 1 {
			return f
		}
	}
	return 0.95
}

// parseBudgetHeaders — PURE: the unified headers -> windows.
func parseBudgetHeaders(h map[string]string, now time.Time) (map[string]budgetWindow, string, string) {
	w := map[string]budgetWindow{}
	for k, v := range h {
		k = strings.ToLower(k)
		const p = "anthropic-ratelimit-unified-"
		if !strings.HasPrefix(k, p) {
			continue
		}
		rest := strings.TrimPrefix(k, p)
		i := strings.LastIndex(rest, "-")
		if i < 0 {
			continue
		}
		win, field := rest[:i], rest[i+1:]
		switch win { // not windows: overage/fallback/representative carry policy, not budget
		case "5h", "7d", "7d_oi":
		default:
			continue
		}
		bw := w[win]
		switch field {
		case "utilization":
			bw.Utilization, _ = strconv.ParseFloat(v, 64)
		case "status":
			bw.Status = v
		case "reset":
			if secs, err := strconv.ParseInt(v, 10, 64); err == nil {
				t := time.Unix(secs, 0)
				bw.ResetAt = t.UTC().Format(time.RFC3339)
				bw.ResetInS = int64(t.Sub(now).Seconds())
			}
		default:
			continue
		}
		w[win] = bw
	}
	for k := range w { // only real windows carry a status
		if w[k].Status == "" && w[k].ResetAt == "" {
			delete(w, k)
		}
	}
	return w, h["anthropic-ratelimit-unified-representative-claim"], h["anthropic-ratelimit-unified-overage-status"]
}

// budgetNow — newest tapped response with unified headers across all req logs
// (cached 10s). nil when no pane is tapped yet.
func (c *collector) budgetNow() *budget {
	budgetMu.Lock()
	defer budgetMu.Unlock()
	if budgetLast != nil && time.Since(budgetLastAt) < 10*time.Second {
		return budgetLast
	}
	files, _ := filepath.Glob(eightPath("stream/*.req.jsonl"))
	var best *budget
	var bestTS string
	var newestAny string // newest tapped record regardless of headers (blind detection)
	for _, f := range files {
		fh, err := os.Open(f)
		if err != nil {
			continue
		}
		st, _ := fh.Stat()
		off := st.Size() - 8*1024*1024 // a record carries the whole request body (200KB+): window must hold several
		if off < 0 {
			off = 0
		}
		b := make([]byte, st.Size()-off)
		if _, err := fh.ReadAt(b, off); err != nil && err != io.EOF {
			fh.Close()
			continue
		}
		fh.Close()
		lines := bytes.Split(b, []byte("\n"))
		for i := len(lines) - 1; i >= 0; i-- { // newest record of ANY kind in this file
			var anyRec struct {
				TS string `json:"ts"`
			}
			if json.Unmarshal(lines[i], &anyRec) == nil && anyRec.TS != "" {
				if anyRec.TS > newestAny {
					newestAny = anyRec.TS
				}
				break
			}
		}
		for i := len(lines) - 1; i >= 0; i-- {
			var rec struct {
				TS  string            `json:"ts"`
				Res map[string]string `json:"res_headers"`
			}
			if json.Unmarshal(lines[i], &rec) != nil || rec.Res == nil || !hasUnified(rec.Res) {
				continue
			}
			if rec.TS <= bestTS {
				break
			}
			now := time.Now()
			w, claim, ov := parseBudgetHeaders(rec.Res, now)
			best = &budget{ObservedAt: rec.TS, Source: filepath.Base(f), Claim: claim, Overage: ov, Windows: w, Cap: budgetCap()}
			bestTS = rec.TS
			break
		}
	}
	if best != nil {
		budgetVerdict(best, newestAny, time.Now()) // expire dead windows, flag blindness — BEFORE gating
		best.Plan = planTier()
		for name, w := range best.Windows {
			if w.Status == "rejected" || (w.Utilization >= best.Cap && w.ResetInS > 0) {
				best.Gated = true
				best.Reason = fmt.Sprintf("%s window %s at %.0f%% (resets in %ds)", name, w.Status, w.Utilization*100, w.ResetInS)
			}
		}
		best.WorkClass = workClass()
		best.FiveH = best.Windows["5h"].Utilization
		applyResearchVerdict(best, researchCeil(), researchPace(best.Windows, researchCeil(), researchSlack7d(), time.Now()))
		if best.Phase != lastPhase && lastPhase != "" { // the flip flows to the minds
			c.publish(fmt.Sprintf(`{"session":"work","origin":"COLLECTOR","frame":{"method":"work.phase","params":{"phase":%q,"five_h_util":%.3f,"ceil":%.3f,"window":%q,"util":%.3f}}}`, best.Phase, best.FiveH, best.ResearchCeil, best.ResearchWindow, best.ResearchUtil))
		}
		lastPhase = best.Phase
	}
	budgetLast, budgetLastAt = best, time.Now()
	return best
}

// budgetAllows — the playlist gate: true when no sensor yet (never block on
// absence of evidence) or when every window is under the cap. Logs the gate
// state change at most every 10min.
func (c *collector) budgetAllows() bool {
	b := c.budgetNow()
	if b == nil || !b.Gated {
		return true
	}
	if time.Since(budgetGateLog) > 10*time.Minute {
		budgetGateLog = time.Now()
		c.publish(fmt.Sprintf(`{"session":"work","origin":"COLLECTOR","frame":{"method":"work.budget_gated","params":{"reason":%q,"observed_at":%q}}}`, b.Reason, b.ObservedAt))
	}
	return false
}

func (c *collector) handleBudget(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	b := c.budgetNow()
	names := make([]string, 0)
	if b != nil {
		for k := range b.Windows {
			names = append(names, k)
		}
	}
	sort.Strings(names)
	age := budgetAgeSeconds(b)
	tapped := 0
	tappedPids.Range(func(_, _ any) bool { tapped++; return true })
	var codexProv any
	cx, codexAge := codexReading()
	if cx != nil {
		codexProv = cx
	}
	// providers: the two MEASURED ones, then every peer's SELF-REPORTED limits under
	// its host name (limits.go) — display-only, never a gating input, never
	// overwriting a measured provider that shares the name.
	now := time.Now()
	providers := map[string]any{"claude": b, "codex": codexProv}
	limitsProviders(limitsHosts(now), now, providers)
	_ = json.NewEncoder(w).Encode(map[string]any{"budget": b, "windows": names, "playlist_allowed": b == nil || !b.Gated,
		"observed_age_s": age, "sensors_armed": tapped,
		"providers":            providers,
		"codex_observed_age_s": codexAge,
		"freshness":            "Claude: tapped responses. Codex: local rollout sensor every 60s, no model call. Peers' limits (providers.<host>): self-reported on their beat, display-only, status fresh|stale|expired|never. Observed timestamps remain last-known while idle; manual poke forces a provider request."})
}

// ensureStreamDir — the tap log directory, 0700. MkdirAll alone never tightens
// a directory that already exists, so a legacy 0755 ~/.8/stream (the state
// #10250 found on this host) stays world-readable forever without the Chmod.
func ensureStreamDir() string {
	dir := eightPath("stream")
	_ = os.MkdirAll(dir, 0o700)
	_ = os.Chmod(dir, 0o700)
	return dir
}

// tapJS — installed inside an inspected pane: logs every API request (headers
// redacted, body scrubbed of provider-key shapes) and its response headers to
// ~/.8/stream/<pid>.req.jsonl, and tees SSE bodies to <pid>.sse. Idempotent.
// The body scrub exists because headers were redacted but bodies were not
// (#10250): once a secret enters a pane's conversation, every later request
// BODY carries it, and the tap wrote each copy to disk. A witness that logs
// bodies must be blind to key shapes — what must be witnessed must never be
// secret. The pattern must stay in sync with TestTapScrubPattern.
// tapVersion stamps each installed wrapper so /panes/tap can tell an old
// (pre-#65, verbatim-body) wrapper from the current one.
const tapVersion = "2"

// tapUnwrapJS — run before a forced re-tap: restore the fetch the current
// wrapper saved on __tapOrig and drop __tap so tapJS installs fresh. A wrapper
// installed before __tapOrig existed cannot be removed from outside its closure
// (its original fetch is unreachable), so the unwrap REFUSES rather than stack
// a second wrapper on top of a verbatim-logging one; that pane needs a restart.
const tapUnwrapJS = `(() => {
  if (!globalThis.__tap) return 'none';
  if (!globalThis.__tapOrig) return 'refused: wrapper v' + (globalThis.__tap.v || '1') + ' has no original-fetch handle; restart the pane to drop it';
  globalThis.fetch = globalThis.__tapOrig; globalThis.__tapOrig = undefined;
  const v = globalThis.__tap.v || '1'; globalThis.__tap = undefined; return 'unwrapped v' + v;
})()`

// tapScrubJS — the redaction core of tapJS, a separate const so a test can
// execute it under node (tapJS itself needs Bun.file). Two layers, both biased
// toward redaction:
//
//	shape: any provider-key-shaped token (the pattern TestTapJSCarriesScrub
//	       pins) anywhere in a body -> '<redacted secret>' (#65);
//	echo:  every header VALUE redact() hid (key/auth/token/cookie, 16+ chars,
//	       'Bearer ' stripped) is also removed wherever it appears in a body,
//	       so a bearer token or cookie that is not Anthropic-shaped cannot
//	       leak through the body either.
//
// scrub() is also applied to SSE response chunks before the tee writes them: a
// model that echoes a secret from its context would otherwise land it in
// <pid>.sse. Residual, stated: a secret split across two SSE chunks survives.
const tapScrubJS = `
  const SECRET_MIN = 16, secrets = new Set();
  const redact = (h) => { const o = {}; for (const [k, v] of h) { if (/key|auth|token|cookie/i.test(k)) { const sv = String(v).replace(/^Bearer\s+/i, ''); if (sv.length >= SECRET_MIN) secrets.add(sv); o[k] = '<redacted ' + String(v).length + ' chars>'; } else o[k] = v; } return o; };
  const scrub = (s) => { if (typeof s !== 'string') return s; let out = s.replace(/sk-ant-[a-z0-9]{2,10}-[A-Za-z0-9_-]{40,}/g, '<redacted secret>'); for (const sec of secrets) out = out.split(sec).join('<redacted secret ' + sec.length + ' chars>'); return out; };
`

const tapJS = `(() => {
  if (globalThis.__tap) return 'already:' + globalThis.__tap.req + ' v' + (globalThis.__tap.v || '1');
  const home = process.env.HOME, pid = process.pid;
  const sdir = '__EIGHT_STREAM__'; const T = { req: sdir + '/' + pid + '.req.jsonl', sse: sdir + '/' + pid + '.sse', n: 0, err: '', v: '` + tapVersion + `' };
  const wr = Bun.file(T.req).writer(), ws = Bun.file(T.sse).writer(), dec = new TextDecoder();
` + tapScrubJS + `
  const orig = globalThis.fetch; globalThis.__tapOrig = orig; // handle for a forced re-tap to restore
  globalThis.fetch = async function (input, init) {
    const url = typeof input === 'string' ? input : (input && input.url) || String(input);
    const api = /anthropic\.com|\/v1\/messages/.test(url);
    let rec = null;
    if (api) { T.n++; rec = { seq: T.n, ts: new Date().toISOString(), url, method: (init && init.method) || 'GET' };
      try { rec.headers = redact(new Headers((init && init.headers) || {})); } catch (e) { rec.headers_err = String(e); }
      try { const b = init && init.body; rec.body = typeof b === 'string' ? scrub(b) : b ? '<' + (b.constructor && b.constructor.name) + '>' : ''; } catch (e) { rec.body_err = String(e); } }
    const t0 = Date.now();
    const res = await orig.call(this, input, init);
    if (!rec) return res;
    rec.status = res.status; rec.res_headers = redact(res.headers); rec.ttfb_ms = Date.now() - t0;
    wr.write(JSON.stringify(rec) + '\n'); wr.flush();
    try { const ct = res.headers.get('content-type') || '';
      if (ct.includes('text/event-stream') && res.body) { const [a, b] = res.body.tee();
        ws.write('\n### ' + rec.seq + ' ' + rec.ts + ' ' + url + '\n'); ws.flush();
        (async () => { const r = b.getReader(); while (true) { const { done, value } = await r.read(); if (done) break; ws.write(scrub(dec.decode(value, { stream: true }))); ws.flush(); } ws.write('\n### end ' + rec.seq + '\n'); ws.flush(); })();
        return new Response(a, { status: res.status, statusText: res.statusText, headers: res.headers }); } } catch (e) { T.err = String(e); }
    return res;
  };
  globalThis.__tap = T; return 'installed:' + T.req;
})()`

// handlePaneTap — GET /panes/tap?pane=%N: make an inspected pane a sensor.
func (c *collector) handlePaneTap(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	pane := r.URL.Query().Get("pane")
	if paneKind(pane) == "codex" {
		if err := refreshCodexBudget(); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		cx, age := codexReading()
		_ = json.NewEncoder(w).Encode(map[string]any{"pane": pane, "provider": "codex", "sensor": "collector-native rollout", "budget": cx, "observed_age_s": age})
		return
	}
	wsurl := procOf(pane).Inspector
	if wsurl == "" {
		http.Error(w, `{"error":"no inspector for that pane — launch it with BUN_INSPECT=ws://127.0.0.1:<port>/dbg"}`, 404)
		return
	}
	ensureStreamDir()
	var unwrapped any
	if r.URL.Query().Get("force") == "1" {
		// replace the installed wrapper instead of returning 'already:' — only when it
		// left a handle to the original fetch (tapVersion >= 2); see tapUnwrapJS.
		u, uerr := wsEval(wsurl, tapUnwrapJS)
		if uerr != nil {
			_ = json.NewEncoder(w).Encode(map[string]any{"pane": pane, "error": uerr.Error()})
			return
		}
		unwrapped = u
		if strings.Contains(fmt.Sprint(u), "refused") {
			_ = json.NewEncoder(w).Encode(map[string]any{"pane": pane, "inspector": wsurl, "unwrap": u, "installed": false})
			return
		}
	}
	res, err := wsEval(wsurl, strings.ReplaceAll(tapJS, "__EIGHT_STREAM__", eightPath("stream")))
	if err != nil {
		_ = json.NewEncoder(w).Encode(map[string]any{"pane": pane, "error": err.Error()})
		return
	}
	c.publish(fmt.Sprintf(`{"session":"panes","origin":"COLLECTOR","frame":{"method":"pane.tap","params":{"pane":%q,"inspector":%q}}}`, pane, wsurl))
	_ = json.NewEncoder(w).Encode(map[string]any{"pane": pane, "inspector": wsurl, "result": res, "unwrap": unwrapped})
}

// hasUnified — any anthropic-ratelimit-unified-*-reset header (the bare
// "-reset" is not always sent; the per-window ones are).
func hasUnified(h map[string]string) bool {
	for k := range h {
		if strings.HasPrefix(strings.ToLower(k), "anthropic-ratelimit-unified-") && strings.HasSuffix(k, "-reset") {
			return true
		}
	}
	return false
}

// ── AUTO-TAP (2026-09-16) — every inspected pane is a sensor, no manual step ──
// The tap is in-process JS: it dies when the claude process restarts (rebirth,
// relaunch) and a new pane is born untapped. This installs the tap on every
// inspected pane whose pid we have not tapped yet, each probe tick. tapJS is
// idempotent (returns early if __tap exists), so a collector restart re-arms
// harmlessly. Result: budget flows whenever ANY pane makes a /v1/messages call.
var tappedPids sync.Map // pid -> true

func (c *collector) autoTap() {
	procMu.Lock()
	type pw struct {
		pid int
		ws  string
	}
	var todo []pw
	for _, pf := range procByPane {
		if pf.Inspector != "" && pf.Pid > 0 {
			if _, done := tappedPids.Load(pf.Pid); !done {
				todo = append(todo, pw{pf.Pid, pf.Inspector})
			}
		}
	}
	procMu.Unlock()
	for _, t := range todo {
		if _, err := wsEval(t.ws, strings.ReplaceAll(tapJS, "__EIGHT_STREAM__", eightPath("stream"))); err == nil {
			tappedPids.Store(t.pid, true)
		}
	}
}

// budgetAgeSeconds — how stale the newest budget observation is (−1 if none).
func budgetAgeSeconds(b *budget) int64 {
	if b == nil {
		return -1
	}
	t, err := time.Parse(time.RFC3339, strings.Replace(b.ObservedAt, ".000Z", "Z", 1))
	if err != nil {
		if t, err = time.Parse("2006-01-02T15:04:05.000Z", b.ObservedAt); err != nil {
			return -1
		}
	}
	return int64(time.Since(t).Seconds())
}

// ── RENEW (2026-09-19) — POST /budget/poke?provider=claude|codex|both ────────
// The old poke ran `claude -p` UNTAPPED (BUN_INSPECT stripped), so its response
// headers were never logged and the reading never moved. Now every refresh is an
// OBSERVED response, per provider:
//   claude — implementation (a), self-contained: spawn `claude -p hi` with a
//            FRESH loopback inspector (BUN_INSPECT=ws://127.0.0.1:<free>/dbg?wait=1).
//            `?wait=1` makes the Bun runtime hold the main script until a frontend
//            has sent Inspector.initialized and disconnected (wsEvalInit), so
//            tapJS is installed BEFORE any JS runs — no race with the first
//            /v1/messages call. The response's unified headers land in
//            ~/.8/stream/<pid>.req.jsonl and we poll that file for the record.
//   codex  — ~/.8/codex-budget.sh --poke (a trivial `codex exec`, then the newest
//            rollout rate_limits), its JSON written to ~/.8/codex-budget.json.
// A provider that could not be refreshed is reported refreshed:false + reason
// with its last-known reading and age — never a silent stale.

const (
	pokeTapWindow  = 3 * time.Second  // how long to retry the inspector connect
	pokeObserveFor = 15 * time.Second // how long to wait for the fresh record
	pokeKillAfter  = 45 * time.Second // the spawned claude is killed past this
	pokeCodexAfter = 30 * time.Second
)

// freeLoopbackPort — a port the kernel says is unused right now.
func freeLoopbackPort() (int, error) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port, nil
}

// budgetWorkingDir works for a checkout, a standalone install, and either host.
// Explicit overrides fail loudly instead of silently running in another repo.
func budgetWorkingDir() (string, error) {
	for _, key := range []string{"EIGHT_BUDGET_DIR", "EIGHT_REPO"} {
		if dir := os.Getenv(key); dir != "" {
			st, err := os.Stat(dir)
			if err != nil {
				return "", fmt.Errorf("%s: %w", key, err)
			}
			if !st.IsDir() {
				return "", fmt.Errorf("%s is not a directory", key)
			}
			return filepath.Abs(dir)
		}
	}
	root := repoRoot()
	if st, err := os.Stat(filepath.Join(root, "8", "collector")); err == nil && st.IsDir() {
		return root, nil
	}
	return os.UserHomeDir()
}

// launchTapped — spawn claude with its own held inspector and inject tapJS over
// it; returns once the tap is installed (the script then starts) or kills the
// held process when the inject failed, so nothing ever runs untapped.
func launchTapped(ctx context.Context, args ...string) (*exec.Cmd, string, error) {
	port, err := freeLoopbackPort()
	if err != nil {
		return nil, "", err
	}
	wsurl := fmt.Sprintf("ws://127.0.0.1:%d/dbg", port)
	cmd := exec.CommandContext(ctx, "claude", args...)
	cmd.Dir, err = budgetWorkingDir()
	if err != nil {
		return nil, wsurl, err
	}
	cmd.Env = append(envWithout(os.Environ(), "BUN_INSPECT"), "BUN_INSPECT="+wsurl+"?wait=1")
	cmd.Stdin = devNull()
	ensureStreamDir()
	if err := cmd.Start(); err != nil {
		return nil, wsurl, err
	}
	deadline := time.Now().Add(pokeTapWindow)
	for {
		if _, err = wsEvalInit(wsurl, strings.ReplaceAll(tapJS, "__EIGHT_STREAM__", eightPath("stream")), true); err == nil { // tap, then release the held script
			return cmd, wsurl, nil
		}
		if ctx.Err() != nil || time.Now().After(deadline) {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	_ = cmd.Process.Kill()
	go cmd.Wait()
	return nil, wsurl, fmt.Errorf("tap inject failed on %s: %v", wsurl, err)
}

// freshUnifiedRecord — true when ~/.8/stream/<pid>.req.jsonl holds a response
// with unified headers (the tap writes the record the moment headers arrive).
func freshUnifiedRecord(pid int) bool {
	b, err := os.ReadFile(eightPath("stream") + "/" + strconv.Itoa(pid) + ".req.jsonl")
	if err != nil {
		return false
	}
	for _, ln := range bytes.Split(b, []byte("\n")) {
		var rec struct {
			Res map[string]string `json:"res_headers"`
		}
		if json.Unmarshal(ln, &rec) == nil && hasUnified(rec.Res) {
			return true
		}
	}
	return false
}

// pokeClaude — one tapped `claude -p hi`; true when a fresh observed response
// was logged within pokeObserveFor. The process finishes (or is killed at
// pokeKillAfter) in the background — the reading is on disk before it exits.
func (c *collector) pokeClaude() (bool, string) {
	ctx, cancel := context.WithTimeout(context.Background(), pokeKillAfter)
	cmd, wsurl, err := launchTapped(ctx, "-p", "hi", "--dangerously-skip-permissions")
	if err != nil {
		cancel()
		return false, err.Error()
	}
	pid := cmd.Process.Pid
	tappedPids.Store(pid, true)
	done := make(chan error, 1)
	go func() { done <- cmd.Wait(); cancel() }()
	deadline := time.Now().Add(pokeObserveFor)
	for {
		if freshUnifiedRecord(pid) {
			c.publish(fmt.Sprintf(`{"session":"work","origin":"COLLECTOR","frame":{"method":"budget.poke","params":{"provider":"claude","pid":%d,"inspector":%q}}}`, pid, wsurl))
			return true, ""
		}
		select {
		case err := <-done:
			if freshUnifiedRecord(pid) {
				return true, ""
			}
			return false, fmt.Sprintf("claude -p exited (%v) without an observed /v1/messages response — pid %d", err, pid)
		case <-time.After(300 * time.Millisecond):
		}
		if time.Now().After(deadline) {
			return false, fmt.Sprintf("no observed response within %s (pid %d still running; killed at %s)", pokeObserveFor, pid, pokeKillAfter)
		}
	}
}

// codexReading — ~/.8/codex-budget.json as written by codex-budget.sh (nil
// when absent or without windows) and its observed age in seconds (nil when unknown).
func codexReading() (map[string]any, any) {
	b, err := os.ReadFile(eightPath("codex-budget.json"))
	if err != nil {
		return nil, nil
	}
	var cx map[string]any
	if json.Unmarshal(b, &cx) != nil || cx == nil {
		return nil, nil
	}
	windows, ok := cx["windows"].(map[string]any)
	if !ok || len(windows) == 0 {
		return nil, nil
	}
	gated := false
	for _, raw := range windows {
		if win, ok := raw.(map[string]any); ok {
			reset, _ := win["reset_at"].(float64)
			remaining := max(int64(0), int64(reset)-time.Now().Unix())
			win["reset_in_s"] = remaining
			util, _ := win["utilization"].(float64)
			gated = gated || (util >= budgetCap() && (remaining > 0 || reset == 0))
		}
	}
	// the same live-window rule as the claude side (budget_pace.go): codex
	// rollouts may carry only a weekly window too.
	rw := map[string]budgetWindow{}
	for k, raw := range windows {
		if win, ok := raw.(map[string]any); ok {
			u, _ := win["utilization"].(float64)
			r, _ := win["reset_in_s"].(int64)
			rw[k] = budgetWindow{Utilization: u, ResetInS: r}
		}
	}
	rv := researchPace(rw, researchCeil(), researchSlack7d(), time.Now())
	util := rv.Util
	// PANE is ground truth for a block: codex-budget.sh reads the codex TUI and sets
	// pane_blocked when it shows "hit your usage limit". Honor it — the rollout's
	// rate_limits lags or misses the block, so windows-derived gated/util would report
	// "fine" while codex is actually capped (the divergence the operator caught, where
	// /budget said not-gated next to a pane_blocked:true it was already carrying).
	if pb, _ := cx["pane_blocked"].(bool); pb {
		gated = true
		if util < 0.99 {
			util = 0.99
		}
	}
	cx["gated"], cx["cap"], cx["five_h_util"] = gated, budgetCap(), util
	researchOK := !gated && rv.OK && util < 0.99 // a pane block forces conserve
	ceil := rv.Line
	if rv.Window == "none" {
		ceil = researchCeil()
	}
	cx["research_ceil"], cx["research_ok"] = ceil, researchOK
	cx["research_window"], cx["research_line"] = rv.Window, rv.Line
	cx["phase"] = "research"
	if !researchOK {
		cx["phase"] = "conserve"
	}
	cx["observed_age_s"] = codexAge(cx)
	return cx, codexAge(cx)
}

func codexAge(cx map[string]any) any {
	if cx == nil {
		return nil
	}
	if oa, ok := cx["observed_at"].(string); ok {
		if t, e := time.Parse(time.RFC3339, oa); e == nil {
			return int(time.Since(t).Seconds())
		}
	}
	return nil
}

// pokeCodex — codex-budget.sh --poke, its output persisted to codex-budget.json;
// refreshed only when the newest rollout rate_limits moved past the prior reading.
func (c *collector) pokeCodex() (bool, string) {
	before, _ := codexReading()
	beforeTS, _ := before["observed_at"].(string)
	script := eightPath("codex-budget.sh")
	if _, err := os.Stat(script); err != nil {
		return false, "codex-budget.sh not found: " + err.Error()
	}
	ctx, cancel := context.WithTimeout(context.Background(), pokeCodexAfter)
	defer cancel()
	cmd := exec.CommandContext(ctx, "bash", script, "--poke")
	cmd.Stdin = devNull()
	out, err := cmd.Output()
	if err != nil && len(bytes.TrimSpace(out)) == 0 {
		return false, "codex-budget.sh --poke failed: " + err.Error()
	}
	var cx map[string]any
	if json.Unmarshal(out, &cx) != nil {
		return false, "codex-budget.sh output is not JSON: " + firstN(string(out), 120)
	}
	if cx["windows"] == nil {
		note, _ := cx["note"].(string)
		return false, "no codex rate_limits after poke: " + note
	}
	if err := persistCodexBudget(cx); err != nil {
		return false, "persist codex budget: " + err.Error()
	}
	afterTS, _ := cx["observed_at"].(string)
	if afterTS <= beforeTS {
		return false, fmt.Sprintf("newest codex rollout rate_limits unchanged (observed_at %s) — codex exec may have failed", afterTS)
	}
	c.publish(fmt.Sprintf(`{"session":"work","origin":"COLLECTOR","frame":{"method":"budget.poke","params":{"provider":"codex","observed_at":%q}}}`, afterTS))
	return true, ""
}

// handleBudgetPoke — POST /budget/poke?provider=claude|codex|both (default both).
// Each provider refreshes concurrently under its own timeout; the response
// carries both readings, which of them actually moved, and why when not.
func (c *collector) handleBudgetPoke(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	prov := r.URL.Query().Get("provider")
	if prov == "" {
		prov = "both"
	}
	doClaude, doCodex := prov == "both" || prov == "claude", prov == "both" || prov == "codex"
	if !doClaude && !doCodex {
		http.Error(w, `{"error":"provider must be claude, codex or both"}`, 400)
		return
	}
	refreshed := map[string]bool{"claude": false, "codex": false}
	reasons := map[string]string{}
	if !doClaude {
		reasons["claude"] = "not requested"
	}
	if !doCodex {
		reasons["codex"] = "not requested"
	}
	var wg sync.WaitGroup
	var mu sync.Mutex
	if doClaude {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ok, why := c.pokeClaude()
			mu.Lock()
			refreshed["claude"] = ok
			if why != "" {
				reasons["claude"] = why
			}
			mu.Unlock()
		}()
	}
	if doCodex {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ok, why := c.pokeCodex()
			mu.Lock()
			refreshed["codex"] = ok
			if why != "" {
				reasons["codex"] = why
			}
			mu.Unlock()
		}()
	}
	wg.Wait()
	budgetMu.Lock()
	budgetLastAt = time.Time{} // force a re-read past the 10s cache
	budgetMu.Unlock()
	b := c.budgetNow()
	age := budgetAgeSeconds(b)
	cx, cxAge := codexReading()
	var codexProv any
	if cx != nil {
		codexProv = cx
	}
	note := "each reading is an observed response; refreshed=false carries the last-known reading and its age"
	if b == nil {
		note = "claude: no observed response on record yet — " + reasons["claude"]
	}
	_ = json.NewEncoder(w).Encode(map[string]any{
		"budget":               b, // legacy key
		"providers":            map[string]any{"claude": b, "codex": codexProv},
		"refreshed":            refreshed,
		"reasons":              reasons,
		"observed_age_s":       age,
		"codex_observed_age_s": cxAge,
		"note":                 note,
	})
}

// ── HONEST READING (2026-12-04, #10389/#10390) ───────────────────────────────
// On 2026-12-03 every tapped pane moved to the sessions/worker transport, whose
// responses carry no unified headers. budgetNow kept serving the last /v1/messages
// record (5h=0.93, conserve) for 24h+, 21h past that window's reset, and the ring
// idled behind it. Two rules, both pure:
//
//	EXPIRED — a window whose reset_at is past is unknown, not current: utilization
//	          0, status "expired", it cannot gate or conserve.
//	BLIND   — tapped traffic newer than the last unified record exists: the sensor
//	          is blind since that record; say so in the body.
//
// budgetVerdict mutates b in place and returns it (for tests).
func budgetVerdict(b *budget, newestAny string, now time.Time) *budget {
	if b == nil {
		return nil
	}
	var notes []string
	for name, w := range b.Windows {
		if w.ResetAt == "" {
			continue
		}
		reset, err := time.Parse(time.RFC3339, w.ResetAt)
		if err != nil {
			continue
		}
		w.ResetInS = int64(reset.Sub(now).Seconds())
		if !now.After(reset) {
			b.Windows[name] = w
			continue
		}
		// observed before the reset and nothing since: the number is dead
		obs, perr := time.Parse(time.RFC3339Nano, b.ObservedAt)
		if perr == nil && obs.After(reset) {
			b.Windows[name] = w
			continue
		}
		w.Utilization = 0
		w.Status = "expired"
		b.Windows[name] = w
		if name == "5h" {
			b.Expired = true
			if b.Overage != "" {
				b.Overage = "expired"
			}
		}
		notes = append(notes, fmt.Sprintf("%s window reset at %s with no observation since: utilization unknown", name, w.ResetAt))
	}
	// Blind needs a GAP, not just a newer byte: MCP-proxy and telemetry records
	// land seconds after every model call, so "any newer record" is always true.
	// Only when nothing headered has been seen for blindAfter while other tapped
	// traffic kept flowing is the sensor blind.
	if newestAny != "" && b.ObservedAt != "" && newestAny > b.ObservedAt && gapExceeds(b.ObservedAt, newestAny, blindAfter) {
		b.Blind = true
		b.BlindSince = b.ObservedAt
		b.NewestRecord = newestAny
		notes = append(notes, "blind: tapped traffic since "+b.ObservedAt+" carries no anthropic-ratelimit-unified-* headers (sessions/worker transport); nothing here is current")
	}
	sort.Strings(notes)
	b.Note = strings.Join(notes, "; ")
	return b
}

// blindAfter — how long headered observations may lag other tapped traffic
// before the sensor is called blind. Generous: a tapped pane that is merely
// quiet for a while is "stale", which observed_age_s already says.
const blindAfter = 30 * time.Minute

// gapExceeds — pure: does the RFC3339 pair (a before b) differ by more than d?
// Unparsable timestamps never claim a gap.
func gapExceeds(a, b string, d time.Duration) bool {
	ta, ea := time.Parse(time.RFC3339Nano, a)
	tb, eb := time.Parse(time.RFC3339Nano, b)
	if ea != nil || eb != nil {
		return false
	}
	return tb.Sub(ta) > d
}

// planTier — organizationRateLimitTier from the local Claude Code config
// (~/.claude.json → oauthAccount). A plain string such as default_claude_max_20x:
// no token, no id, no address leaves this function. Cached 10 minutes.
var (
	planTierMu   sync.Mutex
	planTierVal  string
	planTierRead time.Time
)

func planTier() string {
	planTierMu.Lock()
	defer planTierMu.Unlock()
	if time.Since(planTierRead) < 10*time.Minute {
		return planTierVal
	}
	planTierRead = time.Now()
	home, err := os.UserHomeDir()
	if err != nil {
		return planTierVal
	}
	raw, err := os.ReadFile(filepath.Join(home, ".claude.json"))
	if err != nil {
		return planTierVal
	}
	planTierVal = planTierFromConfig(raw)
	return planTierVal
}

// planTierFromConfig — pure: the tier string or "".
func planTierFromConfig(raw []byte) string {
	var cfg struct {
		OAuth struct {
			Org  string `json:"organizationRateLimitTier"`
			User string `json:"userRateLimitTier"`
		} `json:"oauthAccount"`
	}
	if json.Unmarshal(raw, &cfg) != nil {
		return ""
	}
	if cfg.OAuth.User != "" {
		return cfg.OAuth.User
	}
	return cfg.OAuth.Org
}

// applyResearchVerdict — fold a researchVerdict into the body: phase, the window
// that decided, and research_ceil = the LINE that ran (flat ceiling for 5h, pace
// line for 7d), so a consumer is never shown the flat default while the pace
// line decided. A fallback note joins the body's note.
func applyResearchVerdict(b *budget, flatCeil float64, rv researchVerdict) {
	b.ResearchOK, b.ResearchWindow, b.ResearchUtil, b.ResearchLine = rv.OK, rv.Window, rv.Util, rv.Line
	b.ResearchCeil = rv.Line
	if rv.Window == "none" {
		b.ResearchCeil = flatCeil // nothing ran; show the configured ceiling, not 0
	}
	if rv.OK {
		b.Phase = "research"
	} else {
		b.Phase = "conserve"
	}
	if rv.Note != "" {
		if b.Note != "" {
			b.Note += "; "
		}
		b.Note += rv.Note
	}
}
