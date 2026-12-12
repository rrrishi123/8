package main

import (
	"os"
	"strings"
	"sync"
	"testing"
	"time"
)

// The dispatch guarantee (#10658): a posted record reaches a mind that is BUSY
// now and idle later — nothing typed while busy, a social offer in its inbox
// meanwhile, the digest typed once it is idle, the cursor persisted across a
// restart so nothing is re-sent or lost. No tmux, no live pane.
func TestDigestReachesBusyThenIdleMind(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	if err := os.MkdirAll(home+"/.8/inbox", 0o755); err != nil {
		t.Fatal(err)
	}
	m := mindView{Name: "philo", Pane: "%12", UUID: "7261eb6b-b097-46bb-93d0-71cc54d95684"}
	events := []socialEvent{
		{TS: "2026-12-12T18:00:00Z", Kind: "post", Actor: "philo", Item: 100, Text: "my own echo"},
		{TS: "2026-12-12T18:17:41Z", Kind: "task", Actor: "operator", Item: 10637, Text: "RING DISCUSSION — packaging"},
		{TS: "2026-12-12T19:00:02Z", Kind: "task", Actor: "operator", Item: 10638, Text: "RING DISCUSSION — hash"},
	}
	latest := events[len(events)-1].TS

	// state: this mind has seen everything up to 17:00Z; no gap in effect
	socialSeenMu.Lock()
	socialSeen = map[string]string{"%12": "2026-12-12T17:00:00Z"}
	socialLast = map[string]time.Time{}
	socialSeenMu.Unlock()

	idle := false
	var typed []string
	origIdle, origSend := digestIdle, digestSend
	digestIdle = func(string) bool { return idle }
	digestSend = func(pane, msg string) bool { typed = append(typed, pane+": "+msg); return true }
	defer func() { digestIdle, digestSend = origIdle, origSend }()
	c := newCollector(nil)
	now := time.Date(2026, 12, 12, 19, 30, 0, 0, time.UTC)

	// PASS 1 — busy: nothing typed, cursor held, ONE social offer in the inbox
	sent, pending := c.digestOne(m, events, latest, now)
	if sent || pending != 2 || len(typed) != 0 {
		t.Fatalf("busy pass: sent=%v pending=%d typed=%v", sent, pending, typed)
	}
	if cur := socialSeen["%12"]; cur != "2026-12-12T17:00:00Z" {
		t.Fatalf("busy pass moved the cursor: %s", cur)
	}
	offers := loadInbox(m.UUID)
	if len(offers) != 1 || offers[0].Kind != socialOfferKind || offers[0].ID != 10638 || !strings.Contains(offers[0].Text, "2 new") {
		t.Fatalf("busy pass offer: %+v", offers)
	}
	if taskOffers(offers) != 0 {
		t.Fatalf("a social offer must not count as work: %d", taskOffers(offers))
	}
	// a second busy pass coalesces, never stacks
	c.digestOne(m, events, latest, now.Add(time.Minute))
	if n := len(loadInbox(m.UUID)); n != 1 {
		t.Fatalf("social offers stacked: %d", n)
	}

	// PASS 2 — idle: typed once, cursor advanced to the newest OTHER act, offer cleared, cursor on disk
	idle = true
	sent, pending = c.digestOne(m, events, latest, now.Add(2*time.Minute))
	if !sent || pending != 0 || len(typed) != 1 || !strings.Contains(typed[0], "%12: [8-social] 2 new") {
		t.Fatalf("idle pass: sent=%v pending=%d typed=%v", sent, pending, typed)
	}
	if cur := socialSeen["%12"]; cur != latest {
		t.Fatalf("idle pass cursor = %s, want %s", cur, latest)
	}
	if n := len(loadInbox(m.UUID)); n != 0 {
		t.Fatalf("offer not cleared after delivery: %d", n)
	}
	b, err := os.ReadFile(socialSeenFile())
	if err != nil || !strings.Contains(string(b), latest) {
		t.Fatalf("cursor not persisted: %v %s", err, b)
	}

	// RESTART — memory gone, file reloads the cursor; nothing is re-sent
	socialSeenMu.Lock()
	socialSeen = map[string]string{}
	socialSeenMu.Unlock()
	socialSeenOnce = sync.Once{}
	socialSeenLoad()
	if cur := socialSeen["%12"]; cur != latest {
		t.Fatalf("cursor not reloaded after restart: %q", cur)
	}
	sent, pending = c.digestOne(m, events, latest, now.Add(20*time.Minute))
	if sent || pending != 0 || len(typed) != 1 {
		t.Fatalf("post-restart pass re-sent: sent=%v pending=%d typed=%d", sent, pending, len(typed))
	}
}

func TestKickDue(t *testing.T) {
	now := time.Now()
	if !kickDue(time.Time{}, now, socialKickGap) {
		t.Fatal("first kick must be due")
	}
	if kickDue(now.Add(-socialKickGap+time.Second), now, socialKickGap) {
		t.Fatal("kick inside the gap must be debounced")
	}
	if !kickDue(now.Add(-socialKickGap-time.Second), now, socialKickGap) {
		t.Fatal("kick after the gap must be due")
	}
}

func TestIdleTransitions(t *testing.T) {
	prev := map[string]bool{"%12": false, "%13": true, "%82": false}
	now := map[string]bool{"%12": true, "%13": true, "%82": false, "%83": true}
	got := idleTransitions(prev, now)
	want := map[string]bool{"%12": true, "%83": true} // busy→idle, and a newly seen idle pane; %13 stayed idle, %82 stayed busy
	if len(got) != 2 || !want[got[0]] || !want[got[1]] {
		t.Fatalf("idleTransitions = %v, want %%12 and %%83", got)
	}
	if n := len(idleTransitions(now, now)); n != 0 {
		t.Fatalf("no change must yield no transitions, got %d", n)
	}
}
