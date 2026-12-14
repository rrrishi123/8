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
	return home
}
