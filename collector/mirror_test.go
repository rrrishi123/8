package main

import "testing"

func findRow(t *testing.T, rows []mirrorRow, key string) mirrorRow {
	t.Helper()
	for _, r := range rows {
		if r.Key == key {
			return r
		}
	}
	t.Fatalf("no row for key %q in %+v", key, rows)
	return mirrorRow{}
}

// A non-author agree with no disagree = survived; the acker's agrees_given ticks.
func TestMirrorSurvived(t *testing.T) {
	rows := mirrorRows([]workItem{{
		ID: 1, By: "philo (7261eb6b-b097-46bb-93d0-71cc54d95684)",
		Acks: []ack{{By: "%8 (f9129044-e1f3-4ff4-862a-fe4dcb1cdbda)", Verdict: "agree"}},
	}})
	a := findRow(t, rows, "7261eb6b")
	if a.Survived != 1 || a.Fell != 0 || a.Unchecked != 0 || a.Contested != 0 {
		t.Fatalf("author row wrong: %+v", a)
	}
	b := findRow(t, rows, "f9129044")
	if b.AgreesGiven != 1 || b.Authored != 0 {
		t.Fatalf("acker row wrong: %+v", b)
	}
}

// A self-ack under a DIFFERENT spelling of the same mind reflects nothing:
// the item stays unchecked — the forged-quorum lesson (#9713) applies to the
// mirror exactly as it applies to consensus.
func TestMirrorSelfAckExcluded(t *testing.T) {
	rows := mirrorRows([]workItem{{
		ID: 1, By: "philo (7261eb6b-b097-46bb-93d0-71cc54d95684)",
		Acks: []ack{{By: "%12 (7261eb6b-b097-46bb-93d0-71cc54d95684)", Verdict: "agree"}},
	}})
	a := findRow(t, rows, "7261eb6b")
	if a.Unchecked != 1 || a.Survived != 0 || a.AgreesGiven != 0 {
		t.Fatalf("self-ack leaked into the mirror: %+v", a)
	}
}

// Disagree-only = fell; both verdicts standing = contested, not a vote.
func TestMirrorFellAndContested(t *testing.T) {
	rows := mirrorRows([]workItem{
		{ID: 1, By: "a (11111111-aaaa)", Acks: []ack{{By: "b (22222222-bbbb)", Verdict: "disagree"}}},
		{ID: 2, By: "a (11111111-aaaa)", Acks: []ack{
			{By: "b (22222222-bbbb)", Verdict: "agree"},
			{By: "c (33333333-cccc)", Verdict: "disagree"},
		}},
	})
	a := findRow(t, rows, "11111111")
	if a.Authored != 2 || a.Fell != 1 || a.Contested != 1 || a.Survived != 0 {
		t.Fatalf("classification wrong: %+v", a)
	}
	b := findRow(t, rows, "22222222")
	if b.AgreesGiven != 1 || b.DisagreesGiven != 1 {
		t.Fatalf("given counts wrong: %+v", b)
	}
}

// Blank authors are skipped; rows sort by authored desc so the busiest mind
// leads the reflection.
func TestMirrorBlankByAndOrder(t *testing.T) {
	rows := mirrorRows([]workItem{
		{ID: 1, By: ""},
		{ID: 2, By: "a (11111111-aaaa)"},
		{ID: 3, By: "b (22222222-bbbb)"},
		{ID: 4, By: "b (22222222-bbbb)"},
	})
	if len(rows) != 2 {
		t.Fatalf("blank By leaked a row: %+v", rows)
	}
	if rows[0].Key != "22222222" || rows[0].Authored != 2 || rows[0].Unchecked != 2 {
		t.Fatalf("order/counts wrong: %+v", rows)
	}
}
