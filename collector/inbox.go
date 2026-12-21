package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
)

// ── INBOX — the mind decides; the collector never types into a working pane ──
// Until 2026-09-15 a summon was `tmux send-keys` of the task text into the
// pane's TUI: it interrupted whatever the mind was doing, raced its death
// (TOCTOU), ran as a shell command in a zsh pane, and "delivered" meant "typed"
// (#131 typed-but-never-sent). The operator's law: while a pane is working, it
// is THAT mind which decides what is best. So:
//   - a summon is an OFFER into the mind's inbox (~/.8/inbox/<uuid>.json — keyed
//     by session uuid, so it survives a tmux re-mint); the item STAYS todo;
//   - the mind PULLS at its own boundary: GET /inbox?uuid=ME (reading is the
//     delivery receipt), then POST /inbox {id, action: take|decline};
//   - take = doing + acked by the mind; decline = back to the pool, recorded;
//   - WIP=1 on offers: one outstanding offer per mind, never a flood;
//   - the only thing ever typed is a one-line pointer to the inbox, and only
//     when the pane is IDLE (no "esc to interrupt" on screen), on a cooldown
//     (EIGHT_NUDGE_COOLDOWN_S, default 30min — see nudgeCooldown).
// EIGHT_TYPE_SUMMON=1 restores the legacy typed summon (rollback only).

type offer struct {
	ID        int64  `json:"id"`
	Kind      string `json:"kind,omitempty"` // "" = work offer (take/decline); "social" = a held digest pointer (social_dispatch.go)
	Text      string `json:"text"`
	Reason    string `json:"reason"`
	Pane      string `json:"pane,omitempty"`
	OfferedAt string `json:"offered_at"`
}

var (
	inboxMu   sync.Mutex
	nudgeMu   sync.Mutex
	lastNudge = map[string]time.Time{}
)

func inboxDir() string { return eightPath("inbox") }
func inboxPath(key string) string {
	return inboxDir() + "/" + strings.ReplaceAll(key, "%", "pane-") + ".json"
}

func loadInbox(key string) []offer {
	var out []offer
	if b, err := os.ReadFile(inboxPath(key)); err == nil {
		_ = json.Unmarshal(b, &out)
	}
	return out
}

func saveInbox(key string, offers []offer) {
	os.MkdirAll(inboxDir(), 0o755)
	if len(offers) == 0 {
		os.Remove(inboxPath(key))
		return
	}
	b, err := json.MarshalIndent(offers, "", " ")
	if err != nil {
		return
	}
	_ = durableWrite(inboxDir(), inboxPath(key), b) // #9603: fsync + dir fsync
}

// paneUUIDMap — current pane id -> session uuid (one tmux call, one ps scan).
// A var (not a plain func) so a test can seed a known pane->uuid binding and
// exercise the cross-family identity guard without live tmux panes.
var paneUUIDMap = func() map[string]string {
	out := map[string]string{}
	tb := tmuxBin()
	if tb == "" {
		return out
	}
	uu := paneUUIDs()
	for id, pid := range tmuxPanePids(tb) { // every server this witness probes; ids as tmuxPanes() spells them
		if u := uu[pid]; u != "" {
			out[id] = u
		}
	}
	return out
}

// inboxKeys — where an assignee's offers live: (uuid, pane). uuid preferred
// (durable across re-mints); pane as the fallback key when no uuid is known.
func inboxKeys(assignee string) (uuid, pane string) {
	pane = resolveAssignee(assignee)
	if pane != "" && isSocketPaneID(pane) {
		pane = canonPane(pane) // a bare "%N" on a multi-socket witness is the default server's
		uuid = paneUUIDMap()[pane]
	}
	if uuid == "" {
		if u := declaredUUID(assignee); u != "" {
			uuid = u
		} else if u := roleUUID(assignee); u != "" {
			uuid = u
		} else if len(assignee) >= 32 && strings.Count(assignee, "-") >= 4 {
			uuid = assignee
		}
	}
	return
}

func keyFor(uuid, pane string) string {
	if uuid != "" {
		return uuid
	}
	return pane
}

// paneIdle — the pane exists, runs claude, and shows no "esc to interrupt"
// (Claude Code's working indicator; the self-prompt.sh heuristic). A working
// mind is never touched.
func paneIdle(pane string) bool {
	pane = canonPane(pane) // one spelling per pane (tmux_sockets.go)
	if !paneAlive(pane) {
		return false
	}
	tb := tmuxBin()
	if tb == "" {
		return false
	}
	out, err := tmuxOut(tb, "capture-pane", "-e", "-p", "-t", pane) // -e: tell dim placeholders from drafts
	if err != nil {
		return false
	}
	kind := paneKind(pane)
	if state, _ := classifyScreen(string(out), kind); state != "idle" { // typing, waiting, capped and stuck are not idle either
		return false
	}
	// UNSENT-INPUT GUARD: classifyScreen already reports a claude draft as
	// "typing"; kept as a belt-and-braces check (the collision the 8-loop hit).
	if kind == "claude-code" && hasUnsentInput(string(out)) {
		return false
	}
	// TYPING GUARD: "idle" means Claude isn't generating — but the operator may be
	// mid-keystroke at that idle prompt, and one snapshot can't tell typing from
	// calm. So sample again after a short beat; if the pane changed, someone is
	// writing into it — defer, never inject on top of them. Only idle AND
	// unchanged across the interval is safe to type into. A pane that stays busy
	// simply isn't sent to this cycle; the caller retries once it settles.
	first := string(out)
	time.Sleep(paneTypingProbe)
	out2, err := tmuxOut(tb, "capture-pane", "-e", "-p", "-t", pane)
	if err != nil || string(out2) != first {
		return false
	}
	return true
}

// paneTypingProbe is the beat between the two capture-pane samples paneIdle uses
// to tell an operator typing at the prompt from a truly-quiet pane. Long enough
// to straddle normal inter-keystroke gaps, short enough not to stall a summon.
var paneTypingProbe = 900 * time.Millisecond

// hasUnsentInput reports whether a claude-code pane holds composed-but-unsent
// text at its prompt: a "❯" line with real (non-placeholder) content.
//
// Claude Code also renders GREY/DIM PLACEHOLDER text in that same prompt line —
// a ghost suggestion ("❯ send it into the pane myself"), "Press up to edit queued
// messages", "Try …", a bare "⏎" hint. On an ANSI capture (capture-pane -e) the
// faint/grey cells are dropped, so ANY ghost reads as empty. On a plain capture
// only the known placeholders can be excluded (in lockstep with
// scripts/self-prompt.sh's idle()).
func hasUnsentInput(screen string) bool {
	d, ok := composerState(screen, "❯", claudePlaceholder) // shared: the claude composer (#4421)
	return ok && d != ""                                   // a real composed-but-unsent draft
}

func claudePlaceholder(d string) bool {
	return d == "" || strings.HasPrefix(d, "Press up to edit") || strings.HasPrefix(d, "Try ") || strings.HasPrefix(d, "⏎")
}

// offer — enqueue the item into the mind's inbox; the item stays todo. Returns
// false only when the assignee cannot be resolved to any mind or pane.
func (c *collector) offer(item workItem, reason string) bool {
	uuid, pane := inboxKeys(item.Assignee)
	key := keyFor(uuid, pane)
	if key == "" {
		c.publish(fmt.Sprintf(`{"session":"work","origin":"COLLECTOR","frame":{"method":"work.summon-failed","params":{"id":%d,"assignee":%q,"reason":"no-mind"}}}`, item.ID, item.Assignee))
		return false
	}
	now := time.Now().UTC().Format(time.RFC3339)
	if item.Status == "doing" { // already held by the mind (claimed/operator-flipped): a notice, not an offer
		c.publish(fmt.Sprintf(`{"session":"work","origin":"COLLECTOR","frame":{"method":"work.notice","params":{"id":%d,"uuid":%q,"pane":%q,"reason":%q}}}`, item.ID, uuid, pane, reason))
		return true
	}
	inboxMu.Lock()
	offers := loadInbox(key)
	dup := false
	for _, o := range offers {
		if o.ID == item.ID {
			dup = true
		}
	}
	if !dup {
		offers = append(offers, offer{ID: item.ID, Text: item.Text, Reason: reason, Pane: pane, OfferedAt: now})
		saveInbox(key, offers)
	}
	n := taskOffers(offers)
	inboxMu.Unlock()
	if !dup {
		c.publish(fmt.Sprintf(`{"session":"work","origin":"COLLECTOR","frame":{"method":"work.offer","params":{"id":%d,"uuid":%q,"pane":%q,"reason":%q,"pending":%d}}}`, item.ID, uuid, pane, reason, n))
	}
	c.nudge(pane, uuid, n)
	return true
}

// nudgeCooldown — min interval between inbox pointers to one pane (#9570: the
// 30min default let an offer sit unread for up to half an hour of triggerless
// idleness — the measured 16:17→16:47 lag on 2026-11-24). Env-tunable
// (EIGHT_NUDGE_COOLDOWN_S); invalid/negative → the safe 1800s default; 0 means
// every dispatch pass. Shortening it stays consume-not-compound: the pointer
// only ever fires into an IDLE pane while UNREAD offers exist, and reading the
// inbox silences it.
func nudgeCooldown() time.Duration {
	if v := os.Getenv("EIGHT_NUDGE_COOLDOWN_S"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n >= 0 {
			return time.Duration(n) * time.Second
		}
	}
	return 30 * time.Minute
}

// nudge — the ONE line the collector may still type: a pointer to the inbox,
// never the work, only into an IDLE pane, once per nudgeCooldown() per pane.
func (c *collector) nudge(pane, uuid string, n int) {
	if pane == "" || !paneIdle(pane) {
		return
	}
	nudgeMu.Lock()
	if time.Since(lastNudge[pane]) < nudgeCooldown() {
		nudgeMu.Unlock()
		return
	}
	lastNudge[pane] = time.Now()
	nudgeMu.Unlock()
	who := uuid
	q := "uuid=" + uuid
	if uuid == "" {
		who = pane
		q = "pane=" + strings.ReplaceAll(pane, "%", "%25")
	}
	msg := fmt.Sprintf("[8-inbox] %d offer(s) wait for you (%s) — your call, take or decline: curl -s '127.0.0.1:7070/inbox?%s' ; then curl -s -X POST 127.0.0.1:7070/inbox -d '{\"id\":N,\"action\":\"take\",\"uuid\":\"%s\",\"by\":\"YOURNAME\"}' (or \"action\":\"decline\")", n, who, q, uuid)
	if sendToPane(pane, msg, nil) {
		c.publish(fmt.Sprintf(`{"session":"work","origin":"COLLECTOR","frame":{"method":"work.nudge","params":{"pane":%q,"uuid":%q,"pending":%d}}}`, pane, uuid, n))
	}
}

// inboxPendingForPane — outstanding offers for the mind seated in this pane
// (uuid key first, pane key as fallback): the WIP=1 gate for dispatch.
func inboxPendingForPane(pane string, p2u map[string]string) int {
	inboxMu.Lock()
	defer inboxMu.Unlock()
	n := taskOffers(loadInbox(pane))
	if u := p2u[pane]; u != "" {
		n += taskOffers(loadInbox(u))
	}
	return n
}

func dropOffer(key string, id int64) {
	if key == "" {
		return
	}
	inboxMu.Lock()
	defer inboxMu.Unlock()
	offers := loadInbox(key)
	kept := offers[:0]
	for _, o := range offers {
		if o.ID != id {
			kept = append(kept, o)
		}
	}
	saveInbox(key, kept)
}

// handleInbox — GET /inbox?uuid=U|pane=%N lists the mind's offers (reading IS
// the delivery receipt: delivered_at/_to are stamped on first read). POST
// /inbox {"id":N,"action":"take"|"decline","uuid":U,"by":"name"} is the mind's
// decision: take -> doing + acked by the mind; decline -> back to the pool.
func (c *collector) handleInbox(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	switch r.Method {
	case http.MethodGet:
		uuid, pane := r.URL.Query().Get("uuid"), r.URL.Query().Get("pane")
		if uuid == "" && pane != "" {
			uuid = paneUUIDMap()[pane]
		}
		inboxMu.Lock()
		offers := loadInbox(uuid)
		if pane != "" {
			offers = append(offers, loadInbox(pane)...)
		}
		inboxMu.Unlock()
		if len(offers) > 0 {
			ids := map[int64]bool{}
			for _, o := range offers {
				ids[o.ID] = true
			}
			to := keyFor(uuid, pane)
			c.tmu.Lock()
			if b, err := os.ReadFile(workFile()); err == nil {
				var items []workItem
				if json.Unmarshal(b, &items) == nil {
					now := time.Now().UTC().Format(time.RFC3339)
					ch := false
					for i := range items {
						if ids[items[i].ID] && items[i].DeliveredAt == "" {
							items[i].DeliveredAt, items[i].DeliveredTo = now, to
							ch = true
						}
					}
					if ch {
						writeWork(items)
					}
				}
			}
			c.tmu.Unlock()
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"uuid": uuid, "pane": pane, "offers": offers, "n": len(offers),
			"note": "reading = delivered. Decide: POST /inbox {\"id\":N,\"action\":\"take\"|\"decline\",\"uuid\":\"...\",\"by\":\"name\"}"})
	case http.MethodPost:
		var p struct {
			ID       int64  `json:"id"`
			Action   string `json:"action"`
			UUID     string `json:"uuid"`
			Pane     string `json:"pane"`
			By       string `json:"by"`
			Text     string `json:"text"`     // say only: the free-text words to leave in the inbox
			Assignee string `json:"assignee"` // offer/say: whose inbox (role/%N/uuid); offer defaults to the item's own assignee
		}
		if json.NewDecoder(r.Body).Decode(&p) != nil || (p.Action != "take" && p.Action != "decline" && p.Action != "offer" && p.Action != "say") || (p.ID == 0 && p.Action != "say") {
			http.Error(w, `{"error":"need action take|decline|offer|say; id required except for say"}`, 400)
			return
		}
		if p.Action == "take" || p.Action == "decline" { // #9603: these flip a work item via writeWork — refuse over a corrupt ledger
			if lc, reason := ledgerCorruptState(); lc {
				http.Error(w, "ledger corrupt \u2014 take/decline refused (#9603): "+reason, http.StatusServiceUnavailable)
				return
			}
		}
		if p.Action == "offer" { // a mind hands an item to another mind's inbox — no playlist, no typing
			// BUG FIX (T16 / #1242): the recipient is whoever the offerer NAMED — by
			// assignee, uuid, OR pane. The old path honoured only p.Assignee, so an
			// offer addressed by uuid (philo → conductor's uuid) left the item's own
			// assignee untouched; c.offer() then resolved via that stale assignee to
			// the wrong mind (or none), returned ok:false, and NEVER wrote the inbox
			// file — the act was witnessed, the words silently dropped. Route to the
			// named recipient so the content actually lands.
			target := firstNonEmpty(p.Assignee, firstNonEmpty(p.UUID, p.Pane))
			c.tmu.Lock()
			var items []workItem
			if b, err := os.ReadFile(workFile()); err == nil {
				json.Unmarshal(b, &items)
			}
			var it *workItem
			for i := range items {
				if items[i].ID == p.ID {
					if target != "" && items[i].Assignee != target {
						items[i].Assignee = target
						writeWork(items)
					}
					cp := items[i]
					it = &cp
				}
			}
			c.tmu.Unlock()
			if it == nil {
				http.Error(w, `{"error":"no such item"}`, 404)
				return
			}
			ok := c.offer(*it, "offered by "+firstNonEmpty(firstNonEmpty(p.By, p.UUID), firstNonEmpty(p.Pane, "a sibling")))
			if !ok {
				// HONEST ERROR, never a 200 with ok:false (the witnessed-but-undelivered
				// smell, #1052 class): if the recipient resolves to no live mind or pane,
				// SAY the offer was not delivered — don't hand back a receipt for nothing.
				http.Error(w, fmt.Sprintf(`{"ok":false,"error":"offer not delivered — %q resolved to no live mind or pane"}`, target), 404)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "action": "offer", "item": it})
			return
		}
		if p.Action == "say" { // a mind leaves WORDS (free text) in another mind's inbox —
			// the message the offer-by-id path had no field for; this is philo's dropped
			// words. The record now witnesses WHAT was said, not merely THAT a POST arrived.
			if p.Text == "" || p.Assignee == "" {
				http.Error(w, `{"error":"say needs text + assignee (whose inbox)"}`, 400)
				return
			}
			uuid, pane := inboxKeys(p.Assignee)
			key := keyFor(uuid, pane)
			if key == "" {
				http.Error(w, `{"error":"no mind resolves to that assignee"}`, 404)
				return
			}
			inboxMu.Lock()
			offers := loadInbox(key)
			offers = append(offers, offer{ID: time.Now().UnixNano(), Text: p.Text, Reason: "message from " + firstNonEmpty(firstNonEmpty(p.By, p.UUID), "a sibling"), Pane: pane, OfferedAt: time.Now().UTC().Format(time.RFC3339)})
			saveInbox(key, offers)
			n := len(offers)
			inboxMu.Unlock()
			c.publish(fmt.Sprintf(`{"session":"work","origin":"COLLECTOR","frame":{"method":"work.message","params":{"to_uuid":%q,"pane":%q,"by":%q}}}`, uuid, pane, p.By))
			c.nudge(pane, uuid, n)
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "action": "say", "to": p.Assignee, "pending": n})
			return
		}
		who := p.By
		if who == "" {
			who = keyFor(p.UUID, p.Pane)
		}
		now := time.Now().UTC().Format(time.RFC3339)
		c.tmu.Lock()
		var items []workItem
		if b, err := os.ReadFile(workFile()); err == nil {
			json.Unmarshal(b, &items)
		}
		var got *workItem
		for i := range items {
			if items[i].ID != p.ID {
				continue
			}
			it := &items[i]
			if p.Action == "take" {
				it.Status, it.FlippedBy, it.TS = "doing", who, now
				it.AckedAt, it.AckedBy = now, who
				if it.Assignee == "" { // taking a pool item makes it yours: the lane follows the decision
					if p.Pane != "" {
						it.Assignee = p.Pane
					} else {
						it.Assignee = p.UUID
					}
				}
				if it.DeliveredAt == "" {
					it.DeliveredAt, it.DeliveredTo = now, keyFor(p.UUID, p.Pane)
				}
			} else {
				it.Assignee, it.TS = "", now
				rememberDecline(it, who) // %8 #9759 D1: every decliner stays on the record, not only the latest
			}
			cp := *it
			got = &cp
		}
		if got != nil {
			writeWork(items)
		}
		c.tmu.Unlock()
		if got == nil {
			// A "say" message is not a work item, so take/decline cannot find it in the
			// ledger — and it then stayed in the inbox forever, re-nudging the pane every
			// half hour. Taking or declining a message is its acknowledgement: drop it.
			if hasOffer(p.UUID, p.ID) || hasOffer(p.Pane, p.ID) {
				dropOffer(p.UUID, p.ID)
				dropOffer(p.Pane, p.ID)
				_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "action": "ack", "id": p.ID})
				return
			}
			http.Error(w, `{"error":"no such item"}`, 404)
			return
		}
		dropOffer(p.UUID, p.ID)
		dropOffer(p.Pane, p.ID)
		c.publish(fmt.Sprintf(`{"session":"work","origin":"COLLECTOR","frame":{"method":"work.%s","params":{"id":%d,"by":%q,"status":%q}}}`, p.Action, p.ID, who, got.Status))
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "action": p.Action, "item": got})
	default:
		http.Error(w, "GET or POST", 405)
	}
}

// dropOfferEverywhere — remove an item's offer from every inbox (a flip via the
// ledger may come after the assignee changed, so the key is not derivable).
func dropOfferEverywhere(id int64) {
	ents, err := os.ReadDir(inboxDir())
	if err != nil {
		return
	}
	for _, e := range ents {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") || strings.HasPrefix(e.Name(), ".") {
			continue
		}
		key := strings.TrimSuffix(e.Name(), ".json")
		key = strings.Replace(key, "pane-", "%", 1)
		dropOffer(key, id)
	}
}

// hasOffer reports whether the inbox under key holds an offer/message with this id.
func hasOffer(key string, id int64) bool {
	if key == "" {
		return false
	}
	inboxMu.Lock()
	defer inboxMu.Unlock()
	for _, o := range loadInbox(key) {
		if o.ID == id {
			return true
		}
	}
	return false
}
