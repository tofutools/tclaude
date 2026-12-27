// page-marks.js -- what the whole page looks different for, as attributes on <html>: the
// tab that is open (data-open-tab) and what usePageMark sets. The style sheets ask these.
// A rule such as body:has(#tab-chat.active) would make the browser style the page again
// for every element that is put in or taken out anywhere; jstest/page-marks.test.mjs
// keeps them out.

import { useLayoutEffect } from 'preact/hooks';
import { dashboardState } from './snapshot-store.js';

// showTab opens a tab: its button, its section and the mark. It answers whether another
// one was open.
export function showTab(name, document = globalThis.document) {
  for (const button of document.querySelectorAll('nav [data-tab]')) button.classList.toggle('active', button.dataset.tab === name);
  for (const section of document.querySelectorAll('main section')) section.classList.toggle('active', section.id === `tab-${name}`);
  document.documentElement.setAttribute('data-open-tab', name);
  return dashboardState.setActiveTab(name);
}

const held = new Map(); // mark -> how many hold it

// markPage puts data-<mark> on the page until the answer is called; several can hold one.
export function markPage(mark, page = globalThis.document.documentElement) {
  held.set(mark, (held.get(mark) || 0) + 1);
  page.setAttribute(`data-${mark}`, '');
  return () => {
    held.set(mark, held.get(mark) - 1);
    if (!held.get(mark)) page.removeAttribute(`data-${mark}`);
  };
}

export function usePageMark(mark, on) {
  useLayoutEffect(() => (on ? markPage(mark) : undefined), [mark, !!on]);
}
