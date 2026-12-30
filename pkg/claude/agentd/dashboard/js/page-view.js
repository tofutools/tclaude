// page-view.js -- a live page's view (tcl-r4sg0c): the header that says who
// showed it, from where and under which rules, and the sandboxed frame. The
// same view shows in a Collab strip tab (PagePane), an overlay tab
// (PageOverlayWindow) and a separate window, which is the dashboard's own
// /terminals?solo=1 page wrapping the same frame: the page's origin never loads
// top level.
//
// Nothing the agent or the page wrote is rendered as HTML: titles, targets and
// worktrees are text, and the page's URL, the only place its token appears in
// this dashboard, goes only to the frame's src.

import { h } from 'preact';
import { useEffect, useRef, useState } from 'preact/hooks';
import htm from 'htm';
import { Button } from './ui-components.js';
import { ResourceEditorHeader, editorMoveItems } from './resource-editor-header.js';
import { LockChip } from './resource-lock.js';
import {
  PAGE_FRAME_SANDBOX, PAGE_WINDOW_KIND, findLivePage, isPageId, pageFrameSrc, pageLabel, pagePaneSeed, pageSandboxRules, pageSender,
} from './page-pane-model.js';
import {
  closeLivePage, markPageSeen, notePageWindow, returnPageToTab, setPageOverlayLabel,
} from './page-place.js';
import { OverlayWindow } from './overlay-window.js';
import { OVERLAY_FOOTER_ROOM, clampPlacement } from './overlay-window-model.js';
import { windowControlsLook } from './overlay-window-controls.js';
import { closeOverlayTab, minimizeOverlayWindow } from './overlay-instances.js';
import { POPUP_BLOCKED, registerTabMoves } from './overlay-tab-moves.js';
import { detachSeedWindow, openWebWindowPane } from './terminals-tab.js';
import { elementScreenPoint } from './terminal-drag-out.js';
import { shellToast } from './shell-state.js';
import { dashboardState } from './snapshot-store.js';
import { PageDrawBar, PageDrawLayer, marksPayload, sendPageMarks, usePageMarks, usePageProbe } from './page-draw.js';
import { patchChip } from './page-probe-model.js';
import { WHOLE_RULE, refusedNote, usePageContent, wholePageNote } from './page-whole.js';

const html = htm.bind(h);

const LIVE_RETRY_MS = 2000;
const LIVE_RETRY_MAX_MS = 30000;

// usePageLive holds the page's live socket (GET /api/pages/{id}/live): whether
// its source answers, and a token that changes when the frame should reload.
// retry asks again and reloads.
//
// The same socket carries the daemon's DOM reads for `tclaude agent page dom`
// ({"type":"dom",req,selector,mode}, answered by onDom with
// {"type":"dom-result",req,...}) and this view's viewport and scroll
// ({"type":"view",...}, from report), which `page snapshot` renders at.
//
// It also carries the page's live patch journal (tcl-14z3fq):
// {"type":"patches",seq,patches,req?} on connect and on every change, which
// onPatches applies (answering {"type":"patch-result",req,...} for the newest
// patch when asked), and {"type":"eval",req,js}, answered by onEval with
// {"type":"eval-result",req,json|error}. The view relays only what this
// socket delivered; journal is the last one, for the header.
const VIEW_REPORT_MS = 500;
export function usePageLive(id, origin, {
  win = globalThis.window, WebSocketCtor = globalThis.WebSocket, onDom = null, onPatches = null, onEval = null,
} = {}) {
  const [reach, setReach] = useState('checking');
  const [reloads, setReloads] = useState(0);
  const [attempt, setAttempt] = useState(0);
  const [journal, setJournal] = useState(null);
  const socketRef = useRef(null);
  const onDomRef = useRef(onDom);
  onDomRef.current = onDom;
  const onPatchesRef = useRef(onPatches);
  onPatchesRef.current = onPatches;
  const onEvalRef = useRef(onEval);
  onEvalRef.current = onEval;
  const lastView = useRef({ json: '', at: 0, timer: null });
  const sendJSON = (message) => {
    const socket = socketRef.current;
    if (!socket || socket.readyState !== 1) return false;
    try { socket.send(JSON.stringify(message)); return true; } catch { return false; }
  };
  const flushView = () => {
    const v = lastView.current;
    v.timer = null;
    if (v.json && sendJSON(JSON.parse(v.json))) v.at = Date.now();
  };
  // report queues this view's viewport and scroll, at most every half second.
  const report = (view) => {
    const v = lastView.current;
    const json = JSON.stringify({ type: 'view', vw: view.vw, vh: view.vh, x: view.x, y: view.y, path: view.path || '' });
    if (json === v.json) return;
    v.json = json;
    if (v.timer) return;
    v.timer = setTimeout(flushView, Math.max(0, VIEW_REPORT_MS - (Date.now() - v.at)));
  };
  useEffect(() => () => clearTimeout(lastView.current.timer), []);
  useEffect(() => {
    if (!isPageId(id) || !origin || !WebSocketCtor || !win?.location || globalThis.__tclaudeRemoteNode) return undefined;
    let disposed = false;
    let socket = null;
    let timer = null;
    let delay = LIVE_RETRY_MS;
    let gone = false;
    setReach('checking');
    const connect = () => {
      if (disposed) return;
      const scheme = win.location.protocol === 'https:' ? 'wss:' : 'ws:';
      try {
        socket = new WebSocketCtor(`${scheme}//${win.location.host}/api/pages/${encodeURIComponent(id)}/live`);
      } catch {
        return;
      }
      socketRef.current = socket;
      socket.onopen = () => { if (lastView.current.json) flushView(); };
      socket.onmessage = (event) => {
        let message = null;
        try { message = JSON.parse(event.data); } catch { return; }
        delay = LIVE_RETRY_MS;
        switch (message?.type) {
          case 'reachable': setReach('reachable'); break;
          case 'unreachable': setReach('unreachable'); break;
          case 'reload': setReach('reachable'); setReloads((n) => n + 1); break;
          // The origin closed; the snapshot says what comes next.
          case 'gone': gone = true; break;
          case 'dom': {
            const req = typeof message.req === 'string' ? message.req : '';
            if (!req) break;
            const answer = (body) => sendJSON({ type: 'dom-result', req, ...body });
            if (!onDomRef.current) { answer({ error: 'this view has no probe' }); break; }
            Promise.resolve(onDomRef.current(String(message.selector || ''), String(message.mode || 'text')))
              .then((result) => answer({
                count: result.count, items: result.items,
                ...(result.truncated ? { truncated: true } : {}), ...(result.error ? { error: result.error } : {}),
              }))
              .catch((cause) => answer({ error: String(cause?.message || cause).slice(0, 200) }));
            break;
          }
          case 'patches': {
            const patches = Array.isArray(message.patches) ? message.patches : [];
            const seq = Number.isFinite(message.seq) ? message.seq : 0;
            setJournal({ seq, patches });
            const req = typeof message.req === 'string' ? message.req : '';
            const newest = patches.length ? Math.max(...patches.map((p) => p.n)) : null;
            const done = Promise.resolve(onPatchesRef.current ? onPatchesRef.current(patches, req ? newest : null) : { applied: 0, state: 'loading' });
            if (req) {
              done.then((result) => sendJSON({ type: 'patch-result', req, applied: result?.applied || 0,
                ...(result?.state ? { state: result.state } : {}), ...(result?.error ? { error: result.error } : {}) }))
                .catch((cause) => sendJSON({ type: 'patch-result', req, applied: 0, error: String(cause?.message || cause).slice(0, 200) }));
            }
            break;
          }
          case 'eval': {
            const req = typeof message.req === 'string' ? message.req : '';
            if (!req) break;
            const answer = (body) => sendJSON({ type: 'eval-result', req, ...body });
            if (!onEvalRef.current) { answer({ error: 'this view has no probe' }); break; }
            Promise.resolve(onEvalRef.current(String(message.js || '')))
              .then((result) => answer(result.error ? { error: result.error } : { json: result.json }))
              .catch((cause) => answer({ error: String(cause?.message || cause).slice(0, 200) }));
            break;
          }
          default: break;
        }
      };
      socket.onclose = () => {
        socket = null;
        socketRef.current = null;
        if (disposed || gone) return;
        timer = setTimeout(connect, delay);
        delay = Math.min(delay * 2, LIVE_RETRY_MAX_MS);
      };
    };
    connect();
    return () => {
      disposed = true;
      clearTimeout(timer);
      if (socket) {
        socket.onclose = null;
        try { socket.close(); } catch { /* already closing */ }
      }
    };
  }, [id, origin, attempt]);
  const retry = () => {
    setAttempt((n) => n + 1);
    setReloads((n) => n + 1);
  };
  return { reach, reloads, retry, report, journal };
}

const baseName = (path) => String(path || '').split('/').filter(Boolean).pop() || String(path || '');

// PageFrame is the sandboxed frame itself. Its attributes are the boundary:
// a sandbox without allow-same-origin, allow-popups, allow-top-navigation* or
// allow-downloads; no permissions; no referrer; credentialless. They are the
// same for a page in one piece (content.mode 'whole', page-whole.js), which
// comes as srcdoc in place of an address. gone (usePageProbe) is the n of such a
// page that no longer answers: what probably happened is said in place of the browser's error.
// One can still look, since a page whose script wrote a new document is silent too.
export function PageFrame({ content, label, reloadKey, frameRef = null, onLoad = null, gone = null }) {
  const [shown, setShown] = useState(null);
  const { mode, src } = content;
  if (!src) return html`<div class="ui-empty-block">This page has no address on this dashboard.</div>`;
  if (mode === 'wait') return html`<div class="page-blocked" role="status"><p>Loading the page…</p></div>`;
  if (mode === 'error') return html`<div class="page-blocked" role="alert"><p>${content.message}</p></div>`;
  if (mode === 'dev') {
    return html`<div class="page-blocked" role="alert">
      <p><b>This page can’t load here, because something in front of the dashboard asks for a login.</b></p>
      <p>The page comes from a dev server, and its frame has no login to show. Ask the agent to build the page and show the folder: that works here. Or open the dashboard on the machine itself, or over a VPN.</p>
    </div>`;
  }
  const from = mode === 'whole' ? { srcdoc: content.html } : { src };
  const left = mode === 'whole' && gone === content.n && shown !== content.n;
  return html`${left ? html`<div class="page-blocked" role="alert">
      <p><b>This page no longer answers. It probably sent itself on to another address, and that can’t load here.</b></p>
      <p>Something in front of the dashboard asks for a login, so a page’s script can’t open another page. Ask the agent to show the page that it leads to. Or open the dashboard on the machine itself, or over a VPN.</p>
      <button type="button" onClick=${() => setShown(content.n)}>Show the frame anyway</button>
    </div>` : null}<iframe key=${mode === 'whole' ? `whole:${content.n}` : reloadKey} ref=${frameRef} onLoad=${onLoad} class="page-frame" hidden=${left} title=${`Live page: ${label}`}
    sandbox=${PAGE_FRAME_SANDBOX} allow="" referrerpolicy="no-referrer" credentialless=${true} loading="eager" ...${from}></iframe>`;
}

// PageLeftNote names what a page lacks and why: what its policy refused, and
// for a page in one piece what was left out of it.
export function PageLeftNote({ content }) {
  const refused = content.refused || [];
  const note = content.mode === 'whole'
    ? [content.said, wholePageNote([...content.left, ...refused.filter((f) => !content.left.some((l) => l.path === f.path))])].filter(Boolean).join(' ')
    : content.mode === 'src' ? refusedNote(refused) : '';
  return note ? html`<p class="page-left-note" role="status">${note}</p>` : null;
}

// PageView is the header and the frame. The header is the resource editors'
// (resource-editor-header.js): File reloads or closes the page, View holds
// the live patches' switch and moves, the host's ways elsewhere in
// editorMoveItems' wording; Interact / Draw stays at hand. onOpenSender opens
// the agent's pane, where there is one.
export function PageView({ pageId, snapshot, moves = [], onOpenSender = null, fetchImpl, notify, win = globalThis.window, WebSocketCtor }) {
  const value = snapshot?.value;
  const page = findLivePage(value, pageId);
  const frameRef = useRef(null);
  const [manual, setManual] = useState(0);
  const [without, setWithout] = useState(false);
  const contentRef = useRef(null);
  const probe = usePageProbe(frameRef, { win, contentRef, onReload: () => setManual((n) => n + 1) });
  // A remote viewer's page has no origin of its own; its address keys the socket.
  const live = usePageLive(pageId, page?.origin || pageFrameSrc(page), {
    win, ...(WebSocketCtor && { WebSocketCtor }), onDom: probe.dom, onPatches: probe.syncPatches, onEval: probe.eval,
  });
  const content = usePageContent(page, `${live.reloads}:${manual}`, { ...(fetchImpl && { fetchImpl }) });
  contentRef.current = content;
  useEffect(() => probe.setWithout(without), [without]);
  const chip = patchChip(live.journal);
  // A reset to no patches ends "without": the next patch shows.
  useEffect(() => { if (without && !chip?.live) setWithout(false); }, [without, chip?.live]);
  const [closing, setClosing] = useState(false);
  const [drawing, setDrawing] = useState(false);
  const [tool, setTool] = useState('freedraw');
  const [color, setColor] = useState('#e03131');
  const [note, setNote] = useState('');
  const [sending, setSending] = useState(false);
  const marks = usePageMarks(probe);
  // The lock as just toggled here, until the snapshot carries it.
  const [lockSet, setLockSet] = useState(null);
  const snapLocked = !!page?.agents_locked;
  useEffect(() => setLockSet(null), [snapLocked]);
  useEffect(() => { if (probe.scroll) live.report(probe.scroll); }, [probe.scroll]);
  if (!page) {
    return html`<div class="page-view page-view-closed" data-page=${pageId}>
      <${ResourceEditorHeader} class="page-head" label="Page menu"
        title=${html`<span class="page-head-title">${value ? 'This page has closed.' : 'Loading the page…'}</span>`}
        menus=${[{ key: 'view', label: 'View', items: moves }]} />
    </div>`;
  }
  const label = pageLabel(page);
  const sender = pageSender(value, page);
  const rules = [...pageSandboxRules(page), ...(content.mode === 'whole' ? [WHOLE_RULE] : [])];
  const src = pageFrameSrc(page);
  const send = async () => {
    setSending(true);
    try {
      const sentMarks = marks.marks;
      const sentNote = note;
      const told = await sendPageMarks(page.id, marksPayload(sentMarks, sentNote, probe.scroll), { fetchImpl });
      // Only what was sent goes: marks drawn or a note typed meanwhile stay.
      marks.drop(sentMarks);
      setNote((current) => (current === sentNote ? '' : current));
      if (sender.group !== undefined) notify?.(`Sent to ${sender.name}: its members read it, and whoever takes the page over keeps it`);
      else notify?.(told.told_agent === false ? `Saved; ${sender.name} is not running, so it was not told` : `Sent to ${sender.name}`, told.told_agent === false);
    } catch (cause) {
      notify?.(`Could not send the marks: ${cause?.message || cause}`, true);
    }
    setSending(false);
  };
  const close = async () => {
    setClosing(true);
    if (!(await closeLivePage(page.id, { fetchImpl, notify }))) setClosing(false);
  };
  return html`<div class="page-view" data-page=${page.id}>
    <${ResourceEditorHeader} class="page-head" label="Page menu"
      title=${html`<span class="page-head-glyph" aria-hidden="true">◧</span><span class="page-head-title" title=${label}>${label}</span>`}
      identity=${html`<span class="page-head-from">from ${onOpenSender && sender.agent
        ? html`<${Button} size="sm" variant="link" class="page-head-sender" title=${`Open ${sender.name}'s terminal`} onClick=${() => onOpenSender(sender)}>${sender.name}<//>`
        : html`<b class="page-head-sender">${sender.name}</b>`}</span>
      <code class="page-head-target" title=${`Target: ${page.target}`}>${page.target}</code>
      ${page.worktree ? html`<span class="page-head-worktree" title=${`Worktree: ${page.worktree}`}>${baseName(page.worktree)}</span>` : null}
      <${LockChip} kind="page" id=${page.id} name=${label} locked=${lockSet ?? snapLocked} notify=${notify || (() => {})} onChanged=${setLockSet} />
      <span class="ui-tag page-sandbox-chip" tabIndex="0" role="note" title=${rules.join('\n')} aria-label=${`Sandboxed. ${rules.join(' ')}`}>🔒 sandboxed</span>
      ${chip ? html`<span class=${`ui-tag page-patch-chip${chip.live ? ' live' : ''}`} role="status"
        title=${chip.live ? `The agent changed this page live. Its source does not have these changes yet.` : 'The page shows its source.'}>${chip.text}</span>` : null}`}
      menus=${[
        { key: 'file', label: 'File', items: [
          { key: 'reload', label: 'Reload', title: 'Reload the page', run: () => setManual((n) => n + 1) },
          { sep: true },
          { key: 'close', label: 'Close page', danger: true, disabled: closing,
            title: page.group_id ? 'Close this page: the agent that showed it is told, and the page stays in its group to reopen' : 'Close this page: it ends, and the agent that showed it is told',
            run: () => void close() },
        ] },
        { key: 'view', label: 'View', items: [
          chip?.live ? { key: 'without', label: 'Without the live patches', checked: without,
            title: without ? 'Show the page with the live patches again' : 'Show the page as its source is, without the live patches',
            run: () => setWithout((v) => !v) } : null,
          { sep: true },
          ...moves,
        ] },
      ]}
      actions=${html`<span class="page-mode" role="group" aria-label="Mode">
        <${Button} size="sm" class="mux-btn" pressed=${!drawing} title="Use the page" onClick=${() => setDrawing(false)}>Interact<//>
        <${Button} size="sm" class="mux-btn" pressed=${drawing} title="Draw on top of the page to show the agent what to change" onClick=${() => setDrawing(true)}>Draw${marks.marks.length ? ` (${marks.marks.length})` : ''}<//>
      </span>`} />
    ${drawing ? html`<${PageDrawBar} tool=${tool} setTool=${setTool} color=${color} setColor=${setColor} marks=${marks.marks}
      onUndo=${marks.undo} onClear=${marks.clear} note=${note} setNote=${setNote} onSend=${() => void send()} sending=${sending} agentName=${sender.name} />` : null}
    <div class="page-body">
      <${PageFrame} content=${content} label=${label} reloadKey=${`${live.reloads}:${manual}:${src}`} frameRef=${frameRef} onLoad=${probe.onLoad} gone=${probe.gone} />
      ${content.mode === 'src' || content.mode === 'whole' ? html`<${PageDrawLayer} active=${drawing} tool=${tool} color=${color} marks=${marks.marks} onMark=${marks.add} scroll=${probe.scroll} />` : null}
      ${live.reach === 'unreachable' ? html`<div class="page-unreachable" role="alert">
        <p><b>Nothing is answering for this page.</b> The agent's dev server or files may be gone.</p>
        <p class="ui-hint"><code>${page.target}</code></p>
        <${Button} size="sm" variant="primary" onClick=${live.retry}>Retry<//>
      </div>` : null}
    </div>
    <${PageLeftNote} content=${content} />
  </div>`;
}

// PagePane is a page in a tab of the Collab strip, or the one tab of its
// separate window (solo).
export function PagePane({ pane, active, solo = false, manageTitle = false, actions, snapshot, scope = null, fetchImpl, notify }) {
  const id = pane.seed.page;
  const page = findLivePage(snapshot?.value, id);
  const label = page ? pageLabel(page) : '';
  // Seen when it is the tab showing and the Collab view is the one on screen.
  const onScreen = active && (solo || dashboardState.activeTab.value === 'terminals');
  useEffect(() => {
    if (onScreen) markPageSeen(id);
  }, [onScreen, id]);
  // The tab follows the snapshot's title when that changes, and only then: a
  // rename from the tab sets its label first (tab-resource-rename.js), and
  // the snapshot still holding the old title must not write it back.
  const syncedLabel = useRef('');
  useEffect(() => {
    if (!label || label === syncedLabel.current) return;
    syncedLabel.current = label;
    if (label !== pane.label) actions.setPaneLabel?.(pane.key, label);
  }, [label]);
  useEffect(() => {
    if (active && manageTitle) document.title = `${label ? `${label} — ` : ''}tclaude page`;
  }, [active, manageTitle, label]);
  const moves = editorMoveItems({
    what: 'this page',
    toCollab: solo ? () => void actions.reattachPane(pane.key) : null,
    toOverlay: solo
      ? (pane.seed.floats && globalThis.window?.opener && !globalThis.window.opener.closed ? () => void actions.reattachPane(pane.key, { overlay: true }) : null)
      : () => void actions.openPaneInOverlay(pane.key),
    toWindow: solo ? null : () => void actions.popOutPane(pane.key, { floats: true }),
  });
  return html`<div class=${`mux-pane mux-pane-page${active ? ' active' : ''}${scope?.hidden ? ' scope-hidden' : ''}`} id=${pane.id}
    role=${solo ? null : 'tabpanel'} data-page-pane=${id}>
    <${PageView} pageId=${id} snapshot=${snapshot} moves=${moves} fetchImpl=${fetchImpl} notify=${notify}
      onOpenSender=${solo ? null : (sender) => void openWebWindowPane(sender.agent, sender.name, { harness: sender.harness })} />
  </div>`;
}

// A page goes back to a Collab tab or out to a separate window; closing its
// overlay tab closes the page, as the strip's × does.
registerTabMoves(PAGE_WINDOW_KIND, (tab) => ({
  toCollab: () => returnPageToTab(tab.page),
  toWindow: ({ rect, win, notify }) => {
    const target = detachSeedWindow({ ...pagePaneSeed(tab.page, tab.label), floats: true }, { size: rect, at: elementScreenPoint(win, rect) });
    if (target) {
      notePageWindow(tab.page, target);
      closeOverlayTab(tab.id);
    } else notify?.(POPUP_BLOCKED, true);
  },
  close: () => void closeLivePage(tab.page, { notify: shellToast }),
}));

// An overlay tab names its page.
export const validPageTab = (tab) => isPageId(tab.page);

// A page wants room: most of the screen, short of the footer.
export function pageStartPlacement(viewport) {
  const w = Math.min(1100, viewport.width - 48);
  const h = Math.min(720, viewport.height - OVERLAY_FOOTER_ROOM - 80);
  return clampPlacement({ x: Math.max(24, (viewport.width - w) / 2), y: 56, w, h, snap: '' }, viewport);
}

export function PageOverlayWindow({ instance, overlay, strip, close, snapshot, fetchImpl, notify, win }) {
  const open = !instance.minimized;
  const look = windowControlsLook(snapshot.value?.window_controls);
  const page = findLivePage(snapshot.value, instance.page);
  const label = page ? pageLabel(page) : instance.label || instance.page;
  useEffect(() => { if (page) setPageOverlayLabel(instance.page, pageLabel(page)); }, [page?.title]);
  useEffect(() => { if (open) markPageSeen(instance.page); }, [open, instance.page]);
  const toCollab = () => void returnPageToTab(instance.page);
  const toWindow = () => {
    const rect = overlay.windowRef.current?.getBoundingClientRect?.();
    const target = detachSeedWindow({ ...pagePaneSeed(instance.page, label), floats: true }, { size: rect, at: elementScreenPoint(win, rect) });
    if (target) {
      notePageWindow(instance.page, target);
      closeOverlayTab(instance.id);
    } else notify?.(POPUP_BLOCKED, true);
  };
  const title = html`${strip}
    ${look === 'classic' && html`<button data-ui-exempt type="button" class="drawing-board-overlay-close" title="Minimize" aria-label=${`Minimize ${label}`}
      onClick=${() => minimizeOverlayWindow(instance.id)}>–</button>`}
    ${look === 'classic' && html`<button data-ui-exempt type="button" class="drawing-board-overlay-close" title=${close.title} aria-label=${`Close ${label}`}
      onClick=${close.onClose}>×</button>`}`;
  return html`<${OverlayWindow} id=${instance.windowId} window=${overlay} open=${open} className="drawing-board-overlay page-overlay" frameClass="drawing-board-overlay-resize-frame"
    titlebarClass=${`drawing-board-overlay-titlebar overlay-look-${look}`} label=${`Page ${label}`} title=${title}
    controls=${{ look, closeLabel: `Close ${label}`, closeTitle: close.title, onClose: close.onClose, onMinimize: () => minimizeOverlayWindow(instance.id), onCollab: toCollab }}>
    <${PageView} pageId=${instance.page} snapshot=${snapshot} moves=${editorMoveItems({ what: 'this page', toCollab, toWindow })} fetchImpl=${fetchImpl} notify=${notify} win=${win}
      onOpenSender=${(sender) => void openWebWindowPane(sender.agent, sender.name, { harness: sender.harness })} />
  <//>`;
}
