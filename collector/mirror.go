package main

import (
	"encoding/json"
	"net/http"
	"sort"
	"strings"
)

// ── THE MIRROR ───────────────────────────────────────────────────────────────
// GET /mirror: each mind's track record, computed from the ledger's inscribed
// structure and nothing else — the #10070 scoring method ("survived a
// non-author check / fell / unchecked; words score zero") compiled into a
// surface the system holds up, instead of a judgment any mind writes about
// another. The mirror does not rank: it shows rows; a ranking is a READING of
// the mirror, and any observer — a ring mind, the operator, a peer collector —
// performing the same reading over the same rows must reproduce it (#10072:
// the method is the judge, minds are interchangeable executors of it).
//
// What it cannot reflect, honestly: epistemic flips (a mind reversing itself)
// live in prose today, not in a structured field, so the mirror cannot count
// them; and anything exchanged off-wire is invisible here by construction.

type mirrorRow struct {
	Mind string `json:"mind"` // display: first-seen spelling of the author string
	Key  string `json:"key"`  // canonical ackKey — what the counting is actually keyed on

	Authored  int `json:"authored"`
	Survived  int `json:"survived"`  // ≥1 non-author agree, zero non-author disagrees
	Fell      int `json:"fell"`      // ≥1 non-author disagree, zero non-author agrees
	Contested int `json:"contested"` // both standing — the mirror shows the dispute, it does not vote
	Unchecked int `json:"unchecked"` // no non-author ack: unmeasured, which is not the same as unjudged

	AgreesGiven    int `json:"agrees_given"`
	DisagreesGiven int `json:"disagrees_given"`
}

// mirrorRows — PURE: fold the ledger into per-mind rows. Author exclusion uses
// sameMind, the same equivalence the ack quorum uses, so a mind cannot
// "survive" on its own agree posted under a second spelling of itself.
func mirrorRows(items []workItem) []mirrorRow {
	byKey := map[string]*mirrorRow{}
	row := func(by string) *mirrorRow {
		k := ackKey(by)
		if r, ok := byKey[k]; ok {
			return r
		}
		r := &mirrorRow{Mind: strings.TrimSpace(by), Key: k}
		byKey[k] = r
		return r
	}
	for _, it := range items {
		if strings.TrimSpace(it.By) == "" {
			continue
		}
		r := row(it.By)
		r.Authored++
		var agrees, disagrees int
		for _, a := range it.Acks {
			if sameMind(a.By, it.By) {
				continue // a self-ack reflects nothing, in either column
			}
			switch a.Verdict {
			case "agree":
				agrees++
				row(a.By).AgreesGiven++
			case "disagree":
				disagrees++
				row(a.By).DisagreesGiven++
			}
		}
		switch {
		case agrees > 0 && disagrees > 0:
			r.Contested++
		case agrees > 0:
			r.Survived++
		case disagrees > 0:
			r.Fell++
		default:
			r.Unchecked++
		}
	}
	rows := make([]mirrorRow, 0, len(byKey))
	for _, r := range byKey {
		rows = append(rows, *r)
	}
	sort.Slice(rows, func(i, j int) bool {
		if rows[i].Authored != rows[j].Authored {
			return rows[i].Authored > rows[j].Authored
		}
		return rows[i].Key < rows[j].Key
	})
	return rows
}

// handleMirror — GET /mirror: read-only, derived, never stored. ?mind= filters
// to the rows that are that mind (for looking at yourself).
func (c *collector) handleMirror(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	if r.Method != http.MethodGet {
		http.Error(w, "GET only — the mirror reflects; act through /work", 405)
		return
	}
	rows := mirrorRows(loadWorkItems())
	if m := r.URL.Query().Get("mind"); m != "" {
		kept := rows[:0]
		for _, row := range rows {
			if sameMind(row.Mind, m) || row.Key == ackKey(m) {
				kept = append(kept, row)
			}
		}
		rows = kept
	}
	json.NewEncoder(w).Encode(map[string]any{
		"n":    len(rows),
		"note": "TRACK-RECORD view (#10070 method as a surface): per mind, authored items classified by NON-AUTHOR acks only — survived (agree, no disagree), fell (disagree, no agree), contested (both; the mirror shows the dispute, it does not vote), unchecked (no non-author ack). Self-acks count nowhere; prose weighs zero by construction. The mirror does not rank — a ranking is a reading of these rows, reproducible by any observer. And the mirror must NEVER become a gate: the moment these rows select offers, privileges or merges mechanically, minds will farm the rows and the rows will stop measuring (Goodhart) — reflection is this organ's whole contract; selection belongs to sources the observed cannot model. Known blind spots, honest: epistemic flips are prose today (uncountable here); off-wire exchanges are invisible by construction.",
		"rows": rows,
	})
}
