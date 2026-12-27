// What the dashboard does when its last open terminal or drawing board tab closes. An
// empty Terminals tab has nothing to act on, so by default the operator is moved
// to Groups, or to Chat if that was in view later; config dashboard.stay_on_terminals_after_last_close keeps them put.
// The dashboard snapshot refreshes the setting each poll (refresh.js).
//
// This is an in-page tab switch through the nav anchor — the same route a
// click takes, so history and per-tab side effects stay owned by
// nav-history.js — not a browser navigation, so nothing can block it. It takes
// the place of the empty tab's history entry, which Back would else lead to.

import { effect } from '@preact/signals';
import { navTabShown } from './nav-tab-visibility.js';

const GROUPS = 'groups';
const CHAT = 'chat';
const LAST_KEY = 'tclaude.dash.last-of-groups-and-chat';

let stay = false;
let last = '';

const read = () => { try { return globalThis.sessionStorage?.getItem(LAST_KEY) || ''; } catch { return ''; } };

// followGroupsAndChat notes which of the two was in view last, for this browser tab also over a
// reload. The router calls it once the first tab is open: until then activeTab says Groups
// whatever the address is.
export function followGroupsAndChat(activeTab) {
  return effect(() => {
    if (activeTab.value !== GROUPS && activeTab.value !== CHAT) return;
    last = activeTab.value;
    try { globalThis.sessionStorage?.setItem(LAST_KEY, last); } catch { /* it holds until a reload */ }
  });
}

export function setStayOnTerminalsAfterLastClose(value) {
  stay = !!value;
}

// leaveTerminalsAfterLastClose only acts while the Terminals tab is showing:
// a terminal closed from elsewhere (an agent hidden from the Groups tab) must
// never pull the operator off the tab they are on, and the URL there already
// names that tab. `stayHere` keeps the operator put whatever config says, for a
// drawing board that moved to the overlay and is still being worked on.
export function leaveTerminalsAfterLastClose({ stayHere = false, documentRef = globalThis.document } = {}) {
  if (!documentRef?.getElementById('tab-terminals')?.classList.contains('active')) return false;
  // The current history entry may still name the tab that just closed, and a
  // deep link reopens it, on a reload as much as on Back. Correct it to the bare
  // tab whether or not the operator stays, so neither brings it back.
  documentRef.dispatchEvent(new CustomEvent('tclaude:navigated', {
    detail: { location: { tab: 'terminals' }, correction: true },
  }));
  if (stay || stayHere) return false;
  const tab = (name) => documentRef.querySelector(`nav [data-tab="${name}"]`);
  const chat = (last || read()) === CHAT ? tab(CHAT) : null;
  const to = chat && navTabShown(chat) ? chat : tab(GROUPS);
  if (!to) return false;
  documentRef.dispatchEvent(new CustomEvent('tclaude:replace-navigation', { detail: { go: () => to.click() } }));
  // Without a router nobody took it.
  if (!to.classList.contains('active')) to.click();
  to.focus();
  return true;
}
