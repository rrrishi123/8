import { useGuard, LEVEL_NAME, setSeatBudgetMB, setSelfHeapBudgetMB, DEFAULT_SELF_NODES } from '../lib/guard';

// RamTile — the cockpit watching its own weight AND the seat's weather, labelled
// apart (#11349 (1), #11334, #11382). One chip in the status line:
//   seat <heaviest renderer footprint>/<seat budget> <level> · self <js heap>MB·<nodes> <level>
// Each half reads UNKNOWN until its probe answered — "no data" never renders
// green. Click sets the budgets (per-viewer, localStorage).
export function RamTile() {
  const g = useGuard();
  const seatCls = !g.seatKnown ? 'unknown' : LEVEL_NAME[g.seatLevel];
  const selfCls = !g.selfKnown ? 'unknown' : LEVEL_NAME[g.selfLevel];
  const worst = !g.seatKnown && !g.selfKnown ? 'unknown' : LEVEL_NAME[Math.max(g.seatKnown ? g.seatLevel : 0, g.selfKnown ? g.selfLevel : 0) as 0 | 1 | 2 | 3];
  const top = [...g.renderers].sort((a, b) => (b.footprint_mb || b.rss_mb || 0) - (a.footprint_mb || a.rss_mb || 0)).slice(0, 5)
    .map((r) => `pid ${r.pid} · ${r.footprint_mb != null ? r.footprint_mb + 'MB footprint' : (r.rss_mb || 0) + 'MB rss'}`).join('\n');
  const k = (n: number) => (n >= 1000 ? `${(n / 1000).toFixed(1)}k` : String(n));
  const tip =
    `SEAT (weather, keys the canvas aperture): ${g.seatKnown ? `heaviest renderer ${g.seatMB}MB of ${g.seatBudgetMB}MB · level ${g.seatLevel} ${LEVEL_NAME[g.seatLevel]} · seat browser total ${g.totalMB}MB rss` : (g.seatErr ? '/rss unavailable — UNKNOWN' : 'reading…')}\n` +
    `SELF (this tab, keys the work window; transitions inscribed): ${g.selfKnown ? `js heap floor ${g.selfHeapFloorMB}MB (instant ${g.selfHeapMB}MB — V8 saws with GC; the level is keyed on the floor) of ${g.selfHeapBudgetMB}MB · dom nodes ${g.selfNodes} of ${DEFAULT_SELF_NODES} · level ${g.selfLevel} ${LEVEL_NAME[g.selfLevel]}` : (g.selfErr ? '/tabcost unavailable — UNKNOWN' : 'reading… (every 30s)')}\n` +
    `levels: ok <60% · lean <80% (periphery frozen, half LOD) · shed <100% (hero 1fps) · over ≥100%\nclick to set the budgets\n${top}`;
  const onClick = () => {
    const s = window.prompt('SEAT budget, MB (heaviest renderer footprint; the canvas dims above 60/80/100%)', String(g.seatBudgetMB));
    if (s != null) { const n = Number(s); if (n > 0) setSeatBudgetMB(n); }
    const h = window.prompt('SELF budget, MB (this tab\'s JS heap)', String(g.selfHeapBudgetMB));
    if (h != null) { const n = Number(h); if (n > 0) setSelfHeapBudgetMB(n); }
  };
  return (
    <button className={`ram-tile ram-${worst}`} title={tip} onClick={onClick}>
      <span className={`ram-dot ram-${seatCls}`}>●</span>
      <span className="ram-num">{g.seatKnown ? `seat ${g.seatMB}/${g.seatBudgetMB}MB` : 'seat ?'}</span>
      <span className={`ram-dot ram-${selfCls}`}>●</span>
      <span className="ram-num">{g.selfKnown ? `self ${g.selfHeapFloorMB}▾${g.selfHeapMB}MB·${k(g.selfNodes)}` : (g.selfErr ? 'self unknown' : 'self …')}</span>
    </button>
  );
}
