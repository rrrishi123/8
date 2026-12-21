package main

import "testing"

// /tabcost?ctx= / ?url= — the one-target selector (ledger #11504). The full walk
// is deadline-capped and reaches only the first few tabs of a loaded seat, so a
// page asking for its OWN row never got one; the selector spends the pass on
// the named target alone. Pure predicate, pinned.
func TestTabcostWants(t *testing.T) {
	const id = "A4D47A87347718D9AE0A75FA216FFA07"
	cases := []struct {
		only, targetID, url string
		want                bool
	}{
		{"", id, "http://localhost:8090/#v=canvas", true}, // no selector: today's full walk
		{"", "", "", true},
		{id, id, "https://example.test/", true},                          // by targetId, exact
		{id[:8], id, "https://example.test/", false},                     // a prefix is not the id
		{"localhost:8090", id, "http://localhost:8090/#v=canvas", true},  // by url substring
		{"localhost:8088", id, "http://localhost:8090/#v=canvas", false}, // another port is another tab
		{"#c=tcb34o", id, "http://localhost:8090/#c=tcb34o", true},       // the cockpit's own self id in the hash
		{"localhost:8090", id, "", false},                                // a target with no url cannot match a url selector
	}
	for _, c := range cases {
		if got := tabcostWants(c.only, c.targetID, c.url); got != c.want {
			t.Errorf("tabcostWants(%q, %q, %q) = %v, want %v", c.only, c.targetID, c.url, got, c.want)
		}
	}
}
