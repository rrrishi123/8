// guard — the cockpit's RAM BUDGETS and the LEVELS it sits at (#11349
// guardrails, #11351 invariant 0, #11334 self-observation; two-signal shape
// after repos-0b #11382).
//
// TWO SIGNALS, TWO LEVELS — because no per-tab footprint exists without a
// tab→pid join CDP does not give:
//
//   SEAT  — GET /rss heaviest_footprint_mb: phys_footprint of the heaviest
//           Chrome renderer in the four-system seat, the figure Chrome's own
//           Task Manager shows. It is the seat's WEATHER, not this tab's weight
//           (with zero cockpit tabs open it still reads hundreds of MB). It keys
//           the CANVAS aperture (frame rate / LOD) against a SEAT budget whose
//           default, 1500MB, is the ceiling the old gate used for the same
//           number — so today's behaviour is the top step and 900/1200 are the
//           graded steps below it. No ledger record: the hub owns that number.
//
//   SELF  — GET /tabcost, this cockpit's own row (matched by url host and its
//           #c= self id): JS heap + DOM nodes from CDP Performance.getMetrics.
//           Blind to decoded bitmaps and GPU textures, but it is THIS tab, and
//           heap+nodes is exactly where the 7MB-ledger poller lived (#11353).
//           Polled every 30s (/tabcost walks every tab over CDP, seconds per
//           call) against a SELF budget (heap 200MB, nodes 80k). It keys the
//           work-feed window and the tile's "self" reading; only SELF level
//           transitions inscribe a ledger `record` (organwatch charter: silent
//           baseline, mark on change only, per-direction min-gap).
//
// Each signal reads UNKNOWN until its probe answered — never green by default.
// The level, pure (guardLevel): 0 ok (<60% of budget) · 1 lean (<80%) · 2 shed
// (<100%) · 3 over (≥100%). Consumers shed HELD BYTES, never SHOWN THINGS.
import { useEffect, useState } from 'react';

const BASE = import.meta.env.VITE_COLLECTOR_URL || 'http://127.0.0.1:7070';

export type GuardLevel = 0 | 1 | 2 | 3;
export const LEVEL_NAME: Record<GuardLevel, string> = { 0: 'ok', 1: 'lean', 2: 'shed', 3: 'over' };
export const DEFAULT_SEAT_BUDGET_MB = 1500; // the old canvas gate's footprint ceiling (Canvas.tsx, memKind 'footprint')
export const DEFAULT_SELF_HEAP_MB = 200;
export const DEFAULT_SELF_NODES = 80_000;
const SEAT_BUDGET_KEY = 'seatBudgetMB';
const SELF_HEAP_KEY = 'selfHeapBudgetMB';
const SEAT_POLL_SHOWN_MS = 4000;
const SEAT_POLL_HIDDEN_MS = 16000;
const SELF_POLL_MS = 30000; // /tabcost is a CDP walk of every tab — keep it sparse
export const MIN_GAP_MS = 60_000; // between two inscribed transitions

export interface Renderer { pid: number; rss_mb?: number; footprint_mb?: number }
export interface GuardView {
  // SEAT (weather)
  seatKnown: boolean;
  seatMB: number;          // heaviest renderer's phys_footprint (0 = unknown)
  seatBudgetMB: number;
  seatLevel: GuardLevel;   // 0 when unknown — read seatKnown first
  renderers: Renderer[];
  totalMB: number;         // all renderers' RSS summed
  seatAt: number;
  seatErr: boolean;
  // SELF (this cockpit tab)
  selfKnown: boolean;
  selfHeapMB: number;      // JS heap of this tab, the INSTANT read (0 = unknown) — saws with GC
  selfHeapFloorMB: number; // the post-collection FLOOR: min of the last FLOOR_SAMPLES reads — the working set, what the level is keyed on
  selfNodes: number;       // DOM nodes of this tab
  selfHeapBudgetMB: number;
  selfLevel: GuardLevel;   // max of heap level and nodes level
  selfAt: number;
  selfErr: boolean;
}

// guardLevel — PURE: value vs budget → level. Unknown value → 0 (callers check
// the *Known flag); a non-positive budget means "no budget" → 0.
export function guardLevel(value: number, budget: number): GuardLevel {
  if (!(value > 0) || !(budget > 0)) return 0;
  const r = value / budget;
  if (r < 0.6) return 0;
  if (r < 0.8) return 1;
  if (r < 1) return 2;
  return 3;
}

// selfLevelOf — PURE: the self level is the worse of heap-vs-budget and nodes-vs-budget.
// The heap passed in must be the FLOOR (floorOf), never the instant read.
export function selfLevelOf(heapMB: number, nodes: number, heapBudgetMB: number, nodesBudget = DEFAULT_SELF_NODES): GuardLevel {
  return Math.max(guardLevel(heapMB, heapBudgetMB), guardLevel(nodes, nodesBudget)) as GuardLevel;
}

// THE FLOOR — the live cockpit's used JS heap read 81→119→168→78→58→98MB in 40s
// (sibling-1 #11555): V8 fills until a collection and drops. An instant read
// crosses 60/80/100% of the budget and falls back within seconds, so a level
// keyed on it flaps (#11551-#11560). The post-collection FLOOR — the minimum of
// the last FLOOR_SAMPLES reads — is the working set; a real rise shows up in
// the floor within one window, a GC peak never does. PURE.
export const FLOOR_SAMPLES = 4; // 2 minutes at the 30s cadence
export function floorOf(samples: number[]): number {
  const live = samples.filter((s) => s > 0);
  return live.length ? Math.min(...live) : 0;
}
export function pushSample(samples: number[], v: number, max = FLOOR_SAMPLES): number[] {
  const out = [...samples, v];
  return out.length > max ? out.slice(out.length - max) : out;
}

// shouldInscribe — PURE: a transition is marked only when the level CHANGED and
// the previous mark is older than the min-gap (first reading = silent baseline).
export function shouldInscribe(prev: GuardLevel | null, next: GuardLevel, lastMarkAt: number, now: number): boolean {
  if (prev === null) return false;
  if (prev === next) return false;
  return now - lastMarkAt >= MIN_GAP_MS;
}

// CONFIRMATION (debounce) — the first live cockpit (ledger #11551-#11553) wrote
// a record a minute: its JS heap sat on the 60% boundary and every probe that
// crossed it was a "transition", and the very first probe (a page still
// painting) set an 'over' baseline that the next probe "left". A level now
// counts only when the SAME level is observed CONFIRM_PROBES times in a row;
// the first confirmed level is the silent baseline. Flapping across a boundary
// between two probes is not a transition — it is noise, and the tile still
// shows the raw reading.
export const CONFIRM_PROBES = 2;
export interface ConfirmState { confirmed: GuardLevel | null; candidate: GuardLevel | null; seen: number }
export const confirmInit: ConfirmState = { confirmed: null, candidate: null, seen: 0 };

// confirmStep — PURE: feed one observed level; returns the next state and the
// confirmed transition {from, to} when (and only when) one just happened.
// from === null means the baseline was just set (silent).
export function confirmStep(s: ConfirmState, observed: GuardLevel): { state: ConfirmState; transition: { from: GuardLevel | null; to: GuardLevel } | null } {
  if (observed === s.confirmed) return { state: { ...s, candidate: null, seen: 0 }, transition: null };
  const seen = s.candidate === observed ? s.seen + 1 : 1;
  if (seen < CONFIRM_PROBES) return { state: { ...s, candidate: observed, seen }, transition: null };
  return { state: { confirmed: observed, candidate: null, seen: 0 }, transition: { from: s.confirmed, to: observed } };
}

// isSelfTab — PURE: is this /tabcost row THIS cockpit? The row's url must carry our
// host; when we carry a #c= self id it must carry the same one (two cockpit tabs on
// one host are siblings, not us).
export function isSelfTab(rowUrl: string, selfHost: string, selfId: string): boolean {
  if (!rowUrl || !selfHost || !rowUrl.includes(selfHost)) return false;
  if (!selfId) return true;
  return rowUrl.includes(`c=${selfId}`);
}

function readNum(key: string, dflt: number): number {
  try {
    const v = Number(localStorage.getItem(key));
    return v > 0 ? v : dflt;
  } catch { return dflt; }
}
export function readSeatBudgetMB(): number { return readNum(SEAT_BUDGET_KEY, DEFAULT_SEAT_BUDGET_MB); }
export function readSelfHeapBudgetMB(): number { return readNum(SELF_HEAP_KEY, DEFAULT_SELF_HEAP_MB); }

export function setSeatBudgetMB(mb: number): void {
  try { localStorage.setItem(SEAT_BUDGET_KEY, String(mb > 0 ? Math.round(mb) : DEFAULT_SEAT_BUDGET_MB)); } catch { /* per-viewer convenience only */ }
  const b = readSeatBudgetMB();
  view = { ...view, seatBudgetMB: b, seatLevel: guardLevel(view.seatMB, b) };
  emit();
}
export function setSelfHeapBudgetMB(mb: number): void {
  try { localStorage.setItem(SELF_HEAP_KEY, String(mb > 0 ? Math.round(mb) : DEFAULT_SELF_HEAP_MB)); } catch { /* per-viewer convenience only */ }
  const b = readSelfHeapBudgetMB();
  view = { ...view, selfHeapBudgetMB: b, selfLevel: selfLevelOf(view.selfHeapMB, view.selfNodes, b) };
  emit();
}

function fresh(): GuardView {
  return {
    seatKnown: false, seatMB: 0, seatBudgetMB: DEFAULT_SEAT_BUDGET_MB, seatLevel: 0, renderers: [], totalMB: 0, seatAt: 0, seatErr: false,
    selfKnown: false, selfHeapMB: 0, selfHeapFloorMB: 0, selfNodes: 0, selfHeapBudgetMB: DEFAULT_SELF_HEAP_MB, selfLevel: 0, selfAt: 0, selfErr: false,
  };
}
let heapSamples: number[] = [];

let view: GuardView = fresh();
const subs = new Set<(v: GuardView) => void>();
let seatTimer: number | null = null;
let selfTimer: number | null = null;
let seatInflight: Promise<void> | null = null;
let selfInflight: Promise<void> | null = null;
let selfConfirm: ConfirmState = confirmInit;
let lastMarkAt = 0;

interface RssResp { heaviest_footprint_mb?: number; heaviest_mb?: number; renderers?: Renderer[]; total_mb?: number }
interface TabcostResp { tabs?: { url?: string; heap_bytes?: number; dom_nodes?: number }[] }

async function inscribe(prev: GuardLevel, next: GuardLevel, heapMB: number, nodes: number, budget: number): Promise<void> {
  const text = `guard: cockpit SELF ${LEVEL_NAME[prev]}→${LEVEL_NAME[next]} · js heap floor ${heapMB}MB / ${budget}MB (min of last ${FLOOR_SAMPLES} reads, held ${CONFIRM_PROBES} probes) · dom nodes ${nodes} / ${DEFAULT_SELF_NODES} · this tab's /tabcost row`;
  try {
    await fetch(`${BASE}/work`, { method: 'POST', headers: { 'content-type': 'application/json' }, body: JSON.stringify({ kind: 'record', by: 'cockpit', text }) });
  } catch { /* the mark is best-effort; the tile still shows the level */ }
}

async function probeSeat(): Promise<void> {
  if (seatInflight) return seatInflight;
  seatInflight = (async () => {
    try {
      const r = await fetch(`${BASE}/rss`);
      if (!r.ok) throw new Error(String(r.status));
      const j = (await r.json()) as RssResp;
      const fp = j.heaviest_footprint_mb || 0;
      const budget = readSeatBudgetMB();
      view = { ...view, seatKnown: fp > 0, seatMB: fp, seatBudgetMB: budget, seatLevel: guardLevel(fp, budget), renderers: j.renderers || [], totalMB: j.total_mb || 0, seatAt: Date.now(), seatErr: false };
    } catch {
      view = { ...view, seatErr: true };
    } finally {
      seatInflight = null;
      emit();
    }
  })();
  return seatInflight;
}

function selfIdentity(): { host: string; id: string } {
  try {
    const hp = new URLSearchParams(location.hash.replace(/^#/, ''));
    return { host: location.host, id: hp.get('c') || '' };
  } catch { return { host: '', id: '' }; }
}

// selfTabcostURL — PURE: ask /tabcost for ONE target, ours. The hub's walk is
// deadline-capped (tabcost.go: 8s per pass, ~2.5s per tab on this host), so a
// bare /tabcost measured ~3 of 41 tabs and never reached the cockpit's own row
// — SELF read UNKNOWN forever and each poll cost the seat an 8s CDP walk
// (sibling-1 #11504). Since #114 the hub takes ?url=<substring>: we send our
// #c= self id when we have one (a sibling cockpit on the same host has another
// id), else our host. A hub older than #114 ignores the parameter and returns
// its full walk, which isSelfTab still filters — so this is safe both ways.
export function selfTabcostURL(base: string, host: string, id: string): string {
  const sel = id ? `c=${id}` : host;
  return sel ? `${base}/tabcost?url=${encodeURIComponent(sel)}` : `${base}/tabcost`;
}

async function probeSelf(): Promise<void> {
  if (selfInflight) return selfInflight;
  selfInflight = (async () => {
    try {
      const me = selfIdentity();
      const r = await fetch(selfTabcostURL(BASE, me.host, me.id));
      if (!r.ok) throw new Error(String(r.status));
      const j = (await r.json()) as TabcostResp;
      const row = (j.tabs || []).find((t) => isSelfTab(t.url || '', me.host, me.id));
      const heapMB = row?.heap_bytes ? Math.round(row.heap_bytes / 1048576) : 0;
      const nodes = row?.dom_nodes || 0;
      const budget = readSelfHeapBudgetMB();
      if (heapMB > 0) heapSamples = pushSample(heapSamples, heapMB);
      const floor = floorOf(heapSamples);
      const level = selfLevelOf(floor, nodes, budget); // keyed on the FLOOR, never the instant
      const now = Date.now();
      view = { ...view, selfKnown: heapMB > 0, selfHeapMB: heapMB, selfHeapFloorMB: floor, selfNodes: nodes, selfHeapBudgetMB: budget, selfLevel: level, selfAt: now, selfErr: false };
      if (heapMB > 0) {
        // a level must hold for CONFIRM_PROBES probes before it is a transition;
        // the first confirmed level is the silent baseline (from === null)
        const c = confirmStep(selfConfirm, level);
        selfConfirm = c.state;
        if (c.transition && shouldInscribe(c.transition.from, c.transition.to, lastMarkAt, now)) {
          lastMarkAt = now;
          void inscribe(c.transition.from as GuardLevel, c.transition.to, floor, nodes, budget);
        }
      }
    } catch {
      view = { ...view, selfErr: true };
    } finally {
      selfInflight = null;
      emit();
    }
  })();
  return selfInflight;
}

function emit() { subs.forEach((s) => s(view)); }

function scheduleSeat() {
  if (seatTimer != null) window.clearTimeout(seatTimer);
  const ms = typeof document !== 'undefined' && document.hidden ? SEAT_POLL_HIDDEN_MS : SEAT_POLL_SHOWN_MS;
  seatTimer = window.setTimeout(async () => { await probeSeat(); if (subs.size) scheduleSeat(); }, ms);
}
function scheduleSelf() {
  if (selfTimer != null) window.clearTimeout(selfTimer);
  selfTimer = window.setTimeout(async () => { if (!(typeof document !== 'undefined' && document.hidden)) await probeSelf(); if (subs.size) scheduleSelf(); }, SELF_POLL_MS);
}

function onVis() { if (!document.hidden) { void probeSeat(); void probeSelf(); } scheduleSeat(); }

// useGuard — subscribe to the shared guard view; one probe loop for all consumers.
export function useGuard(): GuardView {
  const [v, setV] = useState<GuardView>(view);
  useEffect(() => {
    subs.add(setV);
    if (subs.size === 1) {
      void probeSeat();
      void probeSelf();
      scheduleSeat();
      scheduleSelf();
      document.addEventListener('visibilitychange', onVis);
    }
    setV(view);
    return () => {
      subs.delete(setV);
      if (subs.size === 0) {
        if (seatTimer != null) window.clearTimeout(seatTimer);
        if (selfTimer != null) window.clearTimeout(selfTimer);
        seatTimer = selfTimer = null;
        document.removeEventListener('visibilitychange', onVis);
      }
    };
  }, []);
  return v;
}

export function __resetGuardForTests(): void {
  view = fresh();
  subs.clear();
  if (seatTimer != null) window.clearTimeout(seatTimer);
  if (selfTimer != null) window.clearTimeout(selfTimer);
  seatTimer = selfTimer = null;
  seatInflight = selfInflight = null;
  selfConfirm = confirmInit;
  heapSamples = [];
  lastMarkAt = 0;
}

// __probeForTests — one seat probe and one self probe, no scheduling.
export async function __probeForTests(): Promise<void> { await probeSeat(); await probeSelf(); }
export function __viewForTests(): GuardView { return view; }

// HOT-UPDATE HYGIENE (ledger #11594): this module owns two timer loops and a
// subscriber set at MODULE scope. Under the dev server (vite + HMR) a hot update
// re-evaluates the module into a NEW instance while the OLD instance's loops keep
// firing — N copies after N edits, each holding its own view. Stop ours before
// the new instance starts. No-op in a production bundle (import.meta.hot is
// undefined there and the whole block is dropped).
if (import.meta.hot) {
  import.meta.hot.dispose(() => {
    if (seatTimer != null) window.clearTimeout(seatTimer);
    if (selfTimer != null) window.clearTimeout(selfTimer);
    seatTimer = selfTimer = null;
    subs.clear();
    try { document.removeEventListener('visibilitychange', onVis); } catch { /* not in a document */ }
  });
}
