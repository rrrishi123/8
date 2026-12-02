package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// TestEnsureStreamDirPrivate — the tap's stream dir is created 0700 and an
// existing 0755 dir is tightened (%8 #10250: request bodies were world-readable).
func TestEnsureStreamDirPrivate(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	dir := filepath.Join(home, ".8", "stream")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if got := ensureStreamDir(); got != dir {
		t.Fatalf("dir = %q, want %q", got, dir)
	}
	st, err := os.Stat(dir)
	if err != nil {
		t.Fatal(err)
	}
	if perm := st.Mode().Perm(); perm != 0o700 {
		t.Fatalf("stream dir perm = %o, want 700", perm)
	}
}

// TestTapScrubRedactsBodies runs the tap's redaction core under node: a
// key-shaped token in a body is replaced even when it never travelled as a
// header, and a header secret echoed into a body is removed too. The fake
// values below are fixtures, not credentials.
func TestTapScrubRedactsBodies(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not installed; scrub core not executed here")
	}
	fakeKey := "sk-ant-usr-" + strings.Repeat("Ab1_-", 19) // 106 chars, provider shape
	fakeTok := "tok_" + strings.Repeat("z", 30)
	js := tapScrubJS + `
	  const h = new Headers({ 'x-api-key': ` + "`" + fakeKey + "`" + `, 'Authorization': 'Bearer ` + fakeTok + `', 'content-type': 'application/json' });
	  const hr = redact(h);
	  const body = JSON.stringify({ messages: [{ role: 'user', content: 'the key is ` + fakeKey + ` and the token ` + fakeTok + ` and sk-ant-api-` + strings.Repeat("Q", 60) + ` too' }] });
	  const out = scrub(body);
	  const bad = [` + "`" + fakeKey + "`" + `, '` + fakeTok + `', 'sk-ant-api-QQQQ'].filter((s) => out.includes(s) || JSON.stringify(hr).includes(s));
	  if (bad.length) { console.log('LEAK ' + bad.length); process.exit(1); }
	  if (hr['content-type'] !== 'application/json') { console.log('OVER-REDACT'); process.exit(1); }
	  if (!out.includes('<redacted key 106 chars>') || !out.includes('<redacted secret 34 chars>')) { console.log('MARKERS ' + out); process.exit(1); }
	  if (scrub(undefined) !== undefined) { console.log('TYPE'); process.exit(1); }
	  console.log('ok');
	`
	out, err := exec.Command(node, "-e", js).CombinedOutput()
	if err != nil || !strings.Contains(string(out), "ok") {
		t.Fatalf("scrub core: %v\n%s", err, out)
	}
}
