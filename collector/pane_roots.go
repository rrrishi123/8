package main

// pane_roots.go — LEVER (f) DELTA on #93 (ring #11046 / #11047 / #11060 / #11080):
// a pane's transcript is looked up under the PANE'S OWN ACCOUNT, and never by
// reading whole transcripts into memory.
//
// Measured Dec 21 (lsof inside the burst, n=30): every 15s epochLoop asked
// paneTranscript for every mind pane; for a pane whose uuid had no file under
// the process's config root, paneJsonlByContent read EVERY .jsonl in the
// project dir whole (os.ReadFile, 357/273/266MB files) before trimming to the
// last 1MB — 1.1-1.9GB of garbage per tick on BOTH hubs, and on :7071 a
// guaranteed miss every tick because its Ultra-account panes keep their
// transcripts under ~/.claude-work while the glob looked under ~/.claude.
//
// #93 made the roots follow the PROCESS's CLAUDE_CONFIG_DIR (one hub = one
// account). One binary witnessing N tmux servers has N accounts in one
// process, so the root must follow the PANE: read from the pane process's own
// environment (identity_account.go's ps -wwE, the same outside-in read the
// account label uses), cached per pid. Three caches, all bounded by what is
// live:
//
//   paneConfigDir   pid -> config root        (ps -wwE once per pid per minute)
//   tailNorm        path -> normalised last 1MB, memoised on (size, mtime):
//                   an unchanged transcript is never read again; a growing one
//                   is read with ReadAt, tail only
//   paneTranscript  pane -> (pid, path): a resolved pane resolves to the same
//                   file for a minute while its pid is unchanged and the file
//                   exists — no ps, no glob, no dir walk
//
// Nothing here changes WHICH transcript a pane maps to for the single-account
// case: with no CLAUDE_CONFIG_DIR in the pane's env the root is the process's
// own (claudeConfigDir), exactly #93's behaviour.

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

// ── per-pane config root ─────────────────────────────────────────────────────

// parsePsConfigDirs — PURE: `ps -wwE -o pid=,command=` output -> pid ->
// CLAUDE_CONFIG_DIR as the process carries it ("" = none = the default root).
func parsePsConfigDirs(out string) map[string]string {
	dirs := map[string]string{}
	for _, ln := range strings.Split(out, "\n") {
		ln = strings.TrimSpace(ln)
		if ln == "" {
			continue
		}
		pid, rest, _ := strings.Cut(ln, " ")
		if _, err := strconv.Atoi(pid); err != nil {
			continue
		}
		dirs[pid] = configDirFromEnvLine(rest)
	}
	return dirs
}

const paneConfigTTL = 60 * time.Second

var (
	pcMu  sync.Mutex
	pcAt  = map[string]time.Time{}
	pcDir = map[string]string{} // pid -> raw CLAUDE_CONFIG_DIR ("" = default)
)

// paneRootFor — PURE: the config root for a pane whose process carries `dir`
// in its env: that dir (absolute) when set, else the hub's own root.
func paneRootFor(dir, processRoot string) string {
	dir = strings.TrimSpace(dir)
	if dir == "" {
		return processRoot
	}
	if abs, err := filepath.Abs(dir); err == nil {
		return abs
	}
	return dir
}

// paneConfigDir — the config root of the PANE's own account. The env is read
// from the pane's CARRIER (the claude child, when the pane pid is a shell) or
// the pane pid itself, with one `ps -wwE -p <pid>` per pid per minute. "" pid
// (no pane process) resolves to the hub's own root.
func paneConfigDir(pid string) string {
	if pid == "" {
		return claudeConfigDir()
	}
	if d, ok := paneConfigDirKnown(pid); ok {
		return paneRootFor(d, claudeConfigDir())
	}
	envPid := pid
	if c := paneCarriers()[pid]; c != "" {
		envPid = c
	}
	dir := ""
	if out, err := exec.Command("ps", "-wwE", "-o", "pid=,command=", "-p", envPid).Output(); err == nil || len(out) > 0 {
		dir = parsePsConfigDirs(string(out))[envPid]
	}
	paneConfigDirSet(pid, dir)
	return paneRootFor(dir, claudeConfigDir())
}

// paneConfigDirKnown — the cached raw dir for a pid, if fresh. No ps.
func paneConfigDirKnown(pid string) (string, bool) {
	pcMu.Lock()
	defer pcMu.Unlock()
	if at, ok := pcAt[pid]; ok && time.Since(at) < paneConfigTTL {
		return pcDir[pid], true
	}
	return "", false
}

// paneConfigDirSet — remember a pid's raw dir (also what tests seed).
func paneConfigDirSet(pid, dir string) {
	pcMu.Lock()
	pcAt[pid], pcDir[pid] = time.Now(), dir
	// bounded by what is live: forget pids not seen for ten TTLs
	for p, at := range pcAt {
		if time.Since(at) > 10*paneConfigTTL {
			delete(pcAt, p)
			delete(pcDir, p)
		}
	}
	pcMu.Unlock()
}

// sessionDirsFor — the sessions/ dirs to try for a pid: the pid's own account
// root first WHEN ALREADY KNOWN (no ps from here — paneUUIDsScan calls this
// for every claude process), then #93's own-then-default roots.
func sessionDirsFor(pid string) []string {
	dirs := claudePaths("sessions")
	if d, ok := paneConfigDirKnown(pid); ok && d != "" {
		own := filepath.Join(paneRootFor(d, claudeConfigDir()), "sessions")
		if len(dirs) == 0 || dirs[0] != own {
			dirs = append([]string{own}, dirs...)
		}
	}
	return dirs
}

// ── transcript tail memo ─────────────────────────────────────────────────────

const tailBytes = 1 << 20

type tailRec struct {
	size int64
	mod  time.Time
	norm string
	at   time.Time
}

var (
	tailMu    sync.Mutex
	tailCache = map[string]tailRec{}
	tailReads int // how many times a file was actually read (tests)
)

// tailNorm — the normalised (normAlnum) LAST 1MB of a transcript, memoised on
// (size, mtime): a transcript nobody wrote since the last call costs one stat.
// A growing one is read with ReadAt from size-1MB — never the whole file.
func tailNorm(path string) string {
	fi, err := os.Stat(path)
	if err != nil {
		return ""
	}
	tailMu.Lock()
	if r, ok := tailCache[path]; ok && r.size == fi.Size() && r.mod.Equal(fi.ModTime()) {
		r.at = time.Now()
		tailCache[path] = r
		tailMu.Unlock()
		return r.norm
	}
	tailMu.Unlock()
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	off := int64(0)
	n := fi.Size()
	if n > tailBytes {
		off, n = fi.Size()-tailBytes, tailBytes
	}
	buf := make([]byte, n)
	if _, err := f.ReadAt(buf, off); err != nil && n > 0 {
		// a file shrinking under us: use what we got
		buf = buf[:0]
	}
	norm := normAlnum(string(buf))
	tailMu.Lock()
	tailReads++
	if old, ok := tailCache[path]; ok {
		tailBytesHeld -= len(old.norm)
	}
	tailCache[path] = tailRec{size: fi.Size(), mod: fi.ModTime(), norm: norm, at: time.Now()}
	tailBytesHeld += len(norm)
	// bounded by BYTES, not entries (pmf #11107): evict least-recently-used
	// tails until the memo fits its budget — the entry just added stays.
	for tailBytesHeld > tailBudget && len(tailCache) > 1 {
		var oldest string
		var oldestAt time.Time
		for p, r := range tailCache {
			if p != path && (oldest == "" || r.at.Before(oldestAt)) {
				oldest, oldestAt = p, r.at
			}
		}
		if oldest == "" {
			break
		}
		tailBytesHeld -= len(tailCache[oldest].norm)
		delete(tailCache, oldest)
	}
	tailMu.Unlock()
	return norm
}

// tailBudget — the most normalised tail text the memo may hold (64MB: ~60
// live transcripts at the 1MB cap; today's dirs need 30-60MB). A var so a
// test can shrink it.
var (
	tailBudget    = 64 << 20
	tailBytesHeld int
)

// ── pane -> transcript memo ─────────────────────────────────────────────────

const paneTranscriptTTL = 60 * time.Second

type ptRec struct {
	pid  string
	path string
	at   time.Time
}

var (
	ptMu    sync.Mutex
	ptCache = map[string]ptRec{} // pane id -> last resolution
)

// paneTranscriptCached — the pane's last resolved transcript, valid while the
// pane's pid is unchanged, the file still exists and the memo is younger than
// paneTranscriptTTL. Returns the path and its CURRENT mtime (a stat, so a
// writing pane still reports fresh).
func paneTranscriptCached(pane, pid string) (string, time.Time, bool) {
	ptMu.Lock()
	r, ok := ptCache[pane]
	ptMu.Unlock()
	if !ok || r.path == "" || r.pid != pid || time.Since(r.at) >= paneTranscriptTTL {
		return "", time.Time{}, false
	}
	fi, err := os.Stat(r.path)
	if err != nil {
		return "", time.Time{}, false
	}
	return r.path, fi.ModTime(), true
}

// paneTranscriptRemember — record a resolution ("" path records a miss, which
// is never served from the memo: a fresh pane may match on the next tick once
// its transcript exists).
func paneTranscriptRemember(pane, pid, path string) {
	ptMu.Lock()
	ptCache[pane] = ptRec{pid: pid, path: path, at: time.Now()}
	ptMu.Unlock()
}

// paneRootsReset — forget every memo (tests).
func paneRootsReset() {
	pcMu.Lock()
	pcAt, pcDir = map[string]time.Time{}, map[string]string{}
	pcMu.Unlock()
	tailMu.Lock()
	tailCache, tailReads, tailBytesHeld = map[string]tailRec{}, 0, 0
	tailMu.Unlock()
	ptMu.Lock()
	ptCache = map[string]ptRec{}
	ptMu.Unlock()
}

// tailReadCount — reads since the last reset (tests).
func tailReadCount() int {
	tailMu.Lock()
	defer tailMu.Unlock()
	return tailReads
}
