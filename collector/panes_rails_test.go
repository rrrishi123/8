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
	withSockets(t, []tmuxSock{{}}) // one server: a bare id stays bare (tmux_sockets.go)
	if got := callerPane(" %81 "); got != "%81" {
		t.Fatalf("callerPane(%%81) = %q", got)
	}
	if got := callerPane(""); got != "" {
		t.Fatalf("callerPane(\"\") = %q", got)
	}
}

// R2 (#10755): an X-8-Actor that is not a mind of this hub drives nothing — every
// target denied with rail:foreign-actor, explicit list or fan-out alike.
func TestForeignActorRail(t *testing.T) {
	withSockets(t, []tmuxSock{{}}) // one server: bare ids as this hub spells them (tmux_sockets.go)
	cmdOf := map[string]string{"%12": "claude.exe", "%82": "claude.exe"}
	ok, denied := applyRails([]string{"%12", "%82"}, railCtx{cmdOf: cmdOf, explicit: true, foreign: true})
	if len(ok) != 0 || len(denied) != 2 || denied[0].Why != "rail:foreign-actor" || denied[1].Why != "rail:foreign-actor" {
		t.Fatalf("foreign explicit: ok=%v denied=%v", ok, denied)
	}
	ok, denied = applyRails([]string{"%12", "%82"}, railCtx{cmdOf: cmdOf, explicit: false, foreign: true, optedIn: func(string) bool { return true }})
	if len(ok) != 0 || len(denied) != 2 {
		t.Fatalf("foreign fan-out: ok=%v denied=%v", ok, denied)
	}
	livePanes := map[string]bool{"%12": true}
	liveUUIDs := map[string]bool{"7261eb6b-0000-4000-8000-000000000012": true}
	declaredHere := map[string]bool{"818c3f5e-0000-4000-8000-000000000082": true}
	resolve := func(l string) string {
		return map[string]string{"philo": "7261eb6b-0000-4000-8000-000000000012", "sibling-1": "818c3f5e-0000-4000-8000-000000000082"}[l]
	}
	for actor, want := range map[string]bool{
		"%12":                                  true,  // a pane on this server
		"%999":                                 false, // a pane id that is not here (another tmux server, e.g. fedB)
		"philo":                                true,  // declared name folding to a live uuid
		"sibling-1":                            true,  // declared here, seat currently down
		"7261eb6b-0000-4000-8000-000000000012": true,  // the live uuid itself
		"e125a3b2-0000-4000-8000-000000000013": false, // a uuid neither live nor declared here
		"peer-join/otherhost":                  false, // a peer actor (a host name the leak guard does not know)
		"":                                     false, // undeclared (the handler allows it from loopback only)
	} {
		if got := hubActor(actor, livePanes, liveUUIDs, declaredHere, resolve); got != want {
			t.Errorf("hubActor(%q) = %v, want %v", actor, got, want)
		}
	}
}
