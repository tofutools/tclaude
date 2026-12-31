import { copyText } from '../house/clipboard.js';

export function addCopy(place, text, label = 'Copy') {
  const button = document.createElement('button');
  Object.assign(button, { type: 'button', className: 'copy', textContent: label });
  button.setAttribute('aria-live', 'polite');
  let reset;
  button.addEventListener('click', async () => {
    const ok = await copyText(text());
    button.textContent = ok ? 'Copied' : 'Copy failed';
    clearTimeout(reset);
    button.dataset.feedback = button.textContent;
    if (button.title) button.setAttribute('aria-label', button.textContent);
    reset = setTimeout(() => {
      button.textContent = label;
      delete button.dataset.feedback;
      if (button.title) button.setAttribute('aria-label', button.title);
    }, 1600);
  });
  place.append(button);
  return button;
}
