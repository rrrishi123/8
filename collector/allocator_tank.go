package main

// allocator_tank.go — FUEL PER KIND (Rishi, 2026-12-08/09): "limits are like
// fuel"; "till 85% usage you can still go, all of you"; "why did you all stop?".
//
// What happened: the beat gate held on phase=="conserve" (budgetAllowsAllocator),
// which the claude tank entered at 7d≈0.73 on 2026-12-07 21:06Z. From then on
// nothing routed and nobody was woken — every mind answered a human broadcast and
// went back to idle (#10499). The hold was GLOBAL on ONE tank: it did not know the
// codex seats sat at 0.01/0.24 (#10497), nor that the operator had set a working
// ceiling above the conserve line (#10500).
//
// Two changes, both pure and tested:
//   1. The operator's WORKING CEILING replaces the phase as the hold line:
//      EIGHT_WORK_CEIL (default 0.85 — Rishi's word; the hard cap stays Cap).
//      Phase stays advisory (it still flows to the minds as work.phase).
//   2. The todo-router (slice-3) routes PER KIND: a claimable offer goes only to a
//      mind whose own tank is open — claude seats on the claude verdict, codex
//      seats on the codex verdict — so conserve on one tank no longer idles the
//      seats with fuel. A seat of unknown kind has no tank and gets no offer
//      (fail-closed, the same posture as a nil verdict). The beat organs that wake
//      named minds (slice-1/2) keep the claude gate unchanged.

import (
	"fmt"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"
)

// defaultWorkCeil — the operator's working ceiling on a tank's live utilization.
const defaultWorkCeil = 0.85

// codexTankStale — a codex reading older than this is unknown, not idle: the
// local rollout sensor only writes on a model call, so a day without one tells
// us nothing about the window that may have reset meanwhile.
const codexTankStale = 24 * time.Hour

func workCeil() float64 {
	if v, err := strconv.ParseFloat(os.Getenv("EIGHT_WORK_CEIL"), 64); err == nil && v > 0 && v <= 1 {
		return v
	}
	return defaultWorkCeil
}

// liveUtil — the highest utilization among the windows that are still live.
// An "expired" window (#74) is a number about a period that ended; it must not
// hold anyone. No live window → 0 (the gate then rests on gated/stale alone).
func liveUtil(w map[string]budgetWindow) float64 {
	var u float64
	for _, win := range w {
		if win.Status == "expired" {
			continue
		}
		if win.Utilization > u {
			u = win.Utilization
		}
	}
	return u
}

// tankVerdict — one kind's fuel, as the router sees it.
type tankVerdict struct {
	Kind string  `json:"kind"`
	Open bool    `json:"open"`
	Util float64 `json:"util"`
	Why  string  `json:"why,omitempty"`
}

// claudeTank — the claude seats' tank from the collector's own budget verdict.
// nil / gated / stale hold exactly as before; the phase no longer does — the
// ceiling does.
func claudeTank(b *budget, now time.Time, ceil float64) tankVerdict {
	v := tankVerdict{Kind: "claude-code"}
	if b == nil {
		v.Why = "no budget verdict (fail-closed)"
		return v
	}
	if b.Gated {
		v.Why = b.Reason
		return v
	}
	t, err := time.Parse(time.RFC3339, b.ObservedAt)
	if err != nil || now.Sub(t) > allocatorBudgetStale {
		v.Why = fmt.Sprintf("budget verdict stale/unparseable (observed %q)", b.ObservedAt)
		return v
	}
	v.Util = liveUtil(b.Windows)
	if v.Util >= ceil {
		v.Why = fmt.Sprintf("util %.2f ≥ work ceiling %.2f (EIGHT_WORK_CEIL)", v.Util, ceil)
		return v
	}
	v.Open = true
	return v
}

// codexTank — the codex seats' tank from the local rollout sensor's reading
// (codexReading: provider/plan/observed_at/windows{5h,7d}{utilization}).
func codexTank(cx map[string]any, now time.Time, ceil float64) tankVerdict {
	v := tankVerdict{Kind: "codex"}
	if cx == nil {
		v.Why = "no codex verdict (fail-closed)"
		return v
	}
	t, err := time.Parse(time.RFC3339Nano, stringValue(cx["observed_at"]))
	if err != nil || now.Sub(t) > codexTankStale {
		v.Why = fmt.Sprintf("codex verdict stale/unparseable (observed %q)", stringValue(cx["observed_at"]))
		return v
	}
	wins, _ := cx["windows"].(map[string]any)
	for _, w := range wins {
		m, _ := w.(map[string]any)
		if u, ok := m["utilization"].(float64); ok && u > v.Util {
			v.Util = u
		}
	}
	if v.Util >= ceil {
		v.Why = fmt.Sprintf("util %.2f ≥ work ceiling %.2f (EIGHT_WORK_CEIL)", v.Util, ceil)
		return v
	}
	v.Open = true
	return v
}

// tanks — every kind's verdict now.
func (c *collector) tanks(now time.Time) map[string]tankVerdict {
	ceil := workCeil()
	cx, _ := codexReading()
	return map[string]tankVerdict{
		"claude-code": claudeTank(c.budgetNow(), now, ceil),
		"codex":       codexTank(cx, now, ceil),
	}
}

func anyTankOpen(t map[string]tankVerdict) bool {
	for _, v := range t {
		if v.Open {
			return true
		}
	}
	return false
}

// filterMindsByTank — PURE: keep the minds whose kind's tank is open. kindOf maps
// a pane to its harness kind ("" = unknown → no tank → held). Returns the kept
// minds and, per kind, how many were held (for the log line).
func filterMindsByTank(minds []mindView, kindOf func(pane string) string, t map[string]tankVerdict) ([]mindView, map[string]int) {
	held := map[string]int{}
	var keep []mindView
	for _, m := range minds {
		k := kindOf(m.Pane)
		if v, ok := t[k]; ok && v.Open {
			keep = append(keep, m)
			continue
		}
		if k == "" {
			k = "unknown"
		}
		held[k]++
	}
	return keep, held
}

// paneKinds — one tmux read for the whole pass (paneKind re-lists per call).
func paneKinds() func(pane string) string {
	kinds := map[string]string{}
	for _, p := range tmuxPanes() {
		kinds[p.ID] = harnessKind(p.Cmd)
	}
	return func(pane string) string { return kinds[pane] }
}

func openTanks(t map[string]tankVerdict) []string {
	var out []string
	for k, v := range t {
		if v.Open {
			out = append(out, k)
		}
	}
	return out
}

// tankWhy — one line naming why every tank is held (for the social.held frame).
func tankWhy(t map[string]tankVerdict) string {
	var parts []string
	for k, v := range t {
		if !v.Open {
			parts = append(parts, k+": "+v.Why)
		}
	}
	sort.Strings(parts)
	return strings.Join(parts, "; ")
}
