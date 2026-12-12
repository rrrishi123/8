package main

import (
	"os"
	"strconv"
	"time"
)

// ── research verdict on the window that is LIVE ──────────────────────────────
//
// The flip switch was written when every plan reported a 5h window: research
// while 5h < ceiling, conserve above. The Max 20x plan reports NO 5h window —
// weekly only (operator, 2026-12-07; the sensor sees windows [7d] alone). Reading
// Windows["5h"] on such a plan yields the zero value, so five_h_util was 0,
// research_ok was unconditionally true and the fleet could never conserve short of
// the 0.95 hard cap. The verdict now keys on the window that is LIVE:
//
//	5h live     — unchanged: util < ceiling. A host whose account still reports
//	              5h (the linux peer) behaves exactly as before; no plan-tier
//	              config, the headers decide.
//	5h EXPIRED  — budgetVerdict marks a 5h whose reset_at has passed as status
//	              "expired" with utilization 0 (#74). That is not a live window:
//	              it falls through to the week, else an expired-but-present 5h
//	              would pin research through the very stale path #74 killed.
//	7d only     — PACE: util < elapsed_fraction_of_week + slack. A week burned
//	              evenly sits on the elapsed line; slack (default 0.15) is the
//	              lead the fleet may take before it conserves. At week start the
//	              whole allowance IS the slack — a deliberate burst floor, pinned
//	              in tests (hour one: 0.14 ok, 0.16 conserve). A flat ceiling is
//	              wrong here: 50% on Thursday is healthy, 50% on Monday is not.
//	              Unknown reset (ResetInS <= 0: header absent/unparsable) — no
//	              elapsed can be derived, so the flat ceiling is used and the
//	              verdict carries a Note; never a zero elapsed that would conserve
//	              a healthy fleet.
//	no windows  — no evidence: research, window "none" (never block on absence
//	              of evidence, same stance as budgetAllows).
//
// The verdict names its window and the line it was held to; the body's
// research_ceil IS that line, whichever rule ran, so a consumer never reads the
// flat default while the pace line decided.

const weekSeconds = 7 * 24 * 3600

type researchVerdict struct {
	OK     bool
	Window string  // "5h" | "7d" | "none"
	Util   float64 // utilization of that window (0 for none)
	Line   float64 // the threshold the verdict compared against (0 for none)
	Note   string  // why a fallback was taken, "" when the rule ran cleanly
}

// researchSlack7d — EIGHT_RESEARCH_SLACK_7D in (0,1], default 0.15.
func researchSlack7d() float64 {
	if v := os.Getenv("EIGHT_RESEARCH_SLACK_7D"); v != "" {
		if f, err := strconv.ParseFloat(v, 64); err == nil && f > 0 && f <= 1 {
			return f
		}
	}
	return 0.15
}

// liveWindow — present, not marked expired, and (when a reset is known) not past it.
func liveWindow(w map[string]budgetWindow, name string) (budgetWindow, bool) {
	win, ok := w[name]
	if !ok || win.Status == "expired" {
		return budgetWindow{}, false
	}
	if win.ResetAt != "" && win.ResetInS < 0 {
		return budgetWindow{}, false
	}
	return win, true
}

func researchPace(w map[string]budgetWindow, ceil, slack float64, now time.Time) researchVerdict {
	if five, ok := liveWindow(w, "5h"); ok {
		return researchVerdict{OK: five.Utilization < ceil, Window: "5h", Util: five.Utilization, Line: ceil}
	}
	if week, ok := w["7d"]; ok {
		if week.ResetInS <= 0 {
			return researchVerdict{OK: week.Utilization < ceil, Window: "7d", Util: week.Utilization, Line: ceil,
				Note: "7d reset unknown: no elapsed fraction, flat ceiling used"}
		}
		elapsed := 1 - float64(week.ResetInS)/float64(weekSeconds)
		if elapsed < 0 {
			elapsed = 0
		}
		if elapsed > 1 {
			elapsed = 1
		}
		line := elapsed + slack
		return researchVerdict{OK: week.Utilization < line, Window: "7d", Util: week.Utilization, Line: line}
	}
	return researchVerdict{OK: true, Window: "none"}
}
