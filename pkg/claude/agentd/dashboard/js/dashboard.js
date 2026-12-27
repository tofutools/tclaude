import { pickDirectory, shortId } from './helpers.js';
import { applySlopThemeIfRequested, bindSlopHotkey, bindWizardHotkey, wizWord } from './slop.js';
import { captureDecideLink } from './decide-link.js';
import { loadKeyboardLayout } from './keybindings.js';
import {
  bindWizardCursorTrail, bindWizardCastFx, bindWizardStatusWatch,
  bindWizardMarquee, bindWizardSpectacle, bindWizardEnterBanner, wizardSummon,
} from './wizard-fx.js';
import {
  bindSlopClickFx, bindSlopMachineClicks, bindSlopStatusWatch,
  bindSlopCursorTrail, bindSlopMarquee, slopJackpot,
} from './slop-fx.js';
import { bindSlopAudio } from './slop-audio.js';
import { bindSlopVolume } from './slop-volume.js';
import { bindSlopCredits } from './slop-credits.js';
import { bindSlopSpectacle } from './slop-spectacle.js';
import { bindVegasMusic } from './vegas.js';
import {
  bindTabs, bindTabHotkeys,
  confirmDiscard, confirmModal, isCyclingTabs, refresh, toast,
} from './refresh.js';
import { openWorktreeCleanup } from './dashboard-operations.js';
import { installPeerViewLimits } from './peer-view-limits.js';
import { installExternalLinks } from './standalone-app.js';
import { isPhone } from './layout.js';

// A peer's per-node view greys what the peer does not offer. Installed before
// any feature binds its listeners so its capture-phase click guard runs first.
installPeerViewLimits();
// Installed as an app, a link to another site opens in the browser.
installExternalLinks();

// Cosmetic re-skins — slop (?slop=1) and wizard (?wizard=1), mutually
// exclusive (see `tclaude agent dashboard --slop|--wizard`). Run before any
// binders so the body class is in place when CSS-dependent modules first
// measure the layout. applySlopThemeIfRequested applies whichever of the two
// the URL carries.
//
// KEEP THIS BEFORE THE BOOTSTRAP IIFE'S BINDERS. It dispatches tclaude:wizard
// synchronously here, so a ?wizard=1 load emits its initial active:true edge
// *before* bindWizardEnterBanner() installs its listener — which is exactly why
// a page that merely LOADS in wizard mode doesn't flash the "It's wizard time!"
// enter banner (see wizard-fx.js). Moving this call into/after the IIFE, or
// making the dispatch async, would silently start firing that banner on load.
applySlopThemeIfRequested();
import { bindRowActions } from './row-actions.js';
import { bindToolbarActionsMenu } from './toolbar-actions-menu.js';
import { bindDnd } from './dnd.js';
import { bindResourceDnd } from './resource-dnd.js';
import { bindTaskRowDrag } from './row-drag.js';
import { startPeerDrawingBoards } from './peer-drawing-boards.js';
import { bindGroupReorder } from './group-reorder.js';
import { bindGroupsDragAutoScroll } from './groups-drag-autoscroll.js';
import { bindDockDnd } from './dock-dnd.js';
import { bindDockSaveDnd } from './dock-save-dnd.js';
import { bindGroupsCleanupButtons } from './modal-message.js';
import {
  activeMessageAccessDialogKind, openOperatorMessageDialog,
  openPermEditModal, openSudoEditModal, openGroupPermEditor, openSpawnPermEditor, openContextFeaturesEditor, openRelaunchPolicyEditor, pickAgent,
} from './message-access-dialog-controller.js';
import {
  bindTemplatesUI, bindGroupImportModal, openTemplatesManageModal,
} from './modal-templates.js';
import { summonTemplateScribe } from './template-scribe.js';
import { bindProfilesUI, openProfileEditor } from './modal-profiles.js';
import { getDashDefaultProfile, loadProfiles } from './profiles.js';
import { bindSandboxProfilesUI, loadSandboxProfiles, summonSandboxScribe } from './sandbox-profiles.js';
import { bindRolesUI } from './modal-roles.js';
import { refreshAgentSpawnSandboxPolicy } from './agent-spawn-controller.js';
import { configureQueuedSpawns } from './queued-spawns.js';
import { configureSpawnQueue } from './spawn-queue-block.js';
import { bindCostDisplayToggle } from './cost-display-toggle.js';
import { focusAccessRequest } from './mail-bridge.js';
import { dashPrefs, initDashPrefs } from './prefs.js';
import { initTerminalThemeSync } from './terminal-theme.js';
import { startAnimationClock } from './animation-clock.js';
import { closeTerminalsForWindowOp, openTerminalPane, openWebWindowPane, registerDesktopTerminalRoute } from './terminals-tab.js';
import { recordGroupInteraction } from './last-group.js';
import { loadSortState } from './sort.js';
import { bindDock } from './dock.js';
import { bindHScroll } from './hscroll.js';
import { initNavHistory } from './nav-history.js';
import { bindActivityTab } from './activity-tab.js';
import {
  mountAccessFeature, mountActionDialogsFeature, mountVoiceWakeFeature, mountAgentSpawnFeature, mountAuditFeature, mountConfigFeature, mountFleetFeature, mountFleetMergedGroupsFeature, mountFusedMessagesFeature, mountFleetAdminFeature, mountPhoneFleetFeature, mountChatFeature, mountCostsFeature, mountDebugFeature, mountDoctorFeature, mountProfilesFeature, mountDirectoryPickerFeature, mountDockFeature, mountAccessPanelFeature, mountCompanionFeature, mountDrawingBoardOverlayFeature, mountGroupCreateFeature, mountGroupsFeature, mountHumanNotificationsFeature, mountJobsFeature, mountKnowledgeSourceFeature, mountLinksFeature, mountLogsFeature, mountManagementFeature, mountMessageAccessDialogsFeature, mountMessagesFeature, mountPluginsFeature, mountProcessesFeature, mountShellFeature, mountSpawnHarnessPolicyFeature, mountTerminalsFeature, mountQueuedSpawnsFeature, mountToolbarProfilePickerFeature, mountTransactionDialogsFeature, mountUsageHistoryFeature, mountUsageHubFeature, mountWorktreeCleanupFeature, mountGitRepositoriesFeature, mountPhoneShellFeature, mountPhoneAgentsFeature, mountPhoneTerminalFeature, mountPhoneConfigFeature,
} from './preact-loader.js';
import { configureDashboardActions, dashboardActions } from './dashboard-actions.js';
import { triggerExportDownload } from './export-progress.js';
import { startSnapshotPoll, waitForInitialSnapshot } from './snapshot-poll.js';
import { bindShortcutOverrides, bindTerminalImages, dashboardState, onFleetOverviewChange, fleetOverviewShown } from './snapshot-store.js';
import { agentLabel } from './terminal-nav-route.js';
import { startBrowserNotifyPoll } from './browser-notify.js';
import { pushToastText, startPushClient } from './push-client.js';
import { remoteNodeID } from './fleet-model.js';
import { shellToast } from './shell-state.js';

// Last successful snapshot, kept so the filter inputs can re-render
// without a server roundtrip when the user types.
export let lastSnapshot = null;
// refresh.js is the sole writer; this setter is required because imported ES
// module bindings are read-only in the poll/reconciliation module.
export function setLastSnapshot(v) { lastSnapshot = v; }

// webTerminalDefault reports whether the operator uses in-browser web
// terminals for the dashboard's per-agent focus /
// open-window / open-terminal actions and bulk windows-modal focus (config
// dashboard.default_terminal="web").
// Read off the latest snapshot so it tracks a live config change on the next
// 2s poll. row-actions.js, palette.js and refresh.js gate their native-vs-web
// routing on this; the terminal chooser's browser options (web-term /
// web-open-window) ignore it (always web).
export function webTerminalDefault() {
  return !!(lastSnapshot && lastSnapshot.default_terminal === 'web');
}

// Let rAF/ResizeObserver-driven geometry (full-bleed bars and the dock's nav
// inset) converge before the boot curtain lifts. Background tabs may throttle
// rAF indefinitely, so each turn has a short timer fallback; a hidden document
// is not painting layout shifts, and it will have settled by the time it becomes
// visible.
async function settleInitialLayout() {
  for (let i = 0; i < 2; i++) {
    await new Promise((resolve) => {
      const timer = setTimeout(resolve, 100);
      requestAnimationFrame(() => {
        clearTimeout(timer);
        resolve();
      });
    });
  }
}

// Boot. The dashboard's sticky view/config prefs now live server-side
// (prefs.js → /api/dashboard/prefs) because the random per-start port
// makes localStorage origin-scoped and thus reset-on-restart. We must
// load that cache BEFORE any bind or render reads a pref, so the whole
// boot runs inside an async IIFE that awaits it first. (An IIFE rather
// than top-level await, to keep this entry module's evaluation
// synchronous for the benign import cycles documented above.)
(async () => {
  // Boot-bar instrumentation. The inline counter in dashboard.html fills its
  // first band from modulepreload timings, but everything that runs AFTER the
  // static graph lands — prefs, the island mounts below (each a burst of
  // no-store dynamic imports), the first snapshot — used to be invisible to
  // it, parking the bar near-full while most of the boot wall-time was still
  // ahead. Announce the milestone total before the first await and report each
  // completed milestone so the bar keeps moving through the whole boot. The
  // total derives from featureMounts.length, so adding a mount can't drift the
  // denominator.
  // A step marks the milestone just completed; the label (optional) names the
  // phase now in flight, so the counter text stays truthful during the await
  // that follows.
  const bootApp = (detail) => document.dispatchEvent(new CustomEvent('tclaude:boot-app', { detail }));
  const bootStep = (label) => bootApp(label ? { step: 1, label } : { step: 1 });

  // The bounded feature islands, as lazily-invoked mount thunks. Shell and
  // Jobs are NOT here: they must mount first / before the legacy modal
  // binders, so they stay as the two sequential awaits below. The rest are
  // independent and are started concurrently at the Promise.all.
  // A phone's ✉ Message opens the phone's message sheet, not the desktop
  // dialog; the module loads on first use.
  const phoneCompose = (seed) => import('./phone-compose-sheet.js')
    .then(({ openPhoneCompose }) => openPhoneCompose(seed, { notify: toast }))
    .catch((error) => toast(`The message sheet could not open: ${error?.message || error}`, true));
  const featureMounts = [
    () => mountTerminalsFeature({
      onComposeMessage: (seed) => openOperatorMessageDialog(seed),
      composeMessageDialogKind: activeMessageAccessDialogKind,
    }),
    () => mountMessageAccessDialogsFeature({
      refresh: dashboardActions.refresh,
      notify: toast,
      confirmDiscard,
      words: wizWord,
    }),
    () => mountGroupsFeature({
      refresh: dashboardActions.refresh,
      notify: toast,
      confirmDiscard,
      openMemberPermissions: openPermEditModal,
    }),
    () => mountHumanNotificationsFeature({ notify: toast }),
    () => mountLinksFeature({
      refresh: dashboardActions.refresh,
      confirm: confirmModal,
      confirmDiscard,
      notify: toast,
      words: wizWord,
    }),
    () => mountSpawnHarnessPolicyFeature({ confirmDiscard, notify: toast }),
    () => mountDockFeature(),
    // The phone shell (data-layout="phone", layout.js) has no overlay windows:
    // a phone gets the shell instead of the floating companion, its drawing
    // board windows and the voice wake word. Approvals and decisions are on
    // the shell's Now view.
    () => (isPhone
      ? mountPhoneShellFeature({ notify: toast, onComposeMessage: phoneCompose })
      : mountCompanionFeature({
        notify: toast,
        onComposeMessage: (seed) => openOperatorMessageDialog(seed),
        openPermissions: (conv, label) => openPermEditModal(conv, label),
        openSudo: (agentID, label) => openSudoEditModal(agentID, label),
        openGroupPermissions: (group) => {
          const found = (lastSnapshot?.groups || []).find((candidate) => candidate.name === group);
          // Opening with no grants would let a save wipe the group's list.
          if (!found) { toast(`Group ${group} is not in the dashboard yet. Open it from Groups.`, true); return; }
          openGroupPermEditor(group, found?.permissions || [], found?.permission_scopes || {},
            found?.unreadable_permission_scopes || [], found?.owner_scopes || {});
        },
      })),
    async () => (isPhone ? null : mountVoiceWakeFeature()),
    async () => (isPhone ? mountPhoneAgentsFeature({ onComposeMessage: phoneCompose }) : null),
    async () => (isPhone ? mountPhoneTerminalFeature({ onComposeMessage: phoneCompose }) : null),
    async () => (isPhone ? mountPhoneConfigFeature() : null),
    () => mountAccessPanelFeature({ notify: toast }),
    () => mountKnowledgeSourceFeature({ notify: toast }),
    async () => (isPhone ? null : mountDrawingBoardOverlayFeature()),
    () => mountPluginsFeature({
      requestMutation: dashboardActions.requestMutation,
      refresh: dashboardActions.refresh,
      confirm: confirmModal,
      notify: toast,
    }),
    () => mountCostsFeature(),
    () => mountDoctorFeature({ notify: toast }),
    () => mountUsageHistoryFeature(),
    () => mountUsageHubFeature(),
    () => mountAccessFeature({
      requestMutation: dashboardActions.requestMutation,
      // The phone's grant page re-reads the snapshot after a grant.
      refresh: dashboardActions.refresh,
      confirm: confirmModal,
      notify: toast,
      openGrant: async () => {
        const agentID = await pickAgent({
          title: 'Grant sudo to', identity: 'agent', showSudo: true,
          includeOfflineHint: 'Include offline / archived agents (the daemon will still grant; the agent sees the slug on next wake)',
        });
        if (agentID) openSudoEditModal(agentID);
      },
    }),
    () => mountLogsFeature(),
    () => mountMessagesFeature(),
    () => mountChatFeature(),
    () => mountAuditFeature(),
    () => mountFleetFeature(),
    () => mountFleetMergedGroupsFeature(),
    () => mountFusedMessagesFeature(),
    // A phone shows Fleet read-only (js/phone-fleet.js) instead of Fleet
    // admin, whose island would poll the federation API for views it lacks.
    () => (isPhone ? mountPhoneFleetFeature() : mountFleetAdminFeature()),
    () => mountDebugFeature(),
    () => mountProfilesFeature({ confirm: confirmModal, pickAgent }),
    () => mountConfigFeature({ toast, isCyclingTabs }),
    () => mountProcessesFeature({ confirm: confirmModal, confirmDiscard, notify: toast }),
    () => mountDirectoryPickerFeature({
      prefersWeb: () => lastSnapshot?.default_directory_picker === 'web',
    }),
    () => mountGroupCreateFeature({
      getSnapshot: () => lastSnapshot,
      prefs: dashPrefs,
      pickDirectory,
      openTemplateManager: openTemplatesManageModal,
      confirmDiscard,
      words: wizWord,
      notify: toast,
      refresh: dashboardActions.refresh,
      setExpanded: (name) => dashPrefs.setItem(`tclaude.dash.group.${name}`, '1'),
      recordInteraction: recordGroupInteraction,
    }),
    () => mountAgentSpawnFeature({
      getSnapshot: () => lastSnapshot,
      prefs: dashPrefs,
      loadProfiles,
      loadSandboxProfiles,
      getDashboardDefaultProfile: getDashDefaultProfile,
      pickDirectory,
      openProfileEditor,
      openPermissions: (options) => openSpawnPermEditor({ ...options, group: options.group || 'the spawn group' }),
      openContextFeatures: (options) => openContextFeaturesEditor(options),
      openRelaunchPolicy: (options) => openRelaunchPolicyEditor(options),
      confirm: confirmModal,
      confirmDiscard,
      notify: toast,
      refresh: dashboardActions.refresh,
      openTerminalPane,
      celebrateSlop: slopJackpot,
      celebrateWizard: wizardSummon,
      recordInteraction: recordGroupInteraction,
      shortID: shortId,
    }),
    () => mountManagementFeature({
      confirm: confirmModal, confirmDiscard, notify: toast,
      getSnapshot: () => lastSnapshot,
      openProfilePermissions: (options) => openSpawnPermEditor({ ...options, group: 'the spawn group' }),
      openProfileContextFeatures: (options) => openContextFeaturesEditor(options),
      openProfileRelaunchPolicy: (options) => openRelaunchPolicyEditor(options),
      refreshSandboxSpawn: refreshAgentSpawnSandboxPolicy,
      summonSandboxScribe,
      summonTemplateScribe,
      refresh,
      onGroupImported: (name) => { dashPrefs.setItem(`tclaude.dash.group.${name}`, '1'); recordGroupInteraction(name); },
      onGroupDeployed: (name) => {
        dashPrefs.setItem(`tclaude.dash.group.${name}`, '1'); recordGroupInteraction(name);
        document.querySelector('nav [data-tab="groups"]')?.click();
      },
    }),
    () => mountActionDialogsFeature({
      confirmDiscard,
      refresh: dashboardActions.refresh,
      notify: toast,
      downloadExport: triggerExportDownload,
      getSnapshot: () => lastSnapshot,
    }),
    () => mountToolbarProfilePickerFeature({
      refresh: dashboardActions.refresh,
      notify: toast,
    }),
    () => {
      configureQueuedSpawns({ confirm: confirmModal, notify: toast, refresh: dashboardActions.refresh });
      configureSpawnQueue({ confirm: confirmModal, notify: toast, refresh: dashboardActions.refresh });
      return mountQueuedSpawnsFeature();
    },
    () => mountGitRepositoriesFeature(),
    () => mountWorktreeCleanupFeature({
      refresh: dashboardActions.refresh,
      notify: toast,
    }),
    () => mountTransactionDialogsFeature({
      confirm: confirmModal,
      confirmDiscard,
      refresh: dashboardActions.refresh,
      notify: toast,
      words: wizWord,
      openWebWindowPane,
      closeTerminalsForWindowOp,
      openWorktreeCleanup,
    }),
  ];
  // +3: prefs, shell, jobs — the sequential milestones below.
  bootApp({ total: featureMounts.length + 3, label: 'Loading preferences…' });

  await initDashPrefs();
  bootStep('Starting shell…');
  // Start cross-window terminal-palette synchronization only after the local
  // preference cache is authoritative. Popped-out terminals do the same in
  // terminals.js, so toggling either surface repaints the other immediately.
  initTerminalThemeSync();
  startAnimationClock();
  // Preact islands call this stable action boundary rather than
  // importing refresh.js. The interval below remains the sole poll owner.
  configureDashboardActions({ refresh });
  // sort.js seeds its in-memory sortState from a pref; re-seed it now
  // that the cache is populated (its import-time read saw an empty one).
  loadSortState();
  const pageCleanups = [];

  // Mount the cross-tab shell before feature islands and legacy binders. Its
  // feedback services retain the existing function APIs, while Preact owns
  // their stable DOM hosts and document-level lifecycle.
  pageCleanups.push(await mountShellFeature({ notify: toast }));
  bootStep('Loading features…');

  // The Jobs pilot owns its filter, table, sort, paging, and badge subtrees.
  // Await the mount before legacy modal binders look up the create button.
  pageCleanups.push(await mountJobsFeature({
    requestMutation: dashboardActions.requestMutation,
    refresh: dashboardActions.refresh,
    confirm: confirmModal,
    notify: toast,
    download: triggerExportDownload,
    confirmDiscard,
  }));
  bootStep();
  // The remaining bounded islands are independent. Start them concurrently so
  // navigation setup is delayed by only the slowest optional feature import,
  // not by the sum of the dynamic-import chains. Await the whole group before
  // initNavHistory below so initial deep links still find every lazy loader.
  // Each completed mount advances the boot bar's app band.
  const featureCleanups = await Promise.all(featureMounts.map((mount) =>
    mount().then((cleanup) => { bootStep(); return cleanup; })));
  pageCleanups.push(...featureCleanups);

  pageCleanups.push(bindTabs(), bindTabHotkeys(), bindActivityTab());
  // The desktop chrome's binders below (the full-bleed bars, the dock, and
  // every drag and drop) are skipped on a phone: the phone shell hides that
  // chrome, and a touch screen has no native drag and drop. Their order on
  // the desktop is unchanged.
  //
  // Keep the full-bleed chrome bars sized to the scrollable content so a
  // horizontal page scrollbar doesn't leave them ragged (JOH-313).
  if (!isPhone) bindHScroll();
  // The retractable right-side palette dock (JOH-374). After initDashPrefs
  // (awaited above) so its open/collapsed state seeds from the persisted
  // pref; the shell + edge toggle are static so this binds once and survives
  // the poll (renderDock only reconciles #dock-body).
  if (!isPhone) bindDock();
  pageCleanups.push(
    bindToolbarActionsMenu(), bindRowActions(),
  );
  if (!isPhone) pageCleanups.push(bindDnd(), bindGroupReorder(), bindGroupsDragAutoScroll());
  // A drawing board or page row dragged onto another group's box moves it there
  // (resource-dnd.js, its own MIME type).
  if (!isPhone) pageCleanups.push(bindResourceDnd());
  // A phone's terminal link opens the agent's pane in Collab.
  if (!isPhone) pageCleanups.push(registerDesktopTerminalRoute((agent) => agentLabel(dashboardState.snapshot.value, agent)));
  // A task row in a task board's List drags as a whole, as agent and
  // resource rows do (row-drag.js); groups-taskboard.js owns the drag itself.
  if (!isPhone) pageCleanups.push(bindTaskRowDrag());
  // A peer's page reads the drawing boards it shares (peer-drawing-boards.js, tcl-ug8bb8).
  if (globalThis.__tclaudeRemoteNode?.id) pageCleanups.push(startPeerDrawingBoards());
  // Drag a palette dock profile/role card onto a group → spawn dialog prefilled
  // (JOH-375). Its document-level listeners coexist with dnd.js /
  // group-reorder.js via a distinct custom MIME + self-gating state.
  //
  // Keep registration order stable so shared pill/highlight integrations see
  // events in the same sequence as before the ownership migration.
  if (!isPhone) pageCleanups.push(bindDockDnd());
  // The REVERSE palette drag (JOH-393): drag a live agent row / group header
  // ONTO the dock to capture it as a spawn profile / group template. Must be
  // registered AFTER bindDnd() + bindGroupReorder() so its dragover runs LAST
  // and wins the shared #dnd-pill over the dock — those two hide the pill when
  // the cursor is off THEIR targets (the dock is off their targets). Self-gates
  // on their active flags + a distinct .dock-save-over highlight (see
  // dock-save-dnd.js), so it coexists with all three other DnD modules.
  if (!isPhone) pageCleanups.push(bindDockSaveDnd());
  window.addEventListener('pagehide', (event) => {
    // A persisted pagehide enters the back-forward cache; bootstrap does not
    // rerun on pageshow, so retain listeners for that suspended document.
    if (event.persisted) return;
    for (const cleanup of pageCleanups.reverse()) cleanup?.();
  });
  bindGroupsCleanupButtons();
  bindTemplatesUI();
  bindProfilesUI();
  bindSandboxProfilesUI();
  bindRolesUI();
  bindGroupImportModal();
  bindCostDisplayToggle();
  // Slop-mode flair — each binder installs a delegated listener (or
  // starts an interval) once. They no-op while slop is off and the
  // body-class check inside each handler is what actually gates the
  // effect, so toggling slop mid-session needs no re-binding.
  // Shortcut labels show what each key position types on this layout.
  void loadKeyboardLayout();
  bindShortcutOverrides();
  bindTerminalImages();
  bindSlopHotkey();
  bindSlopClickFx();
  bindSlopMachineClicks();
  bindSlopStatusWatch();
  bindSlopCursorTrail();
  bindSlopMarquee();
  // Wizard-mode flair — the 🧙 twin of the slop binders. Each installs a
  // delegated listener (or an interval) once and no-ops while wizard mode is
  // off (the body.wizard check inside each handler gates the effect), so a
  // mid-session toggle needs no re-binding.
  bindWizardHotkey();
  bindWizardCursorTrail();
  bindWizardCastFx();
  bindWizardStatusWatch();
  bindWizardMarquee();
  bindWizardSpectacle();
  // Flash "It's wizard time!" when the operator flips INTO wizard mode from
  // another theme. Bound here (after the top-level applySlopThemeIfRequested)
  // so a ?wizard=1 page load — which isn't "entering from another mode" —
  // fires its initial event before this listener exists and stays silent.
  bindWizardEnterBanner();
  // Slop-mode extras, all hung off the tclaude:slopfx bus slop-fx emits:
  // synthesized casino sound (default-muted, header toggle), a credits
  // counter + high-rollers leaderboard, and the Konami mega-jackpot / side
  // pull-lever / confetti spectacle. Each no-ops while slop is off.
  bindSlopAudio();
  pageCleanups.push(bindSlopCredits());
  bindSlopSpectacle();
  // The volume mixer (header 🎚️ popover) — persistent music/FX sliders
  // backed by /api/slop/volumes (the "slop" block of config.json). Must
  // bind after applySlopThemeIfRequested() so an already-slop page load
  // is caught by its initial-state check.
  bindSlopVolume();
  // Vegas-mode soundtrack — the "Vegas" tab + lounge-radio player, started
  // and stopped with slop mode (listens for the tclaude:slop event slop.js
  // dispatches). Must bind after applySlopThemeIfRequested() above so an
  // already-slop page is handled by its initial-state check.
  bindVegasMusic();

  // Capture the legacy deep-link params (?tab=…&access_request=…) BEFORE
  // initNavHistory rewrites the address bar to the canonical path — the rewrite
  // drops these query params, so the Messages block below must read them first.
  const dlParams = new URLSearchParams(window.location.search);
  // A decision's push link (/?decide=ID) too, for the companion or Now.
  captureDecideLink(window);

  // The static shell deliberately starts paint-curtained: URL theme classes,
  // server-backed dock preferences, and snapshot-owned feature islands all
  // change geometry during bootstrap. Complete one authoritative refresh before
  // restoring the URL so snapshot-gated tab visibility is known. Restoring a
  // route any earlier would mistake a provisional hidden state for a stale
  // link and rewrite it to the home screen. Two animation-frame turns
  // then let Preact/Signals and the
  // ResizeObserver-driven dock/nav geometry settle before visibility changes.
  // dashboard.css carries an eight-second CSS-only failsafe in case the module
  // graph faults before reaching this point.
  let resolveFirstSnapshot;
  const firstSnapshot = new Promise((resolve) => { resolveFirstSnapshot = resolve; });
  const onFirstSnapshot = () => resolveFirstSnapshot();
  document.addEventListener('tclaude:snapshot', onFirstSnapshot, { once: true });
  let bootTimeout;
  const bootTimedOut = new Promise((resolve) => {
    // Beat the CSS-only eight-second failsafe slightly. If a snapshot request
    // remains pending forever, the already-installed poll keeps retrying while
    // this bound guarantees the usable/error shell is eventually revealed.
    bootTimeout = setTimeout(resolve, 7500);
  });

  // Label-only (no step): the snapshot's arrival itself is what spends the boot
  // bar's reserved top band, via the tclaude:snapshot listener in the inline
  // counter. Set before the cadence starts so the bar names the phase for the
  // whole of it.
  bootApp({ label: 'Fetching data…' });
  // The bound the paint curtain waits on. Started before the cadence so the poll
  // can share it: every attempt taken while the curtain is still up is a boot
  // attempt and skips the Groups tab's heavy paginated lists, not just the first
  // one — a first attempt that fails (agentd restarting) must not put the lists
  // back in front of the curtain for the retries behind it.
  const bootFinished = waitForInitialSnapshot(firstSnapshot, bootTimedOut);
  // Install the recurring cadence BEFORE awaiting, and let it OWN the bootstrap
  // attempt (`immediate`). A fetch can remain pending at the network layer, and
  // later generations must still get their retry opportunities instead of
  // bootstrap wedging — but those retries may not cancel an attempt that is
  // still making progress, which is what a bootstrap fetch issued outside the
  // poll's in-flight guard used to suffer at the very first tick.
  pageCleanups.push(startSnapshotPoll(refresh, {
    immediate: true,
    bootOptions: { includeLists: false },
    bootUntil: bootFinished,
    quiet: fleetOverviewShown,
    subscribeQuiet: onFleetOverviewChange,
  }));
  // Independent of the snapshot cadence on purpose — see browser-notify.js.
  // Self-gating: it costs one no-op function call per tick until the human
  // has granted the browser notification permission.
  pageCleanups.push(startBrowserNotifyPoll());
  // Web Push: keep a subscribed device's subscription current, and show a
  // push the service worker hands this focused window as a toast. This
  // node's own page only: a peer's pushes come from the peer.
  if (!remoteNodeID()) {
    pageCleanups.push(startPushClient({ onPush: (payload) => shellToast(pushToastText(payload)) }));
  }
  await bootFinished;
  clearTimeout(bootTimeout);
  document.removeEventListener('tclaude:snapshot', onFirstSnapshot);

  // Back/forward navigation (TCL-317). Initialised after every tab binder above
  // is installed AND after the bounded first snapshot attempt. Restoring a deep
  // link activates the tab by clicking it, so its lazy-loader must be wired and
  // conditional visibility must have reached an authoritative state. If the
  // snapshot attempt failed or timed out, the existing stale-target fallback
  // still chooses a visible tab instead of revealing a blank section.
  initNavHistory();

  // Deep link: ?tab=messages&access_request=<id> — the target the approval
  // auto-raise / tray "review" builds. Bring the Messages tab forward on the
  // access-requests folder; the card highlight applies once the first snapshot
  // paints the pending request in.
  if (dlParams.get('tab') === 'messages') {
    const reqId = dlParams.get('access_request');
    if (reqId !== null) void focusAccessRequest(reqId || undefined);
    else document.querySelector('nav [data-tab="messages"]')?.click();
  }

  await settleInitialLayout();
  document.body.classList.remove('dashboard-booting');
})();
