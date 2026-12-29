// chat-tab-files.js -- the files of a post: pictures as pictures, the rest by
// name, opened in the Messages tab's viewer (attachment-viewer.js). And the links to files
// that the text names and that stay where they are.

import { h } from 'preact';
import { useState } from 'preact/hooks';
import htm from 'htm';
import { fileIcon, formatAttachmentSize, middleCut } from './attachment-files.js';
import { messageFileSource } from './attachment-source.js';
import { AttachmentViewer, viewerKind } from './attachment-viewer.js';
import { isThere, PictureThere, useAskFirst, whyNot } from './chat-tab-files-there.js';
import { spoilersOf } from './chat-spoiler-text.js';
import { downloadURL } from './download.js';
import { FileLink, ownFileLinks } from './message-text.js';
import { Button } from './ui-components.js';

const html = htm.bind(h);

const isPicture = (file) => file.previewable && !file.video && !file.audio;

// FileRow is a file by name. The name does what View does; the keyboard and a screen reader have
// it once, as the name.
function FileRow({ file, there, onView }) {
  const { asking, why, first } = useAskFirst(file);
  const opens = !!file.url && !!viewerKind(file);
  const view = there ? first('View', onView) : () => onView(file);
  const name = html`${fileIcon(file)} ${middleCut(file.filename)}`;
  const button = (what, onClick, rest) => html`<${Button} size="sm" ...${rest} busy=${asking === what} disabled=${!!asking} onClick=${onClick}>${asking === what ? 'Asking…' : what}<//>`;
  return html`<div class="chat-file ui-card ui-inset">
    ${opens ? html`<button data-ui-exempt type="button" class="chat-file-name chat-file-opens" title=${file.filename} aria-label=${`View ${file.filename}`} aria-busy=${asking === 'View' ? 'true' : null} onClick=${view}>${name}</button>`
      : html`<span class="chat-file-name" title=${file.filename}>${name}</span>`}
    <span class="chat-file-rest"><small>${formatAttachmentSize(file.size_bytes)}</small>
    ${opens && button('View', view, { tabindex: -1, 'aria-hidden': 'true' })}
    ${!file.url ? html`<small>stays on that machine</small>` : there ? button('Download', first('Download', save)) : html`<a class="ui-btn ui-sm" href=${file.url} download=${file.filename}>Download</a>`}
    ${why && html`<small class="chat-file-why" role="status">${why}</small>`}</span>
  </div>`;
}

const save = (file) => downloadURL(file.url, { filename: file.filename });

// FileName is a file of a folded post (chat-tab-short.js): its name, which opens it, or saves
// what cannot be shown.
function FileName({ file, there, onView }) {
  const { asking, why, first } = useAskFirst(file);
  const views = !!viewerKind(file);
  const open = () => (views ? onView(file) : save(file));
  const name = html`${fileIcon(file)} ${middleCut(file.filename)}`;
  if (!file.url) return html`<span class="chat-short-file" title=${`${file.filename}: stays on that machine`}>${name}</span>`;
  return html`<button data-ui-exempt type="button" class="chat-short-file" title=${file.filename} aria-label=${`${views ? 'View' : 'Download'} ${file.filename}`} aria-busy=${asking ? 'true' : null} onClick=${there ? first('View', open) : open}>${name}</button>
    ${why && html`<small class="chat-file-why" role="status">${why}</small>`}`;
}

// names: only their names, for a folded post.
export function PostFiles({ post, names = false }) {
  const [viewing, setViewing] = useState(null);
  const [broken, setBroken] = useState([]); // pictures that do not load go by name
  const files = post.files || [];
  const there = isThere(post);
  if (!files.length) return null;
  const goesByName = (file) => setBroken((ids) => [...ids, file.id]);
  const pictures = files.filter((file) => file.url && isPicture(file) && !broken.includes(file.id));
  const others = files.filter((file) => !pictures.includes(file));
  return html`<div class=${names ? 'chat-short-files' : 'chat-files'}>
    ${names ? files.map((file) => html`<${FileName} key=${file.id} file=${file} there=${there} onView=${setViewing} />`) : html`${pictures.length > 0 && html`<div class="chat-pictures" data-count=${Math.min(pictures.length, 3)}>${pictures.map((file) => there ? html`<${PictureThere} key=${file.id} file=${file} alone=${pictures.length === 1} onView=${setViewing} onBroken=${() => goesByName(file)} />` : html`<button data-ui-exempt type="button" class="chat-picture" key=${file.id} title=${file.filename}
      aria-label=${`View ${file.filename}`} onClick=${() => setViewing(file)}><img src=${file.url} alt="" loading="lazy" onError=${() => goesByName(file)} /></button>`)}</div>`}
    ${others.map((file) => html`<${FileRow} key=${file.id} file=${file} there=${there} onView=${setViewing} />`)}`}
    ${viewing && html`<${AttachmentViewer} source=${there ? { ...messageFileSource(`chat-${post.id}`), why: ({ url }) => whyNot(url) } : messageFileSource(`chat-${post.id}`)} attachment=${viewing} attachments=${files}
      surface="chat" onClose=${() => setViewing(null)} />`}
  </div>`;
}

// PostLinks are the files on tclaude's machine that the post names and that its author
// showed it can read (the daemon's to say), each once. They stand under the post: in its
// text, which is Markdown, their places would be others. The link is the file's own name:
// what the author calls it is in the text, and can be anything. After an edit it is another
// link, which forgets that the file had changed.
export function PostLinks({ post }) {
  // One that is named in what is covered would give it away.
  const covered = spoilersOf(post.body);
  const links = ownFileLinks(post.file_links).filter(({ start }) => !covered.some(({ from, to }) => start >= from && start < to)).filter(({ path }, at, all) => all.findIndex((one) => one.path === path) === at);
  if (!links.length) return null;
  return html`<div class="chat-links">${links.map((link) => html`<div key=${`${post.edited_at || ''} ${link.path}`}><${FileLink} link=${{ ...link, label: '' }} written=${link.filename} /></div>`)}</div>`;
}
