import { h } from 'preact';
import { useEffect, useRef, useState } from 'preact/hooks';
import htm from 'htm';
import { Button, Select } from './ui-components.js';
import { useGuardedOverlayClose } from './management-overlay.js';
import { Dialog } from './ui-dialog.js';
import { exportChecklistSteps, fmtBytes } from './export-progress.js';
import { relTime, shortId } from './helpers.js';

const html = htm.bind(h);

const EXPORT_PRESETS = Object.freeze({
  summary:
    'Produce a concise, shareable summary of this conversation as a single ' +
    'Markdown file. Lead with the key findings / outcomes, then the supporting ' +
    'detail. Write for someone who was not here: spell out the context and avoid ' +
    'internal shorthand. Keep it self-contained.',
  detailed:
    'Produce a thorough, well-structured report of this conversation as Markdown ' +
    '(split into several files if that reads better — they will be zipped). ' +
    'Cover background, what was done, findings, supporting evidence / links, and ' +
    'next steps. Write for an outside reader who needs the full picture.',
  custom: '',
});

function Words({ plain, wizard }) {
  return html`<span class="theme-copy-regular">${plain}</span><span class="theme-copy-wizard">${wizard}</span>`;
}

function errorMessage(error) { return error?.message || String(error); }

export function PresetCloneDialog({ descriptor, actions, confirmDiscard }) {
  const { requestClose, registerClose } = useGuardedOverlayClose();
  const suggested = `${descriptor.source.name}-copy`;
  const [name, setName] = useState(suggested);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState('');
  const submitGuard = useRef(false);
  const submit = async () => {
    if (submitGuard.current) return;
    submitGuard.current = true;
    setError('');
    setBusy(true);
    try {
      await actions.clonePreset({
        source: descriptor.source,
        create: descriptor.create,
        name,
      }, descriptor);
    } catch (cause) { setError(errorMessage(cause)); }
    finally {
      submitGuard.current = false;
      setBusy(false);
    }
  };
  return html`
    <${Dialog}
      id="clone-modal"
      labelledby="clone-modal-title"
      onClose=${() => actions.close(descriptor)}
      dirty=${name !== suggested}
      blocked=${busy}
      confirmDiscard=${confirmDiscard}
      guard=${{ requestClose, registerClose }}
    >
      <h3 id="clone-modal-title"><${Words}
        plain=${`Clone ${descriptor.presetKind}: ${descriptor.source.name}`}
        wizard=${`Mirror ${descriptor.kindWizard}: ${descriptor.source.name}`}
      /></h3>
      <div class="modal-meta" id="clone-modal-blurb"><${Words}
        plain="A full copy under a new name — every setting is carried over; unique aliases stay with the original."
        wizard="An identical twin under a new name — every rune is carried over; unique true names stay with the original."
      /></div>
      <label class="cron-create-row">
        <span class="cron-create-label">New name</span>
        <input
          id="clone-modal-name"
          type="text"
          value=${name}
          placeholder="kebab-or-snake-case label for the copy"
          autocomplete="off"
          spellcheck="false"
          data-select-on-focus
          onInput=${(event) => setName(event.currentTarget.value)}
          onKeyDown=${(event) => {
            if (event.key !== 'Enter' || event.isComposing) return;
            event.preventDefault();
            void submit();
          }}
        />
      </label>
      <div class="cron-create-error ui-error-box" id="clone-modal-error" role="alert">${error}</div>
      <div class="modal-buttons">
        <${Button} id="clone-modal-cancel" disabled=${busy} onClick=${() => { void requestClose(); }}>Cancel</${Button}>
        <span class="spacer"></span>
        <${Button} variant="primary" id="clone-modal-submit" disabled=${busy} onClick=${submit}>
          <${Words} plain=${busy ? 'Creating…' : 'Create copy'} wizard=${busy ? 'Mirroring…' : 'Mirror it'}/>
        </${Button}>
      </div>
    </${Dialog}>
  `;
}

function ExportChecklist({ status, failedAt }) {
  return html`<div class="export-checklist">
    ${exportChecklistSteps(status, failedAt).map((step) => html`
      <div key=${step.key} class=${`export-step ${step.state}`}>
        ${step.state === 'active'
          ? html`<span class="export-spinner" style=${`animation-delay:-${Date.now() % 800}ms`} aria-hidden="true"></span>`
          : html`<span class="export-step-icon" aria-hidden="true">${step.icon}</span>`}
        <span class="export-step-label">${step.label}</span>
      </div>
    `)}
  </div>`;
}

function ExportHistory({ jobs, actions, conv, refreshHistory }) {
  if (!jobs.length) return null;
  const mutate = async (operation) => {
    try { await operation(); } catch (_) { /* history controls remain best-effort */ }
    refreshHistory();
  };
  return html`
    <div id="export-agent-history" class="export-history">
      <div class="export-history-head">
        <span class="ui-eyebrow export-history-title">Previous exports</span>
        <${Button} size="sm" variant="ghost danger"
          id="export-agent-clear"
          class="export-history-clear"
          title="Delete every saved export for this agent"
          onClick=${() => mutate(() => actions.clearExports(conv))}
        >Clear all<//>
      </div>
      <div id="export-agent-history-list" class="export-history-list">
        ${jobs.map((job) => {
          const name = job.title || job.artifact_name;
          const when = job.created_at ? relTime(job.created_at) : '';
          const size = job.artifact_size ? ` · ${fmtBytes(job.artifact_size)}` : '';
          return html`
            <div key=${job.id} class="export-history-item">
              <div class="ehi-main">
                <div class="ehi-title">${name || html`<span class="ehi-sub">(${job.preset || 'untitled'})</span>`}</div>
                <div class="ehi-sub">${when}${size}</div>
              </div>
              <span class=${`ehi-status ${job.status || ''}`}>${job.status || ''}</span>
              ${job.ready && html`<${Button} size="sm" variant="ghost" icon=${true} data-export-act="download" title="Download this export" aria-label="Download this export" onClick=${() => actions.downloadExport(job.id)}>⤓<//>`}
              <${Button} size="sm" variant="ghost danger" icon=${true} class="ehi-del" data-export-act="delete" title="Delete this export" aria-label="Delete this export" onClick=${() => mutate(() => actions.deleteExport(job.id))}>🗑<//>
            </div>
          `;
        })}
      </div>
    </div>
  `;
}

export function AgentExportDialog({ descriptor, actions, confirmDiscard }) {
  const { requestClose, registerClose } = useGuardedOverlayClose();
  const [preset, setPreset] = useState('summary');
  const [title, setTitle] = useState('');
  const [instructions, setInstructions] = useState(EXPORT_PRESETS.summary);
  const [sameGroup, setSameGroup] = useState(false);
  const [phase, setPhase] = useState('form');
  const [jobID, setJobID] = useState(null);
  const [status, setStatus] = useState('cloning');
  const [lastActive, setLastActive] = useState('cloning');
  const [note, setNote] = useState({ plain: '', wizard: '' });
  const [error, setError] = useState('');
  const [history, setHistory] = useState([]);
  const [historyVersion, setHistoryVersion] = useState(0);
  const [submitting, setSubmitting] = useState(false);
  const submitGuard = useRef(false);
  const instructionsEdited = useRef(false);
  const requestController = useRef(null);
  const textareaRef = useRef(null);

  useEffect(() => {
    const timer = setTimeout(() => textareaRef.current?.focus(), 0);
    return () => clearTimeout(timer);
  }, []);
  useEffect(() => {
    const controller = new AbortController();
    actions.loadExportHistory(descriptor.conv, { signal: controller.signal }).then(
      setHistory,
      (cause) => { if (cause?.name !== 'AbortError') setHistory([]); },
    );
    return () => controller.abort();
  }, [descriptor.conv, historyVersion]);
  useEffect(() => {
    if (!jobID || phase !== 'working') return undefined;
    return actions.watchExport(jobID, {
      onStatus(next) {
        setStatus(next);
        if (next !== 'ready' && next !== 'failed') setLastActive(next);
      },
      onReady(job) {
        setStatus('ready');
        setPhase('ready');
        const name = job.artifact_name || 'export';
        const readyNote = `Downloaded ${name}. Use “Download again” if your browser blocked it.`;
        setNote({ plain: readyNote, wizard: readyNote });
        actions.downloadExport(jobID);
        actions.exportReady(descriptor.label || shortId(descriptor.conv));
        setHistoryVersion((value) => value + 1);
      },
      onFailed(job) {
        setStatus('failed');
        setPhase('failed');
        setNote(job.error
          ? { plain: `⚠️ ${job.error}`, wizard: `⚠️ ${job.error}` }
          : {
              plain: '⚠️ the agent did not deliver an export',
              wizard: '⚠️ the hero did not deliver its scroll',
            });
      },
      onSlow() {
        setNote({
          plain: 'Still working — the agent may be busy with another task. Keep this open to download automatically when it lands.',
          wizard: 'Still inscribing — the hero may be occupied with another quest. Keep this open and the scroll will appear when ready.',
        });
      },
    });
  }, [jobID, phase]);
  useEffect(() => () => requestController.current?.abort(), []);

  const dirty = phase === 'form' && (
    preset !== 'summary' || title !== '' || instructions !== EXPORT_PRESETS.summary || sameGroup
  );
  const close = () => {
    requestController.current?.abort();
    if (phase === 'working') actions.exportStillRunning();
    actions.close(descriptor);
  };
  const submit = async () => {
    if (submitGuard.current || phase !== 'form') return;
    submitGuard.current = true;
    setError('');
    setSubmitting(true);
    const controller = new AbortController();
    requestController.current = controller;
    try {
      const job = await actions.startExport({
        conv: descriptor.conv, preset, title, instructions, sameGroup,
        signal: controller.signal,
      });
      setJobID(job.id);
      setStatus('cloning');
      setLastActive('cloning');
      setNote({ plain: '', wizard: '' });
      setPhase('working');
    } catch (cause) {
      if (cause?.name !== 'AbortError') setError(errorMessage(cause));
    } finally {
      submitGuard.current = false;
      requestController.current = null;
      setSubmitting(false);
    }
  };
  const retry = () => {
    setJobID(null);
    setStatus('cloning');
    setLastActive('cloning');
    setNote({ plain: '', wizard: '' });
    setError('');
    setPhase('form');
  };

  return html`
    <${Dialog}
      id="export-agent-modal"
      onClose=${close}
      onSubmitHotkey=${submit}
      dirty=${dirty}
      blocked=${submitting}
      confirmDiscard=${confirmDiscard}
      guard=${{ requestClose, registerClose }} title=${html`<${Words} plain="Export conversation" wizard="Inscribe conversation scroll"/>`}>
      <div class="modal-meta" id="export-agent-meta">target: ${descriptor.label || shortId(descriptor.conv)}</div>
      ${phase === 'form' ? html`
        <div id="export-agent-form">
          <p class="export-intro"><${Words}
            plain="Ask this agent to consolidate a shareable export of the conversation — a summary or report for others to read. It runs on an isolated clone of the conversation, so the live agent is never disturbed; the file downloads here when it's ready. Multiple files are zipped automatically."
            wizard="Ask this hero to inscribe a shareable account of its conversation. The work runs through an isolated mirror, so the live hero is never disturbed; the finished scroll appears here. Multiple scrolls are bundled automatically."
          /></p>
          <label class="cron-create-row">
            <span class="cron-create-label">Format</span>
            <${Select} id="export-agent-preset" value=${preset} onChange=${(event) => {
              const next = event.currentTarget.value;
              setPreset(next);
              if (!instructionsEdited.current || !instructions.trim()) {
                setInstructions(EXPORT_PRESETS[next] || '');
                instructionsEdited.current = false;
              }
            }}>
              <option value="summary">Summary report (Markdown)</option>
              <option value="detailed">Full detailed report</option>
              <option value="custom">Custom — see instructions</option>
            <//>
          </label>
          <label class="cron-create-row">
            <span class="cron-create-label">Title</span>
            <input id="export-agent-title-input" type="text" maxlength="200" value=${title} autocomplete="off" spellcheck="false" placeholder="optional — names the download, e.g. 'Auth research summary'" onInput=${(event) => setTitle(event.currentTarget.value)} />
          </label>
          <label class="cron-create-row">
            <span class="cron-create-label">Instructions</span>
            <textarea ref=${textareaRef} id="export-agent-instructions" rows="6" value=${instructions} spellcheck="false" placeholder="How should the agent produce the export? Audience, focus, what to include or leave out, format. Leave blank to let the agent decide." onInput=${(event) => { instructionsEdited.current = true; setInstructions(event.currentTarget.value); }}></textarea>
          </label>
          <label class="export-same-group" title="The export runs on an isolated clone of this conversation so the live agent is never disturbed. By default the clone is standalone. Check this to put the clone in the same group(s) as the original, so the summary writer can message peers if it needs to.">
            <input id="export-agent-same-group" type="checkbox" checked=${sameGroup} onChange=${(event) => setSameGroup(event.currentTarget.checked)} />
            <span><${Words}
              plain=${html`Clone into the same group <span class="export-same-group-hint ui-hint">— lets the summary writer message peers (default: isolated)</span>`}
              wizard=${html`Mirror into the same party <span class="export-same-group-hint ui-hint">— lets the scribe send missives to peers (default: isolated)</span>`}
            /></span>
          </label>
        </div>
      ` : html`
        <div id="export-agent-status" role="status" aria-live="polite" aria-atomic="true">
          <div id="export-agent-checklist"><${ExportChecklist} status=${status} failedAt=${lastActive}/></div>
          <div class="export-status-note" id="export-agent-status-note"><${Words} plain=${note.plain} wizard=${note.wizard}/></div>
        </div>
      `}
      <${ExportHistory} jobs=${history} actions=${actions} conv=${descriptor.conv} refreshHistory=${() => setHistoryVersion((value) => value + 1)} />
      <div class="cron-create-error ui-error-box" id="export-agent-error" role="alert">${error}</div>
      <div class="modal-buttons">
        <${Button} id="export-agent-cancel" disabled=${submitting} onClick=${() => { void requestClose(); }}>${phase === 'form' ? 'Cancel' : 'Close'}</${Button}>
        <span class="spacer"></span>
        ${phase === 'ready' && html`<${Button} variant="primary" id="export-agent-download" onClick=${() => actions.downloadExport(jobID)}>Download again</${Button}>`}
        ${phase === 'failed' && html`<${Button} variant="primary" id="export-agent-retry" onClick=${retry}>Retry</${Button}>`}
        ${phase === 'form' && html`<${Button} variant="primary" id="export-agent-submit" disabled=${submitting} onClick=${submit}>${submitting ? 'Requesting…' : 'Export'}</${Button}>`}
      </div>
    </${Dialog}>
  `;
}

export function TerminalDirectoryDialog({ descriptor, actions, confirmDiscard }) {
  const choose = (value) => actions.finishChoice(descriptor, value);
  return html`
    <${Dialog}
      id="term-modal"
      dialogClass="modal"
      onClose=${() => choose(null)}
      confirmDiscard=${confirmDiscard} title=${html`<span class="term-title-regular">Open a terminal</span><span class="term-title-wizard">🔮 Open a scrying portal</span>`}>
      <p><${Words}
        plain=${html`Spawn a terminal window for this agent. <strong>Current</strong> is where it has most recently been editing files; <strong>Worktree</strong> is the git worktree/repo root around that; <strong>Launch</strong> is where Claude Code was started.`}
        wizard=${html`Open a scrying portal for this hero. <strong>Current</strong> is where it most recently worked its craft; <strong>Worktree</strong> is the surrounding git worktree/repo root; <strong>Launch</strong> is where it was summoned.`}
      /></p>
      ${descriptor.label && html`<div class="modal-meta" id="term-meta">${descriptor.label}</div>`}
      <div class="modal-buttons">
        <${Button} id="term-cancel" onClick=${() => choose(null)}>Cancel</${Button}>
        <${Button} id="term-start" onClick=${() => choose('start')}>Launch dir</${Button}>
        <${Button} id="term-worktree" onClick=${() => choose('worktree')}>Worktree dir</${Button}>
        <${Button} id="term-current" autofocus onClick=${() => choose('current')}>Current dir</${Button}>
      </div>
    </${Dialog}>
  `;
}

// TERMINAL_CHOICES are the four terminal row actions the ⚙ "terminals &
// windows…" item collapses into one dialog: WHAT (the agent's live session or
// a separate shell in its directory) × WHERE (a native window or a browser
// pane). Each `act` is an existing row action, re-dispatched unchanged.
const TERMINAL_CHOICES = Object.freeze([
  Object.freeze({
    act: 'open-window', section: 'session', icon: '◉', wizardIcon: '👁',
    title: 'Open session window', wizardTitle: 'Reveal portal', tag: 'native', wizardTag: 'mortal window',
    plain: "Attach to the agent's live session (its TUI) in a terminal window on this machine. You see what the agent sees, and keystrokes go to it. Falls back to the browser when no window can be opened.",
    wizard: "Open a window onto the hero's living session. You see what it sees; your words reach it. A crystal is conjured if no window can be.",
  }),
  Object.freeze({
    act: 'web-open-window', section: 'session', icon: '◉', wizardIcon: '🔮',
    title: 'Open session in browser', wizardTitle: 'Web portal', tag: 'web', wizardTag: 'crystal',
    plain: 'The same live session, as a pane in the Terminals tab. Works remotely and without a display.',
    wizard: 'The same living session, held in a crystal under Scrying. Works from afar.',
  }),
  Object.freeze({
    act: 'term', section: 'shell', icon: '⌨', wizardIcon: '🕯',
    title: 'Shell in its directory', wizardTitle: 'Scrying portal', tag: 'native', wizardTag: 'mortal window',
    plain: "A new, separate shell in the agent's working directory (you pick launch, worktree or current dir next). The agent is not affected.",
    wizard: "A fresh shell of your own in the hero's lair (you pick which chamber next). The hero is undisturbed.",
  }),
  Object.freeze({
    act: 'web-term', section: 'shell', icon: '⌨', wizardIcon: '🕯',
    title: 'Shell in browser', wizardTitle: 'Web scrying portal', tag: 'web', wizardTag: 'crystal',
    plain: 'The same separate shell, as a pane in the Terminals tab.',
    wizard: 'The same shell, held in a crystal under Scrying.',
  }),
]);

function TerminalChoice({ choice, index, onPick, autofocus }) {
  return html`
    <button data-ui-exempt type="button" class="term-choice" id=${`term-pick-${choice.act}`} data-term-pick=${choice.act} autofocus=${autofocus}
      onClick=${() => onPick(choice.act)}>
      <span class="term-choice-icon" aria-hidden="true"><${Words} plain=${choice.icon} wizard=${choice.wizardIcon} /></span>
      <span class="term-choice-body">
        <span class="term-choice-title"><${Words} plain=${choice.title} wizard=${choice.wizardTitle} /></span>
        <span class="ui-tag term-choice-tag"><${Words} plain=${choice.tag} wizard=${choice.wizardTag} /></span>
        <span class="term-choice-desc"><${Words} plain=${choice.plain} wizard=${choice.wizard} /></span>
      </span>
      <kbd class="term-choice-key" aria-hidden="true">${index + 1}</kbd>
    </button>
  `;
}

// TerminalChooserDialog resolves the ⚙ "terminals & windows…" choice to the
// act of one of TERMINAL_CHOICES; the row-action handler dispatches it.
export function TerminalChooserDialog({ descriptor, actions, confirmDiscard }) {
  const pick = (act) => actions.finishChoice(descriptor, act);
  const onKeyDown = (event) => {
    if (event.ctrlKey || event.metaKey || event.altKey) return;
    const choice = TERMINAL_CHOICES[Number(event.key) - 1];
    if (!choice) return;
    event.preventDefault();
    pick(choice.act);
  };
  const section = (name, plain, wizard) => html`
    <div class="ui-eyebrow term-choice-section" role="presentation"><${Words} plain=${plain} wizard=${wizard} /></div>
    ${TERMINAL_CHOICES.map((choice, index) => choice.section === name && html`<${TerminalChoice} key=${choice.act} choice=${choice} index=${index} onPick=${pick} autofocus=${index === 0} />`)}
  `;
  return html`
    <${Dialog}
      id="term-chooser-modal"
      dialogClass="modal"
      labelledby="term-chooser-title"
      onClose=${() => actions.finishChoice(descriptor, null)}
      confirmDiscard=${confirmDiscard}
    >
      <div onKeyDown=${onKeyDown}>
        <h3 id="term-chooser-title"><${Words} plain="Terminals & windows" wizard="🔮 Scrying portals" /></h3>
        <div class="term-chooser-meta">
          <${Words} plain="for " wizard="for hero " /><code>${descriptor.label}</code>${descriptor.cwd && html` · <span class="term-chooser-cwd">${descriptor.cwd}</span>`}
        </div>
        <div class="term-choices">
          ${section('session', 'Watch or drive the agent', 'Gaze into the hero')}
          ${section('shell', 'Your own shell', 'Enter its lair')}
        </div>
        <p class="term-chooser-hint ui-hint"><${Words}
          plain=${html`Press <kbd>1</kbd>–<kbd>4</kbd> to pick.`}
          wizard=${html`Speak <kbd>1</kbd>–<kbd>4</kbd> to choose.`}
        /></p>
        <div class="modal-buttons">
          <${Button} id="term-chooser-cancel" onClick=${() => actions.finishChoice(descriptor, null)}>Cancel</${Button}>
        </div>
      </div>
    </${Dialog}>
  `;
}

// SANDBOX_IMPL_MODE_INHERIT is the "don't pin anything" option in the mode
// select. It is not a mode the server accepts — it is the absence of one, which
// makes the server carry the agent's recorded mode forward or, when the
// implementation being replaced forced that mode, fall back to the harness
// default. Sending "" is what asks for that.
const SANDBOX_IMPL_MODE_INHERIT = '';

// SANDBOX_PROFILE_KEEP is the profile picker's initial "keep current" choice:
// no profile change is sent. It is only a select value and never sent to the
// server.
const SANDBOX_PROFILE_KEEP = '__tclaude_keep_current_sandbox_profile__';
// SANDBOX_PROFILE_OMIT is the picker's "none" choice: the agent's launches omit
// every tclaude sandbox-profile tier. Profile names cannot contain "/", so it
// cannot collide with one. It is sent as omit_sandbox_profiles, never as a name.
const SANDBOX_PROFILE_OMIT = '/omit-all-tclaude-sandbox-profiles';

// The one implementation that KEEPS the harness-builtin mode a launch is given.
// Every other one derives its own, which is why the pin is offered only here.
const SANDBOX_IMPL_HARNESS_BUILTIN = 'harness-builtin';

// SandboxImplDialog assigns the sandbox IMPLEMENTATION and/or the explicit
// sandbox PROFILE an existing agent will relaunch under — the operator
// counterpart to picking them at spawn. Either can change alone, or both in
// one assignment (and one restart).
//
// It loads the durable posture itself instead of reading the row it was opened
// from: the row's sandbox fields describe the agent's last LAUNCH, while this
// dialog edits relaunch intent, and the two diverge the moment an assignment is
// recorded. Loading also means the dialog cannot offer to "keep" a value the
// server has since resolved differently.
export function SandboxImplDialog({ descriptor, actions, confirmDiscard }) {
  const { requestClose, registerClose } = useGuardedOverlayClose();
  const [request, setRequest] = useState({ phase: 'loading', data: null, error: '' });
  const [choice, setChoice] = useState('');
  const [mode, setMode] = useState(SANDBOX_IMPL_MODE_INHERIT);
  const [profile, setProfile] = useState(SANDBOX_PROFILE_KEEP);
  const [error, setError] = useState('');
  const [busy, setBusy] = useState(false);
  // What the server says moving this OpenCode agent out of private state does,
  // once it has refused the assignment for it. The next Assign accepts it.
  const [moveOut, setMoveOut] = useState('');
  const submitGuard = useRef(false);
  const firstOptionRef = useRef(null);

  useEffect(() => {
    const controller = new AbortController();
    setRequest({ phase: 'loading', data: null, error: '' });
    actions.loadSandboxImpl(descriptor.conv, { signal: controller.signal, ...(descriptor.node ? { node: descriptor.node } : {}) }).then(
      (data) => {
        setRequest({ phase: 'ready', data, error: '' });
        setChoice(String(data?.sandbox_implementation || ''));
      },
      (cause) => {
        if (cause?.name !== 'AbortError') {
          setRequest({ phase: 'error', data: null, error: errorMessage(cause) });
        }
      },
    );
    return () => controller.abort();
  }, [descriptor.conv, descriptor.node]);

  const posture = request.data || {};
  const current = String(posture.sandbox_implementation || '');
  const harnessName = posture.harness || descriptor.harness;
  const options = actions.sandboxImplOptions(harnessName, posture.catalog);
  // The pin is offered only where the launch would actually keep it. Every other
  // implementation DERIVES its harness mode (harness.ResolveSandboxImplementationMode),
  // so a select rendered beside them would be at its most prominent exactly where
  // the server discards what it collects.
  const modes = choice === SANDBOX_IMPL_HARNESS_BUILTIN
    ? actions.sandboxModes(harnessName, posture.catalog)
    : [];
  const availability = actions.sandboxImplAvailability(harnessName, choice, posture.catalog);
  const pinned = modes.length > 0 ? mode : SANDBOX_IMPL_MODE_INHERIT;
  // The explicit-tier profile. The global and group tiers are shown for
  // context only: they follow the workspace and group assignments.
  // Left out only because the current sandbox cannot carry profiles, they
  // apply again under one that can, so nothing is chosen here yet.
  const profilesWaiting = !!posture.sandbox_profiles_omitted_derived;
  const profilesOmitted = !!posture.sandbox_profiles_omitted && !profilesWaiting;
  const currentProfile = profilesOmitted ? SANDBOX_PROFILE_OMIT : String(posture.sandbox_profile || '');
  const currentProfileLabel = profilesOmitted ? 'none' : (currentProfile || 'default');
  const profileLocked = String(posture.sandbox_profile_unchangeable || '');
  const profileOptions = Array.isArray(posture.sandbox_profile_options) ? posture.sandbox_profile_options : [];
  // A recorded profile that has since been deleted still reads as current.
  const profileChoices = currentProfile && !profilesOmitted && !profileOptions.includes(currentProfile)
    ? [currentProfile, ...profileOptions] : profileOptions;
  const ambientTiers = (Array.isArray(posture.sandbox_profile_tiers) ? posture.sandbox_profile_tiers : [])
    .filter((tier) => tier?.scope !== 'explicit');
  const implChanged = choice !== current || pinned !== SANDBOX_IMPL_MODE_INHERIT;
  // "Default" ('') is no explicit profile: the regular resolution, global then
  // group, as a spawn that names none gets.
  const profileChanged = !profileLocked && profile !== SANDBOX_PROFILE_KEEP && profile !== currentProfile;
  // Dirty only once the operator has actually moved off the recorded posture, so
  // closing a dialog they merely looked at does not raise a discard prompt.
  const dirty = request.phase === 'ready' && (implChanged || profileChanged);
  // A running agent takes the assignment through a restart (stop, assign,
  // resume); the server refuses a live assignment without it.
  const restart = !!posture.online;

  const submit = async () => {
    if (submitGuard.current || (implChanged && !choice) || request.phase !== 'ready' || !dirty) return;
    submitGuard.current = true;
    setError('');
    setBusy(true);
    try {
      await actions.assignSandboxImpl({
        conv: descriptor.conv,
        ...(descriptor.node ? { node: descriptor.node } : {}),
        label: descriptor.label,
        // Unchanged is sent empty: re-sending the recorded implementation would
        // be an assignment of its own, which re-derives the harness mode.
        implementation: implChanged ? choice : '',
        sandbox: implChanged ? pinned : '',
        ...(profileChanged && profile === SANDBOX_PROFILE_OMIT ? { omitSandboxProfiles: true } : {}),
        ...(profileChanged && profile !== SANDBOX_PROFILE_OMIT ? { sandboxProfile: profile } : {}),
        restart,
        ...(moveOut ? { confirmMoveOut: true } : {}),
      }, descriptor);
    } catch (cause) {
      if (cause?.code === 'opencode_move_out_confirm') setMoveOut(errorMessage(cause));
      else setError(errorMessage(cause));
    } finally {
      submitGuard.current = false;
      setBusy(false);
    }
  };

  return html`
    <${Dialog}
      id="sandbox-impl-modal"
      dialogClass="modal"
      initialFocusRef=${firstOptionRef}
      onClose=${() => actions.close(descriptor)}
      onSubmitHotkey=${moveOut ? undefined : submit}
      dirty=${dirty}
      blocked=${busy}
      confirmDiscard=${confirmDiscard}
      guard=${{ requestClose, registerClose }} title=${html`<${Words}
        plain="Sandbox implementation & profile"
        wizard="Ward & ward implementation"
      />`}>
      <div class="modal-meta" id="sandbox-impl-meta">${descriptor.label || shortId(descriptor.conv)}</div>
      <p><${Words}
        plain="Which layer owns OS-level confinement for this agent's launches, and which sandbox profile it applies. Change either or both. Recorded now and applied by the next launch — wake the agent to run under it."
        wizard="Which layer holds the ward around this hero, and which ward it bears. Bound now, taking effect the next time it is summoned."
      /></p>
      ${request.phase === 'loading' && html`<p class="sandbox-impl-loading" id="sandbox-impl-loading">loading the recorded posture…</p>`}
      ${request.phase === 'error' && html`<div class="cron-create-error ui-error-box" id="sandbox-impl-load-error" role="alert">${request.error}</div>`}
      ${request.phase === 'ready' && html`
        <div id="sandbox-impl-options" role="radiogroup" aria-labelledby="sandbox-impl-title">
          ${options.map((option, index) => {
            const value = String(option.value || '');
            const selected = value === choice;
            return html`
              <label class=${`sandbox-impl-option${selected ? ' selected' : ''}`} key=${value}
                title=${option.descr || ''}>
                <input type="radio" name="sandbox-impl-choice" value=${value} checked=${selected}
                  ref=${index === 0 ? firstOptionRef : null}
                  disabled=${busy} onChange=${() => { setChoice(value); setMoveOut(''); }} />
                <span class="sandbox-impl-option-body">
                  <span class="sandbox-impl-option-name">${value}
                    ${value === current && html`<span class="ui-tag sandbox-impl-tag">current</span>`}
                  </span>
                  ${/* The catalog label names the harness ("Claude Code built-in"); the
                        value above is the enum the CLI and the API take. Both are shown
                        because the operator may be reading either. */
                    option.label && html`<span class="sandbox-impl-option-label">${option.label}</span>`}
                  <span class="sandbox-impl-option-descr">${option.descr}</span>
                </span>
              </label>
            `;
          })}
        </div>
        ${availability && html`
          <p class="sandbox-impl-hint ui-hint sandbox-impl-warn" id="sandbox-impl-availability" role="status">
            ⚠ ${availability}
          </p>
        `}
        ${modes.length > 0 && html`
          <label class="cron-create-row" id="sandbox-impl-mode-row">
            <span class="cron-create-label">Harness sandbox mode</span>
            <${Select} id="sandbox-impl-mode" value=${mode} disabled=${busy}
              onChange=${(event) => setMode(event.currentTarget.value)}>
              <option value=${SANDBOX_IMPL_MODE_INHERIT}>leave to the server</option>
              ${modes.map((value) => html`<option key=${value} value=${value}>${value}</option>`)}
            <//>
          </label>
          <p class="sandbox-impl-hint ui-hint" id="sandbox-impl-hint"><${Words}
            plain="Leave this alone unless you mean to pin it. Left alone, the server carries the agent's recorded mode forward, or uses the harness default when the implementation being replaced had forced one."
            wizard="Leave this be unless you mean to bind it. Left alone, the recorded mode carries forward."
          /></p>
        `}
        <label class="cron-create-row" id="sandbox-impl-profile-row">
          <span class="cron-create-label"><${Words} plain="Sandbox profile" wizard="Ward" /></span>
          <${Select} id="sandbox-impl-profile" value=${profile} disabled=${busy || !!profileLocked}
            onChange=${(event) => setProfile(event.currentTarget.value)}>
            <option value=${SANDBOX_PROFILE_KEEP}>— keep current (${currentProfileLabel}) —</option>
            <option value="">— default (global + group profiles)${!profilesOmitted && !currentProfile ? ' (current)' : ''} —</option>
            <option value=${SANDBOX_PROFILE_OMIT}>— none (omit all tclaude profile values)${profilesOmitted ? ' (current)' : ''} —</option>
            ${profileChoices.map((name) => html`<option key=${name} value=${name}>${name}${name === currentProfile ? ' (current)' : ''}</option>`)}
          <//>
        </label>
        <p class="sandbox-impl-hint ui-hint" id="sandbox-impl-profile-hint">${profileLocked
          ? `The sandbox profile cannot be changed: ${profileLocked}.`
          : profilesWaiting
          ? `No sandbox profile applies now, because this agent's current sandbox can't carry one. Under tclaude's sandbox they apply again: the workspace's, its group's and its own.`
          : profilesOmitted
          ? `This agent's launches omit every tclaude sandbox profile (global, group and explicit). Pick a profile, or the default, to apply them from its next launch.`
          : html`The agent's own (explicit) profile. ${ambientTiers.length
            ? `Also applied, from the workspace and group assignments: ${ambientTiers.map((tier) => `${tier.scope} “${tier.name}”`).join(', ')}.`
            : 'No workspace or group profile applies.'}${posture.sandbox_profile_pending ? ' Reassigned since the last launch; applied by the next one.' : ''}`}</p>
        ${restart && html`
          <p class="sandbox-impl-hint ui-hint" id="sandbox-impl-restart"><${Words}
            plain="This agent is running. Assigning restarts it in the same conversation under the new sandbox; it must be idle (no turn, background agents, shells or monitors running)."
            wizard="This familiar is awake. Binding the ward re-summons it under the new one; it must be at rest."
          /></p>
        `}
        ${posture.temporary_sandbox_active && html`
          <p class="sandbox-impl-hint ui-hint" id="sandbox-impl-unlocked">⚠ the temporary sandbox unlock is active on this agent; restore its normal sandbox before assigning.</p>
        `}
        ${moveOut && html`
          <p class="sandbox-impl-hint ui-hint sandbox-impl-warn" id="sandbox-impl-move-out" role="alert">⚠ ${moveOut}</p>
        `}
      `}
      <div class="cron-create-error ui-error-box" id="sandbox-impl-error" role="alert">${error}</div>
      <div class="modal-buttons">
        <${Button} id="sandbox-impl-cancel" disabled=${busy}
          onClick=${() => { void requestClose(); }}>Cancel</${Button}>
        <${Button} variant="primary" id="sandbox-impl-assign"
          disabled=${busy || !dirty}
          onClick=${submit}>${busy
            ? (restart ? 'Restarting…' : 'Assigning…')
            : moveOut
              ? `Move conversations & ${restart ? 'restart' : 'assign'}`
              : (restart ? 'Assign & restart' : 'Assign')}</${Button}>
      </div>
    </${Dialog}>
  `;
}
