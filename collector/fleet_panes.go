package main

// fleet_panes.go — the AGGREGATOR organ for panes (#11371 build order (6)):
// other hosts' panes appear on this witness the way their TABS already do.
//
// Today a peer's beat (peer_join.go / scripts/peer-beat.sh) carries hostres,
// the tab MANIFEST and extra.{budget,build,drive}; the cockpit renders a lane
// per peer from /peers. Panes were the missing organ: a host's minds were
// visible only to its own hub. This file adds ONE more organ to the same beat,
// merged with the same per-organ freshness rule the manifest and the budget
// already use (peers.go handlePeers), and ONE read door, GET /panes/fleet,
// that lists every host's panes beside this host's own.
//
// INVARIANTS (ooad-witness, #11350/#11351):
//   - bounded: a beat carries at most fleetPanesMax rows, each projected to the
//     fields a card needs (no screens, no transcript paths, uuid as 8 chars) and
//     a title cut to fleetTitleMax runes; `total` always says how many the host
//     really has, so a cut is VISIBLE ("256 of 400"), never silent. The rest is
//     reachable through the host's own /panes (its Addr rides on the beat).
//   - everything visible: a host whose beat carries no panes organ still appears
//     with panes_organ=false; a host gone quiet shows stale=true for peerStaleAfter
//     and is pruned only past peerDropAfter — the same ageing /peers applies.
//   - composable ids: a remote row's id is "<host>/<id as the host prints it>"
//     ("<host>/%N" or "<host>/<socket>/%N"); splitPaneHost already reads both,
//     so a remote row drives through handlePanesSend's host partition and the
//     relay queue unchanged — the peer's OWN rails judge the send.
//   - lego: nothing in handlePanes, handlePeers' GET or the cockpit's existing
//     readers changes shape; the organ is additive (open-closed).

import (
	"encoding/json"
	"net/http"
	"os"
	"sort"
	"time"
)

const (
	fleetPanesMax = 256 // rows per beat; `total` carries the true count
	fleetTitleMax = 80  // runes of title per row
)

// fleetPane is the projection of one pane that travels in a beat and is served
// by /panes/fleet. It is a strict subset of handlePanes' paneView.
type fleetPane struct {
	ID        string `json:"id"` // as the owning host prints it: "%N" or "<socket>/%N"; qualified with "<host>/" on the way out
	Socket    string `json:"socket,omitempty"`
	Cmd       string `json:"cmd"`
	Title     string `json:"title,omitempty"`
	Harness   string `json:"harness,omitempty"`
	State     string `json:"state,omitempty"`
	RSSMB     int    `json:"rss_mb,omitempty"`
	Canonical string `json:"canonical_name,omitempty"`
	UUID8     string `json:"uuid8,omitempty"`
}

// fleetPanesOrgan is the `panes` member of a beat.
type fleetPanesOrgan struct {
	Total int         `json:"total"`
	Panes []fleetPane `json:"panes"`
	At    string      `json:"at,omitempty"` // when the owning host read its tmux (RFC3339)
}

// projectFleetPanes bounds and normalises rows for a beat: stable order by id,
// at most max rows (0 = unbounded), titles cut to fleetTitleMax runes, uuids to
// their 8-char prefix. Pure.
func projectFleetPanes(rows []fleetPane, max int, now time.Time) fleetPanesOrgan {
	out := make([]fleetPane, len(rows))
	copy(out, rows)
	sort.SliceStable(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	total := len(out)
	if max > 0 && len(out) > max {
		out = out[:max]
	}
	for i := range out {
		if r := []rune(out[i].Title); len(r) > fleetTitleMax {
			out[i].Title = string(r[:fleetTitleMax])
		}
		if len(out[i].UUID8) > 8 {
			out[i].UUID8 = out[i].UUID8[:8]
		}
	}
	return fleetPanesOrgan{Total: total, Panes: out, At: now.UTC().Format(time.RFC3339)}
}

// localFleetPanes reads this witness's own panes (every tmux server it probes)
// into a bounded organ — the beat's `panes` member and the local lane of
// /panes/fleet. Same sources as handlePanes, projected.
func (c *collector) localFleetPanes() fleetPanesOrgan {
	pidOf := tmuxPanePids(tmuxBin())
	uu := paneUUIDs()
	rows := []fleetPane{}
	for _, p := range tmuxPanes() {
		uuid := uu[pidOf[p.ID]]
		name, _ := nameForUUID(uuid)
		t := tuiOf(p.ID)
		pf := procOf(p.ID)
		rows = append(rows, fleetPane{
			ID: p.ID, Socket: p.Socket, Cmd: p.Cmd, Title: p.Title,
			Harness: harnessKind(p.Cmd), State: t.State, RSSMB: pf.RSSMB,
			Canonical: name, UUID8: uuid,
		})
	}
	return projectFleetPanes(rows, fleetPanesMax, time.Now())
}

// panesPopulated reports whether a beat's `panes` member carries an organ at
// all (a shell beater that does not know the organ sends nothing; a host with
// zero panes sends {"total":0,"panes":[]}, which COUNTS as populated — an empty
// host is a fact, not a missing sensor). Mirrors manifestHasTabs/budgetPopulated.
func panesPopulated(raw json.RawMessage) bool {
	if len(raw) == 0 {
		return false
	}
	var o struct {
		Total *int              `json:"total"`
		Panes []json.RawMessage `json:"panes"`
	}
	if json.Unmarshal(raw, &o) != nil {
		return false
	}
	return o.Total != nil || o.Panes != nil
}

// peerBuild reads extra.build from a beat ("" when absent) — the skew column's
// raw input, surfaced per host on /panes/fleet so the cockpit need not join /peers.
func peerBuild(extra json.RawMessage) string {
	if len(extra) == 0 {
		return ""
	}
	var e struct {
		Build string `json:"build"`
	}
	_ = json.Unmarshal(extra, &e)
	return e.Build
}

// fleetHost is one lane of /panes/fleet.
type fleetHost struct {
	Host       string      `json:"host"`
	Local      bool        `json:"local,omitempty"`
	At         string      `json:"at,omitempty"`
	AgeS       int         `json:"age_s"`
	Stale      bool        `json:"stale"`
	Proven     bool        `json:"proven"`      // the lane's beat was judged by the hub's token (peers.go peer.Proven); false = UNVERIFIED, the cockpit labels it and asks before driving a row. The local lane is always proven (its own tmux).
	PanesOrgan bool        `json:"panes_organ"` // false: the host beats but its beater predates the organ — the lane is shown, empty, labelled
	Build      string      `json:"build,omitempty"`
	Addr       string      `json:"addr,omitempty"` // the host's own collector, for the rows a cut left out
	Total      int         `json:"total"`
	Panes      []fleetPane `json:"panes"`
}

// fleetLocalHost is this host's name in the fleet: PEER_HOST when set (the same
// name handlePanesSend uses to tell a local host-qualified target from a remote
// one), else "local".
func fleetLocalHost() string { return firstNonEmpty(os.Getenv("PEER_HOST"), "local") }

// handleFleetPanes — GET /panes/fleet: every host's panes, this one first.
// Remote ids come back host-qualified so a row can be driven as it is listed.
func (c *collector) handleFleetPanes(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	if r.Method != http.MethodGet {
		http.Error(w, `{"error":"GET only"}`, http.StatusMethodNotAllowed)
		return
	}
	loc := c.localFleetPanes()
	hosts := []fleetHost{{
		Host: fleetLocalHost(), Local: true, At: loc.At, PanesOrgan: true, Proven: true,
		Build: buildSHA, Total: loc.Total, Panes: loc.Panes,
	}}
	now := time.Now()
	peerMu.Lock()
	for host, p := range peers {
		age := now.Sub(p.lastBeat)
		if age > peerDropAfter {
			continue // /peers' GET prunes it; a read of this door never mutates the roster
		}
		h := fleetHost{Host: host, At: p.At, AgeS: int(age.Seconds()), Stale: age > peerStaleAfter,
			Proven: p.Proven, Build: peerBuild(p.Extra), Addr: p.Addr, Panes: []fleetPane{}}
		if panesPopulated(p.Panes) {
			var o fleetPanesOrgan
			if json.Unmarshal(p.Panes, &o) == nil {
				h.PanesOrgan = true
				h.Total = o.Total
				h.Panes = make([]fleetPane, 0, len(o.Panes))
				for _, fp := range o.Panes {
					fp.ID = host + "/" + fp.ID
					h.Panes = append(h.Panes, fp)
				}
			}
		}
		hosts = append(hosts, h)
	}
	peerMu.Unlock()
	sort.SliceStable(hosts, func(i, j int) bool {
		if hosts[i].Local != hosts[j].Local {
			return hosts[i].Local
		}
		return hosts[i].Host < hosts[j].Host
	})
	_ = json.NewEncoder(w).Encode(map[string]any{
		"hosts":         hosts,
		"n":             len(hosts),
		"stale_after_s": int(peerStaleAfter.Seconds()),
		"max_per_beat":  fleetPanesMax,
		"note":          "every host's panes, this host first; remote ids are '<host>/<id>' and drive through /panes/send unchanged (the host's own rails judge). total > len(panes) means the beat was cut at max_per_beat — the rest is at addr/panes.",
	})
}
