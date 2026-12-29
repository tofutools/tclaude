// beside.js -- the scenes of a guide. Where there is room, one house beside the text changes with the
// section one reads. Otherwise each scene is in the text and plays when one gets there.

import { $, $$, still } from '../house/base.js';
import { picture } from './house.js';
import { scenes } from './scenes.js';

const figures = $$('.scene'), besides = matchMedia('(min-width: 1180px)'); // as in docs.css
const sceneOf = (figure) => scenes[figure.dataset.scene];
document.documentElement.classList.add('has-scenes'); // the pictures make way

// ---- beside the text

const stage = $('.stage'), house = picture($('canvas', stage));
const headingOf = (figure) => { let e = figure; while (e && e.tagName !== 'H2') e = e.previousElementSibling; return e ?? figure; };
const starts = figures.map(headingOf);
let shown = null;

function follow() {
  if (!besides.matches) return;
  const figure = figures[Math.max(0, starts.findLastIndex((start) => start.getBoundingClientRect().top < innerHeight * .45))];
  if (figure === shown) return;
  house.show(sceneOf(figure), still || !shown);
  shown = figure;
  $('p', stage).textContent = $('figcaption', figure).textContent;
}
addEventListener('scroll', follow, { passive: true });
besides.addEventListener('change', () => { shown = null; follow(); });

// ---- in the text

const inText = figures.map((figure, i) => {
  const canvas = document.createElement('canvas');
  canvas.setAttribute('aria-hidden', 'true');
  figure.prepend(canvas);
  const own = picture(canvas, { scale: 64 });
  const play = () => {
    if (i && !still) own.show(sceneOf(figures[i - 1]), true);
    own.show(sceneOf(figure), still || !i);
  };
  if (i && !still) {
    const again = document.createElement('button');
    Object.assign(again, { type: 'button', className: 'again', textContent: 'Play again' });
    again.addEventListener('click', play);
    figure.append(again);
  }
  return { figure, own, play };
});
const seen = new IntersectionObserver((entries) => {
  for (const { target, isIntersecting } of entries) {
    if (!isIntersecting || besides.matches) continue;
    seen.unobserve(target);
    inText.find(({ figure }) => figure === target).play();
  }
}, { threshold: .6 });
for (const figure of figures) seen.observe(figure);

const again = () => { house.again(); for (const { own } of inText) own.again(); };
(document.fonts?.ready ?? Promise.resolve()).then(() => { follow(); again(); });
let width = innerWidth;
addEventListener('resize', () => { // on a phone the height changes while one scrolls
  if (innerWidth === width) return;
  width = innerWidth;
  again();
});
