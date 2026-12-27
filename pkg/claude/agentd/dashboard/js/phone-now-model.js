// phone-now-model.js -- what the phone's Now view shows, as plain data: the
// one-line usage strip, an access request's one-line context, and which of a
// decision's options fit on its card. No DOM, no rendering: phone-now.js and
// phone-approval.js render these.

import { usageView } from './shell-model.js';
import { approvalSummary } from './companion-model.js';

const SOURCE_NAMES = Object.freeze({ claude: 'Claude', codex: 'Codex', copilot: 'Copilot' });

const HOUR = 3_600_000;
const DAY = 24 * HOUR;
const WINDOW_NAMES = Object.freeze({ '5h': '5-hour', '7d': '7-day', month: 'monthly' });

// windowSpan is a window's length in ms, from its label; a month is the one
// that ends at its reset (from the same day a month earlier, in UTC: Copilot
// resets on the 1st at 00:00 UTC). 0 when unknown.
export function windowSpan(label, resetAt) {
  if (label === '5h') return 5 * HOUR;
  if (label === '7d') return 7 * DAY;
  if (label === 'month' && Number.isFinite(resetAt)) {
    const start = new Date(resetAt);
    start.setUTCMonth(start.getUTCMonth() - 1);
    return resetAt - start.getTime();
  }
  return 0;
}

// timeLeft is a compact duration: "45m", "2h 10m", "3d 12h".
export function timeLeft(ms) {
  const minutes = Math.max(0, Math.round(ms / 60_000));
  if (minutes < 60) return `${minutes}m`;
  const hours = Math.floor(minutes / 60);
  if (hours < 24) return minutes % 60 ? `${hours}h ${minutes % 60}m` : `${hours}h`;
  const days = Math.floor(hours / 24);
  return hours % 24 ? `${days}d ${hours % 24}h` : `${days}d`;
}

// PACE says, without colour, whether the usage so far is fine for how far
// into its window we are: its order is how much it needs the operator.
export const PACE = Object.freeze({
  out: { rank: 5, icon: '⛔', word: 'at limit', tone: 'bad', said: 'the limit is reached' },
  conserve: { rank: 4, icon: '⚠', word: 'conserve', tone: 'bad', said: 'well ahead of pace: at this rate it runs out before the reset' },
  ahead: { rank: 3, icon: '▲', word: 'ahead', tone: 'warn', said: 'ahead of pace: at this rate it runs out before the reset' },
  on: { rank: 2, icon: '●', word: 'on pace', tone: 'ok', said: 'on pace' },
  plenty: { rank: 1, icon: '✓', word: 'plenty left', tone: 'ok', said: 'under pace, plenty left' },
});
const PACE_COLORS = Object.freeze({ ok: 'var(--phone-ok)', warn: 'var(--phone-warn)', bad: 'var(--phone-bad)' });

// windowPace is how far into a window we are and whether its usage keeps
// pace with that: { elapsed (0..1, null when the window's span or reset is
// unknown), leftMs, pace (a PACE key, or '' when unknown) }. Usage at the
// elapsed share runs out exactly at the reset; more than that is ahead (it
// runs out before), and well ahead is "conserve". Early in a window a few
// percent is noise, so then only the share itself counts.
export function windowPace(pct, label, resetsAt, now = Date.now()) {
  const reset = resetsAt ? new Date(resetsAt).getTime() : NaN;
  const span = windowSpan(label, reset);
  const used = Math.max(0, Number(pct) || 0) / 100;
  const leftMs = Number.isFinite(reset) ? Math.max(0, reset - now) : null;
  if (used >= 1) return { elapsed: span && leftMs !== null ? Math.min(1, Math.max(0, 1 - leftMs / span)) : null, leftMs, pace: 'out' };
  if (!span || leftMs === null) return { elapsed: null, leftMs, pace: '' };
  const elapsed = Math.min(1, Math.max(0, 1 - leftMs / span));
  const over = used - elapsed;
  let pace;
  if (elapsed < 0.1) pace = used >= 0.6 ? 'conserve' : used >= 0.35 ? 'ahead' : 'on';
  else if (over > 0.15 || (used >= 0.9 && over > 0)) pace = 'conserve';
  else if (over > 0.05) pace = 'ahead';
  else if (over < -0.2) pace = 'plenty';
  else pace = 'on';
  return { elapsed, leftMs, pace };
}

// paceSentence is the strip item in words, for its label and a screen reader:
// "Claude 7-day window: 62% used, 3d 12h until reset (50% of the window
// elapsed); ahead of pace: at this rate it runs out before the reset".
export function paceSentence(item) {
  const parts = [`${item.name} ${WINDOW_NAMES[item.window] || item.window} window: ${item.pct}% used`];
  if (item.leftMs !== null) {
    parts.push(`, ${timeLeft(item.leftMs)} until reset`);
    if (item.elapsed !== null) parts.push(` (${Math.round(item.elapsed * 100)}% of the window elapsed)`);
  }
  if (item.pace) parts.push(`; ${PACE[item.pace].said}`);
  return parts.join('');
}

// usageStrip is Now's usage line: for each subscription (Claude, Codex,
// Copilot) the window that most needs the operator (the furthest ahead of
// its pace, then the fullest), as { key, name, pct, window, color, elapsed,
// leftMs, pace, sentence }. The colour is the pace's when it is known.
// Costs stay on the Usage page. Empty when no subscription reports quota,
// so Now shows no strip.
export function usageStrip(usage, now = Date.now()) {
  const view = usageView(usage);
  if (view.na) return [];
  const out = [];
  for (const line of view.lines) {
    const name = SOURCE_NAMES[line.key];
    if (!name) continue;
    const shown = line.tokens.filter((token) => token.kind === 'window' && !token.hidden).map((token) => {
      const window = token.label || 'month';
      return { token, window, ...windowPace(token.pct, window, token.resetsAt, now) };
    });
    if (!shown.length) continue;
    // A window with no reset time and no usage is one the account does not
    // have: Claude Code's status line leaves rate_limits.five_hour out for
    // an account exempt from the 5-hour limit, and the daemon then sends
    // that window as a 0% bar with no reset so the desktop's bars pair up
    // (pairUsageWindows). It is nothing to show here while another window
    // exists. This is the daemon's own test of a live window
    // (liveUsageWindow).
    const live = shown.filter((w) => w.token.resetsAt || w.token.pct > 0);
    const windows = live.length ? live : shown;
    // A window whose pace is unknown (no reset time, which the daemon's
    // Anthropic 7-day bucket often lacks) ranks by its share, so a nearly
    // full one is not hidden behind one that is on pace.
    const need = (w) => PACE[w.pace || (w.token.pct >= 90 ? 'conserve' : w.token.pct >= 60 ? 'ahead' : 'on')].rank;
    const top = windows.reduce((a, b) => (need(b) > need(a) || (need(b) === need(a) && b.token.pct > a.token.pct) ? b : a));
    const item = {
      key: line.key, name, pct: top.token.pct, window: top.window,
      color: top.pace ? PACE_COLORS[PACE[top.pace].tone] : top.token.color,
      elapsed: top.elapsed, leftMs: top.leftMs, pace: top.pace,
    };
    out.push({ ...item, sentence: paceSentence(item) });
  }
  return out;
}

// firstLine is text's first non-empty line, trimmed.
function firstLine(text) {
  return String(text || '').split('\n').map((line) => line.trim()).find(Boolean) || '';
}

// approvalContext is an access request in one line: what it grants and, for
// one command, the agent's words about it ("git.push: push PR #4351"). A plan
// says how long it would last, then its permissions ("Plan for 30 min:
// agent.spawn"), so a cut line still shows the time. Agent text, rendered as
// text.
export function approvalContext(request) {
  const summary = approvalSummary(request);
  if (summary.kind === 'plan') {
    const plan = planDetails(request);
    return `Plan${plan.ok ? ` for ${plan.duration}` : ''}: ${summary.slugs.join(', ') || 'temporary permissions'}`;
  }
  const what = summary.slugs[0] || 'Permission';
  const why = approvalFacts(request) || firstLine(request?.body) || (request?.path ? `${request.method ? `${request.method} ` : ''}${request.path}` : '');
  return why ? `${what}: ${why}` : what;
}

// planDetails reads a sudo plan as { ok, slugs, duration, expiresAt, reason }:
// the permissions it asks for, how long they would last ("30 min",
// "1 h 30 min"), and the agent's reason. The slugs are the request's perm,
// which agentd checked; the rest is read from its body, agentd's "Sudo
// request:" preview (buildSudoApprovalPreview in sudo.go): slugs, duration,
// expires_at, then reason, always last. The reason is the agent's own text and
// may run over lines that look like fields, so the body is read strictly in
// that order, and everything after "reason: " is the reason: nothing in it can
// stand in for the duration. ok is false when the body is not in that shape;
// the card then shows only the perm.
export function planDetails(request) {
  const out = { ok: false, slugs: approvalSummary(request).slugs, duration: '', expiresAt: '', reason: '' };
  const lines = String(request?.body || '').split('\n');
  if (lines[0] !== 'Sudo request:' || lines[1] !== '  slugs:') return out;
  let i = 2;
  while (i < lines.length && lines[i].startsWith('    - ')) i++;
  const duration = (lines[i] || '').match(/^ {2}duration: (\S+)$/);
  const expires = (lines[i + 1] || '').match(/^ {2}expires_at: (\S+)$/);
  if (!duration || !expires) return out;
  const rest = lines.slice(i + 2).join('\n');
  if (rest && !rest.startsWith('  reason: ')) return out;
  return { ...out, ok: true, duration: goDuration(duration[1]), expiresAt: expires[1], reason: rest.slice('  reason: '.length).trim() };
}

// approvalTiming is an access request's two clocks at now (ms): left, the
// seconds until it is declined unanswered; waitLeft, the seconds until the
// agent stops waiting for an answer (null when the agent named no limit);
// and extendable, whether "+5 min" can still buy time. agentd never lets the
// deadline pass the agent's wait_ceiling, so once the deadline sits on it an
// extension changes nothing and the button goes.
export function approvalTiming(request, now) {
  const deadline = Date.parse(request?.deadline || '');
  const ceiling = Date.parse(request?.wait_ceiling || '');
  const left = Number.isFinite(deadline) ? Math.max(0, Math.round((deadline - now) / 1000)) : null;
  if (!Number.isFinite(ceiling)) return { left, waitLeft: null, extendable: true, ceilingSecs: null };
  const waitLeft = Math.max(0, Math.round((ceiling - now) / 1000));
  // A second of slack: both ends are stamped by agentd to the second.
  const extendable = !Number.isFinite(deadline) || ceiling - deadline > 1000;
  const created = Date.parse(request?.created_at || '');
  const ceilingSecs = Number.isFinite(created) ? Math.round((ceiling - created) / 1000) : null;
  return { left, waitLeft, extendable, ceilingSecs };
}

// ago is how long ago a moment was, short: "now", "20s ago", "3 min ago",
// "2 h ago". Empty for a moment it cannot read.
export function ago(at, now) {
  const then = Date.parse(at || '');
  if (!Number.isFinite(then)) return '';
  const secs = Math.max(0, Math.round((now - then) / 1000));
  if (secs < 5) return 'now';
  if (secs < 60) return `${secs}s ago`;
  if (secs < 3600) return `${Math.floor(secs / 60)} min ago`;
  return `${Math.floor(secs / 3600)} h ago`;
}

// waitWords is how long an agent asked to wait, in words ("2 min", "1 h
// 30 min", "45 s").
export function waitWords(secs) {
  if (!(secs > 0)) return '';
  const h = Math.floor(secs / 3600);
  const m = Math.floor((secs % 3600) / 60);
  const s = secs % 60;
  const parts = [];
  if (h) parts.push(`${h} h`);
  if (m) parts.push(`${m} min`);
  if (s && !h) parts.push(`${s} s`);
  return parts.join(' ');
}

// approvalAsk is what an access request asks for, as plain data for its card
// and its reader: { plan, slugs, meta, why, title }. meta says how much
// ("for 15 min of sudo", "once": it follows "asks"), why is the agent's reason or, for one command,
// what the command is, and title names it in words ("asks for 3
// permissions"). Agent text, rendered as text.
export function approvalAsk(request) {
  const summary = approvalSummary(request);
  const plan = summary.kind === 'plan';
  const details = plan ? planDetails(request) : null;
  const slugs = summary.slugs;
  const meta = plan ? (details.ok ? `for ${details.duration} of sudo` : 'for sudo') : 'once';
  const fields = plan ? null : requestFields(request?.body);
  const why = plan
    ? (details.ok ? details.reason : '')
    : (fields ? fields.map(([key, value]) => `${key}: ${value}`).join(' · ')
      : approvalFacts(request) || firstLine(request?.body) || (request?.path ? `${request.method ? `${request.method} ` : ''}${request.path}` : ''));
  const title = slugs.length === 1 ? `asks for ${slugs[0]}` : `asks for ${slugs.length || 'some'} permissions`;
  return { plan, slugs, meta, why: why || '', title, fields, duration: details?.ok ? details.duration : '' };
}

// approvalFacts is what the daemon says that approving does, on one line: which permission,
// who gets it, and the rest. '' when the request has only its own text.
export function approvalFacts(request) {
  return approvalFactLines(request).join(' · ');
}

// approvalFactLines is the same as the lines that agentd wrote (popup_rights.go).
export function approvalFactLines(request) {
  if (request?.body_label !== 'What approving does') return [];
  const [facts] = String(request.body || '').split('\n\nRequest:\n');
  return facts.split('\n').map((line) => line.trim()).filter(Boolean);
}

// requestFields reads a one-off request's body as labelled fields when it is
// a flat JSON object (the request a gated command sent, such as {"name":
// "sudo-mobile","owner":"lead"}): [["name", "sudo-mobile"], ["owner",
// "lead"]], with a list of plain values joined by commas. null for any other
// shape (plain text, nested objects, nothing), which is then shown as it is.
// Empty values are left out. Agent text, rendered as text.
export function requestFields(body) {
  let value;
  try {
    value = JSON.parse(String(body || ''));
  } catch {
    return null;
  }
  if (!value || typeof value !== 'object' || Array.isArray(value)) return null;
  const plain = (v) => ['string', 'number', 'boolean'].includes(typeof v);
  const out = [];
  for (const [key, v] of Object.entries(value)) {
    if (v === null || v === '' || (Array.isArray(v) && v.length === 0)) continue;
    if (plain(v)) out.push([key, String(v)]);
    else if (Array.isArray(v) && v.every(plain)) out.push([key, v.map(String).join(', ')]);
    else return null;
  }
  return out.length ? out : null;
}

// goDuration turns a Go duration ("30m0s", "1h30m0s", "45s") into words
// ("30 min", "1 h 30 min", "45 s"); anything else comes back as it is.
export function goDuration(text) {
  const match = String(text || '').match(/^(?:(\d+)h)?(?:(\d+)m)?(?:(\d+(?:\.\d+)?)s)?$/);
  if (!match || !text) return String(text || '');
  const [, hours, minutes, seconds] = match.map((part, i) => (i ? Number(part || 0) : part));
  const parts = [];
  if (hours) parts.push(`${hours} h`);
  if (minutes) parts.push(`${minutes} min`);
  if (seconds && !hours) parts.push(`${seconds} s`);
  return parts.join(' ') || '0 s';
}

// CARD_OPTIONS is how many of a decision's options its card shows as buttons;
// the rest, the note and Dismiss are behind ⋯.
export const CARD_OPTIONS = 2;

// cardOptions picks the options a decision card shows, in their order, as
// { choice (1-based), label, recommended }: the recommended one always, then
// the first others up to CARD_OPTIONS.
export function cardOptions(decision) {
  const all = (decision?.options || []).map((label, i) => ({ choice: i + 1, label, recommended: i + 1 === decision.recommended }));
  const picked = new Set(all.filter((o) => o.recommended).map((o) => o.choice));
  for (const option of all) {
    if (picked.size >= CARD_OPTIONS) break;
    picked.add(option.choice);
  }
  return all.filter((o) => picked.has(o.choice));
}

// countdown is seconds left as m:ss, or past an hour as 2h 05m.
export function countdown(seconds) {
  if (seconds >= 3600) return `${Math.floor(seconds / 3600)}h ${String(Math.floor((seconds % 3600) / 60)).padStart(2, '0')}m`;
  return `${Math.floor(seconds / 60)}:${String(seconds % 60).padStart(2, '0')}`;
}
