// page-whole.js -- how a live page gets into its frame.
//
// A remote dashboard frames a page at /p/<token>/ on its own host. The frame
// is credentialless and sandboxed, so it carries no cookie, and a proxy that
// demands a login (Cloudflare Access, oauth2-proxy) answers it with its login
// page, which no frame may show. So the dashboard first asks for the page's
// address the way the frame would, without cookies. The daemon itself answers
// that question, with a mark (stage_whole.go); an answer without the mark came
// from something in front of it. Then a page of files is fetched in one piece
// with the dashboard's own session, as JSON, and given to the same frame as
// srcdoc. A dev server's page cannot be, and the view says so.

import { useCallback, useEffect, useRef, useState } from 'preact/hooks';
import { pageFrameSrc } from './page-pane-model.js';

const MARK = 'X-Tclaude-Page';

// pageAddressAnswers asks for the frame's address without cookies: true when
// the daemon answered, and also when nothing did, which is not a login.
export async function pageAddressAnswers(src, fetchImpl, signal) {
  try {
    const response = await fetchImpl(src, { method: 'HEAD', headers: { [MARK]: '1' }, credentials: 'omit', redirect: 'manual', cache: 'no-store', referrerPolicy: 'no-referrer', signal });
    return response.headers?.get?.(MARK) === '1';
  } catch {
    return true;
  }
}

export const PAGE_LOGIN_ENDED = 'Your login has ended. Reload the dashboard to log in again.';

// fetchWholePage gets a page of files in one piece. It throws an Error whose
// message is for the operator.
export async function fetchWholePage(id, path, fetchImpl, signal) {
  const query = path ? `?path=${encodeURIComponent(path)}` : '';
  const response = await fetchImpl(`/api/pages/${encodeURIComponent(id)}/whole${query}`, { credentials: 'same-origin', redirect: 'manual', cache: 'no-store', signal });
  if (response.type === 'opaqueredirect' || response.status === 401 || response.headers?.get?.('X-Tclaude-Login-Required') || (response.status >= 300 && response.status < 400)) throw new Error(PAGE_LOGIN_ENDED);
  let body = null;
  try { body = await response.json(); } catch { /* not the daemon's answer */ }
  if (!response.ok) throw new Error(body?.error?.message || body?.message || body?.error || `The page could not be fetched (${response.status}).`);
  if (typeof body?.html !== 'string') throw new Error(PAGE_LOGIN_ENDED);
  return { html: body.html, path: typeof body.path === 'string' ? body.path : '/', hash: typeof body.hash === 'string' ? body.hash : '', left: Array.isArray(body.left) ? body.left : [] };
}

// The host that stands for the page in its own addresses (stage_whole.go).
const PAGE_HOST = 'https://page.invalid';

// pageLinkPath resolves a link in a page in one piece to a path of that page
// and a #hash, or null for anything else: the link is the page's word, so
// another host, or an address that is not a path, goes nowhere.
export function pageLinkPath(href, at) {
  try {
    const encoded = String(at || '/').split('/').map(encodeURIComponent).join('/');
    const u = new URL(String(href), PAGE_HOST + (encoded.startsWith('/') ? encoded : '/'));
    return u.origin === PAGE_HOST ? { path: decodeURIComponent(u.pathname), hash: u.hash } : null;
  } catch {
    return null;
  }
}

// blockedName names an address the page's policy refused: a path of the page
// (it begins with a slash), or another host with its path.
export function blockedName(url) {
  try {
    const u = new URL(url);
    return u.host === new URL(PAGE_HOST).host ? u.pathname : u.host + u.pathname;
  } catch {
    return String(url);
  }
}

const WHY = {
  missing: 'not found', too_big: 'over 8 MB', limit: 'the page is over its limit of 24 MB or 400 files',
  module: 'a script imports it', frame: 'a frame in the page', onward: 'the page goes on to it by itself', asked: 'asked for by its address',
};

// wholePageNote says what a page in one piece lacks and why, or ''. What a
// script of its own tried to fetch gets a sentence with what helps.
export function wholePageNote(left, max = 4) {
  const some = (list, name) => list.slice(0, max).map(name).join(', ') + (list.length > max ? `, and ${list.length - max} more` : '');
  const fetched = (left || []).filter((f) => f.why === 'fetched');
  const files = (left || []).filter((f) => f.why !== 'fetched');
  const said = [];
  if (fetched.length) {
    const own = fetched.filter((f) => f.path.startsWith('/'));
    const others = fetched.filter((f) => !f.path.startsWith('/'));
    // Another website is out of reach over a VPN too.
    const tried = [
      own.length ? `load ${some(own, (f) => f.path)}` : '',
      others.length ? `reach ${some(others, (f) => f.path)}` : '',
    ].filter(Boolean).join(' and to ');
    said.push(`The page tried to ${tried}, and that was blocked. Behind a login, a page can’t fetch anything itself, so that it can’t act as you. Ask the agent to put the data into the page${others.length ? '' : ', or open the dashboard over a VPN or on the machine itself'}.`);
  }
  if (files.length) said.push(`This page came in one piece. Not in it: ${some(files, (f) => `${f.path} (${WHY[f.why] || 'left out'})`)}.`);
  return said.join(' ');
}

// refusedNote says what the policy of a page at its own address refused. On
// its remote path a page's /file is one at the top of the dashboard's address
// (why 'top'): the agent may well serve it, but not there.
export function refusedNote(refused, max = 4) {
  const some = (list) => list.slice(0, max).map((f) => f.path).join(', ') + (list.length > max ? `, and ${list.length - max} more` : '');
  const top = (refused || []).filter((f) => f.why === 'top');
  const others = (refused || []).filter((f) => f.why !== 'top');
  const said = [];
  if (top.length) said.push(`The page asked for ${some(top)} at the top of the dashboard’s address, and that was blocked: here the page has a path of its own. Ask the agent to use addresses relative to the page, or to start its dev server with the --base that tclaude printed.`);
  if (others.length) said.push(`The page tried to load ${some(others)}, and that was blocked. A live page gets only what its agent serves with it, nothing from other addresses. Ask the agent to serve that along with the page.`);
  return said.join(' ');
}

export const WHOLE_RULE = 'Sent in one piece, because something in front of the dashboard asks for a login: what its scripts ask for later does not load.';

// usePageContent says what the frame shows:
//   { mode: 'src', src }                      the page's address, as ever
//   { mode: 'wait' }                          not known yet
//   { mode: 'whole', html, path, left, n }    the page in one piece; n is its load,
//                                             hash where to scroll or '', said a link that failed
//   { mode: 'dev' } | { mode: 'error', message }
// When reloads changes the page loads again, from its start, as it does at its
// address. go(href) follows a link of a page in one piece, blocked(url) notes
// in refused what the page's policy refused, and fresh() begins that list anew
// for a new document.
export function usePageContent(page, reloads, { fetchImpl = (...args) => globalThis.fetch(...args) } = {}) {
  const src = pageFrameSrc(page);
  const remote = !!src && !page?.origin;
  const id = page?.id || '';
  const kind = page?.kind || '';
  const [state, setState] = useState({ src: '', mode: 'wait' });
  const [refused, setRefused] = useState([]); // what the policy of the document in the frame refused
  const known = useRef({ src: '', direct: false });
  const loads = useRef(0);
  const running = useRef(null); // the load under way: a later one ends it
  const reloading = useRef(false); // that load is a fresh one of the page, which no link may end
  const fetchRef = useRef(fetchImpl);
  fetchRef.current = fetchImpl;
  const begin = () => {
    running.current?.abort();
    running.current = new AbortController();
    return running.current.signal;
  };
  const call = (...args) => fetchRef.current(...args);
  useEffect(() => {
    if (!remote || (known.current.src === src && known.current.direct)) return undefined;
    const signal = begin();
    reloading.current = true;
    const set = (next) => {
      if (signal.aborted) return;
      reloading.current = false;
      setState({ src, ...next });
    };
    (async () => {
      const direct = await pageAddressAnswers(src, call, signal);
      if (signal.aborted) return;
      known.current = { src, direct };
      if (direct) { set({ mode: 'src' }); return; }
      if (kind !== 'static') { set({ mode: 'dev' }); return; }
      try {
        const whole = await fetchWholePage(id, '', call, signal);
        set({ mode: 'whole', ...whole, n: ++loads.current });
      } catch (cause) {
        set({ mode: 'error', message: String(cause?.message || cause) });
      }
    })();
    return () => running.current?.abort();
  }, [remote, src, id, kind, reloads]);
  const at = state.path;
  const go = useCallback(async (href) => {
    const to = pageLinkPath(href, at);
    if (!to || reloading.current) return;
    const signal = begin();
    try {
      const whole = await fetchWholePage(id, to.path, call, signal);
      if (!signal.aborted) setState({ src, mode: 'whole', ...whole, hash: whole.hash || to.hash, n: ++loads.current });
    } catch (cause) {
      // The page stays, and a line under it says why the link did not work.
      if (!signal.aborted) setState((s) => (s.mode === 'whole' ? { ...s, said: `${to.path}: ${String(cause?.message || cause).replace(/\.$/, '')}.` } : s));
    }
  }, [src, id, at]);
  const blocked = useCallback((url, fetched) => setRefused((list) => {
    let name = blockedName(url);
    let why = fetched ? 'fetched' : 'asked';
    const top = `${globalThis.window?.location?.host}/`;
    if (remote && name.startsWith(top)) { name = name.slice(top.length - 1); why = 'top'; }
    if (list.length >= 10 || list.some((f) => f.path === name)) return list;
    return [...list, { path: name, why }];
  }), [remote]);
  const fresh = useCallback(() => setRefused((list) => (list.length ? [] : list)), []);
  const more = { src, refused, go, blocked, fresh };
  if (!remote) return { mode: 'src', ...more };
  return state.src === src ? { ...state, ...more } : { mode: 'wait', ...more };
}
