package main

import (
	"testing"
	"time"
)

func TestClampTTL(t *testing.T) {
	cases := []struct {
		in, want time.Duration
	}{
		{0, capKeyDefaultTTL},
		{-time.Hour, capKeyDefaultTTL},
		{time.Second, capKeyMinTTL},      // below floor
		{capKeyMinTTL, capKeyMinTTL},     // at floor
		{10 * time.Minute, 10 * time.Minute},
		{48 * time.Hour, capKeyMaxTTL},   // above ceiling
	}
	for _, c := range cases {
		if got := clampTTL(c.in); got != c.want {
			t.Errorf("clampTTL(%v) = %v, want %v", c.in, got, c.want)
		}
	}
}

func TestMintKey(t *testing.T) {
	now := time.Date(2026, 12, 2, 10, 0, 0, 0, time.UTC)

	if _, _, err := mintKey("", "cut", time.Minute, now); err == nil {
		t.Fatal("empty by must error")
	}

	k, plain, err := mintKey("pmf", "cut", 10*time.Minute, now)
	if err != nil {
		t.Fatalf("mint: %v", err)
	}
	if plain == "" || len(plain) != capKeyBytes*2 {
		t.Errorf("plaintext must be %d hex chars, got %d", capKeyBytes*2, len(plain))
	}
	if k.Plain != plain {
		t.Error("stored Plain must equal returned plaintext")
	}
	if k.Hash == plain {
		t.Error("stored Hash must NOT equal the plaintext (secret is hashed)")
	}
	if !k.ExpiresAt.Equal(now.Add(10 * time.Minute)) {
		t.Errorf("expiry = %v, want %v", k.ExpiresAt, now.Add(10*time.Minute))
	}
	// the presented plaintext must verify against its own key while live
	if !verifyKey(k, plain, "cut", now.Add(time.Minute)) {
		t.Error("freshly minted key must verify its own plaintext in-scope while live")
	}
	// two mints never collide on the secret
	_, plain2, _ := mintKey("pmf", "cut", time.Minute, now)
	if plain2 == plain {
		t.Error("two mints produced the same secret")
	}
}

func TestVerifyKey(t *testing.T) {
	now := time.Date(2026, 12, 2, 10, 0, 0, 0, time.UTC)
	k, plain, _ := mintKey("pmf", "cut", 5*time.Minute, now)
	live := now.Add(time.Minute)

	if !verifyKey(k, plain, "cut", live) {
		t.Error("correct plaintext + scope while live must pass")
	}
	if !verifyKey(k, plain, "", live) {
		t.Error("empty needScope means any scope -> must pass")
	}
	if verifyKey(k, "wrong-secret", "cut", live) {
		t.Error("wrong plaintext must fail")
	}
	if verifyKey(k, plain, "release", live) {
		t.Error("scope mismatch must fail")
	}
	if verifyKey(k, plain, "cut", now.Add(6*time.Minute)) {
		t.Error("expired key must fail even with the right plaintext")
	}
	// wildcard scope authorizes any need
	kw, pw, _ := mintKey("pmf", "*", 5*time.Minute, now)
	if !verifyKey(kw, pw, "anything", live) {
		t.Error("wildcard-scoped key must authorize any need")
	}
	// a declassified key never verifies, even before its nominal expiry
	kd := k
	kd.Declassified = true
	if verifyKey(kd, plain, "cut", live) {
		t.Error("declassified key must never verify")
	}
}

func TestDeclassifyAndDisclose(t *testing.T) {
	now := time.Date(2026, 12, 2, 10, 0, 0, 0, time.UTC)
	k, plain, _ := mintKey("pmf", "cut", 5*time.Minute, now)

	// while live: not due, secret withheld
	live := now.Add(time.Minute)
	if declassifyDue(k, live) {
		t.Error("a live key is not declassify-due")
	}
	if discloseKey(k, live) != "" {
		t.Error("a live key's secret must be WITHHELD")
	}
	// usable-but-hidden holds simultaneously
	if !verifyKey(k, plain, "cut", live) {
		t.Error("live key must still be usable while its secret is hidden")
	}

	// after expiry: due, secret disclosed, no longer usable
	dead := now.Add(6 * time.Minute)
	if !declassifyDue(k, dead) {
		t.Error("an expired, un-declassified key must be declassify-due")
	}
	if discloseKey(k, dead) != plain {
		t.Error("an expired key's secret must be DISCLOSED verbatim")
	}
	if verifyKey(k, plain, "cut", dead) {
		t.Error("a disclosed (expired) key must be useless")
	}

	// once declassified, not due again (fires exactly once)
	k.Declassified = true
	if declassifyDue(k, dead) {
		t.Error("an already-declassified key must not be due again")
	}
}
