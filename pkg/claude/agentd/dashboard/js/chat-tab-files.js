// chat-tab-files.js -- the files of a post: pictures as pictures, the rest by
// name, opened in the Messages tab's viewer (attachment-viewer.js). And the links to files
// that the text names and that stay where they are.

import { h } from 'preact';
import { useState } from 'preact/hooks';
import htm from 'htm';
import { formatAttachmentSize, middleCut } from './attachment-files.js';
import { messageFileSource } from './attachment-source.js';
import { AttachmentViewer, viewerKind } from './attachment-viewer.js';
import { ButtonsThere, isThere, PictureThere, whyNot } from './chat-tab-files-there.js';
import { FileLink, ownFileLinks } from './message-text.js';
import { Button } from './ui-components.js';

const html = htm.bind(h);

const isPicture = (file) => file.previewable && !file.video && !file.audio;

export function PostFiles({ post }) {
  const [viewing, setViewing] = useState(null);
  const [broken, setBroken] = useState([]); // pictures that do not load go by name
  const files = post.files || [];
  const there = isThere(post);
  if (!files.length) return null;
  const goesByName = (file) => setBroken((ids) => [...ids, file.id]);
  const pictures = files.filter((file) => file.url && isPicture(file) && !broken.includes(file.id));
  const others = files.filter((file) => !pictures.includes(file));
  return html`<div class="chat-files">
    ${pictures.length > 0 && html`<div class="chat-pictures" data-count=${Math.min(pictures.length, 3)}>${pictures.map((file) => there ? html`<${PictureThere} key=${file.id} file=${file} alone=${pictures.length === 1} onView=${setViewing} onBroken=${() => goesByName(file)} />` : html`<button data-ui-exempt type="button" class="chat-picture" key=${file.id} title=${file.filename}
      aria-label=${`View ${file.filename}`} onClick=${() => setViewing(file)}><img src=${file.url} alt="" loading="lazy" onError=${() => goesByName(file)} /></button>`)}</div>`}
    ${others.map((file) => html`<div class="chat-file ui-card ui-inset" key=${file.id}>
      <span class="chat-file-name" title=${file.filename}>📄 ${middleCut(file.filename)}</span>
      <span class="chat-file-rest"><small>${formatAttachmentSize(file.size_bytes)}</small>
      ${!file.url ? html`<small>stays on that machine</small>` : there ? html`<${ButtonsThere} file=${file} onView=${viewerKind(file) && setViewing} />` : html`${viewerKind(file) && html`<${Button} size="sm" onClick=${() => setViewing(file)}>View<//>`}
      <a class="ui-btn ui-sm" href=${file.url} download=${file.filename}>Download</a>`}</span>
    </div>`)}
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
  const links = ownFileLinks(post.file_links).filter(({ path }, at, all) => all.findIndex((one) => one.path === path) === at);
  if (!links.length) return null;
  return html`<div class="chat-links">${links.map((link) => html`<div key=${`${post.edited_at || ''} ${link.path}`}><${FileLink} link=${{ ...link, label: '' }} written=${link.filename} /></div>`)}</div>`;
}
