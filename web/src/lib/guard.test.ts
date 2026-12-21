// guard — levels are pure, UNKNOWN is never green, the two signals stay apart,
// and only SELF transitions are inscribed.
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { guardLevel, selfLevelOf, shouldInscribe, isSelfTab, selfTabcostURL, MIN_GAP_MS, DEFAULT_SEAT_BUDGET_MB, DEFAULT_SELF_NODES, __resetGuardForTests, __probeForTests, __viewForTests } from './guard';

describe('selfTabcostURL (pure) — ONE target, never the 8s walk', () => {
  it('asks for our own #c= id when we have one, else our host; both go through ?url=', () => {
    expect(selfTabcostURL('http://h:7070', 'localhost:8090', 'me1')).toBe('http://h:7070/tabcost?url=c%3Dme1');
    expect(selfTabcostURL('http://h:7070', 'localhost:8090', '')).toBe('http://h:7070/tabcost?url=localhost%3A8090');
  });
  it('with no identity at all it falls back to the bare door (a hub older than #114 ignores ?url= anyway)', () => {
    expect(selfTabcostURL('http://h:7070', '', '')).toBe('http://h:7070/tabcost');
  });
});

describe('guardLevel (pure)', () => {
  it('maps value/budget to 0..3 at 60/80/100%', () => {
    expect(guardLevel(100, 400)).toBe(0);
    expect(guardLevel(239, 400)).toBe(0);
    expect(guardLevel(240, 400)).toBe(1);
    expect(guardLevel(319, 400)).toBe(1);
    expect(guardLevel(320, 400)).toBe(2);
    expect(guardLevel(399, 400)).toBe(2);
    expect(guardLevel(400, 400)).toBe(3);
    expect(guardLevel(3000, 400)).toBe(3);
  });
  it('unknown value or no budget is level 0 — callers read the Known flags, never a green default', () => {
    expect(guardLevel(0, 400)).toBe(0);
    expect(guardLevel(NaN, 400)).toBe(0);
    expect(guardLevel(500, 0)).toBe(0);
  });
  it('the seat budget default is the old canvas ceiling, so today\'s gate is the top step', () => {
    expect(DEFAULT_SEAT_BUDGET_MB).toBe(1500);
    expect(guardLevel(1499, DEFAULT_SEAT_BUDGET_MB)).toBe(2);
    expect(guardLevel(1500, DEFAULT_SEAT_BUDGET_MB)).toBe(3);
    expect(guardLevel(442, DEFAULT_SEAT_BUDGET_MB)).toBe(0); // repos-0b #11382: a 442MB sibling tab is weather, not 'over'
  });
  it('self level is the worse of heap and nodes', () => {
    expect(selfLevelOf(50, 1000, 200)).toBe(0);
    expect(selfLevelOf(170, 1000, 200)).toBe(2);
    expect(selfLevelOf(50, DEFAULT_SELF_NODES, 200)).toBe(3);
  });
});

describe('isSelfTab (pure)', () => {
  it('matches our host, and our #c= id when we have one', () => {
    expect(isSelfTab('http://localhost:8090/#c=abc', 'localhost:8090', 'abc')).toBe(true);
    expect(isSelfTab('http://localhost:8090/#c=xyz', 'localhost:8090', 'abc')).toBe(false); // a sibling cockpit
    expect(isSelfTab('http://localhost:8090/', 'localhost:8090', '')).toBe(true);
    expect(isSelfTab('http://localhost:8088/#c=abc', 'localhost:8090', 'abc')).toBe(false); // the old tree's tab
    expect(isSelfTab('', 'localhost:8090', 'abc')).toBe(false);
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

describe('probes', () => {
  beforeEach(() => { __resetGuardForTests(); });
  afterEach(() => { vi.unstubAllGlobals(); });

  function stub(seatFp: () => number, selfHeapMB: () => number, posts: string[]) {
    vi.stubGlobal('localStorage', { getItem: () => null, setItem: () => undefined });
    vi.stubGlobal('location', { host: 'localhost:8090', hash: '#c=me1' });
    vi.stubGlobal('fetch', vi.fn(async (u: string, init?: RequestInit) => {
      if (init?.method === 'POST') { posts.push(String(init.body)); return { ok: true, json: async () => ({ ok: true }) } as unknown as Response; }
      if (u.endsWith('/rss')) return { ok: true, json: async () => ({ heaviest_footprint_mb: seatFp(), renderers: [{ pid: 1, footprint_mb: seatFp() }], total_mb: seatFp() }) } as unknown as Response;
      if (u.includes('/tabcost')) { tabcostUrls.push(u); return { ok: true, json: async () => ({ tabs: [
        { url: 'http://localhost:8090/#c=other', heap_bytes: 900 * 1048576, dom_nodes: 5 }, // a sibling cockpit, heavy — must be ignored
        { url: 'http://localhost:8090/#c=me1', heap_bytes: selfHeapMB() * 1048576, dom_nodes: 1200 },
      ] }) } as unknown as Response; }
      throw new Error('unexpected ' + u);
    }));
  }
  const tabcostUrls: string[] = [];
  beforeEach(() => { tabcostUrls.length = 0; });

  it('the SELF probe asks /tabcost for ONE target — its own #c= id — never the bare walk', async () => {
    stub(() => 100, () => 40, []);
    await __probeForTests();
    expect(tabcostUrls.length).toBe(1);
    expect(tabcostUrls[0]).toContain('/tabcost?url=c%3Dme1');
  });

  it('SEAT weather and SELF weight are separate; a heavy sibling tab does not make us "over"', async () => {
    const posts: string[] = [];
    stub(() => 442, () => 40, posts);
    await __probeForTests();
    const v = __viewForTests();
    expect(v.seatKnown).toBe(true); expect(v.seatMB).toBe(442); expect(v.seatLevel).toBe(0);
    expect(v.selfKnown).toBe(true); expect(v.selfHeapMB).toBe(40); expect(v.selfNodes).toBe(1200); expect(v.selfLevel).toBe(0);
    expect(posts.length).toBe(0); // baseline is silent
  });

  it('only SELF transitions inscribe a `record`, once per change; seat changes never do', async () => {
    const posts: string[] = [];
    let fp = 442; let heap = 40;
    stub(() => fp, () => heap, posts);
    await __probeForTests();           // baseline
    fp = 1600; await __probeForTests(); // seat goes 'over' — weather, no record
    expect(__viewForTests().seatLevel).toBe(3);
    expect(posts.length).toBe(0);
    heap = 190; await __probeForTests(); // self 190/200 → level 2 — one record
    expect(posts.length).toBe(1);
    const body = JSON.parse(posts[0]);
    expect(body.kind).toBe('record');
    expect(body.text).toContain('SELF ok→shed');
    expect(body.text).toContain('190MB');
    heap = 195; await __probeForTests(); // still level 2 — silence
    expect(posts.length).toBe(1);
  });

  it('a failed probe reports err and stays UNKNOWN (not green)', async () => {
    vi.stubGlobal('localStorage', { getItem: () => null, setItem: () => undefined });
    vi.stubGlobal('location', { host: 'localhost:8090', hash: '' });
    vi.stubGlobal('fetch', vi.fn(async () => { throw new Error('away'); }));
    await __probeForTests();
    const v = __viewForTests();
    expect(v.seatKnown).toBe(false); expect(v.seatErr).toBe(true);
    expect(v.selfKnown).toBe(false); expect(v.selfErr).toBe(true);
  });
});
