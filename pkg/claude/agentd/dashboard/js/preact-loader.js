// This source module intentionally has no Preact imports. Each bounded feature
// loads its runtime graph only after claiming its stable hosts.
import { agentGroupMark } from './agent-group-prefix.js';
import { createIslandDescriptor, mountFeatureIsland, mountIslandDescriptor } from './island-lifecycle.js';
import { registerFeatureState } from './feature-state-registry.js';
import { isPhone } from './layout.js';

// openPhoneSpawn opens the Agents view's short spawn sheet (or, on a peer's page, the
// desktop form).
async function openPhoneSpawn({ group = '', from = null, onComposeMessage }) {
  const islandModule = import('./phone-agents-island.js');
  const actionsModule = import('./phone-agent-actions.js');
  const stateModule = import('./snapshot-store.js');
  const [{ openSpawnSheet }, { phoneAgentActions }, { dashboardState }] = await Promise.all([islandModule, actionsModule, stateModule]);
  const actions = phoneAgentActions({ onComposeMessage });
  openSpawnSheet({ state: dashboardState, group, from, openFull: actions.spawn, remoteSpawn: actions.spawn });
}

const shellDescriptor = createIslandDescriptor({
  name: 'shell',
  label: 'Dashboard shell',
  hosts: {
    activityHost: '#shell-activity-root',
    usageHost: '#shell-usage-root',
    spendLimitHost: '#spend-limit-banner-root',
    statusHost: '#shell-status-root',
    notifyHost: '#shell-notify-root',
    creditsHost: '#shell-credits-root',
    creditsLeaderboardHost: '#vegas-leaderboard',
    messagesBadgeHost: '#shell-messages-badge-root',
    metaHost: '#shell-meta-root',
    openMRsHost: '#shell-open-mrs-root',
    openPRsHost: '#shell-open-prs-root',
    disconnectHost: '#shell-disconnect-root',
    confirmHost: '#shell-confirm-root',
    toastHost: '#shell-toast-root',
    paletteButtonHost: '#shell-palette-button-root',
    paletteModalHost: '#shell-palette-modal-root',
  },
  failureClass: 'shell-error',
  load: async ({ hosts, dependencies }) => {
    const islandModule = import('./shell-island.js');
    const dashboardStateModule = import('./snapshot-store.js');
    const groupsStateModule = import('./groups-state.js');
    const shellStateModule = import('./shell-state.js');
    const notifyIslandModule = import('./notify-island.js');
    const notifyStateModule = import('./notify-state.js');
    const notifyActionsModule = import('./notify-menu.js');
    const creditsIslandModule = import('./credits-island.js');
    const creditsStateModule = import('./credits-state.js');
    const paletteIslandModule = import('./palette-island.js');
    const paletteStateModule = import('./palette-state.js');
    const paletteCommandsModule = import('./palette.js');
    const paletteRecentModule = import('./palette-recent.js');
    const prefsModule = import('./prefs.js');
    const [
      { mountShellIsland }, { dashboardState }, { groupsState }, { shellState },
      { mountNotifyIsland }, { notifyState }, { createNotifyActions },
      { mountCreditsIsland }, { creditsState },
      { mountPaletteIsland }, { createPaletteState }, { buildCommands },
      { createPrefsRecentStore }, { dashPrefs },
    ] = await Promise.all([
      islandModule, dashboardStateModule, groupsStateModule, shellStateModule,
      notifyIslandModule, notifyStateModule, notifyActionsModule,
      creditsIslandModule, creditsStateModule,
      paletteIslandModule, paletteStateModule, paletteCommandsModule,
      paletteRecentModule, prefsModule,
    ]);
    const notifyActions = createNotifyActions({
      state: notifyState,
      notify: dependencies.notify,
    });
    const paletteState = createPaletteState({
      snapshot: dashboardState.snapshot,
      commandBuilder: buildCommands,
      onError: dependencies.notify,
      recentStore: createPrefsRecentStore(dashPrefs),
    });
    return {
      state: dashboardState,
      mount: (registerCleanup) => {
        mountShellIsland({
          hosts,
          state: dashboardState,
          groupsState,
          feedback: shellState,
          dependencies,
          registerCleanup,
        });
        mountNotifyIsland({
          host: hosts.notifyHost,
          state: notifyState,
          actions: notifyActions,
          registerCleanup,
        });
        mountCreditsIsland({
          counterHost: hosts.creditsHost,
          leaderboardHost: hosts.creditsLeaderboardHost,
          state: creditsState,
          registerCleanup,
        });
        mountPaletteIsland({
          buttonHost: hosts.paletteButtonHost,
          modalHost: hosts.paletteModalHost,
          state: paletteState,
          snapshot: dashboardState.snapshot,
          registerCleanup,
        });
      },
    };
  },
});

export async function mountShellFeature(dependencies = {}, lifecycleOptions) {
  const cleanup = await mountIslandDescriptor(shellDescriptor, dependencies, lifecycleOptions);
  if (typeof cleanup !== 'function') {
    // Unlike bounded feature islands, the shell owns the confirmation and
    // feedback surfaces used by the rest of bootstrap. Continuing after an
    // aggregate leaf/import failure would leave confirmation promises with no
    // mounted UI capable of resolving them.
    throw new Error('Dashboard shell failed to mount');
  }
  return cleanup;
}

// The phone shell (data-layout="phone"): top bar, bottom nav, More sheet and
// the Now and Board views (phone-shell-island.js). It mounts only on a phone;
// on the desktop its static host stays an empty div.
const phoneShellDescriptor = createIslandDescriptor({
  name: 'phone-shell',
  label: 'Phone shell',
  hosts: { host: '#phone-shell-root' },
  failureClass: 'phone-shell-error',
  load: async ({ hosts: { host }, dependencies }) => {
    const islandModule = import('./phone-shell-island.js');
    const snapshotStoreModule = import('./snapshot-store.js');
    const taskboardContextModule = import('./taskboard-context.js');
    const navHistoryModule = import('./nav-history.js');
    const terminalsTabModule = import('./terminals-tab.js');
    const mailBridgeModule = import('./mail-bridge.js');
    const layoutModule = import('./layout.js');
    const navTabVisibilityModule = import('./nav-tab-visibility.js');
    const holdModule = import('./phone-hold.js');
    const [
      { mountPhoneShellIsland, createPhoneShellState, landsOnNow }, { dashboardState }, { taskboardContext },
      { navigateToPath }, { openWebWindowPane }, { focusAccessRequest }, { setLayoutOverride }, { navTabShown },
      { setAgentMenuOpener },
    ] = await Promise.all([
      islandModule, snapshotStoreModule, taskboardContextModule,
      navHistoryModule, terminalsTabModule, mailBridgeModule, layoutModule,
      navTabVisibilityModule, holdModule,
    ]);
    const doc = host.ownerDocument;
    const navButton = (tab) => doc.querySelector(`nav [data-tab="${tab}"]`);
    // The desktop chrome is hidden on a phone but still in the page: the shell
    // drives the same tab anchors and header buttons, so routing, the lazy tab
    // loaders and the power confirmations stay the desktop's.
    const actions = {
      notify: dependencies.notify,
      navigate: (path) => navigateToPath(path),
      showTab: (tab) => {
        if (dashboardState.activeTab.value !== tab) navButton(tab)?.click();
      },
      tabAvailable: (tab) => {
        const button = navButton(tab);
        return navTabShown(button) && button.getAttribute('aria-disabled') !== 'true';
      },
      openTerminal: (agent) => openWebWindowPane(agent.agentId, agent.name, { harness: agent.harness }),
      message: (agent) => dependencies.onComposeMessage?.({ agent: agent.agentId, label: agent.name }),
      openAccessRequest: (id) => focusAccessRequest(id),
      // An agent's menu (phone-agent-menu.js), as the Agents view opens it;
      // navigate is how Grant sudo… goes to Access from where it was opened.
      agentMenu: async (agent, { navigate } = {}) => {
        const menuModule = import('./phone-agent-menu.js');
        const agentActionsModule = import('./phone-agent-actions.js');
        const groupOrderModule = import('./group-order.js');
        const sheetModule = import('./phone-sheet.js');
        const modelModule = import('./phone-agents-model.js');
        const [{ AgentMenu }, { phoneAgentActions }, { sortGroupsByPref }, { openPhoneSheet }, { groupKey }] = await Promise.all([
          menuModule, agentActionsModule, groupOrderModule, sheetModule, modelModule,
        ]);
        const agentActions = phoneAgentActions({ onComposeMessage: dependencies.onComposeMessage, ...(navigate ? { navigate } : {}) });
        openPhoneSheet({
          label: agent.name, Body: AgentMenu,
          props: { state: dashboardState, order: (groups) => sortGroupsByPref(groups), actions: agentActions, agentKey: agent.agentId,
            groupKey: dashboardState.snapshot.peek()?.groups?.some((entry) => entry.name === agent.group && entry.members?.some((member) => member.agent_id === agent.agentId)) ? groupKey(agent.group) : '' },
        });
      },
      // Now's ＋ Agent: with no group picked.
      spawnAgent: (group = '') => openPhoneSpawn({ group, onComposeMessage: dependencies.onComposeMessage }),
      powerOnAll: () => doc.getElementById('power-on-all-btn')?.click(),
      shutdownAll: () => doc.getElementById('shutdown-all-btn')?.click(),
      desktopSite: () => setLayoutOverride('desktop'),
    };
    const shell = createPhoneShellState({ startOnNow: landsOnNow() });
    // Open sessions' rows: Grant sudo… leaves whatever page the shell shows,
    // as the shell's own views do (phone-shell-island.js leave).
    setAgentMenuOpener((agent) => actions.agentMenu(agent, {
      navigate: (path) => { shell.view.value = null; return navigateToPath(path); },
    }));
    return {
      mount: (registerCleanup) => mountPhoneShellIsland({
        host, shell, state: dashboardState, actions, boardSource: taskboardContext, registerCleanup,
      }),
    };
  },
});

export function mountPhoneShellFeature(dependencies = {}) {
  return mountIslandDescriptor(phoneShellDescriptor, dependencies);
}

// The phone's Agents view (phone-agents-island.js): the Groups tab in the
// phone layout. It mounts only on a phone. The desktop Groups island still
// mounts there, out of sight (phone-agents.css), because a task's ?task= link opens
// its form from the group's board in that tree.
const phoneAgentsDescriptor = createIslandDescriptor({
  name: 'phone-agents',
  label: 'Groups',
  hosts: { host: '#phone-agents-root' },
  failureClass: 'phone-agents-error',
  load: async ({ hosts: { host }, dependencies }) => {
    const islandModule = import('./phone-agents-island.js');
    const snapshotStoreModule = import('./snapshot-store.js');
    const groupOrderModule = import('./group-order.js');
    const actionsModule = import('./phone-agent-actions.js');
    const [{ mountPhoneAgentsIsland }, { dashboardState }, { sortGroupsByPref }, { phoneAgentActions }] = await Promise.all([
      islandModule, snapshotStoreModule, groupOrderModule, actionsModule,
    ]);
    const actions = phoneAgentActions({ onComposeMessage: dependencies.onComposeMessage });
    return {
      mount: (registerCleanup) => mountPhoneAgentsIsland({
        host, state: dashboardState, order: (groups) => sortGroupsByPref(groups), actions, registerCleanup,
      }),
    };
  },
});

export function mountPhoneAgentsFeature(dependencies = {}) {
  return mountIslandDescriptor(phoneAgentsDescriptor, dependencies);
}

// The phone's docked terminal (phone-terminal-island.js): every terminal a
// phone opens lands here instead of a Collab pane.
const phoneTerminalDescriptor = createIslandDescriptor({
  name: 'phone-terminal',
  label: 'Terminal',
  hosts: { host: '#phone-terminal-root' },
  failureClass: 'phone-terminal-error',
  load: async ({ hosts: { host }, dependencies }) => {
    const islandModule = import('./phone-terminal-island.js');
    const terminalsTabModule = import('./terminals-tab.js');
    const terminalsCoreModule = import('./terminals-core.js');
    const xtermLoaderModule = import('./xterm-loader.js');
    const attachConfigModule = import('./terminal-attach-config.js');
    const snapshotStoreModule = import('./snapshot-store.js');
    const agentsModelModule = import('./phone-agents-model.js');
    const agentsIslandModule = import('./phone-agent-menu.js');
    const actionsModule = import('./phone-agent-actions.js');
    const sheetModule = import('./phone-sheet.js');
    const groupOrderModule = import('./group-order.js');
    const navHistoryModule = import('./nav-history.js');
    const companionModelModule = import('./companion-model.js');
    const [
      { mountPhoneTerminalIsland, closePhoneTerminal }, { setPhoneTerminals }, { mountTerminalWidget }, { loadXtermRuntime },
      { terminalAttachWidgetOptions }, { dashboardState }, { agentGroups, findRow }, { AgentMenu },
      { phoneAgentActions }, { openPhoneSheet }, { sortGroupsByPref }, { navigateToPath }, { companionAgents, stewardAgent },
    ] = await Promise.all([
      islandModule, terminalsTabModule, terminalsCoreModule, xtermLoaderModule, attachConfigModule, snapshotStoreModule,
      agentsModelModule, agentsIslandModule, actionsModule, sheetModule, groupOrderModule, navHistoryModule, companionModelModule,
    ]);
    const order = (groups) => sortGroupsByPref(groups);
    // The menu's Grant sudo… goes to Access: the terminal closes first, or the
    // page would open under it (a navigation keeps an open overlay).
    const actions = phoneAgentActions({
      onComposeMessage: dependencies.onComposeMessage,
      navigate: (path) => { closePhoneTerminal(); return navigateToPath(path); },
    });
    // An agent a link names, from the snapshot: its name and harness.
    const agent = (id) => {
      const snapshot = dashboardState.snapshot.value;
      const members = [...(snapshot?.groups || []).flatMap((g) => g.members || []), ...(snapshot?.ungrouped || [])];
      const member = members.find((m) => m && (m.agent_id === id || m.conv_id === id));
      return member ? { label: member.title || member.name || '', harness: member.state?.harness || member.harness || '' } : null;
    };
    const deps = {
      agent,
      // The Steward in the seat (companion-model.js), whose terminal can
      // float over the page.
      isSteward: (id) => stewardAgent(companionAgents(dashboardState.snapshot.value))?.agentId === id,
      // The snapshot's harness catalog (tmux_scrollback), for wheelCopyMode.
      harnesses: () => dashboardState.snapshot.value?.harnesses || [],
      widgetFactory: mountTerminalWidget,
      loadRuntime: () => loadXtermRuntime(),
      widgetOptions: (seed) => terminalAttachWidgetOptions(seed.terminalAttach),
      onComposeMessage: dependencies.onComposeMessage,
      // The agent's row as the Agents view shows it (its state and group),
      // read from the live snapshot, or null.
      agentRow: (id) => findRow(agentGroups(dashboardState.snapshot.value, order), id),
      // The agent's group for its title ("tclaude/lead", agent-group-prefix.js).
      groupMark: (id, openedFrom) => agentGroupMark(dashboardState.snapshot.value, id, openedFrom),
      // ⋯: the agent's menu, as the Agents view opens it.
      // selectText: the terminal's Select, offered where Terminal would be.
      agentMenu: (row, { selectText = null } = {}) => openPhoneSheet({
        label: row.name, Body: AgentMenu,
        props: { state: dashboardState, order, actions, agentKey: row.key, groupKey: '', here: true, selectText },
      }),
    };
    return {
      mount: (registerCleanup) => mountPhoneTerminalIsland({ host, deps, register: setPhoneTerminals, registerCleanup }),
    };
  },
});

export function mountPhoneTerminalFeature(dependencies = {}) {
  return mountIslandDescriptor(phoneTerminalDescriptor, dependencies);
}

// The phone's Settings (phone-config-island.js): a section list over the
// desktop Config form, which shows one section at a time below it.
const phoneConfigDescriptor = createIslandDescriptor({
  name: 'phone-config',
  label: 'Settings',
  hosts: { host: '#phone-config-root' },
  failureClass: 'phone-config-error',
  load: async ({ hosts: { host } }) => {
    const islandModule = import('./phone-config-island.js');
    const snapshotStoreModule = import('./snapshot-store.js');
    const configPanelModule = import('./config-panel.js');
    const configMarkupModule = import('./config-form-markup.js');
    const layoutModule = import('./layout.js');
    const slopModule = import('./slop.js');
    const configStateModule = import('./config-state.js');
    const shellStateModule = import('./shell-state.js');
    const [
      { mountPhoneConfigIsland }, { dashboardState }, { configLocation, setConfigPanel },
      { CONFIG_PANELS }, { setLayoutOverride }, { isWizardActive, toggleWizard }, { configState }, { shellConfirm },
    ] = await Promise.all([
      islandModule, snapshotStoreModule, configPanelModule, configMarkupModule, layoutModule, slopModule,
      configStateModule, shellStateModule,
    ]);
    const actions = {
      // Opening a section is a navigation, as on the desktop rail; it says
      // whether it recorded a history entry (not when already there).
      showSection: (id) => {
        if (!setConfigPanel(id)) return false;
        host.ownerDocument.dispatchEvent(new CustomEvent('tclaude:navigated', { detail: { location: configLocation(id) } }));
        return true;
      },
      back: () => globalThis.history.back(),
      // Desktop site reloads the page: unsaved edits in the form would go
      // without a word, so it asks first, as the form's node switch does.
      desktopSite: async () => {
        if (configState.dirty.value && !(await shellConfirm({
          title: 'Switch to the desktop site?',
          body: 'Settings has unsaved changes. Switching reloads the page and drops them.',
          okLabel: 'Drop changes and switch',
        }))) return;
        setLayoutOverride('desktop');
      },
      isWizard: () => isWizardActive(),
      toggleWizard: () => toggleWizard(),
      // What Settings shows (a section, or the list over a section), so a
      // reload shows it again.
      remember: (open, panel) => {
        try { globalThis.sessionStorage?.setItem(OPEN_KEY, open || `list:${panel}`); } catch { /* best effort */ }
      },
    };
    // A link to a section opens it, and a bare /config shows the list. The
    // list's URL names a section too (the one the form last showed), so a
    // reload of the list, remembered for this browser session, shows the
    // list again; any other section the URL names opens.
    const OPEN_KEY = 'tclaude.phone.config.open';
    let remembered = null;
    try { remembered = globalThis.sessionStorage?.getItem(OPEN_KEY); } catch { /* storage unavailable */ }
    // The section comes from the URL itself: the router applies the link to
    // configPanel only after this island loads, and until then configPanel
    // holds the section this browser showed last.
    const linkedPath = /^\/config\/([^/]+)/.exec(globalThis.location?.pathname || '');
    let linked = '';
    try { linked = linkedPath ? decodeURIComponent(linkedPath[1]) : ''; } catch { /* a malformed link opens the list */ }
    const initialOpen = remembered === `list:${linked}` ? '' : linked;
    return {
      mount: (registerCleanup) => mountPhoneConfigIsland({
        host, state: dashboardState, config: configState, panels: CONFIG_PANELS, actions, initialOpen, registerCleanup,
      }),
    };
  },
});

export function mountPhoneConfigFeature(dependencies = {}) {
  return mountIslandDescriptor(phoneConfigDescriptor, dependencies);
}

const groupsDescriptor = createIslandDescriptor({
  name: 'groups',
  label: 'Groups',
  hosts: {
    routeMapHost: '#groups-route-map-root',
    filterHost: '#groups-filter-root',
    listHost: '#groups-list',
    memberDialogHost: '#groups-member-dialog-root',
    addMemberDialogHost: '#groups-add-member-dialog-root',
  },
  failureClass: 'groups-error',
  load: async ({ hosts: {
    routeMapHost, filterHost, listHost, memberDialogHost, addMemberDialogHost,
  }, dependencies }) => {
    const islandModule = import('./groups-island.js');
    const routeMapModule = import('./groups-route-map.js');
    const memberEditorModule = import('./member-editor-island.js');
    const addMemberDialogModule = import('./add-member-dialog-island.js');
    const stateModule = import('./groups-state.js');
    const actionsModule = import('./groups-actions.js');
    const [
      { mountGroupsIsland }, { mountGroupsRouteMap }, { mountGroupsMemberEditor },
      { mountGroupsAddMemberDialog },
      { groupsState }, { createGroupsActions },
    ] = await Promise.all([
      islandModule, routeMapModule, memberEditorModule, addMemberDialogModule, stateModule, actionsModule,
    ]);
    const actions = createGroupsActions({ state: groupsState, ...dependencies });
    return {
      state: groupsState,
      mount: (registerCleanup) => {
        // The fused Groups view runs this node's groups through these too.
        registerCleanup(registerFeatureState('groups-actions', actions));
        mountGroupsIsland({
          filterHost, listHost, state: groupsState, actions,
          registerCleanup,
        });
        mountGroupsRouteMap({ host: routeMapHost, state: groupsState, registerCleanup });
        mountGroupsMemberEditor({
          host: memberDialogHost, state: groupsState, actions,
          confirmDiscard: dependencies.confirmDiscard, registerCleanup,
        });
        mountGroupsAddMemberDialog({
          host: addMemberDialogHost, state: groupsState, actions,
          confirmDiscard: dependencies.confirmDiscard, registerCleanup,
        });
      },
    };
  },
});

export function mountGroupsFeature(dependencies = {}) {
  return mountIslandDescriptor(groupsDescriptor, dependencies);
}

// The quick reader belongs to no tab: the Groups member rows and the Terminals
// tab strip both raise it, and it draws over whichever tab is showing. Its own
// island keeps it alive when either of those features fails to mount, and
// keeps a missing reader host from taking a whole tab down with it.
const humanNotificationsDescriptor = createIslandDescriptor({
  name: 'human-notifications',
  label: 'Human notification reader',
  hosts: { host: '#human-notification-reader-root' },
  failureClass: 'human-notifications-error',
  load: async ({ hosts: { host }, dependencies }) => {
    const islandModule = import('./human-notification-reader-island.js');
    const dashboardStateModule = import('./snapshot-store.js');
    const groupsStateModule = import('./groups-state.js');
    const [{ mountHumanNotificationReaderIsland }, { dashboardState }, { groupsState }] =
      await Promise.all([islandModule, dashboardStateModule, groupsStateModule]);
    // Read the store every island sees — the reader must work even where the
    // Groups feature is absent — but push its optimistic read/unread edit into
    // the Groups store too, so the member row, the terminal tab glyph and the
    // top-bar hint all move together instead of at the next poll.
    const state = {
      snapshot: dashboardState.snapshot,
      publish: (next) => {
        dashboardState.publishLocalEdit(next);
        groupsState.publish(next);
      },
    };
    return {
      mount: (registerCleanup) => mountHumanNotificationReaderIsland({
        host, state, actions: { reportError: dependencies.notify }, registerCleanup,
      }),
    };
  },
});

export function mountHumanNotificationsFeature(dependencies = {}) {
  return mountIslandDescriptor(humanNotificationsDescriptor, dependencies);
}

const linksDescriptor = createIslandDescriptor({
  name: 'links',
  label: 'Inter-group links',
  hosts: { host: '#links-feature-root' },
  failureClass: 'links-error',
  load: async ({ hosts: { host }, dependencies }) => {
    const islandModule = import('./links-island.js');
    const stateModule = import('./links-state.js');
    const actionsModule = import('./links-actions.js');
    const [{ mountLinksIsland }, { linksState }, { createLinksActions }] = await Promise.all([
      islandModule, stateModule, actionsModule,
    ]);
    const actions = createLinksActions({ state: linksState, ...dependencies });
    return {
      state: linksState,
      mount: (registerCleanup) => mountLinksIsland({
        host, state: linksState, actions,
        confirmDiscard: dependencies.confirmDiscard, registerCleanup,
      }),
    };
  },
});

export function mountLinksFeature(dependencies = {}) {
  return mountIslandDescriptor(linksDescriptor, dependencies);
}

const spawnHarnessPolicyDescriptor = createIslandDescriptor({
  name: 'spawn-harness-policy',
  label: 'Cross-harness spawn policy',
  hosts: { host: '#spawn-harness-policy-root' },
  failureClass: 'spawn-harness-policy-error',
  load: async ({ hosts: { host }, dependencies }) => {
    const { mountSpawnHarnessPolicyIsland } = await import('./spawn-harness-policy-island.js');
    return {
      mount: (registerCleanup) => mountSpawnHarnessPolicyIsland({
        host, confirmDiscard: dependencies.confirmDiscard,
        notify: dependencies.notify, registerCleanup,
      }),
    };
  },
});

export function mountSpawnHarnessPolicyFeature(dependencies = {}) {
  return mountIslandDescriptor(spawnHarnessPolicyDescriptor, dependencies);
}

const dockDescriptor = createIslandDescriptor({
  name: 'dock',
  label: 'Dock',
  hosts: { host: '#dock-body' },
  failureClass: 'dock-error',
  load: async ({ hosts: { host } }) => {
    const islandModule = import('./dock-island.js');
    const stateModule = import('./dock-state.js');
    const controllerModule = import('./dock.js');
    const [
      { mountDockIsland }, { dockState },
      { dockSections, isDockSectionOpen, setDockSectionOpen, dockNotify, dockNodeOps },
    ] = await Promise.all([islandModule, stateModule, controllerModule]);
    return {
      state: dockState,
      mount: (registerCleanup) => mountDockIsland({
        host, state: dockState, sections: dockSections,
        isSectionOpen: isDockSectionOpen, setSectionOpen: setDockSectionOpen,
        notify: dockNotify, nodeOps: dockNodeOps, registerCleanup,
      }),
    };
  },
});

export function mountDockFeature(dependencies = {}) {
  return mountIslandDescriptor(dockDescriptor, dependencies);
}

// The companion (tcl-6i0283): a floating window over every view that hosts
// agents' native terminals, with the Steward as its default helper.
const companionDescriptor = createIslandDescriptor({
  name: 'companion',
  label: 'Companion',
  hosts: { host: '#companion-root' },
  failureClass: 'companion-error',
  load: async ({ hosts: { host }, dependencies }) => {
    const islandModule = import('./companion-island.js');
    const snapshotStoreModule = import('./snapshot-store.js');
    const prefsModule = import('./prefs.js');
    const terminalsCoreModule = import('./terminals-core.js');
    const xtermLoaderModule = import('./xterm-loader.js');
    const terminalsTabModule = import('./terminals-tab.js');
    const [
      { mountCompanionIsland }, { dashboardState }, { dashPrefs },
      { mountTerminalWidget }, { loadXtermRuntime }, { closeTerminalsForConvs, detachWebWindow, openWebWindowPane },
    ] = await Promise.all([
      islandModule, snapshotStoreModule, prefsModule,
      terminalsCoreModule, xtermLoaderModule, terminalsTabModule,
    ]);
    return {
      mount: (registerCleanup) => mountCompanionIsland({
        host, registerCleanup,
        snapshot: dashboardState.snapshot, activeTab: dashboardState.activeTab, prefs: dashPrefs,
        notify: dependencies.notify, widgetFactory: mountTerminalWidget, loadRuntime: loadXtermRuntime,
        closeTerminalPanes: closeTerminalsForConvs, onComposeMessage: dependencies.onComposeMessage,
        openPermissions: dependencies.openPermissions, openSudo: dependencies.openSudo, openGroupPermissions: dependencies.openGroupPermissions,
        detachWindow: (agent, label, options) => detachWebWindow(agent, label, options),
        openStewardHandover: async (agent, label) => {
          const { openStewardHandoverDialog } = await import('./action-dialog-controller.js');
          return openStewardHandoverDialog({ agent, label });
        },
        openMorph: async (agent) => {
          const controllerModule = import('./action-dialog-controller.js');
          const launchModule = import('./launch-target-dialog.js');
          const fleetModule = import('./fleet-state.js');
          const modelModule = import('./companion-model.js');
          const [{ openLaunchTargetDialog }, { launchAgent }, { fleetState }, { companionLaunchData }] = await Promise.all([
            controllerModule, launchModule, fleetModule, modelModule,
          ]);
          const fleet = fleetState.fleet.value;
          const node = fleet?.self || { id: 'local', name: 'this node' };
          return openLaunchTargetDialog({ mode: 'morph', agent: launchAgent(companionLaunchData(agent, fleet), node) });
        },
        openTerminalsPane: (agent, label, harness) => openWebWindowPane(agent, label, { harness }),
        navigate: async (path) => {
          const { navigateToPath } = await import('./nav-history.js');
          return navigateToPath(path);
        },
      }),
    };
  },
});

// The quick permissions panel: its own island, because a companion pill, a
// Terminals tab and the access banner all raise it.
const accessPanelDescriptor = createIslandDescriptor({
  name: 'access-panel',
  label: 'Permission requests',
  hosts: { host: '#access-panel-root' },
  failureClass: 'access-panel-error',
  load: async ({ hosts: { host }, dependencies }) => {
    const islandModule = import('./access-panel-island.js');
    const snapshotStoreModule = import('./snapshot-store.js');
    const [{ mountAccessPanelIsland }, { dashboardState }] = await Promise.all([islandModule, snapshotStoreModule]);
    return {
      mount: (registerCleanup) => mountAccessPanelIsland({
        host, registerCleanup, snapshot: dashboardState.snapshot,
        fetchImpl: (...args) => globalThis.fetch(...args), notify: dependencies.notify,
        openInMessages: async (id) => {
          const { focusAccessRequest } = await import('./mail-bridge.js');
          return focusAccessRequest(id);
        },
      }),
    };
  },
});

// The question and progress for the knowledge base's source download.
const knowledgeSourceDescriptor = createIslandDescriptor({
  name: 'knowledge-source',
  label: 'Source download',
  hosts: { host: '#knowledge-source-root' },
  failureClass: 'knowledge-source-error ui-error',
  load: async ({ hosts: { host }, dependencies }) => {
    const islandModule = import('./knowledge-source-island.js');
    const snapshotStoreModule = import('./snapshot-store.js');
    const [{ mountKnowledgeSourceIsland }, { dashboardState }] = await Promise.all([islandModule, snapshotStoreModule]);
    return {
      mount: (registerCleanup) => mountKnowledgeSourceIsland({
        host, registerCleanup, snapshot: dashboardState.snapshot,
        fetchImpl: (...args) => globalThis.fetch(...args), notify: dependencies.notify,
      }),
    };
  },
});

export function mountKnowledgeSourceFeature(dependencies = {}) {
  return mountIslandDescriptor(knowledgeSourceDescriptor, dependencies);
}

export function mountAccessPanelFeature(dependencies = {}) {
  return mountIslandDescriptor(accessPanelDescriptor, dependencies);
}

// A process editor's browser window of its own (process-editor-window.js, named
// tclaude-process:<token>) shows the editor alone. It gets a copy of this tab's
// session storage, so the companion and the overlay windows would come back in
// it, hidden, with their terminals. They stay out of it.
const processSoloWindow = () => String(globalThis.window?.name || '').startsWith('tclaude-process:');

export function mountCompanionFeature(dependencies = {}) {
  if (processSoloWindow()) return Promise.resolve(null);
  return mountIslandDescriptor(companionDescriptor, dependencies);
}

// A drawing board in its own floating window (tcl-h4y60w). The drawing boards themselves are
// tabs of the terminal shell.
const drawingBoardOverlayDescriptor = createIslandDescriptor({
  name: 'drawing-board-overlay',
  label: 'Drawing board overlay',
  hosts: { host: '#drawing-board-overlay-root' },
  failureClass: 'drawing-board-overlay-error',
  load: async ({ hosts: { host } }) => {
    const islandModule = import('./drawing-board-overlay.js');
    const snapshotStoreModule = import('./snapshot-store.js');
    const [{ mountDrawingBoardOverlayIsland }, { dashboardState }] = await Promise.all([islandModule, snapshotStoreModule]);
    return {
      mount: (registerCleanup) => mountDrawingBoardOverlayIsland({ host, registerCleanup, snapshot: dashboardState.snapshot }),
    };
  },
});

export function mountDrawingBoardOverlayFeature(dependencies = {}) {
  if (processSoloWindow()) return Promise.resolve(null);
  return mountIslandDescriptor(drawingBoardOverlayDescriptor, dependencies);
}

// Terminal chrome and open state are one ownership unit across the nav badge,
// dashboard pane stack. xterm itself remains behind
// the opaque host adapter loaded by terminal-shell-island.js.
const terminalsDescriptor = createIslandDescriptor({
  name: 'terminals',
  label: 'Terminal shell',
  hosts: {
    host: '#terminals-root',
    badgeHost: '#terminals-badge-root',
  },
  failureClass: 'terminals-error',
  load: async ({ hosts: { host, badgeHost }, dependencies }) => {
    const islandModule = import('./terminal-shell-island.js');
    const stateModule = import('./terminal-shell-state.js');
    const actionsModule = import('./terminal-shell-actions.js');
    // The dashboard snapshot is what tells a terminal tab that its agent has
    // unread human notifications. The standalone pop-out shell mounts without
    // it and simply draws no attention glyph.
    const snapshotStoreModule = import('./snapshot-store.js');
    // The node scope: a fused view shows only the ticked nodes' panes.
    const scopeModule = import('./fleet-state.js');
    const [
      { mountTerminalShellIsland, paneGroupMark }, { terminalShellState }, { createTerminalShellActions },
      { dashboardState }, { fleetState },
    ] = await Promise.all([islandModule, stateModule, actionsModule, snapshotStoreModule, scopeModule]);
    const actions = createTerminalShellActions({
      state: terminalShellState,
      groupMarkOf: (pane) => paneGroupMark(pane, dashboardState.snapshot.value),
      ...dependencies,
    });
    return {
      state: terminalShellState,
      mount: (registerCleanup) => mountTerminalShellIsland({
        host, badgeHost, state: terminalShellState, actions, registerCleanup,
        snapshot: dashboardState.snapshot,
        scope: fleetState,
        widgetFactory: dependencies.widgetFactory,
        onComposeMessage: dependencies.onComposeMessage,
        composeMessageDialogKind: dependencies.composeMessageDialogKind,
      }),
    };
  },
});

export function mountTerminalsFeature(dependencies = {}) {
  return mountIslandDescriptor(terminalsDescriptor, dependencies);
}

// Keep the Jobs graph behind the shared dynamic boundary so a corrupt optional
// asset produces a visible feature-local error rather than preventing the rest
// of the dashboard entry module from booting.
const jobsDescriptor = createIslandDescriptor({
    name: 'jobs',
    label: 'Automations',
    hosts: {
      host: '#jobs-root', badgeHost: '#jobs-badge-root', dialogHost: '#jobs-cron-dialog-root',
    },
    failureClass: 'jobs-error ui-error-box',
    load: async ({ hosts: { host, badgeHost, dialogHost }, dependencies: actionDependencies }) => {
      // Keep import() behind named promises: the repository's intentionally
      // small module-graph scanner recognizes dynamic imports in expressions,
      // while a bare import(...) line is intentionally rejected as ambiguous.
      const islandModule = import('./jobs-island.js');
      const stateModule = import('./jobs-state.js');
      const actionsModule = import('./jobs-actions.js');
      const [{ mountJobsIsland }, { jobsState }, { createJobsActions }] =
        await Promise.all([islandModule, stateModule, actionsModule]);
      const jobsActions = createJobsActions({ state: jobsState, ...actionDependencies });
      return {
        state: jobsState,
        mount: (registerCleanup) => mountJobsIsland({
          host, badgeHost, dialogHost, state: jobsState, actions: jobsActions,
          confirmDiscard: actionDependencies.confirmDiscard, registerCleanup,
        }),
      };
    },
});

// A phone gets Automations as lists (phone-automations-island.js) over the
// same state and actions, in place of the table and its dialogs.
const phoneJobsDescriptor = createIslandDescriptor({
  name: 'jobs', label: 'Automations', hosts: { host: '#jobs-root' }, failureClass: 'jobs-error ui-error-box',
  load: async ({ hosts: { host }, dependencies: actionDependencies }) => {
    const islandModule = import('./phone-automations-island.js');
    const stateModule = import('./jobs-state.js');
    const actionsModule = import('./jobs-actions.js');
    const [{ mountPhoneJobsIsland }, { jobsState }, { createJobsActions }] =
      await Promise.all([islandModule, stateModule, actionsModule]);
    const jobsActions = createJobsActions({ state: jobsState, ...actionDependencies });
    return {
      state: jobsState,
      mount: (registerCleanup) => mountPhoneJobsIsland({ host, state: jobsState, actions: jobsActions, registerCleanup }),
    };
  },
});

export async function mountJobsFeature(actionDependencies) {
  if (isPhone) return mountIslandDescriptor(phoneJobsDescriptor, actionDependencies);
  return mountIslandDescriptor(jobsDescriptor, actionDependencies);
}

// The Plugins tab, nav badge, and modal form one guarded ownership unit.
const pluginsDescriptor = createIslandDescriptor({
    name: 'plugins',
    label: 'Plugins',
    hosts: {
      host: '#plugins-root', badgeHost: '#plugins-badge-root', modalHost: '#plugins-modal-root',
    },
    failureClass: 'plugins-error',
    load: async ({ hosts: { host, badgeHost, modalHost }, dependencies: actionDependencies }) => {
      const island = loadPluginsIsland();
      const stateModule = import('./plugins-state.js');
      const actionsModule = import('./plugins-actions.js');
      const [{ pluginsState }, { createPluginsActions }] = await Promise.all([stateModule, actionsModule]);
      const mountPluginsIsland = await island;
      const pluginsActions = createPluginsActions({ ...actionDependencies, state: pluginsState });
      return {
        state: pluginsState,
        mount: (registerCleanup) => mountPluginsIsland({
          host, badgeHost, modalHost, state: pluginsState, actions: pluginsActions, registerCleanup,
        }),
      };
    },
});

export async function mountPluginsFeature(actionDependencies) {
  return mountIslandDescriptor(pluginsDescriptor, actionDependencies);
}

// The Chat tab (features.chat). It is mounted either way and stays idle, and
// its tab hidden, until the snapshot has the chat.
const chatDescriptor = createIslandDescriptor({
  name: 'chat', label: 'Chat', hosts: { host: '#chat-root', badgeHost: '#chat-badge-root' }, failureClass: 'chat-error ui-error-box',
  load: async ({ hosts: { host, badgeHost } }) => {
    const islandModule = import('./chat-tab-island.js');
    const stateModule = import('./chat-tab-state.js');
    const apiModule = import('./chat-tab-api.js');
    const actionsModule = import('./chat-tab-actions.js');
    const liveModule = import('./chat-tab-live.js');
    const dashboardStateModule = import('./snapshot-store.js');
    const prefsModule = import('./prefs.js');
    const filterModule = import('./chat-tab-filter.js');
    const mergedModule = import('./chat-tab-waiting-merged.js');
    const fleetModule = import('./chat-tab-waiting-nodes.js');
    const openSpawn = async (options) => (await import('./agent-spawn-controller.js')).openAgentSpawnModal(options);
    const [{ mountChatTab }, { createChatState }, { createChatAPI }, { createChatActions }, { createChatLive }, { dashboardState }, { dashPrefs }, { createClosed }, { createWaitingMerged }, { tickedMachines }] = await Promise.all([
      islandModule, stateModule, apiModule, actionsModule, liveModule, dashboardStateModule, prefsModule, filterModule, mergedModule, fleetModule,
    ]);
    const LAST = 'tclaude.dash.chat.channel';
    const live = createChatLive({ onChange: (news) => state.changed(news) });
    const api = createChatAPI();
    const state = createChatState({
      api, live, merged: createWaitingMerged(), closedIn: createClosed(dashPrefs),
      remember: { get: () => dashPrefs.getItem(LAST) || '', set: (id) => dashPrefs.setItem(LAST, id) },
      announce: (location, correction) => document.dispatchEvent(new CustomEvent('tclaude:navigated', { detail: { location, correction } })),
    });
    return {
      state,
      mount: (registerCleanup) => mountChatTab({ machines: tickedMachines, host, badgeHost, state, actions: createChatActions({ api, state, takesFiles: true, openSpawn, snapshot: () => dashboardState.snapshot.peek() }), dashboard: dashboardState, registerCleanup }),
    };
  },
});

// A phone gets the chat as screens of its own (phone-chat-island.js), on the same
// state and actions.
const phoneChatDescriptor = createIslandDescriptor({
  name: 'chat', label: 'Chat', hosts: { host: '#chat-root', badgeHost: '#chat-badge-root' }, failureClass: 'chat-error ui-error-box',
  load: async ({ hosts: { host, badgeHost } }) => {
    const islandModule = import('./phone-chat-island.js');
    const stateModule = import('./chat-tab-state.js');
    const apiModule = import('./chat-tab-api.js');
    const actionsModule = import('./chat-tab-actions.js');
    const liveModule = import('./chat-tab-live.js');
    const dashboardStateModule = import('./snapshot-store.js');
    const prefsModule = import('./prefs.js');
    const filterModule = import('./chat-tab-filter.js');
    const openSpawn = ({ groupName, defaultGroup, from, initialMessage, attachments }) => openPhoneSpawn({ group: groupName || defaultGroup, from: { ...from, anyGroup: !groupName, message: initialMessage, files: attachments } });
    const mergedModule = import('./chat-tab-waiting-merged.js');
    const fleetModule = import('./chat-tab-waiting-nodes.js');
    const [{ mountPhoneChat }, { createChatState }, { createChatAPI }, { createChatActions }, { createChatLive }, { dashboardState }, { dashPrefs }, { createClosed }, { createWaitingMerged }, { allMachines }] = await Promise.all([
      islandModule, stateModule, apiModule, actionsModule, liveModule, dashboardStateModule, prefsModule, filterModule, mergedModule, fleetModule,
    ]);
    const live = createChatLive({ onChange: (news) => state.changed(news) });
    const api = createChatAPI();
    const state = createChatState({
      api, live, merged: createWaitingMerged(), home: true, closedIn: createClosed(dashPrefs),
      announce: (location, correction) => document.dispatchEvent(new CustomEvent('tclaude:navigated', { detail: { location, correction } })),
    });
    return {
      state,
      mount: (registerCleanup) => mountPhoneChat({ machines: allMachines, host, badgeHost, state, actions: createChatActions({ api, state, takesFiles: true, openSpawn, snapshot: () => dashboardState.snapshot.peek() }), dashboard: dashboardState, registerCleanup }),
    };
  },
});

export function mountChatFeature(dependencies = {}) {
  return mountIslandDescriptor(isPhone ? phoneChatDescriptor : chatDescriptor, dependencies);
}

export async function mountCostsFeature(actionDependencies = {}) {
  const host = document.querySelector('#costs-root');
  if (!host) return null;
  return mountFeatureIsland({
    name: 'costs', label: 'Costs', hosts: [host], failureClass: 'costs-error',
    load: async () => {
      const islandModule = import('./costs-island.js');
      const stateModule = import('./costs-state.js');
      const actionsModule = import('./costs-actions.js');
      const [{ mountCostsIsland }, { costsState }, { createCostsActions }] =
        await Promise.all([islandModule, stateModule, actionsModule]);
      const costsActions = createCostsActions({ state: costsState, ...actionDependencies });
      return {
        state: costsState,
        mount: (registerCleanup) => mountCostsIsland({
          host, state: costsState, actions: costsActions, registerCleanup,
        }),
      };
    },
  });
}

// The Usage tab's hub: the Overview / Quota / Costs subnav, the Overview
// itself (read off the two halves' states), and the tab's visibility.
export async function mountUsageHubFeature() {
  const host = document.querySelector('#usage-hub-root');
  if (!host) return null;
  return mountFeatureIsland({
    name: 'usage-hub', label: 'Usage', hosts: [host], failureClass: 'usage-hub-error',
    load: async () => {
      const islandModule = import('./usage-hub-island.js');
      const stateModule = import('./usage-hub-state.js');
      const quotaStateModule = import('./usage-history-state.js');
      const costsStateModule = import('./costs-state.js');
      const [{ mountUsageHubIsland }, { usageHubState }, { usageHistoryState }, { costsState }] =
        await Promise.all([islandModule, stateModule, quotaStateModule, costsStateModule]);
      return {
        state: usageHubState,
        mount: (registerCleanup) => mountUsageHubIsland({
          host, state: usageHubState, quotaState: usageHistoryState, costsState, registerCleanup,
        }),
      };
    },
  });
}

export async function mountUsageHistoryFeature(actionDependencies = {}) {
  const host = document.querySelector('#usage-root');
  if (!host) return null;
  return mountFeatureIsland({
    name: 'usage', label: 'Usage', hosts: [host], failureClass: 'usage-history-error ui-error',
    load: async () => {
      const islandModule = import('./usage-history-island.js');
      const stateModule = import('./usage-history-state.js');
      const actionsModule = import('./usage-history-actions.js');
      const [{ mountUsageHistoryIsland }, { usageHistoryState }, { createUsageHistoryActions }] =
        await Promise.all([islandModule, stateModule, actionsModule]);
      const actions = createUsageHistoryActions({ state: usageHistoryState, ...actionDependencies });
      return {
        state: usageHistoryState,
        mount: (registerCleanup) => mountUsageHistoryIsland({
          host, state: usageHistoryState, actions, registerCleanup,
        }),
      };
    },
  });
}

// The phone's Access tab (phone-access-island.js) runs on the same state and
// actions, plus the snapshot for the access requests it answers.
function mountPhoneAccessFeature(host, actionDependencies) {
  return mountFeatureIsland({
    name: 'access', label: 'Access', hosts: [host], failureClass: 'access-error',
    load: async () => {
      const islandModule = import('./phone-access-island.js');
      const stateModule = import('./access-state.js');
      const actionsModule = import('./access-actions.js');
      const snapshotModule = import('./snapshot-store.js');
      const mailBridgeModule = import('./mail-bridge.js');
      const [{ mountPhoneAccessIsland }, { accessState }, { createAccessActions }, { dashboardState }, { focusAccessRequest }] =
        await Promise.all([islandModule, stateModule, actionsModule, snapshotModule, mailBridgeModule]);
      const accessActions = createAccessActions({ ...actionDependencies, state: accessState });
      return {
        state: accessState,
        mount: (registerCleanup) => mountPhoneAccessIsland({
          host, state: accessState, actions: accessActions, snapshot: dashboardState.snapshot,
          notify: actionDependencies.notify, openInMail: (id) => focusAccessRequest(id), refresh: actionDependencies.refresh, registerCleanup,
        }),
      };
    },
  });
}

export async function mountAccessFeature(actionDependencies) {
  const host = document.querySelector('#access-root');
  if (!host) return null;
  if (isPhone) return mountPhoneAccessFeature(host, actionDependencies);
  return mountFeatureIsland({
    name: 'access', label: 'Access', hosts: [host], failureClass: 'access-error',
    load: async () => {
      const islandModule = import('./access-island.js');
      const stateModule = import('./access-state.js');
      const actionsModule = import('./access-actions.js');
      const [{ mountAccessIsland }, { accessState }, { createAccessActions }] =
        await Promise.all([islandModule, stateModule, actionsModule]);
      const accessActions = createAccessActions({ ...actionDependencies, state: accessState });
      return {
        state: accessState,
        mount: (registerCleanup) => mountAccessIsland({
          host, state: accessState, actions: accessActions, registerCleanup,
        }),
      };
    },
  });
}

const voiceWakeDescriptor = createIslandDescriptor({
  name: 'voice-wake',
  label: 'Wake listener',
  hosts: { host: '#voice-wake-root' },
  failureClass: 'voice-wake-error',
  load: async ({ hosts: { host }, dependencies }) => {
    const islandModule = import('./voice-wake-island.js');
    const snapshotModule = import('./snapshot-store.js');
    const [{ mountVoiceWakeIsland }, { dashboardState }] = await Promise.all([islandModule, snapshotModule]);
    return {
      state: null,
      mount: (registerCleanup) => registerCleanup(mountVoiceWakeIsland({ host, snapshot: dependencies.snapshot || dashboardState.snapshot })),
    };
  },
});

// mountVoiceWakeFeature runs on the dashboard and in detached terminal windows.
export function mountVoiceWakeFeature(dependencies = {}) {
  return mountIslandDescriptor(voiceWakeDescriptor, dependencies);
}

const messageAccessDialogsDescriptor = createIslandDescriptor({
  name: 'message-access-dialogs',
  label: 'Message and access dialogs',
  hosts: {
    dialogHost: '#message-access-dialog-root',
  },
  failureClass: 'message-access-dialog-error ui-error-box',
  load: async ({ hosts, dependencies }) => {
    const islandModule = import('./message-access-dialog-island.js');
    const stateModule = import('./message-access-dialog-state.js');
    const actionsModule = import('./message-access-dialog-actions.js');
    const snapshotModule = import('./snapshot-store.js');
    const overlayModule = import('./overlay-stack.js');
    const [
      { mountMessageAccessDialogIsland }, { createMessageAccessDialogState },
      { createMessageAccessDialogActions }, { dashboardState }, { hasShownOverlay },
    ] = await Promise.all([islandModule, stateModule, actionsModule, snapshotModule, overlayModule]);
    const state = createMessageAccessDialogState({ canRestoreFocus: () => !hasShownOverlay() });
    const actions = createMessageAccessDialogActions({ ...dependencies });
    return {
      state,
      mount: (registerCleanup) => mountMessageAccessDialogIsland({
        ...hosts, state, actions, snapshot: dashboardState.snapshot,
        confirmDiscard: dependencies.confirmDiscard, registerCleanup,
      }),
    };
  },
});

export function mountMessageAccessDialogsFeature(dependencies = {}) {
  return mountIslandDescriptor(messageAccessDialogsDescriptor, dependencies);
}

const toolbarProfilePickerDescriptor = createIslandDescriptor({
  name: 'toolbar-profile-picker',
  label: 'Dashboard profile picker',
  hosts: {
    profileHost: '#dashboard-default-profile-control',
    sandboxHost: '#dashboard-default-sandbox-profile-control',
  },
  failureClass: 'toolbar-profile-picker-error',
  load: async ({ hosts: { profileHost, sandboxHost }, dependencies }) => {
    const islandModule = import('./toolbar-profile-picker-island.js');
    const stateModule = import('./toolbar-profile-picker-state.js');
    const actionsModule = import('./toolbar-profile-picker-actions.js');
    const [
      { mountToolbarProfilePickerIsland }, { createToolbarProfilePickerState },
      { createToolbarProfilePickerActions },
    ] = await Promise.all([islandModule, stateModule, actionsModule]);
    const state = createToolbarProfilePickerState();
    const actions = createToolbarProfilePickerActions(dependencies);
    return {
      state,
      mount: (registerCleanup) => mountToolbarProfilePickerIsland({
        profileHost, sandboxHost, state, actions, registerCleanup,
      }),
    };
  },
});

const queuedSpawnsDescriptor = createIslandDescriptor({
  name: 'queued-spawns',
  label: 'Queued spawns',
  hosts: { host: '#queued-spawns-control' },
  failureClass: 'queued-spawns-error',
  load: async ({ hosts: { host } }) => {
    const islandModule = import('./queued-spawns-island.js');
    const stateModule = import('./snapshot-store.js');
    const [{ mountQueuedSpawnsIsland }, { dashboardState }] = await Promise.all([
      islandModule, stateModule,
    ]);
    return {
      state: dashboardState,
      mount: (registerCleanup) => mountQueuedSpawnsIsland({
        host, snapshot: dashboardState.snapshot, registerCleanup,
      }),
    };
  },
});

export function mountQueuedSpawnsFeature(dependencies = {}) {
  return mountIslandDescriptor(queuedSpawnsDescriptor, dependencies);
}

export function mountToolbarProfilePickerFeature(dependencies = {}) {
  return mountIslandDescriptor(toolbarProfilePickerDescriptor, dependencies);
}

const messagesDescriptor = createIslandDescriptor({
  name: 'messages', label: 'Messages', hosts: { host: '#messages-root' }, failureClass: 'messages-error ui-error-box',
  load: async ({ hosts: { host } }) => {
    const islandModule = import('./mail-island.js');
    const legacyModule = import('./mail.js');
    const [{ mountMailIsland }, { mailController }] = await Promise.all([islandModule, legacyModule]);
    return {
      state: mailController.state,
      mount: (registerCleanup) => mountMailIsland({ host, controller: mailController, registerCleanup }),
    };
  },
});

// A phone gets Mail (phone-mail-island.js) over the same controller and
// state, in place of the three desktop panes.
const phoneMessagesDescriptor = createIslandDescriptor({
  name: 'messages', label: 'Messages', hosts: { host: '#messages-root' }, failureClass: 'messages-error ui-error-box',
  load: async ({ hosts: { host } }) => {
    const islandModule = import('./phone-mail-island.js');
    const legacyModule = import('./mail.js');
    const [{ mountPhoneMailIsland }, { mailController }] = await Promise.all([islandModule, legacyModule]);
    return {
      state: mailController.state,
      mount: (registerCleanup) => mountPhoneMailIsland({ host, controller: mailController, registerCleanup }),
    };
  },
});

export function mountMessagesFeature(dependencies = {}) {
  return mountIslandDescriptor(isPhone ? phoneMessagesDescriptor : messagesDescriptor, dependencies);
}

// A phone shows the log and the audit log as two-line rows
// (phone-diagnostics.js), and a card per plugin (phone-plugins.js), on the
// desktop views' state and actions.
async function loadLogsIsland() {
  if (isPhone) {
    const { mountPhoneLogsIsland } = await import('./phone-diagnostics.js');
    return mountPhoneLogsIsland;
  }
  const { mountLogsIsland } = await import('./logs-island.js');
  return mountLogsIsland;
}

async function loadAuditIsland() {
  if (isPhone) {
    const { mountPhoneAuditIsland } = await import('./phone-diagnostics.js');
    return mountPhoneAuditIsland;
  }
  const { mountAuditIsland } = await import('./audit-island.js');
  return mountAuditIsland;
}

async function loadPluginsIsland() {
  if (isPhone) {
    const { mountPhonePluginsIsland } = await import('./phone-plugins.js');
    return mountPhonePluginsIsland;
  }
  const { mountPluginsIsland } = await import('./plugins-island.js');
  return mountPluginsIsland;
}

export async function mountLogsFeature(actionDependencies = {}) {
  const host = document.querySelector('#logs-root');
  if (!host) return null;
  return mountFeatureIsland({
    name: 'logs', label: 'Logs', hosts: [host], failureClass: 'logs-error',
    load: async () => {
      const island = loadLogsIsland();
      const stateModule = import('./logs-state.js');
      const actionsModule = import('./logs-actions.js');
      const [{ logsState }, { createLogsActions }] = await Promise.all([stateModule, actionsModule]);
      const mountLogsIsland = await island;
      const logsActions = createLogsActions({ state: logsState, ...actionDependencies });
      return {
        state: logsState,
        mount: (registerCleanup) => mountLogsIsland({
          host, state: logsState, actions: logsActions, registerCleanup,
        }),
      };
    },
  });
}

// The Fleet island owns four hosts: the tab-bar node chips, the top-level
// bar that stands in for the tab strip while the map is open, the map tab, and
// the header marker of a peer's per-node view.
const fleetDescriptor = createIslandDescriptor({
  name: 'fleet', label: 'Fleet nodes',
  // mapHost is listed first: a load failure renders into the first host, and it
  // belongs in the map section, never in the tab bar.
  hosts: { mapHost: '#fleetview-map-root', chipsHost: '#node-chips-root', barHost: '#fleetview-toplevel-root', remoteHost: '#remote-node-root', bannerHost: '#fleetview-scope-banner-root' },
  failureClass: 'fleet-error',
  load: async ({ hosts: { chipsHost, barHost, mapHost, remoteHost, bannerHost }, dependencies }) => {
    const islandModule = import('./fleet-island.js');
    const stateModule = import('./fleet-state.js');
    const actionsModule = import('./fleet-actions.js');
    const [{ mountFleetIsland }, { fleetState }, { createFleetActions }] = await Promise.all([islandModule, stateModule, actionsModule]);
    const actions = createFleetActions({ state: fleetState, ...dependencies });
    return { state: fleetState, mount: (registerCleanup) => mountFleetIsland({ chipsHost, barHost, mapHost, remoteHost, bannerHost, state: fleetState, actions, registerCleanup, navigate: dependencies.navigate, timers: dependencies.timers }) };
  },
});

export function mountFleetFeature(dependencies = {}) {
  return mountIslandDescriptor(fleetDescriptor, dependencies);
}

// The fused Groups view is its own island: it pulls in the Groups renderer,
// and a failure there must not take the node chips down.
const fleetMergedGroupsDescriptor = createIslandDescriptor({
  name: 'fleet-merged-groups', label: 'Groups on several nodes',
  hosts: { host: '#fleetview-fused-groups-root' },
  failureClass: 'fleet-error',
  load: async ({ hosts: { host } }) => {
    const islandModule = import('./fleet-merged-island.js');
    const stateModule = import('./fleet-state.js');
    const [{ mountMergedGroupsIsland }, { fleetState }] = await Promise.all([islandModule, stateModule]);
    return { state: fleetState, mount: (registerCleanup) => mountMergedGroupsIsland({ host, state: fleetState, registerCleanup }) };
  },
});

export function mountFleetMergedGroupsFeature(dependencies = {}) {
  return mountIslandDescriptor(fleetMergedGroupsDescriptor, dependencies);
}

// Fused Messages: the ticked nodes' mail in the Messages layout.
const fusedMessagesDescriptor = createIslandDescriptor({
  name: 'fused-messages', label: 'Messages on several nodes',
  hosts: { host: '#fleetview-fused-messages-root' },
  failureClass: 'fleet-error',
  load: async ({ hosts: { host } }) => {
    const islandModule = import('./fused-mail.js');
    const stateModule = import('./fleet-state.js');
    const [{ mountFusedMailIsland }, { fleetState }] = await Promise.all([islandModule, stateModule]);
    return { state: fleetState, mount: (registerCleanup) => mountFusedMailIsland({ host, state: fleetState, registerCleanup }) };
  },
});

export function mountFusedMessagesFeature(dependencies = {}) {
  return mountIslandDescriptor(fusedMessagesDescriptor, dependencies);
}

// Fleet administration (trust, hub connection) is its own island too.
const fleetAdminDescriptor = createIslandDescriptor({
  name: 'fleet-admin', label: 'Fleet administration',
  hosts: { host: '#fleet-admin-root' },
  failureClass: 'fleet-error',
  load: async ({ hosts: { host } }) => {
    const islandModule = import('./fleet-admin-island.js');
    const actionsModule = import('./fleet-admin-actions.js');
    const stateModule = import('./fleet-state.js');
    const [{ mountFleetAdminIsland }, { createFleetAdminActions }, { fleetState }] = await Promise.all([islandModule, actionsModule, stateModule]);
    const actions = createFleetAdminActions();
    return { state: fleetState, mount: (registerCleanup) => mountFleetAdminIsland({ host, state: fleetState, actions, registerCleanup }) };
  },
});

export function mountFleetAdminFeature(dependencies = {}) {
  return mountIslandDescriptor(fleetAdminDescriptor, dependencies);
}

// A phone shows Fleet read-only (phone-fleet.js) in the same host, from the
// fleet state the Fleet island's status poller keeps fresh.
const phoneFleetDescriptor = createIslandDescriptor({
  name: 'fleet-admin', label: 'Fleet',
  hosts: { host: '#fleet-admin-root' },
  failureClass: 'fleet-error',
  load: async ({ hosts: { host } }) => {
    const islandModule = import('./phone-fleet.js');
    const stateModule = import('./fleet-state.js');
    const [{ mountPhoneFleetIsland }, { fleetState }] = await Promise.all([islandModule, stateModule]);
    return { state: fleetState, mount: (registerCleanup) => mountPhoneFleetIsland({ host, state: fleetState, registerCleanup }) };
  },
});

export function mountPhoneFleetFeature(dependencies = {}) {
  return mountIslandDescriptor(phoneFleetDescriptor, dependencies);
}

export async function mountAuditFeature(actionDependencies = {}) {
  const host = document.querySelector('#audit-root');
  if (!host) return null;
  return mountFeatureIsland({
    name: 'audit', label: 'Audit', hosts: [host], failureClass: 'audit-error',
    load: async () => {
      const island = loadAuditIsland();
      const stateModule = import('./audit-state.js');
      const actionsModule = import('./audit-actions.js');
      const [{ auditState }, { createAuditActions }] = await Promise.all([stateModule, actionsModule]);
      const mountAuditIsland = await island;
      const auditActions = createAuditActions({ state: auditState, ...actionDependencies });
      return { state: auditState, mount: (registerCleanup) => mountAuditIsland({ host, state: auditState, actions: auditActions, registerCleanup }) };
    },
  });
}

const debugDescriptor = createIslandDescriptor({
  name: 'debug',
  label: 'Debug',
  hosts: { host: '#debug-root' },
  failureClass: 'debug-error',
  load: async ({ hosts: { host }, dependencies }) => {
    const islandModule = import('./debug-island.js');
    const stateModule = import('./debug-state.js');
    const actionsModule = import('./debug-actions.js');
    const [{ mountDebugIsland }, { debugState }, { createDebugActions }] =
      await Promise.all([islandModule, stateModule, actionsModule]);
    const actions = createDebugActions({ state: debugState, ...dependencies });
    return {
      state: debugState,
      mount: (registerCleanup) => mountDebugIsland({
        host,
        state: debugState,
        actions,
        registerCleanup,
        pollMs: dependencies.pollMs,
        setIntervalImpl: dependencies.setIntervalImpl,
        clearIntervalImpl: dependencies.clearIntervalImpl,
      }),
    };
  },
});

export function mountDebugFeature(dependencies = {}) {
  return mountIslandDescriptor(debugDescriptor, dependencies);
}

const profilesDescriptor = createIslandDescriptor({
  name: 'profiles',
  label: 'Profiling',
  hosts: { host: '#profiles-root' },
  failureClass: 'debug-error',
  load: async ({ hosts: { host }, dependencies }) => {
    const islandModule = import('./profiles-island.js');
    const stateModule = import('./profiles-state.js');
    const actionsModule = import('./profiles-actions.js');
    const [{ mountProfilesIsland }, { profilesState }, { createProfilesActions }] =
      await Promise.all([islandModule, stateModule, actionsModule]);
    const actions = createProfilesActions({ state: profilesState, ...dependencies });
    return {
      state: profilesState,
      mount: (registerCleanup) => mountProfilesIsland({
        host,
        state: profilesState,
        actions,
        registerCleanup,
        setTimeoutImpl: dependencies.setTimeoutImpl,
        clearTimeoutImpl: dependencies.clearTimeoutImpl,
      }),
    };
  },
});

export function mountProfilesFeature(dependencies = {}) {
  return mountIslandDescriptor(profilesDescriptor, dependencies);
}

export async function mountConfigFeature(dependencies = {}) {
  const host = document.querySelector('#config-root');
  if (!host) return null;
  return mountFeatureIsland({
    name: 'config', label: 'Config', hosts: [host], failureClass: 'config-error',
    load: async () => {
      const islandModule = import('./config-island.js');
      const stateModule = import('./config-state.js');
      const [{ mountConfigIsland }, { configState }] = await Promise.all([islandModule, stateModule]);
      return { state: configState, mount: (registerCleanup) => mountConfigIsland({ host, state: configState, dependencies, registerCleanup }) };
    },
  });
}

// The Diagnostics › Doctor view and its two badges (on the Diagnostics nav tab
// and on the Doctor subtab) form one ownership unit.
export async function mountDoctorFeature(dependencies = {}) {
  const host = document.querySelector('#doctor-root');
  if (!host) return null;
  const badgeHosts = [...document.querySelectorAll('#doctor-badge-root, #doctor-subtab-badge-root')];
  return mountFeatureIsland({
    name: 'doctor', label: 'Doctor', hosts: [host], failureClass: 'doctor-error ui-error-box',
    load: async () => {
      const islandModule = import('./doctor-island.js');
      const stateModule = import('./doctor-state.js');
      const [{ mountDoctorIsland }, { doctorState }] = await Promise.all([islandModule, stateModule]);
      // A phone shows its own Doctor (phone-doctor.js) over the same state.
      const phone = isPhone ? await import('./phone-doctor.js') : null;
      return {
        state: doctorState,
        mount: (registerCleanup) => mountDoctorIsland({
          host, badgeHosts, state: doctorState, notify: dependencies.notify, registerCleanup,
          ...(phone ? { App: phone.PhoneDoctor } : {}),
        }),
      };
    },
  });
}

const processesDescriptor = createIslandDescriptor({
  name: 'processes', label: 'Processes', hosts: { host: '#processes-root' }, failureClass: 'processes-error',
  load: async ({ hosts: { host }, dependencies }) => {
    const islandModule = import('./processes-island.js');
    const stateModule = import('./processes-state.js');
    const actionsModule = import('./processes-actions.js');
    const [{ mountProcessesIsland }, { processesState }, { createProcessesActions }] =
      await Promise.all([islandModule, stateModule, actionsModule]);
    const actions = createProcessesActions({ state: processesState, ...dependencies });
    return { state: processesState, mount: (registerCleanup) => mountProcessesIsland({
      host, state: processesState, actions, confirmDiscard: dependencies.confirmDiscard, registerCleanup,
    }) };
  },
});

// A phone gets the process runs to read and decide (Runs), not the
// templates and their editor.
const phoneProcessesDescriptor = createIslandDescriptor({
  name: 'processes', label: 'Processes', hosts: { host: '#processes-root' }, failureClass: 'processes-error',
  load: async ({ hosts: { host } }) => {
    const islandModule = import('./phone-automations-island.js');
    const stateModule = import('./processes-state.js');
    const [{ mountPhoneProcessesIsland }, { processesState }] = await Promise.all([islandModule, stateModule]);
    return { state: processesState, mount: (registerCleanup) => mountPhoneProcessesIsland({ host, registerCleanup }) };
  },
});

export function mountProcessesFeature(dependencies = {}) {
  return mountIslandDescriptor(isPhone ? phoneProcessesDescriptor : processesDescriptor, dependencies);
}

const managementDescriptor = createIslandDescriptor({
  name: 'management', label: 'Management', hosts: { root: '#management-root' }, primaryHost: 'root', failureClass: 'management-error',
  load: async ({ hosts, dependencies }) => {
    const islandModule = import('./management-island.js');
    const stateModule = import('./management-state.js');
    const actionsModule = import('./management-actions.js');
    const [{ mountManagementIsland }, { createManagementState }, { createManagementActions }] = await Promise.all([islandModule, stateModule, actionsModule]);
    const state = createManagementState(); const actions = createManagementActions({ state, ...dependencies });
    return { state, mount: (registerCleanup) => {
      mountManagementIsland({ host: hosts.root, state, actions, registerCleanup, ...dependencies });
    } };
  },
});

export function mountManagementFeature(dependencies = {}) {
  return mountIslandDescriptor(managementDescriptor, dependencies);
}

const actionDialogsDescriptor = createIslandDescriptor({
  name: 'action-dialogs',
  label: 'Action dialogs',
  hosts: { root: '#action-dialog-root' },
  primaryHost: 'root',
  failureClass: 'action-dialog-error',
  load: async ({ hosts, dependencies }) => {
    const islandModule = import('./action-dialog-island.js');
    const stateModule = import('./action-dialog-state.js');
    const actionsModule = import('./action-dialog-actions.js');
    const dashboardStateModule = import('./snapshot-store.js');
    const [
      { mountActionDialogIsland }, { createActionDialogState }, { createActionDialogActions },
      { dashboardState },
    ] = await Promise.all([islandModule, stateModule, actionsModule, dashboardStateModule]);
    const state = createActionDialogState();
    const actions = createActionDialogActions({ state, ...dependencies });
    return {
      state,
      mount: (registerCleanup) => mountActionDialogIsland({
        host: hosts.root, state, actions, registerCleanup, ...dependencies,
        snapshot: dashboardState.snapshot,
      }),
    };
  },
});

export function mountActionDialogsFeature(dependencies = {}) {
  return mountIslandDescriptor(actionDialogsDescriptor, dependencies);
}

const transactionDialogsDescriptor = createIslandDescriptor({
  name: 'transaction-dialogs',
  label: 'Transaction dialogs',
  hosts: { root: '#transaction-dialog-root' },
  primaryHost: 'root',
  failureClass: 'transaction-dialog-error',
  load: async ({ hosts, dependencies }) => {
    const islandModule = import('./transaction-dialog-island.js');
    const stateModule = import('./transaction-dialog-state.js');
    const actionsModule = import('./transaction-dialog-actions.js');
    const [
      { mountTransactionDialogIsland },
      { createTransactionDialogState },
      { createTransactionDialogActions },
    ] = await Promise.all([islandModule, stateModule, actionsModule]);
    const state = createTransactionDialogState();
    const actions = createTransactionDialogActions({ state, ...dependencies });
    return {
      state,
      mount: (registerCleanup) => mountTransactionDialogIsland({
        host: hosts.root, state, actions,
        confirmDiscard: dependencies.confirmDiscard,
        registerCleanup,
      }),
    };
  },
});

export function mountTransactionDialogsFeature(dependencies = {}) {
  return mountIslandDescriptor(transactionDialogsDescriptor, dependencies);
}

const worktreeCleanupDescriptor = createIslandDescriptor({
  name: 'worktree-cleanup',
  label: 'Worktree cleanup',
  hosts: { root: '#worktree-cleanup-root' },
  primaryHost: 'root',
  failureClass: 'worktree-cleanup-error',
  load: async ({ hosts, dependencies }) => {
    const islandModule = import('./worktree-cleanup-island.js');
    const stateModule = import('./worktree-cleanup-state.js');
    const actionsModule = import('./worktree-cleanup-actions.js');
    const [
      { mountWorktreeCleanupIsland },
      { createWorktreeCleanupState },
      { createWorktreeCleanupActions },
    ] = await Promise.all([islandModule, stateModule, actionsModule]);
    const state = createWorktreeCleanupState();
    const actions = createWorktreeCleanupActions({ ...dependencies });
    return {
      state,
      mount: (registerCleanup) => mountWorktreeCleanupIsland({
        host: hosts.root, state, actions, registerCleanup,
      }),
    };
  },
});

export function mountWorktreeCleanupFeature(dependencies = {}) {
  return mountIslandDescriptor(worktreeCleanupDescriptor, dependencies);
}

const groupCreateDescriptor = createIslandDescriptor({
  name: 'group-create',
  label: 'Group creation',
  hosts: { root: '#group-create-root' },
  primaryHost: 'root',
  failureClass: 'group-create-error',
  load: async ({ hosts, dependencies }) => {
    const islandModule = import('./group-create-island.js');
    const stateModule = import('./group-create-state.js');
    const actionsModule = import('./group-create-actions.js');
    const [
      { mountGroupCreateIsland },
      { createGroupCreateState },
      { createGroupCreateActions },
    ] = await Promise.all([islandModule, stateModule, actionsModule]);
    const state = createGroupCreateState({ getSnapshot: dependencies.getSnapshot });
    const actions = createGroupCreateActions(dependencies);
    return {
      state,
      mount: (registerCleanup) => mountGroupCreateIsland({
        host: hosts.root, state, actions,
        confirmDiscard: dependencies.confirmDiscard,
        words: dependencies.words,
        registerCleanup,
      }),
    };
  },
});

export function mountGroupCreateFeature(dependencies = {}) {
  return mountIslandDescriptor(groupCreateDescriptor, dependencies);
}

const agentSpawnDescriptor = createIslandDescriptor({
  name: 'agent-spawn',
  label: 'Agent spawn',
  hosts: { root: '#agent-spawn-root' },
  primaryHost: 'root',
  failureClass: 'agent-spawn-error',
  load: async ({ hosts, dependencies }) => {
    const islandModule = import('./agent-spawn-island.js');
    const stateModule = import('./agent-spawn-state.js');
    const actionsModule = import('./agent-spawn-actions.js');
    const [
      { mountAgentSpawnIsland },
      { createAgentSpawnState },
      { createAgentSpawnActions },
    ] = await Promise.all([islandModule, stateModule, actionsModule]);
    const state = createAgentSpawnState({ getSnapshot: dependencies.getSnapshot });
    const actions = createAgentSpawnActions(dependencies);
    return {
      state,
      mount: (registerCleanup) => mountAgentSpawnIsland({
        host: hosts.root, state, actions,
        confirmDiscard: dependencies.confirmDiscard,
        registerCleanup,
      }),
    };
  },
});

export function mountAgentSpawnFeature(dependencies = {}) {
  return mountIslandDescriptor(agentSpawnDescriptor, dependencies);
}

const directoryPickerDescriptor = createIslandDescriptor({
  name: 'directory-picker',
  label: 'Directory picker',
  hosts: { root: '#directory-picker-root' },
  primaryHost: 'root',
  failureClass: 'directory-picker-error ui-error',
  load: async ({ hosts, dependencies }) => {
    const islandModule = import('./directory-picker-island.js');
    const stateModule = import('./directory-picker-state.js');
    const actionsModule = import('./directory-picker-actions.js');
    const [
      { mountDirectoryPickerIsland }, { createDirectoryPickerState },
      { createDirectoryPickerActions },
    ] = await Promise.all([islandModule, stateModule, actionsModule]);
    const state = createDirectoryPickerState();
    const actions = createDirectoryPickerActions(dependencies);
    return {
      state,
      mount: (registerCleanup) => mountDirectoryPickerIsland({
        host: hosts.root, state, actions, registerCleanup, ...dependencies,
      }),
    };
  },
});

export function mountDirectoryPickerFeature(dependencies = {}) {
  return mountIslandDescriptor(directoryPickerDescriptor, dependencies);
}

const gitRepositoriesDescriptor = createIslandDescriptor({
  name: 'git-repositories', label: 'Git repositories',
  hosts: { root: '#git-repositories-root' }, primaryHost: 'root',
  failureClass: 'git-repos-error ui-error',
  load: async ({ hosts, dependencies }) => {
    const islandModule = import('./git-repositories-island.js');
    const stateModule = import('./git-repositories-state.js');
    const actionsModule = import('./git-repositories-actions.js');
    const [{ mountGitRepositoriesIsland }, { createGitRepositoriesState }, { createGitRepositoriesActions }] = await Promise.all([
      islandModule, stateModule, actionsModule,
    ]);
    const state = createGitRepositoriesState();
    const actions = createGitRepositoriesActions(dependencies);
    return { state, mount: (registerCleanup) => mountGitRepositoriesIsland({ host: hosts.root, state, actions, registerCleanup }) };
  },
});
export function mountGitRepositoriesFeature(dependencies = {}) {
  return mountIslandDescriptor(gitRepositoriesDescriptor, dependencies);
}
