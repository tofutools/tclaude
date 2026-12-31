// finder.js -- finds a page of the docs by what one wants to do, and copies commands.

import { $, $$ } from '../house/base.js';
import { copyText } from '../house/clipboard.js';

const field = $('#find'), all = $('#search-all'), link = $('a', all);
const pages = $$('#found li:not(#search-all)').map((row) => {
  const a = $('a', row);
  return { row, words: `${a.textContent} ${a.dataset.words}`.toLowerCase() };
});

function find() {
  const typed = field.value.trim(), words = typed.toLowerCase().split(/\s+/).filter(Boolean);
  let left = words.length ? 7 : 6;
  for (const { row, words: its } of pages) {
    const fits = words.every((word) => its.includes(word)) && left > 0;
    row.hidden = !fits;
    if (fits) left--;
  }
  // The docs have a search over every word. It opens with what one has typed here.
  all.hidden = !typed;
  link.search = typed ? `?${new URLSearchParams({ q: typed })}` : '';
  $('span', link).textContent = typed ? `“${typed}”` : '';
}
field.addEventListener('input', find);
field.addEventListener('keydown', (event) => {
  if (event.key === 'Enter' && field.value.trim()) $('#found li:not([hidden]) a').click();
});
find();

for (const button of $$('.command')) {
  const label = $('small', button);
  label.setAttribute('aria-live', 'polite');
  let reset;
  button.addEventListener('click', async () => {
    const ok = await copyText(button.dataset.copy);
    clearTimeout(reset);
    label.textContent = ok ? 'Copied' : 'Copy failed';
    reset = setTimeout(() => { label.textContent = 'Copy'; }, 1600);
  });
}
