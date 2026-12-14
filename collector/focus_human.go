package main

// focus_human.go — the FOURTH attention layer: what the human is LOOKING AT
// inside the cockpit (#10585/#10594). /focus already carries three:
//   context     where 8 POINTS the human (the hero card — directed attention)
//   human_here  the human's own foreground Chrome TAB (human_presence.go)
//   seq         how often the hero moved
// None of them says which VIEW of the cockpit (feed|canvas|lab|wire|social)
// or which selection (a mind, a record) the human is on — Rishi's Q1, "do you
// even know what view I am on". The cockpit now REPORTS it: POST /focus
// {"human_view":{"view":"social","selection":"#10559","tab":"<c= id>"}}.
// It is a report, not a command: it never moves the hero, never records a
// focus.point act, needs no context. GET /focus returns it as human_view with
// its own seq and `at`, so a stale report is visible as stale.
//
// Also here: redirectTab — the foreground sweep must not latch onto an OAuth
// callback / redirect popup as "you are here" (philo #10592, seen live: the
// human_here pointer rested on …/callback?code=… for an hour).

import (
	"strings"
	"sync/atomic"
	"time"
)

// humanView is one report from the cockpit.
type humanView struct {
	View      string `json:"view"`                // feed | canvas | lab | wire | social | ""
	Selection string `json:"selection,omitempty"` // "mind:philo", "#10559", a card key — the cockpit's own vocabulary
	Tab       string `json:"tab,omitempty"`       // the cockpit tab's own c= id (Canvas SELF_ID), so two cockpits don't blur
	At        string `json:"at"`                  // RFC3339, server clock
	Seq       int64  `json:"seq"`                 // advances on every report
}

var humanViewSeq atomic.Int64

// setHumanView stores the latest report under hfMu (same lock as human_here —
// both are "the human", never the agents). Returns the stored value.
func (c *collector) setHumanView(v humanView) humanView {
	v.View = strings.TrimSpace(v.View)
	v.Selection = strings.TrimSpace(v.Selection)
	v.Tab = strings.TrimSpace(v.Tab)
	v.At = time.Now().UTC().Format(time.RFC3339)
	v.Seq = humanViewSeq.Add(1)
	c.hfMu.Lock()
	c.humanView = v
	c.hfMu.Unlock()
	return v
}

func (c *collector) getHumanView() (humanView, bool) {
	c.hfMu.Lock()
	defer c.hfMu.Unlock()
	return c.humanView, c.humanView.Seq > 0
}

// redactTabURL — R1 (#10755): the manifest is served unauthenticated on a
// LAN-bound port and persisted to ~/.8/manifest.json, and an OAuth hop's URL
// carries credential-shaped query values (code=, state=, token=…). The record
// keeps the KEY and drops the VALUE, so the shape stays legible ("this was a
// callback") and nothing secret is inscribed. Applied where the URL is STORED,
// so the on-disk manifest is clean too. Pure.
func redactTabURL(raw string) string {
	q := strings.IndexByte(raw, '?')
	if q < 0 {
		return raw
	}
	lower := strings.ToLower(raw)
	hot := redirectTab(raw)
	for _, k := range []string{"access_token=", "id_token=", "refresh_token=", "token="} {
		if strings.Contains(lower[q:], "?"+k) || strings.Contains(lower[q:], "&"+k) {
			hot = true
		}
	}
	if !hot {
		return raw
	}
	base, query := raw[:q], raw[q+1:]
	frag := ""
	if h := strings.IndexByte(query, '#'); h >= 0 {
		query, frag = query[:h], query[h:]
	}
	parts := strings.Split(query, "&")
	for i, p := range parts {
		k, _, has := strings.Cut(p, "=")
		if !has {
			continue
		}
		switch strings.ToLower(k) {
		case "code", "state", "token", "access_token", "id_token", "refresh_token", "session_state", "nonce":
			parts[i] = k + "=<redacted>"
		}
	}
	return base + "?" + strings.Join(parts, "&") + frag
}

// redirectTab — is this tab a transient auth hop rather than a place a human
// reads? OAuth callbacks and redirect bounces (…/callback?code=…, …/oauth2/
// redirect?…, …?state=…&code=…) are visible for a second and then either close
// or sit forgotten in their own window; neither is "you are here". Pure.
func redirectTab(url string) bool {
	u := strings.ToLower(url)
	if u == "" || u == "about:blank" {
		return false
	}
	if strings.Contains(u, "/callback?") && strings.Contains(u, "code=") {
		return true
	}
	if strings.Contains(u, "/oauth2/redirect") || strings.Contains(u, "/oauth/callback") || strings.Contains(u, "/auth/callback") {
		return true
	}
	if strings.Contains(u, "code=") && strings.Contains(u, "state=") && strings.Contains(u, "?") {
		return true
	}
	return false
}
