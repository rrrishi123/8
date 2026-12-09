package main

import (
	"os/exec"
	"strings"
	"testing"
)

// TestTapScrubEchoUnderNode executes the tap's redaction core (tapScrubJS) in
// node, as the pane will: a header secret that is NOT Anthropic-shaped (a
// bearer token) is removed where it echoes into a body; a key-shaped token is
// removed whether or not it travelled as a header; ordinary headers are kept;
// non-string input passes through. Fixtures are assembled at runtime so no
// secret-shaped literal sits in the repo.
func TestTapScrubEchoUnderNode(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not installed; scrub core not executed here")
	}
	if !strings.Contains(tapJS, "scrub(dec.decode(") {
		t.Fatalf("tapJS does not scrub SSE chunks before the tee writes them")
	}
	fakeKey := "sk-ant-usr-" + strings.Repeat("Ab1_-", 19) // provider shape, never a header here
	fakeTok := "tok_" + strings.Repeat("z", 30)            // bearer, not provider-shaped
	js := tapScrubJS + `
	  const h = new Headers({ 'Authorization': 'Bearer ` + fakeTok + `', 'content-type': 'application/json' });
	  const hr = redact(h);
	  const body = JSON.stringify({ messages: [{ role: 'user', content: 'key ` + fakeKey + ` token ` + fakeTok + ` end' }] });
	  const out = scrub(body);
	  const leaks = ['` + fakeKey + `', '` + fakeTok + `'].filter((s) => out.includes(s) || JSON.stringify(hr).includes(s));
	  if (leaks.length) { console.log('LEAK ' + leaks.length); process.exit(1); }
	  if (hr['content-type'] !== 'application/json') { console.log('OVER-REDACT'); process.exit(1); }
	  if (!out.includes('<redacted secret>') || !out.includes('<redacted secret 34 chars>')) { console.log('MARKERS ' + out); process.exit(1); }
	  if (scrub(undefined) !== undefined || scrub('plain sk-ant- prose') !== 'plain sk-ant- prose') { console.log('PASSTHROUGH'); process.exit(1); }
	  console.log('ok');
	`
	out, err := exec.Command(node, "-e", js).CombinedOutput()
	if err != nil || !strings.Contains(string(out), "ok") {
		t.Fatalf("scrub core under node: %v\n%s", err, out)
	}
}
