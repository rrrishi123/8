// workStore — ONE poller for the work surface, however many components mount it.
//
// Before (#11347/#11353): useInstruments() fetched the BARE /work every 5s —
// the whole ledger (7.2MB, ~11k items) — and it was mounted twice (Canvas +
// Instruments), so the cockpit parsed ~14.5MB/5s and materialised ~22k item
// objects per tick while the previous copies waited for GC: the heap shape
// that climbed to 3GB. The wire already serves the lean view (ledger.go GET:
// status=, limit=-N newest, fields= projection), so the cockpit now asks for
// exactly what it SHOWS: the newest N open items and the newest M done, each
// projected to the fields the rows render, and `total` carries the true count.
//
// INVARIANT 0 (everything visible, #11351): nothing is hidden to save RAM —
// the window is what is HELD, not what is REACHABLE. `showOlder*` widens the
// window by a page (and `resetWindow` lets it go); every item stays one click
// away through the ledger, and `openTotal`/`doneTotal` always state what lies
// beyond the window. When the collector grows the `before=<id>` cursor
// (repos-0b #11357) paging can walk back without re-fetching the shown page.
//
// Polling is gated on the document being visible (5s shown, 20s hidden) and
// stops entirely when nobody is subscribed.
import { useEffect, useState } from 'react';

const BASE = import.meta.env.VITE_COLLECTOR_URL || 'http://127.0.0.1:7070';

export interface WorkItem { id: number; text: string; status: string; by: string; ts: string; prio?: number; deps?: number[]; assignee?: string }

export interface WorkView {
  items: WorkItem[];   // the held window: newest `openShown` open + newest `doneShown` done
  openTotal: number;   // how many open items the ledger holds (todo/doing/parked/blocked)
  doneTotal: number;   // how many done
  openShown: number;   // window sizes (grow by a page on demand)
  doneShown: number;
  at: number;          // ms of the last successful pull (0 = never)
  err: boolean;        // last pull failed (collector away) — the window is kept
}

export const FIELDS = 'id,text,status,by,ts,prio,deps,assignee';
export const OPEN_STATUSES = 'todo,doing,parked,blocked';
export const OPEN_PAGE = 200;
export const DONE_PAGE = 40;
const POLL_SHOWN_MS = 5000;
const POLL_HIDDEN_MS = 20000;

let view: WorkView = { items: [], openTotal: 0, doneTotal: 0, openShown: OPEN_PAGE, doneShown: DONE_PAGE, at: 0, err: false };
const subs = new Set<(v: WorkView) => void>();
let timer: number | null = null;
let inflight: Promise<void> | null = null;

// workQuery — the lean GET for one status set: newest N, projected. Exported so a
// test (or a curious operator) can see exactly what the cockpit asks for.
export function workQuery(statuses: string, newest: number): string {
  return `${BASE}/work?status=${encodeURIComponent(statuses)}&limit=-${newest}&fields=${FIELDS}`;
}

interface WorkResp { work?: WorkItem[]; total?: number; n?: number }

async function pullOnce(): Promise<void> {
  if (inflight) return inflight;
  inflight = (async () => {
    try {
      const get = (u: string) => fetch(u).then((r) => r.json() as Promise<WorkResp>);
      const [o, d] = await Promise.all([get(workQuery(OPEN_STATUSES, view.openShown)), get(workQuery('done', view.doneShown))]);
      const open = o.work || [];
      const done = d.work || [];
      view = { ...view, items: [...open, ...done], openTotal: o.total ?? open.length, doneTotal: d.total ?? done.length, at: Date.now(), err: false };
    } catch {
      view = { ...view, err: true }; // collector away — keep the last window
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
  timer = window.setTimeout(async () => { await pullOnce(); if (subs.size) schedule(); }, ms);
}

function onVis() { if (!document.hidden) void pullOnce(); schedule(); }

// refreshWork — pull now (after a mutation). Same lean query, never the bare ledger.
export function refreshWork(): Promise<void> { return pullOnce(); }

// showOlderOpen / showOlderDone — widen the held window by one page. The ledger
// is never fetched whole; the operator chooses how much to hold.
export function showOlderOpen(): Promise<void> { view = { ...view, openShown: view.openShown + OPEN_PAGE }; return pullOnce(); }
export function showOlderDone(): Promise<void> { view = { ...view, doneShown: view.doneShown + DONE_PAGE }; return pullOnce(); }
export function resetWindow(): Promise<void> { view = { ...view, openShown: OPEN_PAGE, doneShown: DONE_PAGE }; return pullOnce(); }

// useWork — subscribe to the shared view. The first subscriber starts the poller,
// the last one stops it; N mounts cost one request pair per tick, not N.
export function useWork(): WorkView {
  const [v, setV] = useState<WorkView>(view);
  useEffect(() => {
    subs.add(setV);
    if (subs.size === 1) {
      void pullOnce();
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

// __resetWorkStoreForTests — tests start from an empty window.
export function __resetWorkStoreForTests(): void {
  view = { items: [], openTotal: 0, doneTotal: 0, openShown: OPEN_PAGE, doneShown: DONE_PAGE, at: 0, err: false };
  subs.clear();
  if (timer != null) window.clearTimeout(timer);
  timer = null;
  inflight = null;
}

// HOT-UPDATE HYGIENE (ledger #11594): the poller and its subscribers live at
// module scope; under the dev server a hot update would leave the OLD instance's
// loop running beside the new one. Stop ours first. No-op in production.
if (import.meta.hot) {
  import.meta.hot.dispose(() => {
    if (timer != null) window.clearTimeout(timer);
    timer = null;
    subs.clear();
    try { document.removeEventListener('visibilitychange', onVis); } catch { /* not in a document */ }
  });
}
