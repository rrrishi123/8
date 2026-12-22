// lru — bounded by weight AND count, least-recently-used first (ledger #11600).
import { describe, expect, it } from 'vitest';
import { WeightedLRU } from './lru';

describe('WeightedLRU', () => {
  it('a chatty feed of distinct heavy texts stays under BOTH caps (the #11600 shape)', () => {
    const c = new WeightedLRU<number>(512, 1_500_000);
    for (let i = 0; i < 3000; i++) c.set(`k${i}`, i, 5000); // 3000 distinct ~5KB texts, one per tick
    expect(c.size).toBeLessThanOrEqual(300);           // 1_500_000 / 5000 = 300 by weight, well under 512
    expect(c.weight).toBeLessThanOrEqual(1_500_000);
    expect(c.get('k0')).toBeUndefined();               // the oldest went first
    expect(c.get('k2999')).toBe(2999);                 // the newest stays
  });

  it('evicts least-RECENTLY-used, so a hot card survives a flood of cold ones', () => {
    const c = new WeightedLRU<string>(3, 1_000_000);
    c.set('hot', 'H', 1); c.set('a', 'A', 1); c.set('b', 'B', 1);
    expect(c.get('hot')).toBe('H');                    // touch: hot is now most-recent
    c.set('c', 'C', 1);                                // over the entry cap → evict LRU = 'a'
    expect(c.get('a')).toBeUndefined();
    expect(c.get('hot')).toBe('H');
    expect(c.size).toBe(3);
  });

  it('re-setting a key replaces its weight instead of double-counting', () => {
    const c = new WeightedLRU<number>(10, 100);
    c.set('x', 1, 60); c.set('x', 2, 30);
    expect(c.weight).toBe(30);
    expect(c.get('x')).toBe(2);
  });

  it('an entry heavier than the whole weight cap is still held, alone (cheaper than re-preparing the hot card every tick)', () => {
    const c = new WeightedLRU<number>(10, 100);
    c.set('a', 1, 10); c.set('big', 2, 500);
    expect(c.size).toBe(1);
    expect(c.get('big')).toBe(2);
    expect(c.weight).toBe(500);
  });

  it('clear() empties both the entries and the weight', () => {
    const c = new WeightedLRU<number>(10, 100);
    c.set('a', 1, 10); c.clear();
    expect(c.size).toBe(0); expect(c.weight).toBe(0);
  });
});
