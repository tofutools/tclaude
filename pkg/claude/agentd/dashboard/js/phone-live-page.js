// phone-live-page.js -- live pages on a phone: the pages agents showed
// (`tclaude agent show`), listed where the agent is (Now, an agent's sheet, a
// group's page), and a full-screen viewer for one.
//
// The viewer is the desktop's frame (page-view.js PageFrame): the same
// sandbox, no permissions, no referrer, credentialless, loading the page's
// remote stage path (remote_stage.go), which the snapshot carries for a
// dashboard on another machine. Nothing here widens what the frame may do.
// It holds the page's live socket (usePageLive), so the agent's hot reloads
// reach it, and its probe (usePageProbe), so `page dom` and `page eval` work
// against the phone's view as against the desktop's.
//
// The viewer is a layer over the whole shell, not a tab's page: it opens from
// Now, from any tab's agent sheet and from the arrival toast alike, and Back
// closes it (back-layers.js). It sizes itself to the visual viewport, so the
// on-screen keyboard shrinks the frame instead of covering the page's field.
// Drawing marks on a page stays on the desktop.

import { h } from 'preact';
import { useEffect, useRef, useState } from 'preact/hooks';
import { signal } from '@preact/signals';
import htm from 'htm';
import { findLivePage, pageFrameSrc, pageLabel, pageSandboxRules, pageSender } from './page-pane-model.js';
import { closeLivePage, markPageSeen, registerPhonePageOpener, unseenPages } from './page-place.js';
import { PageFrame, PageLeftNote, usePageLive } from './page-view.js';
import { usePageContent } from './page-whole.js';
import { usePageProbe } from './page-draw.js';
import { backLayers, useBackLayer } from './back-layers.js';
import { closePhoneSheet, openPhoneSheet, phoneSheet, requestClosePhoneSheet } from './phone-sheet.js';
import { Card, Section, SheetHead, SheetTitle } from './phone-ui.js';
import { Chevron } from './chevron-icon.js';
import { phonePageRows, pageRowLine, viewerBox } from './phone-live-pages-model.js';

const html = htm.bind(h);

// phoneLivePage is the id of the page the viewer shows, or null.
export const phoneLivePage = signal(null);

export function openPhoneLivePage(id) {
  closePhoneSheet();
  markPageSeen(id);
  phoneLivePage.value = id;
}

export function closePhoneLivePage() {
  phoneLivePage.value = null;
}

// revealOnPhone is the arrival toast's Open (page-place.js revealPage): the
// toast floats over whatever is up, so it asks before taking the screen. A
// dialog keeps it (the viewer would open under it, and Back would close the
// hidden viewer first); a sheet is asked to close, and one holding a draft
// asks first (useSheetGuard), so the page opens only once it has gone. The
// page stays in Now's Pages either way.
export function revealOnPhone(id) {
  if (backLayers.peek().length) return false;
  if (phoneSheet.peek()) requestClosePhoneSheet();
  if (phoneSheet.peek()) return false;
  openPhoneLivePage(id);
  return true;
}

// installPhonePageOpener makes the desktop's ways to a page (the arrival
// toast's Open, page-place.js revealPage) open the phone's viewer instead of
// a Collab tab the phone does not show. Returns the uninstall function.
export const installPhonePageOpener = () => registerPhonePageOpener(revealOnPhone);

// useViewerBox follows the visual viewport while the viewer is open.
function useViewerBox(open, win = globalThis.window) {
  const [box, setBox] = useState(() => viewerBox(win));
  useEffect(() => {
    const view = win?.visualViewport;
    if (!open || !view) return undefined;
    const sync = () => setBox((prev) => {
      const next = viewerBox(win);
      return prev && next && prev.top === next.top && prev.height === next.height ? prev : next;
    });
    sync();
    view.addEventListener('resize', sync);
    view.addEventListener('scroll', sync);
    return () => {
      view.removeEventListener('resize', sync);
      view.removeEventListener('scroll', sync);
    };
  }, [open, win]);
  return open ? box : null;
}

// PageInfoSheet is the viewer's ⋯: who showed the page, the sandbox's rules,
// and what to do with it.
function PageInfoSheet({ page, sender, onTerminal, onReload, onClose, close }) {
  const rules = pageSandboxRules(page);
  const item = (key, label, run, danger = false) => html`<li key=${key}><button data-ui-exempt type="button"
    class=${`phone-menu-item${danger ? ' phone-menu-danger' : ''}`} data-act=${key} onClick=${() => { close(); run(); }}>
    <span class="phone-menu-label">${label}</span></button></li>`;
  return html`<div class="phone-page-info">
    <${SheetTitle} clip>${pageLabel(page)}<//>
    <p class="phone-sheet-meta">from ${sender.name}${page.target ? html` · <code>${page.target}</code>` : null}</p>
    <${SheetHead}>🔒 Sandboxed<//>
    <ul class="phone-page-rules">${rules.map((line) => html`<li key=${line}>${line}</li>`)}</ul>
    <ul class="phone-menu">
      ${onTerminal && item('terminal', `›_ Open ${sender.name}'s terminal`, onTerminal)}
      ${item('reload', '⟳ Reload', onReload)}
      ${item('close', 'Close page', onClose, true)}
    </ul>
    <p class="phone-sheet-meta">${page.group_id
      ? 'Closing ends the page here; it stays in its group to reopen from the desktop.'
      : 'Closing ends the page; the agent that showed it is told.'}</p>
  </div>`;
}

// PhoneLivePage is the viewer: the shell renders it, and it shows while
// phoneLivePage names a page.
export function PhoneLivePage({ snapshot, notify, openTerminal = null, fetchImpl, win = globalThis.window, WebSocketCtor }) {
  const id = phoneLivePage.value;
  const open = !!id;
  const value = snapshot?.value;
  const page = open ? findLivePage(value, id) : null;
  const frameRef = useRef(null);
  const [manual, setManual] = useState(0);
  const contentRef = useRef(null);
  const probe = usePageProbe(frameRef, { win, contentRef, onReload: () => setManual((n) => n + 1) });
  const live = usePageLive(open ? id : '', page?.origin || pageFrameSrc(page), {
    win, ...(WebSocketCtor && { WebSocketCtor }), onDom: probe.dom, onPatches: probe.syncPatches, onEval: probe.eval,
  });
  const content = usePageContent(page, `${live.reloads}:${manual}`, { ...(fetchImpl && { fetchImpl }) });
  contentRef.current = content;
  useEffect(() => { if (probe.scroll) live.report(probe.scroll); }, [probe.scroll]);
  useBackLayer(open, () => { closePhoneLivePage(); return true; });
  const box = useViewerBox(open, win);
  // The page seen while it shows: shown again meanwhile, it is not news.
  useEffect(() => { if (open) markPageSeen(id); }, [open, id, page?.rev]);
  if (!open) return null;
  const style = box ? `top:${box.top}px;height:${box.height}px` : '';
  const label = page ? pageLabel(page) : (value ? 'Page closed' : 'Loading…');
  const sender = page ? pageSender(value, page) : null;
  const src = pageFrameSrc(page);
  const reload = () => setManual((n) => n + 1);
  const terminal = sender?.agent && openTerminal ? () => { closePhoneLivePage(); openTerminal(sender); } : null;
  const closePage = async () => {
    if (await closeLivePage(id, { fetchImpl, notify })) closePhoneLivePage();
  };
  const more = () => openPhoneSheet({ label: `${label}: more`, Body: PageInfoSheet, props: {
    page, sender, onTerminal: terminal, onReload: reload, onClose: () => void closePage(),
  } });
  return html`<div class="phone-live-page" role="dialog" aria-modal="true" aria-label=${`Page ${label}`} data-page=${id} style=${style}>
    <header class="phone-bar phone-bar-page phone-live-page-bar">
      <button data-ui-exempt type="button" class="phone-bar-back" aria-label="Back" onClick=${closePhoneLivePage}><${Chevron} dir="left" size=${22} /></button>
      <h1 class="phone-bar-title">${label}</h1>
      ${page && html`<button data-ui-exempt type="button" class="phone-bar-act" aria-label="Reload" title="Reload" onClick=${reload}>⟳</button>
        <button data-ui-exempt type="button" class="phone-bar-act" aria-label="More" title="More" aria-haspopup="dialog" onClick=${more}>⋯</button>`}
    </header>
    ${page && html`<div class="phone-live-page-from">from ${terminal
      ? html`<button data-ui-exempt type="button" class="phone-link" onClick=${terminal}>${sender.name}</button>`
      : html`<b>${sender.name}</b>`}<span class="ui-tag phone-live-page-lock" title=${pageSandboxRules(page).join('\n')}>🔒 sandboxed</span></div>`}
    <div class="phone-live-page-body">
      ${!page
        ? html`<p class="phone-live-page-note">${value ? 'This page has closed.' : 'Loading the page…'}</p>`
        : src
          ? html`<${PageFrame} content=${content} label=${label} reloadKey=${`${live.reloads}:${manual}:${src}`} frameRef=${frameRef} onLoad=${probe.onLoad} gone=${probe.gone} />`
          : html`<p class="phone-live-page-note">This page has no address on this connection: open it on the desktop dashboard. A page allowed to load other hosts, or a dashboard reached at a bare IPv6 address, cannot be framed here.</p>`}
      ${page && src && live.reach === 'unreachable' && html`<div class="page-unreachable phone-live-page-note" role="alert">
        <p><b>Nothing is answering for this page.</b> The agent's dev server or files may be gone.</p>
        <button data-ui-exempt type="button" class="phone-btn" onClick=${live.retry}>Retry</button>
      </div>`}
    </div>
    <${PageLeftNote} content=${content} />
  </div>`;
}

// PhonePageList is the rows of some pages: a tap opens the viewer. Each
// names its page, who showed it, and when; an unseen one has a dot.
export function PhonePageList({ rows, now = Date.now() }) {
  return html`<ul class="phone-rows phone-page-rows">${rows.map((row) => html`<li key=${row.id}>
    <button data-ui-exempt type="button" class="phone-row phone-page-row" data-page-row=${row.id}
      aria-label=${`Page ${row.label}, ${pageRowLine(row, now)}${row.unseen ? ', new' : ''}: open it`} onClick=${() => openPhoneLivePage(row.id)}>
      <span class="phone-page-glyph" aria-hidden="true">◧</span>
      <span class="phone-row-text"><span class="phone-page-title">${row.label}</span>
        <span class="phone-card-line">${pageRowLine(row, now)}</span></span>
      ${row.unseen && html`<span class="phone-page-new" aria-hidden="true"></span>`}
      <span class="phone-page-chev" aria-hidden="true">›</span>
    </button></li>`)}</ul>`;
}

// PhonePagesSection is a titled list of the open pages in a snapshot's value
// (only: { agent } or { group } narrows it), and nothing at all while none is
// open. sheet: as a sheet's sub-list, under a sheet head.
export function PhonePagesSection({ value, only = null, title = 'Pages', sheet = false }) {
  const rows = phonePageRows(value, { unseen: unseenPages.value, only });
  if (!rows.length) return null;
  if (sheet) return html`<${SheetHead}>${title}<//><${PhonePageList} rows=${rows} />`;
  return html`<${Section} title=${title} count=${rows.length} class="phone-pages">
    <${Card} class="phone-rows-card"><${PhonePageList} rows=${rows} /><//>
  <//>`;
}
