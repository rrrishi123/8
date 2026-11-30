package main

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

// The auto-propagation guarantee (Rishi #9971 item 2): a mind must AUTOMATICALLY
// receive the OTHERS' new discussion acts — not its own echo, not the whole
// history, and the cursor must advance so nothing is re-sent. socialDigestFor is
// pure, so the guarantee is tested without a live pane or tmux.
func TestSocialDigestForExcludesSelfAndAdvances(t *testing.T) {
	events := []socialEvent{
		{TS: "2026-11-27T09:00:00Z", Kind: "post", Actor: "%6", Item: 1, Text: "my own post"},
		{TS: "2026-11-27T09:01:00Z", Kind: "ack", Actor: "%8", Item: 1, Verdict: "agree"},
		{TS: "2026-11-27T09:02:00Z", Kind: "post", Actor: "%13", Item: 2, Text: "pmf idea"},
	}
	msg, cursor, n := socialDigestFor(events, "2026-11-27T08:00:00Z", []string{"conductor", "%6", "12444bc8"}, 6)
	if n != 2 {
		t.Fatalf("want 2 OTHERS' acts (not my own #1 post), got %d: %q", n, msg)
	}
	if cursor != "2026-11-27T09:02:00Z" {
		t.Fatalf("cursor must advance to the latest event, got %q", cursor)
	}
	if strings.Contains(msg, "post %6") {
		t.Fatalf("a mind must not be fed its OWN echo: %q", msg)
	}
	if !strings.Contains(msg, "#1 ack %8") || !strings.Contains(msg, "#2 post %13") {
		t.Fatalf("others' acts (%%8 ack, %%13 post) must be delivered: %q", msg)
	}
}

// Idempotence: once delivered up to a TS, nothing new => no message, cursor steady.
func TestSocialDigestForNothingNew(t *testing.T) {
	events := []socialEvent{{TS: "2026-11-27T09:00:00Z", Kind: "post", Actor: "%8", Item: 1}}
	msg, cursor, n := socialDigestFor(events, "2026-11-27T09:00:00Z", []string{"%6"}, 6)
	if n != 0 || msg != "" {
		t.Fatalf("nothing newer than the cursor must deliver nothing, got n=%d %q", n, msg)
	}
	if cursor != "2026-11-27T09:00:00Z" {
		t.Fatalf("cursor must not drift when there is nothing new, got %q", cursor)
	}
}

// A chatty timeline is capped: all N counted, only the most-recent `max` shown.
func TestSocialDigestForCapsButCountsAll(t *testing.T) {
	var events []socialEvent
	for i := 1; i <= 10; i++ {
		events = append(events, socialEvent{TS: fmt.Sprintf("2026-11-27T09:%02d:00Z", i), Kind: "post", Actor: "%8", Item: int64(i)})
	}
	msg, cursor, n := socialDigestFor(events, "2026-11-27T08:00:00Z", []string{"%6"}, 3)
	if n != 10 {
		t.Fatalf("count must reflect ALL new acts, got %d", n)
	}
	if !strings.Contains(msg, "(+7 earlier)") {
		t.Fatalf("overflow beyond max must be summarized as '+7 earlier': %q", msg)
	}
	if !strings.Contains(msg, "#10 post") || strings.Contains(msg, "#1 post") {
		t.Fatalf("only the most-recent %d should be shown: %q", 3, msg)
	}
	if cursor != "2026-11-27T09:10:00Z" {
		t.Fatalf("cursor must advance past every event, got %q", cursor)
	}
}

// A mind signs its acts three ways on the live timeline ("conductor", "%6",
// "conductor %6 (12444bc8)"); none of them may echo back to it.
func TestSocialDigestSelfUnderEveryLabel(t *testing.T) {
	events := []socialEvent{
		{TS: "2026-11-27T09:00:01Z", Kind: "post", Actor: "conductor", Item: 1},
		{TS: "2026-11-27T09:00:02Z", Kind: "post", Actor: "%6", Item: 2},
		{TS: "2026-11-27T09:00:03Z", Kind: "post", Actor: "conductor %6 (12444bc8)", Item: 3},
		{TS: "2026-11-27T09:00:04Z", Kind: "post", Actor: "pmf %13 (e125a3b2)", Item: 4},
	}
	self := selfLabels(mindView{Name: "conductor", Pane: "%6", UUID: "12444bc8-4325-4c83-8f42-ed642122f0da"})
	msg, _, n := socialDigestFor(events, "2026-11-27T09:00:00Z", self, 6)
	if n != 1 || !strings.Contains(msg, "#4 post pmf") {
		t.Fatalf("only the other mind's act may be delivered, got n=%d %q", n, msg)
	}
	if strings.Contains(msg, "curl") {
		t.Fatalf("a digest typed into a mind must not prescribe curl (the unwitnessed path): %q", msg)
	}
}

// One digest per gap per pane, however busy the timeline.
func TestSocialDue(t *testing.T) {
	now := time.Date(2026, 11, 27, 9, 0, 0, 0, time.UTC)
	if !socialDue(time.Time{}, now, socialMinGap) {
		t.Fatal("never-delivered pane is due")
	}
	if socialDue(now.Add(-socialMinGap/2), now, socialMinGap) {
		t.Fatal("half a gap later is NOT due")
	}
	if !socialDue(now.Add(-socialMinGap), now, socialMinGap) {
		t.Fatal("a full gap later is due")
	}
}
