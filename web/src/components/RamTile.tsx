import { useGuard, LEVEL_NAME, setBudgetMB } from '../lib/guard';

// RamTile — the cockpit watching its own weight (#11349 (1), #11334). One chip
// in the status line: heaviest-renderer footprint vs the budget, the guard
// level, and the browser seat's total. UNKNOWN when /rss has not answered —
// "no data" never renders green. Click sets the budget (per-viewer, localStorage).
export function RamTile() {
  const g = useGuard();
  const pct = g.known && g.budgetMB > 0 ? Math.round((g.footprintMB / g.budgetMB) * 100) : null;
  const cls = !g.known ? 'unknown' : LEVEL_NAME[g.level];
  const top = [...g.renderers].sort((a, b) => (b.footprint_mb || b.rss_mb || 0) - (a.footprint_mb || a.rss_mb || 0)).slice(0, 5)
    .map((r) => `pid ${r.pid} · ${r.footprint_mb != null ? r.footprint_mb + 'MB footprint' : (r.rss_mb || 0) + 'MB rss'}`).join('\n');
  const tip = !g.known
    ? (g.err ? 'RAM guard: /rss unavailable — UNKNOWN (never assumed ok)' : 'RAM guard: reading…')
    : `RAM guard · level ${g.level} ${LEVEL_NAME[g.level]} · heaviest renderer ${g.footprintMB}MB of ${g.budgetMB}MB budget (${pct}%) · seat browser total ${g.totalMB}MB rss\n` +
      `levels: ok <60% · lean <80% (periphery frozen, half LOD) · shed <100% (hero 1fps) · over ≥100%\nclick to set the budget\n${top}`;
  const onClick = () => {
    const v = window.prompt('cockpit RAM budget, MB (heaviest renderer footprint)', String(g.budgetMB));
    if (v != null) { const n = Number(v); if (n > 0) setBudgetMB(n); }
  };
  return (
    <button className={`ram-tile ram-${cls}`} title={tip} onClick={onClick}>
      <span className="ram-dot">●</span>
      <span className="ram-num">{g.known ? `${g.footprintMB}/${g.budgetMB}MB` : 'RAM ?'}</span>
      <span className="ram-lvl">{g.known ? LEVEL_NAME[g.level] : (g.err ? 'unknown' : '…')}</span>
    </button>
  );
}
