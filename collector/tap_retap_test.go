package main

import (
	"os/exec"
	"strings"
	"testing"
)

// TestTapUnwrapRefusesWithoutHandle: a wrapper installed before tapVersion 2
// left no original-fetch handle, so a forced re-tap must refuse instead of
// stacking a scrubbing wrapper on top of a verbatim-logging one.
func TestTapUnwrapRefusesWithoutHandle(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not installed")
	}
	js := `
	  globalThis.__tap = { req: '/x/1.req.jsonl' }; // v1 shape: no v, no __tapOrig
	  const r = ` + tapUnwrapJS + `;
	  if (!String(r).startsWith('refused')) { console.log('BAD ' + r); process.exit(1); }
	  if (!globalThis.__tap) { console.log('CLEARED-ANYWAY'); process.exit(1); }
	  console.log('ok');
	`
	out, err := exec.Command(node, "-e", js).CombinedOutput()
	if err != nil || !strings.Contains(string(out), "ok") {
		t.Fatalf("%v\n%s", err, out)
	}
}

// TestTapUnwrapRestoresHandle: a v2 wrapper saved __tapOrig, so unwrap puts the
// original fetch back and clears __tap; a following install is fresh, not stacked.
func TestTapUnwrapRestoresHandle(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not installed")
	}
	if !strings.Contains(tapJS, "globalThis.__tapOrig = orig") || !strings.Contains(tapJS, "v: '"+tapVersion+"'") {
		t.Fatalf("tapJS does not save the original fetch handle / version stamp")
	}
	js := `
	  const original = globalThis.fetch;
	  globalThis.fetch = async function wrapped() { return 'wrapped'; };
	  globalThis.__tapOrig = original; globalThis.__tap = { req: '/x/2.req.jsonl', v: '2' };
	  const r = ` + tapUnwrapJS + `;
	  if (r !== 'unwrapped v2') { console.log('BAD ' + r); process.exit(1); }
	  if (globalThis.fetch !== original || globalThis.__tap !== undefined || globalThis.__tapOrig !== undefined) { console.log('NOT-RESTORED'); process.exit(1); }
	  if (` + tapUnwrapJS + ` !== 'none') { console.log('SECOND'); process.exit(1); }
	  console.log('ok');
	`
	out, err := exec.Command(node, "-e", js).CombinedOutput()
	if err != nil || !strings.Contains(string(out), "ok") {
		t.Fatalf("%v\n%s", err, out)
	}
}
