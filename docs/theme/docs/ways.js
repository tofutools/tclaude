// ways.js -- "Click it, Type it, Ask your Steward": one choice for all tasks on all pages.

import { $$ } from '../house/base.js';
import { keep, kept } from './kept.js';

const boxes = $$('.ways').map((box) => $$('[role=tab]', box));
const paneOf = (tab) => document.getElementById(tab.getAttribute('aria-controls'));

function choose(way) {
  for (const tabs of boxes) {
    const chosen = tabs.find((tab) => tab.dataset.way === way) ?? tabs[0];
    for (const tab of tabs) {
      tab.setAttribute('aria-selected', tab === chosen);
      tab.tabIndex = tab === chosen ? 0 : -1;
      if (tab === chosen) paneOf(tab).removeAttribute('hidden');
      else paneOf(tab).setAttribute('hidden', 'until-found'); // the browser's own search finds it
    }
  }
}

// The boxes above change their height too, but what one is looking at stays where it is.
function chooseAt(tab) {
  const before = tab.getBoundingClientRect().top;
  choose(tab.dataset.way);
  scrollBy({ top: tab.getBoundingClientRect().top - before, behavior: 'instant' });
  keep('way', tab.dataset.way);
}

for (const tabs of boxes) {
  tabs.forEach((tab, i) => {
    tab.addEventListener('click', () => chooseAt(tab));
    tab.addEventListener('keydown', ({ key }) => {
      const step = { ArrowRight: 1, ArrowLeft: -1 }[key];
      if (!step) return;
      const next = tabs.at((i + step) % tabs.length);
      chooseAt(next);
      next.focus({ preventScroll: true });
    });
    paneOf(tab).addEventListener('beforematch', () => chooseAt(tab));
  });
}
choose(kept('way')); // before one has chosen, each box shows its first
addEventListener('way', () => choose(kept('way'))); // the search leads to a command
