package main

import "testing"

func TestChromeGuard(t *testing.T) {
	cases := []struct {
		name                 string
		seen, alive, ready   bool
		gone                 int
		wantRelaunch, wantSn bool
		wantGone             int
	}{
		{"never seen, dead -> dormant", false, false, false, 0, false, false, 0},
		{"alive+ready -> becomes seen", false, true, true, 0, false, true, 0},
		{"alive, port not yet up, never seen -> not seen yet", false, true, false, 0, false, false, 0},
		{"alive, port not yet up, already seen -> stays seen", true, true, false, 0, false, true, 0},
		{"seen, first missing tick -> grace", true, false, false, 0, false, true, 1},
		{"seen, second missing tick -> relaunch, count resets", true, false, false, 1, true, true, 0},
		{"seen, still dead after relaunch -> grace again, no tight loop", true, false, false, 0, false, true, 1},
		{"seen, process back -> count resets", true, true, true, 1, false, true, 0},
	}
	for _, c := range cases {
		r, s, g := chromeGuard(c.seen, c.alive, c.ready, c.gone)
		if r != c.wantRelaunch || s != c.wantSn || g != c.wantGone {
			t.Errorf("%s: got (relaunch=%v seen=%v gone=%d), want (%v %v %d)", c.name, r, s, g, c.wantRelaunch, c.wantSn, c.wantGone)
		}
	}
}

func TestChromeSeatLine(t *testing.T) {
	pid, bin, ok := chromeSeatLine(" 54570 /Applications/Chromium.app/Contents/MacOS/Chromium --remote-debugging-port=9333 --user-data-dir=/tmp/p1/.8-browser-chrome-9333 --no-first-run --restore-last-session")
	if !ok || pid != 54570 || bin != "/Applications/Chromium.app/Contents/MacOS/Chromium" {
		t.Fatalf("chromium parent: got (%d,%q,%v)", pid, bin, ok)
	}
	// a binary path with spaces must survive: the binary is everything before the first flag
	pid, bin, ok = chromeSeatLine("4966 /Applications/Google Chrome.app/Contents/MacOS/Google Chrome --remote-debugging-port=9333 --user-data-dir=/tmp/p")
	if !ok || pid != 4966 || bin != "/Applications/Google Chrome.app/Contents/MacOS/Google Chrome" {
		t.Fatalf("spaced path: got (%d,%q,%v)", pid, bin, ok)
	}
	for _, ln := range []string{
		"5861 /Applications/Chromium.app/Contents/MacOS/Chromium Helper --type=renderer --remote-debugging-port=9333", // helper, not the parent
		"4966 /Applications/Google Chrome.app/Contents/MacOS/Google Chrome",                                           // the operator's own browser, no debug port
		"12 /usr/bin/chromium --remote-debugging-port=9222",                                                           // a different seat/port
		"13 /usr/bin/chromium --remote-debugging-port=93331 --user-data-dir=/tmp/q",                                   // prefix match is not the seat (#76 review nit)
		"14 /usr/bin/chromium --remote-debugging-port=19333",                                                          // suffix match is not the seat either
		"   ",
	} {
		if _, _, ok := chromeSeatLine(ln); ok {
			t.Errorf("should not match: %q", ln)
		}
	}
}
