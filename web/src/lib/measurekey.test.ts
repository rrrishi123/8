// normaliseForMeasure — volatile digits collapse to one measurement key (ledger #11602).
import { describe, expect, it } from 'vitest';
import { normaliseForMeasure, PREPARES_PER_CLEAR, CACHE_MAX_ENTRIES, CACHE_MAX_CHARS } from './cards';

describe('normaliseForMeasure (pure)', () => {
  it('maps every digit to 0 so texts that differ only in numbers share one key', () => {
    expect(normaliseForMeasure('12:34:56')).toBe(normaliseForMeasure('98:76:54'));
    expect(normaliseForMeasure('work · 1336 open · drag to reorder')).toBe(normaliseForMeasure('work · 1337 open · drag to reorder'));
    expect(normaliseForMeasure('seat 294/1500MB · self 81▾168MB·6.1k')).toBe(normaliseForMeasure('seat 301/1500MB · self 58▾119MB·6.1k'));
  });
  it('keeps everything that is not a digit, so the wrap of real words is unchanged', () => {
    expect(normaliseForMeasure('pmf (e125a3b2) fed-A %13 → pool')).toBe('pmf (e000a0b0) fed-A %00 → pool');
    expect(normaliseForMeasure('no digits here')).toBe('no digits here');
    expect(normaliseForMeasure('')).toBe('');
  });
  it('the caps are the ones stated on the ledger', () => {
    expect(CACHE_MAX_ENTRIES).toBe(512);
    expect(CACHE_MAX_CHARS).toBe(1_500_000);
    expect(PREPARES_PER_CLEAR).toBe(2000);
  });
});
