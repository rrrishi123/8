import { useEffect, useRef, useState } from 'react';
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
  // #10096 operator path: an attached image (picked, dropped or pasted). The hub
  // caps at 8 MiB and sniffs magic bytes; we pre-check here so a wrong file is
  // refused before any upload, and we never let a missed drop navigate the tab
  // to a file:// URL (the browser default that swallowed Rishi's screenshot).
  const [img, setImg] = useState<{ name: string; size: number; type: string; b64: string; url: string } | null>(null);
  const fileRef = useRef<HTMLInputElement>(null);
  const IMG_MAX = 8 * 1024 * 1024;
  // webp deferred to match the hub's validateImage (no dimension cap for webp yet, #10230 seam check)
  const IMG_TYPES = ['image/png', 'image/jpeg', 'image/gif'];
  const attach = (f: File | null | undefined) => {
    if (!f) return;
    if (!IMG_TYPES.includes(f.type)) { setErr(`not an image the hub accepts (${f.type || 'unknown'}): png, jpeg, gif, webp`); return; }
    if (f.size > IMG_MAX) { setErr(`image too large: ${(f.size / 1048576).toFixed(1)} MiB > 8 MiB`); return; }
    const rd = new FileReader();
    rd.onload = () => {
      const dataUrl = String(rd.result || '');
      const b64 = dataUrl.slice(dataUrl.indexOf(',') + 1);
      if (img) URL.revokeObjectURL(img.url);
      setImg({ name: f.name, size: f.size, type: f.type, b64, url: URL.createObjectURL(f) });
      setErr('');
    };
    rd.onerror = () => setErr('could not read the file');
    rd.readAsDataURL(f);
  };
  const clearImg = () => { if (img) URL.revokeObjectURL(img.url); setImg(null); if (fileRef.current) fileRef.current.value = ''; };
  useEffect(() => {
    // a drop anywhere outside the drop zone must not become a navigation
    const swallow = (e: DragEvent) => { e.preventDefault(); };
    window.addEventListener('dragover', swallow);
    window.addEventListener('drop', swallow);
    return () => { window.removeEventListener('dragover', swallow); window.removeEventListener('drop', swallow); };
  }, []);

  useEffect(() => {
    let dead = false;
    const load = async () => {
      try {
        const all = await identity();
        if (dead) return;
        setPanes(all.filter((p) => p.pane && (p.cmd || '').toLowerCase().includes('claude')));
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
    if ((!text.trim() && !img) || busy) return;
    setBusy(true); setErr(''); setRes(null);
    try {
      setRes(await panesSend(text, chosen, allSelected || chosen.length === 0, force, img?.b64));
      if (img) clearImg();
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
        className="pc-text" rows={3} value={text} placeholder="one prompt → the chosen minds (empty selection = all) · drop or paste an image here"
        onChange={(e) => setText(e.target.value)}
        onDragOver={(e) => { e.preventDefault(); e.dataTransfer.dropEffect = 'copy'; }}
        onDrop={(e) => { e.preventDefault(); attach(e.dataTransfer.files?.[0]); }}
        onPaste={(e) => { const f = Array.from(e.clipboardData.items).find((i) => i.kind === 'file')?.getAsFile(); if (f) { e.preventDefault(); attach(f); } }}
      />
      <div className="pc-image">
        <input ref={fileRef} type="file" accept={IMG_TYPES.join(',')} style={{ display: 'none' }} onChange={(e) => attach(e.target.files?.[0])} />
        <button className="pc-attach" type="button" disabled={busy} onClick={() => fileRef.current?.click()} title="attach an image: stored on this Mac under ~/.8/images, the pane receives a path it Reads">
          {img ? 'replace image' : 'attach image'}
        </button>
        {img && (
          <span className="pc-img-meta">
            <img className="pc-thumb" src={img.url} alt={img.name} />
            {img.name} · {(img.size / 1024).toFixed(0)} KiB · {img.type.replace('image/', '')}
            <button className="pc-attach" type="button" onClick={clearImg} title="remove the attached image">×</button>
          </span>
        )}
      </div>
      <div className="pc-actions">
        <label className="pc-force" title="force: send even into BUSY/working panes — Claude Code & codex queue it as a follow-up (default reaches only idle panes)">
          <input type="checkbox" checked={force} onChange={() => setForce((f) => !f)} /> force
        </label>
        <button className="pc-send" disabled={busy || (!text.trim() && !img)} onClick={send}>
          {busy ? 'sending…' : `send${img ? ' + image' : ''} → ${allSelected || chosen.length === 0 ? 'ALL' : chosen.join(' ')}`}
        </button>
        {res && <span className="pc-res ok">{res.sent}/{res.total} landed{res.targets.filter((t) => !t.sent).length ? ` · failed: ${res.targets.filter((t) => !t.sent).map((t) => t.pane).join(' ')}` : ''}</span>}
        {err && <span className="pc-res err">{err}</span>}
      </div>
    </div>
  );
}
