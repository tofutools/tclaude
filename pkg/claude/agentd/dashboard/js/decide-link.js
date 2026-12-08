// decide-link.js -- /?decide=ID, the link a decision's push opens.
//
// The router rewrites the address to its canonical path at start-up and drops
// query params it does not know, so dashboard.js captures the id before that
// (captureDecideLink) and the companion or the phone's Now takes it once the
// decision can be looked up (takeDecideLink).

let captured = null;

// decideLinkID is the decision /?decide=ID names, 0 for none.
export function decideLinkID(win) {
  try {
    const n = Number(new URLSearchParams(win.location.search).get('decide'));
    return Number.isInteger(n) && n > 0 ? n : 0;
  } catch {
    return 0;
  }
}

// captureDecideLink keeps the address's decision for takeDecideLink.
export function captureDecideLink(win = globalThis.window) {
  captured = decideLinkID(win);
}

// takeDecideLink is the decision the page was opened on, once: the captured
// one, or the address's when nothing was captured. It takes ?decide off the
// address too, so a reload does not open the form again.
export function takeDecideLink(win = globalThis.window) {
  const id = captured === null ? decideLinkID(win) : captured;
  captured = 0;
  clearDecideLink(win);
  return id;
}

function clearDecideLink(win) {
  try {
    const url = new URL(win.location.href);
    if (!url.searchParams.has('decide')) return;
    url.searchParams.delete('decide');
    win.history.replaceState(win.history.state, '', `${url.pathname}${url.search}${url.hash}`);
  } catch { /* the address keeps it; the form opened all the same */ }
}
