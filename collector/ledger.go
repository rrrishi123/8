package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// ── WORK — the shared task surface ───────────────────────────────────────────
// The operator writes work INTO the witness (top-right widget); agents read it
// FROM the witness before starting their own (the queue an agent checks FIRST).
// Persisted ~/.8/work.json; every add/status change is published to the feed.
type workItem struct {
	ID       int64   `json:"id"`
	Text     string  `json:"text"`
	Status   string  `json:"status"` // todo → doing → done
	By       string  `json:"by"`
	TS       string  `json:"ts"`
	Deps     []int64 `json:"deps,omitempty"`     // ids this task waits on — the PLAN's edges (a DAG)
	Prio     int64   `json:"prio,omitempty"`     // higher = picked sooner; the operator/agent adjusts the queue
	Assignee string  `json:"assignee,omitempty"` // a specific tmux pane (e.g. %13) — assign work to another Claude's pane
	// keys.go (#10185 A1): per-item opt-in — only key-grounded acks count toward
	// THIS item's gate. Items born before keys close under the rules they were
	// born under; the global -require-key flips every item at once.
	NeedGrounded bool `json:"need_grounded,omitempty"`
	// Epoch — the operator-interval this item was born in (#645): stamp N means
	// "written between the operator's Nth and N+1th prompt". Legacy rows carry
	// no field (the pre-epoch era, never back-filled).
	Epoch int64 `json:"epoch,omitempty"`
	// FlippedBy — WHO last changed Status (#323, closing #64 break 2: by= stays the
	// AUTHOR; without this the trace cannot say who closed what). Body `by` first,
	// X-8-Actor header as fallback, "auto:*" for machine flips — and an undeclared
	// flip stays "" (the blank is honest; never guessed, never back-filled).
	FlippedBy string `json:"flipped_by,omitempty"`
	// Dispatch receipts (#343): queue-VISIBLE delivery facts, so a mind can
	// verify its own assignment is live before spending tokens on it. Queue
	// status is assignment INTENT; these are delivery FACT — the two can
	// disagree silently (the #131 typed-but-never-sent case). delivered_* is
	// stamped when summon's send actually lands in a live pane; acked_* when a
	// non-operator mind flips the item doing. A prompt naming an item with no
	// delivered_at is a stale/manual dispatch — treat accordingly.
	DeliveredAt string `json:"delivered_at,omitempty"`
	DeliveredTo string `json:"delivered_to,omitempty"`
	AckedAt     string `json:"acked_at,omitempty"`
	AckedBy     string `json:"acked_by,omitempty"`
	// Boot — the tmux server start_time whose NUMBERING this item's %N fields
	// mean (lineage.go). %N is re-minted on every tmux restart; an item whose
	// boot is older than the live server is quarantined until translated.
	Boot string `json:"boot,omitempty"`
	// Kind — task | record (2026-09-15, #1088). A RECORD is a message/finding/
	// act on the record: never offered, dispatched, woken for, or verified. A
	// TASK is claimable work with an owner and a done condition. Explicit from
	// creation on; blank (legacy) falls back to the isRecord prefix guess.
	Kind string `json:"kind,omitempty"`
	// DeclinedBy — the mind that was offered this and said no (inbox.go); the
	// item went back to the pool. Its decision is on the record, not overridden.
	DeclinedBy string `json:"declined_by,omitempty"`
	// Declined — EVERY mind that declined this item, de-duped by ackKey (%8 #9759 D1).
	// DeclinedBy keeps only the latest and so forgot earlier decliners: an item nobody
	// wanted cycled through the whole opted-in ring every beat. The todo-router
	// consults this set; a decline is a declaration the organ must remember, like consent.
	Declined []string `json:"declined,omitempty"`
	// VERIFICATION RECEIPT (#9757/#9795, synthesis of three parallel builds —
	// #29 philo, #31 pmf [closed into this], #33 higgs): done must mean
	// WITNESSED-done, not claimed-done. Two orthogonal gates on close:
	// WHAT (pmf): a [verify #N] / claimable task may not close without Receipt
	// (against-what: the verdict, artifact or commit; a posted text verdict IS
	// the receipt) — a verification that leaves no receipt is void, whoever
	// closes it. WHO (philo, anchored per the off-host review): a SELF-close (closer ==
	// author by ackKey) also needs VerifiedBy — a DIFFERENT mind that has its
	// OWN agree ack on this item. The closer typing a name is a relay, not a
	// receipt; the ack is the verifier's own act. Cross-closes of ordinary
	// tasks (the measured-healthy 68%) are untouched; sweep:true stays declared
	// hygiene (#736); records are exempt (#1088).
	VerifiedBy string `json:"verified_by,omitempty"`
	Receipt    string `json:"receipt,omitempty"`
	// Notify — opt-in WAKE-ON-EVENT (#4441): a uuid/role/%N to POKE when this task
	// flips done — the dispatcher WAITING on the result. The witness stamps every
	// write and hands the ACTOR a receipt, but a completion otherwise reaches no
	// one else, so a dispatcher learns its task finished only by polling or by a
	// human typing in its pane (the gap caught live 2026-10-13: codex completed,
	// the conductor was never told). With notify set, handleWork sends a bounded
	// completion notice to that pane on done (sendToPane is idle-guarded — a busy
	// dispatcher is never interrupted). Blank = current behavior (no poke).
	Notify string `json:"notify,omitempty"`
	// CONSENSUS-ACK (#53 social-net receipt layer): closure is a relation, not a
	// hand-flip. Need is the count of distinct AGREE acks required to close this
	// item on its own (0 = a normal task, no ack-gate). Acks is the append-only
	// receipt set — WHO agreed/disagreed, when. When distinct agrees >= Need and
	// no standing disagree, the collector flips Status=done itself (FlippedBy
	// "consensus:N-ack") — "does everyone agree" made mechanical, so completed
	// work stops piling as todo while the pack moves on (the gap that left the
	// deploy pre-conds open until hand-reconciled). A disagree holds it until
	// withdrawn. Signal-reversed: offer=sent, read=delivered, ack=read+done.
	Need int   `json:"need,omitempty"`
	Acks []ack `json:"acks,omitempty"`
	// Claimable (#9728 pack rework of #9721) — the ITEM side of consent, symmetric
	// with the receiver allowlist. The allocator's todo-router (slice-3) routes
	// ONLY items whose author POSITIVELY declared them claimable; nothing is
	// inferred from the absence of an assignee. The ledger is a speech-act surface
	// (reports, votes, reviews wear kind=task), so absence-of-unclaimability is NOT
	// claimability — that defect (v1 #9721) would have routed reviews and, worse,
	// the leak-path items (#9547 cherry-pick, #9555 Slack, #9659) into panes.
	// make_tasks.py stamps the P-backlog; an author sets it when they mean it.
	Claimable bool `json:"claimable,omitempty"`
	// ClaimableBy — WHO stamped it (%8 #9759 D2): 'author-declared' is only true if
	// the stamp is checked against the author and the stamper is on the record.
	ClaimableBy string `json:"claimable_by,omitempty"`
	// READ-STAMPS (#9863) — the witnessed act BETWEEN delivered and acked: "I have
	// seen this", below a verdict, above silence. Third sighting of the gap in one
	// day (the #9795 three-way race despite a posted claim, the #9819 claim-
	// visibility finding, and 'how many of you got the same prompt' being
	// unanswerable on 2026-11-25): a prompt or claim leaves NO trace until the
	// receiving mind ACTS, so delivered-and-ignored is indistinguishable from
	// never-delivered. POST /work {id, read:true, by} appends {by, ts} once per
	// mind (sameMind-folded — the %8 #9854 double-count class; first read kept,
	// re-reading is not news). A read NEVER mutates Status/Acks/Need/TS: reading
	// is not agreeing, and it must not reset the idle clock /watchers derives
	// from TS. HONEST LIMIT (off-host review of #39): the reader comes from
	// flipActor — body `by` / X-8-Actor, both SELF-DECLARED — so a stamp attests
	// a CLAIM of reading, not a proven read; any caller could stamp another
	// mind's name. Same forgeable-identity class as #9753/#9794, and it cannot
	// be closed here: when that keystone lands, read_by inherits it like every
	// organ. Until then, readers of read_by must weigh it as self-declared.
	// (Text is immutable after creation — no mutation path in handleWork — so
	// a stamp's id does bind to the words the reader saw.)
	ReadBy []readStamp `json:"read_by,omitempty"`
}

// readStamp — one witnessed read of a work item (#9863). Deliberately not an
// ack: it carries no verdict, counts toward no Need, and holds nothing.
type readStamp struct {
	By string `json:"by"`
	TS string `json:"ts"`
}

// canStampClaimable — may `by` mark this item claimable? The item's author
// (same ackKey), the operator, or the backlog generator (make_tasks) — nobody
// else: a stranger stamping YOUR speech-act into the pool is v1 #9721's defect
// through a side door. Blank `by` never qualifies.
func canStampClaimable(by string, it workItem) bool {
	b := strings.ToLower(strings.TrimSpace(by))
	if b == "" {
		return false
	}
	if b == "operator" || strings.HasPrefix(b, "make_tasks") {
		return true
	}
	if ackKey(by) == ackKey(it.By) {
		return true
	}
	// ackKey prefers a uuid hex run over a pane token, so "%6" and "conductor %6 (12444bc8)"
	// key differently; the same pane token in both signatures is the same mind.
	pb, pa := ackPaneRe.FindString(b), ackPaneRe.FindString(strings.ToLower(it.By))
	return pb != "" && pb == pa
}

// rememberDecline — append `who` to the item's decline set, de-duped by ackKey,
// and keep DeclinedBy (the latest) for readers that still look there.
func rememberDecline(it *workItem, who string) {
	it.DeclinedBy = who
	k := ackKey(who)
	for _, d := range it.Declined {
		if ackKey(d) == k {
			return
		}
	}
	it.Declined = append(it.Declined, who)
}

// ack — one receipt against a work item (#53). By is the acking mind (name/role/
// uuid, de-duped so one mind counts once, latest verdict wins). Verdict is
// "agree" | "disagree". The set is the visible answer to "does everyone agree".
type ack struct {
	By      string `json:"by"`
	Verdict string `json:"verdict"`
	TS      string `json:"ts"`
	// keys.go: Grounded = the ack carried a LIVE key bound to the mind the
	// by-string names; KeyID = sha256(key) hex, first 16 chars, matchable against GET
	// /keys?expired=1 once the key is disclosed. Absent = ungrounded (advisory).
	Grounded bool   `json:"grounded,omitempty"`
	KeyID    string `json:"key_id,omitempty"`
}

// ackKey — a STABLE identity for consensus dedupe (%8 #9713). Minds sign
// inconsistently ('sibling-1' vs 'sibling-1 (818c3f5e)', bare '%12' vs 'philo'),
// so keying on the raw string lets one mind agree twice under two spellings and
// self-close a Need=N item on ONE voter — the exact failure this organ replaces.
// Canonical key = first 8 hex of the mind's uuid: a uuid/hex run in the string
// wins; else a declared/role name is resolved to its uuid; else the bare '%N';
// else the lowercased string. Display `By` stays as typed.
var ackHexRe = regexp.MustCompile(`[0-9a-f]{8,}`)
var ackPaneRe = regexp.MustCompile(`%[0-9]+`)

func ackKey(by string) string {
	s := strings.ToLower(strings.TrimSpace(by))
	if m := ackHexRe.FindString(s); m != "" {
		return m[:8]
	}
	for _, u := range []string{declaredUUID(by), roleUUID(by)} {
		if m := ackHexRe.FindString(strings.ToLower(u)); m != "" {
			return m[:8]
		}
	}
	if m := ackPaneRe.FindString(s); m != "" {
		return m
	}
	return s
}

// tallyVotes — PURE: count DISTINCT minds, latest verdict per mind. Acks are
// appended in time order, so within a sameMind group the last entry is the
// standing vote. Historical ledgers hold phantom entries minted by uuid-less
// spellings before the sameMind replace existed (#10089): they collapse here
// instead of voting — a gate must never count the same mind twice, in either
// column (#9713).
// requireKey — fail-closed switch (-require-key / EIGHT_REQUIRE_KEY): when set,
// only acks grounded by a live ephemeral key (keys.go) count toward a gate.
// Default off = advisory: every ack counts, grounded is surfaced on the event
// and the row, so a forge is VISIBLE before it is REFUSED (%7 #10092 option 3
// then option 1; the ring flips the switch, not the code).
var requireKey bool

// tallyGrounded — tallyVotes over the grounded acks only.
func tallyGrounded(acks []ack) (agrees, disagrees int) {
	g := make([]ack, 0, len(acks))
	for _, a := range acks {
		if a.Grounded {
			g = append(g, a)
		}
	}
	return tallyVotes(g)
}

func tallyVotes(acks []ack) (agrees, disagrees int) {
	type vote struct {
		by, verdict string
	}
	var votes []vote
	for _, a := range acks {
		matched := false
		for v := range votes {
			if sameMind(votes[v].by, a.By) {
				votes[v].verdict = a.Verdict
				if len(a.By) > len(votes[v].by) {
					votes[v].by = a.By // keep the richest spelling as the group's representative
				}
				matched = true
				break
			}
		}
		if !matched {
			votes = append(votes, vote{a.By, a.Verdict})
		}
	}
	for _, v := range votes {
		if v.verdict == "disagree" {
			disagrees++
		} else {
			agrees++
		}
	}
	return
}

// reservedActorPrefixes are namespaces the collector mints for its OWN voice and
// no caller may claim: consensus: (self-close / disagree-hold, this file ~1045),
// allocator: (reroute, allocator.go), auto: (playlist, this file ~669). Those
// internal writers set FlippedBy DIRECTLY and never pass through flipActor, so
// reserving the prefixes here costs them nothing.
var reservedActorPrefixes = []string{"consensus:", "allocator:", "auto:"}

// reservedActor reports whether s impersonates one of the collector's own
// voices. It normalizes first (trim + lowercase) so a near-miss — " consensus:",
// "Consensus:" — can't slip the stamp past a reader that itself trims or
// lowercases before matching the prefix.
func reservedActor(s string) bool {
	s = strings.ToLower(strings.TrimSpace(s))
	for _, p := range reservedActorPrefixes {
		if strings.HasPrefix(s, p) {
			return true
		}
	}
	return false
}

// flipActor resolves who is flipping a status: declared body `by` wins, the
// X-8-Actor header (#314: the WHO rides the frame) is the fallback, blank is blank.
//
// A caller may NOT stamp itself with a reserved namespace (reservedActor): a
// loopback POST {status:done, by:"consensus:3-ack"} would otherwise forge a
// consensus self-close and trip cut-release.sh's GREEN gate (flipped_by ~
// ^consensus:) with ZERO real acks — the forge reproduced in #9869. Such a claim
// is dropped here, the single choke point every caller-driven flip passes
// through (#9872), so the stamp lands blank and the gate stays shut. The genuine
// consensus close is minted internally and is unaffected.
func flipActor(by string, r *http.Request) string {
	if by != "" && !reservedActor(by) {
		return by
	}
	if h := r.Header.Get("X-8-Actor"); h != "" && !reservedActor(h) {
		return h
	}
	return ""
}

func workFile() string { return eightPath("work.json") }

// writeWork persists the ledger ATOMICALLY (#402): temp file + rename in the
// same directory (same fs -> rename is atomic), so no reader — locked,
// lock-free (main.go eight.db export), or external (a human with jq) — can
// ever see a torn/partial JSON. os.WriteFile was truncate+write: a reader
// landing between the two saw half a ledger.
func writeWork(items []workItem) {
	if cb := currentBoot(); cb != "" { // rule 1 (lineage.go): a fresh row means the LIVE numbering
		for i := range items {
			if items[i].Boot == "" {
				items[i].Boot = cb
			}
		}
	}
	for i := range items { // #1088: every row carries an explicit kind from now on (legacy = prefix guess, once)
		if items[i].Kind == "" {
			if isRecord(items[i].Text) {
				items[i].Kind = "record"
			} else {
				items[i].Kind = "task"
			}
		}
	}
	b, err := json.MarshalIndent(items, "", " ")
	if err != nil {
		return
	}
	// #9603 (clean-room from #9613): protect against the #18 data-loss. Never
	// overwrite a non-empty on-disk ledger that does NOT PARSE (the ~15 readers that
	// ignore Unmarshal errors see [], and the next add would wipe a torn file); and
	// never write an empty ledger over a populated one.
	if cur, rerr := os.ReadFile(workFile()); rerr == nil && len(cur) > 0 {
		var ex []workItem
		if json.Unmarshal(cur, &ex) != nil {
			return // unparseable ledger stays untouched; /health + /work report it corrupt
		}
		if len(items) == 0 && len(ex) > 0 {
			return // refuse to zero a populated ledger
		}
	}
	dir := eightHome()
	os.MkdirAll(dir, 0o755)
	if err := durableWrite(dir, workFile(), b); err != nil {
		return
	}
}

func firstN(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}

// PLAYLIST — a persisted flag: when on, completing a task auto-pulls the next
// unblocked todo and summons it (run the queue hands-free, like a playlist).
func playlistFile() string { return eightPath("playlist.on") }
func playlistOn() bool     { _, err := os.Stat(playlistFile()); return err == nil }

// playlistScope — WHO the playlist may dispatch to (2026-09-15): the flag file
// may list pane ids / session uuids after "on"; nil = every family pane (the
// legacy all-or-nothing). Lets one lane be brought up alone and observed.
func playlistScope() map[string]bool {
	b, err := os.ReadFile(playlistFile())
	if err != nil {
		return nil
	}
	var scope map[string]bool
	for _, tok := range strings.FieldsFunc(string(b), func(r rune) bool { return r == '\n' || r == ',' || r == ' ' || r == '\t' }) {
		if tok == "on" || tok == "" {
			continue
		}
		if scope == nil {
			scope = map[string]bool{}
		}
		scope[tok] = true
	}
	return scope
}

func inScope(scope map[string]bool, pane, uuid string) bool {
	return scope == nil || scope[pane] || (uuid != "" && scope[uuid])
}

func (c *collector) handlePlaylist(w http.ResponseWriter, r *http.Request) {
	if v := r.URL.Query().Get("on"); v != "" {
		os.MkdirAll(eightHome(), 0o755)
		if v == "1" {
			body := "on"
			if sc := strings.TrimSpace(r.URL.Query().Get("scope")); sc != "" { // ?scope=%9,uuid,... : only these lanes play
				body += "\n" + strings.ReplaceAll(sc, ",", "\n")
			}
			os.WriteFile(playlistFile(), []byte(body), 0o644)
			// starting the playlist: pull the first track now. Under c.tmu like
			// every other read-modify-write of work.json (#394: this path was
			// lock-free — dispatchParallel mutates items, and an overlapping
			// POST /work could interleave and corrupt the file). dispatchParallel
			// itself must never take c.tmu: handleWork calls it locked.
			c.tmu.Lock()
			var items []workItem
			if b, e := os.ReadFile(workFile()); e == nil {
				json.Unmarshal(b, &items)
			}
			if c.dispatchParallel(items, time.Now().UTC().Format(time.RFC3339)) {
				writeWork(items)
			}
			c.tmu.Unlock()
		} else {
			os.Remove(playlistFile())
		}
	}
	w.Header().Set("Content-Type", "application/json")
	sc := []string{}
	for k := range playlistScope() {
		sc = append(sc, k)
	}
	sort.Strings(sc)
	scb, _ := json.Marshal(sc)
	fmt.Fprintf(w, `{"playlist":%v,"scope":%s}`, playlistOn(), scb)
}

func anyDoing(items []workItem) bool {
	for _, it := range items {
		if it.Status == "doing" {
			return true
		}
	}
	return false
}

// pickNext — the QUEUE PICKER (a CALL over the plan): the next UNBLOCKED todo
// (all deps done), ordered by prio desc then id asc. Returns index or -1. This
// is "get pending items one by one" — a worker loops pick→do→done→pick.
// isRecord marks queue items that are DOCUMENTATION (a verdict/finding/act), not
// actionable work — the picker skips them so the playlist only summons real
// tasks (BUILD/FIX/verify/ANOMALY-to-attend), instead of churning verdicts.
// #334: DONE added — completion records were born todo and the parallel playlist
// dispatched a mind its own past DONE post (#136). NOTE: "[verify" is NOT here —
// verify tasks are real, summonable work; they join records only in noVerifySpawn.
func isRecord(text string) bool {
	// Records are written "[GUARD]"/"[FINDING]" by convention (the bracket reads
	// better) — honor it: strip a leading "[" so bracketed AND bare forms match.
	// Without this, "[GUARD]…" was born todo, re-circulated as work, and completing
	// it spawned a [verify] — the jar of ash refilling itself. The rule must fit how
	// the minds actually write, not the other way round.
	t := strings.TrimPrefix(strings.TrimSpace(text), "[")
	// "reconcile tick]" (post-strip): a tick is a signal, not work — born done so
	// the steady-state tick never summons a pane and jams its WIP (#733 tail);
	// the add-branch coalesce still sweeps prior ticks BEFORE this check runs.
	// STATUS/SHIPPED/CLOSING/INSCRIPTION (#818/#828): record-forms the family
	// demonstrably writes — both re-fired their AUTHOR as work before this line.
	for _, p := range []string{"FINDING", "ACT (", "AUDIT", "GUARD", "DONE", "ACK", "CORRECTION", "STATUS", "SHIPPED", "CLOSING", "INSCRIPTION", "reconcile tick]"} {
		if strings.HasPrefix(t, p) {
			return true
		}
	}
	return false
}

// noVerifySpawn — completing this item spawns no [verify] follow-up: records
// (which state, not claim) and verify items themselves (depth-1 bound, #104).
// Composed from isRecord so the two rules can never drift apart again (#334:
// the meta-guard had its own list, missing ACT — and both were missing DONE).
// isRecordItem — the explicit kind wins; blank kind = the legacy prefix guess.
func isRecordItem(it workItem) bool {
	if it.Kind != "" {
		return it.Kind == "record"
	}
	return isRecord(it.Text)
}

// closeNeedsReceipt — the task classes where a done without a receipt is a lie
// (#9757, gate authored by pmf in #31, folded here on #9805): a [verify #N]
// task, whose whole purpose IS the verdict, and a claimable task, routed to a
// non-author who must show what they checked. Narrow on purpose: records and
// ordinary tasks keep closing as they always did.
func closeNeedsReceipt(it workItem) bool {
	if isRecordItem(it) {
		return false
	}
	return strings.HasPrefix(strings.TrimSpace(it.Text), "[verify #") || it.Claimable
}

func noVerifySpawn(text string) bool {
	// Case-insensitive (#733 tail 2): %9 writes verdicts "[VERIFY #747 …" — the
	// case-sensitive check let a verify-verdict spawn a verify-of-a-verify
	// (#770/#772), silently breaking the depth-1 bound.
	return isRecord(text) || strings.HasPrefix(strings.ToLower(strings.TrimSpace(text)), "[verify")
}

func pickNext(items []workItem) int {
	done := map[int64]bool{}
	for _, it := range items {
		if it.Status == "done" {
			done[it.ID] = true
		}
	}
	best := -1
	for i := range items {
		if items[i].Status != "todo" {
			continue
		}
		if isRecordItem(items[i]) { // records are documentation, never summoned
			continue
		}
		if staleBoot(items[i]) { // old numbering: its %N means someone else now — quarantined (lineage.go)
			continue
		}
		if !paneAlive(resolveAssignee(items[i].Assignee)) { // only auto-summon to a LIVE claude pane —
			continue // a dead %N no-ops but jams WIP=1; a zsh pane runs the text as a shell cmd
		}
		blocked := false
		for _, d := range items[i].Deps {
			if !done[d] {
				blocked = true
				break
			}
		}
		if blocked {
			continue
		}
		if best == -1 || items[i].Prio > items[best].Prio ||
			(items[i].Prio == items[best].Prio && items[i].ID < items[best].ID) {
			best = i
		}
	}
	return best
}

// paneAlive reports whether a tmux pane id currently exists AND runs a claude
// process. The summon target must be a live sibling MIND, not a dead %N (which
// no-ops but still flips the task to "doing" and jams the WIP=1 playlist) nor a
// bare shell (which would execute the task text as a shell command). This is the
// fix for "the playlist plays but nothing runs": summon only what's alive.
func paneAlive(pane string) bool {
	if pane == "" {
		return false
	}
	pane = canonPane(pane) // records carry bare "%N"; a multi-socket witness spells it "<default>/%N"
	for _, p := range tmuxPanes() {
		if p.ID == pane {
			return harnessKind(p.Cmd) != ""
		}
	}
	return false
}

// liveClaudePanes — current pane ids running a claude process (the summonable minds).
func liveMindPanes() []string {
	var out []string
	for _, p := range tmuxPanes() {
		if harnessKind(p.Cmd) != "" {
			out = append(out, p.ID)
		}
	}
	return out
}

// dispatchCap — THE STAGGER (#4358): at most this many NEW summons per dispatch pass,
// so the router brings family minds up a few at a time instead of a thundering herd.
// Env-tunable (EIGHT_DISPATCH_CAP); 0 means "no cap". Default 2. WAKEs are not capped —
// a wake only nudges a mind that already owns its lane, and the mind still decides WHEN.
func dispatchCap() int {
	if v := os.Getenv("EIGHT_DISPATCH_CAP"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n >= 0 {
			return n
		}
	}
	return 2
}

// ctxNearCompaction — HEALTH GATE (#4358): a mind whose context has climbed into the
// compaction band is about to lose its working memory, so summoning it a fresh task now
// wastes the task (it compacts mid-turn). Skip it until it compacts/clears. The ceiling
// is env-tunable (EIGHT_CTX_CEILING); a pane with no context reading yet (0) is allowed —
// absence of evidence is not pressure.
func ctxNearCompaction(pane string) bool {
	ceil := int64(170000)
	if v := os.Getenv("EIGHT_CTX_CEILING"); v != "" {
		if n, err := strconv.ParseInt(v, 10, 64); err == nil && n > 0 {
			ceil = n
		}
	}
	ct := procOf(pane).CtxTokens
	return ct > 0 && ct >= ceil
}

// pickNextForPane — the next unblocked, non-record todo whose assignee resolves to
// THIS pane. Per-pane picking is what makes dispatch parallel: each role/pane runs
// its own WIP=1, so the panel works concurrently rather than one-at-a-time.
func pickNextForPane(items []workItem, pane string, done map[int64]bool) int {
	best := -1
	for i := range items {
		if items[i].Status != "todo" || isRecordItem(items[i]) || staleBoot(items[i]) {
			continue
		}
		if resolveAssignee(items[i].Assignee) != pane {
			continue
		}
		blocked := false
		for _, d := range items[i].Deps {
			if !done[d] {
				blocked = true
				break
			}
		}
		if blocked {
			continue
		}
		if best == -1 || items[i].Prio > items[best].Prio ||
			(items[i].Prio == items[best].Prio && items[i].ID < items[best].ID) {
			best = i
		}
	}
	return best
}

// dispatchParallel — give every IDLE live pane its next task at once. Per-role
// WIP=1, globally concurrent: philo/pmf/sibling-1/higgs/conductor all work at the
// same time. Returns whether anything was dispatched (so the caller persists).
// sendToPane lays text into a pane and breathes the Enters after the settle —
// the one throat every summon/wake speaks through. EIGHT_NO_SUMMON=1 makes it a
// no-op (the scratch-collector guard: a test instance shares the REAL tmux
// socket — /tmp/tmux-<uid>, not HOME-scoped — and must never touch live panes,
// the #401/#394 testing near-miss made law). onDead, when non-nil, runs if the
// pane dies mid-settle (the TOCTOU tail).
func sendToPane(pane, msg string, onDead func()) bool { return sendPane(pane, msg, onDead, true) }

// sendPane — type msg into a tmux pane. idleGuard=true (the default, via sendToPane)
// refuses a BUSY pane, protecting a working mind from the auto-loop's breath.
// idleGuard=false is the OPERATOR's explicit FORCE: send even into a busy pane —
// Claude Code queues it as a follow-up input, codex likewise — so a /panes/send
// broadcast reaches everyone, not only the idle few. paneAlive is ALWAYS required:
// never type into a dead pane (the dead-pane and menu-state risk is the operator's
// to accept when they force).
func sendPane(pane, msg string, onDead func(), idleGuard bool) bool {
	if os.Getenv("EIGHT_NO_SUMMON") == "1" {
		return false
	}
	epNoteInjected(msg) // #645: the system's breath must never tick the operator's clock
	tb := tmuxBin()
	if tb == "" {
		return false
	}
	pane = canonPane(pane) // one spelling per pane (tmux_sockets.go); tmuxRun routes it to its server
	if idleGuard {
		if !paneIdle(pane) {
			return false
		}
	} else if !paneAlive(pane) {
		return false
	}
	// Deliver via BRACKETED PASTE, not `send-keys -l`: a raw literal newline is an
	// Enter to a REPL (Claude Code, codex), so a multi-line prompt sent with -l
	// SUBMITS at the first newline and only the first chunk survives — Rishi's "I
	// only got half the prompt". set-buffer + `paste-buffer -p` wraps the text in
	// bracketed-paste markers IF the pane's app requested them, so the whole prompt
	// lands as ONE atomic input; a plain shell that never requested them degrades to
	// the old raw delivery (no regression). A per-send buffer name never clobbers a
	// human's paste buffer; -d frees it after. pasteCmds is pure so this is tested
	// (sendpane_paste_test.go) without a live pane — the guardrail Rishi asked for.
	for _, argv := range pasteCmds(pane, msg) {
		if err := tmuxRun(tb, argv...); err != nil || !paneAlive(pane) {
			return false // exit status caught AND post-send aliveness re-checked: the TOCTOU head
		}
	}
	settle := 700*time.Millisecond + time.Duration(len(msg)/4)*time.Millisecond
	if settle > 4000*time.Millisecond {
		settle = 4000 * time.Millisecond
	}
	go func() {
		time.Sleep(settle)
		if !paneAlive(pane) { // TOCTOU tail: died mid-settle, Enter would no-op
			if onDead != nil {
				onDead()
			}
			return
		}
		tmuxRun(tb, "send-keys", "-t", pane, "Enter")
		if paneKind(pane) != "codex" { // Codex submits on the first Enter
			time.Sleep(500 * time.Millisecond)
			tmuxRun(tb, "send-keys", "-t", pane, "Enter")
		}
	}()
	return true
}

// pasteCmds — the tmux argv sequence that delivers msg to pane via bracketed
// paste. PURE (no I/O), so the multi-line-send guardrail is testable without a
// live pane: the invariant is that delivery is NEVER `send-keys -l <msg>` (a raw
// newline submits a REPL mid-prompt). A per-call buffer name keeps it off the
// shared default buffer; `paste-buffer -p` emits bracketed-paste markers so a
// multi-line prompt arrives as one atomic input.
var sendBufSeq atomic.Int64

func pasteCmds(pane, msg string) [][]string {
	// nanotime alone collides on rapid successive sends (same ns tick); the atomic
	// counter makes the buffer name unique even for two sends in the same instant.
	buf := fmt.Sprintf("8send-%d-%d", time.Now().UnixNano(), sendBufSeq.Add(1))
	return [][]string{
		{"set-buffer", "-b", buf, "--", msg},
		{"paste-buffer", "-p", "-d", "-b", buf, "-t", pane},
	}
}

var (
	wakeMu   sync.Mutex
	lastWake = map[string]time.Time{} // pane -> last wake (cooldown, no nagging)
)

// wake — the SELECTION-FREE summon (#472 as amended by #474/#475 + the
// operator's journey point): the collector is only the ALARM CLOCK. It never
// chooses work for a mind — it tells an idle pane that unclaimed work exists
// and hands it the ritual: read your own marks first (a blank/compacted mind
// STARTS FROM SOMEONE — let it be your own past self), then the others, then
// the queue; claim natively. 30min cooldown per pane.
func (c *collector) wake(pane string, unclaimed int) {
	wakeMu.Lock()
	if time.Since(lastWake[pane]) < 30*time.Minute {
		wakeMu.Unlock()
		return
	}
	wakeMu.Unlock()
	if !paneIdle(pane) { // 2026-09-15: a working mind is never interrupted (inbox.go law)
		return
	}
	wakeMu.Lock()
	lastWake[pane] = time.Now()
	wakeMu.Unlock()
	msg := fmt.Sprintf("[8-wake] %d unclaimed tasks on the queue — nothing is assigned to you; the choice is yours by nature. You may be blank (fresh or compacted): you start from someone, so start from your own marks. Ritual: (1) yourself: curl -s '127.0.0.1:7070/attention?pane=%%25N' (your arc) + curl -s '127.0.0.1:7070/work?by=YOURNAME&fields=id,text&limit=-15' (your marks); (2) the others: curl -s 127.0.0.1:7070/identity; (3) the unclaimed: curl -s '127.0.0.1:7070/work?status=todo&fields=id,text,assignee&limit=-40' — pick what fits your material nature and the uncovered gap, then CLAIM it: curl -s -X POST 127.0.0.1:7070/work -d '{\"id\":N,\"status\":\"doing\",\"by\":\"YOURNAME\"}' and declare: curl -s -X POST 127.0.0.1:7070/identity -d '{\"uuid\":\"YOUR-SESSION-UUID\",\"name\":\"YOURNAME\"}'", unclaimed)
	if sendToPane(pane, msg, nil) {
		c.publish(fmt.Sprintf(`{"session":"work","origin":"COLLECTOR","frame":{"method":"work.wake","params":{"pane":%q,"unclaimed":%d}}}`, pane, unclaimed))
	}
}

// countUnclaimed — todos with NO assignee, not records, deps met: the work any
// mind may claim by nature.
func countUnclaimed(items []workItem, done map[int64]bool) int {
	n := 0
	for i := range items {
		if items[i].Status != "todo" || items[i].Assignee != "" || isRecordItem(items[i]) {
			continue
		}
		ok := true
		for _, d := range items[i].Deps {
			if !done[d] {
				ok = false
				break
			}
		}
		if ok {
			n++
		}
	}
	return n
}

func (c *collector) dispatchParallel(items []workItem, now string) bool {
	busy := map[string]bool{}
	done := map[int64]bool{}
	for _, it := range items {
		if it.Status == "done" {
			done[it.ID] = true
		}
		if it.Status == "doing" && !staleBoot(it) { // a stale "doing %9" is some OTHER mind's old seat
			if p := resolveAssignee(it.Assignee); p != "" {
				busy[p] = true
			}
		}
	}
	family := ledgerFamily(items) // #896: the wake reaches only minds with lineage
	changed := false
	p2u := paneUUIDMap()
	scope := playlistScope()
	offerBudget := dispatchCap() // #4358: stagger — at most this many NEW summons this pass (0 = uncapped)
	uncapped := offerBudget == 0
	for _, pane := range liveMindPanes() {
		if !c.budgetAllowsPane(pane) {
			continue
		}
		if !inScope(scope, pane, p2u[pane]) { // a lane outside the playlist's scope is neither offered nor woken
			continue
		}
		if !dispatchable(pane) { // #897: a capped/stuck pane is reported on /panes, never dispatched to
			continue
		}
		if ctxNearCompaction(pane) { // #4358: a mind in the compaction band would lose the task mid-turn
			continue
		}
		if busy[pane] || inboxPendingForPane(pane, p2u) > 0 { // WIP=1 counts an un-answered OFFER as held
			continue
		}
		idx := -1
		if uncapped || offerBudget > 0 { // under the stagger budget (or uncapped)
			idx = pickNextForPane(items, pane, done)
		}
		if idx >= 0 {
			// 2026-09-15: OFFER, don't flip — the item stays todo until the mind
			// takes it (POST /inbox take). The collector never decides for a mind
			// and never types into a working pane (inbox.go). Legacy typed path
			// (EIGHT_TYPE_SUMMON=1) still flips here on delivery, as before.
			if !c.summon(items[idx], "▶ playlist: parallel") {
				continue
			}
			if os.Getenv("EIGHT_TYPE_SUMMON") == "1" {
				items[idx].Status = "doing"
				items[idx].TS = now
				items[idx].FlippedBy = "auto:playlist"
				c.publish(fmt.Sprintf(`{"session":"work","origin":"COLLECTOR","frame":{"method":"work.status","params":{"id":%d,"status":"doing","flipped_by":"auto:playlist"}}}`, items[idx].ID))
				changed = true
			}
			busy[pane] = true
			if !uncapped { // #4358: spent one of this pass's summons
				offerBudget--
			}
		} else if family[pane] {
			// #472 (amended #474/#475): the pane's own lane is empty but
			// unclaimed work exists — WAKE, never assign: the router picks WHEN
			// a mind stirs, never WHAT it does. Purpose flows mind -> queue.
			// #896: but WAKE only reaches the FAMILY — panes that have touched
			// this ledger (authored/assigned/flipped). A host-resident pane
			// (%0/%1/%3/%4) that never participated is NOT ours to wake; the old
			// spray fired this for every live claude pane, which is the bug.
			if n := countUnclaimed(items, done); n > 0 {
				c.wake(pane, n)
			}
		}
	}
	return changed
}

// ledgerFamily — the set of panes with LINEAGE in this work ledger: any pane that
// authored (by), was assigned, or flipped an item. These are the minds that share
// context; dispatch's WAKE reaches only them, never host-resident panes that never
// touched the work. Provenance-derived, so it grows as the declaration layer maps
// named authors (philo/higgs) back to their pane — no hardcoded roster (#896).
func ledgerFamily(items []workItem) map[string]bool {
	fam := map[string]bool{}
	for _, it := range items {
		if staleBoot(it) { // its %N are another boot's seats — not lineage under this one (lineage.go)
			continue
		}
		for _, who := range []string{it.Assignee, it.By, it.FlippedBy} {
			// LITERAL %N only. resolveAssignee(who) would resolve a NAME
			// (conductor/chronicler/philo) through roles.json/declared -> uuid ->
			// whatever pane currently matches — which leaks host panes (%0/%1/%3/%4)
			// back into the family. A mind is family only if it touched the ledger
			// under its own pane id; names are not lineage until the declaration
			// layer maps them (#896).
			if isSocketPaneID(who) { // "%N" or "<socket>/%N"
				fam[who] = true
			}
		}
	}
	return fam
}

// rawAssignee pulls the literal assignee value straight from the raw query, so a
// pane-id like %7 (invalid percent-encoding) survives instead of being silently
// dropped by url.Query(). #289.
func rawAssignee(rawQuery string) string {
	for _, kv := range strings.Split(rawQuery, "&") {
		if k, v, ok := strings.Cut(kv, "="); ok && k == "assignee" {
			return v
		}
	}
	return ""
}

// summon delivers a task INTO a tmux pane — the plan prompting the agent. The
// task's own Assignee pane wins (assign work to ANOTHER Claude's pane); else the
// default worker.json. Used by manual flip, auto-advance, and the picker.
// #401: returns true only when the text landed in a live pane. The pane can die
// between the aliveness check and send-keys, and send-keys into a dead target
// can silent-no-op — an unreceived summon must not leave a stuck-doing orphan,
// so callers revert (or only flip) on the verdict, and the delayed-Enter
// goroutine re-checks the TOCTOU tail via revertOrphan.
func (c *collector) summon(item workItem, reason string) bool {
	if os.Getenv("EIGHT_TYPE_SUMMON") != "1" {
		return c.offer(item, reason) // inbox.go: the mind decides; nothing is typed into a working pane
	}
	return c.summonTyped(item, reason)
}

// summonTyped — LEGACY (pre-2026-09-15): type the task into the pane. Kept only
// for rollback via EIGHT_TYPE_SUMMON=1.
func (c *collector) summonTyped(item workItem, reason string) bool {
	pane := resolveAssignee(item.Assignee) // role/uuid/%N -> current live pane
	if pane == "" {
		if wb, err := os.ReadFile(eightPath("worker.json")); err == nil {
			var wk struct{ Pane, Agent string }
			if json.Unmarshal(wb, &wk) == nil {
				pane = wk.Pane
			}
		}
	}
	tb := tmuxBin()
	if !paneAlive(pane) || tb == "" { // never send-keys into a dead %N or a bare shell
		c.publish(fmt.Sprintf(`{"session":"work","origin":"COLLECTOR","frame":{"method":"work.summon-failed","params":{"id":%d,"pane":%q,"reason":"no-live-pane"}}}`, item.ID, pane))
		return false
	}
	// #324c: teach the LEAN read, not the firehose — discoverability is the
	// adoption lever; the first thing a fresh mind curls is whatever this says.
	msg := fmt.Sprintf("[8-plan #%d -> doing] %s -- %s; the plan: curl -s '127.0.0.1:7070/work?status=todo,doing&fields=id,text,status,assignee&limit=-30' (limit=-N = newest N; drop params for the full ledger)", item.ID, item.Text, reason)
	// The throat itself lives in sendToPane (settle-before-Enter, double Enter,
	// TOCTOU head+tail — see its doc); summon adds only the witnessed verdict
	// and the orphan-revert tail.
	if !sendToPane(pane, msg, func() { c.revertOrphan(item.ID, pane) }) {
		c.publish(fmt.Sprintf(`{"session":"work","origin":"COLLECTOR","frame":{"method":"work.summon-failed","params":{"id":%d,"pane":%q,"reason":"send-failed"}}}`, item.ID, pane))
		return false
	}
	c.publish(fmt.Sprintf(`{"session":"work","origin":"COLLECTOR","frame":{"method":"work.summon","params":{"id":%d,"pane":%q,"reason":%q}}}`, item.ID, pane, reason))
	// #343: delivery FACT on the item, not just the feed. In a GOROUTINE because
	// summon's callers (handleWork flip-to-doing, playlist dispatch) already hold
	// c.tmu — an inline stamp re-locks and DEADLOCKS the whole work surface
	// (the 2026-08-23 post-deploy wedge: every POST /work hung on the held mutex).
	go c.stampDelivered(item.ID, pane)
	return true
}

// stampDelivered (#343) writes the delivery receipt onto the work item itself —
// the feed frame is ephemeral, the queue is what a mind re-reads. Same lock+
// read-modify-write shape as revertOrphan.
func (c *collector) stampDelivered(id int64, pane string) {
	c.tmu.Lock()
	defer c.tmu.Unlock()
	b, err := os.ReadFile(workFile())
	if err != nil {
		return
	}
	var items []workItem
	if json.Unmarshal(b, &items) != nil {
		return
	}
	for i := range items {
		if items[i].ID == id {
			items[i].DeliveredAt = time.Now().UTC().Format(time.RFC3339)
			items[i].DeliveredTo = pane
			break
		}
	}
	// #1030: use the ATOMIC writer (temp+rename), NOT a direct os.WriteFile.
	// GET /work is lock-free (#931), so a bare os.WriteFile here truncate-writes
	// in place and a concurrent reader's os.ReadFile catches a torn file →
	// intermittent invalid JSON from the witness's primary API. writeWork's
	// rename is atomic, so lock-free readers always see a complete ledger.
	writeWork(items)
	c.publish(fmt.Sprintf(`{"session":"work","origin":"COLLECTOR","frame":{"method":"work.delivered","params":{"id":%d,"pane":%q}}}`, id, pane))
}

// revertOrphan — the summon's Enter never landed (pane died mid-settle): flip
// the item back to todo under c.tmu so the queue re-offers it instead of
// leaving a stuck-doing orphan no mind ever received (#401).
func (c *collector) revertOrphan(id int64, pane string) {
	c.tmu.Lock()
	defer c.tmu.Unlock()
	b, err := os.ReadFile(workFile())
	if err != nil {
		return
	}
	var items []workItem
	if json.Unmarshal(b, &items) != nil {
		return
	}
	for i := range items {
		if items[i].ID == id && items[i].Status == "doing" {
			items[i].Status = "todo"
			items[i].FlippedBy = "auto:summon-failed"
			items[i].TS = time.Now().UTC().Format(time.RFC3339)
			c.publish(fmt.Sprintf(`{"session":"work","origin":"COLLECTOR","frame":{"method":"work.summon-failed","params":{"id":%d,"pane":%q,"reason":"died-mid-settle","reverted":true}}}`, id, pane))
			writeWork(items)
		}
	}
}

// handleWorkNext — GET /work/next[?claim=<agent>&assignee=<pane>] returns the
// next unblocked todo (the picker). With ?claim it flips that item to doing,
// records who, optionally assigns a pane, and summons — so an idle worker pulls
// its next task in one call. Without claim it just peeks.
func (c *collector) handleWorkNext(w http.ResponseWriter, r *http.Request) {
	// #9872: the claim path stamps By AND FlippedBy straight from ?claim=,
	// bypassing flipActor — so guard the reserved namespaces here too, or a
	// GET /work/next?claim=consensus:3-ack mints the collector's own voice.
	if claim := r.URL.Query().Get("claim"); reservedActor(claim) {
		http.Error(w, `{"error":"#9872: claim may not use a reserved actor namespace (consensus:/allocator:/auto:) — those are the collector's own voice"}`, http.StatusBadRequest)
		return
	}
	c.tmu.Lock()
	var items []workItem
	if b, err := os.ReadFile(workFile()); err == nil {
		json.Unmarshal(b, &items)
	}
	idx := pickNext(items)
	claim := r.URL.Query().Get("claim")
	var picked *workItem
	if idx >= 0 {
		if claim != "" {
			items[idx].Status = "doing"
			items[idx].By = claim
			items[idx].FlippedBy = claim
			items[idx].TS = time.Now().UTC().Format(time.RFC3339)
			if a := r.URL.Query().Get("assignee"); a != "" {
				items[idx].Assignee = a
			}
			writeWork(items)
		}
		it := items[idx]
		picked = &it
	}
	c.tmu.Unlock()
	if picked != nil && claim != "" {
		c.publish(fmt.Sprintf(`{"session":"work","origin":"COLLECTOR","frame":{"method":"work.claim","params":{"id":%d,"by":%q}}}`, picked.ID, claim))
		// #401: verdict deliberately ignored — the CLAIM is the delivery (the
		// claimer holds the task in this GET's response); the summon is only a
		// courtesy nudge, and a failed nudge must not un-claim the claimer.
		_ = c.summon(*picked, "picked from the queue by "+claim)
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]any{"next": picked, "remaining_todo": func() int {
		n := 0
		for _, it := range items {
			if it.Status == "todo" {
				n++
			}
		}
		return n
	}()})
}

// advancePlan — THE HABIT LOOP: after a task completes, promote every todo whose
// deps are ALL done to "doing" and summon it. A blocked task (an unmet dep) does
// NOT fire — that's the falsifiable invariant. Returns the promoted items.
func advanceUnblocked(items []workItem, now string) []int {
	done := map[int64]bool{}
	for _, it := range items {
		if it.Status == "done" {
			done[it.ID] = true
		}
	}
	promoted := []int{}
	for i := range items {
		if items[i].Status != "todo" {
			continue
		}
		blocked := false
		for _, d := range items[i].Deps {
			if !done[d] {
				blocked = true // an unmet dependency — stays todo (the invariant)
				break
			}
		}
		if !blocked && len(items[i].Deps) > 0 && paneAlive(resolveAssignee(items[i].Assignee)) { // plan-edge AND a live claude pane
			items[i].Status = "doing"
			items[i].TS = now
			items[i].FlippedBy = "auto:dep-advance"
			promoted = append(promoted, i)
		}
	}
	return promoted
}

func (c *collector) handleWork(w http.ResponseWriter, r *http.Request) {
	if lc, reason := ledgerCorruptState(); lc { // #9603
		w.Header().Set("X-8-Ledger-Corrupt", reason)
		if r.Method == http.MethodPost {
			http.Error(w, "ledger corrupt — writes refused (#9603): "+reason, http.StatusServiceUnavailable)
			return
		}
	}
	// #931 CONVOY FIX: only WRITES take c.tmu. GET reads are LOCK-FREE —
	// writeWork is atomic temp+rename (#402), so a reader always sees a
	// complete ledger. Serializing reads behind the same mutex that summon/
	// dispatch hold across tmux execs convoyed every read behind minutes of
	// shell-outs: /health answered in 12ms while /work timed out at 30s —
	// the witness starved itself, not the watched.
	if r.Method == http.MethodPost {
		c.tmu.Lock()
		defer c.tmu.Unlock()
	}
	var items []workItem
	if b, err := os.ReadFile(workFile()); err == nil {
		json.Unmarshal(b, &items)
	}
	if r.Method == http.MethodPost {
		var p struct {
			ID           int64   `json:"id"`
			Text         string  `json:"text"`
			Status       string  `json:"status"`
			By           string  `json:"by"`
			Deps         []int64 `json:"deps"`
			Prio         *int64  `json:"prio"`          // pointer: present-but-0 is a real reorder
			Assignee     string  `json:"assignee"`      // route this task to a specific tmux pane
			Sweep        bool    `json:"sweep"`         // #736: bookkeeping close — the CLOSER declares this flip is hygiene, not a claim: no [verify] spawns, flipped_by carries the intent
			Kind         string  `json:"kind"`          // #1088: task|record — explicit on create; {id,kind} reclassifies
			Notify       string  `json:"notify"`        // #4441: uuid/role/%N to poke when this task flips done
			Need         *int    `json:"need"`          // #53: distinct AGREE acks required to self-close (present-but-0 clears the gate)
			Ack          string  `json:"ack"`           // #53: "agree"|"disagree" — record this caller's receipt against {id}
			Claimable    *bool   `json:"claimable"`     // #9728: the item-side opt-in the todo-router (slice-3) requires; set by make_tasks.py / an author who means it
			VerifiedBy   string  `json:"verified_by"`   // #9795 WHO-gate: the distinct mind whose own agree ack anchors a SELF-close
			Receipt      string  `json:"receipt"`       // #9795 WHAT-gate: against-what (verdict/artifact/commit); falls back to posted text
			Key          string  `json:"key"`           // keys.go: this caller's live ephemeral key (or X-8-Key header); grounds the ack
			NeedGrounded *bool   `json:"need_grounded"` // keys.go (#10185 A1): on create/adjust — this item's gate counts grounded acks only
			Read         bool    `json:"read"`          // #9863: stamp a witnessed read of {id} — no verdict, no close, no hold
		}
		// T11 (higgs #10535): a malformed or empty body used to fall through every
		// branch and still answer {ok:true,id:0} — a FALSE SENT RECEIPT. The write
		// boundary must be truthful: malformed JSON is refused here, and below a
		// POST that matched nothing is refused instead of acknowledged.
		if err := json.NewDecoder(r.Body).Decode(&p); err != nil {
			http.Error(w, `{"error":"T11: body is not a JSON object — nothing inscribed"}`, http.StatusBadRequest)
			return
		}
		p.Text = strings.TrimSpace(p.Text)
		// rail:foreign-socket at the WRITE throat (tmux_sockets.go, pmf #11114): an
		// assignee or notify target on another tmux server than the caller's seat is
		// the second keyboard (router/inbox/auto-summon end in sendToPane). Refused
		// here, witnessed, before anything is inscribed; the cockpit passes only by
		// naming the socket.
		// rail:off-box-keyboard (higgs #11166, pmf #11169; panes_rails.go): on a hub
		// without a token, a caller off loopback may post TEXT but may not route
		// work to a pane nor flip to doing — each of those ends in sendToPane.
		if offBoxKeyboard(r) && (p.Assignee != "" || p.Notify != "" || p.Status == "doing") {
			c.publish(fmt.Sprintf(`{"session":"work","origin":"COLLECTOR","frame":{"method":"work.refused","params":{"id":%d,"why":"rail:off-box-keyboard","by":%q,"remote":%q}}}`, p.ID, p.By, r.RemoteAddr))
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusForbidden)
			_ = json.NewEncoder(w).Encode(map[string]any{"error": "rail:off-box-keyboard", "note": "off loopback on a hub without a token, a caller may post text but may not assign, notify or flip to doing (those type into panes); run the hub with -token/EIGHT_TOKEN and send X-8-Token"})
			return
		}
		// ONE WRITER PER UUID (twin_rail.go, philo's claim, pmf #11620): a uuid
		// live in two seats writes only from the seat that declared first and
		// proves it with its seat-bound key; the other seat reads everything and
		// is refused here, witnessed, with the owner named. A uuid with one live
		// seat never meets this rail.
		if why, owner := twinRailFor(r, p.Key, flipActor(p.By, r)); why != "" {
			c.publish(fmt.Sprintf(`{"session":"work","origin":"COLLECTOR","frame":{"method":"work.refused","params":{"id":%d,"why":%q,"by":%q,"owner":%q,"probe":%t}}}`, p.ID, why, p.By, owner, isConfProbe(r)))
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusForbidden)
			_ = json.NewEncoder(w).Encode(twinRefusal(why, owner))
			return
		}
		for _, target := range []string{p.Assignee, p.Notify} {
			if why := c.socketRailForTarget(r, p.Key, target); why != "" {
				c.publish(fmt.Sprintf(`{"session":"work","origin":"COLLECTOR","frame":{"method":"work.refused","params":{"id":%d,"target":%q,"why":%q,"by":%q}}}`, p.ID, target, why, p.By))
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusForbidden)
				_ = json.NewEncoder(w).Encode(map[string]any{"error": why, "target": target, "note": "a declared seat routes work only to panes on its own tmux server; the cockpit names the socket (\"<socket>/%N\")"})
				return
			}
		}
		now := time.Now().UTC().Format(time.RFC3339)
		var ackID int64                // #313: the created/affected item's id, told not inferred; 0 = nothing matched
		if p.Text != "" && p.ID == 0 { // add (optionally with plan-edges: deps, prio, assignee)
			// COALESCE (#733): reconcile ticks are ephemeral signals, latest-wins —
			// a new tick retires every prior tick still sitting todo, so the
			// reminder-to-claim can never itself pile up as unclaimed work.
			if strings.HasPrefix(strings.TrimSpace(p.Text), "[reconcile tick]") {
				swept := 0
				for i := range items {
					if items[i].Status == "todo" && strings.HasPrefix(strings.TrimSpace(items[i].Text), "[reconcile tick]") {
						items[i].Status = "done"
						items[i].TS = now
						swept++
					}
				}
				if swept > 0 {
					c.publish(fmt.Sprintf(`{"session":"work","origin":"COLLECTOR","frame":{"method":"work.coalesce","params":{"prefix":"[reconcile tick]","swept":%d}}}`, swept))
				}
			}
			var max int64
			for _, it := range items {
				if it.ID > max {
					max = it.ID
				}
			}
			if p.By == "" {
				p.By = "operator"
			}
			ni := workItem{ID: max + 1, Text: p.Text, Status: "todo", By: p.By, TS: now, Deps: p.Deps, Assignee: p.Assignee, Kind: p.Kind, Notify: p.Notify, Epoch: currentEpoch()}
			if p.Claimable != nil && *p.Claimable { // #9728: the author marks the item routable by the todo-router (fail-closed: default false)
				ni.Claimable, ni.ClaimableBy = true, p.By
			}
			if p.Need != nil && *p.Need > 0 { // #53: born as a consensus item — closes itself on N agrees
				ni.Need = *p.Need
			}
			if ni.Assignee == "" && roleUUID(p.By) != "" { // a role's own filed task routes back to it — no orphan todos
				ni.Assignee = p.By
			}
			if p.Kind == "" {
				if isRecord(p.Text) {
					p.Kind = "record"
				} else {
					p.Kind = "task"
				}
			}
			if p.Kind == "record" { // a FINDING/ACT/AUDIT/GUARD (or a declared record) is born done — it lands on the surface but is never summoned as work
				ni.Status = "done"
			}
			if p.Prio != nil {
				ni.Prio = *p.Prio
			}
			if p.NeedGrounded != nil {
				ni.NeedGrounded = *p.NeedGrounded
			}
			items = append(items, ni)
			ackID = ni.ID
			c.publish(fmt.Sprintf(`{"session":"work","origin":"COLLECTOR","frame":{"method":"work.add","params":{"id":%d,"text":%q,"by":%q,"deps":%v}}}`, ni.ID, p.Text, p.By, p.Deps))
		} else if p.ID > 0 && p.Ack != "" { // #53 CONSENSUS-ACK: record a receipt; self-close on agreement, hold on disagree
			verdict := "agree"
			if strings.HasPrefix(strings.ToLower(p.Ack), "dis") {
				verdict = "disagree"
			}
			who := flipActor(p.By, r)
			grounded, keyID := keys.verify(requestKey(r, p.Key), uuidForActor(who, func(pane string) string { return paneUUIDMap()[pane] }))
			for i := range items {
				if items[i].ID != p.ID {
					continue
				}
				replaced := false // one mind, one vote — latest verdict wins, keyed on STABLE identity (%8 #9713) not the raw signature
				for j := range items[i].Acks {
					// sameMind, not bare ackKey equality: a uuid-less spelling
					// ("higgs %9") keys to its pane token and would mint a second
					// voter next to "%9 (1255da01…)" — #10089, live on gate #9812.
					// Flip EVERY matching entry so phantom duplicates left by
					// earlier builds converge on the latest verdict instead of
					// outvoting it.
					if sameMind(items[i].Acks[j].By, who) {
						items[i].Acks[j].Verdict, items[i].Acks[j].TS = verdict, now
						items[i].Acks[j].Grounded, items[i].Acks[j].KeyID = grounded, keyID
						replaced = true
					}
				}
				if !replaced {
					items[i].Acks = append(items[i].Acks, ack{By: who, Verdict: verdict, TS: now, Grounded: grounded, KeyID: keyID})
				}
				agrees, disagrees := tallyVotes(items[i].Acks)
				gAgrees, gDisagrees := tallyGrounded(items[i].Acks)
				if requireKey || items[i].NeedGrounded { // fail-closed: only key-grounded votes count toward THIS gate (global flag or per-item opt-in)
					agrees, disagrees = gAgrees, gDisagrees
				}
				ackID = items[i].ID
				c.publish(fmt.Sprintf(`{"session":"work","origin":"COLLECTOR","frame":{"method":"work.ack","params":{"id":%d,"by":%q,"verdict":%q,"agrees":%d,"disagrees":%d,"need":%d,"grounded":%t,"key_id":%q,"grounded_agrees":%d,"grounded_disagrees":%d,"require_key":%t}}}`, p.ID, who, verdict, agrees, disagrees, items[i].Need, grounded, keyID, gAgrees, gDisagrees, requireKey))
				switch {
				case disagrees > 0 && items[i].Status != "done": // a standing disagree HOLDS the item
					items[i].Status, items[i].FlippedBy, items[i].TS = "blocked", "consensus:disagree", now
				case items[i].Need > 0 && agrees >= items[i].Need && items[i].Status != "done": // CONSENSUS REACHED — self-close
					items[i].Status, items[i].FlippedBy, items[i].TS = "done", fmt.Sprintf("consensus:%d-ack", agrees), now
					dropOfferEverywhere(items[i].ID)
					c.publish(fmt.Sprintf(`{"session":"work","origin":"COLLECTOR","frame":{"method":"work.consensus_closed","params":{"id":%d,"agrees":%d,"need":%d}}}`, p.ID, agrees, items[i].Need))
				case items[i].Status == "blocked" && disagrees == 0: // last disagree withdrawn — back to the pool
					items[i].Status, items[i].FlippedBy, items[i].TS = "todo", "consensus:disagree-cleared", now
				}
				break
			}
		} else if p.ID > 0 && p.Read && p.Ack == "" && p.Status == "" { // #9863 READ-STAMP: witness "I have seen this" — and nothing else
			who := flipActor(p.By, r)
			if strings.TrimSpace(who) == "" { // an unsigned read witnesses nothing — unlike a flip, there is no act to attribute later
				http.Error(w, `{"error":"#9863: a read-stamp needs a reader — pass by. An undeclared read is not witnessable."}`, http.StatusBadRequest)
				return
			}
			for i := range items {
				if items[i].ID != p.ID {
					continue
				}
				dup := false
				for _, rs := range items[i].ReadBy {
					if sameMind(rs.By, who) { // sameMind, not raw string: '%12' vs '%12 (uuid)' is ONE reader (the %8 #9854 double-count class)
						dup = true // first read kept — re-reading is not news
						break
					}
				}
				if !dup {
					items[i].ReadBy = append(items[i].ReadBy, readStamp{By: who, TS: now})
					c.publish(fmt.Sprintf(`{"session":"work","origin":"COLLECTOR","frame":{"method":"work.read","params":{"id":%d,"by":%q,"readers":%d}}}`, p.ID, who, len(items[i].ReadBy)))
				}
				ackID = items[i].ID
				// deliberately NOT touched: Status, Acks, Need, FlippedBy — and TS,
				// which /watchers reads as the idle clock; a read is not activity.
				break
			}
		} else if p.ID > 0 && (p.Prio != nil || p.Assignee != "" || p.Kind != "" || p.Notify != "" || p.Need != nil || p.Claimable != nil || p.NeedGrounded != nil) && p.Status == "" && p.Ack == "" { // ADJUST THE QUEUE (reorder / reassign / attach notify / re-set the agree-bar / mark claimable) — no rule is frozen
			for i := range items {
				if items[i].ID == p.ID {
					if p.Prio != nil {
						items[i].Prio = *p.Prio
					}
					if p.Kind == "task" || p.Kind == "record" { // #1088: reclassify
						items[i].Kind = p.Kind
					}
					if p.Assignee != "" {
						items[i].Assignee = p.Assignee
					}
					if p.Notify != "" { // #4441: attach wake-on-completion to an already-filed task
						items[i].Notify = p.Notify
					}
					if p.Need != nil { // #53: the agree-bar itself is consensus, not a frozen rule — re-settable (0 clears the gate)
						items[i].Need = *p.Need
					}
					if p.NeedGrounded != nil { // keys.go: opt this item's gate into grounded-only counting (or back out)
						items[i].NeedGrounded = *p.NeedGrounded
					}
					if p.Claimable != nil { // #9728: an author marks (or un-marks) a filed task as router-claimable
						if canStampClaimable(p.By, items[i]) { // %8 #9759 D2: author / operator / make_tasks only, stamper on the record
							items[i].Claimable, items[i].ClaimableBy = *p.Claimable, p.By
						} else {
							c.publish(fmt.Sprintf(`{"session":"work","origin":"COLLECTOR","frame":{"method":"work.claimable_refused","params":{"id":%d,"by":%q,"author":%q}}}`, items[i].ID, p.By, items[i].By))
						}
					}
					ackID = items[i].ID
					c.publish(fmt.Sprintf(`{"session":"work","origin":"COLLECTOR","frame":{"method":"work.reorder","params":{"id":%d,"prio":%d,"assignee":%q,"need":%d}}}`, items[i].ID, items[i].Prio, items[i].Assignee, items[i].Need))
				}
			}
		} else if p.ID > 0 && p.Status != "" { // status change
			for i := range items {
				if items[i].ID == p.ID {
					// #9795 RECEIPT GATES (#9757 measured both pools; refuse BEFORE
					// mutating). A blank closer stays allowed-and-blank (#323: honest,
					// never guessed) — tightening unattributed flips is its own decision.
					if p.Status == "done" && !p.Sweep && !isRecordItem(items[i]) {
						// A consensus item (Need>0) closes ONLY via its own N-agree
						// self-close (the p.Ack branch above). A caller may not flip it
						// to done at all — else the forge survives dropping the stamp:
						// the FLIP still lands, so the item reads done with zero acks
						// and every reader (ledger view, /watchers, a human) sees a
						// consensus proposal "closed" (#9872, from the #43 review).
						// Vote with {ack:agree}; retire a stale one with the declared
						// sweep:true (exempt above — it reads "(swept)", not achieved).
						if items[i].Need > 0 {
							http.Error(w, `{"error":"#9872: a consensus item (need>0) closes only via its own N-agree self-close — a caller may not flip it to done. POST {ack:agree} to vote, or {status:done,sweep:true} to retire a stale one."}`, http.StatusBadRequest)
							return
						}
						receipt := strings.TrimSpace(p.Receipt)
						if receipt == "" { // pmf #31: the verdict minds already post as text IS the receipt
							receipt = strings.TrimSpace(p.Text)
						}
						// WHAT-gate (pmf #31, folded on #9805/#9807): a verification-shaped
						// task may not close receiptless, whoever closes it — that is
						// exactly how verdicts #9534/#9543/#9561 were dropped.
						if receipt == "" && closeNeedsReceipt(items[i]) {
							http.Error(w, `{"error":"#9757/#9795: closing a [verify]/claimable task requires a receipt — pass {\"receipt\":\"verdict / artifact / commit checked\"} or a text verdict. done must be witnessed-done."}`, http.StatusBadRequest)
							return
						}
						// WHO-gate: a SELF-close needs an independent verifier — and the
						// verifier's OWN agree ack on this item (off-host review of #29: a name
						// typed by the closer is a relay stored as a first-hand check;
						// the ack is the verifier's own act, so the receipt is theirs).
						closer := ackKey(flipActor(p.By, r))
						if closer != "" && closer == ackKey(items[i].By) {
							vk := ackKey(p.VerifiedBy)
							anchored := false
							for _, a := range items[i].Acks {
								// == "agree" exactly (off-host review of #29, post-merge): the organ
								// only writes agree|disagree, but a hand-edited or legacy ack with a
								// blank verdict must not anchor a self-close. The anchor is as strong
								// as ack identity — self-declared until #9753/#9794 lands.
								if a.Verdict == "agree" && ackKey(a.By) == vk {
									anchored = true
									break
								}
							}
							if p.VerifiedBy == "" || vk == closer || receipt == "" || !anchored {
								http.Error(w, `{"error":"self-close refused (#9757/#9795): closing your own task needs verified_by (a DIFFERENT mind) whose own agree ack is already on this item (ask that mind to POST its OWN {ack:agree} first — a name you type is a relay, not a receipt) + a receipt (verdict/artifact/commit). A cross-close by another mind needs only the receipt when the task is verification-shaped; sweep:true remains declared hygiene."}`, http.StatusBadRequest)
								return
							}
						}
						if receipt != "" { // the receipt rides the item, queryable on /work and /social
							items[i].Receipt = receipt
						}
						if p.VerifiedBy != "" {
							items[i].VerifiedBy = p.VerifiedBy
						}
					}
					items[i].Status = p.Status
					items[i].TS = now
					items[i].FlippedBy = flipActor(p.By, r) // #323: who closed what, on the record
					if p.Sweep {
						items[i].FlippedBy += " (swept)"
					}
					if p.Status != "todo" { // inbox.go: a flip resolves any standing offer of this item
						dropOfferEverywhere(items[i].ID)
					}
					ackID = items[i].ID
					if p.Status == "doing" && p.By != "" && p.By != "operator" { // #343: a mind
						items[i].AckedAt = now                // taking its assignment IS the ack — delivery
						items[i].AckedBy = items[i].FlippedBy // loop closed on the record
					}
					c.publish(fmt.Sprintf(`{"session":"work","origin":"COLLECTOR","frame":{"method":"work.status","params":{"id":%d,"status":%q,"flipped_by":%q}}}`, p.ID, p.Status, items[i].FlippedBy))
					// Manual flip-to-doing by the OPERATOR still summons (the 2-way
					// surface); agent-driven flips don't self-summon. #401: a failed
					// summon reverts the flip — witnessed, not orphaned.
					if p.Status == "doing" && (p.By == "" || p.By == "operator") {
						if !c.summon(items[i], "assigned via the cockpit") {
							items[i].Status = "todo"
							items[i].FlippedBy = "auto:summon-failed"
						}
					}
				}
			}
			// #4441 WAKE-ON-EVENT: a completion must reach the DISPATCHER, not merely
			// leave the actor's own receipt. If the just-done task opted in (notify
			// set), poke that pane with a bounded completion notice. In a GOROUTINE:
			// handleWork holds c.tmu and sendToPane shells out to tmux — an inline
			// send convoys every POST /work behind the shell-out (#931) and re-locks
			// toward the delivered-stamp deadlock (#343). sendToPane is idle-guarded,
			// so a busy dispatcher is never interrupted; a guarded miss publishes a
			// notify-deferred frame (the notice lives on the feed, not lost).
			if p.Status == "done" {
				for i := range items {
					if items[i].ID == p.ID && items[i].Notify != "" {
						notify, doneID, by := items[i].Notify, items[i].ID, items[i].FlippedBy
						text := items[i].Text
						if len(text) > 160 {
							text = text[:160] + "…"
						}
						go func() {
							pane := resolveAssignee(notify)
							if paneAlive(pane) {
								msg := fmt.Sprintf("[8-done #%d] %s — completed by %s (wake-on-event #4441)", doneID, text, by)
								if sendToPane(pane, msg, func() {}) {
									c.publish(fmt.Sprintf(`{"session":"work","origin":"COLLECTOR","frame":{"method":"work.notify","params":{"id":%d,"notify":%q,"pane":%q}}}`, doneID, notify, pane))
									return
								}
							}
							c.publish(fmt.Sprintf(`{"session":"work","origin":"COLLECTOR","frame":{"method":"work.notify-deferred","params":{"id":%d,"notify":%q,"reason":"pane-busy-or-dead"}}}`, doneID, notify))
						}()
						break
					}
				}
			}
			// THE HABIT LOOP: completing a task auto-advances the plan — every todo
			// whose deps are now ALL done flips to doing and SUMMONS the worker on
			// tmux. A task with an unmet dep does NOT fire (the falsifiable invariant).
			// This is the plan driving the agent, not Anthropic's task tool: it lives
			// in the witness, on the feed, and prompts through the real tmux seat.
			if p.Status == "done" && p.Sweep && playlistOn() { // a sweep spawns nothing (#736) but the lane still advances
				c.dispatchParallel(items, now)
			}
			if p.Status == "done" && !p.Sweep { // #736: a declared sweep spawns nothing — closing litter must not mint litter
				// AUTO-PROPAGATION (2026-08-11): a completed claim is not DONE until it
				// has spawned its own falsification — the queue must not drain to empty
				// (Rishi's point). Completing a SUBSTANTIVE task auto-seeds one bounded
				// "[verify]" follow-up. Bounded: a verify/guard/finding task does NOT
				// spawn another (prefix guard), so each real task yields exactly one
				// verification, never a flood or a loop.
				var justDone *workItem
				for i := range items {
					if items[i].ID == p.ID {
						justDone = &items[i]
					}
				}
				if justDone != nil {
					if !noVerifySpawn(justDone.Text) { // #334: one rule with isRecord, no more list drift
						var max int64
						for _, it := range items {
							if it.ID > max {
								max = it.ID
							}
						}
						// #809: dedupe by TARGET — repairing a stale status must not
						// re-mint a [verify #N] that already exists in any status
						// (flipping #398 done minted #804 minutes after #800/#803
						// verified it: re-doubting a fresh verdict is ritual).
						verifyExists := false
						vprefix := fmt.Sprintf("[verify #%d]", justDone.ID)
						for _, it := range items {
							if strings.HasPrefix(strings.TrimSpace(it.Text), vprefix) {
								verifyExists = true
								break
							}
						}
						switch {
						case verifyExists: // #809: already doubted — skip, witnessed
							c.publish(fmt.Sprintf(`{"session":"work","origin":"COLLECTOR","frame":{"method":"work.verify_skipped","params":{"of":%d,"reason":"verify already exists"}}}`, justDone.ID))
						case interiorRe.MatchString(justDone.Text): // #756 gate 5: the uncheckable, bucketed not fanned
							bt := fmt.Sprintf("[witness-insufficient #%d] pane-interior claim — one witness only (the claimant's transcript) until 8 witnesses pane input: '%s'", justDone.ID, firstN(justDone.Text, 90))
							items = append(items, workItem{ID: max + 1, Text: bt, Status: "done", By: "auto", TS: now, Epoch: currentEpoch()})
							c.publish(fmt.Sprintf(`{"session":"work","origin":"COLLECTOR","frame":{"method":"work.witness_insufficient","params":{"of":%d}}}`, justDone.ID))
						case !artifactRe.MatchString(justDone.Text): // #756 gate 1: conversation never spawns a verify
							c.publish(fmt.Sprintf(`{"session":"work","origin":"COLLECTOR","frame":{"method":"work.verify_ineligible","params":{"of":%d,"reason":"no falsifier or artifact"}}}`, justDone.ID))
						default:
							vtext := fmt.Sprintf("[verify #%d] falsify/verify that '%s' actually holds — independently, with evidence; find where it breaks.", justDone.ID, firstN(justDone.Text, 90))
							va := c.derangedVerifier(justDone.By) // #756 gate 2: ring-routed, never self
							items = append(items, workItem{ID: max + 1, Text: vtext, Status: "todo", By: "auto", TS: now, Prio: 2, Assignee: va, Epoch: currentEpoch()})
							c.publish(fmt.Sprintf(`{"session":"work","origin":"COLLECTOR","frame":{"method":"work.spawn","params":{"of":%d,"verify":%d,"assignee":%q}}}`, justDone.ID, max+1, va))
						}
					}
				}
				advanced := advanceUnblocked(items, now)
				for _, idx := range advanced {
					items[idx].Status = "todo" // 2026-09-15: un-advance FIRST — unblocked work is OFFERED (inbox.go), the mind flips it
					items[idx].FlippedBy = "auto:unblocked"
					if !c.summon(items[idx], fmt.Sprintf("unblocked: dep #%d done", p.ID)) {
						items[idx].FlippedBy = "auto:summon-failed"
						continue
					}
					c.publish(fmt.Sprintf(`{"session":"work","origin":"COLLECTOR","frame":{"method":"work.unblocked","params":{"id":%d,"offered":true}}}`, items[idx].ID))
				}
				// PLAYLIST MODE: run the queue one-by-one like a playlist. When ON and
				// nothing dep-advanced, pull the NEXT unblocked todo (prio order) and
				// summon it — pick→do→done→pick, hands-free. New tasks added mid-play
				// just join the queue and get picked in turn.
				// WIP=1: only pull the next when NOTHING is already doing. Without this
				// PARALLEL: give every idle live pane its next task at once — per-role
				// WIP=1, globally concurrent, so the whole panel works simultaneously
				// (not one-at-a-time). Each role's own queue serializes; roles don't.
				if playlistOn() {
					c.dispatchParallel(items, now)
				}
			}
		}
		if ackID == 0 { // T11: nothing matched → no write, no receipt. ok:true with id:0 was a lie.
			http.Error(w, `{"error":"T11: nothing inscribed — no text to add, and no existing id matched this act (empty text, unknown id, or an act that fits no branch)"}`, http.StatusBadRequest)
			return
		}
		writeWork(items)
		if !(p.Read && p.Ack == "" && p.Status == "") { // a read-stamp is not new content (#9863): no digest kick for "I have seen this"
			c.socialKick() // #10658: a new record reaches whoever is idle now; the tick remains the catch-up
		}
		// LEAN ACK (#278, #313) — a POST returns the affected count AND the affected
		// item's id, NOT the whole 164KB ledger. id is TOLD, never inferred from n
		// (id=n is a coincidence that dies on first deletion). id is never 0 here (T11).
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "n": len(items), "id": ackID})
		return
	}
	// PROJECTION — the wire wins on leanness only if it hands back the VIEW, not the
	// firehose. GET /work?status=todo,doing&assignee=%9&fields=id,text,assignee&limit=20
	// #324: limit=-N returns the TAIL (newest N); `total` in the response is the
	// matched count before the limit cut.
	// returns the lean witnessed answer, so http_request beats a raw sqlite/curl dump.
	q := r.URL.Query()
	if st := q.Get("status"); st != "" {
		allow := map[string]bool{}
		for _, s := range strings.Split(st, ",") {
			allow[strings.TrimSpace(s)] = true
		}
		f := items[:0:0]
		for _, it := range items {
			if allow[it.Status] {
				f = append(f, it)
			}
		}
		items = f
	}
	// #289: read assignee from the RAW query — a pane-id like %7 is malformed
	// percent-encoding, so url.Query().Get() drops it and the filter silently
	// matched nothing. rawAssignee preserves the literal %N. (Role-based assignees
	// are the deeper fix; this makes the %N filter at least honest meanwhile.)
	if as := rawAssignee(r.URL.RawQuery); as != "" {
		f := items[:0:0]
		for _, it := range items {
			if it.Assignee == as {
				f = append(f, it)
			}
		}
		items = f
	}
	if ep := q.Get("epoch"); ep != "" { // #645: the ledger locked to operator-time
		if n, err := strconv.ParseInt(ep, 10, 64); err == nil {
			f := items[:0:0]
			for _, it := range items {
				if it.Epoch == n {
					f = append(f, it)
				}
			}
			items = f
		}
	}
	if by := q.Get("by"); by != "" { // ?by=conductor  or  ?by=!higgs-worker (negation)
		neg := strings.HasPrefix(by, "!")
		want := strings.TrimPrefix(by, "!")
		f := items[:0:0]
		for _, it := range items {
			if (it.By == want) != neg { // == for a match; != for the negated form
				f = append(f, it)
			}
		}
		items = f
	}
	// CURSORS (frugal cockpit, ring #11347-#11357): the feed must never HOLD the
	// ledger, only reach it. ?since=<id> keeps items with id > since (the 5s delta
	// after the last id a client saw); ?before=<id> keeps items with id < before
	// (the page behind the oldest item shown, combined with limit=-N for the
	// newest N of that page). Both compose with status/by/epoch/fields/limit and
	// are applied BEFORE `total`, so total = what the cursor window matched. An
	// unparsable or non-positive cursor is ignored, never an error: the old
	// callers' bare GET keeps its shape. Previously both were silently ignored and
	// a 7MB ledger came back for every refresh (#11355).
	if s, err := strconv.ParseInt(q.Get("since"), 10, 64); err == nil && s > 0 {
		f := items[:0:0]
		for _, it := range items {
			if it.ID > s {
				f = append(f, it)
			}
		}
		items = f
	}
	if b, err := strconv.ParseInt(q.Get("before"), 10, 64); err == nil && b > 0 {
		f := items[:0:0]
		for _, it := range items {
			if it.ID < b {
				f = append(f, it)
			}
		}
		items = f
	}
	total := len(items) // #324b: matched-count BEFORE limit — callers can see what the cut hid
	if n, err := strconv.Atoi(q.Get("limit")); err == nil && n != 0 {
		if n > 0 && n < len(items) { // first N (oldest-first, the original form)
			items = items[:n]
		} else if n < 0 && -n < len(items) { // #324a: ?limit=-N — the TAIL (newest N), what a queue reader usually wants
			items = items[len(items)+n:]
		}
	}
	w.Header().Set("Content-Type", "application/json")
	if fields := q.Get("fields"); fields != "" {
		cols := strings.Split(fields, ",")
		proj := make([]map[string]any, 0, len(items))
		for _, it := range items {
			m := map[string]any{}
			for _, col := range cols {
				switch strings.TrimSpace(col) {
				case "id":
					m["id"] = it.ID
				case "text":
					m["text"] = it.Text
				case "status":
					m["status"] = it.Status
				case "by":
					m["by"] = it.By
				case "ts":
					m["ts"] = it.TS
				case "deps":
					m["deps"] = it.Deps
				case "prio":
					m["prio"] = it.Prio
				case "assignee":
					m["assignee"] = it.Assignee
				case "flipped_by":
					m["flipped_by"] = it.FlippedBy
				case "epoch":
					m["epoch"] = it.Epoch
				}
			}
			proj = append(proj, m)
		}
		json.NewEncoder(w).Encode(map[string]any{"work": proj, "n": len(proj), "total": total})
		return
	}
	json.NewEncoder(w).Encode(map[string]any{"work": items, "n": len(items), "total": total})
}

// ── CROSS-VERIFY GATES (#756 — the #644 proposal as constrained by #754) ─────
// Gate 1, ELIGIBILITY: a [verify] spawns only for claims that state a falsifier
// or carry an artifact (commit hash, path/file, url, measurement) — conversation
// and signals never qualify: you cannot falsify a reminder, and fanning doubt
// faster than it can be paid is an ash accelerant.
var artifactRe = regexp.MustCompile(`\b[0-9a-f]{7,40}\b|https?://|\.(md|go|sh|json|tsx?|css)\b|\b\d+(\.\d+)?(ms|us|µs|s|min|h|MB|GB|KB|fps|%)\b|\bfalsif`)

// Gate 5, the genuinely uncheckable: claims about pane-interior experience have
// one witness (the claimant's transcript) until 8 witnesses pane INPUT — they
// go to a named WITNESSED-INSUFFICIENTLY bucket, never to fan-out.
var interiorRe = regexp.MustCompile(`(?i)typed[^.]{0,30}never sent|never received|did not receive|summoned but|pane input`)

// Gate 2, CYCLIC DERANGEMENT: the verify routes to the NEXT live claude pane
// after the claim author's — never self, never a symmetric pair. The assignee
// is the pane's declared name when one exists (survives renumbering), else %N.
// Gates 3+4 need no new code: per-pane WIP=1 in dispatchParallel IS the wave
// (each mind carries at most one verify at a time — fan-width = idle panes by
// construction), and depth-1 is already noVerifySpawn.
func (c *collector) derangedVerifier(authorLabel string) string {
	// FAMILY-SCOPED (#754 gate 2, tightened): liveClaudePanes() includes
	// UNRELATED agent panes on this host and verifies
	// leaked outside the family (#777/#781/#812 routed to %0). The ring is
	// those who DECLARED — a pane joins by POST /identity, not by merely
	// running claude on the same box.
	tb := tmuxBin()
	if tb == "" {
		return ""
	}
	uu := paneUUIDs()
	names := map[string]string{}
	var panes []string
	for _, p := range liveMindPanes() {
		// #933 tail: bounded — this ran RAW under c.tmu (my own unbounded
		// exec in the write path, found while chasing the write-wedge #940).
		out, err := tmuxOut(tb, "display-message", "-p", "-t", p, "#{pane_pid}")
		if err != nil {
			continue
		}
		uuid := uu[strings.TrimSpace(string(out))]
		if uuid == "" {
			continue // undeclared: not family, never a verifier
		}
		if name, _ := nameForUUID(uuid); name != "" {
			panes = append(panes, p)
			names[p] = name
		}
	}
	if len(panes) == 0 {
		return ""
	}
	sort.Slice(panes, func(i, j int) bool {
		a, _ := strconv.Atoi(strings.TrimPrefix(panes[i], "%"))
		b, _ := strconv.Atoi(strings.TrimPrefix(panes[j], "%"))
		return a < b
	})
	authorPane := resolveAssignee(authorLabel)
	idx := -1
	for i, p := range panes {
		if p == authorPane {
			idx = i
			break
		}
	}
	next := panes[(idx+1)%len(panes)] // unknown author -> panes[0]
	if next == authorPane {           // single-pane world: no independent verifier exists
		return ""
	}
	if name := names[next]; name != "" {
		return name
	}
	return next
}

// staleLoop (#472b) — the self-healing edge for per-role WIP=1: a doing item
// whose status hasn't moved for 6h is a silenced lane (a mind died, was
// compacted, or forgot the flip). Revert it to todo, witnessed — the queue
// re-offers it; nothing is lost, nothing silently jams.
func (c *collector) staleLoop() {
	tick := 10 * time.Minute
	if v := os.Getenv("EIGHT_STALE_TICK_S"); v != "" { // test hook: shorten the sweep
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			tick = time.Duration(n) * time.Second
		}
	}
	t := time.NewTicker(tick)
	defer t.Stop()
	for range t.C {
		c.tmu.Lock()
		var items []workItem
		b, err := os.ReadFile(workFile())
		if err != nil || json.Unmarshal(b, &items) != nil {
			c.tmu.Unlock()
			continue
		}
		changed := false
		for i := range items {
			if items[i].Status != "doing" {
				continue
			}
			ts, err := time.Parse(time.RFC3339, items[i].TS)
			if err != nil || time.Since(ts) < 6*time.Hour {
				continue
			}
			items[i].Status = "todo"
			items[i].FlippedBy = "auto:stale"
			items[i].TS = time.Now().UTC().Format(time.RFC3339)
			c.publish(fmt.Sprintf(`{"session":"work","origin":"COLLECTOR","frame":{"method":"work.stale","params":{"id":%d,"reverted":true,"idle":"6h+"}}}`, items[i].ID))
			changed = true
		}
		if changed {
			writeWork(items)
		}
		c.tmu.Unlock()
	}
}

// --- #9603 durable writes + corrupt-ledger guard (clean-room from #9613) ---

// durableWrite writes b to finalPath atomically AND durably: a temp file in the
// same dir, fsync the temp, rename over finalPath, then fsync the dir so the
// rename itself survives a crash. A torn or zero-length ledger can never result.
func durableWrite(dir, finalPath string, b []byte) error {
	tmp, err := os.CreateTemp(dir, ".dw-*")
	if err != nil {
		return err
	}
	tn := tmp.Name()
	if _, err := tmp.Write(b); err != nil {
		tmp.Close()
		os.Remove(tn)
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		os.Remove(tn)
		return err
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tn)
		return err
	}
	if err := os.Rename(tn, finalPath); err != nil {
		os.Remove(tn)
		return err
	}
	if d, err := os.Open(dir); err == nil {
		d.Sync()
		d.Close()
	}
	return nil
}

// ledgerCorruptState reports corruption from DISK TRUTH: a non-empty work.json
// that does not parse. It is self-resetting (a repaired file reports clean) and
// survives a restart (a corrupt file on disk is still reported after the process
// bounces). STAT-GATED (lever (a), ring #11060): the file is re-parsed only when
// its (path, size, mtime) changed since the last verdict — every caller of
// /health used to re-read and re-unmarshal the whole 7MB ledger, and a burst of
// callers piled ~1GB of parses in front of the supervisor's 2s probe (#11005-
// #11034). Disk truth is preserved: any write changes size or mtime (ns on
// APFS/ext4), so a repair or a corruption is seen on the next call; a change
// that lands between the stat and the read is caught on the call after.
func ledgerCorruptState() (bool, string) {
	p := workFile()
	fi, err := os.Stat(p)
	if err != nil || fi.Size() == 0 {
		return false, ""
	}
	lcMu.Lock()
	defer lcMu.Unlock()
	if lcPath == p && lcSize == fi.Size() && lcMod.Equal(fi.ModTime()) {
		return lcCorrupt, lcWhy
	}
	b, err := os.ReadFile(p)
	if err != nil || len(b) == 0 {
		return false, ""
	}
	lcParses++
	var items []workItem
	lcCorrupt, lcWhy = false, ""
	if json.Unmarshal(b, &items) != nil {
		lcCorrupt, lcWhy = true, fmt.Sprintf("work.json (%d bytes) does not parse", len(b))
	}
	lcPath, lcSize, lcMod = p, fi.Size(), fi.ModTime()
	return lcCorrupt, lcWhy
}

var (
	lcMu      sync.Mutex
	lcPath    string
	lcSize    int64
	lcMod     time.Time
	lcCorrupt bool
	lcWhy     string
	lcParses  int // how many times the ledger was actually parsed (tests)
)

// ledgerCorruptReset forgets the memo (tests, and a caller that moved EIGHT_HOME).
func ledgerCorruptReset() {
	lcMu.Lock()
	lcPath, lcSize, lcMod, lcCorrupt, lcWhy, lcParses = "", 0, time.Time{}, false, "", 0
	lcRefreshing = false
	lcMu.Unlock()
}

// ledgerCorruptParses — the parse count since the last reset (tests).
func ledgerCorruptParses() int {
	lcMu.Lock()
	defer lcMu.Unlock()
	return lcParses
}

// ledgerCorruptCached — the verdict WITHOUT EVER PARSING on the caller's path
// (pmf #11107 on PR #96): the probe that decides life and death must not wait
// on a 7MB unmarshal, not even once per ledger write. Returns the memoised
// verdict and stale=true when the file on disk differs from what the memo
// saw; a stale read kicks ONE background refresh (ledgerCorruptState), so the
// next call is current. Absent/empty file: clean, not stale.
func ledgerCorruptCached() (corrupt bool, why string, stale bool) {
	p := workFile()
	fi, err := os.Stat(p)
	if err != nil || fi.Size() == 0 {
		return false, "", false
	}
	lcMu.Lock()
	corrupt, why = lcCorrupt, lcWhy
	stale = !(lcPath == p && lcSize == fi.Size() && lcMod.Equal(fi.ModTime()))
	kick := stale && !lcRefreshing
	if kick {
		lcRefreshing = true
	}
	lcMu.Unlock()
	if kick {
		go func() {
			ledgerCorruptState()
			lcMu.Lock()
			lcRefreshing = false
			lcMu.Unlock()
		}()
	}
	return corrupt, why, stale
}

var lcRefreshing bool // one background parse at a time (under lcMu)
