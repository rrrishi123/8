package main

import (
	"strings"
	"testing"
)

// Receipts from pilot-b (%64) and pilot-api (%61), read-only Phase-1 scan 2026-12-03:
// the old cappedRe missed "session limit" (so %31 read idle while capped) and
// false-positived on an incidental "rate limits" transcript line (%16 flicker).
func TestClaudeCappedSessionLimitAndNoFalsePositive(t *testing.T) {
	cases := []struct {
		name   string
		screen string
		capped bool
		resets string // substring expected in the reset note when capped
	}{
		{
			// %31: hub said idle, screen+JSONL said capped. The bug.
			name:   "session limit modal (the %31 miss)",
			screen: "> some earlier output\nYou've hit your session limit · resets 1:10am (Asia/Calcutta)\n/upgrade or /usage-credits to finish what you're working on.\nBrewed for 1s · done 11:13 pm\n❯ ",
			capped: true, resets: "1:10",
		},
		{
			// %29: the footer form.
			name:   "usage limit reached footer",
			screen: "⏺ Usage limit reached — stopping here. Status:\n⚠ Usage limit reached · limit resets 1:10am · clau.de/wrap-up\n",
			capped: true, resets: "1:10",
		},
		{
			name:   "usage limit modal (hit your usage limit)",
			screen: "You've hit your usage limit · resets 2:00pm\n❯ ",
			capped: true, resets: "2:00",
		},
		{
			// %16: an incidental mention of rate limits in the live transcript must NOT
			// read as capped (the old bare `rate limit` alternative did).
			name:   "incidental rate-limits mention (the %16 false positive)",
			screen: "⏺ I added retry/backoff so we don't trip the API rate limits during the run.\n  The test passed. Here are the rate limit headers we saw.\n❯ ",
			capped: false,
		},
		{
			name:   "ordinary idle prompt",
			screen: "⏺ Done. Here is the summary.\nnew task? /clear to save 123.6k tokens\n❯ ",
			capped: false,
		},
		{
			name:   "monthly spend limit modal still matches",
			screen: "You can adjust your monthly spend limit in settings.\n❯ ",
			capped: true,
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, r := claudeCapped(c.screen)
			if got != c.capped {
				t.Fatalf("claudeCapped = %v, want %v (screen=%q)", got, c.capped, c.screen)
			}
			if c.capped && c.resets != "" && !strings.Contains(r, c.resets) {
				t.Fatalf("reset note %q does not contain %q", r, c.resets)
			}
		})
	}
}
