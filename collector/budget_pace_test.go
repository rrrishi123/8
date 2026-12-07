package main

import (
	"math"
	"testing"
	"time"
)

func TestResearchPace(t *testing.T) {
	now := time.Now()
	day := int64(24 * 3600)
	hourOne := int64(weekSeconds - 3600) // one hour into the week
	hourOneLine := 1 - float64(hourOne)/weekSeconds + 0.15
	cases := []struct {
		name     string
		w        map[string]budgetWindow
		wantOK   bool
		wantWin  string
		wantLine float64
		wantNote bool
	}{
		// pin 4: both windows present keeps today's 5h rule
		{"5h live below ceiling, 7d high -> research by the 5h rule", map[string]budgetWindow{"5h": {Utilization: 0.4, ResetInS: 3000}, "7d": {Utilization: 0.9, ResetInS: day}}, true, "5h", 0.5, false},
		{"5h live above ceiling -> conserve", map[string]budgetWindow{"5h": {Utilization: 0.6, ResetInS: 3000}}, false, "5h", 0.5, false},
		// pmf seam: an expired 5h (#74 marks status expired, util 0) is NOT live — fall through to the week
		{"5h EXPIRED + 7d ahead of pace -> conserve by the week, not research by a dead 5h", map[string]budgetWindow{"5h": {Utilization: 0, Status: "expired", ResetAt: "2026-12-03T17:10:00Z", ResetInS: -90000}, "7d": {Utilization: 0.8, ResetInS: 3*day + 12*3600}}, false, "7d", 0.65, false},
		{"5h past its reset but unmarked -> still not live", map[string]budgetWindow{"5h": {Utilization: 0, ResetAt: "2026-12-03T17:10:00Z", ResetInS: -5}, "7d": {Utilization: 0.01, ResetInS: hourOne}}, true, "7d", hourOneLine, false},
		// pin 1: week-start floor is the slack, chosen deliberately
		{"7d only, hour one, 0.14 -> research (under the burst floor)", map[string]budgetWindow{"7d": {Utilization: 0.14, ResetInS: hourOne}}, true, "7d", hourOneLine, false},
		{"7d only, hour one, 0.16 -> conserve (over the burst floor)", map[string]budgetWindow{"7d": {Utilization: 0.16, ResetInS: hourOne}}, false, "7d", hourOneLine, false},
		{"7d only, Monday 40% (a flat 0.5 would allow) -> conserve", map[string]budgetWindow{"7d": {Utilization: 0.4, ResetInS: 6*day + 23*3600}}, false, "7d", 1 - float64(6*day+23*3600)/weekSeconds + 0.15, false},
		{"7d only, midweek 50% on the line -> research", map[string]budgetWindow{"7d": {Utilization: 0.5, ResetInS: 3*day + 12*3600}}, true, "7d", 0.65, false},
		{"7d only, midweek 80% ahead of pace -> conserve", map[string]budgetWindow{"7d": {Utilization: 0.8, ResetInS: 3*day + 12*3600}}, false, "7d", 0.65, false},
		{"7d only, last hour 90% -> research (the cap gates, not the pace)", map[string]budgetWindow{"7d": {Utilization: 0.9, ResetInS: 3600}}, true, "7d", 1 - 3600.0/weekSeconds + 0.15, false},
		// pin 3: unknown reset -> flat ceiling with a note, never a zero elapsed that conserves a healthy fleet
		{"7d only, unknown reset, 0.3 -> research + note", map[string]budgetWindow{"7d": {Utilization: 0.3}}, true, "7d", 0.5, true},
		{"7d only, unknown reset, 0.6 -> conserve + note", map[string]budgetWindow{"7d": {Utilization: 0.6}}, false, "7d", 0.5, true},
		// pin 2: no window at all -> research, window named "none"
		{"no windows -> research, window none", map[string]budgetWindow{}, true, "none", 0, false},
		{"nil map -> research, window none", nil, true, "none", 0, false},
	}
	for _, c := range cases {
		got := researchPace(c.w, 0.5, 0.15, now)
		if got.OK != c.wantOK || got.Window != c.wantWin || math.Abs(got.Line-c.wantLine) > 1e-9 || (got.Note != "") != c.wantNote {
			t.Errorf("%s: got ok=%v win=%q line=%.4f note=%q, want ok=%v win=%q line=%.4f note=%v", c.name, got.OK, got.Window, got.Line, got.Note, c.wantOK, c.wantWin, c.wantLine, c.wantNote)
		}
	}
}

// pin 4b: the body's research_ceil is the line that actually ran, never the flat default
// while the pace line decided; and the expired-5h fixture from #74 composes with the pace rule.
func TestBudgetResearchCeilReflectsRule(t *testing.T) {
	b := staleBudget() // #74 fixture: 5h past its reset, 7d live
	b = budgetVerdict(b, "", time.Date(2026, 12, 3, 18, 0, 0, 0, time.UTC))
	if !b.Expired {
		t.Fatalf("fixture should be expired on its 5h window")
	}
	rv := researchPace(b.Windows, 0.5, 0.15, time.Now())
	if rv.Window != "7d" {
		t.Fatalf("expired 5h must fall through to 7d, got %q", rv.Window)
	}
	applyResearchVerdict(b, 0.5, rv)
	if b.ResearchCeil != rv.Line || b.ResearchWindow != "7d" || b.ResearchLine != rv.Line {
		t.Fatalf("research_ceil must be the line that ran: ceil=%v line=%v window=%q", b.ResearchCeil, rv.Line, b.ResearchWindow)
	}
	// and with a live 5h, research_ceil is the flat ceiling
	live := &budget{Windows: map[string]budgetWindow{"5h": {Utilization: 0.2, ResetInS: 3000}}}
	applyResearchVerdict(live, 0.5, researchPace(live.Windows, 0.5, 0.15, time.Now()))
	if live.ResearchCeil != 0.5 || live.ResearchWindow != "5h" || live.Phase != "research" {
		t.Fatalf("live 5h: ceil=%v window=%q phase=%q", live.ResearchCeil, live.ResearchWindow, live.Phase)
	}
}
