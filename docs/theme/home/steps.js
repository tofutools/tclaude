// steps.js -- goes through the story step by step: two buttons, arrow and page keys, and the list at
// the right. Each glides to where a step stands best. One can scroll at any time.

import { $, $$, clamp, still } from '../house/base.js';
import { CLOSER, NIGHT, pins, steps } from './state.js';

// Where in a step it stops, as parts of its height.
const STOPS = { 0: [0], [CLOSER]: [.09, .35, .65], [NIGHT]: [0] };
const stopsOf = (i) => STOPS[i] || [.2];
const topOf = (element) => element.getBoundingClientRect().top + scrollY;
const end = $('#end');
const allStops = () => [...steps.flatMap((step, i) => stopsOf(i).map((part) => topOf(step) + step.offsetHeight * part)), topOf(end)];

let glide = null; // the one that goes on: { to }

function glideTo(to, fromList = false) {
  to = clamp(to, 0, document.documentElement.scrollHeight - innerHeight);
  if (still) { scrollTo({ top: to, behavior: 'instant' }); return; }
  const from = scrollY, pages = Math.abs(to - from) / innerHeight;
  // Into a screen and out again is the longest way. From the list it is often past several steps,
  // where a soft start would feel like a wait. So it does when one presses again on the way.
  const top = topOf(steps[CLOSER]), height = steps[CLOSER].offsetHeight;
  const intoScreen = !fromList && Math.min(from, to) < top + height * .65 && Math.max(from, to) > top + height * .5;
  const takes = intoScreen ? 1850 : fromList ? clamp(700 + pages * 200, 800, 1500) : clamp(540 + pages * 240, 600, 1300);
  const ease = fromList || glide ? (p) => 1 - (1 - p) ** 3 : (p) => p * p * (3 - 2 * p);
  const mine = glide = { to };
  let began = 0;
  const move = (time) => {
    if (glide !== mine) return;
    began ||= time - 16;
    const part = Math.min(1, (time - began) / takes);
    scrollTo({ top: from + (to - from) * ease(part), behavior: 'instant' });
    if (part < 1) requestAnimationFrame(move); else glide = null;
  };
  requestAnimationFrame(move);
}

// go goes one step on (1) or back (-1), counted from where it glides to. It answers whether there is one.
function go(direction) {
  const from = glide ? glide.to : scrollY, near = innerHeight * .06, stops = allStops();
  const to = direction > 0 ? stops.find((stop) => stop > from + near) : stops.filter((stop) => stop < from - near).pop();
  if (to !== undefined) glideTo(to);
  return to !== undefined;
}

const arrow = (id, name, keys, path) => `<button type="button" id="${id}" aria-label="${name}" title="${name} (${keys})"><svg viewBox="0 0 24 24" aria-hidden="true"><path d="${path}"/></svg></button>`;
document.body.insertAdjacentHTML('beforeend', `
  <nav class="rail" aria-label="The story">${'<a><span></span><i></i></a>'.repeat(steps.length)}</nav>
  <nav class="steps-nav" aria-label="Steps of the story">${arrow('back', 'Back', '←, ↑ or Page Up', 'M15 5l-7 7 7 7')}${arrow('next', 'Next', '→, ↓ or Page Down', 'M9 5l7 7-7 7')}</nav>`);

$('#next').addEventListener('click', () => go(1));
$('#back').addEventListener('click', () => go(-1));
$$('.rail a').forEach((link, i) => {
  link.href = `#${steps[i].id}`;
  $('span', link).textContent = steps[i].dataset.name;
  link.setAttribute('aria-label', steps[i].dataset.name); // its text is there only while one points at the list
  link.addEventListener('click', (event) => { event.preventDefault(); glideTo(topOf(steps[i]) + steps[i].offsetHeight * stopsOf(i)[0], true); });
});
// With Tab one can come to a button in a step that is not in view.
pins.forEach((pin, i) => pin.addEventListener('focusin', () => {
  if (Number(pin.style.opacity) < .9) glideTo(topOf(steps[i]) + steps[i].offsetHeight * stopsOf(i)[0], true);
}));

const atBeginning = () => { $('#back').disabled = scrollY < innerHeight * .06; };
addEventListener('scroll', atBeginning, { passive: true });
atBeginning();

for (const name of ['wheel', 'touchmove']) addEventListener(name, () => { glide = null; }, { passive: true });

const KEYS = { ArrowRight: 1, ArrowDown: 1, PageDown: 1, ArrowLeft: -1, ArrowUp: -1, PageUp: -1 };
addEventListener('keydown', (event) => {
  const direction = KEYS[event.key];
  if (!direction) {
    if (!['Shift', 'Tab', 'Enter', ' '].includes(event.key)) glide = null; // it scrolls
    return;
  }
  const past = end.getBoundingClientRect().top < -innerHeight * .3; // there they scroll, as on any page
  if (past || event.altKey || event.ctrlKey || event.metaKey || event.target.closest?.('input, textarea')) return;
  if ((event.repeat && glide) || go(direction)) event.preventDefault(); // held down it goes one step at a time
});
