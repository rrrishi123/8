package main

import (
	"os"
	"path/filepath"
	"testing"
)

// A hand-set PEER_HUB used to die on the first revive (the restart paths rebuild
// argv, not env). The collector now reads ~/.8/peer.env itself when the env is empty.
func TestPeerJoinReadsPeerEnvFile(t *testing.T) {
	f := filepath.Join(t.TempDir(), "peer.env")
	os.WriteFile(f, []byte("# the join\nexport PEER_HUB=\"http://100.92.97.90:7070\"\nPEER_HOST=omarchy\n"), 0o600)
	t.Setenv("EIGHT_PEER_ENV", f)
	t.Setenv("PEER_HUB", "")
	t.Setenv("HUB", "")
	t.Setenv("PEER_HOST", "")
	t.Setenv("PEER_TOKEN", "")
	cfg, err := peerJoinFromEnv()
	if err != nil || cfg.endpoint != "http://100.92.97.90:7070/peers" || cfg.host != "omarchy" {
		t.Fatalf("peer.env not read: %+v %v", cfg, err)
	}
	t.Setenv("PEER_HUB", "http://10.0.0.1:7070") // the env still wins over the file
	cfg, _ = peerJoinFromEnv()
	if cfg.endpoint != "http://10.0.0.1:7070/peers" {
		t.Fatalf("env must win over peer.env, got %q", cfg.endpoint)
	}
}

func TestPeerJoinNoFileNoJoin(t *testing.T) {
	t.Setenv("EIGHT_PEER_ENV", filepath.Join(t.TempDir(), "absent"))
	t.Setenv("PEER_HUB", "")
	t.Setenv("HUB", "")
	if cfg, err := peerJoinFromEnv(); err != nil || cfg.endpoint != "" {
		t.Fatalf("no env and no file must mean no join: %+v %v", cfg, err)
	}
}
