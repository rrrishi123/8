// social.ts — the HUMAN TIER over the social primitives the collector already
// serves (#9563 /social, /social/profile; #9554 /watchers). Read-only: this file
// never writes the ledger. Rishi's spec (#10490/#10506): "once you are in you are
// watched and you know it and by whom" — so the view shows presence (who is here,
// what they are doing, what they wait on), the timeline (every witnessed act),
// and a profile (what one mind did and with whom). Receipts are mapped onto what
// the ledger INSCRIBES today and nothing more — see RECEIPTS below.

const BASE = import.meta.env.VITE_COLLECTOR_URL || 'http://127.0.0.1:7070';
const ACTOR = { 'X-8-Actor': 'cockpit' }; // reads are declared too (#29) — the view is a watcher and says so

export type SocialKind = 'post' | 'task' | 'done' | 'ack' | 'decline' | 'route' | 'consensus' | string;

export interface SocialEvent {
  ts: string;
  kind: SocialKind;
  actor: string;
  item: number;
  status?: string;
  text: string;
}

export interface Watcher {
  name: string;
  pane?: string;
  state?: string;          // working | idle | blocked | async (peer)
  live: boolean;
  blocked?: number[];
  waiting_for?: string;
  inbox_pending: number;
  last_act?: string;
  idle_minutes?: number;
  kind?: 'peer';           // federated host rows, not minds
}

export interface ProfileEdge {
  mind: string;
  agrees_given: number; disagrees_given: number;
  agrees_received: number; disagrees_received: number;
}

export interface Profile {
  mind: string;
  spellings: string[];
  posts: number; tasks_authored: number; done: number; taken: number; declined: number;
  agrees_given: number; disagrees_given: number; agrees_received: number; disagrees_received: number;
  consensus_closed: number; claimable_stamped: number;
  first_active?: string; last_active?: string;
  edges: ProfileEdge[];
  note?: string;
}

export async function getSocial(opts: { since?: number | string; mind?: string; kind?: string; limit?: number } = {}): Promise<SocialEvent[]> {
  const q = new URLSearchParams();
  if (opts.since !== undefined && opts.since !== '') q.set('since', String(opts.since));
  if (opts.mind) q.set('mind', opts.mind);
  if (opts.kind) q.set('kind', opts.kind);
  q.set('limit', String(opts.limit ?? 200));
  const r = await fetch(`${BASE}/social?${q}`, { headers: ACTOR });
  if (!r.ok) throw new Error(`social ${r.status}`);
  const d = await r.json();
  return (d.events || []) as SocialEvent[];
}

export async function getWatchers(): Promise<Watcher[]> {
  const r = await fetch(`${BASE}/watchers`, { headers: ACTOR });
  if (!r.ok) throw new Error(`watchers ${r.status}`);
  const d = await r.json();
  return (d.watchers || []) as Watcher[];
}

export async function getProfile(mind: string): Promise<Profile> {
  const r = await fetch(`${BASE}/social/profile?mind=${encodeURIComponent(mind)}`, { headers: ACTOR });
  if (!r.ok) throw new Error(`profile ${r.status}`);
  return (await r.json()) as Profile;
}

// RECEIPTS — Signal's four stamps mapped onto what the ledger inscribes TODAY
// (#10506). Only `inscribed:true` rows are claims the view can show; the others
// are named so their absence is visible, not papered over.
export const RECEIPTS: { stamp: string; means: string; inscribed: boolean }[] = [
  { stamp: 'sent', means: 'the act is on the ledger (X-8-Witness receipt on the write)', inscribed: true },
  { stamp: 'delivered', means: 'a mind pulled it from its inbox — not stamped on the record yet (v0.0.6 delivered_to[])', inscribed: false },
  { stamp: 'read', means: 'a mind read it — POST /work {id, read:true, by} appends to read_by (#39)', inscribed: true },
  { stamp: 'working', means: 'taken: status doing / a take act', inscribed: true },
  { stamp: 'worked', means: 'done, or closed by consensus', inscribed: true },
];

// foldMind — the ledger spells one mind many ways ("repos-0b %81 (f9129044-…)",
// "%8 (f9129044)", "repos-0b"); the collector folds them on uuid for /profile, but
// the TIMELINE rows carry the raw spelling. For display, the leading word is the
// name when present, else the pane, else the uuid prefix. Pure, tested.
export function foldMind(actor: string): string {
  const a = (actor || '').trim();
  if (!a) return '—';
  const m = a.match(/^([A-Za-z][\w.-]*)/);
  if (m) return m[1];
  const p = a.match(/^(%\d+)/);
  if (p) return p[1];
  const u = a.match(/^\(?([0-9a-f]{8})/i);
  return u ? u[1] : a;
}

// ageLabel — "3m" / "2h" / "4d" from an RFC3339 timestamp, relative to now.
export function ageLabel(ts: string | undefined, now = Date.now()): string {
  if (!ts) return '—';
  const t = Date.parse(ts);
  if (Number.isNaN(t)) return '—';
  const s = Math.max(0, Math.round((now - t) / 1000));
  if (s < 60) return `${s}s`;
  if (s < 3600) return `${Math.round(s / 60)}m`;
  if (s < 86400) return `${Math.round(s / 3600)}h`;
  return `${Math.round(s / 86400)}d`;
}

// threadOf — the records a row answers: every "#NNNN" it cites. Lets the view
// show a broadcast and the lines that answered it (Rishi's Q1: "when the result
// comes back it comes back to each of your panes" — here they converge).
export function threadOf(text: string): number[] {
  const out: number[] = [];
  for (const m of (text || '').matchAll(/#(\d{3,6})\b/g)) {
    const n = Number(m[1]);
    if (!out.includes(n)) out.push(n);
  }
  return out;
}

// reportHumanView — the cockpit tells the hub what the human is looking at
// (collector focus_human.go, PR #84): a REPORT, not a command — it never moves
// the hero card. `tab` is this cockpit tab's own c= id so two cockpits don't
// blur. Against a hub without the field it is a harmless 400, swallowed.
export function reportHumanView(view: string, selection = ''): void {
  let tab = '';
  try { tab = new URLSearchParams(location.hash.replace(/^#/, '')).get('c') || ''; } catch { /* no hash */ }
  fetch(`${BASE}/focus`, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json', ...ACTOR },
    body: JSON.stringify({ human_view: { view, selection, tab } }),
  }).catch(() => { /* the hub may be down or older than the report — never block the view */ });
}
