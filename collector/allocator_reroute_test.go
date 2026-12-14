package main

import (
	"testing"
	"time"
)

// #10385: a declined verify must not cycle back to its decliner, and a mind that
// already acked the target is a co-signer, never its checker.
func TestPickReroutesSkipsDeclinersAndCosigners(t *testing.T) {
	now := time.Date(2026, 12, 4, 21, 0, 0, 0, time.UTC)
	old := now.Add(-3 * time.Hour).Format(time.RFC3339)
	items := []workItem{
		{ID: 10004, Text: "pmf lifts hold on PR #53", Status: "done", By: "pmf %13 (e125a3b2-x)",
			Acks: []ack{{By: "%8 (f9129044-x)", Verdict: "agree"}, {By: "philo (7261eb6b-x)", Verdict: "agree"}}},
		{ID: 10334, Text: "[verify #10004] falsify/verify that 'pmf lifts hold' holds", Status: "todo", By: "auto", TS: old,
			Declined: []string{"sibling-1 %7 (818c3f5e-x)"}},
	}
	minds := []mindView{
		{Name: "pmf", Pane: "%13", UUID: "e125a3b2-x", State: "idle"},       // author of the target
		{Name: "repos-0b", Pane: "%81", UUID: "f9129044-x", State: "idle"},  // acked the target (as %8, uuid spelling)
		{Name: "philo", Pane: "%12", UUID: "7261eb6b-x", State: "idle"},     // acked the target (name spelling)
		{Name: "sibling-1", Pane: "%82", UUID: "818c3f5e-x", State: "idle"}, // declined this verify (old pane spelling)
		{Name: "higgs", Pane: "%83", UUID: "1255da01-x", State: "idle"},     // the only independent idle mind
	}
	got := pickReroutes(items, minds, now, time.Hour, nil, nil)
	if len(got) != 1 || got[0].To != "%83" {
		t.Fatalf("only higgs is independent; want one move -> %%83, got %+v", got)
	}
	// with higgs busy there is nobody: silence, not a route to a co-signer or decliner
	minds[4].State = "working"
	if r := pickReroutes(items, minds, now, time.Hour, nil, nil); len(r) != 0 {
		t.Fatalf("no independent idle mind must mean no route, got %+v", r)
	}
}

func TestPickReroutesDeclineIsTerminalAcrossPasses(t *testing.T) {
	now := time.Date(2026, 12, 4, 21, 0, 0, 0, time.UTC)
	old := now.Add(-3 * time.Hour).Format(time.RFC3339)
	items := []workItem{
		{ID: 1, Text: "a claim", Status: "done", By: "conductor (12444bc8-x)"},
		{ID: 2, Text: "[verify #1] check it", Status: "todo", By: "auto", TS: old},
	}
	minds := []mindView{{Name: "repos-0b", Pane: "%81", UUID: "f9129044-x", State: "idle"}}
	if r := pickReroutes(items, minds, now, time.Hour, nil, nil); len(r) != 1 {
		t.Fatalf("first pass routes to the idle mind, got %+v", r)
	}
	// the mind declines under a DIFFERENT pane spelling; next stale pass must stay silent
	items[1].Declined = []string{"repos-0b %8 (f9129044-x)"}
	items[1].DeclinedBy = "repos-0b %8 (f9129044-x)"
	if r := pickReroutes(items, minds, now.Add(2*time.Hour), time.Hour, nil, nil); len(r) != 0 {
		t.Fatalf("declined verify cycled back to its decliner: %+v", r)
	}
}

func TestAckedByMind(t *testing.T) {
	target := workItem{Acks: []ack{{By: "pmf %13", Verdict: "agree"}, {By: "%9 (1255da01-x)", Verdict: "disagree"}}}
	if !ackedByMind(target, mindView{Name: "pmf", Pane: "%13", UUID: "e125a3b2-x"}) {
		t.Fatal("pane-spelled acker must match")
	}
	if !ackedByMind(target, mindView{Name: "higgs", Pane: "%83", UUID: "1255da01-x"}) {
		t.Fatal("uuid-spelled acker must match across a pane change")
	}
	if ackedByMind(target, mindView{Name: "philo", Pane: "%12", UUID: "7261eb6b-x"}) {
		t.Fatal("non-acker must not match")
	}
	if ackedByMind(workItem{}, mindView{Name: "x"}) {
		t.Fatal("no acks → false")
	}
}
