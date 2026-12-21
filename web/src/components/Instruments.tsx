import { useDrag } from '../lib/useDrag';
import { useEffect, useRef, useState } from 'react';
import { innerHost, type InnerHost, peers, type Peer } from '../lib/api';
import { Matrix } from './Matrix';
import { useLocal } from './Dock';
import { useCardText } from '../lib/cardText';
import { useWork, refreshWork, showOlderOpen, showOlderDone, resetWindow, OPEN_PAGE, DONE_PAGE, type WorkItem } from '../lib/workStore';

const BASE = import.meta.env.VITE_COLLECTOR_URL || 'http://127.0.0.1:7070';

const NEXT: Record<string, string> = { todo: 'doing', doing: 'done', done: 'todo' };

// INSTRUMENTS — the witness's own gauges. They are NOT the world (that's the
// canvas); they're meta. So they live COLLAPSED as a compact chip row top-right,
// each expanding on click — the real view stays the surfaces, not my dials.
// (2026-08-10: the stacked-always-open panels ate 79% of viewport height —
// clutter. A chip row + on-demand expand reclaims the column.)
// useInstruments — the gauges' DATA, shared by the chip panel and the canvas cards.
export function useInstruments(always = false) {
  // FRUGAL (#11347/#11353): the work rows come from ONE shared, windowed poller
  // (lib/workStore.ts) — newest open + newest done, projected fields, one request
  // pair per tick however many gauges mount — never the bare 7MB /work. `view`
  // also carries the ledger's TRUE counts, so "N open" is honest beyond the window.
  const view = useWork();
  const work = view.items;
  const [add, setAdd] = useState('');
  const [now, setNow] = useState('');
  const [swTick, setSwTick] = useState(0);
  const [open, setOpen] = useLocal<string>('instrOpen', ''); // '', 'clock', 'work', 'matrix'

  useEffect(() => {
    const p = (n: number, w: number) => String(n).padStart(w, '0');
    const c = setInterval(() => { const d = new Date(); setNow(`${p(d.getHours(), 2)}:${p(d.getMinutes(), 2)}:${p(d.getSeconds(), 2)}`); }, 1000);
    const f = setInterval(() => setSwTick((t) => t + 1), 2000);
    return () => { clearInterval(c); clearInterval(f); };
  }, []);

  const refresh = () => refreshWork(); // the same lean window, never the bare ledger
  const submit = () => { const t = add.trim(); if (!t) return; setAdd(''); fetch(`${BASE}/work`, { method: 'POST', headers: { 'content-type': 'application/json' }, body: JSON.stringify({ text: t, by: 'operator' }) }).then(refresh).catch(() => {}); };
  const cycle = (it: WorkItem) => fetch(`${BASE}/work`, { method: 'POST', headers: { 'content-type': 'application/json' }, body: JSON.stringify({ id: it.id, status: NEXT[it.status] || 'todo' }) }).then(refresh).catch(() => {});
  const reprio = (it: WorkItem, d: number) =>
    fetch(`${BASE}/work`, { method: 'POST', headers: { 'content-type': 'application/json' }, body: JSON.stringify({ id: it.id, prio: (it.prio || 0) + d }) }).then(refresh).catch(() => {});
  const dragId = useRef<number | null>(null);
  // DRAG-DROP reorder: drop the dragged todo before the target, then reassign
  // descending prios across all todos so the visual order sticks in the picker.
  const dropOn = (target: WorkItem) => {
    const src = dragId.current; dragId.current = null;
    if (!src || src === target.id || target.status !== 'todo') return;
    const ids = ordered.filter((w) => w.status === 'todo').map((t) => t.id).filter((id) => id !== src);
    const ti = ids.indexOf(target.id);
    ids.splice(ti < 0 ? ids.length : ti, 0, src);
    Promise.all(ids.map((id, i) => fetch(`${BASE}/work`, { method: 'POST', headers: { 'content-type': 'application/json' }, body: JSON.stringify({ id, prio: ids.length - i }) }))).then(refresh).catch(() => {});
  };
  const [playlist, setPlaylist] = useState(false);
  useEffect(() => { fetch(`${BASE}/work/playlist`).then((r) => r.json()).then((j) => setPlaylist(!!j.playlist)).catch(() => {}); }, []);
  const togglePlaylist = () => fetch(`${BASE}/work/playlist?on=${playlist ? 0 : 1}`).then((r) => r.json()).then((j) => { setPlaylist(!!j.playlist); refresh(); }).catch(() => {});
  // ORDER the queue the way the PICKER sees it: todos by prio desc then id;
  // done/doing keep their place after. The operator's ↑↓ move the queue visibly.
  const ordered = [...work].sort((a, b) => {
    const rank = (w: WorkItem) => (w.status === 'todo' ? 0 : w.status === 'doing' ? 1 : 2);
    if (rank(a) !== rank(b)) return rank(a) - rank(b);
    if (a.status === 'todo') return (b.prio || 0) - (a.prio || 0) || a.id - b.id;
    return a.id - b.id;
  });
  // the TRUE open count (the ledger's `total` for the open statuses), not the held window's
  const openCount = view.openTotal;
  const [inner, setInner] = useState<InnerHost | null>(null);
  const [peerList, setPeerList] = useState<Peer[] | null>(null);
  useEffect(() => {
    if (!always && open !== 'portal') return;
    let dead = false;
    const pull = () => peers().then((d) => { if (!dead) setPeerList(d.peers || []); }).catch(() => {});
    pull(); const t = setInterval(pull, 5000);
    return () => { dead = true; clearInterval(t); };
  }, [open, always]);
  useEffect(() => {
    if (!always && open !== 'inner') return;
    let dead = false;
    const pull = () => innerHost().then((d) => { if (!dead) setInner(d); }).catch(() => {});
    pull(); const t = setInterval(pull, 5000);
    return () => { dead = true; clearInterval(t); };
  }, [open, always]);
  return { work, view, add, setAdd, now, swTick, open, setOpen, refresh, submit, cycle, reprio, dragId, dropOn, playlist, togglePlaylist, ordered, openCount, inner, peerList };
}
type Inst = ReturnType<typeof useInstruments>;

// ── CARD BODIES (uniform grammar: each reports its lines; the engine sizes the card) ──
export function ClockBody({ cardKey, i }: { cardKey?: string; i: Inst }) {
  useCardText(cardKey, ['stopwatch', 'stopwatch', 'stopwatch', 'stopwatch', 'pipeline clock vs true — the gap is staleness · gaze ≈1.2s']);
  return (
    <div className="inst-clock" title="top digits came THROUGH the capture pipeline; the gap to true time is the witness's staleness">
      <img className="inst-sw" src={`${BASE}/drawshot?needle=stopwatch&t=${i.swTick}`} alt="experiri · pipeline clock" />
      <div className="inst-note">pipeline clock vs true — the gap is staleness · gaze ≈1.2s</div>
    </div>
  );
}
export function WorkBody({ cardKey, i }: { cardKey?: string; i: Inst }) {
  // LEAN (#9492) → FRUGAL (#11347/#11351): the ledger grows without bound (10k+ done,
  // 1k+ open), and rendering every row was ~66k DOM nodes. The rows here ARE the held
  // window (lib/workStore.ts): the newest `openShown` open + newest `doneShown` done,
  // already projected by the wire — nothing more was fetched, nothing more is held.
  // INVARIANT 0: everything stays REACHABLE — the counts beyond the window are stated
  // from the ledger's own totals and one click widens the window by a page.
  const { view } = i;
  const openRows = i.ordered.filter((it) => it.status !== 'done');
  const doneRows = i.ordered.filter((it) => it.status === 'done');
  const olderOpen = Math.max(0, view.openTotal - openRows.length);
  const olderDone = Math.max(0, view.doneTotal - doneRows.length);
  const widened = view.openShown > OPEN_PAGE || view.doneShown > DONE_PAGE;
  const shown = [...openRows, ...doneRows];
  useCardText(cardKey, [`work · ${i.openCount} open · drag to reorder`, ...shown.map((it) => `${it.status === 'todo' ? '•' : it.status === 'doing' ? '◐' : '✓'} ${it.by || '·'} → ${it.assignee || 'pool'}  ${it.text}`), '+ add work (Enter)']);
  return (
    <div className="inst-work">
      <div className="inst-h">
        work · {i.openCount} open · drag to reorder
        {view.err && <span className="work-stale" title="the last pull failed — showing the last window">· stale</span>}
        <button className={`work-play${i.playlist ? ' on' : ''}`} title={i.playlist ? 'playlist ON — the queue runs itself, one by one' : '▶ run all: pick→do→done→pick, hands-free'}
          onClick={i.togglePlaylist}>{i.playlist ? '⏸ playing' : '▶ run all'}</button>
      </div>
      {olderOpen > 0 && (
        <div className="work-row todo work-more" style={{ opacity: 0.6, fontStyle: 'italic' }}>
          <span className="work-text">… {olderOpen} older open in the ledger, not held here</span>
          <button className="work-older" title={`hold ${OPEN_PAGE} more open rows`} onClick={() => { void showOlderOpen(); }}>show {Math.min(OPEN_PAGE, olderOpen)} older</button>
        </div>
      )}
      {olderDone > 0 && (
        <div className="work-row done work-more" style={{ opacity: 0.5, fontStyle: 'italic' }}>
          <span className="work-text">… {olderDone} older done in the ledger, not held here</span>
          <button className="work-older" title={`hold ${DONE_PAGE} more done rows`} onClick={() => { void showOlderDone(); }}>show {Math.min(DONE_PAGE, olderDone)} older</button>
          {widened && <button className="work-older" title="back to the lean window" onClick={() => { void resetWindow(); }}>reset</button>}
        </div>
      )}
      {shown.map((it) => (
        <div key={it.id} className={`work-row ${it.status}`}
          draggable={it.status === 'todo'}
          onDragStart={() => { i.dragId.current = it.id; }}
          onDragOver={(e) => { if (it.status === 'todo') e.preventDefault(); }}
          onDrop={() => i.dropOn(it)}>
          <button className="work-dot" title={`${it.status} → ${NEXT[it.status]}`} onClick={() => i.cycle(it)}>{it.status === 'todo' ? '•' : it.status === 'doing' ? '◐' : '✓'}</button>
          <span className="work-edge" title="who incepted → which pane it's routed to (#849)">
            <span className="we-from">{it.by || '·'}</span>
            <span className="we-arrow">→</span>
            <span className={`we-to${it.assignee ? '' : ' none'}`}>{it.assignee || 'pool'}</span>
          </span>
          <span className="work-text" title={`#${it.id} · ${it.by}${it.assignee ? ' → ' + it.assignee : ''} · ${it.ts}${it.prio ? ' · prio ' + it.prio : ''}`}>{it.text}</span>
          {it.status === 'todo' && (
            <span className="work-prio">
              <button title="raise priority" onClick={() => i.reprio(it, 1)}>▲</button>
              <button title="lower priority" onClick={() => i.reprio(it, -1)}>▼</button>
            </span>
          )}
        </div>
      ))}
      <input className="work-add" value={i.add} onChange={(e) => i.setAdd(e.target.value)} onKeyDown={(e) => { if (e.key === 'Enter') i.submit(); }} placeholder="+ add work (Enter)" />
    </div>
  );
}
export function PortalBody({ cardKey, i }: { cardKey?: string; i: Inst }) {
  const peerList = i.peerList;
  useCardText(cardKey, [`portal · ${peerList ? peerList.length + ' peers' : '…'}`,
    ...(peerList && peerList.length === 0 ? ['no peers registered — nodes join by POSTing /peers (push)'] : []),
    ...(peerList || []).flatMap((p) => [`${p.host}  ${p.stale ? 'stale' : 'live'} ${p.age_s}s`, p.thumbnail ? '\n\n\n\n\n\n' : '', p.hostres != null ? JSON.stringify(p.hostres) : ''])]);
  return (
    <div className="inst-portal">
      <div className="inst-h">portal · {peerList ? `${peerList.length} peer${peerList.length === 1 ? '' : 's'}` : '…'}</div>
      {peerList && peerList.length === 0 && <div className="ih-none">no peers registered — nodes join by POSTing /peers (push)</div>}
      {peerList?.map((p) => (
        <div key={p.host} className={`portal-slice${p.stale ? ' stale' : ''}`} title={`last beat ${p.at} · ${p.age_s}s ago · ${p.actor || ''}`}>
          <div className="ps-head">
            <span className="ps-host">{p.host}</span>
            <span className={`ps-live ${p.stale ? 'down' : 'up'}`}>{p.stale ? `stale ${p.age_s}s` : `live ${p.age_s}s`}</span>
          </div>
          {p.thumbnail && <img className="ps-thumb" src={p.thumbnail} alt={`${p.host} firefox`} />}
          {p.hostres != null && <pre className="ps-res">{JSON.stringify(p.hostres)}</pre>}
        </div>
      ))}
    </div>
  );
}
export function InnerBody({ cardKey, i }: { cardKey?: string; i: Inst }) {
  const inner = i.inner;
  useCardText(cardKey, [`inner host · ${inner?.at ? new Date(inner.at).toLocaleTimeString() : '…'}`,
    ...(inner?.vms || []).map((v) => `${v.name} ${v.status} ${v.cpus}cpu · ${v.memory} · ${v.disk} · ${v.runtime}`),
    'container  cpu  mem  pids',
    ...(inner?.containers || []).map((c) => `${c.name} ${c.cpu} ${c.mem.split(' / ')[0]} ${c.pids}`),
    inner && !inner.docker_ok ? 'docker not reachable' : '',
    inner && inner.docker_ok && !(inner.containers && inner.containers.length) ? 'no containers running' : '']);
  return (
    <div className="inst-inner">
      <div className="inst-h">inner host{inner ? ` · ${inner.at ? new Date(inner.at).toLocaleTimeString() : '…'}` : ' · …'}</div>
      {inner?.vms && inner.vms.length > 0 && (
        <div className="ih-vms">
          {inner.vms.map((v) => (
            <div key={v.name} className="ih-vm" title="colima VM">
              <span className="ih-name">{v.name}</span>
              <span className={`ih-status ${v.status === 'Running' ? 'up' : 'down'}`}>{v.status}</span>
              <span className="ih-spec">{v.cpus}cpu · {v.memory} · {v.disk} · {v.runtime}</span>
            </div>
          ))}
        </div>
      )}
      <div className="ih-ctable">
        <div className="ih-crow ih-chead"><span>container</span><span>cpu</span><span>mem</span><span>pids</span></div>
        {inner?.containers?.map((c) => (
          <div key={c.name} className="ih-crow" title={`${c.name} · net ${c.net_io} · blk ${c.blk_io} · mem ${c.mem_pc}`}>
            <span className="ih-cname">{c.name}</span>
            <span>{c.cpu}</span>
            <span>{c.mem.split(' / ')[0]}</span>
            <span>{c.pids}</span>
          </div>
        ))}
        {inner && !inner.docker_ok && <div className="ih-none">docker not reachable</div>}
        {inner && inner.docker_ok && (!inner.containers || inner.containers.length === 0) && <div className="ih-none">no containers running</div>}
      </div>
    </div>
  );
}

// the ORIGINAL chip panel (kept: a compact, draggable gauge row for any view that wants it)
export function Instruments() {
  const i = useInstruments();
  const { open, setOpen, now, openCount } = i;
  const tog = (k: string) => setOpen((cur) => (cur === k ? '' : k));

  const instRef = useRef<HTMLDivElement>(null);
  useDrag(instRef, 'instruments', { x: window.innerWidth - 320, y: 10 });
  return (
    <div ref={instRef} className="instruments">
      <div className="inst-chips drag-handle" title="drag to move this panel">
        <button className={`inst-chip${open === 'clock' ? ' on' : ''}`} onClick={() => tog('clock')} title="experiri — the witness's staleness, on display">⏱ {now}</button>
        <button className={`inst-chip${open === 'work' ? ' on' : ''}`} onClick={() => tog('work')} title="shared work surface">✓ {openCount}</button>
        <button className={`inst-chip${open === 'matrix' ? ' on' : ''}`} onClick={() => tog('matrix')} title="surfaces × senses — the map of the unfound">▦</button>
        <button className={`inst-chip${open === 'inner' ? ' on' : ''}`} onClick={() => tog('inner')} title="inner host — this machine's containers + colima VM (the 4-system observing its own containerized incarnation)">▣ host</button>
        <button className={`inst-chip${open === 'portal' ? ' on' : ''}`} onClick={() => tog('portal')} title="portal — the federated 8 nodes (mac, a Linux host, colima, claude-web) as co-present slices, from /peers">◈ portal</button>
      </div>
      {open === 'clock' && <ClockBody i={i} />}
      {open === 'work' && <WorkBody i={i} />}
      {open === 'portal' && <PortalBody i={i} />}
      {open === 'inner' && <InnerBody i={i} />}
      {open === 'matrix' && <Matrix />}
    </div>
  );
}
