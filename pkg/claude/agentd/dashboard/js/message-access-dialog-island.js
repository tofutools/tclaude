import { SavedPromptPicker } from './saved-prompts.js';
import { Fragment, h, render } from 'preact';
import { useEffect, useMemo, useRef, useState } from 'preact/hooks';
import htm from 'htm';
import { Button, Select } from './ui-components.js';
import { StoredRevokeChoice, SUDO_EXTEND } from './elevated-grants.js';
import { FilterCombobox } from './filter-combobox.js';
import { AgentPickerDialog, TargetPicker } from './agent-picker.js';
import { TransferTray } from './transfer-card.js';
import { useGuardedOverlayClose } from './management-overlay.js';
import { Dialog } from './ui-dialog.js';
import { RelaunchPolicyDialog } from './relaunch-policy-dialog.js';
import { registerMessageAccessDialogController } from './message-access-dialog-controller.js';
import { isPageNode, nodeSnapshot } from './node-api.js';
import { LockReason, NodeChip } from './lock-reason.js';
import {
  DEFAULT_SUDO_POLICY, SUDO_DURATION_PRESETS, groupMembers, permissionRows,
  grantRules, knowsGrantRules, permissionScopeSeed, permissionSeed, rowsByArea, scopeChips, scopeDimOptions, scopeDimRows,
  RESOURCE_KIND_LABELS, SCOPE_CHIPS_SHOWN, SCOPE_COMBOBOX_DIMS, scopeComboItems, scopeCountText,
  SCOPE_NUMBER_DIMS, badScopeNumbers, scopeNumberValid, scopeCatalogueIndex, scopeValueLabel, umbrellaCover,
  scopeSupported, senderOnline, stewardAccessFor, sudoByAgent, sudoDurationSeconds, sudoDurationText, sudoGrantScope,
  sudoSecondsLeft, unreadableScopeSlugs, RECIPIENT_PICKS, combinePick,
  EMPTY_PERMISSION_FILTER, PERMISSION_FILTER_FACETS, PERMISSION_FILTER_FLAGS, permissionFilterActive, permissionRowMatches,
} from './message-access-dialog-model.js';
import { AgentPermissionView, useDraftSources } from './agent-permission-view.js';
import { ownRows } from './agent-permission-model.js';
import { openMemberPRs } from './pr-review-model.js';
import { PRChain } from './pr-chain.js';
import { idTooltip, shortAgentId } from './helpers.js';
import { wizWord } from './slop.js';
import { modClickText, shortcutText } from './keybindings.js';
import { Chevron } from './chevron-icon.js';

const html = htm.bind(h);

function Words({ plain, wizard }) {
  return html`<span class="theme-copy-regular">${plain}</span><span class="theme-copy-wizard">${wizard}</span>`;
}

function errorText(error) { return error?.message || String(error); }

const SAFE_AGENT_ID = /^agt_[A-Za-z0-9]{1,64}$/;

function memberSelectionKeys(member) {
  return [...new Set([member.agent_id, member.conv_id, member.key].filter(Boolean))];
}

function memberIsSelected(selection, member) {
  return memberSelectionKeys(member).some((key) => selection.has(key));
}

function ErrorLine({ id, value, className = 'cron-create-error ui-error-box' }) {
  return html`<div id=${id} class=${className} role="alert">${value || ''}</div>`;
}

function fieldSubmit(submit) {
  return (event) => {
    if (event.key !== 'Enter' || (!event.ctrlKey && !event.metaKey) || event.isComposing || event.keyCode === 229) return;
    event.preventDefault();
    void submit();
  };
}

function operatorFileName(file, index) {
  return file?.name || `pasted-image-${index + 1}.png`;
}

function OperatorAttachmentList({ files, busy, remove }) {
  return html`<ul class="spawn-attachments-list" id="operator-message-attachments-list">
    ${files.map((file, index) => html`<li key=${`${index}:${operatorFileName(file, index)}:${file?.size || 0}`}>
      <span class="att-name">${operatorFileName(file, index)}</span>
      <span class="att-size">${file?.size || 0} B</span>
      <button data-ui-exempt type="button" class="att-remove" disabled=${busy}
        aria-label=${`Remove ${operatorFileName(file, index)}`} onClick=${() => remove(index)}>✕</button>
    </li>`)}
  </ul>`;
}

function OperatorMessageDialog({ descriptor, state, actions, confirmDiscard }) {
  const { requestClose, registerClose } = useGuardedOverlayClose();
  const [subject, setSubject] = useState('');
  const [body, setBody] = useState('');
  const [files, setFiles] = useState([]);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState('');
  const busyRef = useRef(false);
  const bodyRef = useRef(null);
  const fileInputRef = useRef(null);
  const allLive = !!descriptor.allLive;
  // Another node's agent takes text only: the peer's message route carries
  // no attachment upload.
  const textOnly = allLive || !!descriptor.node;
  const dirty = !!subject || !!body || files.length > 0;

  const addFiles = (incoming) => {
    if (busyRef.current) return;
    setFiles((current) => [...current, ...Array.from(incoming || []).filter(Boolean)].slice(0, 8));
  };
  const removeFile = (index) => {
    if (busyRef.current) return;
    setFiles((current) => current.filter((_, candidate) => candidate !== index));
  };
  const submit = async () => {
    if (busyRef.current) return;
    const draft = Object.freeze({
      to: descriptor.agent,
      subject,
      body,
      files: Object.freeze([...files]),
      ...(allLive ? { allLive: true } : {}),
      ...(descriptor.node ? { node: descriptor.node } : {}),
    });
    setError('');
    if (!draft.body.trim() && (textOnly || !draft.files.length)) {
      setError(allLive ? 'Write an announcement.' : 'Write a message or attach a file.');
      return;
    }
    busyRef.current = true;
    setBusy(true);
    try {
      await actions.sendOperatorMessage(draft);
      state.close();
    } catch (cause) {
      setError(errorText(cause));
    } finally {
      busyRef.current = false;
      setBusy(false);
    }
  };

  return html`<${Dialog}
    id="operator-message-modal"
    overlayClass="operator-message-overlay"
    dialogClass="cron-create-modal operator-message-modal"
    describedby="operator-message-desc"
    onClose=${state.close}
    onSubmitHotkey=${submit}
    dirty=${dirty}
    blocked=${busy}
    confirmDiscard=${confirmDiscard}
    resizeKey="tclaude.dash.modalSize.operator-message"
    initialFocusRef=${bodyRef}
    guard=${{ requestClose, registerClose }}
    guardBackdropDrag=${true}
    onPaste=${(event) => {
      if (textOnly) return;
      const pasted = Array.from(event.clipboardData?.files || []);
      if (!pasted.length) return;
      event.preventDefault();
      addFiles(pasted);
    }}
    onDragOver=${(event) => {
      if (textOnly) return;
      if (event.dataTransfer?.types?.includes('Files')) event.preventDefault();
    }}
    onDrop=${(event) => {
      if (textOnly) return;
      const dropped = Array.from(event.dataTransfer?.files || []);
      if (!dropped.length) return;
      event.preventDefault();
      addFiles(dropped);
    }} title=${html`<${Words}
      plain=${allLive ? 'Announce to all live agents' : 'Send message to agent'}
      wizard=${allLive ? '📯 Proclaim to all channeling heroes' : '✒ Send a missive to the hero'}/><${NodeChip} name=${descriptor.node ? descriptor.nodeName || descriptor.node.slice(0, 13) : ''}/>`}>
    <p class="modal-hint ui-hint" id="operator-message-desc"><${Words}
      plain=${allLive
        ? 'Sent once to every agent that is live when you submit. Offline agents are not queued.'
        : 'Queued through the agent mailbox, so incoming agent output cannot interfere with what you type.'}
      wizard=${allLive
        ? 'Sounded once to every hero channeling when you proclaim; slumbering heroes will not be stirred.'
        : "Sealed into the hero's mailbox, beyond the meddling of terminal omens."}/></p>
    <div class="cron-create-row"><span class="cron-create-label"><${Words} plain="To" wizard="Hero"/></span>
      <div class="cron-create-target"><strong id="operator-message-to" title=${allLive ? 'Roster recalculated when sent' : descriptor.agent}>${descriptor.label}</strong></div></div>
    <label class="cron-create-row"><span class="cron-create-label"><${Words} plain="Subject" wizard="Seal"/></span>
      <input id="operator-message-subject" type="text" maxlength="256" placeholder="optional" autocomplete="off"
        value=${subject} readOnly=${busy} onInput=${(event) => setSubject(event.currentTarget.value)}/></label>
    <label class="cron-create-row operator-message-body-row"><span class="cron-create-label"><${Words} plain="Message" wizard="Missive"/></span>
      <textarea ref=${bodyRef} id="operator-message-body" rows="6" maxlength="16384"
        placeholder=${`Message text — ${shortcutText('dialog-submit')} to send`} spellcheck=${true} value=${body} readOnly=${busy}
        onInput=${(event) => setBody(event.currentTarget.value)}></textarea></label>
    <${SavedPromptPicker} value=${body} onChange=${setBody} textareaRef=${bodyRef}
      disabled=${busy} confirmDiscard=${confirmDiscard}/>
    ${!textOnly && html`<div class="cron-create-row"><span class="cron-create-label"><${Words} plain="Attachments" wizard="Enclosures"/></span>
      <div class="cron-create-target spawn-attachments"><div class="spawn-attachments-controls">
        <${Button} id="operator-message-attach-btn" disabled=${busy}
          onClick=${() => fileInputRef.current?.click()}><${Words} plain="📎 Attach files…" wizard="📎 Bind relics…"/><//>
        <input ref=${fileInputRef} type="file" id="operator-message-attach-input" multiple hidden disabled=${busy}
          onChange=${(event) => { addFiles(event.currentTarget.files); event.currentTarget.value = ''; }}/>
        <span class="spawn-attachments-hint ui-hint"><${Words} plain="…or drag files here / paste a screenshot" wizard="…or draw relics here / paste a captured vision"/></span>
      </div><${OperatorAttachmentList} files=${files} busy=${busy} remove=${removeFile}/></div></div>`}
    <${ErrorLine} id="operator-message-error" value=${error}/>
    <div class="modal-buttons"><${Button} id="operator-message-cancel" disabled=${busy} onClick=${() => { void requestClose(); }}><${Words} plain="Cancel" wizard="Dispel"/></${Button}>
      <span class="spacer"></span><${Button} variant="primary" class="operator-message-submit" id="operator-message-submit" disabled=${busy} onClick=${submit}>
        <${Words} plain=${busy ? 'Queueing…' : allLive ? 'Announce' : 'Send'} wizard=${busy ? '✒ Sending missive…' : allLive ? '📯 Proclaim' : '✒ Send missive'}/></${Button}></div>
  </${Dialog}>`;
}

function useLiveTheme() {
  const [, setRevision] = useState(0);
  useEffect(() => {
    const refreshThemeCopy = () => setRevision((value) => value + 1);
    document.addEventListener('tclaude:wizard', refreshThemeCopy);
    return () => document.removeEventListener('tclaude:wizard', refreshThemeCopy);
  }, []);
}

function MessageDialog({ descriptor, state, actions, snapshot, confirmDiscard }) {
  const { requestClose, registerClose } = useGuardedOverlayClose();
  useLiveTheme();
  const initial = descriptor.prefill || {};
  const scopedGroup = initial.targetMode === 'group' && initial.groupName ? initial.groupName : '';
  const [from, setFrom] = useState(initial.from || '');
  const [target, setTarget] = useState(() => ({
    mode: initial.targetMode === 'group' ? 'group' : 'solo', target: initial.target || '',
    groupName: initial.groupName || '', scopeGroup: '',
  }));
  const [subject, setSubject] = useState('');
  const [body, setBody] = useState('');
  const [role, setRole] = useState(initial.role || '');
  // preset 'online' (the default) or 'all' follows live membership and
  // presence; null means the operator hand-picked `selected`, which is then
  // retained across live updates.
  const [preset, setPreset] = useState('online');
  const [selected, setSelected] = useState(() => new Set());
  const [busy, setBusy] = useState(false);
  const busyRef = useRef(false);
  const bodyRef = useRef(null);
  const [error, setError] = useState('');
  const members = scopedGroup ? groupMembers(snapshot, scopedGroup) : [];
  // On a peer that does not trust this node unrestricted, its messaging
  // grant delivers one agent at a time, from this node's operator: the same
  // dialog, with what it withholds locked and the reason on the 🔒.
  const remotePage = globalThis.__tclaudeRemoteNode?.id && !descriptor.node;
  const nodeName = descriptor.nodeName || (descriptor.node && !isPageNode(descriptor.node) ? descriptor.node.slice(0, 13) : '')
    || (remotePage ? globalThis.document?.documentElement?.dataset?.remoteNodeName || 'this peer' : '');
  const restricted = !!snapshot?.peer_view && snapshot.peer_view.level !== 'unrestricted';
  const lock = restricted ? {
    from: `${nodeName || 'This peer'} delivers it from you, the operator. Sending as one of its agents needs its unrestricted trust.`,
    role: `${nodeName || 'This peer'} delivers to each ticked member under its messaging grant; a role filter needs its unrestricted trust.`,
    group: `Multicast to a whole group needs ${nodeName || 'this peer'}'s unrestricted trust. Its group's ✉ button messages the members it shares.`,
  } : {};
  const groupExists = !scopedGroup || (snapshot?.groups || []).some((group) => group.name === scopedGroup);
  const selectedMembers = preset === 'all' ? members
    : preset === 'online' ? members.filter((member) => member.online)
      : members.filter((member) => memberIsSelected(selected, member));
  const selectedKeys = new Set(selectedMembers.map((member) => member.key));
  const pickCounts = new Map(RECIPIENT_PICKS.map((pick) => [pick.key, members.filter(pick.test).length]));
  const initialMode = initial.targetMode === 'group' ? 'group' : 'solo';
  const dirty = from !== (initial.from || '') || !!subject || !!body || role !== (initial.role || '') || preset !== 'online' || (!scopedGroup && (
    target.mode !== initialMode || target.target !== (initial.target || '') || target.groupName !== (initial.groupName || '')
  ));
  const chooseFrom = async () => {
    const picked = await state.pickAgent({ title: 'Pick sender', identity: 'agent' });
    if (picked) setFrom(picked);
  };
  const choose = (picked) => { setSelected(new Set(picked.flatMap(memberSelectionKeys))); setPreset(null); };
  const toggleMember = (member, checked) => {
    const next = new Set(selectedMembers.flatMap(memberSelectionKeys));
    for (const key of memberSelectionKeys(member)) {
      if (checked) next.add(key); else next.delete(key);
    }
    setSelected(next); setPreset(null);
  };
  // Shift-click extends the ticked set (OR), Ctrl/⌘-click narrows it (AND),
  // a plain click replaces it. A plain "online" keeps following presence.
  const applyPick = (pick, event) => {
    const how = event.shiftKey ? 'add' : (event.ctrlKey || event.metaKey) ? 'narrow' : 'only';
    if (how === 'only' && pick.key === 'online') { setPreset('online'); return; }
    choose(combinePick(members, selectedMembers, pick, how));
  };
  const submit = async () => {
    if (busyRef.current) return;
    setError('');
    if (!body) { setError(wizWord('Body is required (the message text to send).', 'Missive text is required.')); return; }
    let to = '', explicit = null;
    if (scopedGroup) {
      if (!groupExists) { setError(`Group “${scopedGroup}” no longer exists — choose a new launcher context.`); return; }
      if (!selectedMembers.length) { setError(wizWord('Pick at least one recipient — tick the members this message should reach.', 'Pick at least one recipient — tick the heroes this missive should reach.')); return; }
      to = `group:${scopedGroup}`;
      if (preset !== 'all') explicit = selectedMembers.map((member) => member.agent_id || member.conv_id);
    } else if (target.mode === 'group') {
      if (!target.groupName) { setError(wizWord('Pick a group from the dropdown (or create one first via the Groups tab).', 'Pick a party from the dropdown (or form one first via the Parties tab).')); return; }
      if (!(snapshot?.groups || []).some((group) => group.name === target.groupName)) {
        setError(`Group “${target.groupName}” no longer exists — it was not retargeted.`); return;
      }
      to = `group:${target.groupName}`;
    } else {
      to = target.target.trim();
      if (!to) { setError(wizWord('Target is required — type a title / conv-id or use 🔍 to pick.', 'Recipient is required — name a hero or use 🔍 to pick.')); return; }
    }
    if (restricted) {
      if (!scopedGroup && target.mode === 'group') { setError(lock.group); return; }
      // The peer's route takes an agent ID only.
      const agentID = (value) => (SAFE_AGENT_ID.test(value) ? value : (snapshot?.agents || [])
        .find((agent) => agent.title === value || agent.conv_id === value)?.agent_id || '');
      const recipients = scopedGroup ? selectedMembers.map((member) => member.agent_id).filter((id) => SAFE_AGENT_ID.test(id || '')) : [agentID(to)].filter(Boolean);
      if (!recipients.length) { setError(scopedGroup ? 'None of the ticked members has an agent ID the peer can address.' : 'Pick the agent with 🔍: the peer addresses it by its agent ID.'); return; }
      const skipped = scopedGroup ? selectedMembers.length - recipients.length : 0;
      busyRef.current = true;
      setBusy(true);
      try {
        const { failed } = await actions.sendDirectMessages(recipients, { subject: subject.trim(), body }, descriptor.node || '');
        if (!failed.length && !skipped) { state.close(); return; }
        // Keep the draft, ticked for exactly the members it did not reach.
        if (scopedGroup) { setSelected(new Set(failed.map((item) => item.to))); setPreset(null); }
        setError([
          ...failed.map((item) => `${members.find((member) => member.agent_id === item.to)?.title || item.to}: ${item.error}`),
          ...(skipped ? [`${skipped} member${skipped === 1 ? '' : 's'} without an agent ID skipped`] : []),
        ].join('; '));
      } catch (cause) { setError(errorText(cause)); }
      finally { busyRef.current = false; setBusy(false); }
      return;
    }
    // A blank From multicasts AS THE OPERATOR (tagged "human operator"); a solo
    // send still needs a sender agent to attribute and reply to.
    const isGroup = to.startsWith('group:');
    if (!from.trim() && !isGroup) {
      setError(wizWord('From is required for a solo message — leave it blank only to multicast to a group as you, the operator.', 'A sending hero is required for a solo missive — leave it blank only to multicast to a party as yourself.'));
      return;
    }
    busyRef.current = true;
    setBusy(true);
    try {
      const payload = { to, subject: subject.trim(), body };
      if (from.trim()) payload.from = from.trim();
      if (explicit) payload.members = explicit;
      if (isGroup && role.trim()) payload.role = role.trim();
      await actions.sendMessage(payload, descriptor.node || '');
      state.close();
    } catch (cause) { setError(errorText(cause)); }
    finally { busyRef.current = false; setBusy(false); }
  };
  return html`<${Dialog} id="message-create-modal"
    onClose=${state.close} dirty=${dirty} blocked=${busy} confirmDiscard=${confirmDiscard}
    initialFocusRef=${bodyRef} guard=${{ requestClose, registerClose }} title=${html`<${Words}
      plain=${scopedGroup ? `Send a message to group “${scopedGroup}”` : 'Send a message'}
      wizard=${scopedGroup ? `Send a missive to party “${scopedGroup}”` : 'Send a missive'}/><${NodeChip} name=${nodeName}/>`}>
    <p id="message-create-desc" class="modal-hint ui-hint"><${Words}
      plain=${scopedGroup ? `Delivers one immediate message to the members of “${scopedGroup}” ticked below. Leave From blank to send it as you, the operator.` : 'Delivers one immediate message to a single agent, or multicasts it to every member of a group. Leave From blank on a group send to multicast as you, the operator.'}
      wizard=${scopedGroup ? `Delivers one immediate missive to the heroes of “${scopedGroup}” ticked below. Leave the sender blank to send it as yourself.` : 'Delivers one immediate missive to a hero, or multicasts it to every hero in a party. Leave the sender blank on a party send to multicast as yourself.'}/></p>
    <label class="cron-create-row"><span class="cron-create-label" title="Leave blank to multicast as the human operator; a solo message needs a sender agent">From</span><div class="cron-create-target"><div class=${`cron-target-input-row${lock.from ? ' locked-field' : ''}`}>
      <input id="message-create-from" type="text" value=${lock.from ? '' : from} placeholder=${lock.from ? 'you (the operator)' : 'blank = you (the operator) · or a sender: agt_ id / title / conv-id'}
        disabled=${!!lock.from} autocomplete="off" spellcheck="false" onInput=${(event) => setFrom(event.currentTarget.value)} />
      <${Button} id="message-create-from-pick" title="Pick from the agent / hero list" disabled=${!!lock.from} onClick=${chooseFrom}>🔍<//>
    </div><${LockReason} id="message-create-from-lock" why=${lock.from}/></div></label>
    ${!scopedGroup ? html`<label class="cron-create-row" id="message-create-target-row"><span class="cron-create-label"><${Words} plain="Target" wizard="Recipient"/></span>
      <${TargetPicker} prefix="message-create" value=${target} onChange=${setTarget} snapshot=${snapshot} groupLocked=${lock.group || ''} LockReason=${LockReason}
        onPick=${async () => {
          const picked = await state.pickAgent({ title: 'Pick target', identity: 'agent' });
          if (picked) setTarget((current) => ({ ...current, target: picked }));
        }}/>
    </label>` : html`<div class="cron-create-row" id="message-create-group-row"><span class="cron-create-label">Recipients</span><div class="cron-create-target">
      <p class="cleanup-hint ui-hint" id="message-create-group-hint">${groupExists
        ? `${members.length} current member${members.length === 1 ? '' : 's'} — ${preset === 'online' ? 'online members selected, following live presence; tick an offline member to queue it in their inbox.'
          : preset === 'all' ? 'all selected follows live membership.' : 'custom selection is retained across live updates.'}`
        : `Group “${scopedGroup}” is missing; sending is blocked.`}</p>
      <div class="cleanup-toolbar recipient-picks" id="message-create-picks"><${Button} size="sm" id="message-create-members-all" onClick=${() => setPreset('all')}>all<//>
        <${Button} size="sm" id="message-create-members-none" onClick=${() => choose([])}>none<//>
        ${RECIPIENT_PICKS.map((pick) => html`<${Button} size="sm" key=${pick.key} pressed=${preset === pick.key} id=${`message-create-pick-${pick.key}`}
          class=${`recipient-pick${preset === pick.key ? ' active' : ''}`} disabled=${!pickCounts.get(pick.key)}
          title=${`${pick.title}. Click: only these · Shift-click: add · ${modClickText()}: narrow`}
          onClick=${(event) => applyPick(pick, event)}>${pick.label} <span class="recipient-pick-count">${pickCounts.get(pick.key)}</span><//>`)}
        <span class="spacer"></span><span class="cleanup-count" id="message-create-members-count">${selectedMembers.length} of ${members.length} selected</span></div>
      <div class="cleanup-list" id="message-create-members">${members.length ? members.map((member) => html`<div class=${`cleanup-row${member.online ? '' : ' recipient-offline'}`} key=${member.key}><label>
        <input name="message-access-dialog-island-input" type="checkbox" data-conv=${member.conv_id} checked=${selectedKeys.has(member.key)}
          onChange=${(event) => toggleMember(member, event.currentTarget.checked)} />
        <span class=${`ui-tag cleanup-badge ${member.online ? 'online' : 'offline'}`}>${member.online ? 'online' : 'offline'}</span>
        <span class="title">${member.title || '(untitled)'}</span><span class="id" title=${idTooltip(member.agent_id, member.conv_id)}>${shortAgentId(member.agent_id, member.conv_id)}</span>
      </label>${openMemberPRs(member).length
        // Outside the <label>: a click inside a PR hover panel must not toggle the recipient.
        ? html`<span class="recipient-prs">${openMemberPRs(member).map((pr) => html`<${PRChain} key=${pr.url} pr=${pr} />`)}</span>` : null}</div>`) : html`<div class="ui-empty-block">no members in this group</div>`}</div>
      <p class="cleanup-hint ui-hint recipient-picks-hint">Quick select: click = only these · Shift-click = add · ${modClickText()} = narrow</p>
    </div></div>`}
    ${(scopedGroup || target.mode === 'group') && html`<label class="cron-create-row" id="message-create-role-row"><span class="cron-create-label"
      title="Optional group role filter; blank or all reaches every selected member"><${Words} plain="Role filter" wizard="Class filter"/></span>
      <span class="cron-create-target"><input id="message-create-role" type="text" value=${lock.role ? '' : role} placeholder="optional — blank / all = entire target (e.g. dev)"
        class=${lock.role ? 'locked-field' : ''} disabled=${!!lock.role} autocomplete="off" spellcheck="false" onInput=${(event) => setRole(event.currentTarget.value)} /><${LockReason} id="message-create-role-lock" why=${lock.role}/></span></label>`}
    <label class="cron-create-row"><span class="cron-create-label">Subject</span><input id="message-create-subject" type="text" maxlength="100"
      value=${subject} placeholder="optional, shows in inbox listings" autocomplete="off" spellcheck="false" onInput=${(event) => setSubject(event.currentTarget.value)} /></label>
    <label class="cron-create-row"><span class="cron-create-label"><${Words} plain="Body" wizard="Missive"/></span><textarea ref=${bodyRef} id="message-create-body" rows="4"
      value=${body} placeholder=${wizWord('message text (required)', 'missive text (required)')} spellcheck="false" onInput=${(event) => setBody(event.currentTarget.value)} onKeyDown=${fieldSubmit(submit)}></textarea></label>
    <${ErrorLine} id="message-create-error" value=${error}/>
    <div class="modal-buttons"><${Button} id="message-create-cancel" disabled=${busy} onClick=${() => { void requestClose(); }}><${Words} plain="Cancel" wizard="Dispel"/></${Button}>
      <span class="spacer"></span><${Button} variant="primary" id="message-create-submit" disabled=${busy || (scopedGroup && (!groupExists || !selectedMembers.length))} onClick=${submit}>
        <${Words} plain=${busy ? 'Sending…' : 'Send'} wizard=${busy ? 'Sending…' : '✒ Send missive'}/></${Button}></div>
  </${Dialog}>`;
}

function HumanReplyDialog({ descriptor, state, actions, snapshot, confirmDiscard }) {
  const { requestClose, registerClose } = useGuardedOverlayClose();
  const context = descriptor.context || {};
  const [body, setBody] = useState('');
  const [files, setFiles] = useState([]);
  const [busy, setBusy] = useState(false);
  const busyRef = useRef(false);
  const fileInputRef = useRef(null);
  const bodyRef = useRef(null);
  const [error, setError] = useState('');
  const [serverOffline, setServerOffline] = useState(false);
  useEffect(() => { setServerOffline(false); }, [snapshot]);
  // A notification on another node is answered through that node
  // (context.send, its human-inbox reply): the sender's liveness comes from
  // that node's view, and the reply carries text only.
  const remote = typeof context.send === 'function';
  const online = !serverOffline && (remote ? context.online !== false : senderOnline(snapshot, context.agent || '', context.conv || ''));
  const label = context.label || context.conv || '(agent)';
  const addFiles = (incoming) => {
    if (busyRef.current || remote) return;
    setFiles((current) => [...current, ...Array.from(incoming || []).filter(Boolean)].slice(0, 8));
  };
  const removeFile = (index) => {
    if (busyRef.current) return;
    setFiles((current) => current.filter((_, candidate) => candidate !== index));
  };
  const submit = async () => {
    if (busyRef.current) return;
    const clean = body.trim(); setError('');
    if (!clean && !files.length) { setError(remote ? 'Write a reply.' : 'Write a reply or attach a file.'); return; }
    if (!online) { setError('The agent is offline — it has no live session to receive a reply.'); return; }
    busyRef.current = true;
    setBusy(true);
    try {
      if (remote) await context.send(clean);
      else await actions.replyHuman({ id: Number(context.id), body: clean, files: [...files], label });
      state.close();
    }
    catch (cause) { if (cause?.code === 'offline') setServerOffline(true); setError(errorText(cause)); }
    finally { busyRef.current = false; setBusy(false); }
  };
  return html`<${Dialog} id="human-reply-modal"
    onClose=${state.close} dirty=${!!body || files.length > 0} blocked=${busy} confirmDiscard=${confirmDiscard}
    initialFocusRef=${bodyRef} guard=${{ requestClose, registerClose }} guardBackdropDrag=${true}
    onPaste=${(event) => {
      const pasted = Array.from(event.clipboardData?.files || []);
      if (!pasted.length) return;
      event.preventDefault();
      addFiles(pasted);
    }}
    onDragOver=${(event) => {
      if (event.dataTransfer?.types?.includes('Files')) event.preventDefault();
    }}
    onDrop=${(event) => {
      const dropped = Array.from(event.dataTransfer?.files || []);
      if (!dropped.length) return;
      event.preventDefault();
      addFiles(dropped);
    }} title=${html`<span class="human-reply-title-regular">Reply to agent</span><span class="human-reply-title-wizard">✒ Answer the hero</span>`}>
    <p id="human-reply-desc" class="modal-hint ui-hint">${remote
      ? `Sent through ${context.nodeName || 'its node'}, which queues your answer in this agent's inbox for delivery when its pane is ready. The agent sees it comes from this node's operator.`
      : "Queues your answer in this agent's inbox for delivery when its pane is ready. Delivered as a message from you, the operator."}</p>
    <label class="cron-create-row"><span class="cron-create-label">To</span><div class="cron-create-target"><div id="human-reply-to">
      <div class="human-reply-to-name">${label}${remote && context.nodeName ? ` on ${context.nodeName}` : ''}</div>${context.subject ? html`<div class="human-reply-to-subject">re: ${context.subject}</div>` : null}
    </div><div id="human-reply-status" class=${`human-reply-status ${online ? 'online' : 'offline'}`}>${online
      ? '🟢 Online — your reply will be queued and delivered when its pane is ready.'
      : '⚫ Offline — this agent has no live session, so it can’t receive a reply. Replying is disabled until it’s back online.'}</div></div></label>
    <label class="cron-create-row"><span class="cron-create-label">Reply</span><textarea ref=${bodyRef} id="human-reply-body" rows="4" value=${body}
      placeholder=${`your reply — ${shortcutText('dialog-submit')} to send`} spellcheck="false" onInput=${(event) => setBody(event.currentTarget.value)} onKeyDown=${fieldSubmit(submit)}></textarea></label>
    ${!remote && html`<div class="cron-create-row"><span class="cron-create-label">Attachments</span>
      <div class="cron-create-target spawn-attachments"><div class="spawn-attachments-controls">
        <${Button} id="human-reply-attach-btn" disabled=${busy}
          onClick=${() => fileInputRef.current?.click()}>📎 Attach files…<//>
        <input ref=${fileInputRef} type="file" id="human-reply-attach-input" multiple hidden disabled=${busy}
          onChange=${(event) => { addFiles(event.currentTarget.files); event.currentTarget.value = ''; }}/>
        <span class="spawn-attachments-hint ui-hint">…or drag files here / paste a screenshot</span>
      </div><${OperatorAttachmentList} files=${files} busy=${busy} remove=${removeFile}/></div></div>`}
    <${ErrorLine} id="human-reply-error" value=${error}/><div class="modal-buttons">
      <${Button} id="human-reply-cancel" disabled=${busy} onClick=${() => { void requestClose(); }}>Cancel</${Button}><span class="spacer"></span>
      <${Button} variant="primary" id="human-reply-submit" disabled=${busy || !online} onClick=${submit}>${busy ? 'Sending…' : 'Send reply'}</${Button}>
    </div>
  </${Dialog}>`;
}

// ScopeSummary is the row's read-at-a-glance scope: one chip per constrained
// dimension, or an explicit "unscoped" marker. Saying "unscoped" out loud
// matters — a granted slug with no chips would otherwise read as "scope not
// loaded" rather than "this grant applies everywhere".
//
// It rides ON the tristate line rather than under the slug, so a row reads
// left-to-right as "this slug, narrowed to this, granted". The effective
// source that used to sit at the right edge moves into the drawer: the row
// cannot carry chips AND that column at this dialog's width without one of
// them truncating, and the chips are the part that changes what the grant
// actually does.
function ScopeSummary({ scope }) {
  const chips = scopeChips(scope);
  return html`<span class="perm-scope-chips">
    ${chips.length
    // The title carries the full text: a long matcher (a git remote pattern,
    // a long group name) is ellipsized in the row rather than allowed to
    // squeeze the slug column, and hover has to still answer "narrowed to what?".
    // Past three matchers the chip counts the rest, and its title stops at
    // twenty: a grant naming hundreds of resources is still one chip.
    ? chips.map((chip) => (chip.number ? html`<${NumberChip} key=${chip.dim} chip=${chip} />` : html`<span key=${chip.dim} class="perm-scope-chip"
      title=${`${chip.dim} = ${chip.values.slice(0, 20).join(', ')}${chip.values.length > 20 ? `, … (${chip.values.length} in all)` : ''}`}><span class="dim">${chip.dim}=</span>${chip.values.length > 3
        ? `${chip.values.slice(0, 2).join(', ')} +${chip.values.length - 2} more` : chip.values.join(', ')}</span>`))
    : html`<span class="perm-scope-chip unscoped" title="This grant applies to every target — add a scope to narrow it">unscoped</span>`}
  </span>`;
}

// NumberChip is not there while the number is wrong: the field says so.
const NumberChip = ({ chip }) => (scopeNumberValid(chip.values) ? html`<span class="perm-scope-chip" title=${`${chip.number} ${SCOPE_NUMBER_DIMS[chip.dim].after}`}>${chip.number}</span>` : null);

// ScopeTwisty is the row's disclosure control. Every row in a dialog that has
// any scopable slug gets the gutter so the list stays aligned; a row with
// nothing to disclose gets an inert placeholder rather than a dead control.
function ScopeTwisty({ scopable, open, toggle, slug }) {
  if (!scopable) return html`<span class="perm-scope-twisty empty" aria-hidden="true"></span>`;
  return html`<button data-ui-exempt type="button" class="perm-scope-twisty" aria-expanded=${open ? 'true' : 'false'}
    aria-label=${`${open ? 'Hide' : 'Add or edit'} scopes for ${slug}`}
    title=${open ? 'Hide scopes' : 'Add or edit scopes: narrow this grant to particular targets'}
    onClick=${toggle}><svg class="perm-scope-chevron" viewBox="0 0 16 16" aria-hidden="true"><path d="M6 3l5 5-5 5"/></svg></button>`;
}

// PermissionFilter is the editor's slug filter with its own clear control.
// Escape empties a non-empty filter and stops there, so the dialog's Escape
// only closes it once the filter is already empty. The focus move matters
// because the clear button unmounts with the text it cleared.
function PermissionFilter({ value, onChange, placeholder = 'Filter slugs…' }) {
  const inputRef = useRef(null);
  return html`<div class="perm-edit-filter"><input ref=${inputRef} id="perm-edit-filter" type="text" value=${value} placeholder=${placeholder} autocomplete="off" spellcheck="false"
    onInput=${(event) => onChange(event.currentTarget.value)}
    onKeyDown=${(event) => { if (event.key === 'Escape' && value) { event.preventDefault(); event.stopPropagation(); onChange(''); } }} />
    ${value && html`<button type="button" data-ui-exempt id="perm-edit-filter-clear" title="Clear filter" aria-label="Clear filter"
      onClick=${() => { onChange(''); inputRef.current?.focus(); }}>×</button>`}</div>`;
}

// PermissionFacets are the editor's composable filters, under the slug
// filter: one segmented choice per facet and a toggle per flag. Facets AND
// together and with the text, so "write slugs it holds" is Kind write plus
// Holds yes. The count says how much the filters hide, and Clear drops them
// all but leaves the text, which has its own ×.
function PermissionFacets({ value, onChange, shown, total, only = null }) {
  const pick = (key, option) => onChange({ ...value, [key]: option });
  const toggle = (key) => onChange({
    ...value, flags: value.flags.includes(key) ? value.flags.filter((item) => item !== key) : [...value.flags, key],
  });
  const active = permissionFilterActive(value);
  return html`<div class="perm-edit-facets" id="perm-edit-facets" role="group" aria-label="Filter permissions">
    ${PERMISSION_FILTER_FACETS.filter((facet) => !only || only.includes(facet.key)).map((facet) => html`<span key=${facet.key} class="perm-facet" data-facet=${facet.key}>
      <span class="perm-facet-label">${facet.label}</span>
      <div class="ui-seg" role="group" aria-label=${facet.label}>${facet.options.map(([option, label, title]) => html`<${Button} size="sm" key=${option}
        data-option=${option} pressed=${(value[facet.key] || 'any') === option} class=${(value[facet.key] || 'any') === option ? 'active' : ''}
        title=${title} onClick=${() => pick(facet.key, option)}>${label}<//>`)}</div></span>`)}
    <span class="perm-facet perm-facet-flags"><span class="perm-facet-label">Only</span>
      <div class="ui-seg" role="group" aria-label="Only">${PERMISSION_FILTER_FLAGS.map((flag) => html`<${Button} size="sm" key=${flag.key}
      data-flag=${flag.key} pressed=${value.flags.includes(flag.key)} class=${value.flags.includes(flag.key) ? 'active' : ''}
      title=${`${flag.title}. Each is a toggle; on together they all apply`} onClick=${() => toggle(flag.key)}>${flag.label}<//>`)}</div></span>
    <span class="spacer"></span>
    <span class="perm-facet-count ui-hint" id="perm-edit-facet-count">${shown === total ? `${total} slugs` : `${shown} of ${total}`}</span>
    ${active && html`<${Button} size="sm" variant="ghost" id="perm-edit-facets-clear" title="Drop every filter here; the text filter stays"
      onClick=${() => onChange(EMPTY_PERMISSION_FILTER)}>Clear<//>`}
  </div>`;
}

// ScopeDimEditor edits ONE dimension's matcher list. It is deliberately
// ignorant of which dimension it is: the label, the suggestions and the
// selectors all arrive from the daemon, so a dimension added by a later phase
// is editable here the moment the daemon advertises it.
//
// Every dimension, however short its catalogue, is one type-to-filter box
// (tcl-4wt1wu) that also takes a typed value: the ONLY way to narrow a
// dimension the daemon has no catalogue for (remote, process_template,
// target_agent). So a typed value must not depend on the operator knowing to
// press Enter: it commits on Enter or when the box is left, and onDraft
// reports whatever is still uncommitted so Save can flush it instead of
// silently discarding it. A box that leaves the screen without committing
// withdraws its draft (ScopeDimCombobox's unmount cleanup), so what Save
// writes is always what the dialog was showing.
function ScopeDimEditor(props) {
  if (Object.hasOwn(SCOPE_NUMBER_DIMS, props.dim)) return html`<${ScopeDimNumber} ...${props} />`;
  return html`<${ScopeDimCombobox} ...${props} />`;
}

// ScopeDimNumber edits a limit. What is typed is the value at once, also when it is no
// number: Save refuses that, where dropping it would store the grant without its limit.
function ScopeDimNumber({ dim, values, onChange, declared = true }) {
  const { before, after, hint } = SCOPE_NUMBER_DIMS[dim];
  const bad = !scopeNumberValid(values);
  return html`<div class="perm-scope-dim" data-dim=${dim}>
    <${ScopeDimLabel} dim=${dim} declared=${declared} />
    <div class="perm-scope-dim-body">
      <label class="perm-scope-number">${before} <input type="text" inputmode="numeric" name=${`perm-scope-${dim}`} value=${values.join(', ')} autocomplete="off" aria-invalid=${bad}
        onInput=${(event) => { const typed = event.currentTarget.value.trim(); onChange(typed ? [typed] : []); }} /> ${after}</label>
      <div class=${`perm-scope-hint ui-hint${bad ? ' bad' : ''}`}>${bad ? 'A whole number from 1, or nothing.' : hint}</div>
    </div>
  </div>`;
}

function ScopeDimLabel({ dim, declared }) {
  return html`<span class="perm-scope-dim-label"><code>${dim}</code>${declared ? null : html` <span class="perm-scope-stale"
      title="This slug no longer accepts this dimension. Saving is refused until it is emptied.">⚠ not accepted</span>`}</span>`;
}

// ScopeDimCombobox edits a dimension's values: the snapshot catalogue the
// daemon offers, or for resource= and peer= the catalogue it serves on demand, loaded
// once when the drawer opens. It is the shared FilterCombobox, so nothing
// here renders more than a handful of rows however many values there are. A
// value the catalogue does not list is typed and committed with Enter, or by
// leaving the box, and the daemon validates it on save.
//
// Text still in the box is reported as this dimension's draft, so Save folds
// it in rather than writing the grant wider than the operator meant: it
// becomes the matching catalogue key when the text names one exactly, and is
// otherwise taken as typed for the daemon to accept or refuse. Either way the
// grant is never saved unscoped by accident.
function ScopeDimCombobox({ dim, values, options, onChange, declared = true, loadValues, onDraft }) {
  const served = SCOPE_COMBOBOX_DIMS.includes(dim);
  const [catalogue, setCatalogue] = useState(served ? null : []);
  const [loadError, setLoadError] = useState('');
  useEffect(() => {
    if (!served) return undefined;
    if (!loadValues) { setCatalogue([]); return undefined; }
    let live = true;
    Promise.resolve().then(() => loadValues(dim)).then(
      (items) => { if (live) setCatalogue(Array.isArray(items) ? items : []); },
      (cause) => { if (live) { setCatalogue([]); setLoadError(errorText(cause)); } });
    return () => { live = false; };
  }, [dim, served]);
  const known = useMemo(() => (served ? scopeCatalogueIndex(catalogue || []) : null), [served, catalogue]);
  const onDraftRef = useRef(onDraft);
  onDraftRef.current = onDraft;
  useEffect(() => () => onDraftRef.current?.(dim, ''), [dim]);
  const items = useMemo(() => scopeComboItems(dim, options, served ? (catalogue || []) : null),
    [dim, served, catalogue, options.values.join('\u0000'), options.selectors.join('\u0000')]);
  const set = (next) => onChange([...new Set(next)].sort());
  return html`<div class="perm-scope-dim perm-scope-dim-combo" data-dim=${dim}>
    <${ScopeDimLabel} dim=${dim} declared=${declared} />
    <div class="perm-scope-dim-body">
      <${ScopeChips} dim=${dim} values=${values} catalogue=${known}
        remove=${(value) => set(values.filter((item) => item !== value))} />
      <${FilterCombobox} items=${items} value=${values} onChange=${set}
        kindLabels=${RESOURCE_KIND_LABELS} ariaLabel=${`Find a ${dim} value`}
        placeholder=${catalogue === null ? 'Loading…' : items.length ? `Type to filter ${items.length} ${dim} values…` : `Type a ${dim} value, then Enter`}
        emptyHint=${items.length ? 'No matches.' : 'Nothing to offer: type a value and press Enter.'}
        freeText=${(text) => text} commitOnBlur
        literal=${dim === 'resource' ? (text) => /^[a-z_]+:\S+$/i.test(text) && !text.toLowerCase().startsWith('group:')
          : dim === 'peer' ? (text) => /^\S+\/\S+$/.test(text) || /^inst_\S+$/.test(text) : null}
        onQuery=${(text) => {
    const typed = text.trim();
    const exact = typed && items.find((item) => item.key === typed
      || String(item.label || '').toLowerCase() === typed.toLowerCase());
    onDraft?.(dim, exact ? exact.key : typed);
  }} />
      ${loadError ? html`<div class="perm-scope-hint ui-hint perm-scope-load-error">Could not load the catalogue (${loadError}). Type a value and press Enter.</div>` : null}
      ${values.length ? null : html`<div class="perm-scope-hint ui-hint">no limit</div>`}
    </div>
  </div>`;
}

// ScopeChips are one dimension's matcher chips. Past SCOPE_CHIPS_SHOWN the
// rest collapse into "+N more", which opens a searchable, paged list of just
// those, so a grant naming hundreds of resources stays a few lines tall.
function ScopeChips({ dim, values, catalogue, remove }) {
  const [sheet, setSheet] = useState(false);
  const shown = values.slice(0, SCOPE_CHIPS_SHOWN);
  const hidden = values.slice(SCOPE_CHIPS_SHOWN);
  useEffect(() => { if (!hidden.length && sheet) setSheet(false); }, [hidden.length, sheet]);
  return html`<span class="perm-scope-chips">
      ${shown.map((value) => html`<${ScopeChip} key=${value} dim=${dim} value=${value} catalogue=${catalogue} remove=${remove} />`)}
      ${hidden.length ? html`<button data-ui-exempt type="button" class="perm-scope-chip perm-scope-more"
        aria-expanded=${sheet ? 'true' : 'false'} onClick=${() => setSheet(!sheet)}>${sheet ? 'hide' : `+${hidden.length} more`}</button>` : null}
    </span>
    ${sheet && hidden.length ? html`<${ScopeChipSheet} dim=${dim} values=${hidden} catalogue=${catalogue} remove=${remove} />` : null}`;
}

function ScopeChip({ dim, value, catalogue, remove }) {
  const label = scopeValueLabel(value, catalogue);
  return html`<span class="perm-scope-chip" title=${value}>${label.kind ? html`<span class="dim">${label.kind}</span> ` : null}${label.text}
    <button data-ui-exempt type="button" class="x" aria-label=${`Remove ${dim}=${value}`} onClick=${() => remove(value)}>×</button></span>`;
}

const SCOPE_SHEET_PAGE = 8;

function ScopeChipSheet({ dim, values, catalogue, remove }) {
  const [filter, setFilter] = useState('');
  const [page, setPage] = useState(0);
  const needle = filter.trim().toLowerCase();
  const matched = values.filter((value) => !needle
    || `${value} ${scopeValueLabel(value, catalogue).text}`.toLowerCase().includes(needle));
  const pages = Math.max(1, Math.ceil(matched.length / SCOPE_SHEET_PAGE));
  const at = Math.min(page, pages - 1);
  const rows = matched.slice(at * SCOPE_SHEET_PAGE, (at + 1) * SCOPE_SHEET_PAGE);
  return html`<div class="perm-scope-sheet" data-dim=${dim}>
    <div class="perm-scope-sheet-head"><span>${values.length} more ${dim} values</span>
      <input name="filter" type="text" class="perm-scope-sheet-filter" value=${filter} placeholder="filter…" autocomplete="off"
        spellcheck=${false} aria-label=${`Filter the selected ${dim} values`}
        onInput=${(event) => { setFilter(event.currentTarget.value); setPage(0); }} /></div>
    ${rows.length ? rows.map((value) => html`<div key=${value} class="perm-scope-sheet-row">
      <${ScopeChip} dim=${dim} value=${value} catalogue=${catalogue} remove=${remove} />
      ${scopeValueLabel(value, catalogue).kind ? html`<span class="ui-hint">${value}</span>` : null}</div>`)
    : html`<div class="ui-hint">No selected value matches.</div>`}
    ${pages > 1 ? html`<div class="perm-scope-sheet-pager ui-hint">${at * SCOPE_SHEET_PAGE + 1}–${at * SCOPE_SHEET_PAGE + rows.length} of ${matched.length}
      <button data-ui-exempt type="button" class="chevron-btn" aria-label="Previous page" disabled=${at === 0} onClick=${() => setPage(at - 1)}><${Chevron} dir="left" /></button>
      <button data-ui-exempt type="button" class="chevron-btn" aria-label="Next page" disabled=${at >= pages - 1} onClick=${() => setPage(at + 1)}><${Chevron} dir="right" /></button></div>` : null}
  </div>`;
}

// LimitNote says when a number limits nothing, since the agent has more from
// elsewhere, and lets the operator hold the agent to it. The daemon judges it.
function LimitNote({ slug, scope, rule, held, ask, hold }) {
  const [says, setSays] = useState('');
  const asked = JSON.stringify([slug, scope, rule]);
  useEffect(() => {
    setSays('');
    if (!ask || held || !scopeNumberValid(scope.max)) return undefined;
    let current = true;
    const timer = setTimeout(async () => {
      try {
        const answer = await ask(slug, scope, rule);
        if (current) setSays(answer);
      } catch (_) { /* the save's answer still counts */ }
    }, 200);
    return () => { current = false; clearTimeout(timer); };
  }, [asked, held]);
  if (!held && !says) return null;
  return html`<div class="perm-limit-note ui-hint" role="status"><span>${held
    ? `Holds the agent to ${scope.max[0]}, in place of what its groups and the defaults give.` : says}</span>
    <${Button} size="sm" onClick=${() => hold(!held)}>${held ? 'Let it add' : `Hold to ${scope.max[0]}`}<//></div>`;
}

function ScopeDrawer({ row, scope, snapshot, onChange, effective, onDraft, loadValues, note }) {
  const dims = scopeDimRows(row, scope);
  const setDim = (dim, values) => {
    const next = { ...scope };
    // An empty dimension is an ABSENT one, never a stored empty list: the
    // scope writer rejects a dimension with no matchers, and "unconstrained"
    // is exactly what absence means at the gate.
    if (values.length) next[dim] = values; else delete next[dim];
    onChange(next);
  };
  return html`<div class="perm-scope-drawer" data-slug=${row.slug}>
    <div class="perm-scope-drawer-head">
      <span class="perm-scope-drawer-hint ui-hint">Leave a box empty for no limit. Of several values in one box, any one may fit.
        When you fill in several boxes, all of them must fit.</span>
      ${effective ? html`<span class=${`perm-row-eff ${effective.granted ? 'granted' : 'denied'}`}>${effective.text}</span>` : null}
    </div>
    ${dims.map(({ dim, declared }) => html`<${ScopeDimEditor} key=${dim} dim=${dim} declared=${declared}
      values=${scope[dim] || []} options=${scopeDimOptions(snapshot, dim)} loadValues=${loadValues}
      onDraft=${onDraft} onChange=${(values) => setDim(dim, values)} />`)}
    ${note}
  </div>`;
}

// CarryChoice says who a Steward's grant is for. The second option stores it, so
// it reads as what it does rather than as a scope of this one agent.
function CarryChoice({ slug, carried, onChange }) {
  return html`<${Select} class="perm-carry" aria-label=${`Who ${slug} is for`}
    title="All future Stewards stores this grant and gives it to each new Steward"
    onChange=${(event) => onChange(event.currentTarget.value === 'all')}>
    <option value="this" selected=${!carried}>This Steward only</option>
    <option value="all" selected=${carried}>All future Stewards (stored)</option>
  <//>`;
}

// SudoActive lists what an agent holds through sudo now, with its time left
// ticking, so a grant can be extended or ended where the next one is made.
// Extending adds whatever the duration control says: one control, one meaning.
function SudoActive({ grants, duration, maxSeconds, busy, act, steward }) {
  const [now, setNow] = useState(() => Date.now());
  useEffect(() => {
    const timer = setInterval(() => setNow(Date.now()), 1000);
    return () => clearInterval(timer);
  }, []);
  const adds = sudoDurationSeconds(duration);
  const refusal = (grant) => {
    if (!adds) return 'Pick a duration below first';
    return sudoSecondsLeft(grant, now) + adds > maxSeconds ? `That would pass the ${sudoDurationText(maxSeconds)} maximum` : '';
  };
  return html`<section class="sudo-active" id="sudo-active" aria-label="Active sudo grants">
    <div class="sudo-active-head"><b>Active now (${grants.length})</b><span class="spacer"></span>
      <${Button} size="sm" variant="danger" id="sudo-revoke-all" disabled=${busy} title=${grants.some((grant) => grant.carried) ? 'End every sudo grant this agent holds, including what is stored for future Stewards' : 'End every sudo grant this agent holds'}
        onClick=${() => act.revokeAll()}>Revoke all<//></div>
    ${grants.map((grant) => {
    const blocked = refusal(grant);
    const chips = scopeChips(sudoGrantScope(grant));
    return html`<div key=${grant.id} class="sudo-active-row" data-grant=${grant.id} title=${[grant.reason, grant.granted_by].filter(Boolean).join(' · ')}>
      <span class="sudo-active-slug">${grant.slug}</span>
      ${chips.length ? html`<span class="perm-scope-chips">${chips.map((chip) => (chip.number ? html`<${NumberChip} key=${chip.dim} chip=${chip} />` : html`<span key=${chip.dim} class="perm-scope-chip"><span class="dim">${chip.dim}=</span>${chip.values.join(', ')}</span>`))}</span>` : null}
      ${steward && html`<span class="perm-source">${grant.carried ? 'all future Stewards: revoking ends it for them too' : 'this Steward only'}</span>`}
      <span class="sudo-active-left">${sudoDurationText(sudoSecondsLeft(grant, now))} left</span>
      ${grant.uses_limit > 0 && html`<span class="sudo-active-left sudo-uses-left" title="Ends at whichever limit comes first">${grant.uses_left} of ${grant.uses_limit} uses left</span>`}
      <${Button} size="sm" class="sudo-extend" disabled=${busy || !!blocked} title=${blocked || `Add ${duration} to this grant`}
        aria-label=${`Add ${duration} to ${grant.slug}`} onClick=${() => act.extend([grant.id])}>+${adds ? duration : '…'}<//>
      <${Button} size="sm" variant="ghost danger" class="sudo-revoke" disabled=${busy} title=${grant.carried ? 'Also ends it for all future Stewards' : ''} aria-label=${`Revoke ${grant.slug}`} onClick=${() => act.revoke([grant.id])}>Revoke<//>
    </div>`;
  })}
  </section>`;
}

// SudoLimits is the part of the sudo editor that stays on screen under the
// scrolling list: how long, why, and when that ends.
function SudoLimits({ duration, setDuration, uses, setUses, usesBad, uncounted, reason, setReason, maxSeconds, submit }) {
  const seconds = sudoDurationSeconds(duration);
  const presets = SUDO_DURATION_PRESETS.filter((preset) => sudoDurationSeconds(preset) <= maxSeconds);
  const over = seconds > maxSeconds;
  const hint = duration.trim() && !seconds ? 'Use a form like 20m or 1h30m.'
    : over ? `The maximum for this agent is ${sudoDurationText(maxSeconds)}.`
    : seconds ? `Ends about ${new Date(Date.now() + seconds * 1000).toLocaleTimeString([], { hour: '2-digit', minute: '2-digit' })} · maximum ${sudoDurationText(maxSeconds)}` : '';
  return html`<div class="sudo-limits" id="sudo-limits">
    <div class="sudo-limits-row"><span class="sudo-limits-label">Duration</span>
      <div class="ui-seg sudo-presets" role="group" aria-label="Duration presets">${presets.map((preset) => html`<${Button} size="sm" key=${preset}
        pressed=${preset === duration} class=${preset === duration ? 'active' : ''} onClick=${() => setDuration(preset)}>${preset}<//>`)}</div>
      <input id="sudo-duration" type="text" value=${duration} aria-label="Custom duration" placeholder="custom" autocomplete="off" spellcheck="false"
        onInput=${(event) => setDuration(event.currentTarget.value)} />
      <span class=${`sudo-limits-hint ui-hint${over || (duration.trim() && !seconds) ? ' bad' : ''}`} id="sudo-duration-hint">${hint}</span></div>
    <div class="sudo-limits-row"><label class="sudo-limits-label" for="sudo-uses">Max uses</label>
      <input id="sudo-uses" type="text" inputmode="numeric" value=${uses} placeholder="∞" autocomplete="off" aria-label="Maximum uses per permission"
        onInput=${(event) => setUses(event.currentTarget.value)} />
      <span class=${`sudo-limits-hint ui-hint${usesBad ? ' bad' : ''}`} id="sudo-uses-hint">${usesBad ? 'Use a whole number from 1 to 1000.'
    : `Per permission. Ends at whichever comes first, this or the time.${uncounted ? ` ${uncounted} picked ${uncounted === 1 ? 'takes' : 'take'} no limit: see the row.` : ''}`}</span></div>
    <div class="sudo-limits-row"><span class="sudo-limits-label">Reason</span>
      <input id="sudo-reason" type="text" value=${reason} placeholder="optional, kept on the audit row" autocomplete="off" spellcheck="false"
        onInput=${(event) => setReason(event.currentTarget.value)} onKeyDown=${fieldSubmit(submit)} /></div>
  </div>`;
}

function PermissionsDialog({ descriptor: launched, state, actions, snapshot, confirmDiscard }) {
  const { requestClose, registerClose } = useGuardedOverlayClose();
  const sudoMode = launched.mode === 'sudo';
  // The sudo variant is launched by stable id; the rows are keyed on the conv.
  const sudoAgent = sudoMode ? (snapshot?.agents || []).find((agent) => agent.agent_id === launched.agentID) : null;
  const descriptor = sudoMode ? {
    ...launched,
    conv: sudoAgent?.conv_id || '',
    label: launched.label || sudoAgent?.title || launched.agentID,
  } : launched;
  const stewardAccess = sudoMode || descriptor.mode === 'agent' ? stewardAccessFor(snapshot, descriptor.conv) : null;
  // Only what the operator changed; the rest stays as the daemon has it.
  const [carryChoices, setCarryChoices] = useState({});
  const carriedNow = (slug) => carryChoices[slug] ?? (!sudoMode && stewardAccess?.carried[slug] !== undefined);
  // A stored grant set back to Default: slug → true keeps it for future
  // Stewards, so only this one loses it (StoredRevokeChoice).
  const [revokeKeep, setRevokeKeep] = useState({});
  // The agent editor lists the agent's active sudo too, to extend or end where
  // its standing grants are changed: what the Elevated access band shows.
  const sudoAgentID = sudoMode ? descriptor.agentID
    : descriptor.mode === 'agent' ? ((snapshot?.agents || []).find((agent) => agent.conv_id === descriptor.conv)?.agent_id || '') : '';
  const [policy, setPolicy] = useState(DEFAULT_SUDO_POLICY);
  const [duration, setDuration] = useState(() => sudoDurationText(DEFAULT_SUDO_POLICY.default_seconds));
  const durationTouched = useRef(false);
  const chooseDuration = (value) => { durationTouched.current = true; setDuration(value); };
  const [reason, setReason] = useState('');
  // slug → the text in its use limit box; empty means no limit.
  const [sudoUses, setSudoUses] = useState({});
  const [sudoBundleUses, setSudoBundleUses] = useState('');
  useEffect(() => {
    if (!sudoAgentID) return undefined;
    let live = true;
    actions.sudoPolicy?.({ agentID: sudoAgentID, node: descriptor.node }).then((value) => {
      if (!live || !value?.max_seconds) return;
      setPolicy({ ...DEFAULT_SUDO_POLICY, ...value });
      if (sudoMode && !durationTouched.current && value.default_seconds) setDuration(sudoDurationText(value.default_seconds));
    }).catch(() => {});
    return () => { live = false; };
  }, []);
  // Seed and dirty comparison tuple are frozen for this keyed launch. Snapshot
  // updates may change rows/effective sources, never the draft baseline.
  const [baseline, setBaseline] = useState(() => permissionSeed(snapshot, descriptor));
  const [selection, setSelection] = useState(() => ({ ...baseline }));
  const [scopeBaseline, setScopeBaseline] = useState(() => permissionScopeSeed(snapshot, descriptor));
  const [unreadable, setUnreadable] = useState(() => unreadableScopeSlugs(snapshot, descriptor));
  const [scopes, setScopes] = useState(() => ({ ...scopeBaseline }));
  // The grants whose number is to count in place of a higher one elsewhere.
  const [heldTo, setHeldTo] = useState({});
  // What the operator chose for a grant with a scope: that it adds, or holds back.
  const [ruleChoice, setRuleChoice] = useState({});
  const [ruleBaseline, setRuleBaseline] = useState(() => snapshot?.permissions?.rules?.[descriptor.conv] || {});
  const [openScope, setOpenScope] = useState('');
  // Bumped when Save folds an uncommitted free-text draft into the scopes, to
  // remount the drawer's boxes empty (see submit).
  const [draftEpoch, setDraftEpoch] = useState(0);
  const [filter, setFilter] = useState('');
  const [facets, setFacets] = useState(EMPTY_PERMISSION_FILTER);
  const [busy, setBusy] = useState(false);
  const busyRef = useRef(false);
  const [error, setError] = useState('');
  const rows = permissionRows(snapshot, descriptor, sudoMode
    ? ((snapshot?.permissions?.overrides || {})[descriptor.conv] || {}) : selection);
  const rowsBySlug = new Map(rows.map((row) => [row.slug, row]));
  const activeSudo = sudoAgentID ? (sudoByAgent(snapshot).get(sudoAgentID) || []) : [];
  // What +… adds to an active grant: the duration control in the sudo editor,
  // the band's fixed step in the agent editor, which has no such control.
  const extendBy = sudoMode ? duration.trim() : SUDO_EXTEND;
  const currentEffect = (slug) => selection[slug] || 'default';
  const baselineEffect = (slug) => baseline[slug] || 'default';
  const scopeOf = (slug) => scopes[slug] || {};
  const scopeJSON = (scope) => JSON.stringify(scopeChips(scope));
  const groupMode = descriptor.mode === 'group';
  // Whether a row reads as held: the effect column's ✓, umbrella cover
  // included. The Holds filter asks the same question so the two never disagree.
  const rowHeld = (row, cover = umbrellaCover(row, rowsBySlug, currentEffect, scopeOf)) => row.granted
    || (!sudoMode && !groupMode && !(stewardAccess && currentEffect(row.slug) !== 'default') && !!cover);
  const needle = filter.trim().toLowerCase();
  const matching = rows.filter((row) => (!needle || [row.slug, row.description, row.descr]
    .some((value) => String(value || '').toLowerCase().includes(needle)))
    && (!permissionFilterActive(facets) || permissionRowMatches(row, facets, {
      effect: currentEffect(row.slug), baseline: baselineEffect(row.slug), held: rowHeld(row),
      scopeChanged: scopeJSON(scopeOf(row.slug)) !== scopeJSON(scopeBaseline[row.slug] || {}),
      fromLevels: !!stewardAccess?.config.has(row.slug) && currentEffect(row.slug) === 'grant',
    })));
  const visible = sudoMode ? rowsByArea(matching) : matching;
  const rowsDirty = rows.some((row) => currentEffect(row.slug) !== baselineEffect(row.slug));
  // Whether the reset button has anything to do: config-granted Steward slugs
  // are not this editor's to clear, and a buffered draft's unknown legacy slugs
  // have no row but are cleared too, so read the selection rather than the rows.
  const resettable = Object.entries(selection).some(([slug, effect]) => effect !== 'default' && !stewardAccess?.config.has(slug));
  const scopesDirty = rows.some((row) => scopeJSON(scopeOf(row.slug)) !== scopeJSON(scopeBaseline[row.slug] || {}));
  const grantOnly = descriptor.mode === 'buffer' && !!descriptor.grantOnly;
  const roleMode = grantOnly && descriptor.subject === 'role';
  const scopesEditable = scopeSupported(descriptor);
  // The twisty gutter is reserved for the whole visible list as soon as any
  // slug in it can carry a scope, so rows stay left-aligned instead of
  // jittering sideways as grants are toggled on and off.
  const anyScopable = scopesEditable && visible.some((row) => !!row.scope_dims?.length);
  // Owner scopes (TCL-1071) are a small JSON document, not a per-slug
  // tri-state, so they get a textarea rather than a row control — deliberately
  // the least machinery that makes the field reachable from the dashboard.
  // An empty box means "no narrowing"; the daemon validates the map and
  // rejects the whole PATCH with a readable message if it is wrong.
  const [ownerScopesText, setOwnerScopesText] = useState(
    () => (Object.keys(descriptor.ownerScopes || {}).length
      ? JSON.stringify(descriptor.ownerScopes, null, 2) : ''));
  const [ownerScopesBaseline] = useState(() => ownerScopesText);
  const ownerScopesDirty = groupMode && ownerScopesText !== ownerScopesBaseline;
  const carryDirty = Object.keys(carryChoices).length > 0;
  // An agent of this machine opens on what it may do, which the daemon says. The
  // Steward's levels, another machine's agent and an older daemon have the list below.
  const mayAsk = descriptor.mode === 'agent' && !stewardAccess && isPageNode(descriptor.node) && !!actions.permissionSources;
  const scopedGrant = (slug) => currentEffect(slug) === 'grant' && Object.keys(scopeOf(slug)).length > 0;
  const ruleBefore = (slug) => (baselineEffect(slug) !== 'grant' || !Object.keys(scopeBaseline[slug] || {}).length
    || ruleBaseline[slug] === 'adds' ? 'adds' : 'instead');
  const ruleOf = (slug) => ruleChoice[slug] || ruleBefore(slug);
  const ruleChanged = (slug) => scopedGrant(slug) && ruleOf(slug) !== ruleBefore(slug);
  const chosenRules = (scoped) => Object.fromEntries(Object.keys(scoped)
    .filter((slug) => Object.keys(scoped[slug] || {}).length && ruleChanged(slug)).map((slug) => [slug, ruleOf(slug)]));
  const rowChanged = (slug) => currentEffect(slug) !== baselineEffect(slug) || ruleChanged(slug)
    || (currentEffect(slug) === 'grant' && scopeJSON(scopeOf(slug)) !== scopeJSON(scopeBaseline[slug] || {}));
  const changedRows = mayAsk ? rows.filter((row) => rowChanged(row.slug)) : [];
  const draftScopes = Object.fromEntries(changedRows.filter((row) => currentEffect(row.slug) === 'grant' && !unreadable.has(row.slug)
    && (row.scope_dims?.length || Object.keys(scopeOf(row.slug)).length)).map((row) => [row.slug, scopeOf(row.slug)]));
  const { answer, failed } = useDraftSources(mayAsk ? (draft) => actions.permissionSources(descriptor, draft) : null, {
    overrides: Object.fromEntries(changedRows.map((row) => [row.slug, currentEffect(row.slug)])), scopes: draftScopes,
    rules: { ...grantRules(descriptor, draftScopes, baselineEffect, scopeBaseline), ...chosenRules(draftScopes) },
  }, activeSudo.map((grant) => grant.id).join());
  // The first answer is newer than the page's snapshot, so the draft starts from it.
  const seeded = useRef(false);
  useEffect(() => {
    if (!answer || seeded.current) return;
    seeded.current = true;
    const own = ownRows(answer);
    setBaseline(own.effects); setSelection({ ...own.effects });
    setScopeBaseline(own.scopes); setScopes({ ...own.scopes });
    setRuleBaseline(own.rules); setUnreadable(new Set(own.unreadable));
  }, [answer]);
  const mayView = mayAsk && !!answer;
  const mayLoading = mayAsk && !answer && !failed;
  const dirty = rowsDirty || scopesDirty || ownerScopesDirty || carryDirty || !!reason.trim() || rows.some((row) => ruleChanged(row.slug));
  const sudoPicked = sudoMode ? rows.filter((row) => currentEffect(row.slug) === 'grant') : [];
  const sudoSeconds = sudoDurationSeconds(duration);
  // Why a row takes no use limit, or nothing when it can have one.
  const noLimitWhy = (row, scope = scopeOf(row.slug)) => (!row.countable ? row.not_countable_why || 'It has no single action to count.'
    : scope.peer?.length ? 'A use limit covers local actions only, and this grant is scoped to a peer.'
      : row.granted ? 'It already holds this, and what it already holds does not use a count.' : '');
  // A row's own value wins, and blank there falls back to the whole bundle's.
  const usesFor = (slug) => String(sudoUses[slug] ?? '').trim() || sudoBundleUses.trim();
  const usesValid = (value) => !value || /^[1-9]\d{0,2}$|^1000$/.test(value);
  const usesBad = !usesValid(sudoBundleUses.trim()) || sudoPicked.some((row) => !noLimitWhy(row) && !usesValid(usesFor(row.slug)));
  const sudoUncounted = sudoPicked.filter((row) => noLimitWhy(row)).length;
  const sudoReady = sudoPicked.length > 0 && !!sudoSeconds && sudoSeconds <= policy.max_seconds && !usesBad;
  const sudoLabel = sudoReady ? `Grant ${sudoPicked.length} for ${duration.trim()}` : 'Grant';
  const sudoRisky = sudoPicked.filter((row) => row.risky).length;
  const sudoAct = async (work) => {
    if (busyRef.current) return;
    busyRef.current = true;
    setBusy(true); setError('');
    try { await work(); }
    catch (cause) { setError(errorText(cause)); }
    finally { busyRef.current = false; setBusy(false); }
  };
  const sudoActive = {
    extend: (ids) => sudoAct(() => actions.extendSudo({ ids, duration: extendBy, node: descriptor.node })),
    revoke: (ids) => sudoAct(() => actions.revokeSudo({ ids, node: descriptor.node })),
    revokeAll: () => sudoAct(() => actions.revokeSudo({ agentID: sudoAgentID, node: descriptor.node })),
  };
  const setEffect = (slug, effect) => setSelection((current) => ({ ...current, [slug]: effect }));
  // Whether a row asks who its revoke ends for: a grant this Steward holds and
  // that is stored for future ones, set back to Default in this draft.
  const keepChoiceShown = (slug) => !sudoMode && !!stewardAccess && stewardAccess.carried[slug] === 'grant'
    && baselineEffect(slug) === 'grant' && currentEffect(slug) === 'default';
  const heldNumbers = (scoped) => Object.fromEntries(Object.entries(heldTo).filter(([slug, on]) => on && scoped[slug]?.max?.length));
  const setScope = (slug, scope) => setScopes((current) => {
    const next = { ...current };
    if (Object.keys(scope).length) next[slug] = scope; else delete next[slug];
    return next;
  });
  // A matcher still sitting in a dimension's free-text box when Save is
  // pressed. The box commits on Enter, on + and on blur, but Save must not
  // depend on any of those having happened: a dimension with no catalogue
  // (remote) is typed into and nothing else, and silently dropping the typed
  // value writes the grant back UNSCOPED — the widest possible reading of what
  // the operator just narrowed. Only one drawer is open at a time, so this is
  // one slug's dimensions.
  const pendingScopeRef = useRef({ slug: '', dims: {} });
  const noteScopeDraft = (slug, dim, value) => {
    const pending = pendingScopeRef.current;
    if (pending.slug !== slug) {
      // A withdrawal arriving from an editor that has already been replaced
      // (its unmount cleanup runs after the new drawer has mounted) must not
      // adopt the old slug and wipe what is on screen now.
      if (!String(value || '').trim()) return;
      pendingScopeRef.current = { slug, dims: {} };
    }
    pendingScopeRef.current.dims[dim] = value;
  };
  const flushScopeDrafts = (current) => {
    const { slug, dims } = pendingScopeRef.current;
    const typed = Object.entries(dims).filter(([, value]) => String(value || '').trim());
    if (!slug || !typed.length) return current;
    const merged = { ...(current[slug] || {}) };
    for (const [dim, value] of typed) {
      const clean = String(value).trim();
      const values = merged[dim] || [];
      if (!values.includes(clean)) merged[dim] = [...values, clean].sort();
    }
    pendingScopeRef.current = { slug, dims: {} };
    return { ...current, [slug]: merged };
  };
  // numbersRefused says why nothing is saved: a limit that is not a number.
  const numbersRefused = () => {
    const bad = badScopeNumbers(scopes, Object.keys(selection).filter((slug) => selection[slug] === 'grant' && !unreadable.has(slug)));
    if (bad.length) setError(`The limit must be a whole number from 1, or empty: ${bad.join(', ')}.`);
    return bad.length > 0;
  };
  const submitSudo = async () => {
    if (busyRef.current || !sudoReady || numbersRefused()) return;
    busyRef.current = true;
    setBusy(true); setError('');
    const effectiveScopes = flushScopeDrafts(scopes);
    if (effectiveScopes !== scopes) { setScopes(effectiveScopes); setDraftEpoch((epoch) => epoch + 1); }
    const slugs = sudoPicked.map((row) => row.slug);
    const scoped = Object.fromEntries(slugs.filter((slug) => Object.keys(effectiveScopes[slug] || {}).length)
      .map((slug) => [slug, effectiveScopes[slug]]));
    const uses = Object.fromEntries(sudoPicked.filter((row) => !noLimitWhy(row, effectiveScopes[row.slug] || {}) && usesFor(row.slug))
      .map((row) => [row.slug, Number(usesFor(row.slug))]));
    try {
      await actions.grantSudo({
        agentID: descriptor.agentID, slugs, duration: duration.trim(), reason: reason.trim(), scopes: scoped,
        ...(Object.keys(uses).length ? { uses } : {}),
        ...(stewardAccess ? { carry: slugs.filter(carriedNow) } : {}), node: descriptor.node,
      });
      state.close();
    } catch (cause) { setError(errorText(cause)); }
    finally { busyRef.current = false; setBusy(false); }
  };
  const submit = async () => {
    if (sudoMode) { await submitSudo(); return; }
    if (busyRef.current) return;
    // A live save replaces the stored list with the rows shown, and the rows
    // come from the slug catalogue: without it, saving would clear them all.
    if (descriptor.mode !== 'buffer' && !rows.length) {
      setError('This node sent no permission catalogue, so there is nothing to save against.');
      return;
    }
    if (numbersRefused()) return;
    const unreadableGroupGrants = groupMode
      ? [...unreadable].filter((slug) => currentEffect(slug) === 'grant') : [];
    if (unreadableGroupGrants.length) {
      setError(`Cannot save while these group grants have unreadable scopes: ${unreadableGroupGrants.join(', ')}. Remove them first or edit them with a newer tclaude build.`);
      return;
    }
    let ownerScopes = null;
    if (groupMode) {
      const raw = ownerScopesText.trim();
      if (raw === '') ownerScopes = {};
      else {
        try { ownerScopes = JSON.parse(raw); }
        catch (cause) { setError(`Owner scopes: not valid JSON — ${cause.message}`); return; }
        if (!ownerScopes || typeof ownerScopes !== 'object' || Array.isArray(ownerScopes)) {
          setError('Owner scopes: expected a JSON object mapping a permission slug to a scope.');
          return;
        }
      }
    }
    busyRef.current = true;
    setBusy(true); setError('');
    // Fold an uncommitted free-text matcher in before anything reads the
    // scopes, and put it back into state too: a failed save leaves the dialog
    // open, and the chip has to be there rather than the text the operator
    // typed having vanished.
    const effectiveScopes = flushScopeDrafts(scopes);
    if (effectiveScopes !== scopes) {
      setScopes(effectiveScopes);
      // Remount the drawer so the boxes come back empty. Without this a
      // rejected save leaves the value on screen twice — once as the chip the
      // flush just made, once as the text still sitting in the box — and
      // correcting the leftover text would add a second matcher rather than
      // replace the first.
      setDraftEpoch((epoch) => epoch + 1);
    }
    const scopeAt = (slug) => effectiveScopes[slug] || {};
    // Buffered blueprints can outlive the registry version that authored
    // them. Keep unknown legacy slugs in the emitted draft even though there
    // is no registry metadata with which to render an editable row. Live
    // agent/group saves remain registry-bounded batches.
    const full = descriptor.mode === 'buffer'
      ? { ...selection, ...Object.fromEntries(rows.map((row) => [row.slug, currentEffect(row.slug)])) }
      : Object.fromEntries(rows.map((row) => [row.slug, currentEffect(row.slug)]));
    // Only a granted slug carries a scope: a deny is unconditional by design,
    // and a slug back at Default has no row to attach one to. Sending a scope
    // for either is a 400 from the daemon, so drop them here where the user's
    // intent ("I set this one back to Default") is still legible.
    //
    // Every granted, scopable slug is sent EXPLICITLY, including as {}: the
    // daemon reads a missing key as "keep the stored scope" (so an unrelated
    // save cannot strip a narrowing), which means clearing the last chip has
    // to be said out loud to take effect.
    const scoped = scopesEditable ? Object.fromEntries(rows
      .filter((row) => currentEffect(row.slug) === 'grant'
        && (!!row.scope_dims?.length || Object.keys(scopeAt(row.slug)).length)
        && !unreadable.has(row.slug))
      .map((row) => [row.slug, scopeAt(row.slug)])) : {};
    // As above, an unknown buffered slug is not editable, but its canonical
    // scope must round-trip exactly. Otherwise opening and saving a role made
    // by a newer build would silently widen that grant to unscoped.
    if (descriptor.mode === 'buffer') {
      const known = new Set(rows.map((row) => row.slug));
      for (const [slug, scope] of Object.entries(effectiveScopes)) {
        if (!known.has(slug) && full[slug] === 'grant') scoped[slug] = scope;
      }
    }
    // Only send the map when the box was actually EDITED. A save that merely
    // flipped a grant must not carry owner_scopes at all: the daemon treats an
    // absent field as "unchanged", and sending the box's current value would
    // clear a stored narrowing this build could not decode into it.
    const ownerScopePayload = groupMode && ownerScopesDirty ? ownerScopes : null;
    const carry = {
      ...Object.fromEntries(Object.entries(carryChoices).filter(([slug]) => currentEffect(slug) !== 'default')),
      ...Object.fromEntries(Object.entries(revokeKeep).filter(([slug, keep]) => keep && keepChoiceShown(slug)).map(([slug]) => [slug, true])),
    };
    try {
      // A linked node from before the rules refuses them. The note above the list says so.
      const rules = storesRules ? { ...grantRules(descriptor, scoped, baselineEffect, scopeBaseline, heldNumbers(scoped)), ...chosenRules(scoped) } : {};
      if (mayView) {
        // Only what was changed here: another save meanwhile stays as it is.
        const sent = rows.map((row) => row.slug).filter((slug) => rowChanged(slug)
          || (currentEffect(slug) === 'grant' && scopeJSON(scopeAt(slug)) !== scopeJSON(scopeBaseline[slug] || {})));
        const of = (map) => Object.fromEntries(sent.filter((slug) => Object.hasOwn(map, slug)).map((slug) => [slug, map[slug]]));
        if (sent.length) await actions.savePermissions(descriptor, of(full), of(scoped), null, {}, of(rules));
      } else await (Object.keys(carry).length || Object.keys(rules).length
        ? actions.savePermissions(descriptor, full, scoped, ownerScopePayload, carry, rules)
        : actions.savePermissions(descriptor, full, scoped, ownerScopePayload));
      state.close();
    }
    catch (cause) { setError(errorText(cause)); }
    finally { busyRef.current = false; setBusy(false); }
  };
  const shortConv = String(descriptor.conv || '').slice(0, 8);
  const futureStewards = !!descriptor.stewardLevels;
  // What the agent has now comes back with the row: its effect, scope and rule.
  const restoreRow = (slug) => {
    setEffect(slug, baselineEffect(slug) === 'deny' && currentEffect(slug) === 'deny' ? 'default' : baselineEffect(slug));
    setScope(slug, scopeBaseline[slug] || {});
    setRuleChoice((current) => { const { [slug]: _, ...rest } = current; return rest; });
  };
  const agentView = () => html`<${AgentPermissionView} rows=${rows} answer=${answer} failed=${failed} busy=${busy} changes=${changedRows.length}
    matches=${(row) => (!needle || [row.slug, row.description, row.descr].some((value) => String(value || '').toLowerCase().includes(needle)))
      && (!permissionFilterActive(facets) || permissionRowMatches(row, facets))}
    filtering=${!!needle || permissionFilterActive(facets)} facetsOn=${permissionFilterActive(facets)}
    effectOf=${currentEffect} baselineOf=${baselineEffect} changed=${rowChanged} setEffect=${setEffect} restore=${restoreRow}
    scopeOf=${scopeOf} ruleOf=${ruleOf} setRule=${(slug, rule) => setRuleChoice((current) => ({ ...current, [slug]: rule }))} storesRules=${storesRules}
    openRow=${openScope} setOpenRow=${setOpenScope}
    clear=${(slugs) => setSelection((current) => ({ ...current, ...Object.fromEntries(slugs.map((slug) => [slug, 'default'])) }))}
    filterBox=${html`<${PermissionFilter} value=${filter} onChange=${setFilter} placeholder="Filter…" />`}
    facets=${html`<${PermissionFacets} value=${facets} onChange=${setFacets} shown=${matching.length} total=${rows.length} only=${['kind']} />`}
    activeSudo=${activeSudo.length > 0 && html`<${SudoActive} grants=${activeSudo} duration=${extendBy} maxSeconds=${policy.max_seconds} busy=${busy} act=${sudoActive} />`}
    drawer=${(row) => html`<${ScopeDrawer} key=${`${row.slug}:${draftEpoch}`} row=${row} scope=${scopeOf(row.slug)} snapshot=${snapshot}
      onChange=${(scope) => setScope(row.slug, scope)} onDraft=${(dim, value) => noteScopeDraft(row.slug, dim, value)}
      loadValues=${actions.loadScopeValues ? (dim) => actions.loadScopeValues(descriptor, dim) : null}
      note=${storesRules && ruleOf(row.slug) === 'adds' && scopeOf(row.slug).max?.length > 0 ? html`<${LimitNote} slug=${row.slug} scope=${scopeOf(row.slug)} held=${false} rule="adds"
        ask=${actions.limitSays ? (...args) => actions.limitSays(descriptor, ...args) : null}
        hold=${() => setRuleChoice((current) => ({ ...current, [row.slug]: 'instead' }))} />` : null} />`} />`;
  // What the operator is about to give with a scope on a machine that can't add it.
  // A buffered spawn reads the page's catalog, and starts on launchNode.
  const there = descriptor.launchNode ? nodeSnapshot(descriptor.launchNode) : null;
  const storesRules = knowsGrantRules(there?.permissions ? there : snapshot);
  const scopesHoldThere = !sudoMode && !!(descriptor.node || descriptor.launchNode) && !!snapshot && !storesRules
    && Object.keys(grantRules(descriptor, Object.fromEntries(Object.entries(scopes).filter(([slug]) => currentEffect(slug) === 'grant')), baselineEffect, scopeBaseline)).length > 0;
  const subtitle = futureStewards ? 'Future Stewards · shows what a new Steward would hold; running Stewards keep what they have'
    : sudoMode ? `Agent: ${descriptor.label} · ${shortAgentId(descriptor.agentID)}`
    : groupMode ? `Group: ${descriptor.group} · every current member receives these grants immediately`
    : descriptor.mode === 'agent' ? `Agent: ${descriptor.label || shortConv} · ${shortConv}`
    : roleMode ? `Role${descriptor.label ? `: ${descriptor.label}` : ''} · granted when the role is assigned`
    : `New agent${descriptor.label ? ` “${descriptor.label}”` : ''}${descriptor.group ? ` → ${descriptor.group}` : ''} · fully composed from defaults, group, roles, ownership, and overrides`;
  const wizardSubtitle = futureStewards ? subtitle
    : sudoMode ? `Hero: ${descriptor.label} · ${shortAgentId(descriptor.agentID)}`
    : groupMode ? `Party: ${descriptor.group} · every hero receives these boons immediately`
    : descriptor.mode === 'agent' ? `Hero: ${descriptor.label || shortConv} · ${shortConv}`
    : roleMode ? `Class${descriptor.label ? `: ${descriptor.label}` : ''} · bestowed when the class is assigned`
    : `New hero${descriptor.label ? ` “${descriptor.label}”` : ''}${descriptor.group ? ` → ${descriptor.group}` : ''} · bestowed when summoned`;
  return html`<${Dialog} id="perm-edit-modal" dialogClass=${`perm-edit-modal${sudoMode ? ' sudo-edit-modal' : ''}${mayView ? ' perm-may-modal' : ''}`}
    onClose=${state.close} dirty=${dirty} blocked=${busy} confirmDiscard=${confirmDiscard}
    guard=${{ requestClose, registerClose }} title=${mayView ? html`<span class="perm-edit-title-regular">Permissions of ${descriptor.label || shortConv}</span>
      <span class="perm-edit-title-wizard">📕 The Grimoire of ${descriptor.label || shortConv}</span>` : html`<span class="perm-edit-title-regular">${futureStewards ? 'Permissions for future Stewards' : sudoMode ? 'Grant sudo' : groupMode ? 'Edit group permissions' : roleMode ? 'Edit role permissions' : 'Edit permanent permissions'}</span>
      <span class="perm-edit-title-wizard">${futureStewards ? '📕 The Stewards’ Grimoire' : sudoMode ? '⏳ Bounded Boon' : groupMode ? '✨ Party Boons' : roleMode ? '📕 Class Boons' : '📕 The Grimoire'}</span>`}>
    ${mayLoading ? html`<div class="empty" role="status">Loading what it may do…</div>` : mayView ? agentView() : html`<div class="perm-edit-banner" id="perm-edit-banner">${futureStewards
      ? html`<strong>STORED</strong> — given to each new Steward. <strong>Grant</strong> adds a slug, <strong>Deny</strong> takes one away even if Reads or Writes give it, and <strong>Default</strong> leaves it to them.`
      : sudoMode
      ? html`<${Words} plain=${html`<strong>TEMPORARY</strong> — picked permissions apply straight away and end by themselves when the time runs out. Sudo wins over an explicit Deny.`}
          wizard=${html`<strong>A BOUNDED BOON</strong> — these powers take hold at once and fade when the sands run out. A boon outranks any binding.`}/>`
      : groupMode ? html`<${Words} plain=${html`<strong>GROUP GRANTS</strong> — selected permissions apply immediately to every current member. An agent-level <strong>Deny</strong> still wins.`}
          wizard=${html`<strong>PARTY BOONS</strong> — bestow capabilities on every hero in this party. A personal binding against one still wins.`}/>`
      : roleMode ? html`<${Words} plain=${html`<strong>ROLE GRANTS</strong> — granted permissions are applied whenever this role is assigned. Narrow a grant with its scope controls, or leave it unscoped to apply everywhere.`}
          wizard=${html`<strong>CLASS BOONS</strong> — these powers accompany every hero assigned this class. Bind a boon with its scope controls, or leave it unbound to apply everywhere.`}/>`
      : html`<${Words} plain=${html`<strong>PERMANENT</strong> — these per-agent overrides persist until changed. <strong>Grant</strong> adds a slug, <strong>Deny</strong> blocks inherited sources, and <strong>Default</strong> inherits them.`}
          wizard=${html`<strong>THE GRIMOIRE</strong> — these bindings follow this hero until changed. <strong>Grant</strong> bestows a slug, <strong>Deny</strong> seals inherited boons away, and <strong>Default</strong> inherits them.`}/>`}</div>
    <p class="perm-edit-subtitle" id="perm-edit-subtitle"><${Words} plain=${subtitle} wizard=${wizardSubtitle}/></p>
    ${stewardAccess && html`<p class="perm-steward-note" id="perm-steward-note">Each grant is for <b>this Steward only</b>, which stays with this agent and reaches no other, or for <b>all future Stewards</b>, which is stored and given to each new Steward${sudoMode ? ' with the same expiry' : ''}. Reads and Writes are set in Config.</p>`}
    ${rows.some((row) => row.ownedGroups?.length) && html`<div class="perm-edit-owner-note" id="perm-edit-owner-note">👑 Owner-implied permissions are shown with their owned-group source; an explicit Deny remains the final veto.</div>`}
    ${scopesHoldThere && html`<div class="perm-edit-owner-note" id="perm-edit-older-node" role="status">This machine runs an older tclaude. A grant with a scope there holds the agent to that scope, in place of what its groups and the defaults give. Update the machine to let such a grant add.</div>`}
    <div class="perm-edit-toolbar"><${PermissionFilter} value=${filter} onChange=${setFilter} /></div>
    <${PermissionFacets} value=${facets} onChange=${setFacets} shown=${matching.length} total=${rows.length} />
    <div id="perm-edit-list" class="perm-edit-list">${activeSudo.length > 0 && html`<${SudoActive} grants=${activeSudo}
      duration=${extendBy} maxSeconds=${policy.max_seconds} busy=${busy} act=${sudoActive} steward=${!!stewardAccess} />`}
    ${visible.length ? visible.map((row, index) => {
    const refusedWhy = sudoMode ? policy.refused?.[row.slug] : '';
    const sudoHeld = sudoMode ? activeSudo.find((grant) => grant.slug === row.slug) : null;
    const fromConfig = !!stewardAccess?.config.has(row.slug);
    const picked = currentEffect(row.slug) !== 'default';
    // A level slug's grant is what every Steward is born with, so there is
    // nothing to choose until it is denied.
    const fromLevels = fromConfig && currentEffect(row.slug) === 'grant';
    const canCarry = !!stewardAccess && picked && !fromLevels;
    // The scope controls appear only where they can mean something: a slug
    // that declares dimensions, granted, in an editor whose save path can
    // persist a scope. Everywhere else the row renders exactly as before.
    // A grant whose stored scope the daemon could not decode is shown as
    // exactly that and left alone: it authorizes nothing today, and the one
    // thing the editor must not do is quietly rewrite it into a blanket grant.
    const unreadableScope = unreadable.has(row.slug) && currentEffect(row.slug) === 'grant';
    const scopable = !unreadableScope && scopesEditable && !!row.scope_dims?.length
      && currentEffect(row.slug) === 'grant';
    // A scoped sudo takes the place of a held slug's own, group and default
    // access here. Ownership, membership and groups.admin are consulted after
    // it, and a peer-scoped grant never speaks to a local action at all.
    const heldNote = !(sudoMode && picked && row.granted && Object.keys(scopeOf(row.slug)).length) ? ''
      : scopeOf(row.slug).peer?.length ? 'This scope only covers work on that peer. What it holds here does not change.'
        : 'It already holds this. Until this grant ends, this scope replaces its own, group and default access. Ownership, membership and groups.admin still apply.';
    // A row left at Default that an umbrella covers says so, with the
    // umbrella's reach in counts: a resources.read scoped to 41 resources is
    // one line here, not 41 names.
    const cover = umbrellaCover(row, rowsBySlug, currentEffect, scopeOf);
    const coverReach = !cover ? '' : cover.sources.length ? ` (${cover.sources.join(' + ')})`
      : scopeCountText(cover.scope) ? `, scoped to ${scopeCountText(cover.scope)}` : ', unscoped';
    const stewardSource = stewardAccess && (fromConfig ? 'Reads and Writes'
      : stewardAccess.carried[row.slug] !== undefined ? 'all future Stewards' : 'this Steward only');
    const effText = sudoMode
      ? (row.granted ? `already held: ${stewardSource || row.sources.join(' + ')}` : 'not held now')
      : stewardAccess && picked ? (fromLevels ? 'Reads and Writes' : carriedNow(row.slug) ? 'all future Stewards' : 'this Steward only')
      : groupMode
      ? html`<${Words} plain=${row.granted ? '✓ via group' : '— not via group'} wizard=${row.granted ? '✨ boon active' : '— no boon'}/>`
      : currentEffect(row.slug) === 'deny' ? '✗ denied (explicit veto)'
        : row.granted ? `✓ ${row.sources.join(' + ')}`
          // The umbrella is a source here as at the gate: a row it covers is
          // not "denied (no source)", only as narrow as the umbrella's scope.
          : cover ? `✓ via ${cover.slug}${cover.scope && scopeCountText(cover.scope) ? ' (scoped)' : ''}` : '✗ denied (no source)';
    const effGranted = rowHeld(row, cover);
    return html`<${Fragment} key=${row.slug}>${sudoMode && row.area !== visible[index - 1]?.area
      ? html`<div class="perm-area-head">${row.area}</div>` : null}<div class=${`perm-row${row.risky ? ' risky' : ''}`} data-slug=${row.slug}>
      ${anyScopable && html`<${ScopeTwisty} scopable=${scopable} slug=${row.slug} open=${openScope === row.slug}
        toggle=${() => setOpenScope(openScope === row.slug ? '' : row.slug)} />`}
      <div class="perm-row-info"><span class="perm-row-slug">${row.slug}${row.risky ? html` <span class="perm-risk-badge" title="Reaches the host or credentials, destroys work, or widens what an agent can hand itself">⚠ risky</span>` : null}${row.owner_implied ? html` <span class="ui-tag ui-tag-own owner-badge" title="Group ownership can confer this slug">👑 owner</span>` : null}</span>
        <span class="perm-row-desc" title=${row.description || row.descr || ''}>${row.description || row.descr || ''}</span>
        ${refusedWhy ? html`<span class="perm-row-desc perm-refused-why">${refusedWhy}</span>` : null}
        ${heldNote ? html`<span class="perm-row-desc perm-narrows-held">${heldNote}</span>` : null}
        ${row.byMembership && row.scope_dims?.includes('max') ? html`<span class="perm-row-desc perm-row-setting">As a member: at most 5 channels, unless the setting chat.max_channels_per_agent says otherwise.</span>` : null}
        ${cover ? html`<span class="perm-row-desc perm-row-covered">covered by <b>${cover.slug}</b>${coverReach}</span>` : null}</div>
      ${scopable && html`<${ScopeSummary} scope=${scopeOf(row.slug)} />`}
      ${unreadableScope && html`<span class="perm-scope-chips"><span class="perm-scope-chip unreadable"
        title="This grant's stored scope cannot be read by this build, so it authorizes nothing at the gate. Saving will not overwrite it — edit it with the tclaude agent permissions CLI, or set the slug back to Default first.">unreadable scope</span></span>`}
      ${sudoMode && picked && (noLimitWhy(row) ? html`<span class="perm-uses none" title=${noLimitWhy(row)}>no limit</span>`
    : html`<label class="perm-uses" title="Ends at whichever comes first, this or the time. Blank uses the bundle's limit, if any. A refused or failed attempt does not use one.">
        max <input name="message-access-dialog-island-input" type="text" inputmode="numeric" aria-label=${`Maximum uses of ${row.slug}`} placeholder=${sudoBundleUses.trim() || '∞'} autocomplete="off" value=${sudoUses[row.slug] ?? ''}
          onInput=${(event) => { const value = event.currentTarget.value; setSudoUses((current) => ({ ...current, [row.slug]: value })); }} /></label>`)}
      ${canCarry && html`<${CarryChoice} slug=${row.slug} carried=${carriedNow(row.slug)}
        onChange=${(carried) => setCarryChoices((current) => ({ ...current, [row.slug]: carried }))} />`}
      ${keepChoiceShown(row.slug) && html`<${StoredRevokeChoice} slug=${row.slug} keep=${!!revokeKeep[row.slug]} className="perm-carry"
        onChange=${(keep) => setRevokeKeep((current) => ({ ...current, [row.slug]: keep }))} />`}
      ${refusedWhy ? html`<span class="perm-refused" title=${refusedWhy}>refused</span>`
    : sudoHeld ? html`<span class="perm-sudo-held" title="Already elevated: extend it under Active now">🔓 active</span>`
    : html`<div class="ui-seg perm-tristate"><${Button} size="sm" data-effect="default" pressed=${currentEffect(row.slug) === 'default'} class=${currentEffect(row.slug) === 'default' ? 'active' : ''} onClick=${() => setEffect(row.slug, 'default')}>${sudoMode ? 'Off' : groupMode ? html`<${Words} plain="Not granted" wizard="Unbound"/>` : 'Default'}<//>
        <${Button} size="sm" data-effect="grant" pressed=${currentEffect(row.slug) === 'grant'} class=${currentEffect(row.slug) === 'grant' ? 'active' : ''} onClick=${() => setEffect(row.slug, 'grant')}>${sudoMode ? 'Sudo' : groupMode ? html`<${Words} plain="Grant" wizard="Bestow"/>` : 'Grant'}<//>
        ${!groupMode && !grantOnly && !sudoMode && html`<${Button} size="sm" data-effect="deny" pressed=${currentEffect(row.slug) === 'deny'} class=${currentEffect(row.slug) === 'deny' ? 'active' : ''} onClick=${() => setEffect(row.slug, 'deny')}>Deny<//>`}</div>`}
      ${scopable
    // The column is kept but emptied rather than removed: dropping it would
    // let a scopable row's tristate buttons sit further right than its
    // neighbours', and a column of buttons that steps sideways row by row
    // reads as a rendering bug. The text itself lives in the drawer.
    ? html`<span class="perm-row-eff empty" aria-hidden="true"></span>`
    : html`<span class=${`perm-row-eff ${effGranted ? 'granted' : 'denied'}`}>${effText}</span>`}
    </div>
    ${scopable && openScope === row.slug && html`<${ScopeDrawer} key=${`${row.slug}:${draftEpoch}`}
      row=${row} scope=${scopeOf(row.slug)}
      snapshot=${snapshot} onChange=${(scope) => setScope(row.slug, scope)}
      onDraft=${(dim, value) => noteScopeDraft(row.slug, dim, value)}
      note=${!sudoMode && descriptor.mode === 'agent' && storesRules && currentEffect(row.slug) === 'grant' && scopeOf(row.slug).max?.length > 0
        ? html`<${LimitNote} slug=${row.slug} scope=${scopeOf(row.slug)} held=${!!heldTo[row.slug]}
          rule=${grantRules(descriptor, { [row.slug]: scopeOf(row.slug) }, baselineEffect, scopeBaseline)[row.slug] || ''}
          ask=${actions.limitSays ? (...args) => actions.limitSays(descriptor, ...args) : null}
          hold=${(on) => setHeldTo((current) => ({ ...current, [row.slug]: on }))} />` : null}
      loadValues=${actions.loadScopeValues ? (dim) => actions.loadScopeValues(descriptor, dim) : null}
      effective=${{ granted: row.granted, text: effText }} />`}
    </${Fragment}>`;
  }) : html`<div class="empty" style="padding:10px">${rows.length ? 'No matching permission slugs.' : 'No permission slugs registered.'}</div>`}</div>`}
    ${groupMode && html`<div class="perm-edit-owner-scopes" id="perm-edit-owner-scopes">
      <label for="perm-edit-owner-scopes-input"><${Words}
        plain=${html`👑 <strong>Owner-grant constraints</strong> — adds constraints to the automatic permission grants contributed by owning this group, e.g. <code>{"groups.members.spawn": {"spawn_profile": ["reviewer"], "sandbox_profile": ["locked-down"]}}</code>. Empty = no extra constraints. Other grants are unaffected.`}
        wizard=${html`👑 <strong>Bind the crown</strong> — adds constraints to the boons granted by wearing this party's crown, e.g. <code>{"groups.members.spawn": {"spawn_profile": ["reviewer"], "sandbox_profile": ["locked-down"]}}</code>. Empty = unbound. Other boons are untouched.`}/></label>
      <textarea id="perm-edit-owner-scopes-input" rows="4" spellcheck="false" autocomplete="off"
        placeholder=${'{\n  "groups.members.spawn": { "spawn_profile": ["reviewer"] }\n}'}
        value=${ownerScopesText} onInput=${(event) => setOwnerScopesText(event.currentTarget.value)}></textarea>
    </div>`}
    ${sudoMode && html`<${SudoLimits} uses=${sudoBundleUses} setUses=${setSudoBundleUses} usesBad=${!usesValid(sudoBundleUses.trim())} uncounted=${sudoBundleUses.trim() ? sudoUncounted : 0} duration=${duration} setDuration=${chooseDuration} reason=${reason} setReason=${setReason}
      maxSeconds=${policy.max_seconds} submit=${submit} />`}
    <${ErrorLine} id="perm-edit-error" className="sudo-grant-error ui-error" value=${error}/><div class="modal-buttons">
      ${sudoMode && html`<span class="sudo-picked" id="sudo-picked">${usesBad ? 'A use limit is a whole number from 1 to 1000' : sudoPicked.length ? `${sudoPicked.length} picked${sudoRisky ? ` · ${sudoRisky} risky` : ''}` : 'Pick at least one permission'}</span>`}
      ${mayView ? html`<span class="perm-may-changes" id="perm-may-changes">${changedRows.length ? `${changedRows.length} change${changedRows.length === 1 ? '' : 's'}` : 'No changes'}</span>` : html`<${Button} id="perm-edit-reset" disabled=${busy || !resettable}
        title=${`Set every slug back to Default (${sudoMode ? 'not picked' : 'inherit'}), including any the filter hides`}
        onClick=${() => setSelection(Object.fromEntries(rows.map((row) => [row.slug, stewardAccess?.config.has(row.slug) ? currentEffect(row.slug) : 'default'])))}><span class="pe-btn-regular">${sudoMode ? 'Clear selections' : groupMode || grantOnly ? 'Clear all grants' : 'Reset all to Default'}</span><span class="pe-btn-wizard">unbind all</span></${Button}>`}
      <${Button} id="perm-edit-cancel" disabled=${busy} onClick=${() => { void requestClose(); }}><span class="pe-btn-regular">Cancel</span><span class="pe-btn-wizard">Dispel</span></${Button}>
      <${Button} variant="primary" id="perm-edit-submit" disabled=${busy || mayLoading || (sudoMode && !sudoReady)} onClick=${submit}>${busy ? 'Saving…' : sudoMode ? sudoLabel : 'Save'}</${Button}>
    </div>
  </${Dialog}>`;
}

// ContextFeaturesDialog edits which parts of Claude Code's startup context an
// agent loads (TCL-597) — the "Context…" twin of PermissionsDialog.
//
// It is a pure buffer editor: the draft belongs to the spawn form or the profile
// editor, and Save hands the map back through descriptor.onSave rather than
// writing anything itself. The three states mirror the permission editor's
// tri-state so the two dialogs read the same way — Default (leave the harness
// alone), Keep, Trim — and only the non-default entries are handed back, keeping
// a saved profile's map sparse.
function ContextFeaturesDialog({ descriptor, state, confirmDiscard }) {
  const { requestClose, registerClose } = useGuardedOverlayClose();
  const catalog = descriptor.catalog || [];
  const [baseline] = useState(() => ({ ...(descriptor.selection || {}) }));
  const [selection, setSelection] = useState(() => ({ ...baseline }));
  const [filter, setFilter] = useState('');
  const needle = filter.trim().toLowerCase();
  const visible = catalog.filter((row) => !needle
    || [row.slug, row.label, row.descr].some((value) => String(value || '').toLowerCase().includes(needle)));
  const currentState = (slug) => selection[slug] || 'default';
  const dirty = catalog.some((row) => currentState(row.slug) !== (baseline[row.slug] || 'default'));
  const trimmed = catalog.filter((row) => currentState(row.slug) === 'off').length;
  const kept = catalog.filter((row) => currentState(row.slug) === 'on').length;
  const setState = (slug, next) => setSelection((current) => {
    const draft = { ...current };
    // Keep the handed-back map sparse: a row set back to Default is an ABSENT
    // entry, not a stored "default", so a profile only ever persists real intent.
    if (next === 'default') delete draft[slug];
    else draft[slug] = next;
    return draft;
  });
  const submit = () => {
    descriptor.onSave?.({ ...selection });
    state.close();
  };
  return html`<${Dialog} id="context-features-modal" dialogClass="perm-edit-modal context-features-modal" onClose=${state.close} dirty=${dirty} confirmDiscard=${confirmDiscard}
    guard=${{ requestClose, registerClose }} title=${html`<span class="perm-edit-title-regular">Startup context</span>
      <span class="perm-edit-title-wizard">🧹 Trim the Tome</span>`}>
    <div class="perm-edit-banner" id="context-features-banner"><${Words}
      plain=${html`<strong>FOCUS</strong> — every capability the harness advertises is context the agent reads past before it reaches your brief. <strong>Trim</strong> what this agent will not use; <strong>Keep</strong> overrides a profile that trimmed it; <strong>Default</strong> leaves the harness alone.`}
      wizard=${html`<strong>FOCUS</strong> — every spell in the tome is a page the hero must turn before it finds your task. <strong>Tear out</strong> what it will not cast; <strong>Keep</strong> restores a page a profile removed; <strong>Default</strong> leaves the tome untouched.`}/></div>
    <p class="perm-edit-subtitle" id="context-features-subtitle">${
      descriptor.label ? `New agent “${descriptor.label}”` : 'New agent'} · applied at launch${
      trimmed || kept ? ` · ${[trimmed ? `${trimmed} trimmed` : '', kept ? `${kept} kept` : ''].filter(Boolean).join(' · ')}` : ''}</p>
    <div class="perm-edit-toolbar">
      <input id="context-features-filter" type="text" value=${filter} placeholder="Filter features…"
        autocomplete="off" spellcheck="false" onInput=${(event) => setFilter(event.currentTarget.value)} />
      <${Button} id="context-features-lean" title="Trim every feature flagged as a large startup-context win, and leave the rest alone"
        onClick=${() => setSelection((current) => {
    const draft = { ...current };
    for (const row of catalog) if (row.heavy) draft[row.slug] = 'off';
    return draft;
  })}>lean<//>
      <${Button} id="context-features-reset" title="Set every feature back to Default (leave the harness alone)"
        onClick=${() => setSelection({})}>all default<//>
    </div>
    <div id="context-features-list" class="perm-edit-list">${visible.length ? visible.map((row) => html`
      <div class="perm-row" key=${row.slug} data-slug=${row.slug}>
        <div class="perm-row-info">
          <span class="perm-row-slug">${row.label || row.slug}${row.heavy
    ? html` <span class="ui-tag ui-tag-own owner-badge" title="One of the largest startup-context wins">★ heavy</span>` : null}</span>
          <span class="perm-row-desc" title=${row.descr || ''}>${row.descr || ''}</span>
          ${row.caution ? html`<span class="perm-row-desc context-features-caution" title=${row.caution}>⚠ ${row.caution}</span>` : null}
        </div>
        <div class="ui-seg perm-tristate">
          <${Button} size="sm" data-state="default" pressed=${currentState(row.slug) === 'default'} class=${currentState(row.slug) === 'default' ? 'active' : ''}
            onClick=${() => setState(row.slug, 'default')}>Default<//>
          <${Button} size="sm" data-state="on" pressed=${currentState(row.slug) === 'on'} class=${currentState(row.slug) === 'on' ? 'active' : ''}
            onClick=${() => setState(row.slug, 'on')}>Keep<//>
          <${Button} size="sm" data-state="off" pressed=${currentState(row.slug) === 'off'} class=${currentState(row.slug) === 'off' ? 'active' : ''}
            onClick=${() => setState(row.slug, 'off')}>Trim<//>
        </div>
        <span class=${`perm-row-eff ${currentState(row.slug) === 'off' ? 'denied' : 'granted'}`}>${
  currentState(row.slug) === 'off' ? '✂ trimmed'
    : currentState(row.slug) === 'on' ? '✓ kept'
      : '— harness default'}</span>
      </div>`) : html`<div class="empty" style="padding:10px">${catalog.length
    ? 'No matching features.'
    : 'This harness has no steerable startup-context features.'}</div>`}</div>
    <div class="modal-buttons">
      <${Button} id="context-features-cancel" onClick=${() => { void requestClose(); }}>Cancel</${Button}>
      <span class="spacer"></span>
      <${Button} variant="primary" id="context-features-submit" onClick=${submit}>Save</${Button}>
    </div>
  </${Dialog}>`;
}

export function MessageAccessDialogApp({ state, actions, snapshot: pageSnapshot, confirmDiscard }) {
  const current = state.view.value;
  const descriptor = current.dialog;
  // A dialog on another node's agent or group reads that node's snapshot,
  // never the page's (whose same-named group is another one).
  const snapshot = descriptor?.node ? nodeSnapshot(descriptor.node) : pageSnapshot;
  let parent = null;
  if (descriptor?.kind === 'operator-message') parent = html`<${OperatorMessageDialog} key=${`operator:${descriptor.launchID}`} descriptor=${descriptor} state=${state} actions=${actions} confirmDiscard=${confirmDiscard}/>`;
  else if (descriptor?.kind === 'message') parent = html`<${MessageDialog} key=${`message:${descriptor.launchID}`} descriptor=${descriptor} state=${state} actions=${actions} snapshot=${snapshot} confirmDiscard=${confirmDiscard}/>`;
  else if (descriptor?.kind === 'human-reply') parent = html`<${HumanReplyDialog} key=${`reply:${descriptor.launchID}`} descriptor=${descriptor} state=${state} actions=${actions} snapshot=${snapshot} confirmDiscard=${confirmDiscard}/>`;
  else if (descriptor?.kind === 'permissions') parent = html`<${PermissionsDialog} key=${`permissions:${descriptor.launchID}`} descriptor=${descriptor} state=${state} actions=${actions} snapshot=${snapshot} confirmDiscard=${confirmDiscard}/>`;
  else if (descriptor?.kind === 'context-features') parent = html`<${ContextFeaturesDialog} key=${`context-features:${descriptor.launchID}`} descriptor=${descriptor} state=${state} confirmDiscard=${confirmDiscard}/>`;
  else if (descriptor?.kind === 'relaunch-policy') parent = html`<${RelaunchPolicyDialog} key=${`relaunch-policy:${descriptor.launchID}`} descriptor=${descriptor} state=${state} confirmDiscard=${confirmDiscard}/>`;
  return html`<${Fragment}>${parent}${current.picker && html`<${AgentPickerDialog} key=${`picker:${current.picker.launchID}`}
    descriptor=${current.picker} snapshot=${snapshot} sudo=${current.picker.showSudo ? sudoByAgent(snapshot) : null}
    onChoose=${(key) => state.finishPicker(key)} onClose=${() => state.finishPicker('')} confirmDiscard=${confirmDiscard}/>`}<${TransferTray} /></${Fragment}>`;
}

export function mountMessageAccessDialogIsland({
  dialogHost, state, actions, snapshot, confirmDiscard, registerCleanup,
}) {
  const controller = {
    openMessage: state.openMessage,
    openOperatorMessage: state.openOperatorMessage,
    dialogKind: state.dialogKind,
    openHumanReply: state.openHumanReply,
    openSudoEditor: state.openSudoEditor,
    openAgentPermissions: state.openAgentPermissions,
    openGroupPermissions: state.openGroupPermissions,
    openBufferedPermissions: state.openBufferedPermissions,
    openContextFeatures: state.openContextFeatures,
    openRelaunchPolicy: state.openRelaunchPolicy,
    pickAgent: state.pickAgent,
  };
  let unregister = null;
  let unsubscribe = null;
  let cleaned = false;
  const cleanup = () => {
    if (cleaned) return;
    const failures = [];
    const attempt = (step) => { try { step(); } catch (error) { failures.push(error); } };
    attempt(() => { unsubscribe?.(); unsubscribe = null; });
    attempt(() => { unregister?.(); unregister = null; });
    attempt(() => state.dispose());
    attempt(() => render(null, dialogHost));
    if (failures.length) throw new AggregateError(failures, 'message/access dialog cleanup failed');
    cleaned = true;
  };
  try {
    unregister = registerMessageAccessDialogController(controller);
    render(html`<${MessageAccessDialogApp} state=${state} actions=${actions} snapshot=${snapshot.value} confirmDiscard=${confirmDiscard}/>` , dialogHost);
    // Signals referenced by a component trigger Preact updates only when read
    // during render. The root above receives snapshot.value, so subscribe once
    // and rerender it through a signal effect owned by this feature.
    unsubscribe = snapshot.subscribe((value) => {
      render(html`<${MessageAccessDialogApp} state=${state} actions=${actions} snapshot=${value} confirmDiscard=${confirmDiscard}/>` , dialogHost);
    });
    registerCleanup(cleanup);
  } catch (error) {
    try { cleanup(); } catch (cleanupError) {
      throw new AggregateError([error, cleanupError], 'message/access dialog initialization failed');
    }
    throw error;
  }
}
