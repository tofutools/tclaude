// git-programs.js -- hooks and filters that a repository names run only once the
// operator allows exactly their content. Three parts share the dialog:
//
//   GitLeftOut       the line "… won't run: post-checkout" with Look and allow
//   GitProgramDialog what one is, in full, with what changed, and Allow
//   GitProgramList   Config: what is allowed, with Take back, and what waits
//
// Names and contents come from the repository, so they are only ever shown as
// text, with everything that has no shape of its own made visible.

import { h } from 'preact';
import { useCallback, useEffect, useRef, useState } from 'preact/hooks';
import htm from 'htm';
import { Button, Switch } from './ui-components.js';
import { Dialog } from './ui-dialog.js';
import { shellConfirm } from './shell-state.js';
import { lineDiff } from './line-diff.js';

const html = htm.bind(h);
const ROOT = '/api/git-programs';
// lineDiff's table is lines times lines.
const DIFF_CELLS = 1_000_000;
const NAMES_SHOWN = 4;

async function call(fetchImpl, path, options = {}) {
  const response = await fetchImpl(path, { credentials: 'same-origin', ...options });
  const data = await response.json().catch(() => ({}));
  if (!response.ok) throw new Error(data.error || `HTTP ${response.status}`);
  return data;
}

// Control and format characters, direction marks, odd spaces, and what has no
// glyph or strikes through another. A tab and a line's end keep their usual look.
const HIDDEN = /(?:(?![\n\t ])[\p{Cc}\p{Cf}\p{Co}\p{Cn}\p{Cs}\p{Z}\p{Me}\p{Default_Ignorable_Code_Point}\u2800\u0334-\u0338\u20d0-\u20f0])+/gu;

// visibleParts splits text into { text } and { mark }, the names of characters
// that would not be seen or would change how the rest is read.
export function visibleParts(value) {
  const text = String(value ?? '');
  const parts = [];
  let at = 0;
  for (const match of text.matchAll(HIDDEN)) {
    if (match.index > at) parts.push({ text: text.slice(at, match.index) });
    parts.push({ mark: [...match[0]].map((c) => `U+${c.codePointAt(0).toString(16).toUpperCase().padStart(4, '0')}`).join(' ') });
    at = match.index + match[0].length;
  }
  if (at < text.length) parts.push({ text: text.slice(at) });
  return parts;
}

export const visibleText = (value) => visibleParts(value).map((part) => part.text ?? `[${part.mark}]`).join('');

// The order on screen is the order in the text, also with letters that are
// written from right to left: they would move what stands beside them.
function Visible({ value }) {
  return html`<bdo dir="ltr">${visibleParts(value).map((part, i) => (part.mark
    ? html`<span key=${i} class="git-program-mark" title="A character that isn't seen">${part.mark}</span>`
    : part.text))}</bdo>`;
}

const NAME_SHOWN = 80;
const shortName = (name) => (name.length > NAME_SHOWN ? `${name.slice(0, NAME_SHOWN)}…` : name);

// ownEnter keeps Enter from the dialog around, which may close on it.
const ownEnter = (event) => { if (event.key === 'Enter' && !event.ctrlKey && !event.metaKey) event.stopPropagation(); };

// The repository as its folder: its programs are kept by its git folder.
const folderOf = (repo) => String(repo ?? '').replace(/(.)\/\.git$/, '$1');

const KINDS = { hook: 'hook', filter: 'filter', ssh_command: 'SSH command', lfs: 'LFS setting' };
const kindOf = (kind) => KINDS[kind] || 'program';

// A hook's name begins with its event. One that git's configuration names (git 2.54 and newer) has
// its key after it, "post-checkout hook.tidy.command", and a command as its content.
const isConfigured = (program) => program.kind === 'hook' && program.name.includes(' ');

function when(program) {
  if (program.kind === 'hook') {
    const event = program.name.split(' ')[0];
    if (event === 'post-checkout') return 'each time tclaude makes a worktree of this repository or switches its branch';
    if (event === 'post-merge') return 'each time tclaude pulls this repository';
  }
  if (program.kind === 'filter') return 'each time tclaude checks out files of this repository, a new worktree included';
  if (program.kind === 'ssh_command') return 'each time tclaude fetches or pulls this repository';
  if (program.kind === 'lfs') return 'each time tclaude fetches large files of this repository';
  return 'when tclaude runs git in this repository';
}

// oneEach joins the lines of one filter, filter.x.smudge and filter.x.clean: git uses both, so it's one
// thing to allow. Each has its programs' ids to look at, and why it can't be allowed, or ''. A line that
// waits alone keeps its own name.
export function oneEach(programs) {
  const found = new Map();
  for (const [i, program] of programs.entries()) {
    const filter = program.kind === 'filter' && String(program.name).match(/^(.*)\.(?:smudge|clean)$/s)?.[1];
    const key = filter ? JSON.stringify([program.repo, filter]) : i;
    const one = found.get(key);
    // The newest comes first. Earlier content of a line that is there already stands alone.
    if (one?.programs.some((other) => other.name === program.name)) found.set(i, { ...program, programs: [program] });
    else if (one) { one.programs.push(program); one.name = filter; } else found.set(key, { ...program, programs: [program] });
  }
  return [...found.values()].map((one) => ({
    ...one,
    changed: one.programs.some((program) => program.changed),
    refused: one.programs.map(refusedFor).find(Boolean) || '',
    ids: one.programs.every((program) => program.id) ? one.programs.map((program) => program.id) : [],
  }));
}

// leftOutSummary counts by kind: "2 hooks and 1 filter".
export function leftOutSummary(notes) {
  const count = new Map();
  for (const note of notes) count.set(kindOf(note.kind), (count.get(kindOf(note.kind)) || 0) + 1);
  const parts = [...count].map(([kind, n]) => `${n} ${kind}${n === 1 ? '' : 's'}`);
  return parts.length < 2 ? parts.join('') : `${parts.slice(0, -1).join(', ')} and ${parts.at(-1)}`;
}

// GitLeftOut says what was, or will be, left out. where ends the sentence
// ("in the new worktree"); done is for what has already happened.
// allowed are the ids that were allowed since notes was read.
export function GitLeftOut({ notes: all, allowed = [], where = '', done = false, onAllowed = null, fetchImpl = globalThis.fetch }) {
  // The dialog keeps the ids it was opened with, while the line loses what is allowed.
  const [open, setOpen] = useState(null);
  const notes = oneEach((all || []).filter((note) => !allowed.includes(note.id)));
  if (!notes.length && !open) return null;
  const look = notes.filter((note) => note.ids.length);
  const never = notes.filter((note) => note.refused);
  const can = notes.filter((note) => !note.refused);
  const list = (some) => html`${some.slice(0, NAMES_SHOWN).map((note, i) => html`<span key=${i}>${i > 0 && ', '}<code><${Visible} value=${shortName(note.name)} /></code>${note.changed && ' (changed)'}</span>`)}${some.length > NAMES_SHOWN && `, and ${some.length - NAMES_SHOWN} more`}.`;
  const reasons = [...new Set(never.map((note) => note.refused))];
  return html`<div class="git-left-out" onKeyDown=${ownEnter}>
    ${can.length > 0 && html`<span>${done ? `Left out: ${leftOutSummary(can)} of this repository${where && ` ${where}`}` : `${leftOutSummary(can)} of this repository won't run${where && ` ${where}`} until you allow ${can.length === 1 ? 'it' : 'them'}`}: ${list(can)}</span>`}
    ${never.length > 0 && html`<span>${can.length > 0 && ' '}${done ? `Left out: ${leftOutSummary(never)} of this repository that can't be allowed` : `${leftOutSummary(never)} of this repository won't run${where && ` ${where}`} and can't be allowed`}: ${list(never)} ${reasons.map((why) => REFUSED[why]).join(' ')}</span>`}
    ${look.length > 0 && html` <${Button} size="sm" onClick=${() => setOpen(look.map((note) => note.ids))}>${can.length > 0 ? 'Look and allow' : 'Look'}<//>`}
    ${!done && notes.length > 0 && html` <span class="ui-hint">You can start without ${notes.length === 1 ? 'it' : 'them'}.</span>`}
    ${open && html`<${GitProgramDialog} ids=${open} fetchImpl=${fetchImpl} onAllowed=${onAllowed} onClose=${() => setOpen(null)} />`}
  </div>`;
}

// GitFailed says which allowed ones ran and failed. done: what they were run for is done all the same.
// output is there only for this machine's operator.
export function GitFailed({ failed, done = true }) {
  if (!failed?.length) return null;
  const line = (one) => html`The ${kindOf(one.kind)} <code><${Visible} value=${shortName(one.name)} /></code> ${one.exit_code >= 0 ? `failed with exit code ${one.exit_code}` : 'did not run to its end'}.${done ? ' The rest is done.' : ''}`;
  return html`<div class="git-left-out" role="alert" onKeyDown=${ownEnter}>${failed.map((one, i) => (one.output
    ? html`<details key=${i}><summary>${line(one)}</summary><pre class="git-program-content"><${Visible} value=${one.output} /></pre></details>`
    : html`<div key=${i}>${line(one)}</div>`))}</div>`;
}

// gitTroubleText says in a notice what went wrong when worktrees were made: allowed hooks and filters
// that failed, with the end of what they printed, and Git LFS files that couldn't be fetched. What was
// left out isn't trouble: the form has said it, and Config lists it. For a linked machine the form
// can't, so its number is said here. '' when all went well.
export function gitTroubleText(...outcomes) {
  const said = new Set();
  for (const outcome of outcomes) {
    for (const one of outcome?.git_failed || []) {
      const printed = visibleText(String(one.output || '').trim().split('\n').slice(-3).join(' / '));
      said.add(`The ${kindOf(one.kind)} ${visibleText(shortName(one.name))} ${one.exit_code >= 0 ? `failed with exit code ${one.exit_code}` : 'did not run to its end'}; the worktree is there all the same.${printed && ` It said: ${printed.slice(-300)}`}`);
    }
    if (outcome?.git_lfs_missing) said.add(`Git LFS files couldn't be fetched, so the worktree has placeholders in their place.${outcome.git_lfs_missing_why ? ` ${visibleText(outcome.git_lfs_missing_why).slice(0, 300)}` : ''}`);
  }
  const elsewhere = outcomes.reduce((n, outcome) => n + (outcome?.git_left_out_count || 0), 0);
  if (elsewhere) said.add(`${elsewhere} of the repository's hooks and filters did not run: only the operator of that machine can allow them.`);
  return [...said].join(' ');
}

function Content({ now, before, label }) {
  const [whole, setWhole] = useState(false);
  const count = (text) => text.replace(/\n$/, '').split('\n').length;
  const lines = count(now);
  const changed = before != null && before !== now;
  const diffable = changed && lines * count(before) <= DIFF_CELLS;
  const sign = { add: '+', del: '-', ctx: ' ' };
  return html`<div class="git-program-part">
    <header><strong>${label}</strong><span>${lines === 1 ? '1 line' : `${lines} lines`}</span>
      ${diffable && html`<${Button} size="sm" onClick=${() => setWhole(!whole)}>${whole ? 'Show what changed' : 'Show only the new text'}<//>`}</header>
    ${changed && !diffable && html`<p class="ui-hint">It changed since you allowed it, too much to show line by line. This is all of the new text.</p>`}
    <pre class="git-program-content config-diff" tabIndex="0" aria-label=${label}>${diffable && !whole
      ? lineDiff(before, now).map((line, i) => html`<span key=${i} class=${`dl ${line.t}`}>${sign[line.t]} <${Visible} value=${line.s} /></span>`)
      : html`<${Visible} value=${now} />`}</pre>
  </div>`;
}

const REFUSED = {
  too_long: "It's longer than 64 KiB, so it can't be shown in full and can't be allowed.",
  binary: "It isn't text, so it can't be shown and can't be allowed.",
  name_in_command: "It puts the file's name into a command. Put it into a script and give that %f as an argument.", // gitallow.NameInCommandText
  lfs: 'tclaude fetches Git LFS files itself and runs no other program for it.',
};
// refusedFor is why a note can't be allowed, or ''. Those that are never asked about have no id.
const refusedFor = (note) => note.refused || ['too_long', 'binary', 'name_in_command'].find((why) => note[why]) || (note.kind === 'lfs' && !note.id ? 'lfs' : '');

// ids has one entry for each question: a program's id, or those of one filter's lines.
export function GitProgramDialog({ ids, onClose, onAllowed = null, fetchImpl = globalThis.fetch }) {
  const [at, setAt] = useState(0);
  const [loaded, setLoaded] = useState(null);
  const [allowed, setAllowed] = useState(new Set());
  const [error, setError] = useState('');
  const [busy, setBusy] = useState(false);
  const key = [ids[at]].flat().join(' ');
  const programs = loaded?.key === key ? loaded.programs : null;
  useEffect(() => {
    let current = true;
    setLoaded(null); setError('');
    Promise.all(key.split(' ').map((id) => call(fetchImpl, `${ROOT}/${encodeURIComponent(id)}`)))
      .then((all) => { if (current) setLoaded({ key, programs: all }); }, (e) => { if (current) setError(e.message); });
    return () => { current = false; };
  }, [key, fetchImpl]);
  const program = programs && oneEach(programs)[0];
  const waits = (one) => !one.allowed_at && !allowed.has(one.id);
  const isAllowed = !!programs && !programs.some(waits);
  const allow = async () => {
    setBusy(true); setError('');
    try {
      for (const one of programs.filter(waits)) {
        await call(fetchImpl, `${ROOT}/${encodeURIComponent(one.id)}/allow`, {
          method: 'POST', headers: { 'Content-Type': 'application/json' },
          body: JSON.stringify({ fingerprint: one.fingerprint }),
        });
        setAllowed((before) => new Set(before).add(one.id));
      }
      for (const one of programs) onAllowed?.(one.id); // the next one only by Next: a second click must not allow what wasn't looked at
    } catch (e) { setError(e.message); } finally { setBusy(false); }
  };
  const command = program && (program.kind !== 'hook' || isConfigured(program));
  const hidden = command && programs.some((one) => !one.now.file); // a command line, and it isn't sure which file it runs
  const callsMore = [...new Set((programs || []).flatMap((one) => one.calls_more || []))];
  const origins = [...new Set((programs || []).map((one) => one.origin).filter(Boolean))];
  const label = (one) => (!command ? 'Content' : programs.length < 2 ? 'Setting' : html`Setting <${Visible} value=${one.name.split('.').at(-1)} />`);
  return html`<${Dialog} id="git-program-modal" dialogClass="cron-create-modal git-program-modal" onClose=${onClose} busy=${busy}
    title=${program ? html`Allow this ${kindOf(program.kind)}?` : 'Hooks and filters'} error=${error}
    cancel=${isAllowed || program?.refused ? 'Close' : 'Not now'}
    footerStart=${ids.length > 1 && html`<${Button} disabled=${busy || at === 0} onClick=${() => setAt(at - 1)}>Previous<//>
      <${Button} disabled=${busy || at + 1 >= ids.length} onClick=${() => setAt(at + 1)}>Next<//><span class="git-program-count" role="status">${at + 1} of ${ids.length}</span>`}
    footer=${program && !program.refused && html`<${Button} variant="primary" disabled=${busy || isAllowed} onClick=${allow}>${isAllowed ? 'Allowed' : 'Allow this content'}<//>`}>
    ${!program && !error && html`<p role="status">Loading…</p>`}
    ${program && html`
      <dl class="git-program-facts">
        <dt>${kindOf(program.kind)}</dt><dd><code><${Visible} value=${program.name} /></code></dd>
        <dt>Repository</dt><dd><${Visible} value=${folderOf(program.repo)} /></dd>
        ${origins.map((origin) => html`<dt key=${`t${origin}`}>Found in</dt><dd key=${origin}><${Visible} value=${origin} /></dd>`)}
      </dl>
      ${programs.length > 1 && html`<p>Git uses both lines of this filter, so it runs only when both are allowed. You allow them together.</p>`}
      <p>${programs.some((one) => one.before && !one.allowed_at) && html`You allowed it before, and <strong>it has changed since</strong>. `}If you allow it, it runs <strong>outside the sandbox, with your rights</strong>, ${when(program)}. What it calls runs too, also this repository's other hooks, scripts and filters. Only exactly this content: when it changes, it's off again and waits for you.</p>
      ${program.refused ? html`<p class="git-program-warn" role="note">${REFUSED[program.refused] || "It can't be allowed."}</p>`
        : html`${(hidden || callsMore.length > 0) && html`<div class="git-program-warn" role="note">
            <p>${hidden ? "It may run files of this repository that aren't shown here. They can change without a new question."
              : "It seems to use something else, which can change without a new question. It runs from a copy in another folder, so it may not find files beside it."}</p>
            ${callsMore.length > 0 && html`<ul>${callsMore.map((name) => html`<li key=${name}><code><${Visible} value=${name} /></code></li>`)}</ul>`}</div>`}
          ${programs.map((one) => html`<${Content} key=${`${one.id}-c`} label=${label(one)} now=${one.now.content} before=${one.before?.content} />
          ${one.now.file && html`<${Content} key=${`${one.id}-f`} label=${html`Script <${Visible} value=${one.now.file} />`} now=${one.now.file_content || ''} before=${one.before && (one.before.file_content || '')} />`}`)}`}
    `}
  </${Dialog}>`;
}

// allowedLabel says when; the fingerprint only where it tells two contents of one hook apart.
const sameProgram = (a, b) => a.id !== b.id && a.repo === b.repo && a.kind === b.kind && a.name === b.name;
const allowedLabel = (program, all) => `allowed ${new Date(program.allowed_at).toLocaleString([], { dateStyle: 'medium', timeStyle: 'short' })}${
  all.some((other) => sameProgram(other, program)) ? `, version ${(program.fingerprint || '').slice(0, 8)}` : ''}`;

export function GitProgramList({ fetchImpl = globalThis.fetch, confirm = shellConfirm }) {
  const [list, setList] = useState(null);
  const [error, setError] = useState('');
  const [busy, setBusy] = useState(false);
  const [open, setOpen] = useState(null);
  const mounted = useRef(true);
  useEffect(() => () => { mounted.current = false; }, []);
  const refresh = useCallback(async () => {
    try {
      const data = await call(fetchImpl, ROOT);
      if (mounted.current) setList({ withoutAsking: data.without_asking === true, allowed: data.allowed || [], waiting: data.waiting || [] });
    } catch (e) { if (mounted.current) setError(e.message); }
  }, [fetchImpl]);
  useEffect(() => { void refresh(); }, [refresh]);
  const takeBack = async (program) => {
    if (!await confirm({
      title: `Take back this ${kindOf(program.kind)}?`,
      body: `${visibleText(shortName(program.name))} of ${visibleText(folderOf(program.repo))} (${allowedLabel(program, list.allowed)}) won't run any more with this content, from the next time on. It waits for you again when tclaude comes across it.${
        list.allowed.some((other) => sameProgram(other, program))
          ? ' Other content of it that you allowed stays allowed.' : ''}`,
      okLabel: 'Take back',
    })) return;
    setBusy(true); setError('');
    try { await call(fetchImpl, `${ROOT}/${encodeURIComponent(program.id)}`, { method: 'DELETE' }); } catch (e) { if (mounted.current) setError(e.message); }
    await refresh();
    if (mounted.current) setBusy(false);
  };
  const setWithoutAsking = async (on) => {
    setBusy(true); setError('');
    try {
      if (!on || await confirm({
        title: "Run repositories' hooks and filters without asking?",
        body: "Hooks, filters and SSH commands of every repository then run outside the sandbox, with your rights, whoever wrote them, and git puts the names of files into their commands as they are. An agent that can write in a repository can write them too. That suits you if your agents run without a sandbox anyway.",
        okLabel: 'Run without asking',
      })) {
        await call(fetchImpl, `${ROOT}/without-asking`, { method: 'PUT', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ on }) });
      }
    } catch (e) { if (mounted.current) setError(e.message); }
    await refresh(); // the switch shows what holds
    if (mounted.current) setBusy(false);
  };
  const rows = (programs, action) => html`<ul class="git-program-list">${programs.map((program) => html`<li key=${program.id}>
    <div><strong><${Visible} value=${program.name} /></strong> <span class="ui-hint">${kindOf(program.kind)}${program.changed && ', changed since you allowed it'}${program.refused && ", can't be allowed"}${action && `, ${allowedLabel(program, programs)}`}</span><small><${Visible} value=${folderOf(program.repo)} /></small></div>
    <div class="git-program-actions"><${Button} size="sm" onClick=${() => setOpen(program.ids || program.id)}>${action || program.refused ? 'Look' : 'Look and allow'}<//>
      ${action && html`<${Button} size="sm" disabled=${busy} onClick=${() => takeBack(program)}>Take back<//>`}</div>
  </li>`)}</ul>`;
  return html`<div class="git-programs">
    ${error && html`<div class="ui-error" role="alert">${error}</div>`}
    ${list && html`
      <label class="git-program-switch"><${Switch} checked=${list.withoutAsking} disabled=${busy} onChange=${(event) => {
        event.stopPropagation(); // it holds at once: not one of the form's unsaved changes
        const on = event.currentTarget.checked;
        event.currentTarget.checked = list.withoutAsking; // until it holds
        void setWithoutAsking(on);
      }} /> Run repositories' hooks and filters without asking</label>
      <p class="ui-hint">${list.withoutAsking ? 'On: nothing is left out. What you allowed counts again once this is off.' : 'Off: a hook, filter or SSH command of a repository runs only once you allow it.'}</p>
      ${!list.withoutAsking && list.waiting.length > 0 && html`<h4>Waiting for you</h4>${rows(oneEach(list.waiting), false)}`}
      <div class=${list.withoutAsking ? 'git-program-idle' : ''}><h4>Allowed</h4>${list.allowed.some((program) => program.kind === 'filter' && program.name.endsWith('.clean')) && html`<p class="ui-hint">A filter runs only while both of its lines, smudge and clean, are allowed.</p>`}${list.allowed.length ? rows(list.allowed, true) : html`<p class="ui-hint">None.</p>`}</div>`}
    ${open && html`<${GitProgramDialog} ids=${[open]} fetchImpl=${fetchImpl} onAllowed=${refresh} onClose=${() => setOpen(null)} />`}
  </div>`;
}

// NewWorktreeLeftOut is the line under the settings of a new worktree: what
// making it in repo (this machine's folder, or '') would leave out. It holds
// nothing up, and says nothing when it can't tell.
// Another node's repository is its own operator's to allow: pass '' there.
export function NewWorktreeLeftOut({ repo, fetchImpl = globalThis.fetch }) {
  const [found, setFound] = useState({ repo: '', notes: [] });
  const [allowed, setAllowed] = useState([]);
  useEffect(() => {
    if (!repo) return undefined;
    const controller = new AbortController();
    call(fetchImpl, `${ROOT}/worktree?repo=${encodeURIComponent(repo)}`, { signal: controller.signal })
      .then((data) => setFound({ repo, notes: data.git_left_out || [] }), () => {});
    return () => controller.abort();
  }, [repo, fetchImpl]);
  if (!repo || found.repo !== repo) return null;
  return html`<${GitLeftOut} key=${repo} notes=${found.notes} allowed=${allowed} where="in the new worktree" fetchImpl=${fetchImpl}
    onAllowed=${(id) => setAllowed((before) => [...before, id])} />`;
}
