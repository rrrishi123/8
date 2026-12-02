package main

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// tapScrubPattern mirrors the regex inside tapJS. The two are asserted equal
// below (by containment in the JS source), so a drift in either place fails
// the suite instead of silently reopening #10250: the tap redacted HEADERS but
// wrote request BODIES verbatim, and a provider key that had entered a pane's
// conversation was copied to disk on every subsequent API call.
const tapScrubPattern = `sk-ant-[a-z0-9]{2,10}-[A-Za-z0-9_-]{40,}`

func TestTapJSCarriesScrub(t *testing.T) {
	if !strings.Contains(tapJS, tapScrubPattern) {
		t.Fatalf("tapJS no longer carries the scrub pattern %q — body logging is verbatim again (#10250)", tapScrubPattern)
	}
	if !strings.Contains(tapJS, "scrub(b)") {
		t.Fatalf("tapJS defines a scrub but does not apply it to the request body")
	}
}

func TestTapScrubPattern(t *testing.T) {
	re := regexp.MustCompile(tapScrubPattern)
	// fake keys are assembled at runtime so no key-shaped literal ever sits in
	// the repo (the pre-push denylist would — correctly — refuse it)
	usr := "sk-" + "ant-usr-" + strings.Repeat("A", 95)
	api := "sk-" + "ant-api03-" + strings.Repeat("b", 95)
	body := `{"model":"m","system":"x ` + usr + ` y ` + api + ` z"}`
	got := re.ReplaceAllString(body, "<redacted secret>")
	if strings.Contains(got, usr) || strings.Contains(got, api) {
		t.Fatalf("a key shape survived the scrub")
	}
	if n := strings.Count(got, "<redacted secret>"); n != 2 {
		t.Fatalf("want 2 redactions, got %d: %s", n, got)
	}
	// prose that merely names the prefix must survive — the log stays legible,
	// and discussion of key handling is not itself a key (#10250's own lesson:
	// scans for the prefix matched our words, not the secret)
	prose := "the keys are sk-ant-usr- prefixed (106 chars), rotate them"
	if re.MatchString(prose) {
		t.Fatalf("scrub pattern eats ordinary prose about keys")
	}
}

func TestEnsureStreamDirTightensLegacyPerms(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	legacy := filepath.Join(home, ".8", "stream")
	if err := os.MkdirAll(legacy, 0o755); err != nil { // the pre-#10250 layout
		t.Fatal(err)
	}
	dir := ensureStreamDir()
	fi, err := os.Stat(dir)
	if err != nil {
		t.Fatal(err)
	}
	if perm := fi.Mode().Perm(); perm != 0o700 {
		t.Fatalf("existing stream dir left at %o — MkdirAll alone never tightens it", perm)
	}
}
