// pictures.js -- click a screenshot to see it at full size. Each is wrapped in a link to its file, so
// the keyboard reaches it and it can be opened in a new tab.

import { $$ } from '../house/base.js';

let viewer;

function createViewer() {
  const dialog = document.createElement('dialog'), scroller = document.createElement('div');
  const image = document.createElement('img'), close = document.createElement('button');
  dialog.className = 'picture-viewer';
  dialog.setAttribute('aria-label', 'Full size picture');
  Object.assign(scroller, { tabIndex: 0, autofocus: true }); // so the arrow keys move a large picture
  Object.assign(close, { type: 'button', textContent: '×' });
  close.setAttribute('aria-label', 'Close');
  scroller.append(image);
  dialog.append(scroller, close);
  dialog.addEventListener('click', () => dialog.close());
  dialog.addEventListener('close', () => image.removeAttribute('src'));
  document.body.append(dialog);
  return { dialog, image };
}

for (const image of $$('article img')) {
  if (image.closest('a, .scene')) continue;
  const link = document.createElement('a');
  Object.assign(link, { className: 'picture', href: image.src, title: 'View full size' });
  link.addEventListener('click', (event) => {
    if (event.ctrlKey || event.metaKey || event.shiftKey || event.altKey) return;
    event.preventDefault();
    viewer ??= createViewer();
    Object.assign(viewer.image, { src: image.src, alt: image.alt });
    viewer.dialog.showModal();
  });
  image.replaceWith(link);
  link.append(image);
}
