package main

// keys.go — RUNTIME-MINTED EPHEMERAL ACTOR KEYS with DELAYED DISCLOSURE
// (Rishi, 2026-12-02: "think of keys as created at runtime by you yourself,
// like a commodity: a secret with a limited life, after which it is not
// secret"). The ledger's consensus organ counted self-declared `by` strings
// (#9753 invention-forge; #10089 phantom spellings). A key closes the forge for
// GROUNDED votes without a central secret:
//
//   MINT      POST /identity (a LOCAL PROCESS only — loopback, no browser
//             headers — plus live-pane-uuid verified) hands the declaring mind
//             {key, key_id, key_expires}. The uuid is PUBLIC (GET /identity
//             lists it), so knowing it proves nothing: being a local process is
//             the proof of presence (higgs #11157). Key = 16 random bytes hex;
//             TTL keyTTL; re-declaring mints a fresh one, the old stays valid
//             until it expires.
//   USE       an ack/record carries the key (X-8-Key header or {"key":...}).
//             The ledger stores {grounded, key_id} on the ack: grounded when the
//             key is live AND bound to the same mind the by-string names.
//   DISCLOSE  once a key expires the collector PUBLISHES it (GET /keys?expired=1).
//             Anyone — a sibling, Seer, a human — recomputes key_id = sha256(key) hex, first 16 chars
//             and matches it to past acks: proof the signer held the key in its
//             window, while nobody can mint new acks with it. Secret while it
//             authorizes, public once it only attests (delayed-disclosure, the
//             TESLA shape).
//
// Live keys never leave memory + a 0600 file (rebirth survival, #57). GET /keys
// without ?expired=1 lists live key_ids only.

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// keyTTL is the life of a minted key. Short enough that a leaked key is worth
// little; long enough that a mind's review turn finishes under one key (philo
// #10185 A2: 15m churned renewals mid-turn; 60m, renewable by re-declaring).
var keyTTL = 60 * time.Minute

// RESIDUAL, named so GREEN never overclaims (#10185 A3): keys persist 0600 in
// the user's home for rebirth, so a same-user compromise of this Mac holds every
// LIVE key. Keys bound a forged by-string; they do not bound a stolen seat.
// Cross-host (#10185 A4): grounded COUNTING is local keys only; a peer's
// disclosure is audit material until a re-tally trigger exists.

type actorKey struct {
	UUID    string    `json:"uuid"`
	Key     string    `json:"key,omitempty"` // present only on mint and after expiry (disclosure)
	KeyID   string    `json:"key_id"`
	Issued  time.Time `json:"issued"`
	Expires time.Time `json:"expires"`
	// Seat — the pane-verified seat this key was minted to (twin_rail.go: one
	// writer per uuid). A uuid live in two seats has two keys; the seat on each
	// is what tells S from S′ at the write throat. "" on a legacy mint.
	Seat string `json:"seat,omitempty"`
}

// keyring holds every key minted this life plus the disclosed (expired) ones.
type keyring struct {
	mu   sync.Mutex
	keys []actorKey
	now  func() time.Time
	file func() string // resolved at use, not at init: tests that re-point HOME must not persist into the real ~/.8 (a #62 review run did, 14:35Z)
}

var keys = &keyring{now: time.Now, file: keysFile}

// actor-keys.json, not keys.json: a four-system actor key must never share a name or a
// directory with a provider credential, so neither is mistaken for the other.
func keysFile() string { return eightPath("actor-keys.json") }

// keyIDOf — the public handle of a key: sha256 hex, first 16 (64 bits; the
// disclosure archive is forever, 32 bits was thin — #10185 A3). Stored on acks;
// matched against disclosed keys later.
func keyIDOf(key string) string {
	sum := sha256.Sum256([]byte(strings.TrimSpace(key)))
	return hex.EncodeToString(sum[:])[:16]
}

// mint — a fresh key bound to uuid. Caller has already proven the uuid is a
// live session on this host (handleIdentity's pane check).
func (k *keyring) mint(uuid string) actorKey { return k.mintSeat(uuid, "") }

// mintSeat — a fresh key bound to uuid AND to the seat (canonical pane id) the
// caller verified holds it (handleIdentity). The seat is what the twin rail
// reads: the first seat to declare owns the write (twin_rail.go).
func (k *keyring) mintSeat(uuid, seat string) actorKey {
	buf := make([]byte, 16)
	_, _ = rand.Read(buf)
	key := hex.EncodeToString(buf)
	now := k.now().UTC()
	ak := actorKey{UUID: uuid, Key: key, KeyID: keyIDOf(key), Issued: now, Expires: now.Add(keyTTL), Seat: seat}
	k.mu.Lock()
	k.keys = append(k.keys, ak)
	k.persistLocked()
	k.mu.Unlock()
	return ak
}

// seatOf — the seat a LIVE key was minted to; "" for an unknown, expired or
// seat-less (legacy) key. The write throat's proof of seat.
func (k *keyring) seatOf(key string) string {
	key = strings.TrimSpace(key)
	if key == "" {
		return ""
	}
	now := k.now()
	k.mu.Lock()
	defer k.mu.Unlock()
	for _, ak := range k.keys {
		if ak.Key == key && !now.After(ak.Expires) {
			return ak.Seat
		}
	}
	return ""
}

// seatBinding — the (seat, uuid) a LIVE key was minted to; ("", "") when the
// key is unknown, expired or seat-less. twinRailFor uses it to see a ghost: a
// live key whose seat no longer holds its uuid in the field.
func (k *keyring) seatBinding(key string) (seat, uuid string) {
	key = strings.TrimSpace(key)
	if key == "" {
		return "", ""
	}
	now := k.now()
	k.mu.Lock()
	defer k.mu.Unlock()
	for _, ak := range k.keys {
		if ak.Key == key && !now.After(ak.Expires) && ak.Seat != "" {
			return ak.Seat, ak.UUID
		}
	}
	return "", ""
}

// seatKeysFor — every key (live or expired) minted to a seat for uuid, in mint
// order: seatOwner reads first-issuance and liveness from it. Secrets stay in.
func (k *keyring) seatKeysFor(uuid string) []seatKey {
	k.mu.Lock()
	defer k.mu.Unlock()
	var out []seatKey
	for _, ak := range k.keys {
		if ak.Seat != "" && strings.EqualFold(ak.UUID, uuid) {
			out = append(out, seatKey{Seat: ak.Seat, Issued: ak.Issued, Expires: ak.Expires})
		}
	}
	return out
}

// verify — is key live and bound to a mind whose uuid starts with uuid8?
// uuid8 is what ackKey() yields for a uuid-bearing by-string; a pane token is
// resolved to its uuid by the caller (uuidForActor). Returns the key_id so the
// ack can carry it even when the verdict is "not grounded" (audit, not gate).
func (k *keyring) verify(key, uuid8 string) (grounded bool, keyID string) {
	key = strings.TrimSpace(key)
	if key == "" {
		return false, ""
	}
	keyID = keyIDOf(key)
	if uuid8 == "" {
		return false, keyID
	}
	now := k.now()
	k.mu.Lock()
	defer k.mu.Unlock()
	for _, ak := range k.keys {
		if ak.Key == key && !now.After(ak.Expires) && strings.HasPrefix(strings.ToLower(ak.UUID), strings.ToLower(uuid8)) {
			// GAP B (sibling-1 #11622, repos-0b #11627): a seat-bound key is good
			// only while the seat it was minted to still holds its uuid in the
			// field — a dead owner must not ground acks from the grave for the rest
			// of the TTL. A legacy seat-less key keeps the TTL-only contract.
			if ak.Seat != "" && !seatHoldsUUID(ak.Seat, ak.UUID) {
				return false, keyID
			}
			return true, keyID
		}
	}
	return false, keyID
}

// seatHoldsUUID — is seat live with uuid right now? A var so the keyring stays
// testable without tmux (the default reads the live pane->uuid map).
var seatHoldsUUID = func(seat, uuid string) bool {
	return strings.EqualFold(paneUUIDMap()[seat], uuid)
}

// live — key_ids currently valid (never the keys themselves).
func (k *keyring) live() []actorKey {
	now := k.now()
	k.mu.Lock()
	defer k.mu.Unlock()
	out := []actorKey{}
	for _, ak := range k.keys {
		if !now.After(ak.Expires) {
			ak.Key = "" // live keys are secret
			out = append(out, ak)
		}
	}
	return out
}

// disclosed — every expired key, in the open: the attestation half of the
// commodity. Oldest first.
func (k *keyring) disclosed() []actorKey {
	now := k.now()
	k.mu.Lock()
	defer k.mu.Unlock()
	out := []actorKey{}
	for _, ak := range k.keys {
		if now.After(ak.Expires) {
			out = append(out, ak)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Expires.Before(out[j].Expires) })
	return out
}

// persistLocked — survive a rebirth (#57): the file is 0600 and holds live and
// expired keys alike; on load nothing is trusted that the file does not say.
func (k *keyring) persistLocked() {
	if k.file == nil {
		return
	}
	path := k.file()
	if path == "" {
		return
	}
	b, err := json.Marshal(k.keys)
	if err != nil {
		return
	}
	_ = os.MkdirAll(filepath.Dir(path), 0o700)
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err == nil {
		_ = os.Rename(tmp, path)
	}
}

func (k *keyring) load() {
	if k.file == nil {
		return
	}
	path := k.file()
	if path == "" {
		return
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return
	}
	var ks []actorKey
	if json.Unmarshal(b, &ks) == nil {
		k.mu.Lock()
		k.keys = ks
		k.mu.Unlock()
	}
}

// uuidForActor — the uuid8 a by-string names: a uuid in the string wins; a bare
// pane token (%N) resolves through the live pane->uuid map; otherwise "" (an
// unresolvable actor can never be grounded — honest, not back-filled).
func uuidForActor(who string, paneUUID func(string) string) string {
	s := strings.ToLower(strings.TrimSpace(who))
	if m := ackHexRe.FindString(s); m != "" {
		return m[:8]
	}
	if m := ackPaneRe.FindString(s); m != "" && paneUUID != nil {
		if u := paneUUID(m); len(u) >= 8 {
			return strings.ToLower(u[:8])
		}
	}
	return ""
}

// requestKey — the key a request carries: X-8-Key header, else the body field
// the caller already decoded.
func requestKey(r *http.Request, bodyKey string) string {
	if h := strings.TrimSpace(r.Header.Get("X-8-Key")); h != "" {
		return h
	}
	return strings.TrimSpace(bodyKey)
}

// handleKeys — GET /keys: live key_ids (no secrets); GET /keys?expired=1: the
// disclosed keys, verifiable by anyone. Read-only.
func (c *collector) handleKeys(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	if r.Method != http.MethodGet {
		http.Error(w, `{"error":"GET only"}`, http.StatusMethodNotAllowed)
		return
	}
	if r.URL.Query().Get("expired") == "1" {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"expired": keys.disclosed(),
			"note":    "DISCLOSED keys: expired, so they attest and no longer authorize. key_id = sha256(key) hex, first 16 chars; match it to acks' key_id to verify who signed in which window.",
		})
		return
	}
	_ = json.NewEncoder(w).Encode(map[string]any{
		"live":  keys.live(),
		"ttl_s": int(keyTTL.Seconds()),
		"note":  "live key_ids only; the keys themselves are secret until they expire (then GET /keys?expired=1). Mint via POST /identity from your own live pane.",
	})
}
