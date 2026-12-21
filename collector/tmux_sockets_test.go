package main

// tmux_sockets_test.go — the registry, the id spelling and the argv routing are
// PURE and pinned here; the one-socket install must come out byte-identical.

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

// A fake tmux that is TWO servers: it answers by the -S path it is aimed at, so
// the router's reach and the id spelling are proven end to end without a live
// server. Any other call (capture, send) fails like a server that is down.
const twoServerTmux = `#!/bin/sh
sock=""
if [ "$1" = "-S" ]; then sock="$2"; shift 2; fi
cmd="$1"; fmt="$4"
[ "$cmd" = "list-panes" ] || exit 1
case "$sock" in
  */sockA) case "$fmt" in *pane_pid*) echo "%1|101";; *) echo "%1|a:0.0|claude|title-a";; esac;;
  */sockB) case "$fmt" in *pane_pid*) echo "%2|202"; echo "%5|505";; *) echo "%2|b:0.0|codex|title-b"; echo "%5|b:0.1|zsh|shell";; esac;;
  *) exit 1;;
esac
`

func TestTmuxPanes_TwoServersEndToEnd(t *testing.T) {
	dir := t.TempDir()
	script := filepath.Join(dir, "tmux-two")
	if err := os.WriteFile(script, []byte(twoServerTmux), 0o700); err != nil {
		t.Fatal(err)
	}
	old := tmuxBin
	tmuxBin = func() string { return script }
	t.Cleanup(func() { tmuxBin = old })
	withSockets(t, []tmuxSock{{Name: "a", Path: filepath.Join(dir, "sockA")}, {Name: "b", Path: filepath.Join(dir, "sockB")}})

	got := tmuxPanes()
	want := []tmuxPaneRec{
		{ID: "a/%1", Loc: "a:0.0", Cmd: "claude", Title: "title-a", Socket: "a"},
		{ID: "b/%2", Loc: "b:0.0", Cmd: "codex", Title: "title-b", Socket: "b"},
		{ID: "b/%5", Loc: "b:0.1", Cmd: "zsh", Title: "shell", Socket: "b"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("tmuxPanes over two servers = %+v, want %+v", got, want)
	}
	if pids := tmuxPanePids(script); !reflect.DeepEqual(pids, map[string]string{"a/%1": "101", "b/%2": "202", "b/%5": "505"}) {
		t.Fatalf("tmuxPanePids = %v", pids)
	}
	// the same ids are what the rails and the alive check speak
	if !paneAlive("b/%2") || paneAlive("b/%5") || !paneAlive("a/%1") {
		t.Fatal("paneAlive over qualified ids: mind alive, shell refused")
	}
	if paneAlive("%2") { // a bare id is the DEFAULT server's — %2 lives on b, so on a it is dead
		t.Fatal("a bare %2 means a/%2, which does not exist")
	}
	if paneKind("b/%2") != "codex" || paneKind("%1") != "claude-code" {
		t.Fatalf("paneKind: %q %q", paneKind("b/%2"), paneKind("%1"))
	}
	// with ONE server the same fixture is reached without -S and ids stay bare
	withSockets(t, []tmuxSock{{}})
	if got := tmuxPanes(); len(got) != 0 { // the fake needs -S to answer; one inherited socket sends none
		t.Fatalf("one inherited socket must pass the argv unchanged (fake answers only to -S), got %+v", got)
	}
}

func withSockets(t *testing.T, socks []tmuxSock) {
	t.Helper()
	old := tmuxSocks
	tmuxSocks = func() []tmuxSock { return socks }
	t.Cleanup(func() { tmuxSocks = old })
}

func TestTmuxSocksFrom(t *testing.T) {
	// unset everything: one unnamed entry — inherit, today's behaviour
	if got := tmuxSocksFrom("", "", "", 504); !reflect.DeepEqual(got, []tmuxSock{{}}) {
		t.Fatalf("unset = %+v", got)
	}
	// single EIGHT_TMUX_SOCKET keeps working alone
	if got := tmuxSocksFrom("", "fedB", "", 504); !reflect.DeepEqual(got, []tmuxSock{{Name: "fedB", Path: "/tmp/tmux-504/fedB"}}) {
		t.Fatalf("single = %+v", got)
	}
	// the list wins, order kept, blanks and repeats dropped, abs paths by basename
	got := tmuxSocksFrom(" kosaten1, fedB,,fedB, /run/tmux-504/work ", "ignored", "", 504)
	want := []tmuxSock{
		{Name: "kosaten1", Path: "/tmp/tmux-504/kosaten1"},
		{Name: "fedB", Path: "/tmp/tmux-504/fedB"},
		{Name: "work", Path: "/run/tmux-504/work"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("list = %+v, want %+v", got, want)
	}
}

func TestSocketIds_OneSocketUnchanged(t *testing.T) {
	withSockets(t, []tmuxSock{{}})
	if multiSocket() {
		t.Fatal("one socket is not multi")
	}
	if got := qualifyPane(defaultSock(), "%7"); got != "%7" {
		t.Fatalf("qualify on one socket = %q, want bare", got)
	}
	if got := canonPane("%7"); got != "%7" {
		t.Fatalf("canon = %q", got)
	}
	// the argv is exactly what the call site wrote: no -S, same -t
	args := []string{"capture-pane", "-p", "-t", "%7"}
	if got := socketArgs(args); !reflect.DeepEqual(got, args) {
		t.Fatalf("socketArgs on one inherited socket = %v, want %v", got, args)
	}
	// a single NAMED socket (EIGHT_TMUX_SOCKET) keeps the argv as written — the
	// server is $TMUX's (eight_tmux.go init), exactly today's mechanism — and ids bare
	withSockets(t, []tmuxSock{{Name: "fedB", Path: "/tmp/tmux-504/fedB"}})
	if got := socketArgs([]string{"list-panes", "-a"}); !reflect.DeepEqual(got, []string{"list-panes", "-a"}) {
		t.Fatalf("named single socket argv = %v, want unchanged", got)
	}
	if got := qualifyPane(defaultSock(), "%7"); got != "%7" {
		t.Fatalf("named single socket id = %q, want bare", got)
	}
	if got := canonPane("fedB/%7"); got != "%7" {
		t.Fatalf("canon folds the only socket's prefix: %q", got)
	}
	if got := socketArgs([]string{"capture-pane", "-t", "fedB/%7"}); !reflect.DeepEqual(got, []string{"capture-pane", "-t", "%7"}) {
		t.Fatalf("a target spelled with the only socket's name folds to bare: %v", got)
	}
}

func TestSocketIds_MultiSocket(t *testing.T) {
	withSockets(t, []tmuxSock{{Name: "kosaten1", Path: "/tmp/tmux-504/kosaten1"}, {Name: "fedB", Path: "/tmp/tmux-504/fedB"}})
	if !multiSocket() {
		t.Fatal("two sockets are multi")
	}
	if got := qualifyPane(tmuxSocks()[1], "%3"); got != "fedB/%3" {
		t.Fatalf("qualify = %q", got)
	}
	// a bare id is the DEFAULT (first) server's — stated, never guessed
	if got := canonPane("%3"); got != "kosaten1/%3" {
		t.Fatalf("canon bare = %q", got)
	}
	if got := canonPane("fedB/%3"); got != "fedB/%3" {
		t.Fatalf("canon qualified = %q", got)
	}
	if got := canonPane("peerhost/%3"); got != "peerhost/%3" {
		t.Fatalf("an unknown prefix passes through (a peer host): %q", got)
	}
	if socketOf("fedB/%3") != "fedB" || socketOf("%3") != "kosaten1" || socketOf("peerhost/%3") != "" {
		t.Fatalf("socketOf: %q %q %q", socketOf("fedB/%3"), socketOf("%3"), socketOf("peerhost/%3"))
	}
	if !isSocketPaneID("fedB/%3") || !isSocketPaneID("%3") || isSocketPaneID("fedB/3") || isSocketPaneID("peerhost/%3") {
		t.Fatal("isSocketPaneID")
	}
	// routing: the -t target's server gets the -S and the pane its local id
	got := socketArgs([]string{"send-keys", "-t", "fedB/%3", "Enter"})
	want := []string{"-S", "/tmp/tmux-504/fedB", "send-keys", "-t", "%3", "Enter"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("routed argv = %v, want %v", got, want)
	}
	// a bare target and a target-less argv go to the default server
	if got := socketArgs([]string{"display-message", "-p", "-t", "%9", "#{pane_pid}"}); !reflect.DeepEqual(got, []string{"-S", "/tmp/tmux-504/kosaten1", "display-message", "-p", "-t", "%9", "#{pane_pid}"}) {
		t.Fatalf("bare target argv = %v", got)
	}
	if got := socketArgs([]string{"list-windows", "-a"}); !reflect.DeepEqual(got, []string{"-S", "/tmp/tmux-504/kosaten1", "list-windows", "-a"}) {
		t.Fatalf("target-less argv = %v", got)
	}
	// an unknown prefix is left for the caller (peer relay) and routed nowhere special
	if got := socketArgs([]string{"capture-pane", "-t", "peerhost/%3"}); !reflect.DeepEqual(got, []string{"-S", "/tmp/tmux-504/kosaten1", "capture-pane", "-t", "peerhost/%3"}) {
		t.Fatalf("unknown prefix argv = %v", got)
	}
	if got := socketNames(); !reflect.DeepEqual(got, []string{"kosaten1", "fedB"}) {
		t.Fatalf("names = %v", got)
	}
}

// Two sockets that do not exist: every listing is empty, nothing panics, and
// tmuxPanes stays honest (no seat appears).
func TestTmuxPanes_AbsentSocketsAreEmpty(t *testing.T) {
	withSockets(t, []tmuxSock{{Name: "nosuch", Path: "/tmp/tmux-0/nosuch-8-test"}, {Name: "nosuch2", Path: "/tmp/tmux-0/nosuch2-8-test"}})
	if tb := tmuxBin(); tb != "" {
		if got := tmuxPanes(); len(got) != 0 {
			t.Fatalf("absent sockets listed panes: %+v", got)
		}
		if got := tmuxPanePids(tb); len(got) != 0 {
			t.Fatalf("absent sockets listed pids: %+v", got)
		}
	}
}
