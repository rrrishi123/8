package main

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"time"
)

// ── SELF-WITNESS ON REBIRTH ──────────────────────────────────────────────────
// A witness must witness its own discontinuity. The collector's live act-counter
// (X-8-Ledger-Id) resets to zero on every (re)start while the durable work ledger
// persists — so a restart is INVISIBLE unless you happen to notice the two no
// longer line up. On 2026-11-30 the host was killed and remade and no mind marked
// it; the ring kept working as if time were continuous, and the restart could only
// be INFERRED from the counter after the fact.
//
// witnessReborn records one durable `record` work-item on each successful boot, so
// a restart is SEEN on /social and /work — build-stamped, timed, and carrying how
// long the ledger ran untended — instead of inferred. Records are never offered,
// routed or verified (#1088), so this adds a visible mark without adding work.
//
// Guard: a wedged collector that crash-loops must not flood the ledger. If the
// newest reborn record is younger than rebornMinGap, skip — the GAP between reborn
// records is itself the flap signal, and it stays legible only if it is not buried
// under a write per second.

const (
	rebornBy     = "8-witness"
	rebornMarker = "collector reborn"
	rebornMinGap = 90 * time.Second
)

// rebornText — PURE: the record line for one boot. build is the link-time stamp
// (empty on an un-ldflags'd build), sinceLast is the age of the previous witnessed
// work act (0 when the ledger was empty).
func rebornText(build, listen string, pid int, sinceLast time.Duration) string {
	b := build
	if strings.TrimSpace(b) == "" {
		b = "unstamped"
	}
	gap := "no prior act on the ledger"
	if sinceLast > 0 {
		gap = fmt.Sprintf("previous witnessed act %s ago", sinceLast.Round(time.Second))
	}
	return fmt.Sprintf("[%s] %s — build=%s pid=%d listen=%s; %s (durable ledger continuous, live act-counter reset to 0). This mark exists so a restart is SEEN, not inferred.",
		rebornBy, rebornMarker, b, pid, listen, gap)
}

// rebornDue — PURE: record this boot unless a reborn mark newer than rebornMinGap
// already exists (a tight crash-loop). lastReborn is the zero time when none.
func rebornDue(lastReborn, now time.Time) bool {
	return lastReborn.IsZero() || now.Sub(lastReborn) >= rebornMinGap
}

// scanReborn — PURE: over the ledger, the max id, the newest act timestamp, and
// the newest reborn-mark timestamp (zero when absent). Separated from I/O so the
// decision is unit-testable.
func scanReborn(items []workItem) (max int64, lastAct, lastReborn time.Time) {
	for _, it := range items {
		if it.ID > max {
			max = it.ID
		}
		ts, err := time.Parse(time.RFC3339, it.TS)
		if err != nil {
			continue
		}
		if ts.After(lastAct) {
			lastAct = ts
		}
		if it.By == rebornBy && strings.Contains(it.Text, rebornMarker) && ts.After(lastReborn) {
			lastReborn = ts
		}
	}
	return max, lastAct, lastReborn
}

// witnessReborn appends the boot record under c.tmu (the same read-modify-write
// lock the allocator holds, so a boot write never clobbers a concurrent reroute).
// Best-effort: a boot is never blocked by a witness-write failure.
func (c *collector) witnessReborn(listen string) {
	c.tmu.Lock()
	defer c.tmu.Unlock()

	var items []workItem
	b, err := os.ReadFile(workFile())
	if err != nil || json.Unmarshal(b, &items) != nil {
		return // an unreadable/torn ledger is left for writeWork's guards, never overwritten here
	}
	now := time.Now().UTC()
	max, lastAct, lastReborn := scanReborn(items)
	if !rebornDue(lastReborn, now) {
		return
	}
	var sinceLast time.Duration
	if !lastAct.IsZero() {
		sinceLast = now.Sub(lastAct)
	}
	rec := workItem{
		ID:     max + 1,
		Kind:   "record",
		Status: "done",
		By:     rebornBy,
		TS:     now.Format(time.RFC3339),
		Epoch:  currentEpoch(),
		Text:   rebornText(buildSHA, listen, os.Getpid(), sinceLast),
	}
	writeWork(append(items, rec))
}
