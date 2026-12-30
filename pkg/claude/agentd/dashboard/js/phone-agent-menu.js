// phone-agent-menu.js -- one agent's menu on a phone: the sheet a touch and
// hold on an agent opens (phone-hold.js), and the row's ⋯ too, wherever an
// agent is listed (Agents, Now's rows and cards, a terminal's ⋯).
//
//   facts    a few read-only lines under the head (agentFacts): the
//            harness, model and effort; Remote Access; its Claude Code
//            forks, if any; the sandbox, as the desktop Groups tab's
//            harness line, ⑂ badge and padlock say them
//   quick    four tiles: Terminal (Power on when it is offline; Select text
//            from its own terminal's ⋯, phone-terminal-text.js), Message,
//            Interrupt (only while it is in a turn, and only where the daemon
//            knows how to stop one: Esc for Claude Code, the app-server's
//            interrupt for Codex on it; greyed otherwise, and a tap says why)
//            and Copy id
//   Session  Open in Claude app ↗ (or Turn on Remote Access & open,
//            claude-app.js), Compact…, Restart…, Shut down… (left out while
//            it is offline, with a line saying why)
//   Agent    Shell here (and Shell in its launch directory, when it was
//            started elsewhere: phone-open-shell.js), Rename…, Reincarnate…,
//            Grant sudo…, Copy name, Open PR #N ›
//   last     Retire…, in red
//
// The order never changes with the agent's state, so a thumb finds an entry
// where it was. "…" entries go through the desktop's row action handler and
// its own confirm; Interrupt goes without one (it stops the agent's turn, and
// the agent carries on from there). Clone, export, snapshot, sandbox,
// schedule, fast mode and the remote control switch stay on the
// desktop.
// It reads the agent live from the snapshot, so a state change while it is
// open shows, and an agent that goes away says so.

import { h } from 'preact';
import { diagnosticsEnabled, setDiagnosticsEnabled } from './terminal-diagnostics.js';
import { contextFigure } from './context-meter.js';
import htm from 'htm';
import { agentGroups, findRow, forkSummary } from './phone-agents-model.js';
import { Empty, SheetHead, SheetTitle, StatePill } from './phone-ui.js';
import { displayModel, harnessCanCompact, harnessCanRemoteControl } from './helpers.js';
import { harnessLabels, sandboxIndicator, sandboxNetwork, sandboxProfileLabel } from './groups-member-table.js';
import { claudeAppOffer, pageCanToggleRemote } from './claude-app.js';
import { agentShellEntries, openAgentShell } from './phone-open-shell.js';
import { PhonePagesSection } from './phone-live-page.js';

const html = htm.bind(h);

// CLAUDE_BUSY are the statuses in which Esc stops a Claude Code agent's turn,
// the ones the daemon accepts (agent_slash.go claudeInterruptible): at work,
// or asking for approval or input mid-turn.
const CLAUDE_BUSY = new Set(['working', 'awaiting_permission', 'awaiting_input']);

// interruptWhy is '' when Interrupt can stop the row's turn, else why not. A
// Codex agent on the app-server drive is interrupted through its API while it
// works (runCodexInterrupt); a Claude Code agent gets Esc in its pane, from
// this node's own dashboard only (runClaudeInterrupt). Other harnesses wait
// until their interrupt key is verified.
export function interruptWhy(row) {
  if (!row.online) return 'Interrupt: it is not running.';
  const status = row.member?.state?.status || '';
  if (row.member?.state?.codex_app_server) {
    return row.variant === 'working' ? '' : 'Interrupt works only while it is at work.';
  }
  if (row.harness && row.harness !== 'claude') return `Interrupt is not available for ${row.harness} yet.`;
  if (globalThis.__tclaudeRemoteNode?.id) return 'Interrupt is not available from a peer\'s page yet.';
  return CLAUDE_BUSY.has(status) ? '' : 'Interrupt works only while it is working or asking.';
}

// SANDBOX_STATUS words the desktop padlock's status (sandboxIndicator) for a
// line of text.
const SANDBOX_STATUS = {
  ON: 'on', OFF: 'off', UNKNOWN: 'unverified',
  'PARTLY ENFORCED': 'partly enforced', 'NOT ENFORCED': 'not enforced',
};

// agentFacts is what the sheet's facts block says about a row, as plain
// data: up to three lines, [{ key, parts: [{ text, tone? }] }], each read as
// its parts joined with ' · '. tone is 'on' or 'warn'. It says only what the
// snapshot recorded, the way the desktop Groups tab does:
//   harness  the harness, the model and its effort ("last run" while it is
//            offline); just the harness before the first status line
//   remote   Remote Access on or off while it runs; "n/a" for a harness the
//            catalog says has none; left out while it is offline, when
//            nothing can reach it
//   sandbox  the padlock's verdict, then who enforces it, the recorded
//            network and the applied profiles (the unconfined mode instead,
//            while it is off); "not recorded" when the launch recorded
//            nothing
// An external steward runs outside tclaude, which records none of this.
export function agentFacts(row, snapshot) {
  const member = row.member || {};
  if (member.external_steward) return [];
  const state = member.state || {};
  const harness = state.harness || row.harness || '';
  const labels = harnessLabels(harness);
  const model = displayModel(state.model, harness);
  const facts = [{
    key: 'harness',
    parts: [
      { text: labels.long },
      ...(model ? [{ text: model }] : []),
      ...(model && state.effort_level ? [{ text: state.effort_level }] : []),
      ...(model && !row.online ? [{ text: 'last run' }] : []),
    ],
  }];
  if (!harnessCanRemoteControl(snapshot, harness)) {
    facts.push({ key: 'remote', parts: [{ text: `Remote Access n/a for ${labels.long}` }] });
  } else if (row.online) {
    facts.push({ key: 'remote', parts: [state.remote_control
      ? { text: 'Remote Access on', tone: 'on' } : { text: 'Remote Access off' }] });
  }
  // Claude Code forks of a running agent: background sessions /fork copied
  // its conversation into. Only working ones keep it busy.
  const forks = row.online ? forkSummary(state) : null;
  if (forks) facts.push({ key: 'forks', parts: [forkFact(forks)] });
  facts.push({ key: 'sandbox', parts: sandboxParts(member, row.online) });
  return facts;
}

// forkFact words the fork line: "⑂ 1 fork working", "⑂ 2 forks idle",
// "⑂ 3 forks · 1 working".
function forkFact({ count, working }) {
  const noun = count === 1 ? 'fork' : 'forks';
  if (working === count) return { text: `⑂ ${count} ${noun} working`, tone: 'on' };
  if (!working) return { text: `⑂ ${count} ${noun} idle` };
  return { text: `⑂ ${count} ${noun} · ${working} working`, tone: 'on' };
}

function sandboxParts(member, online) {
  const state = member.state || {};
  const badge = sandboxIndicator(member);
  if (!badge) return [{ text: 'Sandbox not recorded' }];
  const off = badge.status === 'OFF';
  const temporary = !!state.temporary_sandbox_mode && off;
  const status = temporary ? 'temporarily off' : SANDBOX_STATUS[badge.status] || badge.status.toLowerCase();
  // Green only for a running agent: an offline one's "on" is what it last
  // ran under, as the desktop dims its padlock.
  const parts = [{ text: `Sandbox ${status}`, tone: badge.danger ? 'warn' : online ? 'on' : undefined }];
  if (off) {
    // The mode is the posture when nothing confines it (Codex's
    // danger-full-access); "off" would only repeat the status. No profile
    // is named: none is in force.
    if (state.sandbox_mode && !['off', 'on'].includes(state.sandbox_mode)) parts.push({ text: state.sandbox_mode });
    return parts;
  }
  const implementation = state.sandbox_implementation || 'harness-builtin';
  parts.push({ text: implementation === 'tclaude-layer' ? 'tclaude'
    : implementation === 'harness-builtin' ? `${harnessLabels(state.harness).long}'s own` : implementation });
  const network = sandboxNetwork(member);
  if (network) parts.push({ text: `${network} network` });
  // The profiles last: a long list is what the ellipsis cuts, never the
  // short facts before it.
  const profile = sandboxProfileLabel(member);
  if (profile === 'None') parts.push({ text: 'no profile' });
  else if (profile !== 'Not recorded') parts.push({ text: profile });
  return parts;
}

// factText is a facts line as one string.
export const factText = (fact) => fact.parts.map((part) => part.text).join(' · ');

// menuModel is what the menu offers for a row in its group, as plain data:
// { quick: [...], session: [...] | null, agent: [...], retire, note }. Each
// entry is { key, label, sub?, disabled?, href? }. here: the menu is opened
// from the agent's own terminal, which it then does not offer.
export function menuModel(row, group, snapshot, { owners = [], here = false, selectText = false, diagnostics = false } = {}) {
  const online = row.online;
  const quick = [
    online && here && selectText
      // In its own terminal, where Terminal would be the one open: Select.
      ? { key: 'select', icon: '⌶', label: 'Select text' }
      : online
        ? { key: 'terminal', icon: '⌨', label: 'Terminal', disabled: here, sub: here ? 'open' : '' }
      : { key: 'power', icon: '⏻', label: row.waking ? 'Waking…' : 'Power on', disabled: row.waking },
    { key: 'message', icon: '✉', label: 'Message' },
    // Greyed but tappable (aria-disabled), so a tap can say why.
    { key: 'interrupt', icon: '⏹', label: 'Interrupt', why: interruptWhy(row) },
    { key: 'copy-id', icon: '⧉', label: 'Copy id' },
  ];
  const app = claudeAppOffer(row.member?.state, {
    online, canRemote: harnessCanRemoteControl(snapshot, row.harness), canToggle: pageCanToggleRemote(snapshot),
  });
  const session = online ? [
    ...(app?.kind === 'open' ? [{ key: 'claude-app', label: app.label, href: app.url }] : []),
    ...(app?.kind === 'get' ? [{ key: 'claude-app', label: app.label, turnOn: app.turnOn, sub: 'The same session, in the Claude app' }] : []),
    ...(harnessCanCompact(snapshot, row.harness) ? [{ key: 'compact', label: 'Compact…', sub: 'Summarise its context and carry on' }] : []),
    { key: 'restart', label: 'Restart…' },
    { key: 'shutdown', label: 'Shut down…' },
  ] : null;
  const runsHere = !row.member?.external_steward;
  const agent = [
    ...(row.member && sandboxIndicator(row.member) ? [{ key: 'sandbox-status', label: 'Sandbox details' }] : []),
    ...agentShellEntries(snapshot, row, group?.group ? group.name : ''),
    ...(group?.group ? [{ key: 'rename', label: 'Rename…' }] : []),
    ...(online && runsHere ? [{ key: 'reincarnate', label: 'Reincarnate…', sub: 'A fresh successor with the same identity' }] : []),
    ...(row.member?.agent_id ? [{ key: 'grant', label: 'Grant sudo…' }] : []),
    ...owners.map(({ name, owner }) => ({ key: `owner:${name}`, label: owner ? `Revoke owner of ${name}…` : `Make owner of ${name}`, owner: name, act: owner ? 'revoke-owner' : 'grant-owner' })),
    ...(row.conv ? [{ key: 'permissions', label: 'Permissions…' }] : []),
    { key: 'copy-name', label: 'Copy name' },
    // In its own terminal: the Diagnostics overlay, on this device.
    ...(here ? [{ key: 'diagnostics', label: diagnostics ? 'Hide diagnostics' : 'Diagnostics', sub: 'This terminal\'s frame rate and latency' }] : []),
    ...(row.pr?.url ? [{ key: 'pr', label: `Open PR #${row.pr.number} ›`, href: row.pr.url }] : []),
  ];
  return {
    quick, session, agent,
    retire: { key: 'retire', label: 'Retire…', sub: 'Back to a plain conversation' },
    note: online ? '' : 'Compact, Restart and Reincarnate need it running.',
  };
}

// AgentFacts is the facts block: small read-only lines, one line each, cut
// short with an ellipsis (the whole line is its title).
// forkGlyphText sets a leading ⑂ at the emoji badges' size (.fork-glyph).
function forkGlyphText(text) {
  return text.startsWith('⑂ ') ? html`<span class="fork-glyph" aria-hidden="true">⑂</span>${text.slice(1)}` : text;
}

function AgentFacts({ facts }) {
  if (!facts.length) return null;
  return html`<div class="phone-agent-facts" aria-label="Agent facts">${facts.map((fact) => html`<p key=${fact.key}
    class="phone-agent-fact" data-fact=${fact.key} title=${factText(fact)}>${fact.parts.map((part, i) => html`${i ? ' · ' : ''}<span
      class=${part.tone === 'on' ? 'phone-agent-fact-on' : part.tone === 'warn' ? 'phone-agent-fact-warn' : null}>${forkGlyphText(part.text)}</span>`)}</p>`)}</div>`;
}

// AgentMenu is the sheet's body. actions are phone-agent-actions.js's.
export function AgentMenu({ state, order, actions, agentKey, groupKey = '', here = false, selectText = null, close }) {
  const snapshot = state.snapshot.value;
  const found = findRow(agentGroups(snapshot, order), agentKey, groupKey);
  if (!found) return html`<${Empty}>This agent is no longer listed.<//>`;
  const { row, group } = found;
  // Opened from no group in particular, it is offered for each that it is in.
  const owners = (groupKey ? [group] : agentGroups(snapshot, order)).flatMap((entry) => {
    const own = entry.group?.members?.find((member) => (row.member?.agent_id ? member.agent_id === row.member.agent_id : member.conv_id === row.conv));
    return own ? [{ name: entry.group.name, owner: !!own.owner }] : [];
  });
  const model = menuModel(row, group, snapshot, { owners, here, selectText: !!selectText, diagnostics: diagnosticsEnabled() });
  const run = (key) => () => {
    const tile = model.quick.find((q) => q.key === key);
    if (tile?.why) {
      actions.explain?.(tile.why);
      return;
    }
    // Message's sheet takes this one's place as it opens (it loads first), so
    // it keeps this sheet's history step. Closing first would step back, and
    // the message sheet would then add an entry after a Back without a tap,
    // which Android's Back skips with every other one (tk_3739e29d).
    if (key === 'message') {
      actions.message(row);
      return;
    }
    close();
    const shell = model.agent.find((entry) => entry.key === key && entry.target);
    if (shell) {
      void (actions.openShell || openAgentShell)(shell, row.name);
      return;
    }
    const owner = model.agent.find((entry) => entry.key === key && entry.owner);
    if (owner) {
      void actions.rowAction(owner.act, { ...row, group: owner.owner });
      return;
    }
    const go = {
      terminal: () => actions.openTerminal(row),
      select: () => selectText?.(),
      power: () => actions.rowAction('dot-toggle', row),
      message: () => actions.message(row),
      interrupt: () => actions.rowAction('interrupt-agent', row),
      'copy-id': () => actions.copy(row.member?.agent_id || row.conv, `${row.name}'s id`),
      'claude-app': () => actions.openClaudeApp(row, !!model.session?.find((entry) => entry.key === 'claude-app')?.turnOn),
      compact: () => actions.rowAction('compact-agent', row),
      'sandbox-status': () => actions.rowAction('sandbox-status', row),
      restart: () => actions.rowAction('restart', row),
      shutdown: () => actions.rowAction('dot-toggle', row),
      rename: () => actions.rename(row, group),
      reincarnate: () => actions.rowAction('reincarnate', row),
      grant: () => actions.grant(row),
      permissions: () => actions.rowAction('perm-edit', row),
      'copy-name': () => actions.copy(row.name, `${row.name}'s name`),
      diagnostics: () => setDiagnosticsEnabled(!diagnosticsEnabled()),
      retire: () => actions.rowAction('retire-agent', row),
    }[key];
    go?.();
  };
  const item = (entry, danger = false) => html`<li key=${entry.key}>${entry.href
    ? html`<a class="phone-menu-item phone-agent-menu-item" href=${entry.href} target="_blank" rel="noopener" onClick=${() => close()}>
        <span class="phone-menu-label">${entry.label}</span></a>`
    : html`<button data-ui-exempt type="button" class=${`phone-menu-item phone-agent-menu-item${danger ? ' phone-menu-danger' : ''}`}
        data-act=${entry.key} disabled=${!!entry.disabled} onClick=${run(entry.key)}>
        <span class="phone-agent-menu-text"><span>${entry.label}</span>${entry.sub && html`<small>${entry.sub}</small>`}</span></button>`}</li>`;
  return html`<div class="phone-agent-sheet">
    <div class="phone-agent-line"><${SheetTitle} clip>${row.name}<//>
      <${StatePill} tone=${row.pill.tone} class="phone-agent-state">${row.pill.text}<//></div>
    <p class="phone-agent-sheet-meta">${[group.group ? group.name : 'No group', row.role, row.harness, contextFigure(row.member?.state)].filter(Boolean).join(' · ')}</p>
    ${row.detail && html`<p class="phone-agent-why">${row.detail}</p>`}
    ${row.branch && html`<p class="phone-agent-sheet-meta">⎇ ${row.branch}${row.pr?.ci ? ` · PR #${row.pr.number} checks ${row.pr.ci}` : ''}</p>`}
    ${row.cwd && html`<p class="phone-agent-sheet-meta phone-agent-cwd">${row.cwd}</p>`}
    <${AgentFacts} facts=${agentFacts(row, snapshot)} />
    <div class="phone-agent-quick" role="group" aria-label="Quick actions">
      ${model.quick.map((tile) => html`<button data-ui-exempt type="button" key=${tile.key} class="ui-card ui-inset phone-agent-tile" data-act=${tile.key}
        disabled=${!!tile.disabled} aria-disabled=${tile.why ? 'true' : null} title=${tile.why || null} onClick=${run(tile.key)}>
        <span class="phone-agent-tile-icon" aria-hidden="true">${tile.icon}</span><span>${tile.label}</span></button>`)}
    </div>
    <${PhonePagesSection} value=${snapshot} only=${{ agent: row.member?.agent_id || '' }} sheet />
    ${model.session && html`<${SheetHead}>Session<//>
      <ul class="phone-menu phone-agent-menu">${model.session.map((entry) => item(entry))}</ul>`}
    <${SheetHead}>Agent<//>
    <ul class="phone-menu phone-agent-menu">${model.agent.map((entry) => item(entry))}</ul>
    <ul class="phone-menu phone-agent-menu phone-agent-menu-last">${item(model.retire, true)}</ul>
    ${model.note && html`<p class="phone-sheet-meta">${model.note}</p>`}
  </div>`;
}
