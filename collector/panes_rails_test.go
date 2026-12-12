package main

import (
	"reflect"
	"testing"
)

// #10559/#10561: the rails of /panes/send are code, never options. Pure table:
// no tmux, no registry file.
func TestApplyRails(t *testing.T) {
	cmdOf := map[string]string{
		"%81": "claude.exe", // caller (self)
		"%82": "claude.exe", // sibling mind, opted in
		"%83": "claude.exe", // sibling mind, NOT opted in
		"%18": "codex",      // codex mind, opted in
		"%61": "pilot",      // pilot REPL
		"%92": "castle",     // castle REPL
		"%77": "zsh",        // a working shell
		"%78": "docker",     // a working shell
	}
	opted := map[string]bool{"%82": true, "%18": true}
	optedIn := func(p string) bool { return opted[p] }
	whys := func(d []railVerdict) map[string]string {
		m := map[string]string{}
		for _, v := range d {
			if v.Sent {
				t.Fatalf("denied verdict %v marked sent", v)
			}
			m[v.Pane] = v.Why
		}
		return m
	}

	// fan-out ("all"): every rail bites, registry filters.
	all := []string{"%81", "%82", "%83", "%18", "%61", "%92", "%77", "%78"}
	ok, denied := applyRails(all, railCtx{self: "%81", cmdOf: cmdOf, optedIn: optedIn, explicit: false})
	if want := []string{"%82", "%18"}; !reflect.DeepEqual(ok, want) {
		t.Fatalf("fan-out ok = %v, want %v", ok, want)
	}
	if got, want := whys(denied), map[string]string{
		"%81": "rail:self", "%83": "rail:not-opted-in", "%61": "rail:pilot", "%92": "rail:pilot",
		"%77": "rail:not-a-mind", "%78": "rail:not-a-mind",
	}; !reflect.DeepEqual(got, want) {
		t.Fatalf("fan-out denied = %v, want %v", got, want)
	}

	// explicit list: self and pilot and shells STILL denied (un-pickable); the
	// registry does not filter an operator's named choice.
	ok, denied = applyRails([]string{"%81", "%83", "%61", "%77", "%82"}, railCtx{self: "%81", cmdOf: cmdOf, optedIn: optedIn, explicit: true})
	if want := []string{"%83", "%82"}; !reflect.DeepEqual(ok, want) {
		t.Fatalf("explicit ok = %v, want %v", ok, want)
	}
	if got, want := whys(denied), map[string]string{"%81": "rail:self", "%61": "rail:pilot", "%77": "rail:not-a-mind"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("explicit denied = %v, want %v", got, want)
	}

	// no registry: fan-out unfiltered by opt-in, other rails unchanged.
	ok, denied = applyRails(all, railCtx{self: "%81", cmdOf: cmdOf, optedIn: nil})
	if want := []string{"%82", "%83", "%18"}; !reflect.DeepEqual(ok, want) {
		t.Fatalf("no-registry ok = %v, want %v", ok, want)
	}
	if len(denied) != 5 {
		t.Fatalf("no-registry denied = %v, want 5", denied)
	}

	// unknown caller: no self rail (never guessed). Unknown pane passes to
	// sendPane's paneAlive, not denied here.
	ok, denied = applyRails([]string{"%81", "%999"}, railCtx{self: "", cmdOf: cmdOf, explicit: true})
	if want := []string{"%81", "%999"}; !reflect.DeepEqual(ok, want) || len(denied) != 0 {
		t.Fatalf("unknown-self = %v / %v", ok, denied)
	}
}

func TestPilotCmd(t *testing.T) {
	for cmd, want := range map[string]bool{
		"pilot": true, "/usr/local/bin/pilot": true, "Pilot.exe": true, "castle": true,
		"claude.exe": false, "codex": false, "zsh": false, "": false, "pilot-api": false,
	} {
		if got := pilotCmd(cmd); got != want {
			t.Errorf("pilotCmd(%q) = %v, want %v", cmd, got, want)
		}
	}
}

func TestCallerPaneBarePaneID(t *testing.T) {
	if got := callerPane(" %81 "); got != "%81" {
		t.Fatalf("callerPane(%%81) = %q", got)
	}
	if got := callerPane(""); got != "" {
		t.Fatalf("callerPane(\"\") = %q", got)
	}
}
