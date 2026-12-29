// docs.js -- what every page of the docs can do: the menu, light or dark, copying, and where one is.

import { $, $$ } from '../house/base.js';
import { keep } from './kept.js';
import './search.js';
import './pictures.js';
if ($('.ways')) import('./ways.js');
if ($('.scene')) import('./beside.js');

const root = document.documentElement;

// ---- light or dark

const light = $('#docs-light');
const isLight = () => root.dataset.theme === 'light';
light.setAttribute('aria-pressed', isLight());
light.addEventListener('click', () => {
  root.dataset.theme = isLight() ? 'dark' : 'light';
  light.setAttribute('aria-pressed', isLight());
  keep('theme', root.dataset.theme);
});

// ---- the menu: one section at a time

const panel = $('#docs-panel'), list = $('.rooms', panel), sections = $$('section', panel), menu = $('#docs-menu');

// enter shows the pages of a section, or with null the list of sections.
function enter(number) {
  list.hidden = number !== null;
  for (const section of sections) section.hidden = section.dataset.room !== number;
  panel.scrollTop = 0;
}
for (const link of $$('a', list)) {
  link.addEventListener('click', (event) => { // without JavaScript it leads to the section's first page
    if (event.ctrlKey || event.metaKey || event.shiftKey) return;
    event.preventDefault();
    enter(link.dataset.room);
    $('section:not([hidden]) .all', panel).focus({ preventScroll: true });
  });
}
for (const button of $$('.all', panel)) {
  button.addEventListener('click', () => {
    const { room } = button.closest('section').dataset;
    enter(null);
    $(`[data-room="${room}"]`, list).focus({ preventScroll: true });
  });
}

function openMenu(open) { // on a phone
  document.body.classList.toggle('menu-open', open);
  menu.setAttribute('aria-expanded', open);
}
menu.addEventListener('click', () => openMenu(!document.body.classList.contains('menu-open')));
addEventListener('keydown', (event) => { if (event.key === 'Escape' && document.body.classList.contains('menu-open')) { openMenu(false); menu.focus(); } });
matchMedia('(min-width: 821px)').addEventListener('change', () => openMenu(false));

// ---- where one is on the page

const headings = $$('article :is(h2, h3)[id]'), contents = $$('.contents a'), aside = $('aside .contents');
let current;
function follow() {
  const edge = parseFloat(getComputedStyle(root).scrollPaddingTop) + 40;
  const heading = headings.findLast((h) => h.getBoundingClientRect().top < edge);
  if (heading === current) return;
  current = heading;
  for (const link of contents) {
    if (heading && link.hash === `#${heading.id}`) link.setAttribute('aria-current', 'location');
    else link.removeAttribute('aria-current');
  }
  for (const item of $$('.contents > ul > li')) item.classList.toggle('open', !!$('[aria-current]', item));
  const here = aside && $('[aria-current]', aside);
  if (here && aside.scrollHeight > aside.clientHeight) aside.scrollTop = here.offsetTop - aside.clientHeight / 2;
  const name = $('main .contents b');
  if (name) name.textContent = heading ? heading.firstChild.textContent : '';
}
if (headings.length) {
  addEventListener('scroll', follow, { passive: true });
  follow();
}
const folded = $('main .contents');
for (const link of $$('a', folded ?? document.createElement('i'))) link.addEventListener('click', () => { folded.open = false; });

// ---- copying commands, and what one says

function addCopy(place, text) {
  const button = document.createElement('button');
  Object.assign(button, { type: 'button', className: 'copy', textContent: 'Copy' });
  button.addEventListener('click', async () => {
    try {
      await navigator.clipboard.writeText(text());
      button.textContent = 'Copied';
    } catch {
      button.textContent = 'Select and copy';
    }
    setTimeout(() => { button.textContent = 'Copy'; }, 1600);
  });
  place.append(button);
}
for (const block of $$('.highlight')) addCopy(block, () => $('code', block).textContent.trimEnd());
for (const quote of $$('.said')) {
  const said = $$('p', quote).map((p) => [...p.childNodes].filter((node) => !node.classList?.contains('to')).map((node) => node.textContent).join('')).join('\n');
  addCopy(quote, () => said.replace(/\s+/g, ' ').trim().replace(/^“|”$/g, ''));
}

// An address with a section opens there at once. Only after that a jump on the page is a ride.
setTimeout(() => root.classList.add('ready'), 300);
