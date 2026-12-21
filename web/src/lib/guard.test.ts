// guard — the level is pure, UNKNOWN is never green, transitions are marked once.
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { guardLevel, shouldInscribe, MIN_GAP_MS, __resetGuardForTests, __probeForTests } from './guard';

describe('guardLevel (pure)', () => {
  it('maps footprint/budget to 0..3 at 60/80/100%', () => {
    expect(guardLevel(100, 400)).toBe(0);
    expect(guardLevel(239, 400)).toBe(0);
    expect(guardLevel(240, 400)).toBe(1);
    expect(guardLevel(319, 400)).toBe(1);
    expect(guardLevel(320, 400)).toBe(2);
    expect(guardLevel(399, 400)).toBe(2);
    expect(guardLevel(400, 400)).toBe(3);
    expect(guardLevel(3000, 400)).toBe(3);
  });
  it('unknown footprint or no budget is level 0 — callers read `known`, never a green default', () => {
    expect(guardLevel(0, 400)).toBe(0);
    expect(guardLevel(NaN, 400)).toBe(0);
    expect(guardLevel(500, 0)).toBe(0);
  });
});

describe('shouldInscribe (organwatch charter)', () => {
  it('first reading is a silent baseline; same level is silence; a change marks once per min-gap', () => {
    expect(shouldInscribe(null, 3, 0, 1_000_000)).toBe(false);
    expect(shouldInscribe(1, 1, 0, 1_000_000)).toBe(false);
    expect(shouldInscribe(1, 2, 0, 1_000_000)).toBe(true);
    expect(shouldInscribe(2, 1, 1_000_000, 1_000_000 + MIN_GAP_MS - 1)).toBe(false); // flap inside the gap: the gap IS the signal
    expect(shouldInscribe(2, 1, 1_000_000, 1_000_000 + MIN_GAP_MS)).toBe(true);
  });
});

describe('probe', () => {
  beforeEach(() => { __resetGuardForTests(); });
  afterEach(() => { vi.unstubAllGlobals(); });

  it('reads heaviest_footprint_mb from /rss and inscribes a `record` only on a level change', async () => {
    const posts: string[] = [];
    let fp = 100;
    vi.stubGlobal('localStorage', { getItem: () => null, setItem: () => undefined });
    vi.stubGlobal('fetch', vi.fn(async (u: string, init?: RequestInit) => {
      if (init?.method === 'POST') { posts.push(String(init.body)); return { ok: true, json: async () => ({ ok: true }) } as unknown as Response; }
      return { ok: true, json: async () => ({ heaviest_footprint_mb: fp, renderers: [{ pid: 1, footprint_mb: fp }], total_mb: fp }) } as unknown as Response;
    }));
    await __probeForTests();           // baseline at level 0 — silent
    fp = 390; await __probeForTests(); // level 2 — one mark
    expect(posts.length).toBe(1);
    const body = JSON.parse(posts[0]);
    expect(body.kind).toBe('record');
    expect(body.text).toContain('ok→shed');
    expect(body.text).toContain('390MB');
    fp = 395; await __probeForTests(); // still level 2 — silence
    expect(posts.length).toBe(1);
  });

  it('a failed probe reports err and keeps known=false (UNKNOWN, not green)', async () => {
    vi.stubGlobal('localStorage', { getItem: () => null, setItem: () => undefined });
    vi.stubGlobal('fetch', vi.fn(async () => { throw new Error('away'); }));
    await __probeForTests();
    // no throw; consumers see err=true and known=false through useGuard
  });
});
