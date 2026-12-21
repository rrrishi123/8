package main

import (
	"encoding/json"
	"os"
	"strings"
)

// ── ROLE-BASED ASSIGNEES — the real %N-is-identity fix. A task's Assignee may be
// a stable ROLE (philo, pmf, sibling-1, higgs, conductor), a claude session uuid,
// or a raw %N. Role/uuid are re-resolved to the CURRENT live pane at every
// dispatch, so a renumbered pane (reboot, restart) still gets its work — the
// number churns, the identity (uuid) doesn't. Roles live in ~/.8/roles.json
// (host-specific, out of code), mapping name -> uuid.

func rolesFile() string { return eightPath("roles.json") }

func roleUUID(role string) string {
	b, err := os.ReadFile(rolesFile())
	if err != nil {
		return ""
	}
	var m map[string]string
	if json.Unmarshal(b, &m) != nil {
		return ""
	}
	return m[role]
}

// paneForUUID resolves a claude session uuid to its current live tmux pane by
// reading the running claude child's args (`claude --resume <uuid>`) and matching
// its PPID to a pane's pane_pid.
func paneForUUID(uuid string) string {
	if uuid == "" {
		return ""
	}
	uu := paneUUIDs()
	pids := tmuxPanePids(tmuxBin()) // every server this witness probes; listing order decides a twin tie
	for _, p := range tmuxPanes() {
		if uu[pids[p.ID]] == uuid {
			return p.ID
		}
	}
	return ""
}

// resolveAssignee turns a task's Assignee into a live pane id: a SELF-DECLARED
// name (#437, preferred — the mind's own claim via POST /identity), a role via
// roles.json (DEPRECATED static roster, kept as fallback until every mind
// declares), a uuid directly, or a raw %N as-is. Empty when it can't resolve.
func resolveAssignee(a string) string {
	switch {
	case a == "":
		return ""
	case isSocketPaneID(a):
		return canonPane(a) // already a pane id: "%N" or "<socket>/%N" (tmux_sockets.go), one spelling
	case strings.HasPrefix(a, "%"):
		return a // a pane-shaped label the registry does not know; paneAlive decides
	case declaredUUID(a) != "":
		return paneForUUID(declaredUUID(a)) // declared name/alias -> uuid -> live pane
	case roleUUID(a) != "":
		return paneForUUID(roleUUID(a)) // DEPRECATED fallback: roles.json
	case len(a) >= 8 && strings.Count(a, "-") >= 4:
		return paneForUUID(a) // looks like a uuid
	default:
		return a
	}
}
