import { useEffect, useState } from 'react';
import { identity, panesSend, type PaneIdentity, type PaneSendResult } from '../lib/api';

declare const __BUILD_TS__: number;
const bundleAge = () => { const h = (Date.now() - __BUILD_TS__) / 36e5; return h < 1 ? `${Math.round(h*60)}m` : h < 48 ? `${Math.round(h)}h` : `${Math.round(h/24)}d`; };

// PANE COCKPIT (#641): the operator's side of the /panes/send nerve — list the
// live claude panes (from live /identity: pane + self-declared name + title),
// pick all or any subset, one prompt, Send. The backend fans it through the
// guarded sendToPane throat and answers per-pane {pane,sent}.
export function PaneCockpit({ cardKey }: { cardKey?: string } = {}) {
  const [panes, setPanes] = useState<PaneIdentity[]>([]);
  const [sel, setSel] = useState<Record<string, boolean>>({});
  const [text, setText] = useState('');
  const [busy, setBusy] = useState(false);
  const [res, setRes] = useState<PaneSendResult | null>(null);
  const [err, setErr] = useState('');
  const [force, setForce] = useState(false);

  useEffect(() => {
    let dead = false;
    const load = async () => {
      try {
        const all = await identity();
        if (dead) return;
        // A MIND is whatever the collector's harness table says (claude-code, codex,
        // grok, antigravity, …) — never a client-side name match (#11073). A collector
        // older than the harness field falls back to the old claude-only heuristic.
        setPanes(all.filter((p) => p.pane && (p.harness !== undefined ? p.harness !== '' : (p.cmd || '').toLowerCase().includes('claude'))));
      } catch { /* collector away — keep the last roster */ }
    };
    load();
    const t = setInterval(load, 5000);
    return () => { dead = true; clearInterval(t); };
  }, []);

  // sized by the dom regime (#1147): CardFrame measures this structured body once
  // via ResizeObserver — no plaintext twin of the roster to drift out of step.
  void cardKey;
  const chosen = panes.filter((p) => sel[p.pane!]).map((p) => p.pane!);
  const allSelected = panes.length > 0 && chosen.length === panes.length;
  const toggleAll = () => {
    const next: Record<string, boolean> = {};
    if (!allSelected) for (const p of panes) next[p.pane!] = true;
    setSel(next);
  };
  const send = async () => {
    if (!text.trim() || busy) return;
    setBusy(true); setErr(''); setRes(null);
    try {
      setRes(await panesSend(text, chosen, allSelected || chosen.length === 0, force));
    } catch (e) {
      const msg = String(e instanceof Error ? e.message : e);
      // #814 root-cause guard: a NetworkError from a long-open tab is almost
      // always a STALE BUNDLE (vite HMR did not fully apply a new module) —
      // name it instead of failing mutely.
      // a NetworkError here is almost always the collector being down or a CORS
      // header it doesn't allow — NOT a stale bundle (that guess was based on
      // __BUILD_TS__ = vite's start time, which is always "old" in dev). Name the
      // real causes.
      setErr(/NetworkError|Failed to fetch/i.test(msg)
        ? `${msg} — collector unreachable at :7070, or a header it does not allow (CORS). Check the collector is up.`
        : msg);
    }
    setBusy(false);
  };

  return (
    <div className="pane-cockpit">
      <div className="pc-list">
        <label className="pc-row pc-all">
          <input type="checkbox" checked={allSelected} onChange={toggleAll} />
          <b>all live claude panes ({panes.length})</b>
          <span className="pc-age" title="bundle age — if this is old and Send fails, hard-reload the tab">bundle {bundleAge()}</span>
        </label>
        {panes.map((p) => (
          <label key={p.pane} className="pc-row" title={p.title || ''}>
            <input type="checkbox" checked={!!sel[p.pane!]} onChange={() => setSel((s) => ({ ...s, [p.pane!]: !s[p.pane!] }))} />
            <span className="pc-pane">{p.pane}</span>
            <span className="pc-name">{p.name || '·'}</span>
            <span className="pc-title">{(p.title || '').slice(0, 42)}</span>
          </label>
        ))}
        {panes.length === 0 && <div className="empty">no live claude panes seen yet</div>}
      </div>
      <textarea
        className="pc-text" rows={3} value={text} placeholder="one prompt → the chosen minds (empty selection = all)"
        onChange={(e) => setText(e.target.value)}
      />
      <div className="pc-actions">
        <label className="pc-force" title="force: send even into BUSY/working panes — Claude Code & codex queue it as a follow-up (default reaches only idle panes)">
          <input type="checkbox" checked={force} onChange={() => setForce((f) => !f)} /> force
        </label>
        <button className="pc-send" disabled={busy || !text.trim()} onClick={send}>
          {busy ? 'sending…' : `send → ${allSelected || chosen.length === 0 ? 'ALL' : chosen.join(' ')}`}
        </button>
        {res && <span className="pc-res ok">{res.sent}/{res.total} landed{res.targets.filter((t) => !t.sent).length ? ` · failed: ${res.targets.filter((t) => !t.sent).map((t) => t.pane).join(' ')}` : ''}</span>}
        {err && <span className="pc-res err">{err}</span>}
      </div>
    </div>
  );
}
