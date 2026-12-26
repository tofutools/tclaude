// message-text.js -- a message's text, with its links. http(s) URLs are found
// here. Links to files on tclaude's machine are the daemon's to decide
// (human_file_links.go): it sends which parts of a notification's text name a
// file the sending agent showed it can read, and this only draws those.
import { Fragment, h } from 'preact';
import { useState } from 'preact/hooks';
import htm from 'htm';
import { downloadURL } from './download.js';
import { remoteNodeID } from './fleet-model.js';
import { attachmentSize } from './human-attachments.js';
import { MediaViewer } from './image-preview-overlay.js';

const html = htm.bind(h);

const FILE_LINK_URL = /^\/api\/(human-messages\/\d+|chat-posts\/po_[0-9a-f]+)\/file-links\/\d+$/;

const PROBLEMS = {
  gone: 'This file is gone.',
  changed: 'This file changed since the message was sent, so it cannot be downloaded.',
  error: 'This file could not be read. Try again.',
};

// fileLinkState asks for the file without its content: 'ready', or why there
// is no download.
export async function fileLinkState(url, fetchImpl = fetch) {
  try {
    const response = await fetchImpl(url, { method: 'HEAD', credentials: 'same-origin', signal: AbortSignal.timeout(15000) });
    if (response.ok) return 'ready';
    return { 404: 'gone', 409: 'changed', 410: 'gone' }[response.status] || 'error';
  } catch {
    return 'error';
  }
}

// FileLink downloads one file from where it lies, and plays a video or audio
// file in the page. The file may be gone or changed by the time of the click,
// so a click asks first and says so here instead of opening an error page. The
// real path always shows: a label can claim anything.
export function FileLink({ link, written, fetchImpl, download = downloadURL }) {
  const [problem, setProblem] = useState('');
  const [busy, setBusy] = useState(false);
  const [playing, setPlaying] = useState(false);
  const text = link.label || (/^file:/i.test(written) ? link.path : written);
  const run = async (then) => {
    if (busy) return;
    setBusy(true);
    const state = await fileLinkState(link.url, fetchImpl);
    setBusy(false);
    setProblem(state === 'ready' ? '' : state);
    if (state === 'ready') then();
  };
  // Also a middle click, which would open the route itself in a tab.
  const onClick = (event) => {
    if (event.type === 'auxclick' && event.button !== 1) return;
    event.preventDefault();
    run(() => download(link.url, { filename: link.filename }));
  };
  const media = link.video || link.audio;
  const source = { key: link.url, href: () => link.url, check: () => fileLinkState(link.url, fetchImpl).then((s) => (s === 'ready' || s === 'error' ? s : 'gone')) };
  return html`<span class="file-link"><span class="file-link-name"><a href=${link.url} download=${link.filename} title=${`Download ${link.path}`}
    aria-busy=${busy ? 'true' : undefined} onClick=${onClick} onAuxClick=${onClick}>⤓ <bdi>${text}</bdi></a>${text !== link.path
      && html` <bdi class="file-link-path" title=${link.path}>${link.path}</bdi>`}</span> <span class="file-link-size">${attachmentSize(link.size_bytes)}</span>${media
      && html` <button data-ui-exempt type="button" class="file-link-play" disabled=${busy}
        aria-label=${`Play ${link.filename}`} onClick=${() => run(() => setPlaying(true))}>▶ Play</button>`}${problem
      && html` <span class="file-link-problem" role="alert">${PROBLEMS[problem]}</span>`}${playing
      && html`<${MediaViewer} source=${source} attachment=${link} surface="file-link" downloadTitle="Download this file"
        onClose=${() => setPlaying(false)} />`}</span>`;
}

// ownFileLinks are those that lead to a file through this node's daemon: on a peer's page
// the text is the peer's, but the addresses are this node's.
export const ownFileLinks = (links) => (remoteNodeID() ? [] : (links || []).filter((link) => FILE_LINK_URL.test(link.url)));

function linkURLs(source) {
  const urlRe = /https?:\/\/[^\s<>"']+/g;
  const parts = [];
  let last = 0;
  let match;
  while ((match = urlRe.exec(source)) !== null) {
    if (match.index > last) parts.push(source.slice(last, match.index));
    let url = match[0];
    let trail = '';
    for (;;) {
      const ch = url[url.length - 1];
      if (".,;:!?'\"".includes(ch)) { trail = ch + trail; url = url.slice(0, -1); continue; }
      if (ch === ')' || ch === ']') {
        const open = ch === ')' ? '(' : '[';
        if (url.split(ch).length > url.split(open).length) { trail = ch + trail; url = url.slice(0, -1); continue; }
      }
      break;
    }
    if (url) parts.push(html`<a href=${url} target="_blank" rel="noopener noreferrer">${url}</a>`);
    if (trail) parts.push(trail);
    last = match.index + match[0].length;
  }
  if (last < source.length) parts.push(source.slice(last));
  return parts;
}

// LinkifiedBody is a text with its URLs clickable, and its file links when the
// message has them.
export function LinkifiedBody({ text, fileLinks = [], fetchImpl }) {
  const source = String(text ?? '');
  const parts = [];
  let last = 0;
  for (const link of ownFileLinks(fileLinks)) {
    if (!(link.start >= last && link.end > link.start && link.end <= source.length)) continue;
    parts.push(...linkURLs(source.slice(last, link.start)));
    parts.push(html`<${FileLink} key=${link.url} link=${link} written=${source.slice(link.start, link.end)} fetchImpl=${fetchImpl} />`);
    last = link.end;
  }
  parts.push(...linkURLs(source.slice(last)));
  return html`<${Fragment}>${parts}</${Fragment}>`;
}
