package main

import (
	"encoding/json"
	"fmt"
	"net"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"
)

// ── ORGAN LIVENESS SENSOR ────────────────────────────────────────────────────
// The system must feel its own organs. On 2026-11-30→12-01 the chrome seat died
// and was repaired by hand overnight and NEITHER event left a ledger record for
// 12.5 hours (#10079): the OODA loop had no Observe step for the body itself —
// reborn (#57) marks the collector's own restarts, but a broker or seat dying
// under a live collector was invisible until a mind happened to look.
//
// organwatch TCP-probes each configured broker on an interval and inscribes one
// durable `record` ONLY on a transition (alive→dead, dead→alive). SENSOR-ONLY by
// charter (#10079): it never restarts, rewires or heals anything — actuation is
// ring policy, not a goroutine's reflex. Records are kind `record`, so they are
// never offered, routed or verified (#1088): a visible mark, not new work.
//
// Guards, pattern-copied from reborn.go: the FIRST observation of an organ sets
// a silent baseline (watching is not news); a flapping organ cannot flood the
// ledger (per-organ organMinGap between records — the gap between marks is the
// flap signal, and it stays legible only if not buried); writes happen under
// c.tmu like every other read-modify-write of the work file.

const (
	organBy     = "8-witness"
	organMarker = "organ transition"
	organMinGap = 90 * time.Second
)

// organHostPort — PURE: the dialable host:port of a broker base URL. Empty when
// the base does not parse or carries no port (never guess a default: an organ we
// cannot address is not probed, and silence here is honest).
func organHostPort(base string) string {
	u, err := url.Parse(strings.TrimSpace(base))
	if err != nil || u.Host == "" || u.Port() == "" {
		return ""
	}
	return u.Host
}

// organText — PURE: the record line for one transition.
func organText(id, hostport string, alive bool, since time.Duration) string {
	state := "dead→ALIVE"
	if !alive {
		state = "alive→DEAD"
	}
	dur := "first change since baseline"
	if since > 0 {
		dur = fmt.Sprintf("previous state held %s", since.Round(time.Second))
	}
	return fmt.Sprintf("[%s] %s — organ=%s (%s) %s; %s. Sensor-only: inscribed, not acted on (#10079) — repair is a mind's witnessed act, never this goroutine's reflex.",
		organBy, organMarker, id, hostport, state, dur)
}

// organDue — PURE: inscribe unless this organ's newest mark is younger than
// organMinGap (a flapping port must not flood the ledger).
func organDue(lastMark, now time.Time) bool {
	return lastMark.IsZero() || now.Sub(lastMark) >= organMinGap
}

// scanOrganMarks — PURE: newest organ-transition mark per organ id, and the max
// ledger id. Separated from I/O so the due-decision is unit-testable.
func scanOrganMarks(items []workItem) (max int64, last map[string]time.Time) {
	last = map[string]time.Time{}
	for _, it := range items {
		if it.ID > max {
			max = it.ID
		}
		if it.By != organBy || !strings.Contains(it.Text, organMarker) {
			continue
		}
		ts, err := time.Parse(time.RFC3339, it.TS)
		if err != nil {
			continue
		}
		// the organ id is the structured organ=<id> token the sensor itself wrote
		// ("organ " bare would collide with the marker's own word, test-caught)
		j := strings.Index(it.Text, "organ=")
		if j < 0 {
			continue
		}
		rest := it.Text[j+len("organ="):]
		id := rest
		if i := strings.IndexByte(rest, ' '); i > 0 {
			id = rest[:i]
		}
		if ts.After(last[id]) {
			last[id] = ts
		}
	}
	return max, last
}

// probeTCP — one dial answers "is anything listening". A broker that accepts a
// TCP connection may still be sick, but one that refuses is certainly gone; the
// sensor reports the certain signal and leaves diagnosis to minds.
func probeTCP(hostport string, timeout time.Duration) bool {
	conn, err := net.DialTimeout("tcp", hostport, timeout)
	if err != nil {
		return false
	}
	conn.Close()
	return true
}

// organState tracks one organ between probes.
type organState struct {
	alive bool
	since time.Time
}

// watchOrgans probes every configured broker each interval and inscribes
// transitions. It reads the broker list under brokersMu each pass, so organs
// attached at runtime (/nodes/attach, #1147) are watched without a restart.
func (c *collector) watchOrgans(interval time.Duration) {
	if os.Getenv("EIGHT_NO_SUMMON") == "1" {
		return // a scratch collector shares the real ports; it must not narrate them
	}
	seen := map[string]organState{}
	var mu sync.Mutex
	for {
		c.brokersMu.RLock()
		targets := make([]broker, len(c.brokers))
		copy(targets, c.brokers)
		c.brokersMu.RUnlock()

		now := time.Now().UTC()
		for _, b := range targets {
			hp := organHostPort(b.base)
			if hp == "" {
				continue
			}
			alive := probeTCP(hp, 3*time.Second)
			mu.Lock()
			prev, known := seen[b.id]
			if !known { // silent baseline: watching is not news
				seen[b.id] = organState{alive: alive, since: now}
				mu.Unlock()
				continue
			}
			if prev.alive == alive {
				mu.Unlock()
				continue
			}
			held := now.Sub(prev.since)
			mu.Unlock()
			// advance seen[] ONLY when the mark was written: a suppressed
			// transition must stay detectable, or one fast flap inside the
			// min-gap leaves the organ's newest ledger mark wrong until the
			// next real death (%8 #10276). If the organ returns to prev's
			// state before the gap elapses, nothing was lost: a flap inside
			// the gap is noise, not state.
			if c.inscribeOrgan(b.id, hp, alive, held, now) {
				mu.Lock()
				seen[b.id] = organState{alive: alive, since: now}
				mu.Unlock()
			}
		}
		time.Sleep(interval)
	}
}

// inscribeOrgan appends one transition record under c.tmu and reports whether
// it wrote — the caller advances its state only on true. Best-effort, like
// witnessReborn: a sensor-write failure must never wedge the probe loop.
func (c *collector) inscribeOrgan(id, hostport string, alive bool, held time.Duration, now time.Time) bool {
	c.tmu.Lock()
	defer c.tmu.Unlock()

	var items []workItem
	b, err := os.ReadFile(workFile())
	if err != nil || json.Unmarshal(b, &items) != nil {
		return false // torn ledger is writeWork's problem, never overwritten by a sensor
	}
	max, last := scanOrganMarks(items)
	if !organDue(last[id], now) {
		return false
	}
	rec := workItem{
		ID:     max + 1,
		Kind:   "record",
		Status: "done",
		By:     organBy,
		TS:     now.Format(time.RFC3339),
		Epoch:  currentEpoch(),
		Text:   organText(id, hostport, alive, held),
	}
	writeWork(append(items, rec))
	return true
}
