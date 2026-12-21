package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// ── CROSS-HOST RELAY (#1267 / #890) — commands flow to a peer the ONLY way the
// networking allows: the peer PULLS them. A NAT'd / sandboxed peer (colima behind
// slirp, a claude-web sandbox) can reach OUT but can NEVER be reached — the hub
// cannot push a /panes/send or /act to it (proven: colima's beat arrives from
// 127.0.0.1, so the hub can derive no reachable address). So the hub QUEUES a command
// for peer X; on X's next heartbeat it DRAINS its queue in the response, X executes
// each command against its OWN collector (loopback), and carries the results back on
// the following beat. Witnessed, egress-only, and needs no inbound route — the
// primitive the whole federation arc (#1232/#1233/#1136) stands on.

type relayCmd struct {
	ID     string          `json:"id"`             // unique, so a result maps back to its command
	Method string          `json:"method"`         // "get" | "post" — how the peer runs it locally
	Path   string          `json:"path"`           // the peer-local collector path, e.g. "/health", "/panes/send"
	Body   json.RawMessage `json:"body,omitempty"` // POST body (for method "post")
	By     string          `json:"by,omitempty"`   // who issued it (witness) — FORWARDED to the peer as X-8-Actor (relay_actor.go)
	Hub    string          `json:"hub,omitempty"`  // the hub that queued it (selfHostName) — the peer sees it as X-8-Relay
	At     string          `json:"at"`
	// Confirm — the operator's word for a write to an UNPROVEN peer
	// (relay_proven.go rail:unproven-peer): "unproven". Read at the door, cleared
	// before the command is queued — it is the caller's consent HERE, never a
	// field the peer sees.
	Confirm string `json:"confirm,omitempty"`
}

type relayResult struct {
	ID    string          `json:"id"`
	OK    bool            `json:"ok"`
	Code  int             `json:"code,omitempty"`
	Body  json.RawMessage `json:"body,omitempty"`
	Error string          `json:"error,omitempty"`
	At    string          `json:"at"`
}

var (
	relayMu      sync.Mutex
	relayPending = map[string][]relayCmd{}    // peer host -> queued commands (hub side)
	relayResults = map[string][]relayResult{} // peer host -> results it carried back
	relaySeq     int64
)

func newRelayID() string {
	return fmt.Sprintf("r%d-%d", time.Now().UnixNano(), atomic.AddInt64(&relaySeq, 1))
}

// relayEnqueue queues a command for a peer to pull on its next beat.
func relayEnqueue(host string, cmd relayCmd) {
	relayMu.Lock()
	relayPending[host] = append(relayPending[host], cmd)
	relayMu.Unlock()
}

// relayDrain removes and returns a peer's queued commands — called when the peer beats.
func relayDrain(host string) []relayCmd {
	relayMu.Lock()
	defer relayMu.Unlock()
	cmds := relayPending[host]
	delete(relayPending, host)
	return cmds
}

// relayRecordResults stores the results a peer carried back, bounded to the most
// recent 100 per host so a long-lived hub never grows unbounded.
func relayRecordResults(host string, res []relayResult) {
	if len(res) == 0 {
		return
	}
	relayMu.Lock()
	relayResults[host] = append(relayResults[host], res...)
	if n := len(relayResults[host]); n > 100 {
		relayResults[host] = relayResults[host][n-100:]
	}
	relayMu.Unlock()
}

// handleRelay — POST /relay?peer=X {method, path, body?} queues a command for peer X to
// PULL on its next heartbeat; GET /relay?peer=X returns the results X has carried back
// (and how many commands are still pending).
func (c *collector) handleRelay(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	host := r.URL.Query().Get("peer")
	if host == "" {
		w.WriteHeader(http.StatusBadRequest)
		_ = json.NewEncoder(w).Encode(map[string]any{"error": "need ?peer=<host>"})
		return
	}
	if r.Method == http.MethodPost {
		var cmd relayCmd
		body, _ := io.ReadAll(io.LimitReader(r.Body, 1<<20))
		if json.Unmarshal(body, &cmd) != nil || cmd.Method == "" || cmd.Path == "" {
			w.WriteHeader(http.StatusBadRequest)
			_ = json.NewEncoder(w).Encode(map[string]any{"error": `need {"method":"get|post","path":"/...","body"?:{}}`})
			return
		}
		// only queue for a peer we actually know (a live claim) — never a black hole.
		peerMu.Lock()
		_, known := peers[host]
		peerMu.Unlock()
		if !known {
			w.WriteHeader(http.StatusNotFound)
			_ = json.NewEncoder(w).Encode(map[string]any{"error": "no such peer in the roster", "peer": host})
			return
		}
		// R2 for the CALLER (higgs #11121): this door queues commands that a peer
		// will run on its own loopback as "relay/<hub>" — so whoever stands here
		// must first be admitted HERE: a declared actor that is a mind of this hub,
		// or an undeclared caller on loopback (the operator; pages are the origin
		// rail's). Every method but GET.
		by := actorOf(r, "")
		if relayIsAction(cmd.Method, cmd.Path) { // a write by method, or a GET to a path that acts (relayActionPaths)
			if c.hubCallerForeign(by, r.RemoteAddr) {
				w.WriteHeader(http.StatusForbidden)
				_ = json.NewEncoder(w).Encode(map[string]any{"error": "rail:foreign-actor", "peer": host, "path": cmd.Path})
				return
			}
			// A WRITE (any non-GET) crosses only to a peer that ADVERTISED drive=drive —
			// the same fail-closed rule as /via (relay_actor.go). Classified by METHOD,
			// not by a path allowlist: POST /work is a keyboard too (summon).
			if ok, why := relayDriveAllowed(host); !ok {
				w.WriteHeader(http.StatusForbidden)
				_ = json.NewEncoder(w).Encode(map[string]any{"error": "rail:peer-drive", "why": why, "peer": host, "path": cmd.Path})
				return
			}
			// rail:unproven-peer (relay_proven.go; higgs #11455 — this is the SECOND door
			// to a peer's keyboard, handlePanesSend's remote loop is the first): a forger
			// advertises drive=drive too, so the one question left is whether this peer's
			// beat was judged by the hub's token (#108 Proven). Unproven => the operator's
			// exact word in the body, or refused with the why a card can show.
			if ok, why := relayProvenAllowed(host, cmd.Confirm); !ok {
				w.WriteHeader(http.StatusForbidden)
				_ = json.NewEncoder(w).Encode(map[string]any{"error": "rail:unproven-peer", "why": why, "peer": host, "path": cmd.Path})
				return
			}
		}
		cmd.Confirm = "" // consent was given HERE; the queued command carries no trace of it
		cmd.ID = newRelayID()
		cmd.By = by
		cmd.Hub = selfHostName()
		cmd.At = time.Now().UTC().Format(time.RFC3339)
		relayEnqueue(host, cmd)
		c.publish(`{"session":"peers","origin":"COLLECTOR","frame":{"method":"relay.queued","params":{"peer":` + jsonStr(host) + `,"id":` + jsonStr(cmd.ID) + `}}}`)
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "queued": cmd.ID, "peer": host})
		return
	}
	relayMu.Lock()
	res := append([]relayResult(nil), relayResults[host]...)
	pending := len(relayPending[host])
	relayMu.Unlock()
	_ = json.NewEncoder(w).Encode(map[string]any{"peer": host, "results": res, "pending": pending})
}

// relayExecute (PEER side) runs one pulled command against this collector's OWN
// loopback and returns the result. selfBase is the peer's own collector base URL
// (http://127.0.0.1:<its listen port>). A peer only ever drives ITSELF this way —
// the hub never reaches in.
func relayExecute(selfBase string, client *http.Client, cmd relayCmd) relayResult {
	res := relayResult{ID: cmd.ID, At: time.Now().UTC().Format(time.RFC3339)}
	// PEER-SIDE DOOR (higgs #11121 (c)): a pulled WRITE runs on this loopback as
	// "relay/<hub>", and only /panes/send knows how to judge that label
	// (relayCallerAllowed). Every other write handler still trusts an undeclared
	// loopback caller, so a relayed POST /work would summon through the ledger
	// unrailed. Until those handlers rail the label, a relayed non-GET reaches
	// /panes/send and nothing else — refused here, visibly, before any request.
	if !relayPeerAllowsPath(cmd.Method, cmd.Path) {
		res.Error = "rail:relay-path: a relayed " + strings.ToUpper(cmd.Method) + " may reach /panes/send only (write handlers do not judge the relay label yet)"
		return res
	}
	url := selfBase + cmd.Path
	var req *http.Request
	var err error
	switch cmd.Method {
	case "get":
		req, err = http.NewRequest(http.MethodGet, url, nil)
	case "post":
		req, err = http.NewRequest(http.MethodPost, url, bytes.NewReader(cmd.Body))
		if err == nil {
			req.Header.Set("Content-Type", "application/json")
		}
	default:
		res.Error = "unknown method: " + cmd.Method
		return res
	}
	if err != nil {
		res.Error = err.Error()
		return res
	}
	// IDENTITY ACROSS THE HOP (relay_actor.go): a relayed command is never an
	// undeclared loopback caller on this peer. It carries the hub-side actor —
	// or "relay/<hub>", a label that names no mind — so this peer's own rails
	// (R2 foreign-actor) judge it exactly as they would a stranger on the LAN.
	req.Header.Set("X-8-Actor", relayActorHeader(cmd.Hub)) // ALWAYS the relay label, never the hub-side name (higgs #11113)
	if h := strings.TrimSpace(cmd.Hub); h != "" {
		req.Header.Set("X-8-Relay", h)
	}
	if by := relayByHeader(cmd.By); by != "" {
		req.Header.Set("X-8-Relay-By", by) // witness only; the peer's rails never read it as an identity
	}
	resp, err := client.Do(req)
	if err != nil {
		res.Error = err.Error()
		return res
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 256<<10))
	res.Code = resp.StatusCode
	res.OK = resp.StatusCode >= 200 && resp.StatusCode < 300
	if json.Valid(b) {
		res.Body = json.RawMessage(b)
	} else {
		res.Body, _ = json.Marshal(string(b))
	}
	return res
}
