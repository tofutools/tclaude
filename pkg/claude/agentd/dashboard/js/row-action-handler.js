import { openGitRepositories } from './git-repositories-controller.js';
// row-action-handler.js — cross-feature and daemon operations selected by
// the delegated data-act integration boundary. Preact owns presentation and
// draft state; this handler receives one frozen plain descriptor captured at
// dispatch and never reads the producer DOM again.

import { shortId } from './helpers.js';
import { featureState } from './feature-state-registry.js';
import { openToolbarProfilePicker } from './toolbar-profile-picker.js';
import { openCronCreateModal } from './jobs-controller.js';
import { openGroupCreateModal } from './group-create-controller.js';
import {
  openGroupPermEditor, openHumanReplyModal, openMessageCreateModal,
  openPermEditModal, openSudoEditModal,
} from './message-access-dialog-controller.js';
import { openGroupContextModal, openGroupCloneModal, openFromGroupModal, openAgentExport, openGroupExport, openSnapshots } from './modal-templates.js';
import {
  deleteLink, openLinkCreate, openLinkEdit, openLinksManager,
} from './links-controller.js';
import {
  chooseTerminalAction, chooseTerminalDirectory, openAgentExportDialog, openCloneAgentDialog,
  openGroupSettingsDialog, openNestGroupDialog, openReincarnateAgentDialog, openSandboxImplDialog, openSandboxStatusDialog,
  openTaskLinkDialog, openLaunchTargetDialog, openStewardHandoverDialog } from './action-dialog-controller.js';
import { launchAgent } from './launch-target-dialog.js';
import { relaunchNotes } from './relaunch-notes.js';
import { ensureClaudeSubscription, switchToOwnLogin } from './subscription-relaunch.js';
import { fleetState } from './fleet-state.js';
import {
  openDeleteAgentDialog, openRetireAgentDialog, openShutdownAgentDialog,
} from './transaction-dialog-controller.js';
import {
  openTerminalPane, closeTerminalsForConvs, focusTerminalForConv,
  openWebWindowPane, openWebTermPane, openGroupWebTermPane,
} from './terminals-tab.js';
import { openAgentSpawnModal } from './agent-spawn-controller.js';
// openMailbox brings the Messages tab forward + selects a folder; mail.js
// doesn't import row-actions.js, so this is a one-way edge (no cycle).
import { openMailbox } from './mail-bridge.js';
import { wizWord } from './slop.js';
import { refresh, toast, confirmModal, showAccessTab } from './refresh.js';
import {
  shutdownScope, powerOnScope, openCleanupModal, openWindowModal,
  openWorktreeCleanup,
  resumeAgentReq,
  openDeleteGroupModal,
} from './dashboard-operations.js';
import { lastSnapshot, webTerminalDefault } from './dashboard.js';
import { refuseInPeerView } from './peer-view-guard.js';
import { ownGroupData } from './fleet-merged-model.js';
import { GROUP_GRANT_ACTS, READ_ONLY_ACTS, isAgentGrantAct } from './peer-view-limits.js';
import { announceNodeChanged, isPageNode, nodeFetch, nodeSnapshot } from './node-api.js';
import { writeClipboard } from './insecure-origin.js';
import { downloadBlob } from './download.js';

export async function handleRowAction(action) {
  // A control on a group in the fused Groups view names it group@node: the
  // operations below take that node's plain group name.
  const data = action.fleetName ? Object.freeze(ownGroupData(action.data, action.fleetName)) : action.data;
  const act = data.act;
  // node is the group's node in the fused view (blank: the page's). Only the
  // group and agent controls of GROUP_GRANT_ACTS and AGENT_GRANT_ACTS address
  // it: their requests go through
  // api and their dialogs take node, reading its snapshot (never the page's,
  // whose same-named group is another one). Any other control that acts acts
  // on the page's node only (the fused view stops it before here; this is
  // the backstop); view-only ones show what is on screen.
  const node = isPageNode(action.fleetNode) ? '' : action.fleetNode;
  if (node && !READ_ONLY_ACTS.has(act)) {
    if (!GROUP_GRANT_ACTS[act] && !isAgentGrantAct(act)) {
      toast(`${action.fleetName || 'That node'}: act on its groups from its own dashboard`, true);
      return;
    }
    if (!nodeSnapshot(node)) {
      toast(`${action.fleetName || 'That node'} is still loading — try again in a moment`, true);
      return;
    }
  }
  const api = nodeFetch(node);
  // rowNode is the agent's node for a control outside the fused view (a
  // Terminals tab's ⚙ names it in data-node).
  const rowNode = () => node || (data.node && !isPageNode(data.node) ? data.node : '');
  // changed re-reads what an operation changed: the page, and the fused
  // view's copy of node.
  const changed = () => { announceNodeChanged(node); refresh(); };
  // Ctrl/Cmd-click on the Groups tab's terminal launchers keeps the current
  // dashboard tab visible while the pane opens (or becomes active) behind it.
  // Plain clicks and every non-click caller retain the historical reveal.
  const terminalPaneOptions = { reveal: action.openInBackground !== true };
  const group = data.group;
  const conv = data.conv;
  // `agent` is the per-agent action SELECTOR: the rotation-immune stable
  // agent_id when the row carries one (data-agent, = agent_id || conv-id
  // at render time), falling back to the conv-id otherwise. The server
  // endpoints below resolve it through agentwire.ResolveSelector, which takes
  // an `agt_` id OR a conv-id — so routing per-agent actions by `agent`
  // targets the actor across reincarnation/`/clear`, while a pre-identity
  // or plain-conversation row (no data-agent) still resolves by conv-id
  // (JOH-322). The conv-keyed cases that legitimately target a specific
  // conversation generation (copy/delete-generation), a plain conversation
  // (promote), a conv-keyed mailbox folder (view-agent-messages) or the
  // conv-keyed permissions snapshot (perm-edit, D3) keeps using `conv`.
  const agent = data.agent || conv;
  const label = data.label || conv;
  const harness = data.harness || '';
  try {
    let ok = false;
    switch (act) {
      case 'advance-phase': {
        // Advance the group's advisory process to the NEXT phase (JOH-242).
        // A deliberate act that records a transition and nudges the entering
        // roles, so confirm first. Server-gated (process.advance / owner-pass)
        // — a non-permitted click surfaces as a 403 toast.
        const confirmed = await confirmModal({
          title: 'Advance the process?',
          body: 'Moves this group to the next phase and nudges the roles active in it. Advisory — you can correct it later with `process advance --to <phase>`.',
          meta: group,
          okLabel: 'Advance',
        });
        if (!confirmed) return;
        const r = await api(`/api/groups/${encodeURIComponent(group)}/process/advance`, {
          method: 'POST', credentials: 'same-origin',
          headers: { 'Content-Type': 'application/json' },
          body: '{}',
        });
        if (!r.ok) { toast(`Advance failed: ${await r.text()}`, true); return; }
        const res = await r.json().catch(() => null);
        if (res && res.to) toast(`${group}: → ${res.to} (${res.notified || 0} nudged)`);
        else toast(`${group}: process advanced`);
        changed();
        return;
      }
      case 'rebrief-force': {
        // Re-brief the force (JOH-247): re-deliver the source template's
        // current work pattern to the live roster, with the mission
        // interpolated. Existing agents get a fresh briefing copy, so confirm
        // first. Server-gated (templates.instantiate / owner-pass) — a non-permitted
        // click surfaces as a 403 toast.
        const confirmed = await confirmModal({
          title: 'Re-brief the force?',
          body: "Re-delivers the source template's current work pattern to every live member, with the mission interpolated. Useful when the roster has drifted or the original briefing scrolled out of context.",
          meta: group,
          okLabel: 'Re-brief',
        });
        if (!confirmed) return;
        const r = await api(`/api/groups/${encodeURIComponent(group)}/rebrief`, {
          method: 'POST', credentials: 'same-origin',
          headers: { 'Content-Type': 'application/json' },
          body: '{}',
        });
        if (!r.ok) { toast(`Re-brief failed: ${await r.text()}`, true); return; }
        const res = await r.json().catch(() => null);
        toast(res ? `${group}: re-briefed (${res.pattern_delivered || 0} delivered)` : `${group}: re-briefed`);
        changed();
        return;
      }
      case 'stand-down-force': {
        // Stand down the force (JOH-345): the mirror of deploy. Retires every
        // member and sweeps the deploy-seeded rhythms + pending waves, keeping
        // the group as a dormant record. Destructive to the running roster, so
        // confirm first. Server-gated (groups.members.retire / owner-pass) — a
        // non-permitted click surfaces as a 403 toast.
        const confirmed = await confirmModal({
          title: 'Stand down the force?',
          body: "Retires every member and sweeps the deploy-seeded rhythm jobs + pending waves. The group row is KEPT as a dormant record (mission & history preserved) — this is not a delete. Running panes are soft-exited.",
          meta: group,
          okLabel: 'Stand down',
        });
        if (!confirmed) return;
        const r = await api(`/api/groups/${encodeURIComponent(group)}/stand-down`, {
          method: 'POST', credentials: 'same-origin',
          headers: { 'Content-Type': 'application/json' },
          body: '{}',
        });
        if (!r.ok) { toast(`Stand-down failed: ${await r.text()}`, true); return; }
        const res = await r.json().catch(() => null);
        if (res) {
          const retired = (res.members || []).filter(m => m.action === 'retired').length;
          toast(`${group}: stood down (${retired} retired, ${res.rhythms_removed || 0} rhythm(s) swept, ${res.waves_cancelled || 0} wave(s) cancelled)`);
        } else {
          toast(`${group}: stood down`);
        }
        changed();
        return;
      }
      case 'remove-member': {
        const confirmed = await confirmModal({
          title: wizWord('Remove member from group?', 'Dismiss hero from party?'),
          body: wizWord(
            'This unsubscribes them from group messages and severs the manager-pattern path. Their conv keeps running.',
            'This removes the hero from party missives and severs the manager-pattern path. Its conversation keeps channeling.',
          ),
          meta: `${label} → ${group}`,
          okLabel: wizWord('Remove', 'Dismiss'),
        });
        if (!confirmed) return;
        const r = await api(`/api/groups/${encodeURIComponent(group)}/members/${encodeURIComponent(agent)}`, {
          method: 'DELETE', credentials: 'same-origin',
        });
        ok = r.ok;
        if (!ok) toast(`Remove failed: ${await r.text()}`, true);
        break;
      }
      case 'grant-owner': {
        // Granting owner is non-destructive; skip the confirm
        // modal but still re-fetch on success.
        const r = await api(`/api/groups/${encodeURIComponent(group)}/owners`, {
          method: 'POST', credentials: 'same-origin',
          headers: { 'Content-Type': 'application/json' },
          body: JSON.stringify({ conv: agent }),
        });
        ok = r.ok;
        if (!ok) toast(`Grant owner failed: ${await r.text()}`, true);
        break;
      }
      case 'toggle-group-notify': {
        // The group-header bell: flip agent_groups.notify_enabled.
        // Non-destructive and instantly reversible — no confirm.
        const cur = data.enabled === '1';
        const r = await api(`/api/groups/${encodeURIComponent(group)}`, {
          method: 'PATCH', credentials: 'same-origin',
          headers: { 'Content-Type': 'application/json' },
          body: JSON.stringify({ notify_enabled: !cur }),
        });
        if (!r.ok) { toast(`Notification toggle failed: ${await r.text()}`, true); return; }
        toast(cur ? `${group}: notifications muted 🔕` : `${group}: notifications on 🔔`);
        changed();
        return;
      }
      case 'toggle-agent-notify': {
        // The member-row bell: cycle the per-agent override
        // inherit → off → on → inherit (mirrors the offline-view
        // cycle pattern, but persisted daemon-side).
        const cur = data.mode || 'inherit';
        const next = cur === 'inherit' ? 'off' : cur === 'off' ? 'on' : 'inherit';
        const r = await api(`/api/agents/${encodeURIComponent(agent)}/notify`, {
          method: 'POST', credentials: 'same-origin',
          headers: { 'Content-Type': 'application/json' },
          body: JSON.stringify({ mode: next }),
        });
        if (!r.ok) { toast(`Notification toggle failed: ${await r.text()}`, true); return; }
        toast(`${label}: notifications ${next === 'inherit' ? 'inherit from group' : next}`);
        changed();
        return;
      }
      case 'toggle-remote-control': {
        // Per-agent Remote Access toggle. data-intent is the OPPOSITE of
        // the current best-known state (set at render time), so one click
        // flips it. The server owns the toggle direction + the disable
        // confirm-Enter; the UI only sends intent and reconciles on the
        // refresh below — the harness has no readback, so the state is
        // best-known, not authoritative. (JOH-259)
        const intent = data.intent || 'toggle';
        const r = await api(`/api/agents/${encodeURIComponent(agent)}/remote-control`, {
          method: 'POST', credentials: 'same-origin',
          headers: { 'Content-Type': 'application/json' },
          body: JSON.stringify({ intent }),
        });
        if (!r.ok) { toast(`Remote control toggle failed: ${await r.text()}`, true); return; }
        let resp = {};
        try { resp = await r.json(); } catch (_) { /* tolerate a bodyless 200 */ }
        const on = !!resp.remote_control;
        toast(`${label}: remote access ${on ? 'ON — reachable from the Claude app' : 'OFF'}`);
        changed();
        return;
      }
      case 'sandbox-restart': {
        const direction = data.action === 'restore' ? 'restore' : 'unlock';
        const unlocking = direction === 'unlock';
        const confirmed = await confirmModal({
          title: unlocking ? `Restart ${label} without a sandbox?` : `Restore ${label}'s sandbox?`,
          body: unlocking
            ? 'This stops and restarts the same conversation with its sandbox OFF and full machine access. The normal configuration is saved for restoration. The server will refuse unless the agent is fully idle with no background agents or shell commands.'
            : 'This stops and restarts the same conversation under its preserved normal sandbox configuration. The server will refuse unless the agent is fully idle with no background agents or shell commands.',
          okLabel: unlocking ? 'Restart without sandbox' : 'Restore sandbox and restart',
        });
        if (!confirmed) return;
        const r = await api(`/api/agents/${encodeURIComponent(agent)}/sandbox-restart`, {
          method: 'POST', credentials: 'same-origin',
          headers: { 'Content-Type': 'application/json' },
          body: JSON.stringify({ action: direction }),
        });
        if (!r.ok) {
          let detail = await r.text();
          try {
            const parsed = JSON.parse(detail);
            detail = parsed.error || parsed.message || detail;
          } catch (_) { /* plain error */ }
          toast(`Sandbox restart failed: ${detail}`, true);
          changed();
          return;
        }
        const notes = relaunchNotes(await r.json().catch(() => null));
        toast(`${unlocking
          ? `${label}: restarted with sandbox OFF ⚠`
          : `${label}: normal sandbox restored`}${notes.text}`, notes.fellBack);
        changed();
        return;
      }
      case 'fast-mode-disable':
      case 'fast-mode-set': {
        const intent = act === 'fast-mode-disable' ? 'off' : (data.intent === 'on' ? 'on' : 'off');
        const enabling = intent === 'on';
        const confirmed = await confirmModal({
          title: `${enabling ? 'Enable' : 'Disable'} Fast mode for ${label}?`,
          body: `This sends Codex’s /fast toggle after the server re-checks the live state and, when needed, infers the inherited setting. The agent stays running and subsequent turns use ${enabling ? 'faster, higher-cost' : 'standard'} routing.`,
          okLabel: `${enabling ? 'Enable' : 'Disable'} Fast mode`,
        });
        if (!confirmed) return;
        const r = await api(`/api/agents/${encodeURIComponent(agent)}/fast-mode/${enabling ? 'enable' : 'disable'}`, {
          method: 'POST', credentials: 'same-origin',
        });
        if (!r.ok) {
          let detail = await r.text();
          try {
            const parsed = JSON.parse(detail);
            detail = parsed.error || parsed.message || detail;
          } catch (_) { /* plain error */ }
          toast(`Fast mode ${intent} failed: ${detail}`, true);
          refresh();
          return;
        }
        toast(`${label}: Fast mode ${intent} requested`);
        changed();
        return;
      }
      case 'sandbox-status': {
        // Keep the originating node, stable selector and existing restart confirmation.
        openSandboxStatusDialog({
          agent, node,
          restart: (direction) => handleRowAction({
            ...action, data: { ...action.data, act: 'sandbox-restart', action: direction },
          }),
        });
        return;
      }
      case 'sandbox-details': {
        await confirmModal({
          title: `Recorded sandbox details — ${label}`,
          body: data.details || 'No sandbox launch details were recorded.',
          okLabel: 'Close',
          informational: true,
          preformatted: true,
        });
        return;
      }
      case 'claude-subscription': {
        // The subscription badge (token gone) and the ⚙ menu: restore the
        // token or switch the login, then wake an offline agent.
        if (!(await ensureClaudeSubscription({ agent, label, node, verb: data.online === '1' ? 'restart it later' : 'wake it' }))) return;
        if (data.online !== '1') await resumeAgentReq(agent, label, false, node);
        return;
      }
      case 'claude-login-local': {
        await switchToOwnLogin({ agent, label, node });
        return;
      }
      case 'restart': {
        if (!(await ensureClaudeSubscription({ agent, label, node, verb: 'restart it' }))) return;
        const confirmed = await confirmModal({
          title: `Restart ${label}?`,
          body: 'This stops and restarts the same conversation under its current launch configuration, re-resolving sandbox-profile rules. The server will refuse unless the agent is fully idle with no background agents or shell commands.',
          okLabel: 'Restart agent',
        });
        if (!confirmed) return;
        const r = await api(`/api/agents/${encodeURIComponent(agent)}/restart`, {
          method: 'POST', credentials: 'same-origin',
        });
        if (!r.ok) {
          let detail = await r.text();
          try {
            const parsed = JSON.parse(detail);
            detail = parsed.error || parsed.message || detail;
          } catch (_) { /* plain error */ }
          toast(`Restart failed: ${detail}`, true);
          changed();
          return;
        }
        const notes = relaunchNotes(await r.json().catch(() => null));
        toast(`${label}: restarted${notes.text}`, notes.fellBack);
        changed();
        return;
      }
      case 'jump': {
        // If this agent already has an open web terminal / window pane in the
        // dashboard's Terminals tab, jump to THAT instead of raising a native
        // OS window — the browser terminal is the live view the human means.
        if (focusTerminalForConv([agent], terminalPaneOptions)) { toast(`focused: ${label}`); return; }
        // With web terminals as the default (config dashboard.default_terminal
        // = "web"), "focus" opens the agent's live session as a browser pane
        // rather than raising a native OS window. openWebWindowPane keys on
        // the agent selector, so this focuses an existing pane rather than
        // duplicating (the focusTerminalForConv check above already handled
        // the common already-open case).
        if (webTerminalDefault()) { openWebWindowPane(agent, label, { ...terminalPaneOptions, harness, group }); toast(`focused: ${label}`); return; }
        // Non-destructive; no confirm modal, just fire-and-toast.
        const r = await fetch(`/api/jump/${encodeURIComponent(agent)}`, {
          method: 'POST', credentials: 'same-origin',
        });
        ok = r.ok;
        if (!ok) toast(`Jump failed: ${await r.text()}`, true);
        // Skip the default refresh — focusing doesn't change any
        // dashboard state and the user just left the window.
        if (ok) toast(`focused: ${label}`);
        return;
      }
      case 'hide': {
        // The inverse of 'jump' — detaches the agent's terminal
        // window (tmux detach-client). Window-only: the agent keeps
        // running, so no confirm modal and no dashboard-state change.
        // Idempotent server-side: an already-detached agent reports
        // detached:0 — a clean no-op, toasted as "already hidden".
        const r = await api(`/api/hide/${encodeURIComponent(agent)}`, {
          method: 'POST', credentials: 'same-origin',
        });
        if (!r.ok) { toast(`Hide failed: ${await r.text()}`, true); return; }
        const info = await r.json().catch(() => ({}));
        // The agent's live-session tmux client was just detached — close its
        // multiplexer pane too (if one is open) so the terminal tab doesn't
        // linger showing "disconnected". The server-side detach already ran,
        // so this closes WITHOUT re-hiding.
        closeTerminalsForConvs([agent]);
        // Skip the default refresh — detaching a window doesn't
        // change any dashboard state (the agent stays online).
        toast(info.detached > 0 ? `hidden: ${label}` : `already hidden: ${label}`);
        return;
      }
      case 'terminal-chooser': {
        // The ⚙ "terminals & windows…" item: a dialog explains the four ways
        // to open a terminal on this agent, then the chosen one is dispatched
        // as its own row action (term / web-term / open-window /
        // web-open-window) — after the chooser has closed, so a follow-up
        // dialog such as the which-dir picker can open.
        const act = await chooseTerminalAction(label, data.cwd || '');
        if (!act) return;
        await handleRowAction(Object.freeze({
          ...action,
          openInBackground: false,
          data: Object.freeze({ ...data, act }),
        }));
        return;
      }
      case 'term': {
        // Pick which directory, then ask the daemon to spawn a
        // terminal window there. Non-destructive and changes no
        // dashboard state, so skip the refresh. Native-first: the
        // daemon falls back to an in-browser PTY (mode:"browser") only
        // when it can't pop a native window — see handleDashboardTermAPI.
        // With web terminals as the default (config dashboard.default_terminal
        // = "web"), route this straight to a browser web-term pane — same as
        // the dedicated "web term" button. Hand the picker promise through so
        // a cancelled pick is a clean no-op.
        if (webTerminalDefault()) { openWebTermPane(agent, label, chooseTerminalDirectory(label)); return; }
        const which = await chooseTerminalDirectory(label);
        if (!which) return;
        const r = await fetch(`/api/term/${encodeURIComponent(agent)}`, {
          method: 'POST', credentials: 'same-origin',
          headers: { 'Content-Type': 'application/json' },
          body: JSON.stringify({ which }),
        });
        if (!r.ok) { toast(`Open terminal failed: ${await r.text()}`, true); return; }
        const info = await r.json().catch(() => ({}));
        if (info.mode === 'browser') { openTerminalPane({ ws: info.ws, label }); return; }
        toast(`terminal opened: ${info.dir || label}`);
        return;
      }
      case 'web-term': {
        // The dedicated "web term" button ALWAYS streams an in-browser PTY,
        // opened as a pane in the dashboard's own "Terminals" tab
        // (js/terminals-tab.js) — an in-SPA nav tab that holds many live
        // terminals at once — so
        // several agents' terminals can be open simultaneously without
        // covering the dashboard. openWebTermPane takes the which-dir picker
        // promise directly and reveals the tab once it resolves (a cancelled
        // pick is a no-op). Same helper the "open terminal" action uses when
        // web terminals are the default.
        openWebTermPane(agent, label, chooseTerminalDirectory(label));
        return;
      }
      case 'open-window': {
        // Open a terminal attached to the agent's live session — the
        // explicit way to get a console. Non-destructive, changes no
        // dashboard state, so skip the refresh. Native-first; the daemon
        // falls back to an in-browser PTY only when it can't pop a native
        // window — see handleDashboardOpenWindowAPI.
        //
        // With web terminals as the default (config dashboard.default_terminal
        // = "web"), open the live session as a browser pane instead — same as
        // the dedicated "web window" button; the revealed Terminals tab is the
        // feedback (parity with web-open-window, which likewise doesn't toast).
        if (webTerminalDefault()) { openWebWindowPane(agent, label, { harness, group }); return; }
        const r = await fetch(`/api/open-window/${encodeURIComponent(agent)}`, {
          method: 'POST', credentials: 'same-origin',
        });
        if (!r.ok) { toast(`Open window failed: ${await r.text()}`, true); return; }
        const info = await r.json().catch(() => ({}));
        // Pass hideConv so closing the pane runs the real server-side
        // detach (/api/hide/{conv}) — closing the in-browser window must drop
        // the tmux client, or the agent session stays "attached" and can't be
        // reattached. Only the open-window attach (the agent's live session)
        // gets this; web-term opens its own throwaway session.
        if (info.mode === 'browser') { openTerminalPane({ ws: info.ws, label, hideConv: agent, agent, harness, ...(group ? { group } : {}) }); return; }
        toast(`window opened: ${label}`);
        return;
      }
      case 'web-open-window': {
        // Like "web term" but attached to the agent's live session (its
        // Claude Code TUI) rather than a fresh shell. ALWAYS a browser
        // terminal, opened in the Terminals tab — connects to
        // /api/open-window-ws/{conv}. openWebWindowPane sets hideConv so
        // closing the pane runs the reliable server-side detach. Same helper
        // the "focus" / "open window" actions use when web terminals are the
        // default.
        openWebWindowPane(agent, label, { ...terminalPaneOptions, harness, group });
        return;
      }
      case 'focus-pending': {
        // Open the pane of a PENDING spawn (JOH-205) — keyed on its
        // LABEL, since a pending agent has no conv-id yet. Opening the
        // pane lets the operator clear the startup gate; the sweeper
        // then promotes it into a real agent, which the 2s poll picks
        // up — so skip the immediate refresh.
        const r = await fetch(`/api/pending/focus/${encodeURIComponent(label)}`, {
          method: 'POST', credentials: 'same-origin',
        });
        if (!r.ok) { toast(`Focus failed: ${await r.text()}`, true); return; }
        toast(`opened pending spawn: ${label}`);
        return;
      }
      case 'delete-pending': {
        // Clean up a PENDING spawn (JOH-205) that is stuck behind a
        // startup gate it will never clear — keyed on its LABEL, since a
        // pending agent has no conv-id yet. Kills its tmux pane and drops
        // its pending + session rows server-side. Destructive, so confirm
        // first. The same op the drag-to-trash gesture invokes (dnd.js).
        const confirmed = await confirmModal({
          title: 'Delete pending spawn?',
          body: 'This spawn never finished starting up — its pane is stuck behind a startup gate (untrusted dir, config prompt, or an OpenAI-auth modal). Deleting kills its pane and removes it from the pending list. It never became a real agent, so there is no conversation to keep.',
          meta: label,
          okLabel: 'Delete',
        });
        if (!confirmed) return;
        const r = await api(`/api/pending/delete/${encodeURIComponent(label)}`, {
          method: 'POST', credentials: 'same-origin',
        });
        if (!r.ok) { toast(`Delete failed: ${await r.text()}`, true); return; }
        toast(`deleted pending spawn: ${label}`);
        changed();
        return;
      }
      case 'term-dir': {
        // Click on a CWD path cell — the cell already names one
        // specific directory, so open a terminal there straight
        // away, skipping the term button's 3-way picker modal.
        const which = data.which || 'current';
        // With web terminals as the default (config dashboard.default_terminal
        // = "web"), open a browser web-term pane in that directory instead of
        // a native window. The dir is already known, so no picker promise.
        if (webTerminalDefault()) { openWebTermPane(agent, label, which, { group }); return; }
        const r = await fetch(`/api/term/${encodeURIComponent(agent)}`, {
          method: 'POST', credentials: 'same-origin',
          headers: { 'Content-Type': 'application/json' },
          body: JSON.stringify({ which, group }),
        });
        if (!r.ok) { toast(`Open terminal failed: ${await r.text()}`, true); return; }
        const info = await r.json().catch(() => ({}));
        if (info.mode === 'browser') { openTerminalPane({ ws: info.ws, label }); return; }
        toast(`terminal opened: ${info.dir || which}`);
        return;
      }
      case 'sudo-grant': {
        // Per-row affordance: the sudo variant of the permission editor,
        // the one the Sudo tab's "+ Grant sudo" button opens, on this agent.
        // Modal handles the rest (validation, POST /api/sudo,
        // refresh).
        openSudoEditModal(agent, label, node);
        return;
      }
      case 'perm-edit': {
        // Per-row affordance: open the permanent-permission editor
        // for this agent. Distinct from sudo-grant — that elevation
        // is time-bounded, these overrides persist.
        openPermEditModal(conv, label, node);
        return;
      }
      case 'sudo-manage': {
        // Click on the 🔓 badge: open the Access tab's Sudo sub-view
        // pre-filtered to this agent so the human can revoke specific
        // grants without scrolling through unrelated rows.
        featureState('access')?.setSudoQuery(shortId(conv));
        showAccessTab('sudo');
        return;
      }
      case 'promote-agent': {
        // Conversations list → roster. Backend PromoteAgent also
        // reinstates a retired conv, so this one button covers
        // both "never an agent" and "was retired".
        const r = await api(`/api/agents/${encodeURIComponent(conv)}/promote`, {
          method: 'POST', credentials: 'same-origin',
        });
        ok = r.ok;
        if (!ok) { toast(`Promote failed: ${await r.text()}`, true); break; }
        toast(`promoted to agent: ${label}`);
        break;
      }
      case 'retire-agent': {
        // The keyed transaction root owns confirm → POST → recovery →
        // feedback. The command palette and DnD use this same launcher.
        // Retire stays conv-keyed
        // (uses `conv`, not `agent`): the dashboardEnrollmentVerb dangling
        // path only fires for a UUID-shaped selector that FAILS to resolve
        // (a dangling agent whose conversation is gone); a stable agent_id
        // resolves successfully even then and would silently demote the
        // orphan instead of offering to remove it (JOH-322). Another node's
        // retire (here, or on its own page) names its stable ID: that node's
        // route takes no other.
        if (node || globalThis.__tclaudeRemoteNode?.id) await openRetireAgentDialog(data.stableAgent || agent, label, node);
        else await openRetireAgentDialog(conv, label);
        return;
      }
      case 'clone': {
        // Another node's agent (the menu item shows on a peer's rows only):
        // the regular clone dialog, sent to that node.
        openCloneAgentDialog(agent, label, '', node);
        return;
      }
      case 'reinstate-agent': {
        const r = await api(`/api/agents/${encodeURIComponent(agent)}/reinstate`, {
          method: 'POST', credentials: 'same-origin',
        });
        ok = r.ok;
        if (!ok) { toast(`Reinstate failed: ${await r.text()}`, true); break; }
        toast(`reinstated: ${label}`);
        break;
      }
      case 'delete-agent': {
        await openDeleteAgentDialog(agent, label, node);
        return;
      }
      case 'copy-generation-id': {
        // The "Replaced generations" view's lightweight inspect: copy the
        // dead generation's full conv-id so the operator can examine it
        // out-of-band — `claude --resume <id>` from its dir, or
        // `tclaude agent seance --target <id>`. A one-click in-dashboard
        // open of the grave is a planned follow-up.
        // Only claim "copied" when the write worked; otherwise show the id.
        if (await writeClipboard(conv)) {
          toast(`conv-id copied: ${shortId(conv)} — inspect with 'claude --resume' or 'tclaude agent seance --target'`);
          return;
        }
        toast(`conv-id: ${conv}`);
        return;
      }
      case 'delete-generation': {
        // Exact, single-generation delete via the dedicated endpoint, which
        // refuses the actor's live head (409) — so pruning a past generation
        // can never touch the live agent. Distinct from delete-agent (which
        // tears the whole actor down).
        const actor = data.actor || '';
        if (!await confirmModal({
          title: `Delete past generation?`,
          body: `Permanently delete the superseded generation ${label}${actor ? ` of ${actor}` : ''}? `
            + `This removes just this past generation (its transcript .jsonl + DB rows). `
            + `The live agent and its other generations are NOT affected.`,
          okLabel: 'delete generation',
        })) {
          return;
        }
        const r = await api(`/api/agent-generations/${encodeURIComponent(conv)}`, {
          method: 'DELETE', credentials: 'same-origin',
        });
        ok = r.ok;
        if (!ok) { toast(`Delete failed: ${await r.text()}`, true); break; }
        toast(`deleted generation: ${label}`);
        changed();
        return;
      }
      case 'dot-toggle': {
        // The per-agent status light is the agent's sole power
        // control — there are no separate per-agent wake/shutdown
        // row buttons (the dot fully replaces them). It is
        // context-aware:
        //   - offline dot → wake (resume). Non-destructive; starting
        //     a session never needs a confirm.
        //   - online dot → open the Preact shutdown transaction
        //     (Cancel / Soft exit / Force kill). The dialog opens for
        //     EVERY online click, idle or busy: the dot's rendered state can be
        //     stale by click time (the snapshot refreshes
        //     asynchronously), so a dot that looks idle may front an
        //     agent that has since started working — skipping the
        //     confirm there would silently interrupt it.
        // online is read from data-* set by agentStatusDot.
        const online = data.online === '1';
        if (!online) {
          if (!(await ensureClaudeSubscription({ agent, label, node, verb: 'wake it' }))) return;
          await resumeAgentReq(agent, label, false, node);
          return;
        }
        await openShutdownAgentDialog(agent, label, node);
        return;
      }
      case 'spawn-agent': {
        // Open the spawn modal pre-pinned to this group. The
        // modal manages its own POST + refresh on success.
        openAgentSpawnModal({groupName: group});
        return;
      }
      case 'create-subgroup': {
        // Reuse the standard group form, pinned to this group as parent,
        // on the group's node.
        openGroupCreateModal(undefined, group, node);
        return;
      }
      case 'make-steward': {
        openStewardHandoverDialog({ agent, label });
        return;
      }
      case 'send-elsewhere': {
        // The ⚙ "Send elsewhere" items: one launch-target dialog per mode.
        // data-node names another node's agent (a Terminals tab's ⚙).
        const fleet = fleetState.fleet.value;
        const node = data.node ? { id: data.node, name: data.nodeName || data.node.slice(0, 13) } : fleet?.self || { id: 'local', name: 'this node' };
        openLaunchTargetDialog({ mode: data.mode || 'move', agent: launchAgent(data, node) });
        return;
      }
      case 'export-paf': {
        // Agent ⚙ → export (PAF)…: a dialog with the history choices and
        // the credential scan, then a file download (tcl-jkmitn).
        openAgentExport({ agent, label, node: rowNode() });
        return;
      }
      case 'snapshot-agent': {
        // Agent ⚙ → snapshot…: the Snapshots view with this agent preset
        // in its create panel (tcl-3hjdm1).
        openSnapshots({ agent, node: rowNode() });
        return;
      }
      case 'interrupt-agent': {
        // Stop the agent's current turn (the phone's agent menu; the desktop
        // has the terminal's Esc). No confirm: the agent carries on from
        // where it stopped, and a new message starts it again.
        const r = await api(`/api/agents/${encodeURIComponent(agent)}/interrupt`, { method: 'POST', credentials: 'same-origin' });
        if (!r.ok) {
          const text = await r.text();
          let body = {};
          try { body = JSON.parse(text); } catch (_) { /* plain error */ }
          toast(`interrupt ${label} failed: ${body.error || text}`, true);
          return;
        }
        // A Claude Code agent is stopped by Esc in its pane (via: escape).
        let done = {};
        try { done = await r.json(); } catch (_) { /* no body */ }
        toast(done.via === 'escape' ? `Sent Esc to ${label}` : `Interrupted ${label}`);
        refresh();
        return;
      }
      case 'compact-agent': {
        // The menu item only shows where the harness can compact and is
        // disabled offline; the daemon re-checks both. The summary replaces
        // the agent's context, so it asks first.
        const confirmed = await confirmModal({
          title: `Compact ${label}?`,
          body: 'The agent summarises its conversation so far and carries on from the summary. Its detailed context cannot be restored afterwards.',
          okLabel: 'Compact',
        });
        if (!confirmed) return;
        const r = await api(`/api/agents/${encodeURIComponent(agent)}/compact`, { method: 'POST', credentials: 'same-origin' });
        if (!r.ok) {
          const text = await r.text();
          let body = {};
          try { body = JSON.parse(text); } catch (_) { /* plain error */ }
          // A slow compaction is running, not failed: the daemon stopped waiting.
          if (body.code === 'settling') toast(`${label} is still compacting`);
          else toast(`compact ${label} failed: ${body.error || text}`, true);
          return;
        }
        toast(`Asked ${label} to compact`);
        refresh();
        return;
      }
      case 'reincarnate': {
        // Open the reincarnate modal pre-populated with this
        // agent. The modal enforces the required follow_up and
        // handles the POST + refresh.
        if (!(await ensureClaudeSubscription({ agent, label, node, verb: 'reincarnate it' }))) return;
        openReincarnateAgentDialog(agent, label, node);
        return;
      }
      case 'sandbox-impl': {
        // Open the picker that assigns the durable sandbox implementation. The
        // dialog loads the recorded posture itself — the row's sandbox fields
        // describe the LAST LAUNCH, which is a different question from what the
        // next one will use. For a running agent the dialog asks the daemon to
        // restart it under the new implementation.
        openSandboxImplDialog({
          conv: agent,
          label,
          harness: data.harness || '',
          node,
        });
        return;
      }
      case 'export-summary': {
        // Open the export modal — it asks the live agent to produce a
        // shareable artifact, then polls + downloads it. The button is
        // disabled while the agent is offline, so a click means it was
        // online at render; the daemon re-checks and fast-fails if not.
        openAgentExportDialog(agent, label);
        return;
      }
      case 'debug-export': {
        const response = await api(`/api/agents/${encodeURIComponent(agent)}/debug-export`, {
          method: 'GET', credentials: 'same-origin',
        });
        if (!response.ok) {
          toast(`export debug info failed: ${await response.text()}`, true);
          return;
        }
        const blob = await response.blob();
        const disposition = response.headers.get('Content-Disposition') || '';
        const match = disposition.match(/filename="([^"]+)"/i);
        const filename = match?.[1] || `tclaude-agent-debug-${shortId(agent)}.json`;
        downloadBlob(blob, filename);
        toast(`debug info exported for ${label}`);
        return;
      }
      case 'edit-task': {
        // Operator-only edit of an existing agent's task-reference URL and
        // optional display label. Empty cells expose attach; populated cells
        // keep the label as a normal link and reveal an edit pencil on
        // hover/focus. This row control is a thin event-to-action adapter:
        // the Preact-owned task-link dialog holds all draft/validation/busy
        // state and routes the POST/clear through its action module.
        const oldURL = data.current || '';
        const oldTaskLabel = data.currentTaskLabel || '';
        openTaskLinkDialog({
          node,
          conv: agent,
          agentLabel: label,
          url: oldURL,
          taskLabel: oldTaskLabel,
        });
        return;
      }
      case 'set-group-permissions': {
        const snapshot = ((nodeSnapshot(node) || lastSnapshot)?.groups || []).find(g => g.name === group);
        // owner_scopes rides along so the editor can show (and round-trip) the
        // group's owner-bypass narrowing next to its grants — the two are the
        // same PATCH and the same permission pair.
        openGroupPermEditor(group, snapshot?.permissions || [], snapshot?.permission_scopes || {},
          snapshot?.unreadable_permission_scopes || [], snapshot?.owner_scopes || {}, node);
        return;
      }
      case 'set-group-remote-control': {
        // The group remote-control-policy chip: cycle the group's
        // remote_control_policy inherit → optin → deny → inherit. The chip's
        // data-next carries the value one click sends (computed at render
        // time, mirroring the per-agent notify bell). The policy is a spawn
        // DEFAULT that overrides each spawn profile's own remote_control default
        // — inherit defers to the profile, optin/deny default it on/off — but a
        // per-spawn checkbox / flag still wins over it (JOH-262 revised).
        // PATCH /api/groups/{name} {remote_control_policy}, the same endpoint
        // + method the default_profile / notify_enabled chips use.
        const next = data.next || 'inherit';
        const r = await api(`/api/groups/${encodeURIComponent(group)}`, {
          method: 'PATCH', credentials: 'same-origin',
          headers: { 'Content-Type': 'application/json' },
          body: JSON.stringify({ remote_control_policy: next }),
        });
        if (!r.ok) { toast(`set remote-control policy failed: ${await r.text()}`, true); return; }
        const pretty = next === 'optin' ? 'opt-in (default on)' : next === 'deny' ? 'deny (default off)' : 'inherit (defer to profile)';
        toast(`${group}: remote-control policy → ${pretty}`);
        changed();
        return;
      }
      case 'set-default-spawn-group': {
        const enabled = data.enabled !== '1';
        const r = await api(`/api/groups/${encodeURIComponent(group)}`, {
          method: 'PATCH', credentials: 'same-origin',
          headers: { 'Content-Type': 'application/json' },
          body: JSON.stringify({ default_spawn_group: enabled }),
        });
        if (!r.ok) { toast(`set directory auto-join default failed: ${await r.text()}`, true); return; }
        toast(enabled
          ? `${group}: directory auto-join default selected`
          : `${group}: directory auto-join default cleared`);
        changed();
        return;
      }
      // 'set-group-model' was retired with the per-group default_model
      // (JOH-210): the group 🧠 chip is now a clickable spawn-profile picker
      // (set-group-profile, above), not a model editor. No data-act emits
      // this case.
      case 'set-dash-profile': {
        // The dashboard-level 🧠 chip (groups filter bar): pick the
        // global default spawn profile, which pre-fills the spawn dialog and
        // is also agentd's fallback after a group's own profile. The setter
        // awaits the shared validated API before updating the UI cache.
        const current = data.profile || '';
        openToolbarProfilePicker({ kind: 'profile', current });
        return;
      }
      case 'set-dash-sandbox-profile': {
        // The dashboard-level 🛡 chip: pick the global sandbox profile from
        // the sandbox registry, then repaint the snapshot-backed chip and
        // recompute the spawn dialog's composed policy preview.
        const current = data.sandboxProfile || '';
        openToolbarProfilePicker({ kind: 'sandbox', current });
        return;
      }
      case 'export-group': {
        // The format dialog (.zip or .paf) fetches the archive, so a
        // flagged export shows its findings instead of saving an error.
        openGroupExport(group, node);
        return;
      }
      case 'cleanup-group': {
        // Open the bulk-cleanup overlay scoped to this group. The
        // modal manages its own POST + refresh on success.
        openCleanupModal({ mode: 'group', group, node });
        return;
      }
      case 'pull-repositories-group':
      case 'sync-repositories-group': {
        await openGitRepositories(act === 'pull-repositories-group' ? 'pull' : 'sync', group, node);
        return;
      }
      case 'cleanup-worktrees-group': {
        // Open the repo-wide worktree janitor scoped to this group's
        // repo(s). The modal loads + classifies the candidates, owns
        // its POST to /api/worktrees/cleanup, and refreshes on success.
        openWorktreeCleanup(group, node);
        return;
      }
      case 'shutdown-group': {
        // shutdownScope owns its confirm modal, POST, toast
        // and refresh — return so the default toast doesn't fire.
        await shutdownScope('group', group, node);
        return;
      }
      case 'shutdown-all': {
        // The top-bar button: shut down every running agent the
        // dashboard shows. No group context.
        await shutdownScope('all', null);
        return;
      }
      case 'power-on-group': {
        // The inverse of shutdown-group: resume every offline agent
        // in this group. powerOnScope owns its confirm + POST + toast.
        await powerOnScope('group', group, node);
        return;
      }
      case 'power-on-all': {
        // The top-bar button: resume every offline agent the
        // dashboard shows. No group context.
        await powerOnScope('all', null);
        return;
      }
      case 'window-modal-group': {
        // The compatibility launcher freezes this clicked group scope, then
        // hands state/rendering to Preact and effects to plain adapters.
        openWindowModal('group', group);
        return;
      }
      case 'window-modal-all': {
        // The top-bar button: focus/unfocus windows across every
        // agent on the dashboard. No group context.
        openWindowModal('all', null);
        return;
      }
      case 'group-web-term': {
        // The group counterpart of the per-agent "web term" action: open an
        // in-browser throwaway shell in the group's DEFAULT directory
        // (agent_groups.default_cwd), as a pane in the Terminals tab. The
        // menu item is only rendered when the group HAS a default dir, so the
        // server resolve always has a target; a group whose dir was cleared
        // between render and click 404s, which the pane surfaces as an error.
        openGroupWebTermPane(group, label, terminalPaneOptions);
        return;
      }
      case 'set-group-context': {
        // Open the group startup-context editor. Unlike the cwd
        // chip's inline <input>, the context is multi-line, so it
        // gets its own modal with a <textarea>.
        openGroupContextModal(group, node);
        return; // Modal owns the save + refresh.
      }
      case 'group-settings': {
        openGroupSettingsDialog({ group, node });
        return;
      }
      case 'clone-group': {
        // Open the clone-group modal (new name + with/without agents).
        // The modal owns its POST + toast + refresh.
        openGroupCloneModal(group, null, node);
        return;
      }
      case 'template-from-group': {
        // Open the save-group-as-template modal with this group
        // preselected — the quick "turn this working group into a
        // reusable blueprint" path. The modal owns submit + refresh.
        openFromGroupModal(group, node);
        return;
      }
      case 'nest-group': {
        // Open the parent picker (n-level groups-in-groups, JOH-392). The
        // modal owns its PUT + toast + refresh.
        openNestGroupDialog({ group, node });
        return;
      }
      case 'unnest-group': {
        // One-click "back to top level": clear the group's parent directly.
        const r = await api(`/api/groups/${encodeURIComponent(group)}/parent`, {
          method: 'PUT', credentials: 'same-origin',
          headers: { 'Content-Type': 'application/json' },
          body: JSON.stringify({ parent: '' }),
        });
        if (!r.ok) { toast(`Un-nest failed: ${await r.text()}`, true); return; }
        toast(`${group}: moved to top level`);
        changed();
        return;
      }
      case 'delete-group': {
        openDeleteGroupModal(group, node);
        return;
      }
      case 'revoke-owner': {
        const confirmed = await confirmModal({
          title: 'Revoke owner status?',
          body: 'They will lose the implicit power to manage other members of this group (message, reincarnate, compact, rename, clone). The membership row stays.',
          meta: `${label} → ${group}`,
          okLabel: 'Revoke',
        });
        if (!confirmed) return;
        const r = await api(`/api/groups/${encodeURIComponent(group)}/owners/${encodeURIComponent(agent)}`, {
          method: 'DELETE', credentials: 'same-origin',
        });
        ok = r.ok;
        if (!ok) toast(`Revoke failed: ${await r.text()}`, true);
        break;
      }
      case 'cron-new': {
        // Context-aware "+ new cron job" buttons from the Agents
        // tab (per-agent + per-group) land here. data-prefill is a JSON blob
        // describing the prefill state (targetMode, target,
        // groupName, owner). Empty / missing → default form.
        let prefill = {};
        const raw = data.prefill;
        if (raw) {
          try { prefill = JSON.parse(raw); } catch (_) {}
        }
        openCronCreateModal(prefill, node);
        return;
      }
      case 'message-new': {
        // Context-aware "send message" buttons from the Agents row
        // (✉, solo) and group headers (✉ message, group multicast).
        // data-prefill is a JSON blob: { from, targetMode, target,
        // groupName }. Empty / missing → default form.
        let prefill = {};
        const raw = data.prefill;
        if (raw) {
          try { prefill = JSON.parse(raw); } catch (_) {}
        }
        openMessageCreateModal(prefill, node);
        return;
      }
      case 'view-agent-messages': {
        // Deep link from a member-row ⚙ menu: jump to the Messages tab
        // and open this agent's mailbox folder. Read-only navigation —
        // no daemon round-trip, no refresh.
        openMailbox(conv);
        return;
      }
      case 'view-group-messages': {
        // Deep link from a group ⚙ menu: jump to the Messages tab and
        // open this group's folder (all member traffic + the group's
        // multicasts). The "group:<name>" id matches the server's
        // groupMailboxPrefix.
        openMailbox('group:' + group);
        return;
      }
      case 'link-new': {
        // From per-group "+ link" button: preset FROM to the
        // current group so the user only has to pick TO.
        const from = data.from || '';
        openLinkCreate({ from }, node);
        return;
      }
      case 'links-manage': {
        // From a group-header link chip: open the full cross-group
        // Links… management overlay (the former Links tab).
        openLinksManager();
        return;
      }
      case 'link-edit': {
        const id = data.id;
        const from = data.from || '';
        const to = data.to || '';
        const mode = data.mode || '';
        openLinkEdit({ id, from, to, mode, node });
        return;
      }
      case 'link-delete': {
        const id = data.id;
        const from = data.from || '';
        const to = data.to || '';
        // The dashboard's DELETE endpoint requires the link to
        // touch the group in the URL — pass the from group when
        // available, otherwise fall back to the explicit data-group
        // attribute.
        const scope = data.group || from || to;
        // A cross-node row (a group's Links section) names its peer, so the
        // removal asks the cross-node question, or withdraws a request.
        const peerFields = data.peerLabel ? { peerLabel: data.peerLabel, pending: data.pending === '1' } : {};
        await deleteLink({ id, from, to, scope, node, ...peerFields });
        return;
      }
      case 'msg-focus': {
        // Focus the sending agent's terminal AND mark the message read — the
        // human is acting on it. Both are non-destructive; refresh after so
        // the read state + badge update. Focus behaves exactly like the
        // per-row 'jump' eye button: jump to an already-open web pane if there
        // is one; else, with web terminals as the default (config
        // dashboard.default_terminal = "web"), open the agent's live session
        // as a browser pane; else raise the native OS window.
        const id = data.id;
        if (focusTerminalForConv([conv])) {
          toast(`focused: ${label}`);
        } else if (webTerminalDefault()) {
          openWebWindowPane(conv, label, { harness });
          toast(`focused: ${label}`);
        } else {
          const jr = await fetch(`/api/jump/${encodeURIComponent(conv)}`, {
            method: 'POST', credentials: 'same-origin',
          });
          if (jr.ok) toast(`focused: ${label}`);
          else toast(`Focus failed: ${await jr.text()}`, true);
        }
        const rr = await fetch('/api/human-messages/read', {
          method: 'POST', credentials: 'same-origin',
          headers: { 'Content-Type': 'application/json' },
          body: JSON.stringify({ id: parseInt(id, 10) }),
        });
        // Surface a read failure rather than swallow it (parity with
        // msg-mark-read); the jump already happened, so still refresh.
        if (!rr.ok) toast(`Mark read failed: ${await rr.text()}`, true);
        refresh();
        return;
      }
      case 'msg-reply': {
        // Open the reply dialog for this notification. The dialog owns
        // the online gate + Send; here we just hand it the id + sender
        // attributes the reader button carried.
        openHumanReplyModal({
          id: data.id,
          agent: data.agent || '',
          conv: data.conv || '',
          label: data.label || conv,
          subject: data.subject || '',
        });
        return;
      }
      case 'msg-mark-read': {
        const id = data.id;
        const r = await fetch('/api/human-messages/read', {
          method: 'POST', credentials: 'same-origin',
          headers: { 'Content-Type': 'application/json' },
          body: JSON.stringify({ id: parseInt(id, 10) }),
        });
        if (!r.ok) { toast(`Mark read failed: ${await r.text()}`, true); return; }
        toast('message marked read');
        refresh();
        return;
      }
      case 'msg-mark-unread': {
        // The opt-out for the auto-mark-on-open: flag a read notification
        // back to unread, like a mail client. Same endpoint as mark-read,
        // with read:false.
        const id = data.id;
        const r = await fetch('/api/human-messages/read', {
          method: 'POST', credentials: 'same-origin',
          headers: { 'Content-Type': 'application/json' },
          body: JSON.stringify({ id: parseInt(id, 10), read: false }),
        });
        if (!r.ok) { toast(`Mark unread failed: ${await r.text()}`, true); return; }
        toast('message marked unread');
        refresh();
        return;
      }
      case 'msg-mark-all-read': {
        const r = await fetch('/api/human-messages/read', {
          method: 'POST', credentials: 'same-origin',
          headers: { 'Content-Type': 'application/json' },
          body: JSON.stringify({ all: true }),
        });
        if (!r.ok) { toast(`Mark all read failed: ${await r.text()}`, true); return; }
        const res = await r.json().catch(() => ({}));
        toast(`marked ${res.marked || 0} message(s) read`);
        refresh();
        return;
      }
      case 'msg-clear': {
        const confirmed = await confirmModal({
          title: 'Delete read messages?',
          body: 'Permanently deletes every message that has been marked read. Unread messages are kept.',
          okLabel: 'Delete read',
        });
        if (!confirmed) return;
        const r = await fetch('/api/human-messages/clear', {
          method: 'POST', credentials: 'same-origin',
        });
        if (!r.ok) { toast(`Delete failed: ${await r.text()}`, true); return; }
        const res = await r.json().catch(() => ({}));
        toast(`deleted ${res.deleted || 0} read message(s)`);
        refresh();
        return;
      }
      case 'msg-delete': {
        // Per-message delete — read OR unread, the single-row
        // complement to "clear read". Confirm before the hard delete.
        const id = data.id;
        const confirmed = await confirmModal({
          title: 'Delete this message?',
          body: 'Permanently deletes this one message, read or unread. This cannot be undone.',
          meta: `#${id}`,
          okLabel: 'Delete',
        });
        if (!confirmed) return;
        const r = await fetch('/api/human-messages/delete', {
          method: 'POST', credentials: 'same-origin',
          headers: { 'Content-Type': 'application/json' },
          body: JSON.stringify({ id: parseInt(id, 10) }),
        });
        if (!r.ok) { toast(`Delete failed: ${await r.text()}`, true); return; }
        toast('message deleted');
        refresh();
        return;
      }
      default:
        return;
    }
    if (ok) {
      toast(`${act.replace('-', ' ')}: ${label}`);
      changed();
    }
  } catch (err) {
    toast(`Request failed: ${err && err.message || err}`, true);
  }
}
