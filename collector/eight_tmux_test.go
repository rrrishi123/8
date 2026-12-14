package main

import "testing"

func TestTmuxSocketPath(t *testing.T) {
	for _, c := range []struct {
		val, tmp string
		uid      int
		want     string
	}{
		{"", "", 504, ""},                                                                // unset: inherit $TMUX, else default — unchanged behaviour
		{"fedB", "", 504, "/tmp/tmux-504/fedB"},                                          // a name, tmux's default dir
		{"fedB", "/private/tmp", 504, "/private/tmp/tmux-504/fedB"},                      // a name under $TMUX_TMPDIR
		{" fedB ", "", 1000, "/tmp/tmux-1000/fedB"},                                      // trimmed
		{"/run/user/1000/tmux-1000/work", "/tmp", 1000, "/run/user/1000/tmux-1000/work"}, // absolute path as is
	} {
		if got := tmuxSocketPath(c.val, c.tmp, c.uid); got != c.want {
			t.Errorf("tmuxSocketPath(%q,%q,%d) = %q, want %q", c.val, c.tmp, c.uid, got, c.want)
		}
	}
	if got := tmuxEnvValue("/tmp/tmux-504/fedB"); got != "/tmp/tmux-504/fedB,0,0" {
		t.Errorf("tmuxEnvValue = %q", got)
	}
}
