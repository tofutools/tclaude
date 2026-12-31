// doors.js -- the house on the first page of the docs: each room leads to a few pages.

import { $, $$, clamp, isPhone } from '../house/base.js';
import { rooms } from '../house/world.js';
import { at } from '../house/stage.js';
import { picture, roomAt } from './house.js';

const canvas = $('.house canvas'), names = $$('.names button'), behind = $$('.behind section');
const HOUSE = {
  teams: { webshop: ['ada', 'ben', 'cleo'], search: ['dora', 'eli'], 'summer-sale': ['finn', 'gia'], 'mobile-app': ['ivy', 'jon'] },
  asleep: ['mobile-app'],
  asks: 'ada',
};
let open = null, pointed = null;

// Where a room's name stands: beside the room, off the drawing.
const BESIDE = {
  webshop: ({ x, y, width }) => { const [px, py] = at(x + width * .68, y, 1.45); return [px + 46, py - 34]; },
  search: ({ x, y, width, depth }) => { const [px, py] = at(x + width, y + depth * .5, 0); return [px + 14, py + 62]; },
  'summer-sale': ({ x, y, width, depth }) => { const [px, py] = at(x + width * .3, y + depth, 0); return [px - 40, py + 56]; },
  'mobile-app': ({ x, y, width, depth }) => { const [px, py] = at(x + width * .45, y + depth, 0); return [px - 60, py + 58]; },
};

function placeNames() {
  for (const name of names) {
    if (isPhone()) { name.style.translate = ''; continue; }
    const [x, y] = BESIDE[name.dataset.door](rooms[name.dataset.door]), half = name.offsetWidth / 2;
    name.style.translate = `${clamp(x, half, canvas.clientWidth - half) - half}px calc(${y}px - 50%)`;
  }
}

const house = picture(canvas, { margin: isPhone() ? 4 : 44, scale: 90, names: 44, painted: placeNames });

function light() {
  const door = pointed ?? open;
  house.mark(door, door === 'search' ? door : null);
  for (const name of names) name.classList.toggle('lit', name.dataset.door === door);
}
function point(door) {
  if (pointed === door) return;
  pointed = door;
  light();
}
function show(door) {
  open = door;
  for (const name of names) name.setAttribute('aria-expanded', name.dataset.door === open);
  for (const section of behind) section.hidden = (section.dataset.door ?? null) !== open;
  light();
}

// Back from a guide should bring back the same choices, even without the page cache.
function choose(door) {
  show(open === door ? null : door);
  history.replaceState({ ...history.state, door: open }, '');
  const section = $('.behind section:not([hidden])');
  if (section.getBoundingClientRect().top > innerHeight - 100) section.scrollIntoView({ block: 'center' });
}

for (const name of names) {
  const { door } = name.dataset;
  name.addEventListener('pointerenter', (event) => { if (event.pointerType === 'mouse') point(door); });
  name.addEventListener('pointerleave', () => point(null));
  name.addEventListener('focus', () => point(door));
  name.addEventListener('blur', () => point(null));
  name.addEventListener('click', () => choose(door));
}
const under = ({ clientX, clientY }) => { const { left, top } = canvas.getBoundingClientRect(); return roomAt(clientX - left, clientY - top) ?? null; };
canvas.addEventListener('pointermove', (event) => {
  if (event.pointerType !== 'mouse') return;
  const door = under(event);
  canvas.style.cursor = door ? 'pointer' : '';
  point(door);
});
canvas.addEventListener('pointerleave', () => point(null));
canvas.addEventListener('click', (event) => { const door = under(event); if (door) choose(door); });

house.show(HOUSE, true);
show(names.some((name) => name.dataset.door === history.state?.door) ? history.state.door : null);
document.fonts?.ready.then(() => house.again());
addEventListener('resize', () => house.again());
