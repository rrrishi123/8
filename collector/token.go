package main

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"time"
)

// ── EPHEMERAL CAPABILITY KEYS ────────────────────────────────────────────────
// Rishi's frame: "a key is a commodity — minted at runtime by a mind itself, a
// secret with a limited life; then it becomes NOT secret."
//
// A capKey is the INVERSE of claim_tokens.json (main.go:claimTokens — static,
// host-granted identity: who you are). A capKey is dynamic, self-minted, scoped,
// short-lived CAPABILITY: what a mind may do right now. Two properties swap at the
// TTL, and the swap is the whole idea:
//   - BEFORE expiry: the key is USABLE (present the plaintext, checked by hash)
//     but HIDDEN (the collector stores it, never serves the plaintext).
//   - AFTER expiry:  the key is USELESS (verifyKey fails) but DISCLOSED (the
//     plaintext becomes a public, witnessed audit fact — "it becomes not secret").
// Disclosure is therefore safe: a revealed key can no longer authorize anything.
// Verification is by hash, so even a read of the store while a key is live does
// not hand back a usable secret. The plaintext leaves here exactly once: in the
// mint return, to the minter's own hand.
//
// This file is the PURE, unit-testable core (mint/verify/declassify/disclose).
// Endpoint wiring (POST /key/mint, GET /key/:id, the X-8-Token verify path) and
// the declassify sweep are a separate, claimable step — seeded to the ring.

const (
	capKeyBytes      = 32
	capKeyMinTTL     = 5 * time.Second
	capKeyMaxTTL     = 24 * time.Hour
	capKeyDefaultTTL = 5 * time.Minute
)

// capKey is the stored record. Plain holds the plaintext secret but is json:"-"
// so a routine serialization never leaks it; discloseKey is the only gate that
// hands it back, and only after expiry. Hash is sha256(Plain) and is what
// verifyKey checks, so the verify path never needs Plain.
type capKey struct {
	ID           string    `json:"id"`
	Hash         string    `json:"hash"`
	Plain        string    `json:"-"`
	By           string    `json:"by"`
	Scope        string    `json:"scope"`
	MintedAt     time.Time `json:"minted_at"`
	ExpiresAt    time.Time `json:"expires_at"`
	Declassified bool      `json:"declassified"`
}

// clampTTL — PURE: default and bound a mint TTL. A commodity is cheap but not
// unbounded — no key outlives capKeyMaxTTL, none dies faster than capKeyMinTTL.
func clampTTL(ttl time.Duration) time.Duration {
	switch {
	case ttl <= 0:
		return capKeyDefaultTTL
	case ttl < capKeyMinTTL:
		return capKeyMinTTL
	case ttl > capKeyMaxTTL:
		return capKeyMaxTTL
	default:
		return ttl
	}
}

// mintKey mints one key. Returns the stored record AND the plaintext to hand to
// the minter exactly once; that is the only copy that leaves while the key lives.
// An entropy failure is surfaced, never silently downgraded to a weak key.
func mintKey(by, scope string, ttl time.Duration, now time.Time) (capKey, string, error) {
	if by == "" {
		return capKey{}, "", fmt.Errorf("mint: empty by")
	}
	raw := make([]byte, capKeyBytes)
	if _, err := rand.Read(raw); err != nil {
		return capKey{}, "", fmt.Errorf("mint: entropy: %w", err)
	}
	plain := hex.EncodeToString(raw)
	sum := sha256.Sum256([]byte(plain))
	hash := hex.EncodeToString(sum[:])
	n := now.UTC()
	k := capKey{
		ID:        fmt.Sprintf("k_%d_%s", n.UnixNano(), hash[:8]),
		Hash:      hash,
		Plain:     plain,
		By:        by,
		Scope:     scope,
		MintedAt:  n,
		ExpiresAt: n.Add(clampTTL(ttl)),
	}
	return k, plain, nil
}

// keyLive — PURE: within its life (not expired, not declassified)?
func keyLive(k capKey, now time.Time) bool {
	return !k.Declassified && now.Before(k.ExpiresAt)
}

// verifyKey — PURE: does the presented plaintext authorize needScope right now?
// needScope "" means "any scope"; a key scoped "*" authorizes any need.
func verifyKey(k capKey, presented, needScope string, now time.Time) bool {
	if !keyLive(k, now) {
		return false
	}
	if needScope != "" && k.Scope != "*" && k.Scope != needScope {
		return false
	}
	if k.Hash == "" {
		return false
	}
	sum := sha256.Sum256([]byte(presented))
	return hex.EncodeToString(sum[:]) == k.Hash
}

// declassifyDue — PURE: a key past its life should be declassified exactly once
// (its secret turned into a public audit fact).
func declassifyDue(k capKey, now time.Time) bool {
	return !k.Declassified && !now.Before(k.ExpiresAt)
}

// discloseKey — PURE: the plaintext a reader is allowed to see. While the key is
// live the secret is WITHHELD (""); once expired it is revealed. This is the
// "becomes not secret" turn, and it is safe because an expired key cannot verify.
func discloseKey(k capKey, now time.Time) string {
	if now.Before(k.ExpiresAt) {
		return ""
	}
	return k.Plain
}
