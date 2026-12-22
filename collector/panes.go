package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"time"
)

// paneWitnessLoop — witness tmux pane CREATION so spawns are RECORDED, not guessed
// (the anomaly: %13/%14 appeared and no one could say when/whence). Each scan, a
// pane id we haven't seen before gets a first_seen stamp + a pane.appeared frame;
// a pane that disappears gets pane.vanished. We cannot witness WHO spawned it —
// tmux has no spawn hook — but WHEN it appeared and its initial cmd/title is now
// a witnessed event on the wire, not a reconstruction after the fact. Honest gap:
// attribution (who/why) needs a spawn hook we don't have; appearance we now hold.
func (c *collector) paneWitnessLoop() {
	t := time.NewTicker(5 * time.Second)
	defer t.Stop()
	c.witnessPanes() // seed current panes without announcing them as "appeared"
	for range t.C {
		c.witnessPanes()
	}
}

func (c *collector) witnessPanes() {
	now := time.Now().UTC().Format(time.RFC3339)
	live := map[string]bool{}
	c.pmu.Lock()
	seeded := len(c.panesSeen) > 0 // first scan seeds silently; after that, announce
	for _, p := range tmuxPanes() {
		live[p.ID] = true
		if _, ok := c.panesSeen[p.ID]; !ok {
			c.panesSeen[p.ID] = now
			if seeded {
				c.publish(fmt.Sprintf(`{"session":"panes","origin":"COLLECTOR","frame":{"method":"pane.appeared","params":{"pane":%q,"cmd":%q,"title":%q,"first_seen":%q}}}`, p.ID, p.Cmd, p.Title, now))
			}
		}
	}
	for id := range c.panesSeen {
		if !live[id] {
			delete(c.panesSeen, id)
			if seeded {
				c.publish(fmt.Sprintf(`{"session":"panes","origin":"COLLECTOR","frame":{"method":"pane.vanished","params":{"pane":%q,"at":%q}}}`, id, now))
			}
		}
	}
	c.pmu.Unlock()
	probeTUI(tmuxPanes(), time.Now()) // #897: state + staleness per pane, every tick
	probeProcs(time.Now())            // pid / rss / inspector / context tokens, every ~30s (inspect.go)
	c.autoTap()                       // arm the request tap on every inspected pane (budget.go) — budget flows without a manual /panes/tap
	c.witnessLineage(now)             // boot epoch + %N->uuid lineage + re-mint of stale ledger rows (lineage.go)
	c.syncPaneNames(time.Now())       // reflect names onto pane borders; honour user-owned @mind (names.go)
}

// handlePanes — GET /panes: the witnessed pane roster, each with its first_seen
// (when 8 first observed it). The panopticon witnessing its own host's panes,
// served through the wire so no agent has to shell `tmux list-panes`.
func (c *collector) handlePanes(w http.ResponseWriter, r *http.Request) {
	type paneView struct {
		ID        string `json:"id"`
		Loc       string `json:"loc"`
		Cmd       string `json:"cmd"`
		Title     string `json:"title"`
		FirstSeen string `json:"first_seen"`
		// #436: the pane-witness CONSUMES ~/.8/identity.json — a pane is not
		// just a %N with a title, it is (maybe) a MIND with a lineage. Blank
		// when the pane runs no known claude session (honest, not guessed).
		Canonical string `json:"canonical_name,omitempty"`
		UUID      string `json:"claude_uuid,omitempty"`
		Jsonl     string `json:"jsonl_path,omitempty"`
		// #897: what the pane's TUI shows right now — working|idle|capped|stuck|shell,
		// how long that exact screen has been up, and the modal's reset note.
		State    string `json:"state,omitempty"`
		SameForS int64  `json:"screen_same_for_s"`
		Resets   string `json:"resets,omitempty"`
		ProbedAt string `json:"probed_at,omitempty"`
		// inspect.go: the pane as a pod — its process, weight and debugger.
		Pid       int    `json:"pid,omitempty"`
		RSSMB     int    `json:"rss_mb,omitempty"`
		CtxTokens int64  `json:"context_tokens,omitempty"`
		CtxAt     string `json:"context_at,omitempty"`
		Inspector string `json:"inspector,omitempty"`
		Harness   string `json:"harness,omitempty"`
		Socket    string `json:"socket,omitempty"`  // tmux_sockets.go: the server this pane lives on (multi-socket witness)
		TwinOf    string `json:"twin_of,omitempty"` // twin_rail.go: the OWNER seat this pane is a read-only twin of (its uuid is live in that seat too); "" = owner or alone
	}
	c.pmu.Lock()
	seen := make(map[string]string, len(c.panesSeen))
	for k, v := range c.panesSeen {
		seen[k] = v
	}
	c.pmu.Unlock()
	// pane -> pid -> claude uuid (one tmux call + one ps scan); names are
	// self-declared (#437), jsonl discovered by search — nothing inscribed.
	pidOf := tmuxPanePids(tmuxBin()) // every server this witness probes (tmux_sockets.go)
	uu := paneUUIDs()
	p2u := paneUUIDMap() // twin_rail.go: which panes share a uuid, and who owns the pen
	out := []paneView{}
	for _, p := range tmuxPanes() {
		uuid := uu[pidOf[p.ID]]
		if uuid == "" {
			uuid = p2u[p.ID]
		}
		name, _ := nameForUUID(uuid)
		jsonl := jsonlForUUID(uuid)
		harness := harnessKind(p.Cmd)
		t := tuiOf(p.ID)
		pf := procOf(p.ID)
		out = append(out, paneView{p.ID, p.Loc, p.Cmd, p.Title, seen[p.ID], name, uuid, jsonl, t.State, t.SameForS, t.Resets, t.ProbedAt,
			pf.Pid, pf.RSSMB, pf.CtxTokens, pf.CtxAt, pf.Inspector, harness, p.Socket, twinOf(p.ID, uuid, p2u)})
	}
	w.Header().Set("Content-Type", "application/json")
	reply := map[string]any{"panes": out, "n": len(out), "boot": currentBoot()}
	if multiSocket() {
		reply["sockets"] = socketNames() // ids above are "<socket>/%N"; a bare "%N" means the first one
	}
	_ = json.NewEncoder(w).Encode(reply)
}
