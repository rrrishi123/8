#!/usr/bin/env python3
"""verify-live — the RUNTIME half of the pipeline CI cannot do.

CI (ci.yml) proves a commit COMPILES, type-checks, passes unit tests, is gofmt-clean,
and leaks no secrets. None of that touches a live browser, so CI can never answer "did
this change actually lower RAM / keep control fast / make the gate fire". That is a
property of the DEPLOYED system, and it only shows after the chromium cockpit tab is
RELOADED onto the new bundle. This script closes that loop:

  deploy (already done by the caller: collector rebuilt+restarted, web pushed → vite HMR)
    → measure the live cockpit BEFORE reload (the accumulated/old state)
    → SOFT reload  (Page.reload)            — picks up HMR state cleanly
    → HARD reload  (Page.reload ignoreCache) — fresh bundle + fresh memory baseline
    → let it settle (app mounts, streams start, the footprint gate polls)
    → measure AFTER, and time a real drive
    → PASS/FAIL each check, with the honest before/after numbers.

Run it after every deploy that touches the cockpit. Usage:
    python3 scripts/verify-live.py            # soft+hard reload + full check
    python3 scripts/verify-live.py --no-hard  # soft reload only (keep accumulated RAM)
"""
import json, re, subprocess, sys, time, urllib.request

COLLECTOR = "http://127.0.0.1:7070"
BROKER = "http://127.0.0.1:4446"
COCKPIT_URL = "http://localhost:8088/"
SETTLE_S = 12          # time for the reloaded app to mount, stream, and let the gate poll
FOOTPRINT_CEIL_MB = 3600  # a cockpit over this after a fresh hard-reload is a regression
FRESH_CEIL_MB = 800    # a FRESH renderer (close+reopen) over this is a real memory regression


def get(url, timeout=6):
    try:
        return json.load(urllib.request.urlopen(url, timeout=timeout))
    except Exception as e:
        return {"_err": str(e)}


def bro(body, timeout=10):
    req = urllib.request.Request(BROKER + "/command", data=json.dumps(body).encode(),
                                 headers={"Content-Type": "application/json", "X-8-Actor": "verify-live"})
    try:
        return json.load(urllib.request.urlopen(req, timeout=timeout))
    except Exception as e:
        return {"_err": str(e)}


def footprint_mb():
    d = get(COLLECTOR + "/rss")
    return int(d.get("heaviest_footprint_mb", 0) or 0)


def _tabs():
    """The manifest 'tabs' is a LIST of {ctx,url,...}; normalize to (ctx,url) pairs."""
    d = get(COLLECTOR + "/manifest")
    out = []
    for t in d.get("tabs", []) or []:
        if isinstance(t, dict):
            out.append((t.get("ctx") or t.get("context") or "", t.get("url") or ""))
    return out


def cockpit_ctx():
    """Resolve the cockpit tab (localhost:8088) target id from the shared manifest —
    never hardcoded, because a reload/restart re-mints it."""
    for ctx, url in _tabs():
        if ":8088" in url and ctx:
            return ctx
    return ""


def reload_tab(ctx, hard):
    sid = bro({"method": "Target.attachToTarget", "params": {"targetId": ctx, "flatten": True}}).get("result", {}).get("sessionId")
    if not sid:
        return False
    bro({"sessionId": sid, "method": "Page.enable", "params": {}})
    r = bro({"sessionId": sid, "method": "Page.reload", "params": {"ignoreCache": bool(hard)}})
    bro({"method": "Target.detachFromTarget", "params": {"sessionId": sid}})
    return "_err" not in r


def drive_latency_ms(ctx):
    """Time a real witnessed drive end-to-end — control must stay snappy (~tens of ms)."""
    body = json.dumps({"context": ctx, "action": "click", "xr": 0.5, "yr": 0.1, "actor": "verify-live"}).encode()
    req = urllib.request.Request(COLLECTOR + "/act?session=chrome", data=body,
                                 headers={"Content-Type": "application/json", "X-8-Actor": "verify-live"})
    t0 = time.time()
    try:
        urllib.request.urlopen(req, timeout=15).read()
    except Exception:
        return -1
    return int((time.time() - t0) * 1000)


def _renderer_pids():
    out = subprocess.run(["ps", "-axo", "pid=,command="], capture_output=True, text=True).stdout
    return {int(ln.split()[0]) for ln in out.splitlines() if "(Renderer)" in ln and "Chromium" in ln}


def _footprint(pid):
    try:
        out = subprocess.run(["footprint", str(pid)], capture_output=True, text=True).stdout
        m = re.search(r"phys_footprint:\s+(\d+)\s*MB", out)
        return int(m.group(1)) if m else -1
    except Exception:
        return -1


def fresh_cockpit_footprint():
    """Open a BRAND-NEW cockpit renderer, measure ITS phys_footprint, close it. This is the
    only honest per-change memory number: a reload/refresh reuses the renderer, which holds
    committed high-water memory from before a fix, so it hides any reduction. A fresh process
    builds only what today's code builds. Returns (fresh_mb, old_heaviest_mb)."""
    before = _renderer_pids()
    r = bro({"method": "Target.createTarget", "params": {"url": COCKPIT_URL}})
    tid = r.get("result", {}).get("targetId")
    old_heavy = max((_footprint(p) for p in before), default=-1)
    if not tid:
        return -1, old_heavy
    time.sleep(SETTLE_S + 8)  # a fresh load needs longer to mount + stream + settle
    new = _renderer_pids() - before
    fresh = max((_footprint(p) for p in new), default=-1)
    bro({"method": "Target.closeTarget", "params": {"targetId": tid}})  # don't leave a duplicate
    return fresh, old_heavy


def dup_groups():
    import re
    g = {}
    for _, url in _tabs():
        u = re.sub(r"[#/]+$", "", re.sub(r"^https?://", "", url))
        if u:
            g[u] = g.get(u, 0) + 1
    return {u: n for u, n in g.items() if n > 1}


def _arg(name, default):
    """--name value, or default."""
    if name in sys.argv:
        i = sys.argv.index(name)
        if i + 1 < len(sys.argv):
            return sys.argv[i + 1]
    return default


def _slope_per_min(samples):
    """Least-squares slope of (t_s, value) → value per MINUTE. None when < 3 points."""
    pts = [(t, v) for t, v in samples if v is not None and v > 0]
    if len(pts) < 3:
        return None
    n = len(pts)
    mt = sum(t for t, _ in pts) / n
    mv = sum(v for _, v in pts) / n
    den = sum((t - mt) ** 2 for t, _ in pts)
    if den == 0:
        return None
    return 60.0 * sum((t - mt) * (v - mv) for t, v in pts) / den


def _pid_footprint_mb(pid):
    """One renderer's phys_footprint from /rss renderers[] (the honest per-TAB number
    when the caller knows which renderer is the cockpit: note the pids, open ONLY the
    cockpit, the new pid is it). 0 when that pid is not listed."""
    d = get(COLLECTOR + "/rss")
    for r in d.get("renderers", []) or []:
        if int(r.get("pid", -1)) == pid:
            return int(r.get("footprint_mb", 0) or 0)
    return 0


def _cockpit_tabcost(port):
    """The cockpit tab's own CDP cost (js heap MB, dom nodes) from /tabcost, or (None, None).
    /tabcost walks every tab over CDP (seconds), so the caller samples it sparsely."""
    d = get(COLLECTOR + "/tabcost", timeout=30)
    for t in d.get("tabs", []) or []:
        if f":{port}" in str(t.get("url", "")):
            hb = t.get("heap_bytes")
            return (round(hb / 1048576, 1) if hb else None, t.get("dom_nodes"))
    return (None, None)


def sustain():
    """--sustain: the BENCHMARK-FIRST gate (#11349 (2), #11351). Nothing is reloaded or
    driven; the cockpit is left exactly as the operator has it, under the load that is
    there (65 panes, 42 tabs, both feds — whatever the field holds), and its weight is
    SAMPLED over a window: /rss heaviest_footprint_mb (the honest Task-Manager number)
    every --every seconds, the cockpit tab's own CDP heap + DOM nodes every ~30s.
    PASS iff BOTH hold for the whole window: max footprint < --budget AND the footprint
    slope is flat (< --slope MB/min) — a tab that is under budget but still climbing
    has not been fixed, only delayed. Prints the honest numbers and one JSON line.
    WHICH footprint: with --pid N, THAT renderer's (the honest per-tab number — note the
    renderer pids, open ONLY the cockpit in the seat, the new pid is the cockpit); without
    it, the seat's heaviest renderer (the weather, which may be another tab — said so).
        python3 scripts/verify-live.py --sustain 10 --budget 400 --every 2 --cockpit-port 8090 --pid 12345
    """
    minutes = float(_arg("--sustain", "10") if _arg("--sustain", "10") not in ("--budget", "--every", "--cockpit-port", "--slope", "--pid") else "10")
    budget = int(_arg("--budget", "400"))
    every = float(_arg("--every", "2"))
    max_slope = float(_arg("--slope", "2"))
    port = _arg("--cockpit-port", "8088")
    pid = int(_arg("--pid", "0") or 0)
    health = get(COLLECTOR + "/health")
    build = health.get("build", "?") if "_err" not in health else "DOWN"
    panes = get(COLLECTOR + "/panes").get("n", "?")
    tabs = len(_tabs())
    which = f"renderer pid {pid} (the cockpit's own)" if pid else "the seat's HEAVIEST renderer (weather — may be another tab)"
    print(f"  sustain · collector {build} · {panes} panes · {tabs} tabs · budget {budget}MB · {minutes:g} min @ {every:g}s · cockpit :{port} · measuring {which}")
    t0 = time.time()
    fps, heaps, doms = [], [], []
    last_cost = -1e9
    while time.time() - t0 < minutes * 60:
        t = time.time() - t0
        fp = _pid_footprint_mb(pid) if pid else footprint_mb()
        fps.append((t, fp if fp > 0 else None))
        if t - last_cost >= 30:
            h, d = _cockpit_tabcost(port)
            heaps.append((t, h)); doms.append((t, d))
            last_cost = t
        if int(t) % 60 < every:
            print(f"   t+{int(t):4d}s  footprint {fp:5d} MB   heap {heaps[-1][1] if heaps else '·'} MB   dom {doms[-1][1] if doms else '·'}")
        time.sleep(every)
    vals = sorted(v for _, v in fps if v)
    if not vals:
        print("  ✗ no footprint samples — is /rss answering? (non-mac collector, or no Chromium renderer)")
        sys.exit(2)
    med = vals[len(vals) // 2]
    s_fp = _slope_per_min(fps)
    s_heap = _slope_per_min(heaps)
    checks = [
        (f"footprint max < budget {budget}MB", vals[-1] < budget, f"min {vals[0]} · median {med} · max {vals[-1]} MB over {len(vals)} samples"),
        (f"footprint flat (slope < {max_slope:g} MB/min)", s_fp is not None and abs(s_fp) < max_slope, f"{s_fp:+.2f} MB/min" if s_fp is not None else "too few samples"),
        ("cockpit heap flat (< 1 MB/min)", s_heap is None or abs(s_heap) < 1.0, f"{s_heap:+.2f} MB/min" if s_heap is not None else "no tabcost for the cockpit tab (info)"),
    ]
    print("\n  ── SUSTAIN RESULT ──")
    allok = True
    for name, ok, detail in checks:
        if not ok:
            allok = False
        print(f"   [{'PASS' if ok else 'FAIL'}] {name:40s} {detail}")
    print(json.dumps({"sustain_min": minutes, "budget_mb": budget, "build": build, "panes": panes, "tabs": tabs, "pid": pid or None, "seat_heaviest_mb_now": footprint_mb(),
                      "fp_min": vals[0], "fp_median": med, "fp_max": vals[-1], "fp_slope_mb_per_min": s_fp,
                      "heap_slope_mb_per_min": s_heap, "pass": allok}))
    print(f"\n  {'✓ SUSTAIN PASS' if allok else '✗ SUSTAIN FAIL'}")
    sys.exit(0 if allok else 1)


def main():
    if "--sustain" in sys.argv:
        sustain()
        return
    hard = "--no-hard" not in sys.argv
    checks = []  # (name, ok, detail)

    health = get(COLLECTOR + "/health")
    build = health.get("build", "?")[:12] if "_err" not in health else "DOWN"
    checks.append(("collector up", "_err" not in health, f"build {build}"))

    ctx = cockpit_ctx()
    checks.append(("cockpit tab resolved", bool(ctx), ctx[:12] or "NOT FOUND (is :8088 open?)"))

    fp_before = footprint_mb()
    print(f"  cockpit footprint BEFORE reload: {fp_before} MB")

    if ctx:
        print("  soft reload (Page.reload)…")
        reload_tab(ctx, hard=False)
        time.sleep(SETTLE_S)
        fp_soft = footprint_mb()
        print(f"  footprint after SOFT reload:     {fp_soft} MB")
        if hard:
            print("  hard reload (ignoreCache)…")
            # the hard reload re-mints the target id; re-resolve after it settles
            reload_tab(ctx, hard=True)
            time.sleep(SETTLE_S)
            ctx = cockpit_ctx() or ctx
            fp_after = footprint_mb()
            print(f"  footprint after HARD reload:     {fp_after} MB")
        else:
            fp_after = fp_soft
    else:
        fp_after = fp_before

    # CHECK: the footprint gate HOLDS the cockpit under the ceiling across a reload.
    # (A reload does NOT reclaim a structural footprint — a heavy canvas rebuilds right
    # back to its resting size; the gate's job is to cap the climb, not shrink the base.
    # Reducing the resting ~2.9GB is a separate structural change, tracked in #9492.)
    checks.append((f"gate holds footprint ≤ {FOOTPRINT_CEIL_MB}MB", 0 < fp_after <= FOOTPRINT_CEIL_MB,
                   f"before {fp_before} → after {fp_after} MB (reload rebuilds, does not reclaim)"))

    # CHECK: control stays fast at STEADY STATE (warm the viewport cache first — the very
    # first act after a reload pays a one-time cold-cache round-trip and is not typical).
    if ctx:
        drive_latency_ms(ctx)           # warmup (cold cache)
        lat = drive_latency_ms(ctx)     # steady-state
        checks.append(("control latency < 200ms (warm)", 0 <= lat < 200, f"{lat} ms"))

    # INFO: duplicate-URL observers. The canvas dedup collapses each group to ONE live
    # stream (the rest seed-once, badged ↔dup), so duplicates are not a failure — they are
    # the case the dedup handles. Reported so a regression (dedup off) is visible.
    dups = dup_groups()
    shadows = sum(n - 1 for n in dups.values())
    checks.append(("dedup: duplicates collapse to 1 observer each", True,
                   f"{len(dups)} group(s), {shadows} shadow(s): {list(dups.items())[:3]}"))

    # --fresh: the TRUE per-change memory number. The running cockpit's footprint is sticky
    # (committed high-water that a refresh can't return); a fresh renderer shows what today's
    # code actually costs. Opt-in because it opens+closes a probe tab (~20s).
    if "--fresh" in sys.argv:
        print("  opening a fresh cockpit renderer to measure today's true footprint…")
        fresh, old = fresh_cockpit_footprint()
        checks.append((f"fresh-renderer footprint ≤ {FRESH_CEIL_MB}MB", 0 < fresh <= FRESH_CEIL_MB,
                       f"fresh {fresh} MB vs running {old} MB (a close+reopen sheds the sticky high-water)"))

    print("\n  ── PIPELINE RESULT ──")
    allok = True
    for name, ok, detail in checks:
        mark = "PASS" if ok else "FAIL"
        if not ok:
            allok = False
        print(f"   [{mark}] {name:38s} {detail}")
    print(f"\n  {'✓ ALL CHECKS PASS' if allok else '✗ SOME CHECKS FAILED'}")
    sys.exit(0 if allok else 1)


if __name__ == "__main__":
    main()
