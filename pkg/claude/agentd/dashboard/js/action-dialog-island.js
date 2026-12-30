import { ChatPlaceSetting, loadChatPlaces, useChatPlaces } from './chat-start-field.js';
import { h, render } from 'preact';
import { useEffect, useMemo, useRef, useState } from 'preact/hooks';
import htm from 'htm';
import { Button, OptionalSelect, Select } from './ui-components.js';
import { useGuardedOverlayClose } from './management-overlay.js';
import { Dialog } from './ui-dialog.js';
import { SandboxStatusDialog } from './sandbox-status-dialog.js';
import { normaliseFollowUp } from './action-dialog-actions.js';
import { registerActionDialogController } from './action-dialog-controller.js';
import { BranchCombobox, WorktreeCombobox } from './git-picker.js';
import { NewWorktreeLeftOut } from './git-programs.js';
import { ProfileCombobox } from './profile-picker.js';
import { LaunchTargetDialog } from './launch-target-dialog.js';
import { StewardHandoverDialog } from './steward-handover-dialog.js';
import { createFleetAdminActions } from './fleet-admin-actions.js';
import { createPeerActionActions } from './peer-action.js';
import { fleetState } from './fleet-state.js';
import { HelpDisclosure } from './help-field.js';
import { SavedPromptChips } from './saved-prompts.js';
import { nodeSnapshot } from './node-api.js';
import { LockReason, machineLock, trustLock } from './lock-reason.js';
import { groupFieldHeld, groupFieldMissing, needsSuffix } from './peer-view-limits.js';
import {
  AgentExportDialog, PresetCloneDialog, SandboxImplDialog, TerminalDirectoryDialog, TerminalChooserDialog,
} from './small-dialog-components.js';

const html = htm.bind(h);
const WT_NEW = '__new__';
const GROUP_ENVIRONMENT_HELP = 'Inherited by fresh spawns and group terminals; profile and per-spawn values override matching names.';
const GROUP_ENVIRONMENT_HELP_WIZARD = 'Inherited by newly summoned heroes and sanctum terminals; loadout and per-summon runes '
  + 'override matching names.';

function errorMessage(error) { return error?.message || String(error); }
function shortID(value) { return String(value || '').slice(0, 8); }

// Render both presentation vocabularies so an open dialog follows a live
// regular ↔ wizard theme flip without resetting its Preact-owned form state.
function Words({ plain, wizard }) {
  return html`<span class="theme-copy-regular">${plain}</span><span class="theme-copy-wizard">${wizard}</span>`;
}

function ErrorBanner({ id, error, onDismiss }) {
  const ref = useRef(null);
  useEffect(() => {
    const element = ref.current;
    if (!element || !error) return undefined;
    element.classList.remove('flash');
    void element.offsetWidth;
    element.classList.add('flash');
    element.scrollIntoView({ block: 'nearest' });
    const timer = setTimeout(() => element.classList.remove('flash'), 900);
    return () => clearTimeout(timer);
  }, [error]);
  if (!error) return html`<div ref=${ref} class="cron-create-error ui-error-box" id=${id} role="alert"></div>`;
  return html`
    <div ref=${ref} class="cron-create-error ui-error-box dismissible" id=${id} role="alert">
      <span class="cron-create-error-msg">${error}</span>
      <button data-ui-exempt type="button" class="cron-create-error-x" aria-label="Dismiss error" onClick=${onDismiss}>×</button>
    </div>
  `;
}


function WorktreeFields({ repo, actions, value, setValue, branch, setBranch, base, setBase, node = '' }) {
  const [request, setRequest] = useState({ phase: 'loading', data: null, error: '' });
  useEffect(() => {
    const controller = new AbortController();
    setRequest({ phase: 'loading', data: null, error: '' });
    actions.loadWorktrees(repo, { signal: controller.signal, node }).then(
      (data) => setRequest({ phase: 'ready', data, error: '' }),
      (error) => {
        if (error?.name !== 'AbortError') setRequest({ phase: 'error', data: null, error: errorMessage(error) });
      },
    );
    return () => controller.abort();
  }, [repo]);

  const data = request.data || {};
  const isRepo = !!data.is_repo;
  const hasCommits = data.has_commits !== false;
  const branches = data.branches || [];
  useEffect(() => {
    if (!base && data.default_branch) setBase(data.default_branch);
  }, [data.default_branch]);

  let emptyLabel = '(no worktree — same directory as source)';
  if (request.phase === 'loading') emptyLabel = 'loading…';
  else if (request.phase === 'error') emptyLabel = '(could not load worktrees)';
  else if (!isRepo) emptyLabel = '(not a git repo — worktrees unavailable)';
  const selectedWorktree = value.startsWith('wt:')
    ? (data.worktrees || []).find((worktree) => worktree.path === value.slice(3))
    : null;
  const selectTitle = selectedWorktree
    ? `${selectedWorktree.branch || '(detached)'}${selectedWorktree.is_main ? ' [main]' : ''} — ${selectedWorktree.path}`
    : request.error || emptyLabel;
  const usable = request.phase === 'ready' && isRepo;

  return html`
    <label class="cron-create-row">
      <span class="cron-create-label">Worktree</span>
      <${WorktreeCombobox}
        id="clone-agent-worktree"
        value=${value}
        worktrees=${data.worktrees || []}
        newKey=${isRepo ? WT_NEW : ''}
        noneLabel=${emptyLabel}
        disabled=${!usable}
        attrs=${{ title: selectTitle }}
        onChange=${setValue}
      />
    </label>
    ${value === WT_NEW && html`
      <label class="cron-create-row" id="clone-agent-wt-new-row">
        <span class="cron-create-label">New branch</span>
        <input
          id="clone-agent-wt-branch"
          type="text"
          value=${branch}
          placeholder="branch name for the new worktree"
          autocomplete="off"
          spellcheck="false"
          onInput=${(event) => setBranch(event.currentTarget.value)}
        />
      </label>
      ${hasCommits ? html`
        <label class="cron-create-row" id="clone-agent-wt-base-row">
          <span class="cron-create-label">Base branch</span>
          <${BranchCombobox} id="clone-agent-wt-base" value=${base} branches=${branches} onChange=${setBase} />
        </label>
      ` : html`
        <p class="wt-orphan-warn" id="clone-agent-wt-orphan-hint">
          ⚠ This repo has no commits yet, so the worktree will be cut as an
          <strong>orphan branch</strong> (no base to branch off). That's fine for
          bootstrapping a fresh repo — once you make the first commit, later
          worktrees branch off it normally.
        </p>
      `}
      <${NewWorktreeLeftOut} repo=${node ? '' : data.repo_root || ''} />
    `}
  `;
}

function CloneAgentDialog({ descriptor, actions, confirmDiscard }) {
  const { requestClose, registerClose } = useGuardedOverlayClose();
  const [followUp, setFollowUp] = useState('');
  const [copyConversation, setCopyConversation] = useState(true);
  const [copyOwnership, setCopyOwnership] = useState(false);
  const [applySandbox, setApplySandbox] = useState(true);
  const [applyEnvironment, setApplyEnvironment] = useState(true);
  const [worktree, setWorktree] = useState('');
  const [branch, setBranch] = useState('');
  const [base, setBase] = useState('');
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState('');
  const source = descriptor.label || shortID(descriptor.conv);
  // Another node's agent (here, or on its own page) clones there with its
  // follow-up and history choice only: ownership and a worktree stay that
  // node's operator's, shown locked with the reason. A node trusting this one
  // unrestricted takes the whole clone, as its own dashboard sends it.
  const here = !descriptor.node && !globalThis.__tclaudeRemoteNode?.id;
  const locked = trustLock(descriptor.node, 'group ownership and worktrees');
  const full = !locked;
  // A clone joining a group launches under that group's sandbox defaults
  // unless the operator keeps the source's; this node's settings only.
  const groupDefaults = !!descriptor.group && full;
  const dirty = !!followUp || !copyConversation || copyOwnership || !!worktree || !!branch || !applySandbox || !applyEnvironment;

  const submit = async () => {
    if (busy) return;
    setError('');
    setBusy(true);
    try {
      let cwd = '';
      if (full && worktree.startsWith('wt:')) cwd = worktree.slice(3);
      if (full && worktree === WT_NEW) {
        const cleanBranch = branch.trim();
        if (!cleanBranch) throw new Error('enter a branch name for the new worktree');
        const created = await actions.createWorktree({ repo: descriptor.cwd, branch: cleanBranch, fromBranch: base, node: descriptor.node || '' });
        cwd = created.path || '';
      }
      await actions.cloneAgent({
        conv: descriptor.conv,
        ...(here ? {} : { node: descriptor.node }),
        label: source,
        followUp,
        copyConversation,
        copyOwnership,
        cwd,
        full,
        group: descriptor.group || '',
        ...(groupDefaults ? { keepSandbox: !applySandbox, keepEnvironment: !applyEnvironment } : {}),
      }, descriptor);
    } catch (cause) { setError(errorMessage(cause)); }
    finally { setBusy(false); }
  };

  return html`
    <${Dialog}
      id="clone-agent-modal"
      onClose=${() => actions.close(descriptor)}
      onSubmitHotkey=${submit}
      dirty=${dirty}
      blocked=${busy}
      confirmDiscard=${confirmDiscard}
      guard=${{ requestClose, registerClose }}
      resizeKey="tclaude.dash.modalSize.clone-agent" title=${html`<${Words} plain="Clone agent" wizard="⧉ Mirror hero"/>`}>
      <div class="modal-meta" id="clone-agent-meta">
        source: ${source}${descriptor.cwd ? `  ·  ${descriptor.cwd}` : ''}${descriptor.group ? `  ·  joins group: ${descriptor.group}` : ''}
      </div>
      <label class="cron-create-row">
        <span class="cron-create-label">Follow-up</span>
        <textarea
          id="clone-agent-followup"
          rows="3"
          value=${followUp}
          placeholder="optional — typed into the new pane as a handoff message (no newlines, ≤4096 chars)"
          spellcheck="false"
          onInput=${(event) => setFollowUp(event.currentTarget.value)}
        ></textarea>
      </label>
      <label class="cron-create-enabled" title="When checked, copies the source's conversation onto the clone so it starts with the full history. Uncheck for a fresh agent that only inherits identity.">
        <input
          id="clone-agent-copy-conv"
          type="checkbox"
          checked=${copyConversation}
          onChange=${(event) => setCopyConversation(event.currentTarget.checked)}
        /> Copy conversation history
      </label>
      <label class=${`cron-create-enabled${locked ? ' locked-field' : ''}`} title="When checked, the clone also owns every group the source owns. Unchecked (the default), the clone gets the source's memberships and permissions but no group ownership.">
        <input
          id="clone-agent-copy-ownership"
          type="checkbox"
          checked=${copyOwnership && !locked}
          disabled=${!!locked}
          aria-disabled=${locked ? 'true' : undefined}
          onChange=${(event) => setCopyOwnership(event.currentTarget.checked)}
        /> Copy group ownership<${LockReason} id="clone-agent-copy-ownership-lock" why=${locked}/>
      </label>
      ${groupDefaults ? html`
        <label class="cron-create-enabled" title="When checked, the clone launches under the group's sandbox profile. Unchecked, it keeps the source's sandbox source group. The clone's own explicit overrides apply either way.">
          <input
            id="clone-agent-apply-sandbox"
            type="checkbox"
            checked=${applySandbox}
            onChange=${(event) => setApplySandbox(event.currentTarget.checked)}
          /> Switch to ${descriptor.group}'s sandbox profile
        </label>
        <label class="cron-create-enabled" title="When checked, the clone launches with the group's environment variables. Unchecked, it keeps the source's environment source group.">
          <input
            id="clone-agent-apply-env"
            type="checkbox"
            checked=${applyEnvironment}
            onChange=${(event) => setApplyEnvironment(event.currentTarget.checked)}
          /> Switch to ${descriptor.group}'s environment variables
        </label>` : ''}
      ${full ? html`<${WorktreeFields}
        repo=${descriptor.cwd}
        node=${descriptor.node || ''}
        actions=${actions}
        value=${worktree}
        setValue=${setWorktree}
        branch=${branch}
        setBranch=${setBranch}
        base=${base}
        setBase=${setBase}
      />` : html`<label class="cron-create-row locked-field" id="clone-agent-worktree-row">
        <span class="cron-create-label">Worktree</span>
        <${Select} id="clone-agent-worktree" disabled aria-disabled="true"><option>(same directory as source)</option><//>
        <${LockReason} id="clone-agent-worktree-lock" why=${locked}/>
      </label>`}
      <${ErrorBanner} id="clone-agent-error" error=${error} onDismiss=${() => setError('')} />
      <div class="modal-buttons">
        <${Button} id="clone-agent-cancel" disabled=${busy} onClick=${() => { void requestClose(); }}><${Words} plain="Cancel" wizard="Dispel"/></${Button}>
        <span class="spacer"></span>
        <${Button} variant="primary" id="clone-agent-submit" disabled=${busy} onClick=${submit}>
          <${Words} plain=${busy ? 'Cloning…' : 'Clone'} wizard=${busy ? 'Mirroring…' : 'Mirror hero'}/>
        </${Button}>
      </div>
    </${Dialog}>
  `;
}

function ReincarnateAgentDialog({ descriptor, actions, confirmDiscard }) {
  const { requestClose, registerClose } = useGuardedOverlayClose();
  const [mode, setMode] = useState('self');
  const [focusHint, setFocusHint] = useState('');
  const [followUp, setFollowUp] = useState('');
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState('');
  const focusHintRef = useRef(null);
  const followUpRef = useRef(null);
  const target = descriptor.label || shortID(descriptor.conv);
  const force = mode === 'force';
  const dirty = mode !== 'self' || !!focusHint || !!followUp;
  useEffect(() => {
    const timer = setTimeout(() => (force ? followUpRef.current : focusHintRef.current)?.focus(), 0);
    return () => clearTimeout(timer);
  }, [force]);

  const submit = async () => {
    if (busy || (force && !normaliseFollowUp(followUp))) return;
    setError('');
    setBusy(true);
    try { await actions.reincarnateAgent({ conv: descriptor.conv, node: descriptor.node || '', label: target, mode, focusHint, followUp }, descriptor); }
    catch (cause) { setError(errorMessage(cause)); }
    finally { setBusy(false); }
  };

  return html`
    <${Dialog}
      id="reincarnate-agent-modal"
      onClose=${() => actions.close(descriptor)}
      onSubmitHotkey=${submit}
      dirty=${dirty}
      blocked=${busy}
      confirmDiscard=${confirmDiscard}
      guard=${{ requestClose, registerClose }} title=${html`<${Words} plain="Reincarnate agent" wizard="Reincarnate hero"/>`}>
      <div class="modal-meta" id="reincarnate-agent-meta">target: ${target}</div>
      <div class="reincarnate-mode ui-card" id="reincarnate-mode" role="radiogroup" aria-label="Reincarnate mode">
        <label>
          <input type="radio" name="reincarnate-mode" value="self" checked=${mode === 'self'} onChange=${() => setMode('self')} />
          <span><${Words} plain="Ask the agent to reincarnate itself" wizard="Ask the hero to reincarnate itself"/></span>
          <span class="opt-note"><${Words}
            plain="— graceful. Sends the agent a message; at its next clean point it writes its own handoff, collecting the context that matters, then reincarnates. May take a moment. Recommended."
            wizard="— graceful. Sends the hero a missive; at its next clean point it writes its own handoff, gathers the lore that matters, then returns in a fresh vessel. Recommended."
          /></span>
        </label>
        <label>
          <input type="radio" name="reincarnate-mode" value="force" checked=${force} onChange=${() => setMode('force')} />
          <span>Force reincarnate now</span>
          <span class="opt-note"><${Words}
            plain="— immediate. The daemon spawns the successor and soft-exits the original right away. The agent gets no chance to write its own handoff — use only when it is stuck or unresponsive."
            wizard="— immediate. The daemon summons the successor and dismisses the original at once. The hero cannot write its own handoff — use only when it is stuck or unresponsive."
          /></span>
        </label>
        <label>
          <input type="radio" name="reincarnate-mode" value="clear" checked=${mode === 'clear'} onChange=${() => setMode('clear')} />
          <span>Clear context</span>
          <span class="opt-note">— same agent, identity and permissions on a fresh conversation, with its startup context sent again. Nothing is handed over, and it remembers nothing from this one.</span>
        </label>
      </div>
      ${mode === 'self' ? html`
        <div id="reincarnate-self-fields">
          <p class="modal-hint ui-hint"><${Words}
            plain="The agent is messaged and reincarnates itself at a clean point. Because it collects its own context, the successor inherits a handoff that reflects the agent's actual working state."
            wizard="The hero receives a missive and reincarnates at a clean point. Because it gathers its own lore, the successor inherits a handoff reflecting the hero's true working state."
          /></p>
          <label class="cron-create-row">
            <span class="cron-create-label">Focus hint</span>
            <textarea ref=${focusHintRef} id="reincarnate-agent-focus" rows="3" maxlength="4000" value=${focusHint} placeholder="optional — what should it concentrate on while gathering context for its handoff? e.g. focus on the open questions about X, or capture the current state of subsystem Y. Leave blank for a general handoff." spellcheck="false" onInput=${(event) => setFocusHint(event.currentTarget.value)}></textarea>
          </label>
        </div>
      ` : mode === 'clear' ? html`
        <div id="reincarnate-clear-fields">
          <p class="modal-hint ui-hint">The conversation stays in history. A Steward gets its role brief again; any other agent gets its group and profile startup context and a pointer to its briefing.</p>
        </div>
      ` : html`
        <div id="reincarnate-force-fields">
          <p class="modal-hint ui-hint"><${Words}
            plain=${html`Spawns a fresh session that inherits identity (groups, perms, ownership). The original is soft-exited. The successor keeps the agent's name; the replaced session is kept as <code>${'<name>-x'}</code> (see ▾ view → show replaced generations).`}
            wizard=${html`Summons a fresh hero that inherits identity (parties, boons, ownership). The original is dismissed. The successor keeps the hero's name; the replaced vessel is kept as <code>${'<name>-x'}</code>.`}
          /></p>
          <label class="cron-create-row">
            <span class="cron-create-label">Follow-up</span>
            <textarea ref=${followUpRef} id="reincarnate-agent-followup" rows="4" value=${followUp} placeholder="required — what should the successor pick up? Summarise the current task, where the relevant files are, what's next (no newlines, ≤16384 chars)" spellcheck="false" onInput=${(event) => setFollowUp(event.currentTarget.value)}></textarea>
          </label>
        </div>
      `}
      <${ErrorBanner} id="reincarnate-agent-error" error=${error} onDismiss=${() => setError('')} />
      <div class="modal-buttons">
        <${Button} id="reincarnate-agent-cancel" disabled=${busy} onClick=${() => { void requestClose(); }}><${Words} plain="Cancel" wizard="Dispel"/></${Button}>
        <span class="spacer"></span>
        <${Button} variant="primary" id="reincarnate-agent-submit" disabled=${busy || (force && !normaliseFollowUp(followUp))} onClick=${submit}>
          <${Words}
            plain=${mode === 'clear' ? (busy ? 'Clearing…' : 'Clear context') : busy ? (force ? 'Reincarnating…' : 'Asking…') : (force ? 'Force reincarnate' : 'Ask agent')}
            wizard=${mode === 'clear' ? (busy ? 'Clearing…' : 'Clear context') : busy ? (force ? 'Reincarnating…' : 'Asking…') : (force ? 'Force reincarnate' : 'Ask hero')}
          />
        </${Button}>
      </div>
    </${Dialog}>
  `;
}

function NestGroupDialog({ descriptor, actions, confirmDiscard }) {
  const { requestClose, registerClose } = useGuardedOverlayClose();
  const model = useMemo(() => actions.nestModel(descriptor.group, descriptor.node || ''), [descriptor.group]);
  const [parent, setParent] = useState(model.currentParent);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState('');
  const dirty = parent !== model.currentParent;
  const submit = async () => {
    if (busy) return;
    setError('');
    setBusy(true);
    try { await actions.nestGroup({ group: descriptor.group, parent, node: descriptor.node || '' }, descriptor); }
    catch (cause) { setError(errorMessage(cause)); }
    finally { setBusy(false); }
  };
  return html`
    <${Dialog} id="group-nest-modal" onClose=${() => actions.close(descriptor)} onSubmitHotkey=${submit} onSubmitEnter=${submit} dirty=${dirty} blocked=${busy} confirmDiscard=${confirmDiscard} guard=${{ requestClose, registerClose }} title=${html`<${Words} plain=${`Nest group: ${descriptor.group}`} wizard=${`Nest party: ${descriptor.group}`}/>`}>
      <div class="modal-meta"><${Words}
        plain="Nest this group under another so it draws inside it on the board — collapse the parent to tuck the whole subgroup away, expand it to bring it back. Board layout only: nesting doesn't change messaging, permissions or spawns. A group can't nest under itself or one of its own descendants."
        wizard="Nest this party under another so it draws inside it on the board — collapse the parent to tuck the whole subparty away, expand it to bring it back. Board layout only: nesting changes neither missives, boons, nor summons. A party cannot nest under itself or one of its descendants."
      /></div>
      <label class="cron-create-row">
        <span class="cron-create-label">Parent</span>
        <${Select} id="group-nest-parent" value=${parent} onChange=${(event) => setParent(event.currentTarget.value)}>
          <option value="">— top level (no parent) —</option>
          ${model.candidates.map((name) => html`<option key=${name} value=${name}>${name}</option>`)}
        <//>
      </label>
      <${ErrorBanner} id="group-nest-error" error=${error} onDismiss=${() => setError('')} />
      <div class="modal-buttons">
        <${Button} id="group-nest-cancel" disabled=${busy} onClick=${() => { void requestClose(); }}><${Words} plain="Cancel" wizard="Dispel"/></${Button}>
        <span class="spacer"></span>
        <${Button} variant="primary" id="group-nest-submit" disabled=${busy} onClick=${submit}><${Words} plain=${busy ? 'Saving…' : 'Save'} wizard=${busy ? 'Nesting…' : 'Nest party'}/></${Button}>
      </div>
    </${Dialog}>
  `;
}

function TaskLinkDialog({ descriptor, actions, confirmDiscard }) {
  const groupAttachment = descriptor.kind === 'group-attachment';
  const { requestClose, registerClose } = useGuardedOverlayClose();
  const oldURL = (descriptor.url || '').trim();
  const oldLabel = ((groupAttachment ? descriptor.attachmentLabel : descriptor.taskLabel) || '').trim();
  const [url, setUrl] = useState(oldURL);
  const [taskLabel, setTaskLabel] = useState(oldLabel);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState('');
  const urlRef = useRef(null);
  const submitGuard = useRef(false);
  const subjectLabel = groupAttachment ? descriptor.group : (descriptor.agentLabel || '');
  const dirty = url.trim() !== oldURL || taskLabel.trim() !== oldLabel;

  const submit = async () => {
    if (submitGuard.current) return;
    submitGuard.current = true;
    try {
      const nextURL = url.trim();
      const nextLabel = taskLabel.trim();
      setError('');
      // A label without a URL is ambiguous — the daemon derives the label from the
      // URL, so there is nothing to attach it to.
      if (!nextURL && nextLabel) {
        setError('Enter a URL, or clear the display name too.');
        urlRef.current?.focus();
        return;
      }
      if (nextURL) {
        let parsed;
        try { parsed = new URL(nextURL); } catch (_) {}
        if (!parsed || !['http:', 'https:'].includes(parsed.protocol) || !parsed.hostname) {
          setError(`${groupAttachment ? 'Attachment' : 'Task'} URL must be a complete http:// or https:// URL.`);
          urlRef.current?.focus();
          return;
        }
      }
      setBusy(true);
      const changed = nextURL !== oldURL || nextLabel !== oldLabel;
      if (groupAttachment) {
        await actions.setGroupAttachment({
          group: descriptor.group,
          node: descriptor.node || '',
          url: nextURL,
          attachmentLabel: nextURL ? nextLabel : '',
          changed,
        }, descriptor);
      } else {
        await actions.setTaskLink({
          conv: descriptor.conv,
          ...(descriptor.node ? { node: descriptor.node } : {}),
          label: subjectLabel,
          url: nextURL,
          taskLabel: nextURL ? nextLabel : '',
          changed,
        }, descriptor);
      }
    } catch (cause) { setError(errorMessage(cause)); }
    finally {
      submitGuard.current = false;
      setBusy(false);
    }
  };

  // Enter saves only from inside the text fields, and never while an IME
  // composition is active (Enter then commits the candidate, not the form).
  // Modifiers are allowed so a Ctrl/⌘+Enter from a field still saves, matching
  // the legacy controller. There is deliberately no global submit hotkey: one
  // would fire regardless of target (e.g. from Cancel) and without the
  // composition guard, bypassing this field-only/IME contract.
  const onFieldKeyDown = (event) => {
    if (event.key === 'Enter' && !event.isComposing) {
      event.preventDefault();
      submit();
    }
  };

  return html`
    <${Dialog}
      id="task-link-modal"
      dialogClass="modal"
      onClose=${() => actions.close(descriptor)}
      dirty=${dirty}
      blocked=${busy}
      confirmDiscard=${confirmDiscard}
      guard=${{ requestClose, registerClose }} title=${html`<${Words} plain=${groupAttachment ? 'Group attachment' : 'Task link'} wizard=${groupAttachment ? 'Bind a party portal' : 'Bind a quest link'}/>`}>
      ${subjectLabel && html`<div class="modal-meta" id="task-link-meta">${subjectLabel}</div>`}
      <div class="field">
        <label for="task-link-url"><${Words} plain="URL" wizard="Portal URL"/></label>
        <input
          ref=${urlRef}
          id="task-link-url"
          type="url"
          inputmode="url"
          maxlength="2048"
          autocomplete="off"
          spellcheck="false"
          data-select-on-focus
          placeholder="https://linear.app/… or https://github.com/…"
          value=${url}
          onInput=${(event) => setUrl(event.currentTarget.value)}
          onKeyDown=${onFieldKeyDown}
        />
        <span class="task-link-hint ui-hint"><${Words}
          plain=${groupAttachment ? "Leave the URL empty to clear this group's attachment." : "Leave the URL empty to clear this agent's task link."}
          wizard=${groupAttachment ? "Leave the portal empty to unbind this party's portal." : "Leave the portal empty to unbind this hero's quest."}
        /></span>
      </div>
      <div class="field">
        <label for="task-link-label"><${Words} plain="Display name" wizard="Quest name"/> <span class="muted">(optional)</span></label>
        <input
          id="task-link-label"
          type="text"
          maxlength="200"
          autocomplete="off"
          spellcheck="false"
          placeholder="Auto: Linear/AWB issue id, GitHub repo/number, or hostname"
          value=${taskLabel}
          onInput=${(event) => setTaskLabel(event.currentTarget.value)}
          onKeyDown=${onFieldKeyDown}
        />
        <span class="task-link-hint ui-hint"><${Words} plain="Leave blank to derive a short label automatically while keeping the full URL available on hover." wizard="Leave blank and the grimoire will divine a short quest name while preserving the full portal on hover."/></span>
      </div>
      <${ErrorBanner} id="task-link-error" error=${error} onDismiss=${() => setError('')} />
      <div class="modal-buttons">
        <${Button} id="task-link-cancel" disabled=${busy} onClick=${() => { void requestClose(); }}><${Words} plain="Cancel" wizard="Dispel"/></${Button}>
        <span class="spacer"></span>
        <${Button} variant="primary" id="task-link-save" disabled=${busy} onClick=${submit}>
          <${Words} plain=${busy ? 'Saving…' : 'Save'} wizard=${busy ? 'Binding…' : '✒ Bind quest!'}/>
        </${Button}>
      </div>
    </${Dialog}>
  `;
}

function GroupAttachmentDialogGate({ descriptor, state, snapshot, actions, confirmDiscard }) {
  const mode = snapshot?.value?.group_attachments_mode;
  const enabled = mode === 'float' || mode === 'fixed';
  useEffect(() => {
    if (!enabled) state.close(descriptor);
  }, [enabled, descriptor, state]);
  if (!enabled) return null;
  return html`<${TaskLinkDialog} key=${descriptor.launchID} descriptor=${descriptor} actions=${actions} confirmDiscard=${confirmDiscard} />`;
}

function GroupSettingsDialog({ descriptor, snapshot, actions, confirmDiscard }) {
  const { requestClose, registerClose } = useGuardedOverlayClose();
  // The group's own node's snapshot: another node's in the fused view. A
  // peer's names the settings it lets this dialog change (its peer view);
  // the rest show their value, disabled. Directory browsing and the saved
  // prompt picker read this node, so they are for this node's groups only.
  const node = descriptor.node || '';
  const snap = useMemo(() => nodeSnapshot(node) || snapshot?.value || null, [descriptor.launchID]);
  const group = (snap?.groups || []).find((item) => item.name === descriptor.group);
  const peerView = snap?.peer_view || null;
  // The folder picker and the saved prompts picker work on this machine.
  const browseLock = machineLock(node, "Browsing opens this machine's folder picker; type the other node's path.");
  const promptsLock = machineLock(node, "A group's saved prompts are set from its own node's dashboard.");
  const can = (act) => groupFieldHeld(act, descriptor.group, peerView);
  const off = (act) => (can(act) ? {} : { disabled: true, title: `This node does not share this setting with you${needsSuffix(groupFieldMissing(act, descriptor.group, peerView))}` });
  // A profile the group names that the node no longer has stays chosen,
  // marked missing (ProfileCombobox).
  const lockedField = (act) => { const o = off(act); return { disabled: !!o.disabled, attrs: o.title ? { title: o.title } : {} }; };
  const initial = useMemo(() => ({
    name: group?.name || descriptor.group, descr: group?.descr || '', defaultCwd: group?.default_cwd || '',
    defaultContext: group?.default_context || '', defaultProfile: group?.default_profile || '',
    defaultPrompts: [...(group?.default_prompts || [])],
    sandboxProfile: group?.sandbox_profile || '',
    environment: (group?.environment || []).map((entry) => ({ ...entry })),
    maxMembers: String(group?.max_members || 0), notifyEnabled: group?.notify_enabled !== false,
    remoteControlPolicy: group?.remote_control_policy || 'inherit',
    reinjectAfterCompact: group?.reinject_after_compact || 'contexts',
    chatStartChannel: group?.chat_start_channel || '',
    attachmentURL: group?.attachment_url || '', attachmentLabel: group?.attachment_label_override || '',
  }), [descriptor.launchID]);
  const chatPlaces = useChatPlaces(descriptor.group, { on: !node && !peerView && !!snap?.chat, load: actions.loadChatPlaces || loadChatPlaces });
  const [values, setValues] = useState(initial);
  const [busy, setBusy] = useState(false);
  const [browseBusy, setBrowseBusy] = useState(false);
  const [error, setError] = useState('');
  const [environmentHelpOpen, setEnvironmentHelpOpen] = useState('');
  const set = (key, value) => setValues((current) => ({ ...current, [key]: value }));
  const dirty = JSON.stringify(values) !== JSON.stringify(initial);
  const submit = async () => {
    if (busy) return;
    setBusy(true); setError('');
    try { await actions.saveGroupSettings({ group: descriptor.group, values, initial, node }, descriptor); }
    catch (cause) { setError(errorMessage(cause)); }
    finally { setBusy(false); }
  };
  const browseDefaultCwd = async () => {
    if (busy || browseBusy) return;
    setBrowseBusy(true); setError('');
    try {
      const result = await actions.pickDirectory({
        startDir: values.defaultCwd,
        title: `Select the default directory for ${descriptor.group}`,
      });
      if (result?.path) set('defaultCwd', result.path);
      else if (result?.error) setError(result.error);
    } catch (cause) { setError(errorMessage(cause)); }
    finally { setBrowseBusy(false); }
  };
  return html`<${Dialog} id="group-settings-modal" onClose=${() => actions.close(descriptor)} onSubmitHotkey=${submit} dirty=${dirty} blocked=${busy} confirmDiscard=${confirmDiscard} guard=${{ requestClose, registerClose }} resizeKey="tclaude.dash.modalSize.group-settings" title=${html`<${Words} plain=${`Group settings: ${descriptor.group}`} wizard=${`Enchant party: ${descriptor.group}`} />`}>
    <label class="cron-create-row"><span class="cron-create-label"><${Words} plain="Name" wizard="Party name" /></span><input id="group-settings-name" ...${off('rename-group')} value=${values.name} spellcheck="false" onInput=${(event) => set('name', event.currentTarget.value)}/></label>
    <label class="cron-create-row"><span class="cron-create-label"><${Words} plain="Description" wizard="Lore" /></span><input ...${off('set-group-descr')} value=${values.descr} onInput=${(event) => set('descr', event.currentTarget.value)}/></label>
    <label class="cron-create-row"><span class="cron-create-label"><${Words} plain="Default dir" wizard="Sanctum" /></span><input id="group-settings-default-cwd" ...${off('set-group-dir')} value=${values.defaultCwd} placeholder="absolute path" spellcheck="false" onInput=${(event) => set('defaultCwd', event.currentTarget.value)}/><${Button} id="group-settings-default-cwd-browse" class="dir-browse-btn" disabled=${busy || browseBusy || !!browseLock || !can('set-group-dir')} title=${browseLock ? undefined : 'Browse for a directory'} onClick=${() => { void browseDefaultCwd(); }}><${Words} plain=${browseBusy ? 'Opening…' : 'Browse…'} wizard=${browseBusy ? 'Scrying…' : 'Scry…'} /><//><${LockReason} id="group-settings-default-cwd-browse-lock" why=${browseLock}/></label>
    <label class="cron-create-row"><span class="cron-create-label"><${Words} plain="Startup context" wizard="Opening lore" /></span><textarea rows="5" ...${off('set-group-context')} value=${values.defaultContext} onInput=${(event) => set('defaultContext', event.currentTarget.value)}></textarea></label>
    <label class="cron-create-row" title="What tclaude re-injects into member agents after their context is compacted or cleared (/clear gets identity only, or nothing when off)"><span class="cron-create-label"><${Words} plain="Re-inject after compact" wizard="Memory ward" /></span><${Select} id="group-settings-reinject" ...${off('set-group-context')} value=${values.reinjectAfterCompact} onChange=${(event) => set('reinjectAfterCompact', event.currentTarget.value)}><option value="contexts">identity + startup context</option><option value="identity">identity only</option><option value="off">off</option><//></label>
    ${chatPlaces && html`<label class="cron-create-row" title="The task that an agent is started with becomes a thread there, unless who starts it says another"><span class="cron-create-label">Chat threads for tasks</span><${ChatPlaceSetting} id="group-settings-chat-start" answer=${chatPlaces} value=${values.chatStartChannel} onChange=${(value) => set('chatStartChannel', value)} /></label>`}
    <label class="cron-create-row"><span class="cron-create-label"><${Words} plain="Spawn profile" wizard="Loadout" /></span><${ProfileCombobox} id="group-settings-profile" ...${lockedField('set-group-profile')} value=${values.defaultProfile} profiles=${snap?.profiles || []} noneLabel="— none —" ariaLabel="Spawn profile" onChange=${(name) => set('defaultProfile', name)}/></label>
    <div class="cron-create-row" id="group-settings-prompts-row" title="Saved prompts that open the task brief of agents spawned into this group, in order, when the spawn's profile names none."><span class="cron-create-label">Saved prompts</span><${SavedPromptChips} id="group-settings-prompt-refs" value=${values.defaultPrompts} onChange=${(refs) => set('defaultPrompts', refs)} disabled=${busy || !!promptsLock || !can('set-group-prompts')} confirmDiscard=${confirmDiscard}/><${LockReason} id="group-settings-prompts-lock" why=${promptsLock}/></div>
    <label class="cron-create-row"><span class="cron-create-label"><${Words} plain="Sandbox profile" wizard="Ward" /></span><${ProfileCombobox} id="group-settings-sandbox-profile" ...${lockedField('set-group-sandbox-profile')} value=${values.sandboxProfile} profiles=${snap?.sandbox_profiles || []} noneLabel="— inherit global —" ariaLabel="Sandbox profile" placeholder="Type to find a sandbox profile…" onChange=${(name) => set('sandboxProfile', name)}/></label>
    <div class="cron-create-row" id="group-settings-environment-row"><span class="cron-create-label"><${Words} plain="Environment" wizard="Summoning runes" /></span><div class="cron-create-target"><div class="sbx-rows">${values.environment.map((entry, index) => html`<div class="sbx-row sbx-environment-row"><input class="sbx-env-name" ...${off('set-group-environment')} placeholder="NAME" value=${entry.name} onInput=${(event) => set('environment', values.environment.map((row, rowIndex) => rowIndex === index ? { ...row, name: event.currentTarget.value } : row))}/><input data-capture-mask class="sbx-env-value" ...${off('set-group-environment')} placeholder="value" value=${entry.value} onInput=${(event) => set('environment', values.environment.map((row, rowIndex) => rowIndex === index ? { ...row, value: event.currentTarget.value } : row))}/><${Button} size="sm" variant="ghost danger" icon=${true} aria-label="Remove variable" ...${off('set-group-environment')} onClick=${() => set('environment', values.environment.filter((_, rowIndex) => rowIndex !== index))}>×<//></div>`)}</div><div class="sbx-add-row-help"><${Button} size="sm" class="sbx-add-row" ...${off('set-group-environment')} onClick=${() => set('environment', [...values.environment, { name: '', value: '' }])}><${Words} plain="＋ add variable" wizard="✦ bind rune" /><//><${HelpDisclosure} id="group-settings-environment-help" label="Group environment variables" help=${GROUP_ENVIRONMENT_HELP} content=${html`<${Words} plain=${GROUP_ENVIRONMENT_HELP} wizard=${GROUP_ENVIRONMENT_HELP_WIZARD} />`} open=${environmentHelpOpen === 'group-settings-environment-help'} setOpen=${setEnvironmentHelpOpen} /></div></div></div>
    <label class="cron-create-row"><span class="cron-create-label"><${Words} plain="Member cap" wizard="Party limit" /></span><input type="number" min="0" ...${off('set-group-max-members')} value=${values.maxMembers} onInput=${(event) => set('maxMembers', event.currentTarget.value)}/></label>
    <label class="cron-create-row"><span class="cron-create-label"><${Words} plain="Notifications" wizard="Omens" /></span><input type="checkbox" ...${off('toggle-group-notify')} checked=${values.notifyEnabled} onChange=${(event) => set('notifyEnabled', event.currentTarget.checked)}/></label>
    <label class="cron-create-row"><span class="cron-create-label"><${Words} plain="Remote policy" wizard="Scrying policy" /></span><${OptionalSelect} id="group-settings-remote-policy" ...${off('set-group-remote-control')} value=${values.remoteControlPolicy} onChange=${(value) => set('remoteControlPolicy', value)} unsetValue="inherit" unset="inherit profile" options=${[['optin', 'opt in'], ['deny', 'deny']]}/></label>
    <label class="cron-create-row"><span class="cron-create-label"><${Words} plain="Link / attachment" wizard="Quest portal" /></span><input type="url" ...${off('group-attachment')} placeholder="https://…" value=${values.attachmentURL} onInput=${(event) => set('attachmentURL', event.currentTarget.value)}/></label>
    <label class="cron-create-row"><span class="cron-create-label"><${Words} plain="Link label" wizard="Portal name" /></span><input ...${off('group-attachment')} placeholder="optional display label" value=${values.attachmentLabel} onInput=${(event) => set('attachmentLabel', event.currentTarget.value)}/></label>
    <${ErrorBanner} id="group-settings-error" error=${error} onDismiss=${() => setError('')} />
    <div class="modal-buttons"><${Button} id="group-settings-cancel" disabled=${busy} onClick=${() => { void requestClose(); }}><${Words} plain="Cancel" wizard="Dispel" /></${Button}><span class="spacer"></span><${Button} variant="primary" id="group-settings-submit" disabled=${busy || !dirty} onClick=${submit}><${Words} plain=${busy ? 'Saving…' : 'Save settings'} wizard=${busy ? 'Enchanting…' : '✦ Enchant party'} /></${Button}></div>
  </${Dialog}>`;
}

// LaunchTargetGate opens the launch-target dialog (Move / Teleport / Clone /
// Morph / Recall home) for a row's ⚙ "Send elsewhere" item. A local clone
// hands over to the clone dialog, which owns the worktree and first-message
// choices.
function LaunchTargetGate({ descriptor, actions, snapshot }) {
  const fleet = fleetState.fleet.value;
  const self = fleet?.self || { id: descriptor.agent.node || 'local', name: 'this node' };
  const fleetActions = useMemo(() => createFleetAdminActions(), []);
  const close = () => actions.close(descriptor);
  // On a peer's page the snapshot is the peer's: this node's own groups (a
  // move's destinations) come from this node.
  const remote = globalThis.__tclaudeRemoteNode;
  const [ownGroups, setOwnGroups] = useState(null);
  useEffect(() => {
    if (!remote?.localFetch) return undefined;
    let live = true;
    remote.localFetch('/api/federation/links', { credentials: 'same-origin' })
      .then((r) => (r.ok ? r.json() : null))
      .then((d) => { if (live) setOwnGroups((d?.groups || []).map((g) => g?.name).filter(Boolean).sort()); })
      .catch(() => { if (live) setOwnGroups([]); });
    return () => { live = false; };
  }, []);
  const localGroups = remote?.localFetch ? ownGroups || [] : (snapshot?.value?.groups || []).map((g) => g.name).filter(Boolean).sort();
  return html`<${LaunchTargetDialog} agent=${descriptor.agent} self=${self} fleet=${fleet} initialMode=${descriptor.mode} peerView=${snapshot?.value?.peer_view || null}
    actions=${fleetActions} peerActions=${(node) => createPeerActionActions({ node })} localGroups=${localGroups}
    onClose=${close}
    onLocalClone=${() => { close(); actions.openClone({ conv: descriptor.agent.conv, label: descriptor.agent.name, cwd: descriptor.agent.cwd || '' }); }} />`;
}

export function ActionDialogApp({ state, actions, confirmDiscard, snapshot }) {
  const descriptor = state.view.value.dialog;
  if (!descriptor) return null;
  if (descriptor.kind === 'clone-agent') return html`<${CloneAgentDialog} key=${descriptor.launchID} descriptor=${descriptor} actions=${actions} confirmDiscard=${confirmDiscard} />`;
  if (descriptor.kind === 'reincarnate-agent') return html`<${ReincarnateAgentDialog} key=${descriptor.launchID} descriptor=${descriptor} actions=${actions} confirmDiscard=${confirmDiscard} />`;
  if (descriptor.kind === 'nest-group') return html`<${NestGroupDialog} key=${descriptor.launchID} descriptor=${descriptor} actions=${actions} confirmDiscard=${confirmDiscard} />`;
  if (descriptor.kind === 'task-link') return html`<${TaskLinkDialog} key=${descriptor.launchID} descriptor=${descriptor} actions=${actions} confirmDiscard=${confirmDiscard} />`;
  if (descriptor.kind === 'group-attachment') return html`<${GroupAttachmentDialogGate}
    descriptor=${descriptor}
    state=${state}
    snapshot=${snapshot}
    actions=${actions}
    confirmDiscard=${confirmDiscard}
  />`;
  if (descriptor.kind === 'group-settings') return html`<${GroupSettingsDialog} key=${descriptor.launchID} descriptor=${descriptor} snapshot=${snapshot} actions=${actions} confirmDiscard=${confirmDiscard} />`;
  if (descriptor.kind === 'preset-clone') return html`<${PresetCloneDialog} key=${descriptor.launchID} descriptor=${descriptor} actions=${actions} confirmDiscard=${confirmDiscard} />`;
  if (descriptor.kind === 'agent-export') return html`<${AgentExportDialog} key=${descriptor.launchID} descriptor=${descriptor} actions=${actions} confirmDiscard=${confirmDiscard} />`;
  if (descriptor.kind === 'sandbox-status') return html`<${SandboxStatusDialog} key=${descriptor.launchID} descriptor=${descriptor} snapshot=${snapshot} actions=${actions} />`;
  if (descriptor.kind === 'sandbox-impl') return html`<${SandboxImplDialog} key=${descriptor.launchID} descriptor=${descriptor} actions=${actions} confirmDiscard=${confirmDiscard} />`;
  if (descriptor.kind === 'steward-handover') return html`<${StewardHandoverDialog} key=${descriptor.launchID} descriptor=${descriptor} actions=${actions} />`;
  if (descriptor.kind === 'launch-target') return html`<${LaunchTargetGate} key=${descriptor.launchID} descriptor=${descriptor} actions=${actions} snapshot=${snapshot} />`;
  if (descriptor.kind === 'terminal-chooser') return html`<${TerminalChooserDialog} key=${descriptor.launchID} descriptor=${descriptor} actions=${actions} confirmDiscard=${confirmDiscard} />`;
  if (descriptor.kind === 'terminal-directory') return html`<${TerminalDirectoryDialog} key=${descriptor.launchID} descriptor=${descriptor} actions=${actions} confirmDiscard=${confirmDiscard} />`;
  return null;
}

export function mountActionDialogIsland({ host, state, actions, confirmDiscard, snapshot, registerCleanup }) {
  render(html`<${ActionDialogApp} state=${state} actions=${actions} confirmDiscard=${confirmDiscard} snapshot=${snapshot} />`, host);
  const unregister = registerActionDialogController(actions);
  registerCleanup(() => { state.dispose(); unregister(); render(null, host); });
}
