package main

import (
	"path/filepath"
	"testing"
)

// isolateHome — every test that re-points HOME must ALSO re-point EIGHT_HOME,
// or an operator who runs `go test` with EIGHT_HOME exported (the T-FB launch
// env) has the suite write into their REAL state (sibling-1 #10795). One
// helper, used at every site, so the guarantee cannot be forgotten.
func isolateHome(t *testing.T, home string) string {
	t.Helper()
	t.Setenv("HOME", home)
	t.Setenv("EIGHT_HOME", filepath.Join(home, ".8"))
	t.Setenv("CLAUDE_CONFIG_DIR", "") // the hub's config root follows the isolated home (claude_config.go)
	// ONE tmux server (tmux_sockets.go): the fixtures here are single-server by
	// construction (bare "%N" ids, fake tmux scripts that ignore -S), so the
	// socket registry is pinned the way tmuxBin is — an operator running the
	// suite with EIGHT_TMUX_SOCKETS exported must not change what a fixture
	// means. A test about several servers pins its own registry (withSockets).
	withSockets(t, []tmuxSock{{}})
	return home
}
