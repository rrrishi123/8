package main

import (
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// ── 8 up — the bring-up as a WIRE PROGRAM folded into the one binary (#279),
// replacing scripts/up.sh (which hardcoded an operator home path, a specific
// Firefox profile, a chat URL, and unix-only
// lsof/pgrep/jq). The theory we settled and now apply:
//   BUNDLE the machinery  — our Go binaries, paths from os.Executable, never hardcoded
//   DISCOVER the substrate — firefox/geckodriver/tmux via LookPath; probe, don't assume
//   NEVER inscribe the host — nothing external to the four bodies + probed substrate
// Missing substrate DEGRADES gracefully: no firefox -> collector-only is still a
// valid boot (the claude-web-container case).

type substrate struct {
	OS      string
	Tmux    string
	Firefox string
	Gecko   string
	Chrome  string // a chrome-family browser (chrome/chromium/edge/brave), CDP built in — no separate driver
	Engine  string // the seat to bring up: "firefox" | "chrome" | "" (dormant)
}

func look(name string) string { p, _ := exec.LookPath(name); return p }

func firefoxCandidates() []string {
	switch runtime.GOOS {
	case "darwin":
		return []string{"/Applications/Firefox.app/Contents/MacOS/firefox"}
	case "linux":
		return []string{"/usr/bin/firefox", "/usr/local/bin/firefox", "/snap/bin/firefox"}
	}
	return nil
}

// Chromium is probed before Google Chrome: the seat must be a DISTINCT app
// from the human's daily browser — both being the same bundle means OS app
// activation (dock/open -a/Spotlight) hands the human the agent's window and
// their profiles "disappear" (#10044/#10045). A Chromium install is near-always
// deliberate, so when both exist it is the seat; Chrome remains the fallback
// when it is the only member installed, and EIGHT_ENGINE names any member.
func chromeCandidates() []string {
	switch runtime.GOOS {
	case "darwin":
		return []string{
			"/Applications/Chromium.app/Contents/MacOS/Chromium",
			"/Applications/Google Chrome.app/Contents/MacOS/Google Chrome",
			"/Applications/Microsoft Edge.app/Contents/MacOS/Microsoft Edge",
			"/Applications/Brave Browser.app/Contents/MacOS/Brave Browser",
		}
	case "linux":
		return []string{
			"/usr/bin/chromium", "/usr/bin/chromium-browser", "/snap/bin/chromium",
			"/usr/bin/google-chrome", "/usr/bin/chrome", "/usr/bin/microsoft-edge", "/usr/bin/brave-browser",
		}
	}
	return nil
}

// lookChrome — DISCOVER a chrome-family browser (never inscribe a path): PATH
// first (any of the common names), then the OS's standard install locations.
func lookChrome() string {
	for _, n := range []string{"chromium", "chromium-browser", "google-chrome", "chrome", "microsoft-edge", "brave-browser", "brave"} {
		if p := look(n); p != "" {
			return p
		}
	}
	for _, cand := range chromeCandidates() {
		if st, err := os.Stat(cand); err == nil && !st.IsDir() {
			return cand
		}
	}
	return ""
}

// lookChromeMember resolves a SPECIFIC chrome-family browser by name
// (chromium|edge|brave|chrome) — PATH first, then the OS install location — so
// an explicit EIGHT_ENGINE choice wins over discovery's first-installed default.
func lookChromeMember(engine string) string {
	names := map[string][]string{
		"chromium": {"chromium", "chromium-browser"},
		"edge":     {"microsoft-edge", "microsoft-edge-stable"},
		"brave":    {"brave-browser", "brave"},
		"chrome":   {"google-chrome", "google-chrome-stable", "chrome"},
	}[engine]
	for _, n := range names {
		if p := look(n); p != "" {
			return p
		}
	}
	apps := map[string]string{
		"chromium": "/Applications/Chromium.app/Contents/MacOS/Chromium",
		"edge":     "/Applications/Microsoft Edge.app/Contents/MacOS/Microsoft Edge",
		"brave":    "/Applications/Brave Browser.app/Contents/MacOS/Brave Browser",
		"chrome":   "/Applications/Google Chrome.app/Contents/MacOS/Google Chrome",
	}
	if runtime.GOOS == "darwin" {
		if cand := apps[engine]; cand != "" {
			if st, err := os.Stat(cand); err == nil && !st.IsDir() {
				return cand
			}
		}
	}
	return ""
}

func discoverSubstrate() substrate {
	s := substrate{OS: runtime.GOOS, Tmux: look("tmux"), Gecko: look("geckodriver"), Firefox: look("firefox")}
	if s.Firefox == "" { // not on PATH — try the OS's standard install location
		for _, cand := range firefoxCandidates() {
			if st, err := os.Stat(cand); err == nil && !st.IsDir() {
				s.Firefox = cand
				break
			}
		}
	}
	s.Chrome = lookChrome()
	// Honor an explicit chrome-family member: discovery returns the first
	// installed (Chromium is probed before Chrome), so an operator who asks for
	// EIGHT_ENGINE=chrome (or edge/brave) would otherwise still get Chromium. A
	// named member overrides the first-installed default; the engine FAMILY stays
	// "chrome" (CDP is uniform), only the binary changes.
	if eng := os.Getenv("EIGHT_ENGINE"); eng != "" && eng != "firefox" {
		if b := lookChromeMember(eng); b != "" {
			s.Chrome = b
		}
	}
	// Prefer one Chrome/CDP engine: capture at display width in the browser.
	// Firefox remains available when explicitly selected or Chrome is absent.
	s.Engine = selectBrowserEngine(s, os.Getenv("EIGHT_ENGINE"))
	return s
}

func selectBrowserEngine(s substrate, preferred string) string {
	if preferred == "firefox" {
		if s.Firefox != "" && s.Gecko != "" {
			return "firefox"
		}
		return ""
	}
	switch {
	case s.Chrome != "":
		return "chrome"
	case preferred == "":
		if s.Firefox != "" && s.Gecko != "" {
			return "firefox"
		}
	}
	return ""
}

func portUp(addr string) bool {
	c, err := net.DialTimeout("tcp", addr, 300*time.Millisecond)
	if err != nil {
		return false
	}
	_ = c.Close()
	return true
}

// healthUp — LIVENESS IS NOT READINESS (#931): a wedged collector still
// accepts TCP, so portUp misread a starved process as "already up" while
// every endpoint timed out. The collector is up only if /health ANSWERS.
func healthUp(addr string) bool {
	cl := &http.Client{Timeout: 2 * time.Second}
	resp, err := cl.Get("http://" + addr + "/health")
	if err != nil {
		return false
	}
	resp.Body.Close()
	return resp.StatusCode == 200
}

// repoRoot derives the four-body root from THIS binary's location — the collector
// lives at <root>/8/collector/collector. Never a hardcoded /Users path.
func repoRoot() string {
	if exe, err := os.Executable(); err == nil {
		// <root>/8/collector/collector -> up 3 (collector dir, 8 dir, root)
		return filepath.Dir(filepath.Dir(filepath.Dir(exe)))
	}
	if wd, err := os.Getwd(); err == nil {
		return wd
	}
	return "."
}

// readyAddr — READINESS, not liveness (#931: "the probe asserts where it should
// witness"). A wedged collector keeps accepting TCP (portUp true) while every
// handler blocks — so up/watch misread it as up and never revived it. Readiness
// requires /health to actually ANSWER 200 within a short bound.
func readyAddr(addr string) bool {
	ready, _, _ := readyProbe(addr)
	return ready
}

// readyProbe — lever (a) (ready.go, ring #11060): the DOOR first, TCP second.
// A collector that opened its loopback-only readiness socket is judged there:
// O(1) answer, no shared accept queue with the public listener, so a tailnet
// flood or a pile of slow handlers cannot make a healthy collector look dead
// (the Dec 16-17 kills, #11005-#11034). When the door is absent — an older
// collector, or one that could not open it — the old TCP /health probe applies
// unchanged. Returns (ready, how, latency): how is "unix" or "tcp" on success,
// else a short reason, so the watch can LOG every miss with what it saw.
func readyProbe(addr string) (bool, string, time.Duration) {
	t0 := time.Now()
	if sock := readySockPath(addr); sock != "" { // the door of THIS addr's collector, never another's under the same home
		if _, err := os.Stat(sock); err == nil {
			resp, err := unixClient(sock, 2*time.Second).Get("http://ready/ready")
			if err == nil {
				resp.Body.Close()
				if resp.StatusCode == 200 {
					return true, "unix", time.Since(t0)
				}
				return false, fmt.Sprintf("unix /ready HTTP %d", resp.StatusCode), time.Since(t0)
			}
			// the socket file exists but nobody answers: a dead collector left it
			// behind, or a wedged one — fall through to TCP so an answer there
			// still counts, and name both failures if that fails too.
			t1 := time.Now()
			if ok, code, terr := tcpHealth(addr); ok {
				return true, "tcp", time.Since(t0)
			} else if terr != nil {
				return false, fmt.Sprintf("unix %v; tcp %v (%s)", err, terr, time.Since(t1).Round(time.Millisecond)), time.Since(t0)
			} else {
				return false, fmt.Sprintf("unix %v; tcp /health HTTP %d", err, code), time.Since(t0)
			}
		}
	}
	ok, code, err := tcpHealth(addr)
	switch {
	case ok:
		return true, "tcp", time.Since(t0)
	case err != nil:
		return false, fmt.Sprintf("tcp %v", err), time.Since(t0)
	default:
		return false, fmt.Sprintf("tcp /health HTTP %d", code), time.Since(t0)
	}
}

// tcpHealth — the pre-lever probe, unchanged: GET /health on the public
// listener within 2s. (ok, status, err).
func tcpHealth(addr string) (bool, int, error) {
	cl := &http.Client{Timeout: 2 * time.Second}
	resp, err := cl.Get("http://" + addr + "/health")
	if err != nil {
		return false, 0, err
	}
	resp.Body.Close()
	return resp.StatusCode == 200, resp.StatusCode, nil
}

func runUp() {
	root := repoRoot()
	s := discoverSubstrate()
	fmt.Printf("8 up — os=%s root=%s\n", s.OS, root)
	report := func(name, v string) {
		if v == "" {
			fmt.Printf("  %-13s absent (probe/provision)\n", name+":")
		} else {
			fmt.Printf("  %-13s %s\n", name+":", v)
		}
	}
	report("tmux", s.Tmux)
	report("firefox", s.Firefox)
	report("geckodriver", s.Gecko)
	report("chrome", s.Chrome)
	report("engine", s.Engine)

	self, _ := os.Executable()
	// A Chrome pack launches only the browser; its broker_hint is a hint, not a
	// running broker. Hold the CDP channel before discovering collector flags.
	if s.Engine == "chrome" {
		if err := prepareCDPSeat(root, s); err != nil {
			fmt.Printf("  chrome:       %v\n", err)
		}
	}

	// BODY 1 — the collector (this binary). Bundled; needs no substrate. Idempotent.
	cargs := collectorArgs()
	if healthUp(probeAddr(cargs)) {
		fmt.Printf("  collector:    already up on %s\n", probeAddr(cargs))
	} else {
		cmd := exec.Command(self, cargs...)
		cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
		if err := cmd.Start(); err != nil {
			fmt.Printf("  collector:    FAILED: %v\n", err)
		} else {
			fmt.Printf("  collector:    started (pid %d) args=%v\n", cmd.Process.Pid, cargs)
		}
	}
	// #347 gap 3, scope stated: the web cockpit is a vite app — `up` does not
	// start it (scripts/cockpit.sh does); folding a static web/dist serve into
	// the binary is a filed follow-up, not a silent omission.
	fmt.Println("  cockpit:      out of scope — vite app (scripts/cockpit.sh); static-serve fold-in is filed")

	// BODY 3 — the wire (MITM witness proxy, GET /host). Bundled machinery from
	// http-mcp; absent binary degrades with a build hint (#311: shipped features
	// must be live features — /host was code-only for 5 days because nothing
	// started the wire).
	wireUp(root, probeAddr(cargs))

	// BODY 2 — the browser seat. DISCOVERED substrate; absent => dormant, not fatal.
	// Chrome/CDP is preferred; Firefox is opt-in or the available fallback.
	if s.Engine == "" {
		fmt.Println("  browser:      DORMANT — no firefox+geckodriver or chrome-family browser; collector-only is a valid boot")
		return
	}
	seatPort := 4444
	if s.Engine == "chrome" {
		seatPort = 9333
	}
	if portUp(fmt.Sprintf("127.0.0.1:%d", seatPort)) {
		fmt.Printf("  browser:      %s seat already up on :%d\n", s.Engine, seatPort)
		return
	}
	if s.Engine == "firefox" {
		packUp(root)
	} else {
		packUpEngine(root, s.Engine, seatPort, s.Chrome)
	}
}

// wireBin discovers the wire binary — build.sh output first, then the install.sh
// target, then PATH. Never a hardcoded user path.
func wireBin(root string) string {
	for _, p := range []string{
		filepath.Join(root, "http-mcp", ".bin", "wire"),
		eightPath("bin/wire"),
	} {
		if st, err := os.Stat(p); err == nil && !st.IsDir() {
			return p
		}
	}
	return look("wire")
}

// wireUp starts the wire on :4724 witnessing into the collector (shared by `up`
// and the watch guard). Idempotent; absent binary degrades, never fatal.
func wireUp(root, collectorAddr string) {
	if portUp("127.0.0.1:4724") {
		fmt.Println("  wire:         already up on :4724")
		return
	}
	wb := wireBin(root)
	if wb == "" {
		fmt.Println("  wire:         binary absent (http-mcp build.sh, or install.sh) — /host dormant")
		return
	}
	// The wire is a credential-handling MITM — bind it to loopback by default so it is
	// never exposed on the network (SECURITY.md); EIGHT_WIRE_BIND opts into a wider bind
	// for a deliberate mesh case. Reported from a clean VM (2026-10-13): it bound ":4724"
	// = all interfaces. The readiness probe above already expects 127.0.0.1:4724.
	wireBind := os.Getenv("EIGHT_WIRE_BIND")
	if wireBind == "" {
		wireBind = "127.0.0.1:4724"
	}
	cmd := exec.Command(wb, "-listen", wireBind, "-witness", "http://"+collectorAddr)
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	if err := cmd.Start(); err != nil {
		fmt.Printf("  wire:         FAILED: %v\n", err)
	} else {
		fmt.Printf("  wire:         started (pid %d, witness -> %s)\n", cmd.Process.Pid, collectorAddr)
	}
}

// packUp launches the firefox seat via the browser pack (shared by `up` and the
// watch guard). The pack owns replace-stale-seat semantics; we just fire it.
// packUp launches the firefox seat (the watchdog + legacy callers' default).
func packUp(root string) { packUpEngine(root, "firefox", 4444, "") }

// packUpEngine launches a seat of the given engine via the browser pack (shared
// by `up` and the watch guard). The pack owns replace-stale-seat semantics and,
// for a chrome-family engine, starts its own channel broker and registers it —
// we just fire it. firefox carries our profile; a chrome-family engine carries
// the discovered binary via --bin (the pack manages its own user-data-dir).
func packUpEngine(root, engine string, port int, bin string) {
	// the pack is built by adapters/build.sh into .bin/ (the in-tree
	// browser/browser binary is untracked and gone on a fresh clone) — same
	// resolution as up.sh's BROWSERPACK and the collector's adaptersRoot()
	// (EIGHT_ADAPTERS overrides the root). The legacy in-tree path stays as a
	// fallback for a dev checkout that built it by hand.
	pack := ""
	for _, cand := range []string{
		filepath.Join(adaptersRoot(), ".bin", "browser"),
		filepath.Join(root, "adapters", ".bin", "browser"),
		filepath.Join(root, "adapters", "browser", "browser"),
	} {
		if st, err := os.Stat(cand); err == nil && !st.IsDir() {
			pack = cand
			break
		}
	}
	if pack == "" {
		fmt.Printf("  browser:      pack not built at %s (run adapters/build.sh → .bin/browser)\n", filepath.Join(adaptersRoot(), ".bin", "browser"))
		return
	}
	args := []string{"up", "--engine", engine, "--port", fmt.Sprint(port)}
	label := ""
	if engine == "firefox" {
		profile := filepath.Join(root, "8", ".firefox-profile") // OUR profile, not the office one
		args = append(args, "--profile", profile)
		label = "profile " + profile
	} else if bin != "" {
		args = append(args, "--bin", bin)
		label = "bin " + bin
	}
	cmd := exec.Command(pack, args...)
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	if err := cmd.Start(); err != nil {
		fmt.Printf("  browser:      %s seat FAILED: %v\n", engine, err)
	} else {
		fmt.Printf("  browser:      %s seat starting via browser pack (pid %d, %s)\n", engine, cmd.Process.Pid, label)
	}
}

// ── boot.json — launch flags persisted (#347 gaps 1+2). Serve mode records its
// own argv, so `up` boots and `watch` revives the collector WIRED the way the
// operator last ran it (brokers, gecko session, session-file), never bare. A
// faithful copy of argv beats reconstructing flags.
func bootFile() string { return eightPath("boot.json") }

func persistBootArgs() {
	// Only the canonical :7070 witness owns the shared revive config (boot.json).
	// An auxiliary collector (e.g. the :7199 fleet-ci smoke) starting LATER must
	// not clobber it with its barer args — otherwise `watch` reads boot.json and
	// "revives" the witness on the wrong port with no brokers/gecko, leaving the
	// real witness unguarded (observed 2026-10-28: a :7199 smoke poisoned the
	// :7070 revive path). probeAddr defaults to :7070 when -listen is unset.
	if !ownsBootConfig(os.Args[1:]) {
		return
	}
	os.MkdirAll(eightHome(), 0o755)
	if b, err := json.Marshal(os.Args[1:]); err == nil {
		_ = os.WriteFile(bootFile(), b, 0o644)
	}
}

// ownsBootConfig reports whether a collector started with these args is the
// canonical :7070 witness — the only one allowed to own the shared boot.json
// that `watch` revives from. Any other listener (the :7199 fleet-ci smoke, a
// nonstandard -listen) is auxiliary and must not clobber it.
func ownsBootConfig(args []string) bool {
	return probeAddr(args) == "127.0.0.1:7070"
}

// collectorArgs — how up/watch start the collector: the persisted launch flags
// when present; else a discovered minimum (probe the broker port, wire the
// session file if one exists) — never inscribe, never assume.
func collectorArgs() []string {
	if b, err := os.ReadFile(bootFile()); err == nil {
		var a []string
		if json.Unmarshal(b, &a) == nil && len(a) > 0 {
			return a
		}
	}
	args := []string{"-listen", ":7070"}
	if os.Getenv("EIGHT_ENGINE") != "firefox" && portUp("127.0.0.1:4446") {
		args = append(args, "-brokers", "chrome=http://127.0.0.1:4446")
		return args
	}
	if portUp("127.0.0.1:4445") {
		args = append(args, "-brokers", "fox=http://127.0.0.1:4445")
	}
	if sf := eightPath("gecko.json"); func() bool { _, e := os.Stat(sf); return e == nil }() {
		args = append(args, "-session-file", sf)
	}
	return args
}

// probeAddr — the dialable address of the collector those args would start
// (":7070" -> "127.0.0.1:7070"), so up/watch probe the RIGHT port when the
// operator runs a nonstandard -listen.
func probeAddr(args []string) string {
	addr := ":7070"
	for i, a := range args {
		if a == "-listen" && i+1 < len(args) {
			addr = args[i+1]
		}
	}
	if strings.HasPrefix(addr, ":") {
		addr = "127.0.0.1" + addr
	}
	return addr
}

// foxSeat — (pid, rssMB) of the PARENT firefox running our pack profile, via
// POSIX ps (the one external probe watch makes; mac has no /proc). Judge the
// PROCESS, never the BiDi socket — under capture load the socket saturates and
// looks dead while Firefox is merely busy (watchdog.sh's hard lesson).
func foxSeat() (int, int) {
	out, err := exec.Command("ps", "-axo", "pid=,rss=,command=").Output()
	if err != nil {
		return 0, 0
	}
	for _, ln := range strings.Split(string(out), "\n") {
		if !strings.Contains(ln, "8/.firefox-profile") || strings.Contains(ln, "-contentproc") || strings.Contains(ln, "geckodriver") {
			continue // parent surface only: children carry -contentproc
		}
		f := strings.Fields(ln)
		if len(f) < 3 {
			continue
		}
		pid, _ := strconv.Atoi(f[0])
		rssKB, _ := strconv.Atoi(f[1])
		if pid > 0 {
			return pid, rssKB / 1024
		}
	}
	return 0, 0
}

// runWatch — `8 watch`: supervision folded into the one binary (#279, #347).
// Every 15s: (1) collector port down -> revive it WIRED from boot.json (a bare
// revival would silently drop the fox/gecko wiring — worse than the bash
// watchdog it replaces); (2) firefox guard, but ONLY for a seat this watch has
// SEEN alive — it never starts a browser the operator didn't. Process-judged
// death -> pack relaunch; parent RSS >4500MB on two consecutive ticks (the
// sustained-bloat recycle threshold, not a single oscillation spike) -> pack
// replace. The pack owns the actual seat semantics. (3) chrome guard, same
// seen-once contract (watch_chrome.go): the CDP seat on :9333 had no guard and
// stayed down for three days after a tmux kill (2026-12-03..06) while /health
// kept listing it. Process gone two ticks -> pack relaunch with the SAME binary;
// the collector's brokerHealLoop then re-wires :4446 onto the fresh ws.
func runWatch() {
	self, _ := os.Executable()
	root := repoRoot()
	fmt.Println("8 watch — supervising the collector + seen firefox/chrome seats (Go os/exec + POSIX ps)")
	seenFox, highMem := false, 0
	seenChrome, chromeGone, chromeBin := false, 0, ""
	var child *exec.Cmd // the last collector THIS watch spawned
	misses := 0
	for {
		cargs := collectorArgs()
		var verdict string
		ready, how, lat := readyProbe(probeAddr(cargs))
		verdict, misses = watchDecision(ready, misses, procAlive(child))
		if !ready {
			// lever (a): every miss is LOGGED with what the probe saw, so a kill
			// is explained by its own log line and never reconstructed from the
			// kernel afterwards (#11028-#11034). Ready ticks stay silent.
			fmt.Printf("  collector unready tick %d/%d (%s) — %s, %s\n", misses, watchKillAfter, verdict, how, lat.Round(time.Millisecond))
		}
		switch verdict {
		case "spawn":
			cmd := exec.Command(self, cargs...)
			cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
			if err := cmd.Start(); err == nil {
				child = cmd
				go func(c *exec.Cmd) { _ = c.Wait() }(cmd) // reap: an exited child must not linger as a zombie
				fmt.Printf("  collector was down -> revived (pid %d) after %d unready ticks args=%v\n", cmd.Process.Pid, misses, cargs)
				misses = 0
			}
		case "kill":
			fmt.Printf("  collector pid %d alive but unready for %d ticks -> SIGTERM (wedged, #931)\n", child.Process.Pid, misses)
			_ = child.Process.Signal(syscall.SIGTERM)
			child = nil
			misses = watchSpawnAfter - 1 // the next unready tick spawns the replacement
		}
		if !portUp("127.0.0.1:4724") { // wire down -> revive, same contract as the collector
			wireUp(root, probeAddr(collectorArgs()))
		}
		pid, rssMB := foxSeat()
		if pid != 0 && portUp("127.0.0.1:4444") {
			seenFox = true
		}
		if seenFox {
			switch {
			case pid == 0: // the process is gone — not a busy socket, gone
				fmt.Println("  firefox seat gone -> pack relaunch")
				packUp(root)
				highMem = 0
			case rssMB > 4500:
				highMem++
				if highMem >= 2 { // sustained, not a spike (aperture oscillates ~3.5-4.6GB)
					fmt.Printf("  firefox parent %dMB sustained -> pack recycle\n", rssMB)
					packUp(root)
					highMem = 0
				}
			default:
				highMem = 0
			}
		}
		cpid, cbin := chromeSeat()
		cready := portUp("127.0.0.1:9333")
		if cpid != 0 && cready && cbin != "" {
			chromeBin = cbin // remember the operator's engine while it is alive
		}
		var relaunch bool
		relaunch, seenChrome, chromeGone = chromeGuard(seenChrome, cpid != 0, cready, chromeGone)
		if relaunch {
			fmt.Printf("  chrome seat gone -> pack relaunch on :9333 (bin %s); broker heal re-wires :4446\n", chromeBin)
			packUpEngine(root, "chrome", 9333, chromeBin)
		}
		time.Sleep(15 * time.Second)
	}
}

// watchDecision — the collector-supervision verdict for one 15s tick, pure so it
// is testable without the loop. `ready` is whether /health answered 200,
// `misses` the consecutive unready ticks before this one, `childAlive` whether
// the last collector this watch spawned still exists.
//
//	ready                                  -> "ok"    (misses reset)
//	unready, child gone, >=watchSpawnAfter -> "spawn" (~45s of silence)
//	unready, child alive, >=watchKillAfter -> "kill"  (alive but not answering: the #931 wedge)
//	otherwise                              -> "wait"
//
// Before this (2026-10-27..30, /private/tmp/watch-8.log) ONE slow /health under
// host load forked a duplicate collector every 15s; it failed to bind :7070,
// exited, and — never waited on — stayed a zombie (88 of them), while a true
// revive dropped every witness client. Hysteresis + a liveness check on our own
// child + reaping closes all three.
const (
	watchSpawnAfter = 3
	watchKillAfter  = 8
)

func watchDecision(ready bool, misses int, childAlive bool) (string, int) {
	if ready {
		return "ok", 0
	}
	misses++
	switch {
	case childAlive && misses >= watchKillAfter:
		return "kill", misses
	case !childAlive && misses >= watchSpawnAfter:
		return "spawn", misses
	}
	return "wait", misses
}

// procAlive — true while the process this watch started still exists. Once the
// reaper goroutine has Wait()ed it, Signal reports the process as finished.
func procAlive(cmd *exec.Cmd) bool {
	return cmd != nil && cmd.Process != nil && cmd.Process.Signal(syscall.Signal(0)) == nil
}
