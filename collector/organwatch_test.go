package main

import (
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestOrganHostPort(t *testing.T) {
	cases := map[string]string{
		"http://127.0.0.1:4445":  "127.0.0.1:4445",
		"http://127.0.0.1:4446/": "127.0.0.1:4446",
		"http://127.0.0.1":       "", // no port: never guess a default
		"not a url \x7f":         "",
		"":                       "",
	}
	for in, want := range cases {
		if got := organHostPort(in); got != want {
			t.Fatalf("organHostPort(%q) = %q, want %q", in, got, want)
		}
	}
}

// A listener answers the probe; a closed port refuses it.
func TestProbeTCP(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := l.Addr().String()
	if !probeTCP(addr, time.Second) {
		t.Fatalf("live listener %s must probe alive", addr)
	}
	l.Close()
	if probeTCP(addr, time.Second) {
		t.Fatalf("closed port %s must probe dead", addr)
	}
}

// Flap guard: a mark younger than organMinGap suppresses the next one.
func TestOrganDue(t *testing.T) {
	now := time.Now()
	if !organDue(time.Time{}, now) {
		t.Fatal("no prior mark must be due")
	}
	if organDue(now.Add(-organMinGap/2), now) {
		t.Fatal("mark younger than min-gap must suppress")
	}
	if !organDue(now.Add(-2*organMinGap), now) {
		t.Fatal("old mark must be due again")
	}
}

// scanOrganMarks keys the newest mark per organ id from the sensor's own text.
func TestScanOrganMarks(t *testing.T) {
	items := []workItem{
		{ID: 1, By: organBy, TS: "2026-12-01T10:00:00Z", Text: organText("chrome", "127.0.0.1:4446", false, time.Hour)},
		{ID: 2, By: organBy, TS: "2026-12-01T11:00:00Z", Text: organText("chrome", "127.0.0.1:4446", true, time.Minute)},
		{ID: 3, By: organBy, TS: "2026-12-01T10:30:00Z", Text: organText("fox", "127.0.0.1:4445", false, 0)},
		{ID: 4, By: "philo", TS: "2026-12-01T12:00:00Z", Text: "unrelated organ chatter"},
	}
	max, last := scanOrganMarks(items)
	if max != 4 {
		t.Fatalf("max = %d, want 4", max)
	}
	if last["chrome"].Format("15:04") != "11:00" {
		t.Fatalf("chrome newest mark wrong: %v", last["chrome"])
	}
	if last["fox"].Format("15:04") != "10:30" {
		t.Fatalf("fox mark wrong: %v", last["fox"])
	}
	if len(last) != 2 {
		t.Fatalf("non-sensor rows leaked into marks: %v", last)
	}
}

// The record text carries state, duration and the sensor-only charter.
func TestOrganText(t *testing.T) {
	s := organText("chrome", "127.0.0.1:4446", false, 90*time.Minute)
	for _, want := range []string{organMarker, "chrome", "alive→DEAD", "1h30m", "Sensor-only"} {
		if !strings.Contains(s, want) {
			t.Fatalf("organText missing %q in %q", want, s)
		}
	}
}

// %8 #10276's failure case: death inscribed, recovery 30s later lands inside
// organMinGap and is suppressed — the caller must get false so it leaves its
// state at DEAD and retries; once the gap elapses the recovery writes EXACTLY
// one dead→ALIVE mark. Before the fix, the suppressed write still advanced
// seen[], and the ledger said DEAD forever after one fast flap.
func TestInscribeOrganSuppressedRecoveryThenDue(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	if err := os.MkdirAll(filepath.Join(home, ".8"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, ".8", "work.json"), []byte("[]"), 0o644); err != nil {
		t.Fatal(err)
	}
	c := &collector{}
	t0 := time.Now().UTC()
	if !c.inscribeOrgan("fox", "127.0.0.1:4445", false, 0, t0) {
		t.Fatal("first death mark must write")
	}
	if c.inscribeOrgan("fox", "127.0.0.1:4445", true, 30*time.Second, t0.Add(30*time.Second)) {
		t.Fatal("recovery inside organMinGap must be suppressed (return false)")
	}
	if !c.inscribeOrgan("fox", "127.0.0.1:4445", true, 120*time.Second, t0.Add(120*time.Second)) {
		t.Fatal("recovery after the gap must write")
	}
	b, err := os.ReadFile(filepath.Join(home, ".8", "work.json"))
	if err != nil {
		t.Fatal(err)
	}
	var items []workItem
	if err := json.Unmarshal(b, &items); err != nil {
		t.Fatal(err)
	}
	alive, dead := 0, 0
	for _, it := range items {
		if strings.Contains(it.Text, "dead→ALIVE") {
			alive++
		}
		if strings.Contains(it.Text, "alive→DEAD") {
			dead++
		}
	}
	if dead != 1 || alive != 1 {
		t.Fatalf("want exactly one DEAD and one ALIVE mark, got dead=%d alive=%d (items=%d)", dead, alive, len(items))
	}
}
