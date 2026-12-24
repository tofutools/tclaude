// Lifecycle controller for the standalone /terminals?solo=1 pop-out. Preact
// owns the page's single stable root; xterm remains behind the same opaque
// adapter as the dashboard shell.

import { signal } from '@preact/signals';
import { createTerminalShellActions } from './terminal-shell-actions.js';
import { mountStandaloneTerminalShell } from './terminal-shell-island.js';
import { createTerminalShellState } from './terminal-shell-state.js';
import {
  activeMessageAccessDialogKind, openOperatorMessageDialog,
} from './message-access-dialog-controller.js';
import { mountMessageAccessDialogsFeature, mountVoiceWakeFeature } from './preact-loader.js';
import {
  decodeTerminalOpenHash, requestTerminalReattach, terminalDashboardURL,
} from './terminal-handoff.js';
import { normalizeSeed } from './terminals-core.js';
import { settleDrawingBoardEdits } from './drawing-board-island.js';
import { SNAPSHOT_HIDDEN_POLL_MS, SNAPSHOT_POLL_MS } from './snapshot-poll.js';
import { bindShortcutOverrides, bindTerminalImages } from './snapshot-store.js';

export { decodeTerminalOpenHash };

export const STANDALONE_STATUS_TIMEOUT_MS = 20000;
// A drawing board pop-out has no agent to watch, but names agents: it reads the full
// roster, a far heavier read, this often.
export const STANDALONE_ROSTER_POLL_MS = 30000;

// The solo page is not the dashboard SPA, so it cannot subscribe to the
// dashboard snapshot signal. Keep its one-agent title current through the
// compact per-agent status endpoint, using the same 2s/10s visible/hidden
// cadence but keeping the lifecycle local and bounded:
// there is never more than one request or timer in flight, and stop() aborts
// both beforeunload-sensitive work and its next scheduled tick.
export function startStandaloneStatusPoll({
  selector,
  snapshot,
  path = `/api/agents/${encodeURIComponent(selector)}/status`,
  adopt = (value) => ({
    agents: [value], voice: value.voice, keybindings: value.keybindings,
    terminal_images_enabled: value.terminal_images_enabled,
  }),
  pollMs = null,
  fetchImpl = globalThis.fetch,
  documentRef = globalThis.document,
  setTimeoutImpl = globalThis.setTimeout,
  clearTimeoutImpl = globalThis.clearTimeout,
  abortControllerCtor = globalThis.AbortController,
} = {}) {
  if (!selector || !snapshot || typeof fetchImpl !== 'function') return () => {};
  if (typeof setTimeoutImpl !== 'function' || typeof clearTimeoutImpl !== 'function') return () => {};

  let stopped = false;
  let timer = null;
  let timeoutTimer = null;
  let inFlight = false;
  let controller = null;

  const clearTimer = () => {
    if (timer === null) return;
    clearTimeoutImpl(timer);
    timer = null;
  };
  const clearRequestTimeout = () => {
    if (timeoutTimer === null) return;
    clearTimeoutImpl(timeoutTimer);
    timeoutTimer = null;
  };
  const schedule = () => {
    if (stopped || timer !== null) return;
    timer = setTimeoutImpl(() => {
      timer = null;
      void run();
    }, pollMs || (documentRef?.hidden ? SNAPSHOT_HIDDEN_POLL_MS : SNAPSHOT_POLL_MS));
  };
  const run = async () => {
    if (stopped || inFlight) return;
    inFlight = true;
    const requestController = typeof abortControllerCtor === 'function'
      ? new abortControllerCtor() : null;
    controller = requestController;
    if (requestController) {
      timeoutTimer = setTimeoutImpl(() => requestController.abort(), STANDALONE_STATUS_TIMEOUT_MS);
    }
    try {
      const response = await fetchImpl(path, {
        credentials: 'same-origin', cache: 'no-store',
        ...(requestController ? { signal: requestController.signal } : {}),
      });
      if (stopped || !response?.ok) return;
      const value = await response.json();
      if (!stopped && value && typeof value === 'object') snapshot.value = adopt(value);
    } catch (_) {
      // Auth-session.js owns the visible redirect. A stopped/aborted request or
      // a transient network miss should leave the last title alone quietly.
    } finally {
      clearRequestTimeout();
      if (controller === requestController) controller = null;
      inFlight = false;
      schedule();
    }
  };
  const onVisibilityChange = () => {
    clearTimer();
    if (!documentRef?.hidden) void run();
    schedule();
  };
  documentRef?.addEventListener?.('visibilitychange', onVisibilityChange);
  void run();

  return () => {
    if (stopped) return;
    stopped = true;
    clearTimer();
    clearRequestTimeout();
    controller?.abort();
    controller = null;
    documentRef?.removeEventListener?.('visibilitychange', onVisibilityChange);
  };
}

export function createStandaloneTerminalsPage({
  host,
  initPrefs,
  initThemeSync,
  widgetFactory,
  fetchImpl = globalThis.fetch,
  windowRef = globalThis.window,
  documentRef = globalThis.document,
  locationRef = globalThis.location,
  historyRef = globalThis.history,
  navigatorRef = globalThis.navigator,
  mountShell = mountStandaloneTerminalShell,
  mountMessageDialogs = mountMessageAccessDialogsFeature,
  mountVoiceWake = mountVoiceWakeFeature,
  openComposeMessage = openOperatorMessageDialog,
  composeMessageDialogKind = activeMessageAccessDialogKind,
} = {}) {
  if (!host) throw new TypeError('standalone terminal page requires a host');
  if (typeof initPrefs !== 'function' || typeof initThemeSync !== 'function') {
    throw new TypeError('standalone terminal page requires preference initializers');
  }

  const state = createTerminalShellState();
  const composeMessageReady = signal(false);
  const detachConversations = new Set();
  let actions = null;
  let mountCleanup = null;
  let messageDialogsCleanup = null;
  let messageDialogsPromise = null;
  let prefsReady = false;
  let soloSeed = null;
  let startPromise = null;
  let disposed = false;
  let authExpired = false;
  const snapshot = signal(null);
  const stopShortcutOverrides = bindShortcutOverrides({ snapshot });
  const stopTerminalImages = bindTerminalImages({ snapshot });
  let stopStatusPoll = null;
  let statusPollSelector = null;

  function ensureStatusPoll() {
    const selector = soloSeed?.drawingBoard ? 'drawing_board' : soloSeed?.page ? 'page' : soloSeed?.agent || soloSeed?.hideConv;
    if (disposed || authExpired || !selector || statusPollSelector === selector) return;
    stopStatusPolling();
    statusPollSelector = selector;
    stopStatusPoll = startStandaloneStatusPoll({
      selector, snapshot, fetchImpl, documentRef,
      ...(soloSeed.drawingBoard || soloSeed.page ? { path: '/api/snapshot?standalone=1', adopt: (value) => value, pollMs: STANDALONE_ROSTER_POLL_MS } : {}),
    });
  }

  function stopStatusPolling() {
    stopStatusPoll?.();
    stopStatusPoll = null;
    statusPollSelector = null;
  }

  // overlay asks the dashboard to float it instead of giving it a tab.
  async function reattachPane(pane, { overlay = false } = {}) {
    if (disposed || !pane) return false;
    // This window is about to close, which would cut a save off. An edit that
    // could not be saved keeps the drawing board here, where it still exists.
    if (pane.seed.drawingBoard && !(await settleDrawingBoardEdits(pane.seed.drawingBoard))) return false;
    if (!state.panes.value.some((candidate) => candidate.key === pane.key)) return false;
    const seed = {
      ...pane.seed,
      label: pane.label,
      initialRetry: true,
      ...(overlay && { overlay: true }),
    };
    if (seed.hideConv) detachConversations.delete(seed.hideConv);
    await actions.closePane(pane.key, { moving: true });

    const opener = windowRef.opener;
    const accepted = await requestTerminalReattach({
      seed, targetWindow: opener, windowRef, locationRef,
    });
    if (accepted) {
      try { opener.focus(); } catch (_) { /* browser focus is best-effort */ }
      try { windowRef.close(); } catch (_) { /* fallback below is no longer needed */ }
      return true;
    }

    const target = terminalDashboardURL(seed);
    if (typeof locationRef.replace === 'function') locationRef.replace(target);
    else locationRef.href = target;
    return true;
  }

  actions = createTerminalShellActions({
    state, fetchImpl, windowRef, documentRef, onReattachPane: reattachPane,
    // A page that lost the terminal must not hide it from whoever took it.
    onPaneDisconnected: (pane) => detachConversations.delete(pane.seed.hideConv),
  });

  function consumeHash() {
    if (disposed) return null;
    const seed = normalizeSeed(decodeTerminalOpenHash(locationRef.hash));
    // Consuming the seed prevents an ordinary reload from racing the old
    // client's detach beacon against a fresh connection. Auth recovery below
    // reconstructs it deliberately when a sign-in redirect is required.
    if (locationRef.hash) {
      historyRef.replaceState(null, '', locationRef.pathname + locationRef.search);
    }
    if (!seed) return null;

    documentRef.body.classList.toggle('wizard', seed.wizard === true);
    documentRef.dispatchEvent(new windowRef.CustomEvent('tclaude:wizard', {
      detail: { active: seed.wizard === true },
    }));
    soloSeed = seed;
    actions.openPane(seed);
    if (seed.hideConv) detachConversations.add(seed.hideConv);
    ensureStatusPoll();
    return seed;
  }

  function onHashChange() {
    if (prefsReady) consumeHash();
  }

  function onAuthExpired(event) {
    authExpired = true;
    stopStatusPolling();
    if (!soloSeed || !event.detail) return;
    event.detail.returnTo = locationRef.pathname + locationRef.search
      + '#open=' + encodeURIComponent(JSON.stringify(soloSeed));
  }

  function onPageHide() {
    for (const conv of detachConversations) {
      try { navigatorRef.sendBeacon('/api/hide/' + encodeURIComponent(conv)); }
      catch (_) { /* best-effort detach while the document is leaving */ }
    }
  }

  function dispose() {
    if (disposed) return;
    disposed = true;
    windowRef.removeEventListener('hashchange', onHashChange);
    windowRef.removeEventListener('tclaude:auth-expired', onAuthExpired);
    windowRef.removeEventListener('pagehide', onPageHide);
    windowRef.removeEventListener('unload', dispose);
    stopStatusPolling();
    stopShortcutOverrides();
    stopTerminalImages();
    if (mountCleanup) mountCleanup();
    else actions.dispose();
    if (messageDialogsCleanup) messageDialogsCleanup();
    mountCleanup = null;
    messageDialogsCleanup = null;
  }

  windowRef.addEventListener('hashchange', onHashChange);
  windowRef.addEventListener('tclaude:auth-expired', onAuthExpired);
  windowRef.addEventListener('pagehide', onPageHide);
  windowRef.addEventListener('unload', dispose);

  function start() {
    if (startPromise) return startPromise;
    startPromise = Promise.resolve(initPrefs()).then(() => {
      if (disposed) return false;
      initThemeSync();
      if (disposed) return false;

      void Promise.resolve().then(() => mountVoiceWake({ snapshot })).catch((error) => {
        console.error('Detached terminal wake listener unavailable.', error);
      });
      // The terminal is the primary surface, so connect it without waiting for
      // the optional composer module graph. An early shortcut is queued against
      // this promise and opens as soon as the shared dialog island is ready.
      messageDialogsPromise = Promise.resolve().then(() => mountMessageDialogs({
        fetchImpl,
        refresh: async () => {},
        notify: () => {},
        confirmDiscard: () => windowRef.confirm('Discard this message draft?'),
      })).then((cleanup) => {
        if (disposed) {
          cleanup?.();
          return null;
        }
        messageDialogsCleanup = cleanup;
        composeMessageReady.value = Boolean(cleanup);
        return cleanup;
      }, (error) => {
        console.error('Detached terminal message composer unavailable.', error);
        return null;
      });
      const composeWhenReady = (seed) => {
        void messageDialogsPromise.then((cleanup) => {
          if (!disposed && cleanup) openComposeMessage(seed);
        });
      };
      mountCleanup = mountShell({
        host,
        state,
        actions,
        snapshot,
        widgetFactory,
        onComposeMessage: composeWhenReady,
        composeMessageReady,
        composeMessageDialogKind,
      });
      prefsReady = true;
      consumeHash();
      return true;
    });
    return startPromise;
  }

  return Object.freeze({ state, actions, start, consumeHash, dispose });
}
