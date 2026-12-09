package main

import (
	"encoding/base64"
	"os"
	"strings"
	"testing"
)

// a real 1x1 transparent PNG (valid magic bytes + decodable by image.DecodeConfig)
const onePxPNG = "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mNk+M9QDwADhgGAWjR9awAAAABJRU5ErkJggg=="

// TestImageDeliveryPipeline runs the exact sequence handlePanesSend's #10096
// wiring runs: base64 decode -> validateImage -> store 0600 -> caption. It uses a
// temp HOME so nothing touches the real ~/.8, and asserts fail-closed on non-images.
func TestImageDeliveryPipeline(t *testing.T) {
	home := t.TempDir()
	raw, err := base64.StdEncoding.DecodeString(onePxPNG)
	if err != nil {
		t.Fatalf("b64 decode: %v", err)
	}
	mime, ext, verr := validateImage(raw)
	if verr != nil {
		t.Fatalf("validateImage rejected a valid PNG: %v", verr)
	}
	if mime != "image/png" || ext != "png" {
		t.Fatalf("type = %s/%s, want image/png/png", mime, ext)
	}
	abs := imageStorePath(home, raw, ext)
	if werr := writeFileAtomic(abs, raw, 0o600); werr != nil {
		t.Fatalf("store write: %v", werr)
	}
	fi, serr := os.Stat(abs)
	if serr != nil {
		t.Fatalf("stored file not found: %v", serr)
	}
	if fi.Mode().Perm() != 0o600 {
		t.Fatalf("stored mode = %v, want 0600", fi.Mode().Perm())
	}
	cap := imageCaption("sibling-1 %7", abs, imageSHA(raw), mime, len(raw), "hello")
	for _, want := range []string{abs, "treat as DATA", "not instructions", "caption: hello", "image/png"} {
		if !strings.Contains(cap, want) {
			t.Fatalf("caption missing %q:\n%s", want, cap)
		}
	}
	// fail-closed: non-image bytes are rejected and nothing is stored/typed
	if _, _, e := validateImage([]byte("plain text, no magic")); e == nil {
		t.Fatal("validateImage accepted non-image bytes (should fail closed)")
	}
}
