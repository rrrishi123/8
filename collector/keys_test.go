package main

import (
	"testing"
	"time"
)

// A key authorizes while live and bound; after expiry it attests (disclosed)
// and no longer grounds anything. All clocks injected, no sleeping.
func TestKeyMintVerifyExpireDisclose(t *testing.T) {
	now := time.Date(2026, 12, 2, 13, 0, 0, 0, time.UTC)
	k := &keyring{now: func() time.Time { return now }, file: nil}
	uuid := "f9129044-e1f3-4ff4-862a-fe4dcb1cdbda"
	ak := k.mint(uuid)
	if len(ak.Key) != 32 || len(ak.KeyID) != 16 || ak.KeyID != keyIDOf(ak.Key) || !ak.Expires.Equal(now.Add(keyTTL)) {
		t.Fatalf("mint shape wrong: %+v", ak)
	}
	if g, id := k.verify(ak.Key, "f9129044"); !g || id != ak.KeyID {
		t.Fatalf("live key bound to its uuid must ground: g=%v id=%s", g, id)
	}
	if g, _ := k.verify(ak.Key, "12444bc8"); g {
		t.Fatal("a key must not ground a DIFFERENT mind's by-string")
	}
	if g, _ := k.verify("deadbeef", "f9129044"); g {
		t.Fatal("an invented key must not ground")
	}
	if g, _ := k.verify(ak.Key, ""); g {
		t.Fatal("an unresolvable actor must never be grounded")
	}
	if live := k.live(); len(live) != 1 || live[0].Key != "" || live[0].KeyID != ak.KeyID {
		t.Fatalf("live listing must carry key_id and NEVER the key: %+v", live)
	}
	if d := k.disclosed(); len(d) != 0 {
		t.Fatalf("nothing is disclosed while live: %+v", d)
	}
	now = now.Add(keyTTL + time.Second) // expire
	if g, _ := k.verify(ak.Key, "f9129044"); g {
		t.Fatal("an expired key must not ground")
	}
	d := k.disclosed()
	if len(d) != 1 || d[0].Key != ak.Key || keyIDOf(d[0].Key) != ak.KeyID {
		t.Fatalf("after expiry the key is PUBLIC and its id matches: %+v", d)
	}
	if len(k.live()) != 0 {
		t.Fatal("expired key must leave the live list")
	}
}

func TestUUIDForActorSpellings(t *testing.T) {
	pane := func(p string) string {
		if p == "%8" {
			return "f9129044-e1f3-4ff4-862a-fe4dcb1cdbda"
		}
		return ""
	}
	cases := map[string]string{
		"%8 (f9129044-e1f3-4ff4-862a-fe4dcb1cdbda)": "f9129044",
		"repos-0b %8 (f9129044)":                    "f9129044",
		"%8":                                        "f9129044", // bare pane token resolves through the live map
		"%99":                                       "",         // unknown pane: unresolvable, never grounded
		"conductor":                                 "",         // a name alone binds to nothing
	}
	for by, want := range cases {
		if got := uuidForActor(by, pane); got != want {
			t.Errorf("uuidForActor(%q)=%q want %q", by, got, want)
		}
	}
}

// Advisory vs fail-closed: tallyVotes counts every mind; tallyGrounded counts
// only key-grounded ones. A forged by-string shows up in the first and not the
// second — visible before it is refused.
func TestTallyGroundedIgnoresUngroundedForge(t *testing.T) {
	acks := []ack{
		{By: "%12 (7261eb6b-b097-46bb-93d0-71cc54d95684)", Verdict: "agree", Grounded: true, KeyID: "aaaaaaaa"},
		{By: "%8 (f9129044-e1f3-4ff4-862a-fe4dcb1cdbda)", Verdict: "agree", Grounded: true, KeyID: "bbbbbbbb"},
		{By: "aaaaaaaa-0000-0000-0000-000000000001", Verdict: "agree"}, // invented actor, no key
		{By: "bbbbbbbb-0000-0000-0000-000000000002", Verdict: "agree"}, // invented actor, no key
		{By: "%9 (1255da01-cc19-411a-8c19-f5aaf62b02d8)", Verdict: "disagree", Grounded: true, KeyID: "cccccccc"},
	}
	if a, d := tallyVotes(acks); a != 4 || d != 1 {
		t.Fatalf("advisory tally counts all minds: got %d/%d", a, d)
	}
	if a, d := tallyGrounded(acks); a != 2 || d != 1 {
		t.Fatalf("grounded tally drops the invented actors: got %d/%d", a, d)
	}
}
