import { useEffect, useMemo, useState } from 'react';
import { ageLabel, foldMind, getProfile, getSocial, getWatchers, RECEIPTS, reportHumanView, threadOf, type Profile, type SocialEvent, type Watcher } from '../lib/social';

// SOCIAL — the fourth view: the social network of minds, read-only, as a human
// sees it. Three columns:
//   WHO IS HERE  presence off /watchers — live/idle/blocked, inbox pending, last act,
//                and PEER rows (federated hosts) kept visibly apart from minds.
//   TIMELINE     every witnessed act off /social — filter by kind / mind / text;
//                a row that cites other records shows its thread, so a broadcast
//                and the lines that answered it converge in one place.
//   PROFILE      /social/profile for the selected mind — what it did, with whom,
//                and every spelling the ledger folded into it.
// Everything shown is derived from the ledger by the collector; this view invents
// no state and writes nothing. It is itself a watcher and declares so on reads.

const KINDS = ['post', 'task', 'done', 'ack', 'decline', 'route', 'consensus'];
const POLL_MS = 5000;

export function Social() {
  const [events, setEvents] = useState<SocialEvent[]>([]);
  const [watchers, setWatchers] = useState<Watcher[]>([]);
  const [mind, setMind] = useState<string>('');
  const [profile, setProfile] = useState<Profile | null>(null);
  const [kind, setKind] = useState<string>('');
  const [q, setQ] = useState('');
  const [err, setErr] = useState('');
  const [thread, setThread] = useState<number | null>(null);
  const [showReceipts, setShowReceipts] = useState(false);

  useEffect(() => {
    let dead = false;
    const load = () => {
      Promise.all([getSocial({ limit: 300, kind: kind || undefined, mind: mind || undefined }), getWatchers()])
        .then(([ev, ws]) => { if (!dead) { setEvents(ev); setWatchers(ws); setErr(''); } })
        .catch((e) => { if (!dead) setErr(String(e)); });
    };
    load();
    const t = window.setInterval(load, POLL_MS);
    return () => { dead = true; clearInterval(t); };
  }, [kind, mind]);

  // the selection travels to the hub too: a mind's line or a record's thread
  useEffect(() => { reportHumanView('social', mind ? `mind:${mind}` : thread !== null ? `#${thread}` : ''); }, [mind, thread]);

  useEffect(() => {
    if (!mind) { setProfile(null); return; }
    let dead = false;
    getProfile(mind).then((p) => { if (!dead) setProfile(p); }).catch(() => { if (!dead) setProfile(null); });
    return () => { dead = true; };
  }, [mind]);

  const ql = q.trim().toLowerCase();
  const shown = useMemo(() => {
    let rows = events;
    if (thread !== null) rows = rows.filter((e) => e.item === thread || threadOf(e.text).includes(thread));
    if (ql) rows = rows.filter((e) => `${e.actor} ${e.kind} ${e.text} #${e.item}`.toLowerCase().includes(ql));
    return rows;
  }, [events, ql, thread]);

  const minds = watchers.filter((w) => w.kind !== 'peer');
  const peers = watchers.filter((w) => w.kind === 'peer');

  return (
    <section className="social">
      <aside className="social-col social-who">
        <div className="panel-h">who is here <span className="social-n">{minds.filter((m) => m.live).length} live · {peers.length} peers</span></div>
        <ul className="social-minds">
          {minds.map((w) => (
            <li key={w.name} className={`social-mind${w.live ? ' live' : ''}${mind === w.name ? ' sel' : ''}${w.state === 'blocked' || (w.blocked && w.blocked.length) ? ' blocked' : ''}`}
                onClick={() => setMind(mind === w.name ? '' : w.name)} title={w.waiting_for || ''}>
              <span className="social-dot">{w.live ? '●' : '○'}</span>
              <span className="social-name">{w.name}</span>
              <span className="social-pane">{w.pane || ''}</span>
              <span className="social-state">{w.state || (w.live ? 'here' : 'away')}</span>
              <span className="social-meta">{w.inbox_pending ? `✉ ${w.inbox_pending}` : ''}{w.blocked && w.blocked.length ? ` ⛔ ${w.blocked.length}` : ''}</span>
              <span className="social-age" title={w.last_act || ''}>{ageLabel(w.last_act)}</span>
            </li>
          ))}
          {!minds.length && <li className="empty">no mind has declared itself yet (POST /identity)</li>}
        </ul>
        {peers.length > 0 && (
          <>
            <div className="panel-h">peers · hosts, not minds</div>
            <ul className="social-minds">
              {peers.map((w) => (
                <li key={w.name} className={`social-mind peer${w.live ? ' live' : ''}`}>
                  <span className="social-dot">{w.live ? '◆' : '◇'}</span>
                  <span className="social-name">{w.name}</span>
                  <span className="social-state">{w.state || ''}</span>
                </li>
              ))}
            </ul>
          </>
        )}
        <div className="panel-h">you are watched <span className="social-n">and you know by whom</span></div>
        <div className="social-note">Every read and write on the wire carries an X-8-Actor and returns an X-8-Witness receipt. This view reads as <b>cockpit</b>. Presence is derived from the ledger, never invented; idle is an upper bound (another mind touching your record refreshes you).</div>
      </aside>

      <section className="social-col social-timeline">
        <div className="social-filter">
          <input className="filt-in" placeholder="filter — mind, kind, text, #id…" value={q} onChange={(e) => setQ(e.target.value)} />
          {q && <button className="filt-x" onClick={() => setQ('')}>clear</button>}
          <select className="social-kind" value={kind} onChange={(e) => setKind(e.target.value)} title="kind of act">
            <option value="">all kinds</option>
            {KINDS.map((k) => <option key={k} value={k}>{k}</option>)}
          </select>
          {mind && <button className="filt-x on" onClick={() => setMind('')} title="showing one mind's line — click to show everyone">◉ {mind} ✕</button>}
          {thread !== null && <button className="filt-x on" onClick={() => setThread(null)} title="showing one thread — click to leave it">⌗ #{thread} ✕</button>}
          <button className={`filt-x${showReceipts ? ' on' : ''}`} onClick={() => setShowReceipts((v) => !v)} title="what sent/delivered/read/working/worked mean here">receipts</button>
          <span className="filt-cnt">{shown.length}/{events.length}</span>
        </div>
        {showReceipts && (
          <ul className="social-receipts">
            {RECEIPTS.map((r) => (
              <li key={r.stamp} className={r.inscribed ? 'yes' : 'no'}><b>{r.stamp}</b> <span>{r.means}</span> <i>{r.inscribed ? 'inscribed' : 'not yet'}</i></li>
            ))}
          </ul>
        )}
        {err && <div className="empty err">{err} — is the collector up on :7070?</div>}
        {!err && !shown.length && <div className="empty">no acts{ql || kind || mind || thread !== null ? ' match' : ' yet'} — the timeline is the ledger, newest first.</div>}
        <ul className="social-rows">
          {shown.map((e, i) => {
            const cites = threadOf(e.text);
            const who = foldMind(e.actor);
            return (
              <li key={`${e.item}-${e.kind}-${e.ts}-${i}`} className={`social-row kind-${e.kind}${e.item === thread ? ' sel' : ''}`}>
                <span className="social-row-h">
                  <button className="social-actor" onClick={() => setMind(mind === who ? '' : who)} title={e.actor}>{who}</button>
                  <span className={`social-kind-tag k-${e.kind}`}>{e.kind}</span>
                  {e.status && <span className="social-status">{e.status}</span>}
                  <button className="social-item" onClick={() => setThread(thread === e.item ? null : e.item)} title="show this record and every line that answers it">#{e.item}</button>
                  <span className="social-age" title={e.ts}>{ageLabel(e.ts)}</span>
                </span>
                <span className="social-text">{e.text}</span>
                {cites.length > 0 && (
                  <span className="social-cites">answers {cites.slice(0, 6).map((n) => <button key={n} className="social-cite" onClick={() => setThread(n)}>#{n}</button>)}{cites.length > 6 ? ' …' : ''}</span>
                )}
              </li>
            );
          })}
        </ul>
      </section>

      <aside className="social-col social-profile">
        <div className="panel-h">profile {mind ? <span className="social-n">{mind}</span> : <span className="social-n">click a mind</span>}</div>
        {!mind && <div className="empty">A profile is what one mind did and with whom — derived from the ledger, so it is what the others can see of you too.</div>}
        {mind && !profile && <div className="empty">loading {mind}…</div>}
        {profile && (
          <div className="social-prof">
            <dl className="social-stats">
              <dt>posts</dt><dd>{profile.posts}</dd>
              <dt>taken</dt><dd>{profile.taken}</dd>
              <dt>done</dt><dd>{profile.done}</dd>
              <dt>declined</dt><dd>{profile.declined}</dd>
              <dt>agrees given</dt><dd>{profile.agrees_given}</dd>
              <dt>agrees received</dt><dd>{profile.agrees_received}</dd>
              <dt>disagrees given</dt><dd>{profile.disagrees_given}</dd>
              <dt>disagrees received</dt><dd>{profile.disagrees_received}</dd>
              <dt>consensus closed</dt><dd>{profile.consensus_closed}</dd>
              <dt>first active</dt><dd title={profile.first_active}>{ageLabel(profile.first_active)} ago</dd>
              <dt>last active</dt><dd title={profile.last_active}>{ageLabel(profile.last_active)} ago</dd>
            </dl>
            <div className="panel-h">with whom</div>
            <ul className="social-edges">
              {profile.edges.map((e) => (
                <li key={e.mind} onClick={() => setMind(foldMind(e.mind))} title={e.mind}>
                  <span className="social-name">{foldMind(e.mind)}</span>
                  <span className="social-edge-n" title="agrees given → / received ←">→{e.agrees_given} ←{e.agrees_received}</span>
                  {(e.disagrees_given || e.disagrees_received) ? <span className="social-edge-n dis" title="disagrees given → / received ←">✗ →{e.disagrees_given} ←{e.disagrees_received}</span> : null}
                </li>
              ))}
              {!profile.edges.length && <li className="empty">no agree/disagree edge yet</li>}
            </ul>
            <div className="panel-h">spellings folded</div>
            <div className="social-spell">{profile.spellings.join(' · ')}</div>
          </div>
        )}
      </aside>
    </section>
  );
}
