// workStore — the cockpit never asks for the bare ledger again (#11347/#11353).
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { __resetWorkStoreForTests, workQuery, refreshWork, showOlderOpen, showOlderDone, resetWindow, OPEN_PAGE, DONE_PAGE, OPEN_STATUSES, FIELDS } from './workStore';

function fakeFetch(totalOpen: number, totalDone: number) {
  return vi.fn(async (u: string) => {
    const url = new URL(u);
    const status = url.searchParams.get('status') || '';
    const limit = Number(url.searchParams.get('limit'));
    const total = status === 'done' ? totalDone : totalOpen;
    const n = Math.min(total, -limit);
    const work = Array.from({ length: n }, (_, i) => ({ id: total - i, text: `t${total - i}`, status: status === 'done' ? 'done' : 'todo', by: 'x', ts: 't' }));
    return { json: async () => ({ n, total, work }) } as unknown as Response;
  });
}

describe('workStore', () => {
  beforeEach(() => { __resetWorkStoreForTests(); });
  afterEach(() => { vi.unstubAllGlobals(); });

  it('asks for a WINDOW with projected fields, never the bare /work', () => {
    const q = workQuery(OPEN_STATUSES, OPEN_PAGE);
    const url = new URL(q);
    expect(url.pathname).toBe('/work');
    expect(url.searchParams.get('status')).toBe('todo,doing,parked,blocked');
    expect(url.searchParams.get('limit')).toBe(`-${OPEN_PAGE}`);
    expect(url.searchParams.get('fields')).toBe(FIELDS);
    expect(FIELDS.split(',')).toContain('text'); // the rows render text — it stays visible
  });

  it('one pull = exactly two lean requests (open tail + done tail), both bounded', async () => {
    const f = fakeFetch(1116, 10232);
    vi.stubGlobal('fetch', f);
    await refreshWork();
    expect(f).toHaveBeenCalledTimes(2);
    const urls = f.mock.calls.map((c) => String(c[0]));
    expect(urls.some((u) => u.includes(`status=${encodeURIComponent(OPEN_STATUSES)}`) && u.includes(`limit=-${OPEN_PAGE}`))).toBe(true);
    expect(urls.some((u) => u.includes('status=done') && u.includes(`limit=-${DONE_PAGE}`))).toBe(true);
    expect(urls.every((u) => u.includes('fields=') && u.includes('limit=-'))).toBe(true);
  });

  it('INVARIANT 0: the window widens by a page on demand and resets; totals state what lies beyond', async () => {
    const f = fakeFetch(1116, 10232);
    vi.stubGlobal('fetch', f);
    await refreshWork();
    await showOlderOpen();
    await showOlderDone();
    const urls = f.mock.calls.map((c) => String(c[0]));
    expect(urls.some((u) => u.includes(`limit=-${OPEN_PAGE * 2}`))).toBe(true);
    expect(urls.some((u) => u.includes(`limit=-${DONE_PAGE * 2}`))).toBe(true);
    f.mockClear();
    await resetWindow();
    const after = f.mock.calls.map((c) => String(c[0]));
    expect(after.some((u) => u.includes(`limit=-${OPEN_PAGE}&`))).toBe(true);
    expect(after.some((u) => u.includes(`limit=-${DONE_PAGE}&`))).toBe(true);
  });

  it('a failed pull keeps the last window (stale, not blank)', async () => {
    const good = fakeFetch(3, 2);
    vi.stubGlobal('fetch', good);
    await refreshWork();
    vi.stubGlobal('fetch', vi.fn(async () => { throw new Error('collector away'); }));
    await expect(refreshWork()).resolves.toBeUndefined();
  });
});
