package main

// social_dispatch.go — the DISPATCH GAP, closed (Rishi via #10614/#10658):
// "a record on the ledger summons nobody; a pane-nudge only reaches IDLE minds;
// the conductor isn't notified of new posts." The digest (social_digest.go)
// already pushes OTHERS' acts to each opted-in IDLE mind with a per-pane cursor,
// so a busy mind catches up at its next idle tick. Three things were missing:
//
//  1. The cursor was MEMORY-ONLY — a hub restart reset every mind's socialSeen and
//     the acts posted during the outage were never digested (#10637/#10638 sat
//     unread for a day). Now it is persisted: ~/.8/social-seen.json, loaded once,
//     saved on every advance.
//  2. LATENCY — a 5-minute tick, so "the moment it next goes idle" was up to five
//     minutes late. Now every POST /work write KICKS a pass (debounced), so a new
//     record reaches whoever is idle right now; the tick remains the catch-up.
//  3. A BUSY mind had NO surface. The digest never types into a working pane (the
//     inbox law), and the inbox carried only allocator OFFERS. Now a held digest
//     writes ONE coalesced "social" offer into the mind's inbox — "N new on the
//     timeline since <ts>" — so a mind that reads GET /inbox at turn start sees
//     it, with no keystroke into its pane. Reading the inbox stamps delivered_to
//     on the newest item (the receipt #10506 named as missing). A social offer
//     never counts toward the allocator's WIP gate and is cleared once the digest
//     is actually delivered.
//
// The per-mind body is digestOne, with the idle check and the send throat as
// package vars so the guarantee is TESTED without tmux: busy at pass 1 → nothing
// typed, cursor held, offer written; idle at pass 2 → delivered, cursor advanced,
// offer cleared; restart → cursor reloaded, nothing re-sent.

import (
	"encoding/json"
	"fmt"
	"os"
	"sync"
	"time"
)

var (
	digestIdle = paneIdle                                                          // swapped in tests
	digestSend = func(pane, msg string) bool { return sendToPane(pane, msg, nil) } // the single throat

	socialSeenOnce sync.Once
	socialKickMu   sync.Mutex
	socialKickAt   time.Time
	socialKickOn   bool // set when the digest loop is running (-social > 0)
)

const (
	socialKickGap   = 5 * time.Second // debounce for write-triggered passes (sibling-1 #10668: a ring burst must not scan every 2s)
	socialOfferKind = "social"
)

func socialSeenFile() string { return os.ExpandEnv("$HOME/.8/social-seen.json") }

// socialSeenLoad — once per process: the cursors survive a restart.
func socialSeenLoad() {
	socialSeenOnce.Do(func() {
		b, err := os.ReadFile(socialSeenFile())
		if err != nil {
			return
		}
		m := map[string]string{}
		if json.Unmarshal(b, &m) != nil {
			return
		}
		socialSeenMu.Lock()
		for k, v := range m {
			if _, live := socialSeen[k]; !live {
				socialSeen[k] = v
			}
		}
		socialSeenMu.Unlock()
	})
}

// socialSeenSave — tmp+fsync+rename; a torn file reads as "no cursor" (baseline
// to now), never as a replay of history.
func socialSeenSave() {
	socialSeenMu.Lock()
	b, err := json.MarshalIndent(socialSeen, "", " ")
	socialSeenMu.Unlock()
	if err != nil {
		return
	}
	_ = os.MkdirAll(os.ExpandEnv("$HOME/.8"), 0o755)
	_ = writeFileAtomic(socialSeenFile(), b, 0o644)
}

// kickDue — PURE: is a write-triggered pass allowed now?
func kickDue(last, now time.Time, gap time.Duration) bool {
	return last.IsZero() || now.Sub(last) >= gap
}

// socialKick — a new record landed: run a digest pass NOW for whoever is idle,
// debounced so a burst of writes costs one pass. No-op unless the digest loop is
// on (-social), so the switch stays the operator's.
func (c *collector) socialKick() {
	socialKickMu.Lock()
	on := socialKickOn
	due := kickDue(socialKickAt, time.Now(), socialKickGap)
	if on && due {
		socialKickAt = time.Now()
	}
	socialKickMu.Unlock()
	if on && due {
		go c.socialDigestPass()
	}
}

// socialOfferText — the one line a busy mind reads in its inbox.
func socialOfferText(n int, sinceTS string) string {
	return fmt.Sprintf("[8-social] %d new on the shared timeline since you last looked — GET /social?since=%s (read-only; weigh in on the ledger if your model differs)", n, sinceTS)
}

// socialOffer — write/replace the ONE social offer for this mind (coalesced: a
// held digest never stacks). Keyed like every offer: uuid when known, else pane.
func (c *collector) socialOffer(m mindView, n int, latestItem int64, sinceTS string) {
	key := keyFor(m.UUID, m.Pane)
	if key == "" || n == 0 {
		return
	}
	inboxMu.Lock()
	offers := loadInbox(key)
	kept := offers[:0]
	for _, o := range offers {
		if o.Kind != socialOfferKind {
			kept = append(kept, o)
		}
	}
	kept = append(kept, offer{ID: latestItem, Kind: socialOfferKind, Text: socialOfferText(n, sinceTS), Reason: "social: held while you were busy", Pane: m.Pane, OfferedAt: time.Now().UTC().Format(time.RFC3339)})
	saveInbox(key, kept)
	inboxMu.Unlock()
}

// socialOfferClear — the digest was delivered (or nothing is new): drop the
// social offer so the inbox shows only what is still owed.
func (c *collector) socialOfferClear(m mindView) {
	key := keyFor(m.UUID, m.Pane)
	if key == "" {
		return
	}
	inboxMu.Lock()
	offers := loadInbox(key)
	kept := offers[:0]
	changed := false
	for _, o := range offers {
		if o.Kind == socialOfferKind {
			changed = true
			continue
		}
		kept = append(kept, o)
	}
	if changed {
		saveInbox(key, kept)
	}
	inboxMu.Unlock()
}

// taskOffers — offers that are WORK (take/decline); a social offer is a feed
// pointer and never gates dispatch.
func taskOffers(offers []offer) int {
	n := 0
	for _, o := range offers {
		if o.Kind != socialOfferKind {
			n++
		}
	}
	return n
}

// latestItemID — the newest item a digest window covers (the offer's id, so an
// inbox read stamps delivered_to on it).
func latestItemID(events []socialEvent) int64 {
	var id int64
	for _, e := range events {
		if e.Item > id {
			id = e.Item
		}
	}
	return id
}

// digestOne — the per-mind body of a digest pass. Returns whether a digest was
// typed and how many acts remain undelivered (surfaced via the inbox offer).
func (c *collector) digestOne(m mindView, events []socialEvent, latest string, now time.Time) (sent bool, pending int) {
	pane := m.Pane
	if pane == "" {
		return false, 0
	}
	socialSeenMu.Lock()
	since, seen := socialSeen[pane]
	last := socialLast[pane]
	socialSeenMu.Unlock()
	if !seen { // first sight: baseline to now, never dump the whole history
		socialSeenMu.Lock()
		socialSeen[pane] = latest
		socialSeenMu.Unlock()
		socialSeenSave()
		return false, 0
	}
	msg, cursor, n := socialDigestFor(events, since, selfLabels(m), 6)
	if n == 0 {
		if cursor != since { // only own echoes since last look: advance quietly
			socialSeenMu.Lock()
			socialSeen[pane] = cursor
			socialSeenMu.Unlock()
			socialSeenSave()
		}
		c.socialOfferClear(m)
		return false, 0
	}
	if !digestIdle(pane) || !socialDue(last, now, socialMinGap) { // busy, or inside the gap: HOLD, surface in the inbox
		c.socialOffer(m, n, latestItemID(events), since)
		return false, n
	}
	if !digestSend(pane, msg) {
		c.socialOffer(m, n, latestItemID(events), since)
		return false, n
	}
	socialSeenMu.Lock()
	socialSeen[pane] = cursor
	socialLast[pane] = now
	socialSeenMu.Unlock()
	socialSeenSave()
	c.socialOfferClear(m)
	c.publish(fmt.Sprintf(`{"session":"work","origin":"COLLECTOR","frame":{"method":"social.digest","params":{"pane":%q,"n":%d}}}`, pane, n))
	return true, 0
}

// IDLE-TRANSITION DELIVERY (philo #10661 B): the write-kick covers the moment a
// record lands; a mind that goes idle three minutes later still waited for the
// five-minute tick. idleWatchLoop polls only the SCREEN of each opted-in mind
// (capture-pane: cheap) every idleWatchEvery — never the ledger, which is the
// parse-per-tick shape that wedged the hub (#10635) — and on a busy→idle
// transition runs ONE full pass, so the mind's backlog is typed the moment it is
// free. idleTransitions is pure and tested.
const idleWatchEvery = 30 * time.Second

func idleTransitions(prev, now map[string]bool) []string {
	var out []string
	for pane, idle := range now {
		if idle && !prev[pane] {
			out = append(out, pane)
		}
	}
	return out
}

func (c *collector) idleWatchLoop(every time.Duration) {
	if every <= 0 {
		return
	}
	prev := map[string]bool{}
	t := time.NewTicker(every)
	defer t.Stop()
	for range t.C {
		cur := map[string]bool{}
		for _, m := range filterAllowed(c.resolveMinds(false), loadAllowlist()) {
			if m.Pane != "" {
				cur[m.Pane] = digestIdle(m.Pane)
			}
		}
		if woke := idleTransitions(prev, cur); len(woke) > 0 {
			c.publish(fmt.Sprintf(`{"session":"work","origin":"COLLECTOR","frame":{"method":"social.idle","params":{"panes":%q}}}`, fmt.Sprint(woke)))
			c.socialDigestPass()
		}
		prev = cur
	}
}
