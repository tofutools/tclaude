// phone-live-pages-model.js -- the pure half of the phone's live pages: the
// pages an agent showed (`tclaude agent show`), as rows for the lists that
// offer them (Now, an agent's sheet, a group's page), and the box the viewer
// takes on screen. DOM-free, so the tests read it directly.
//
// A phone reaches the dashboard from another machine, so its snapshot carries
// each page's remote stage path (/p/<token>/..., remote_stage.go), never the
// loopback origin; pageFrameSrc keeps that rule. A page the remote stage does
// not serve (one let load other hosts) has no address here: its row says so.

import { livePagesOf, pageFrameSrc, pageLabel, pageSender } from './page-pane-model.js';

const shownAt = (page) => {
  const at = Date.parse(page?.shown_at || '');
  return Number.isFinite(at) ? at : 0;
};

// phonePageRows lists the snapshot's open pages, the most recently shown
// first, each as { id, label, sender, group, shownAt, unseen, openable }.
// unseen is a Set of page ids the operator has not opened since they were
// shown (page-place.js unseenPages). only narrows the list: { agent } to the
// pages an agent showed, { group } to those shared in a group.
export function phonePageRows(snapshotValue, { unseen = null, only = null } = {}) {
  let pages = livePagesOf(snapshotValue);
  // An agent named, even as '' (a row with no agent id), lists only its own.
  if (only && 'agent' in only) pages = pages.filter((page) => !page.group_owned && !!only.agent && page.owner === only.agent);
  if (only?.group) pages = pages.filter((page) => page.group === only.group);
  return pages
    .map((page) => ({
      id: page.id,
      label: pageLabel(page),
      sender: pageSender(snapshotValue, page),
      group: String(page.group || ''),
      shownAt: shownAt(page),
      unseen: !!unseen?.has?.(page.id),
      openable: pageFrameSrc(page) !== '',
    }))
    .sort((a, b) => b.shownAt - a.shownAt || a.label.localeCompare(b.label));
}

// ago is how long ago a page was shown, short: "just now", "5m", "3h", "2d".
export function ago(at, now = Date.now()) {
  if (!at) return '';
  const s = Math.max(0, Math.round((now - at) / 1000));
  if (s < 60) return 'just now';
  if (s < 3600) return `${Math.floor(s / 60)}m`;
  if (s < 86400) return `${Math.floor(s / 3600)}h`;
  return `${Math.floor(s / 86400)}d`;
}

// pageRowLine is a row's second line: who showed it, where, and when.
export function pageRowLine(row, now = Date.now()) {
  // A group's own page is named "group X" already; an agent's names its group.
  const parts = [row.sender?.name || ''];
  if (row.group && row.sender?.group === undefined) parts.push(row.group);
  const when = ago(row.shownAt, now);
  if (when) parts.push(when);
  return parts.filter(Boolean).join(' · ');
}

// viewerBox is where the viewer sits: the visual viewport's top and height,
// so a keyboard that shrinks the visual viewport (iOS, which leaves the
// layout viewport and fixed elements as they were) shrinks the page's frame
// with it, and the page keeps its focused field in view. Android Chrome
// resizes the layout viewport itself, and the two agree. null without a
// visual viewport, or while pinch-zoomed: the stylesheet's full screen holds.
export function viewerBox(win = globalThis) {
  const view = win?.visualViewport;
  if (!view || Math.abs((view.scale ?? 1) - 1) > 0.01) return null;
  const height = Math.round(view.height);
  if (!(height > 0)) return null;
  return { top: Math.max(0, Math.round(view.offsetTop || 0)), height };
}
