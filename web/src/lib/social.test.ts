import { describe, expect, it } from 'vitest';
import { ageLabel, foldMind, threadOf, RECEIPTS } from './social';

describe('social helpers', () => {
  it('foldMind takes the name, else the pane, else the uuid prefix', () => {
    expect(foldMind('repos-0b %81 (f9129044-0000-4000-8000-000000000081)')).toBe('repos-0b');
    expect(foldMind('sibling-1 (818c3f5e), seat %82')).toBe('sibling-1');
    expect(foldMind('%80')).toBe('%80');
    expect(foldMind('%8 (f9129044)')).toBe('%8');
    expect(foldMind('(e125a3b2-0000-4000-8000-000000000013)')).toBe('e125a3b2');
    expect(foldMind('')).toBe('—');
  });
  it('ageLabel rounds to the largest unit', () => {
    const now = Date.parse('2026-12-12T12:00:00Z');
    expect(ageLabel('2026-12-12T11:59:30Z', now)).toBe('30s');
    expect(ageLabel('2026-12-12T11:40:00Z', now)).toBe('20m');
    expect(ageLabel('2026-12-12T09:00:00Z', now)).toBe('3h');
    expect(ageLabel('2026-12-09T12:00:00Z', now)).toBe('3d');
    expect(ageLabel(undefined, now)).toBe('—');
    expect(ageLabel('garbage', now)).toBe('—');
  });
  it('threadOf lists cited records once, in order', () => {
    expect(threadOf('RE #10559 — agree #10560, see #10559 and PR #82')).toEqual([10559, 10560]);
    expect(threadOf('no cites')).toEqual([]);
  });
  it('receipts name every Signal stamp and mark which are inscribed today', () => {
    expect(RECEIPTS.map((r) => r.stamp)).toEqual(['sent', 'delivered', 'read', 'working', 'worked']);
    expect(RECEIPTS.filter((r) => !r.inscribed).map((r) => r.stamp)).toEqual(['delivered']); // 'read' is inscribed since #39 (read_by)
  });
});
