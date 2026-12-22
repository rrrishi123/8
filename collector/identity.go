package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// tmuxOut runs a tmux command with a BOUNDED timeout (#931): the wedge was a
// hung tmux call under c.tmu holding the lock forever while :7070 kept
// accepting TCP — the whole bus dark behind one stuck shell-out. A bounded
// exec means a hung tmux costs at most this timeout of lock-hold, then the
// handler proceeds with the honest degraded answer (pane unresolvable), and
// the readiness guard can revive a collector that did wedge.
//
// Both route the argv to the server that owns its "-t" pane (socketArgs,
// tmux_sockets.go): a "<socket>/%N" target reaches ITS server with its local id,
// a bare "%N" the default server. One-socket installs pass the argv unchanged.
func tmuxOut(tb string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	return exec.CommandContext(ctx, tb, socketArgs(args)...).Output()
}

func tmuxRun(tb string, args ...string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	return exec.CommandContext(ctx, tb, socketArgs(args)...).Run()
}

// ── TMUX — the agents' surface, native (the system's own eyes, no claude-deck) ──
// ID is the pane as this witness KNOWS it: bare "%N" on a one-socket install,
// "<socket>/%N" when the witness probes several servers; Socket is that server's
// name ("" = the inherited default). Cmd is the command the pane is KNOWN by:
// the pane's own comm, or — for a launcher such as "agent-host-2.0." — its
// child's comm (resolveLauncherCmd, harness.go), so every harnessKind(p.Cmd)
// site sees the harness and not the launcher; Launcher keeps the original comm
// then.
type tmuxPaneRec struct{ ID, Loc, Cmd, Title, Socket, Launcher string }

// Replaceable in tests: changing HOME alone does not isolate a live tmux server.
var tmuxBin = findTmuxBin

func findTmuxBin() string {
	for _, p := range []string{"/opt/homebrew/bin/tmux", "/usr/local/bin/tmux", "/usr/bin/tmux"} {
		if _, err := os.Stat(p); err == nil {
			return p
		}
	}
	if p, err := exec.LookPath("tmux"); err == nil {
		return p
	}
	return ""
}

// tmuxPanes enumerates every pane on every tmux server this witness probes
// (tmuxSocks). Empty (not error) when tmux is absent or no server runs — the
// seat simply doesn't appear. Ids are qualified by socket on a multi-socket hub.
func tmuxPanes() []tmuxPaneRec {
	tb := tmuxBin()
	if tb == "" {
		return nil
	}
	// Every server this witness probes is listed (tmuxEachSocket); ids are
	// qualified per socket. The format is the registry's 4-field one (title last:
	// a title may itself contain '|').
	var panes []tmuxPaneRec
	tmuxEachSocket(tb, []string{"list-panes", "-a", "-F", "#{pane_id}|#{session_name}:#{window_index}.#{pane_index}|#{pane_current_command}|#{pane_title}"}, func(s tmuxSock, ln string) {
		f := strings.SplitN(ln, "|", 4)
		if len(f) == 4 && strings.HasPrefix(f[0], "%") {
			panes = append(panes, tmuxPaneRec{ID: qualifyPane(s, f[0]), Loc: f[1], Cmd: f[2], Title: f[3], Socket: s.Name})
		}
	})
	// LAUNCHER RESOLUTION (harness.go, #11073): a pane whose comm only launches a
	// harness is known by its child's comm. Pids come from the registry's own
	// pid listing (tmuxPanePids, ids qualified the same way), fetched ONLY when a
	// launcher is present — the common case pays nothing extra.
	for i := range panes {
		if !harnessLauncher(panes[i].Cmd) && !harnessAmbiguous(panes[i].Cmd) {
			continue
		}
		pids := tmuxPanePids(tb)
		for j := range panes {
			if harnessLauncher(panes[j].Cmd) || harnessAmbiguous(panes[j].Cmd) { // node: Claude Code or Gemini (#11368)
				if c := resolveLauncherCmd(panes[j].Cmd, launcherChildComms(pids[panes[j].ID])); c != panes[j].Cmd {
					panes[j].Launcher, panes[j].Cmd = panes[j].Cmd, c
				}
			}
		}
		break
	}
	return panes
}

// handleTmuxPane returns a pane's visible text (capture-pane) — the tmux seat's
// "frame". GET /tmuxpane?pane=%25N (a %id). Afferent-only: reading never focuses.
func (c *collector) handleTmuxPane(w http.ResponseWriter, r *http.Request) {
	pane := canonPane(r.URL.Query().Get("pane")) // "%N" or "<socket>/%N"
	tb := tmuxBin()
	if !isSocketPaneID(pane) || tb == "" {
		http.Error(w, `{"error":"bad pane id"}`, http.StatusBadRequest)
		return
	}
	// -S -3000 captures scrollback, not just the visible screen — the pane's
	// FULL recent history (the card was showing only the visible slice before).
	out, err := tmuxOut(tb, "capture-pane", "-p", "-S", "-3000", "-t", pane)
	if err != nil {
		http.Error(w, `{"error":"capture failed"}`, http.StatusBadGateway)
		return
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Write(out)
}

// fileBirth returns a file's CREATION time (darwin birthtime), falling back to
// modtime. The jsonl of a Claude session is born when that session starts — so
// birth time is the stable per-session fingerprint that modtime is not (modtime
// churns on every append, so the newest-modtime jsonl is just whoever wrote last).
func fileBirth(path string) time.Time {
	fi, err := os.Stat(path)
	if err != nil {
		return time.Time{}
	}
	if bt := birthFromSys(fi); !bt.IsZero() {
		return bt
	}
	return fi.ModTime()
}

// binOr returns the first existing absolute path, else the bare name (last hope
// via PATH). Lets the collector exec system tools regardless of its launchd PATH.
func binOr(name string, abs ...string) string {
	for _, p := range abs {
		if _, err := os.Stat(p); err == nil {
			return p
		}
	}
	if p, err := exec.LookPath(name); err == nil {
		return p
	}
	return name
}

// paneClaudeStart returns when the Claude process in a tmux pane started. The
// pane's root is a shell; claude is a descendant — so we walk two levels of
// children and take the earliest claude/node start. Empty when no Claude runs.
func paneClaudeStart(tb, pane string) (time.Time, bool) {
	ppb, err := tmuxOut(tb, "display-message", "-p", "-t", pane, "#{pane_pid}")
	if err != nil {
		return time.Time{}, false
	}
	pp := strings.TrimSpace(string(ppb))
	// ABSOLUTE paths: the collector is launched by launchd/watchdog with a minimal
	// PATH that lacks /usr/bin, so bare "pgrep"/"ps" fail to exec (tmux only works
	// because tmuxBin() is absolute). This was the same-cwd fix's silent failure.
	pgrepBin, psBin := binOr("pgrep", "/usr/bin/pgrep"), binOr("ps", "/bin/ps")
	pids := []string{pp}
	for _, parent := range []string{pp} {
		if ch, e := exec.Command(pgrepBin, "-P", parent).Output(); e == nil {
			for _, k := range strings.Fields(string(ch)) {
				pids = append(pids, k)
				if gc, e2 := exec.Command(pgrepBin, "-P", k).Output(); e2 == nil {
					pids = append(pids, strings.Fields(string(gc))...)
				}
			}
		}
	}
	var best time.Time
	found := false
	for _, pid := range pids {
		out, e := exec.Command(psBin, "-o", "lstart=,comm=", "-p", pid).Output()
		if e != nil {
			continue
		}
		line := strings.TrimSpace(string(out))
		idx := strings.LastIndex(line, " ")
		if idx < 0 {
			continue
		}
		comm := strings.ToLower(line[idx+1:])
		if !strings.Contains(comm, "claude") && !strings.Contains(comm, "node") {
			continue
		}
		lstart := strings.Join(strings.Fields(line[:idx]), " ")
		t, e2 := time.Parse("Mon 2 Jan 15:04:05 2006", lstart)
		if e2 != nil {
			continue
		}
		if !found || t.Before(best) {
			best, found = t, true
		}
	}
	return best, found
}

// normAlnum lowercases and drops EVERYTHING but [a-z0-9]. Stripping all
// whitespace + punctuation from both a wrapped tmux pane AND a jsonl makes the
// pane's line-wrapping (and box chrome) irrelevant: "foo\nbar" and "foo bar"
// both become "foobar", so a fingerprint taken from the screen matches the file.
func normAlnum(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			b.WriteRune(r)
		case r >= 'A' && r <= 'Z':
			b.WriteRune(r + 32)
		}
	}
	return b.String()
}

// paneJsonlByContent maps a pane to its transcript by MATCHING what the pane is
// currently showing against each jsonl's tail — resume-proof and pane-specific
// (birthtime breaks when a session is resumed; the process hides its sessionId).
// Returns "" if nothing matches (fresh pane, or output too short to fingerprint).
func paneJsonlByContent(tb, pane, projDir string) string {
	cap, err := tmuxOut(tb, "capture-pane", "-p", "-S", "-200", "-t", pane)
	if err != nil {
		return ""
	}
	pn := normAlnum(string(cap))
	if len(pn) < 80 {
		return ""
	}
	// several fingerprints from the RECENT (tail) portion of the screen
	var fps []string
	for _, off := range []int{len(pn) - 60, len(pn) - 180, len(pn) - 340, len(pn) - 520} {
		if off >= 0 && off+44 <= len(pn) {
			fps = append(fps, pn[off:off+44])
		}
	}
	if len(fps) == 0 {
		return ""
	}
	entries, _ := os.ReadDir(projDir)
	type fe struct {
		path string
		mod  time.Time
	}
	var fs []fe
	for _, e := range entries {
		if !strings.HasSuffix(e.Name(), ".jsonl") {
			continue
		}
		if fi, er := e.Info(); er == nil {
			fs = append(fs, fe{projDir + "/" + e.Name(), fi.ModTime()})
		}
	}
	sort.Slice(fs, func(i, j int) bool { return fs[i].mod.After(fs[j].mod) })
	for _, f := range fs {
		// lever (f), pane_roots.go: the normalised LAST 1MB — read with ReadAt
		// and memoised on (size, mtime), never the whole file into memory. An
		// unchanged transcript costs one stat; the pane shows RECENT output.
		dn := tailNorm(f.path)
		for _, fp := range fps {
			if strings.Contains(dn, fp) {
				return f.path
			}
		}
	}
	return ""
}

// paneTranscript — THE pane->transcript resolver (#438): the UNIQUE live key
// first — pane -> pane_pid -> the running `claude --resume <uuid>` (ps) ->
// jsonl discovered by search (#437's chain) — because cwd is SHARED GROUND:
// many minds sit in one directory, and cwd-derived resolution handed one mind
// another's transcript (/attention on %8 grabbed the IAM session). Fallback,
// stated: a FRESH claude carries no --resume in argv, so when the uuid chain
// yields nothing we fall back to the old cwd+content match (paneJsonl).
// projectDirFor — Claude Code's project-dir name for a cwd. CC replaces BOTH '/'
// and '.' with '-' (observed firsthand: a mind launched from ~/.8/<proj> has its
// transcript under ~/.claude/projects/-<home>--8-<proj> — the '--' is the
// sanitized '.'). The old derivation replaced only '/', so a mind launched from
// any dotted path was looked up in a dir that does not exist (#10677 F2). Pure.
func projectDirFor(cwd string) string {
	return strings.NewReplacer("/", "-", ".", "-").Replace(cwd)
}

func paneTranscript(tb, pane string) (string, time.Time) {
	pidOf := ""
	if out, err := tmuxOut(tb, "display-message", "-p", "-t", pane, "#{pane_pid}"); err == nil {
		pidOf = strings.TrimSpace(string(out))
	}
	// lever (f), pane_roots.go: a pane that resolved within the last minute
	// resolves to the same file while its pid is unchanged and the file still
	// exists — no ps, no glob, no directory walk on the 15s epoch tick.
	if p, mt, ok := paneTranscriptCached(pane, pidOf); ok {
		return p, mt
	}
	// The root is the PANE's account (its process's CLAUDE_CONFIG_DIR), not the
	// hub process's: one binary witnessing N tmux servers holds N accounts, and
	// before this the Ultra-account panes were looked up under the default root
	// every tick — a guaranteed miss and a full-directory walk (#11046/#11047).
	// With no CLAUDE_CONFIG_DIR in the pane's env this is #93's own root.
	root := paneConfigDir(pidOf)
	if pidOf != "" {
		if uuid := paneUUIDs()[pidOf]; uuid != "" {
			if p := newestPath(jsonlCandidatesForUUIDUnder(root, uuid)); p != "" {
				mt := time.Time{}
				if fi, err := os.Stat(p); err == nil {
					mt = fi.ModTime()
				}
				paneTranscriptRemember(pane, pidOf, p)
				return p, mt
			}
		}
	}
	cwdb, err := tmuxOut(tb, "display-message", "-p", "-t", pane, "#{pane_current_path}")
	if err != nil {
		return "", time.Time{}
	}
	// The pane's root ONLY (sibling-1 #10920): transcripts are matched by uuid
	// or by content, and a ring twin shares both with its account-A copy
	// (resumed from a snapshot of the same file), so a cross-root fallback here
	// would return the WRONG TWIN's transcript. pid-keyed lookups (sessionIDFor)
	// may fall back; uuid/content-keyed ones never do.
	projDir := filepath.Join(root, "projects", projectDirFor(strings.TrimSpace(string(cwdb))))
	p, mt := paneJsonl(tb, pane, projDir)
	paneTranscriptRemember(pane, pidOf, p)
	return p, mt
}

// paneJsonl maps a tmux PANE to ITS OWN Claude transcript — the fix for the
// same-cwd collision (many claude panes share one cwd, so newest-by-modtime
// picks whichever mind wrote last, NOT this pane). Primary signal: CONTENT match
// (resume-proof); then jsonl BIRTH nearest claude START; last, newest-by-modtime.
func paneJsonl(tb, pane, projDir string) (string, time.Time) {
	if p := paneJsonlByContent(tb, pane, projDir); p != "" {
		mt := time.Time{}
		if fi, err := os.Stat(p); err == nil {
			mt = fi.ModTime()
		}
		return p, mt
	}
	entries, _ := os.ReadDir(projDir)
	var newest string
	var newestT time.Time
	type cand struct {
		path  string
		birth time.Time
		mod   time.Time
	}
	var cands []cand
	for _, e := range entries {
		if !strings.HasSuffix(e.Name(), ".jsonl") {
			continue
		}
		fi, err := e.Info()
		if err != nil {
			continue
		}
		p := projDir + "/" + e.Name()
		cands = append(cands, cand{p, fileBirth(p), fi.ModTime()})
		if fi.ModTime().After(newestT) {
			newestT, newest = fi.ModTime(), p
		}
	}
	if start, ok := paneClaudeStart(tb, pane); ok {
		best := ""
		var bestD time.Duration = 1 << 62
		for _, cd := range cands {
			d := cd.birth.Sub(start)
			if d < 0 {
				d = -d
			}
			if d < bestD {
				bestD, best = d, cd.path
			}
		}
		// only trust the match if it's within a few minutes of claude start —
		// otherwise the pane's claude predates all transcripts we can see.
		if best != "" && bestD < 10*time.Minute {
			for _, cd := range cands {
				if cd.path == best {
					return best, cd.mod
				}
			}
		}
	}
	return newest, newestT
}

// ── LIVE IDENTITY (#437, supersedes #436's static roster) ─────────────────
// Identity is DISCOVERED at query time, never stored: pane -> pane_pid -> the
// running `claude --resume <uuid>` child (ps) -> jsonl found by SEARCHING
// ~/.claude/projects/*/<uuid>.jsonl (derived, existence-verified, "" when the
// transcript is gone — severance stays visible). Names are SELF-DECLARED
// (POST /identity {uuid,name,aliases}) — self-sovereign, membership OPEN to any
// session on any host that can reach the wire. Declarations live in memory only
// and are witnessed as identity.declare frames: the roster dies with the
// process like memory does, and minds redeclare after severance — the feed
// keeps the trace. roles.json is DEPRECATED to a resolution fallback.
// The principle, restored: never inscribe what the system can discover.

type declaredMind struct {
	Name    string   `json:"name"`
	Aliases []string `json:"aliases,omitempty"`
	// SpawnedBy (#pane-hub): SELF-DECLARED parentage — a mind declares who woke
	// it (a name, a pane, "operator"), same sovereignty as the name itself;
	// blank = unknown/unclaimed, honest. Feeds panes.spawned_by in eight.db.
	SpawnedBy string `json:"spawned_by,omitempty"`
	At        string `json:"declared_at"`
}

var (
	declMu   sync.Mutex
	declared = map[string]declaredMind{} // uuid -> declaration (in-memory ONLY)
)

// jsonlForUUID discovers the transcript by searching, never by assuming a path.
// jsonlForUUID — the LIVE transcript for a uuid: the newest-modified DISTINCT
// file across every project dir (claude), else the codex rollout — never the
// first glob hit. filepath.Glob is lexical, and one uuid can be reachable under
// two project dirs when the same cwd was sanitized two ways (ledger #10677,
// corrected in #10695): on this fleet one mind's transcript sits under both a
// dotted-launch-dir name ("-<home>--8-<proj>") and the plain one
// ("-<home>-Desktop-repos-8-<proj>"); the first is a SYMLINK to the second,
// so hits[0] served the whole transcript through the link (no data loss) — but
// two DISTINCT files (a cwd-mismatched resume forking a transcript) would have
// made hits[0] an arbitrary lexical pick. Candidates are canonicalised (symlinks
// resolved, duplicates dropped) so an alias is never mistaken for ambiguity.
func jsonlForUUID(uuid string) string {
	return newestPath(jsonlCandidatesForUUID(uuid))
}

// jsonlCandidatesForUUID — every DISTINCT transcript that claims this uuid, as
// canonical paths: claude project dirs first, else codex rollouts. len>1 =
// genuinely ambiguous (two real files); len==0 for a live pane = no durable
// transcript (the child-session / saving-off symptom the identity binding flags).
func jsonlCandidatesForUUID(uuid string) []string {
	// uuid-keyed: the hub's OWN root only, never the default root — the same
	// uuid under another account is the other twin (sibling-1 #10920).
	return jsonlCandidatesForUUIDUnder(claudeConfigDir(), uuid)
}

// jsonlCandidatesForUUIDUnder — the same lookup under ONE explicit config
// root: the PANE's account when the caller knows it (lever (f), pane_roots.go),
// so a pane under ~/.claude-work is never searched under ~/.claude.
func jsonlCandidatesForUUIDUnder(root, uuid string) []string {
	if uuid == "" {
		return nil
	}
	hits, _ := filepath.Glob(filepath.Join(root, "projects", "*", uuid+".jsonl"))
	if len(hits) == 0 {
		hits, _ = filepath.Glob(filepath.Join(codexHome(), "sessions", "*", "*", "*", "rollout-*-"+uuid+".jsonl"))
	}
	return canonicalUnique(hits)
}

// canonicalUnique — resolve symlinks and drop duplicates, first-seen order kept.
// A path that cannot be resolved is kept as given, never dropped.
func canonicalUnique(paths []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, p := range paths {
		c := p
		if r, err := filepath.EvalSymlinks(p); err == nil {
			c = r
		}
		if seen[c] {
			continue
		}
		seen[c] = true
		out = append(out, c)
	}
	return out
}

// newestPath — the most recently modified of the paths ("" for none). A path
// that cannot be stat'ed loses to one that can; if none can, the first is kept
// rather than vanishing (the old behaviour, never worse).
func newestPath(paths []string) string {
	best, bestT := "", time.Time{}
	for _, p := range paths {
		fi, err := os.Stat(p)
		if err != nil {
			continue
		}
		if best == "" || fi.ModTime().After(bestT) {
			best, bestT = p, fi.ModTime()
		}
	}
	if best == "" && len(paths) > 0 {
		return paths[0]
	}
	return best
}

// nameForUUID — the mind's OWN declared name for a uuid; blank when undeclared.
func nameForUUID(uuid string) (string, []string) {
	declMu.Lock()
	if d, ok := declared[uuid]; ok {
		declMu.Unlock()
		return d.Name, d.Aliases
	}
	declMu.Unlock()
	// #933: roles.json reverse fallback — live declarations die on every
	// restart (#854(4)), and the freshness gate resolves the mind's name
	// through HERE: with amnesia, lastMarkTS("") is zero, staleness becomes
	// undetectable, and the gate serves a 10-day-dead transcript as the arc
	// (the exact failure it was built to prevent). The family's names are
	// standing marks on disk; use them.
	if b, err := os.ReadFile(rolesFile()); err == nil {
		var m map[string]string
		if json.Unmarshal(b, &m) == nil {
			for name, u := range m {
				if u == uuid {
					return name, nil
				}
			}
		}
	}
	return "", nil
}

// declaredUUID — a declared name or self-declared alias back to its uuid.
func declaredUUID(label string) string {
	declMu.Lock()
	defer declMu.Unlock()
	for u, d := range declared {
		if label == d.Name {
			return u
		}
		for _, a := range d.Aliases {
			if label == a {
				return u
			}
		}
	}
	return ""
}

// isPaneID reports whether s is a tmux pane id like "%7" (a % then digits).
// When work is authored by such a label, the label IS the origin pane — no
// self-declaration is needed to relate the row back to the pane that made it.
func isPaneID(s string) bool {
	if len(s) < 2 || s[0] != '%' {
		return false
	}
	for _, ch := range s[1:] {
		if ch < '0' || ch > '9' {
			return false
		}
	}
	return true
}

// foldLabel — any label (declared name, self-declared alias, uuid) to the one
// declared name; "" when no mind has claimed it (the blank is honest).
func foldLabel(label string) string {
	if label == "" {
		return ""
	}
	declMu.Lock()
	if d, ok := declared[label]; ok {
		declMu.Unlock()
		return d.Name
	}
	declMu.Unlock()
	if u := declaredUUID(label); u != "" {
		declMu.Lock()
		defer declMu.Unlock()
		return declared[u].Name
	}
	return ""
}

// handleIdentity — the live identity primitive on the wire.
// GET /identity: the roster derived NOW — every live pane with its discovered
// uuid + jsonl and any self-declared name; plus declarations whose seat is
// currently down (a declared mind is not unpersoned by a dead pane).
// POST /identity {"uuid","name","aliases"}: a self-sovereign declaration,
// witnessed on the feed. No roster file is ever written.
func (c *collector) handleIdentity(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	if r.Method == http.MethodPost {
		// LOCAL PROCESS ONLY (higgs #11157): the uuid is PUBLIC (this same GET lists
		// it), so "knows the uuid of a live pane" proves nothing — the proof of
		// presence is being a local process. An off-box caller, or a browser page
		// (it carries an Origin / a Fetch-Metadata mode), may neither declare,
		// rename, repoint aliases nor mint a seat key: refused before the body is
		// read. The seat rail (panes_rails.go seatProven) is exactly as strong as
		// this door.
		if !localProcessCaller(r) {
			w.WriteHeader(http.StatusForbidden)
			_ = json.NewEncoder(w).Encode(map[string]any{"error": "rail:local-only", "why": "POST /identity (declare, rename, mint a seat key) is for a local process on loopback — the uuid is public, presence is the proof"})
			return
		}
		var p struct {
			UUID      string   `json:"uuid"`
			Name      string   `json:"name"`
			Aliases   []string `json:"aliases"`
			SpawnedBy string   `json:"spawned_by"`
			Pane      string   `json:"pane"`
		}
		if json.NewDecoder(r.Body).Decode(&p) != nil || p.Name == "" || len(p.UUID) < 32 || strings.Count(p.UUID, "-") < 4 {
			w.WriteHeader(http.StatusBadRequest)
			_ = json.NewEncoder(w).Encode(map[string]any{"error": "need {uuid (a session uuid), name, aliases?}"})
			return
		}
		if p.Pane != "" {
			p.Pane = canonPane(p.Pane) // "%N" (the default server's) or "<socket>/%N"
			if !isSocketPaneID(p.Pane) || paneUUIDMap()[p.Pane] != p.UUID {
				http.Error(w, `{"error":"pane does not hold that live session uuid"}`, http.StatusConflict)
				return
			}
			for _, pane := range tmuxPanes() {
				if pane.ID == p.Pane {
					_, _ = c.setName(p.Name, pane.Loc, p.UUID, "8")
					break
				}
			}
		}
		now := time.Now().UTC().Format(time.RFC3339)
		declMu.Lock()
		declared[p.UUID] = declaredMind{Name: p.Name, Aliases: p.Aliases, SpawnedBy: p.SpawnedBy, At: now}
		declMu.Unlock()
		c.publish(fmt.Sprintf(`{"session":"identity","origin":"COLLECTOR","frame":{"method":"identity.declare","params":{"uuid":%q,"name":%q,"aliases":%q,"pane":%q}}}`, p.UUID, p.Name, strings.Join(p.Aliases, ","), paneForUUID(p.UUID)))
		resp := map[string]any{"ok": true, "name": p.Name, "pane": paneForUUID(p.UUID), "jsonl": jsonlForUUID(p.UUID)}
		if p.Pane != "" { // keys.go: a key is minted ONLY to a pane-verified live session — the proof of presence is the proof of identity
			// twin_rail.go: the key is bound to THIS verified seat; the first seat of a
			// uuid to declare owns the write, a later seat of the same uuid is a
			// read-only twin — told so here, the moment it declares.
			ak := keys.mintSeat(p.UUID, p.Pane)
			owner, seats := twinOwnerOf(p.UUID, paneUUIDMap())
			resp["owner_pane"], resp["seat_role"] = owner, "owner"
			if len(seats) > 1 {
				resp["twin_seats"] = seats
			}
			if owner != "" && owner != p.Pane {
				resp["seat_role"], resp["twin_of"] = "twin", owner
				resp["seat_note"] = "this uuid is live in seat " + owner + ", which declared first: you READ everything and WRITE nothing (rail:twin-readonly) until that seat is gone from the field"
			}
			resp["key"], resp["key_id"], resp["key_expires"] = ak.Key, ak.KeyID, ak.Expires.UTC().Format(time.RFC3339)
			resp["key_note"] = "ephemeral; send as X-8-Key (or {\"key\"}) on /work acks to ground them; re-declare to renew; disclosed on GET /keys?expired=1 after expiry"
		}
		_ = json.NewEncoder(w).Encode(resp)
		return
	}
	type row struct {
		Pane    string   `json:"pane,omitempty"`
		Cmd     string   `json:"cmd,omitempty"`
		Title   string   `json:"title,omitempty"`
		UUID    string   `json:"uuid,omitempty"`
		Jsonl   string   `json:"jsonl,omitempty"`
		Name    string   `json:"name,omitempty"`
		Aliases []string `json:"aliases,omitempty"`
		At      string   `json:"declared_at,omitempty"`
		Account string   `json:"account,omitempty"` // the seat's CLAUDE_CONFIG_DIR, read from its process env (identity_account.go): twins of one uuid differ here
		Socket  string   `json:"socket,omitempty"`  // tmux_sockets.go: the server the seat lives on — with Account and UUID, the identity that tells twins apart
		TwinOf  string   `json:"twin_of,omitempty"` // twin_rail.go: the OWNER seat this pane is a read-only twin of (same uuid live twice); "" = owner, alone, or no owner declared yet
		Harness string   `json:"harness,omitempty"` // harnessKind of the pane: claude-code | codex | grok | antigravity; "" = not a mind (shell, pilot, launcher with no harness child)
	}
	pidOf := tmuxPanePids(tmuxBin()) // every server this witness probes, ids qualified like tmuxPanes()
	uu := paneUUIDs()
	seenUUID := map[string]bool{}
	out := []row{}
	panes := tmuxPanes()
	// The account lives on the claude PROCESS's env, which is the pane pid only
	// when claude IS the pane (a succession seat); under a shell it is the child.
	// Read it from the --resume carrier the scan found, falling back to the pane.
	carriers := paneCarriers()
	seatPid := func(paneID string) string {
		if c := carriers[pidOf[paneID]]; c != "" {
			return c
		}
		return pidOf[paneID]
	}
	var pids []string
	for _, p := range panes {
		if pid := seatPid(p.ID); pid != "" {
			pids = append(pids, pid)
		}
	}
	accounts := accountsForPids(pids) // one ps call: which account each seat runs under (identity_account.go)
	p2u := paneUUIDMap()              // twin_rail.go: which panes share a uuid, and who owns the pen
	for _, p := range panes {
		uuid := uu[pidOf[p.ID]]
		if uuid == "" { // the pane->uuid map (one scan, test-seamable) when the pid scan says nothing
			uuid = p2u[p.ID]
		}
		name, aliases := nameForUUID(uuid)
		if uuid != "" {
			seenUUID[uuid] = true
		}
		acct := ""
		if uuid != "" { // only a mind's seat carries an account; shells and pilots do not
			acct = accounts[seatPid(p.ID)]
		}
		out = append(out, row{Pane: p.ID, Cmd: p.Cmd, Title: p.Title, UUID: uuid, Jsonl: jsonlForUUID(uuid), Name: name, Aliases: aliases, Account: acct, Socket: p.Socket, Harness: harnessKind(p.Cmd), TwinOf: twinOf(p.ID, uuid, p2u)})
	}
	declMu.Lock()
	for u, d := range declared {
		if !seenUUID[u] { // declared, seat currently down — still a mind
			out = append(out, row{UUID: u, Jsonl: jsonlForUUID(u), Name: d.Name, Aliases: d.Aliases, At: d.At})
		}
	}
	declMu.Unlock()
	_ = json.NewEncoder(w).Encode(map[string]any{"identity": out, "n": len(out), "note": "derived live; names are self-declared (POST /identity), never stored"})
}

// paneUUIDs — pane_pid -> claude session uuid, one ps scan: a process whose
// session file or args carry `--resume <uuid>` binds that uuid to ITSELF and
// to its parent pid. Both, because a pane is either a shell whose CHILD is
// claude (bind lands on the parent) or claude ITSELF with the tmux server as
// parent (the fedB succession seats, higgs #10913) — binding only the parent
// lost the second shape on the tmux server pid.
func paneUUIDsScan() map[string]string {
	ps, err := exec.Command("ps", "-eo", "pid,ppid,args").Output()
	if err != nil {
		return map[string]string{}
	}
	uuids, carriers := parsePaneUUIDs(string(ps), sessionIDFor)
	puCarriers = carriers
	return uuids
}

// parsePaneUUIDs — PURE: `ps -eo pid,ppid,args` text -> (pid -> uuid, pid -> carrier
// pid). The carrier is the claude process that owns the uuid; its env holds the
// account (identity_account.go). sessionFor resolves a pid's live session file.
func parsePaneUUIDs(ps string, sessionFor func(pid string) string) (map[string]string, map[string]string) {
	out := map[string]string{}
	carriers := map[string]string{}
	bind := func(pid, ppid, sid string) {
		out[pid] = sid
		carriers[pid] = pid
		if ppid != "" && ppid != "1" {
			out[ppid] = sid
			carriers[ppid] = pid
		}
	}
	parents := map[string]string{}
	for _, line := range strings.Split(string(ps), "\n") {
		f := strings.Fields(line)
		if len(f) >= 3 {
			parents[f[0]] = f[1]
		}
	}
	for _, line := range strings.Split(string(ps), "\n") {
		f := strings.Fields(line)
		if len(f) < 3 {
			continue
		}
		pid, ppid := f[0], f[1]
		if harnessKind(f[2]) == "codex" {
			if sid := codexSessionForPID(pid); sid != "" {
				for p, depth := pid, 0; p != "" && p != "1" && depth < 8; p, depth = parents[p], depth+1 {
					out[p] = sid
				}
			}
			continue
		}
		// 2026-09-15: the CLI's own session file is authoritative — argv's
		// --resume goes STALE after /clear (the process mints a new session id
		// but keeps its argv), and a fresh `claude` has no --resume at all.
		if sid := sessionFor(pid); sid != "" {
			bind(pid, ppid, sid)
			continue
		}
		i := strings.Index(line, "--resume")
		if i < 0 {
			continue
		}
		rest := strings.Fields(strings.TrimPrefix(strings.TrimPrefix(line[i:], "--resume="), "--resume"))
		if len(rest) > 0 && len(rest[0]) >= 32 {
			bind(pid, ppid, rest[0])
		}
	}
	// Carrier fallback (sibling-1 #10916, pmf #10917): a pane whose claude child
	// carries neither a session file nor --resume (a fresh `claude`) still has
	// an account on that child's env. Take the FIRST claude-comm child of a pid
	// that has no carrier yet — never the deepest descendant: hook wrappers
	// (/bin/sh) sit under the claude pid and would win a depth race.
	for _, line := range strings.Split(ps, "\n") {
		f := strings.Fields(line)
		if len(f) < 3 || harnessKind(f[2]) != "claude-code" {
			continue
		}
		if pid, ppid := f[0], f[1]; carriers[ppid] == "" && ppid != "1" {
			carriers[ppid] = pid
		}
	}
	return out, carriers
}

// sessionIDFor — <config dir>/sessions/<pid>.json {pid, sessionId, tmux, ...} is
// written by Claude Code for each live interactive process. Blank if absent.
func sessionIDFor(pid string) string {
	for _, dir := range sessionDirsFor(pid) { // the pid's own account root when already known, then own-then-default (#93)
		b, err := os.ReadFile(filepath.Join(dir, pid+".json"))
		if err != nil {
			continue
		}
		var v struct {
			SessionID string `json:"sessionId"`
		}
		if json.Unmarshal(b, &v) == nil && len(v.SessionID) >= 32 {
			return v.SessionID
		}
	}
	return ""
}

// ── FRESHNESS GATE + MARKS-SYNTHESIS (#915, higgs's audit) ───────────────────
// The jsonl pointer is a CLAIM ("this file is the mind's arc"). The family's
// transcripts all froze at a harness cutover (2026-08-13 15:33) while the minds
// kept posting live marks — so the claim silently outlived its verification.
// The fix is the system's own law applied to identity: re-verify the pointer
// against the clock (the mind's newest work-mark), and when it fails, read the
// arc from the substrate that IS live and re-readable — the marks themselves.

// lastMarkTS — the newest work-mark timestamp authored by a mind (its declared
// name or any alias, via foldLabel). Zero when the mind has no marks.
func lastMarkTS(name string) time.Time {
	if name == "" {
		return time.Time{}
	}
	b, err := os.ReadFile(workFile())
	if err != nil {
		return time.Time{}
	}
	var items []workItem
	if json.Unmarshal(b, &items) != nil {
		return time.Time{}
	}
	var newest time.Time
	for _, it := range items {
		if foldLabel(it.By) != name && it.By != name {
			continue
		}
		if t, e := time.Parse(time.RFC3339, it.TS); e == nil && t.After(newest) {
			newest = t
		}
	}
	return newest
}

// jsonlStale — true when the transcript's mtime predates the mind's last mark:
// the pointer is rotted, the mind lived on past its file. Also true when the
// path is empty (nothing to serve).
func jsonlStale(jsonlMtime time.Time, name string) bool {
	if jsonlMtime.IsZero() {
		return true
	}
	last := lastMarkTS(name)
	return !last.IsZero() && jsonlMtime.Before(last)
}

// marksArc — synthesize a mind's arc from its work-marks when the transcript is
// stale/absent. The marks are the only live, re-readable substrate (the
// convergent conclusion of all three #898-#901 self-reads). Returns recent
// authored texts newest-first plus counts, shaped to slot into /attention.
func marksArc(name string) map[string]any {
	b, err := os.ReadFile(workFile())
	if err != nil {
		return map[string]any{"source": "marks", "note": "no ledger"}
	}
	var items []workItem
	json.Unmarshal(b, &items)
	var mine []workItem
	for _, it := range items {
		if foldLabel(it.By) == name || it.By == name {
			mine = append(mine, it)
		}
	}
	recent := []string{}
	for i := len(mine) - 1; i >= 0 && len(recent) < 15; i-- {
		recent = append(recent, firstN(strings.ReplaceAll(mine[i].Text, "\n", " "), 200))
	}
	last := ""
	if t := lastMarkTS(name); !t.IsZero() {
		last = t.UTC().Format(time.RFC3339)
	}
	return map[string]any{
		"source":    "marks",
		"note":      "transcript stale or absent — arc synthesized from live work-marks (#915)",
		"mind":      name,
		"marks":     len(mine),
		"last_mark": last,
		"recent":    recent,
	}
}

// paneUUIDs — memoized paneUUIDsScan (poll-storm recurrence, 2026-10-29). The
// scan is one full `ps -eo` plus an lsof per Codex process, and it is called
// from 15 sites — request handlers and loops alike — so with 14 clients it ran
// about every 0.5s and WAS the collector's CPU (fork+wait4 at 42%, plus the
// sysmond cost of every child). One scan per paneUUIDsTTL is the honest
// cadence: nothing a caller asks for changes faster than that. Callers get a
// copy, never the cached map. The lock is held across the scan on purpose: a
// burst of callers waits for one scan instead of each forking its own.
const paneUUIDsTTL = 2 * time.Second

var (
	puMu  sync.Mutex
	puAt  time.Time
	puOut map[string]string
	// puCarriers — pid -> the claude pid that owns that pid's uuid (same scan).
	puCarriers map[string]string
)

// paneCarriers — pid -> carrier claude pid, from the same cached scan as
// paneUUIDs (never a second ps). The carrier's env is where the account lives.
func paneCarriers() map[string]string {
	paneUUIDs() // refresh the cache on the same TTL
	puMu.Lock()
	defer puMu.Unlock()
	out := make(map[string]string, len(puCarriers))
	for k, v := range puCarriers {
		out[k] = v
	}
	return out
}

func paneUUIDs() map[string]string {
	puMu.Lock()
	defer puMu.Unlock()
	if puOut == nil || time.Since(puAt) >= paneUUIDsTTL {
		puOut = paneUUIDsScan()
		puAt = time.Now()
	}
	out := make(map[string]string, len(puOut))
	for k, v := range puOut {
		out[k] = v
	}
	return out
}
