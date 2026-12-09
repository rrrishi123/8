package main

import (
	"testing"
	"time"
)

// Rishi 2026-12-08/09: "limits are like fuel", "till 85% you can still go",
// "why did you all stop?" — the per-kind tanks and the ceiling, pure.
func TestTanksCeilingAndKinds(t *testing.T) {
	now := time.Now()
	fresh := now.Add(-30 * time.Second).Format(time.RFC3339)
	ceil := 0.85
	// claude: conserve at 0.73 is OPEN under the ceiling; 0.85 is held; expired windows do not count
	if v := claudeTank(&budget{Phase: "conserve", ObservedAt: fresh, Windows: map[string]budgetWindow{"7d": {Utilization: 0.73}}}, now, ceil); !v.Open || v.Util != 0.73 {
		t.Fatalf("claude 0.73 conserve should be open: %+v", v)
	}
	if v := claudeTank(&budget{Phase: "research", ObservedAt: fresh, Windows: map[string]budgetWindow{"7d": {Utilization: 0.85}}}, now, ceil); v.Open {
		t.Fatalf("claude 0.85 should be held: %+v", v)
	}
	if v := claudeTank(&budget{ObservedAt: fresh, Windows: map[string]budgetWindow{"5h": {Utilization: 0.99, Status: "expired"}, "7d": {Utilization: 0.2}}}, now, ceil); !v.Open || v.Util != 0.2 {
		t.Fatalf("expired 5h must not hold: %+v", v)
	}
	if v := claudeTank(nil, now, ceil); v.Open {
		t.Fatal("nil verdict must hold")
	}
	// codex: the sensor's reading shape; 0.01/0.24 is open; stale (>24h) is unknown → held; nil held
	cx := map[string]any{"provider": "codex", "observed_at": now.Add(-15 * time.Hour).Format(time.RFC3339Nano),
		"windows": map[string]any{"5h": map[string]any{"utilization": 0.01}, "7d": map[string]any{"utilization": 0.24}}}
	if v := codexTank(cx, now, ceil); !v.Open || v.Util != 0.24 {
		t.Fatalf("codex 0.01/0.24 should be open with util 0.24: %+v", v)
	}
	cx["windows"].(map[string]any)["5h"].(map[string]any)["utilization"] = 0.9
	if v := codexTank(cx, now, ceil); v.Open {
		t.Fatalf("codex 0.9 should be held: %+v", v)
	}
	cx["windows"].(map[string]any)["5h"].(map[string]any)["utilization"] = 0.01
	cx["observed_at"] = now.Add(-30 * time.Hour).Format(time.RFC3339Nano)
	if v := codexTank(cx, now, ceil); v.Open {
		t.Fatalf("stale codex reading must hold: %+v", v)
	}
	if v := codexTank(nil, now, ceil); v.Open {
		t.Fatal("nil codex reading must hold")
	}
}

func TestFilterMindsByTank(t *testing.T) {
	tanks := map[string]tankVerdict{
		"claude-code": {Kind: "claude-code", Open: false, Why: "util 0.87 ≥ work ceiling 0.85"},
		"codex":       {Kind: "codex", Open: true, Util: 0.24},
	}
	kindOf := func(pane string) string {
		return map[string]string{"%81": "claude-code", "%18": "codex", "%87": "codex", "%85": ""}[pane]
	}
	minds := []mindView{{Name: "repos-0b", Pane: "%81"}, {Name: "codex-a", Pane: "%18"}, {Name: "codex-b", Pane: "%87"}, {Name: "pilot-b", Pane: "%85"}}
	keep, held := filterMindsByTank(minds, kindOf, tanks)
	if len(keep) != 2 || keep[0].Pane != "%18" || keep[1].Pane != "%87" {
		t.Fatalf("only the codex seats should be routable: %+v", keep)
	}
	if held["claude-code"] != 1 || held["unknown"] != 1 {
		t.Fatalf("held census wrong: %v", held)
	}
	if !anyTankOpen(tanks) {
		t.Fatal("codex tank is open")
	}
	tanks["codex"] = tankVerdict{Kind: "codex"}
	if keep, _ := filterMindsByTank(minds, kindOf, tanks); len(keep) != 0 || anyTankOpen(tanks) {
		t.Fatalf("no tank open → nobody routable: %+v", keep)
	}
	t.Setenv("EIGHT_WORK_CEIL", "0.6")
	if workCeil() != 0.6 {
		t.Fatal("EIGHT_WORK_CEIL not honoured")
	}
	t.Setenv("EIGHT_WORK_CEIL", "nonsense")
	if workCeil() != defaultWorkCeil {
		t.Fatal("bad EIGHT_WORK_CEIL must fall back to the default")
	}
}
