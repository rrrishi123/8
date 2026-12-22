// lru — a cache bounded by WEIGHT, not only by count (ledger #11600, #11601).
//
// The canvas keeps pretext's prepared texts (segmentation + per-glyph advances,
// size proportional to the text) in a cache so unchanged cards are not
// re-measured every layout tick. It was bounded at 3000 ENTRIES, FIFO. A card's
// text is tens of KB (the work card reports every row), and the live counts,
// ages and states inside those texts change every tick, so every tick minted a
// new key: 3000 prepared texts of tens of KB each is hundreds of MB before the
// bound bites — the retention sibling-1's allocation sampling named
// (pushMeasuredTextSegment / measureAnalysis, 53% of the live sample).
//
// This cache evicts least-recently-used entries until BOTH an entry cap and a
// weight cap hold. Weight is supplied by the caller (for prepared texts: the
// text length in chars, a proxy proportional to the prepared data). Pure, no
// DOM, so it is tested without a canvas.
export class WeightedLRU<V> {
  private map = new Map<string, { v: V; w: number }>();
  private total = 0;
  constructor(readonly maxEntries: number, readonly maxWeight: number) {}

  get size(): number { return this.map.size; }
  get weight(): number { return this.total; }

  // get — returns the value and marks the key most-recently-used.
  get(k: string): V | undefined {
    const e = this.map.get(k);
    if (!e) return undefined;
    this.map.delete(k);
    this.map.set(k, e);
    return e.v;
  }

  // set — stores with its weight and evicts the least-recently-used entries
  // until both caps hold. An entry heavier than maxWeight alone is stored and
  // immediately the only entry (it is still cheaper than re-preparing it every
  // tick while it is the hot card).
  set(k: string, v: V, w: number): void {
    const old = this.map.get(k);
    if (old) { this.total -= old.w; this.map.delete(k); }
    this.map.set(k, { v, w });
    this.total += w;
    while (this.map.size > 1 && (this.map.size > this.maxEntries || this.total > this.maxWeight)) {
      const first = this.map.keys().next().value as string;
      const e = this.map.get(first)!;
      this.map.delete(first);
      this.total -= e.w;
    }
  }

  clear(): void { this.map.clear(); this.total = 0; }
}
