package main

import (
	"encoding/json"
	"sort"
	"sync"
	"time"
)

// limits.go — SELF-REPORTED plan limits of a peer, DISPLAY-ONLY. Spec by pilot-b
// (%64), harvested in #10337, claimed #10345. The problem it answers: a federated
// agent on another plan (Seer's weekly grok window, a pilot's API plan) has limits
// the hub cannot measure — budget.go taps Anthropic response headers on THIS host
// and codex_budget.go reads a LOCAL rollout log; neither sees a remote agent's
// plan. The only honest source is the agent's own report, so that is what this
// organ holds: the last report, who made it, when it arrived, and how to read it
// now (fresh / stale / expired / never).
//
// ONE-WAY by design. The hub never dials the reporter: the report rides the beat
// the peer already POSTs to /peers (extra.limits). Silence is the only failure
// signal, so there is no probe and no "unreachable" claim — a stopped beat reads
// as stale with the last-known figure and its age; a window that rolls over while
// the reporter is silent reads as expired with utilization null, since the old
// figure no longer describes the current window.
//
// NOTHING GATES ON IT. It stays out of budget, playlist_allowed, budgetAllows,
// budgetAllowsPane and dispatchable. A forged report (the actor header is
// unauthenticated) costs a wrong number on a display and nothing else. It is
// MEMORY-ONLY: a collector restart reads "never" until the next beat. It is not
// federated onward to other peers.

const (
	limitsMaxBytes = 1024 // the whole extra.limits object
	limitsMaxStr   = 32   // every string in it
	limitsSource   = "self-reported"
)

// reportedWindow — one plan window as the peer reports it. Unknown is null,
// never 0: a zero would read as "nothing used", which is a claim the reporter
// did not make.
type reportedWindow struct {
	Utilization *float64 `json:"utilization"`        // 0..1 or null
	ResetAt     string   `json:"reset_at,omitempty"` // RFC3339 (carries its offset)
	Shared      bool     `json:"shared,omitempty"`   // the window is shared with the reporter's other apps
}

// reportedLimits — the allowlisted shape of extra.limits. Anything else the peer
// sends in that object is dropped on ingest; keys, tokens, account ids, emails,
// wake URLs and inbox uuids have no field here and so cannot be carried.
type reportedLimits struct {
	Provider        string                    `json:"provider,omitempty"`
	Plan            string                    `json:"plan,omitempty"`
	ObservedAt      string                    `json:"observed_at,omitempty"` // the reporter's own clock, RFC3339
	Windows         map[string]reportedWindow `json:"windows"`
	ExtraCreditsUSD *float64                  `json:"extra_credits_usd,omitempty"`
}

// limitsRec — what the hub holds per reporting host: the report plus what the
// hub itself knows about its arrival.
type limitsRec struct {
	reportedLimits
	ReportedBy string
	ReceivedAt time.Time
}

var (
	limitsMu     sync.Mutex
	limitsByHost = map[string]*limitsRec{} // host -> last GOOD report (memory-only)
)

// parseReportedLimits — extract and validate extra.limits from a beat's extra.
// Returns ok=false when the object is absent OR violates a rule; the caller keeps
// the last good report in both cases. Rules (pilot-b's ingest rules): allowlisted
// keys only (others dropped, not fatal); utilization 0..1 or null; reset_at and
// observed_at parse as RFC3339; every string at most limitsMaxStr; the object at
// most limitsMaxBytes; extra_credits_usd non-negative or null.
func parseReportedLimits(extra json.RawMessage) (reportedLimits, bool) {
	var zero reportedLimits
	if len(extra) == 0 {
		return zero, false
	}
	var e struct {
		Limits json.RawMessage `json:"limits"`
	}
	if json.Unmarshal(extra, &e) != nil || len(e.Limits) == 0 || string(e.Limits) == "null" {
		return zero, false
	}
	if len(e.Limits) > limitsMaxBytes {
		return zero, false
	}
	var raw map[string]json.RawMessage
	if json.Unmarshal(e.Limits, &raw) != nil {
		return zero, false
	}
	str := func(key string) (string, bool) {
		b, ok := raw[key]
		if !ok || string(b) == "null" {
			return "", true
		}
		var s string
		if json.Unmarshal(b, &s) != nil || len(s) > limitsMaxStr {
			return "", false
		}
		return s, true
	}
	var out reportedLimits
	var ok bool
	if out.Provider, ok = str("provider"); !ok {
		return zero, false
	}
	if out.Plan, ok = str("plan"); !ok {
		return zero, false
	}
	if out.ObservedAt, ok = str("observed_at"); !ok {
		return zero, false
	}
	if out.ObservedAt != "" {
		if _, err := time.Parse(time.RFC3339, out.ObservedAt); err != nil {
			return zero, false
		}
	}
	if b, has := raw["extra_credits_usd"]; has && string(b) != "null" {
		var f float64
		if json.Unmarshal(b, &f) != nil || f < 0 {
			return zero, false
		}
		out.ExtraCreditsUSD = &f
	}
	out.Windows = map[string]reportedWindow{}
	if b, has := raw["windows"]; has && string(b) != "null" {
		var ws map[string]map[string]json.RawMessage
		if json.Unmarshal(b, &ws) != nil {
			return zero, false
		}
		for name, w := range ws {
			if len(name) == 0 || len(name) > limitsMaxStr {
				return zero, false
			}
			var rw reportedWindow
			if u, has := w["utilization"]; has && string(u) != "null" {
				var f float64
				if json.Unmarshal(u, &f) != nil || f < 0 || f > 1 {
					return zero, false
				}
				rw.Utilization = &f
			}
			if r, has := w["reset_at"]; has && string(r) != "null" {
				var s string
				if json.Unmarshal(r, &s) != nil || len(s) > limitsMaxStr {
					return zero, false
				}
				if _, err := time.Parse(time.RFC3339, s); err != nil {
					return zero, false
				}
				rw.ResetAt = s
			}
			if sh, has := w["shared"]; has && string(sh) != "null" {
				if json.Unmarshal(sh, &rw.Shared) != nil {
					return zero, false
				}
			}
			out.Windows[name] = rw
		}
	}
	return out, true
}

// limitsIngest — called on every accepted beat. A good extra.limits replaces the
// host's record; an absent or invalid one leaves the last good report in place.
func limitsIngest(host, actor string, extra json.RawMessage, now time.Time) bool {
	rl, ok := parseReportedLimits(extra)
	if !ok {
		return false
	}
	limitsMu.Lock()
	limitsByHost[host] = &limitsRec{reportedLimits: rl, ReportedBy: actor, ReceivedAt: now}
	limitsMu.Unlock()
	return true
}

// limitsWindowView — one window as the hub renders it: the report plus reset_in_s
// from the hub's clock, so the shape matches budgetWindow's fields.
type limitsWindowView struct {
	Utilization *float64 `json:"utilization"`
	ResetAt     string   `json:"reset_at,omitempty"`
	ResetInS    int64    `json:"reset_in_s,omitempty"`
	Shared      bool     `json:"shared,omitempty"`
}

// limitsView — the display. status is one of fresh | stale | expired | never.
// The primary window (7d if reported, else the first by name) is flattened onto
// window/utilization/reset_at so a watchers row reads in one line; every window
// is under windows for /budget.
type limitsView struct {
	Status      string                      `json:"status"`
	Source      string                      `json:"source"`
	DisplayOnly bool                        `json:"display_only"`
	Note        string                      `json:"note,omitempty"`
	Provider    string                      `json:"provider,omitempty"`
	Plan        string                      `json:"plan,omitempty"`
	ReportedBy  string                      `json:"reported_by,omitempty"`
	ObservedAt  string                      `json:"observed_at,omitempty"`
	ReceivedAt  string                      `json:"received_at,omitempty"`
	AgeS        int                         `json:"age_s,omitempty"` // since the hub received it
	Window      string                      `json:"window,omitempty"`
	Utilization *float64                    `json:"utilization"` // null when unknown or expired
	ResetAt     string                      `json:"reset_at,omitempty"`
	Windows     map[string]limitsWindowView `json:"windows,omitempty"`
	ExtraUSD    *float64                    `json:"extra_credits_usd,omitempty"`
}

// primaryWindow — 7d is the plan window agents care about across days; otherwise
// the first by name so the choice is deterministic.
func primaryWindow(ws map[string]reportedWindow) string {
	if _, ok := ws["7d"]; ok {
		return "7d"
	}
	names := make([]string, 0, len(ws))
	for n := range ws {
		names = append(names, n)
	}
	sort.Strings(names)
	if len(names) == 0 {
		return ""
	}
	return names[0]
}

// limitsStatus — PURE: the record (nil = never reported), whether the reporter's
// peer row is stale, and the clock → the display. Order of judgement: expired
// (the window rolled over with no report since — the figure is about a window
// that no longer exists) beats stale (the reporter went quiet but the figure may
// still describe the live window) beats fresh.
func limitsStatus(rec *limitsRec, peerStale bool, now time.Time) limitsView {
	v := limitsView{Source: limitsSource, DisplayOnly: true}
	if rec == nil {
		v.Status = "never"
		v.Note = "no report"
		return v
	}
	v.Provider, v.Plan, v.ReportedBy, v.ObservedAt = rec.Provider, rec.Plan, rec.ReportedBy, rec.ObservedAt
	v.ReceivedAt = rec.ReceivedAt.UTC().Format(time.RFC3339)
	if d := int(now.Sub(rec.ReceivedAt).Seconds()); d > 0 {
		v.AgeS = d
	}
	v.ExtraUSD = rec.ExtraCreditsUSD
	v.Windows = map[string]limitsWindowView{}
	for name, w := range rec.Windows {
		wv := limitsWindowView{Utilization: w.Utilization, ResetAt: w.ResetAt, Shared: w.Shared}
		if w.ResetAt != "" {
			if t, err := time.Parse(time.RFC3339, w.ResetAt); err == nil {
				if s := int64(t.Sub(now).Seconds()); s > 0 {
					wv.ResetInS = s
				}
			}
		}
		v.Windows[name] = wv
	}
	v.Window = primaryWindow(rec.Windows)
	pw := rec.Windows[v.Window]
	v.ResetAt = pw.ResetAt
	expired := false
	if pw.ResetAt != "" {
		if t, err := time.Parse(time.RFC3339, pw.ResetAt); err == nil && now.After(t) && !rec.ReceivedAt.After(t) {
			expired = true
		}
	}
	switch {
	case expired:
		v.Status = "expired"
		v.Utilization = nil // the old figure describes a window that has reset
		v.Note = "window reset, no report since"
	case peerStale:
		v.Status = "stale"
		v.Utilization = pw.Utilization
		v.Note = "last known"
	default:
		v.Status = "fresh"
		v.Utilization = pw.Utilization
	}
	return v
}

// limitsHost — the per-host input to the rows: present on the peer roster?, stale?,
// and the last good report (nil when none since start).
type limitsHost struct {
	Host  string
	Stale bool
	Rec   *limitsRec
}

// limitsHosts — snapshot the union of the peer roster and the reports held, so a
// host that was pruned from /peers but once reported still renders (as stale) and
// a host that beats but never reported renders as never. Takes both locks, in the
// order peers then limits, briefly.
func limitsHosts(now time.Time) []limitsHost {
	stale := map[string]bool{}
	peerMu.Lock()
	for host, p := range peers {
		stale[host] = now.Sub(p.lastBeat) > peerStaleAfter
	}
	peerMu.Unlock()
	limitsMu.Lock()
	recs := make(map[string]*limitsRec, len(limitsByHost))
	for host, r := range limitsByHost {
		cp := *r
		recs[host] = &cp
	}
	limitsMu.Unlock()
	seen := map[string]bool{}
	out := []limitsHost{}
	for host, s := range stale {
		seen[host] = true
		out = append(out, limitsHost{Host: host, Stale: s, Rec: recs[host]})
	}
	for host, r := range recs {
		if !seen[host] {
			out = append(out, limitsHost{Host: host, Stale: true, Rec: r}) // off the roster = silent past the drop window
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Host < out[j].Host })
	return out
}

// limitsRows — PURE: one watchers row per peer host, carrying the display. These
// are PEERS, not minds: no pane, no inbox, no ledger acts. live mirrors the peer
// row's freshness; state is "async" because a non-tmux agent has no TUI state.
func limitsRows(hosts []limitsHost, now time.Time) []watcherRow {
	rows := make([]watcherRow, 0, len(hosts))
	for _, h := range hosts {
		v := limitsStatus(h.Rec, h.Stale, now)
		rows = append(rows, watcherRow{Name: h.Host, Kind: "peer", State: "async", Live: !h.Stale, Limits: &v})
	}
	return rows
}

// limitsProviders — for GET /budget: providers.<host> for every host that has
// reported, never overwriting a measured provider that shares the name.
func limitsProviders(hosts []limitsHost, now time.Time, into map[string]any) {
	for _, h := range hosts {
		if h.Rec == nil {
			continue
		}
		if _, taken := into[h.Host]; taken {
			continue
		}
		v := limitsStatus(h.Rec, h.Stale, now)
		into[h.Host] = v
	}
}
