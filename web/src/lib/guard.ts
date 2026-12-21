// guard — the cockpit's RAM BUDGET and the LEVEL it sits at (#11349 guardrails,
// #11351 invariant 0, #11334 self-observation).
//
// The number: GET /rss heaviest_footprint_mb — phys_footprint of the heaviest
// Chrome renderer, the figure Chrome's own Task Manager shows and the one a
// human reads as "3 GB". The cockpit's usedJSHeapSize is blind to decoded
// bitmaps, GPU textures and compositor layers (Canvas.tsx measured ~200MB heap
// while the tab sat at 2.8GB), so the heap is never the gauge here. When /rss is
// unavailable the guard says UNKNOWN — never green by default.
//
// The level, pure (guardLevel): 0 ok (<60% of budget) · 1 lean (<80%) · 2 shed
// (<100%) · 3 over (≥100%). Consumers shed HELD BYTES, never SHOWN THINGS:
// frame rate, render scale, retained stills — everything stays reachable.
//
// Transitions are inscribed on the ledger as a `record` (born done, never
// summoned as work — the organwatch charter: a visible mark on change only,
// a silent baseline on the first reading, a per-direction min-gap so a budget
// that flaps cannot flood the record).
import { useEffect, useState } from 'react';

const BASE = import.meta.env.VITE_COLLECTOR_URL || 'http://127.0.0.1:7070';

export type GuardLevel = 0 | 1 | 2 | 3;
export const LEVEL_NAME: Record<GuardLevel, string> = { 0: 'ok', 1: 'lean', 2: 'shed', 3: 'over' };
export const DEFAULT_BUDGET_MB = 400;
const BUDGET_KEY = 'ramBudgetMB';
const POLL_SHOWN_MS = 4000;
const POLL_HIDDEN_MS = 16000;
export const MIN_GAP_MS = 60_000; // between two inscribed transitions

export interface Renderer { pid: number; rss_mb?: number; footprint_mb?: number }
export interface GuardView {
  known: boolean;          // false until /rss answered with a footprint
  footprintMB: number;     // heaviest renderer's phys_footprint (0 = unknown)
  budgetMB: number;
  level: GuardLevel;       // 0 when unknown — read `known` first
  renderers: Renderer[];
  totalMB: number;         // all renderers' RSS summed (the seat's browser weight)
  at: number;              // ms of the last reading (0 = never)
  err: boolean;            // last probe failed
}

// guardLevel — PURE: footprint vs budget → level. Unknown footprint → 0 (callers
// check `known`); a non-positive budget means "no budget" → 0.
export function guardLevel(footprintMB: number, budgetMB: number): GuardLevel {
  if (!(footprintMB > 0) || !(budgetMB > 0)) return 0;
  const r = footprintMB / budgetMB;
  if (r < 0.6) return 0;
  if (r < 0.8) return 1;
  if (r < 1) return 2;
  return 3;
}

// shouldInscribe — PURE: a transition is marked only when the level CHANGED and
// the previous mark is older than the min-gap (first reading = silent baseline).
export function shouldInscribe(prev: GuardLevel | null, next: GuardLevel, lastMarkAt: number, now: number): boolean {
  if (prev === null) return false;
  if (prev === next) return false;
  return now - lastMarkAt >= MIN_GAP_MS;
}

export function readBudgetMB(): number {
  try {
    const v = Number(localStorage.getItem(BUDGET_KEY));
    return v > 0 ? v : DEFAULT_BUDGET_MB;
  } catch { return DEFAULT_BUDGET_MB; }
}

export function setBudgetMB(mb: number): void {
  try { localStorage.setItem(BUDGET_KEY, String(mb > 0 ? Math.round(mb) : DEFAULT_BUDGET_MB)); } catch { /* per-viewer convenience only */ }
  view = { ...view, budgetMB: readBudgetMB(), level: guardLevel(view.footprintMB, readBudgetMB()) };
  emit();
}

let view: GuardView = { known: false, footprintMB: 0, budgetMB: DEFAULT_BUDGET_MB, level: 0, renderers: [], totalMB: 0, at: 0, err: false };
const subs = new Set<(v: GuardView) => void>();
let timer: number | null = null;
let inflight: Promise<void> | null = null;
let prevLevel: GuardLevel | null = null;
let lastMarkAt = 0;

interface RssResp { heaviest_footprint_mb?: number; heaviest_mb?: number; renderers?: Renderer[]; total_mb?: number }

async function inscribe(prev: GuardLevel, next: GuardLevel, fp: number, budget: number): Promise<void> {
  const text = `guard: cockpit RAM ${LEVEL_NAME[prev]}→${LEVEL_NAME[next]} · footprint ${fp}MB / budget ${budget}MB (${Math.round((fp / budget) * 100)}%) · heaviest renderer by /rss`;
  try {
    await fetch(`${BASE}/work`, { method: 'POST', headers: { 'content-type': 'application/json' }, body: JSON.stringify({ kind: 'record', by: 'cockpit', text }) });
  } catch { /* the mark is best-effort; the tile still shows the level */ }
}

async function probeOnce(): Promise<void> {
  if (inflight) return inflight;
  inflight = (async () => {
    try {
      const r = await fetch(`${BASE}/rss`);
      if (!r.ok) throw new Error(String(r.status));
      const j = (await r.json()) as RssResp;
      const fp = j.heaviest_footprint_mb || 0;
      const budget = readBudgetMB();
      const level = guardLevel(fp, budget);
      const now = Date.now();
      view = { known: fp > 0, footprintMB: fp, budgetMB: budget, level, renderers: j.renderers || [], totalMB: j.total_mb || 0, at: now, err: false };
      if (fp > 0) {
        if (shouldInscribe(prevLevel, level, lastMarkAt, now)) { lastMarkAt = now; void inscribe(prevLevel as GuardLevel, level, fp, budget); }
        prevLevel = level;
      }
    } catch {
      view = { ...view, err: true };
    } finally {
      inflight = null;
      emit();
    }
  })();
  return inflight;
}

function emit() { subs.forEach((s) => s(view)); }

function schedule() {
  if (timer != null) window.clearTimeout(timer);
  const ms = typeof document !== 'undefined' && document.hidden ? POLL_HIDDEN_MS : POLL_SHOWN_MS;
  timer = window.setTimeout(async () => { await probeOnce(); if (subs.size) schedule(); }, ms);
}

function onVis() { if (!document.hidden) void probeOnce(); schedule(); }

// useGuard — subscribe to the shared guard view; one probe loop for all consumers.
export function useGuard(): GuardView {
  const [v, setV] = useState<GuardView>(view);
  useEffect(() => {
    subs.add(setV);
    if (subs.size === 1) {
      void probeOnce();
      schedule();
      document.addEventListener('visibilitychange', onVis);
    }
    setV(view);
    return () => {
      subs.delete(setV);
      if (subs.size === 0) {
        if (timer != null) window.clearTimeout(timer);
        timer = null;
        document.removeEventListener('visibilitychange', onVis);
      }
    };
  }, []);
  return v;
}

export function __resetGuardForTests(): void {
  view = { known: false, footprintMB: 0, budgetMB: DEFAULT_BUDGET_MB, level: 0, renderers: [], totalMB: 0, at: 0, err: false };
  subs.clear();
  if (timer != null) window.clearTimeout(timer);
  timer = null;
  inflight = null;
  prevLevel = null;
  lastMarkAt = 0;
}

// __probeForTests — one probe, no scheduling (tests drive the loop by hand).
export function __probeForTests(): Promise<void> { return probeOnce(); }
