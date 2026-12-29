// page-whole.js -- how a live page gets into its frame.
//
// A remote dashboard frames a page at /p/<token>/ on its own host. The frame
// is credentialless and sandboxed, so it carries no cookie, and a proxy that
// demands a login (Cloudflare Access, oauth2-proxy) answers it with its login
// page, which no frame may show. So the dashboard first asks for the page's
// address the way the frame would, without cookies. The daemon marks each of
// its answers (stage_whole.go); an answer without the mark came from something
// in front of it. Then a page of files is fetched in one piece with the
// dashboard's own session, as JSON, and given to the same frame as srcdoc. A
// dev server's page cannot be, and the view says so.

import { useCallback, useEffect, useRef, useState } from 'preact/hooks';
import { pageFrameSrc } from './page-pane-model.js';

const MARK = 'X-Tclaude-Page';

// pageAddressAnswers asks for the frame's address without cookies: true when
// the daemon answered, and also when nothing did, which is not a login.
export async function pageAddressAnswers(src, fetchImpl, signal) {
  try {
    const response = await fetchImpl(src, { method: 'HEAD', credentials: 'omit', redirect: 'manual', cache: 'no-store', referrerPolicy: 'no-referrer', signal });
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
  return { html: body.html, path: typeof body.path === 'string' ? body.path : '/', left: Array.isArray(body.left) ? body.left : [] };
}

// pageLinkPath resolves a link in a page in one piece to a path of that page,
// or '' for anything else: the link is the page's word, so another host, or an
// address that is not a path, goes nowhere.
export function pageLinkPath(href, at) {
  try {
    const base = 'http://page.invalid';
    const u = new URL(String(href), base + (String(at || '').startsWith('/') ? at : '/'));
    return u.origin === base ? decodeURIComponent(u.pathname) : '';
  } catch {
    return '';
  }
}

const WHY = {
  missing: 'not found', too_big: 'over 8 MB', limit: 'the page is over its limit of 24 MB or 400 files',
  module: 'a script imports it', frame: 'a frame in the page', asked: 'a script asked for it later',
};

// wholePageNote is the sentence on what a page in one piece lacks, or ''.
export function wholePageNote(left, max = 4) {
  if (!left?.length) return '';
  const said = left.slice(0, max).map((f) => `${f.path} (${WHY[f.why] || 'left out'})`).join(', ');
  const more = left.length > max ? `, and ${left.length - max} more` : '';
  return `Missing here, because a login in front of the dashboard makes the page come in one piece: ${said}${more}.`;
}

export const WHOLE_RULE = 'Sent in one piece, because something in front of the dashboard asks for a login: what its scripts ask for later does not load.';

// usePageContent says what the frame shows:
//   { mode: 'src', src }                      the page's address, as ever
//   { mode: 'wait' }                          not known yet
//   { mode: 'whole', html, path, left, n }    the page in one piece; n is its load
//   { mode: 'dev' } | { mode: 'error', message }
// reloads changes when the page should load again. go(href) follows a link of
// a page in one piece, blocked(url) notes an address its policy refused.
export function usePageContent(page, reloads, { fetchImpl = (...args) => globalThis.fetch(...args) } = {}) {
  const src = pageFrameSrc(page);
  const remote = !!src && !page?.origin;
  const id = page?.id || '';
  const kind = page?.kind || '';
  const [state, setState] = useState({ src: '', mode: 'wait' });
  const [target, setTarget] = useState({ src: '', path: '' });
  const known = useRef({ src: '', direct: false });
  const loads = useRef(0);
  const fetchRef = useRef(fetchImpl);
  fetchRef.current = fetchImpl;
  const path = target.src === src ? target.path : '';
  useEffect(() => {
    if (!remote || (known.current.src === src && known.current.direct)) return undefined;
    const abort = new AbortController();
    const set = (next) => { if (!abort.signal.aborted) setState({ src, ...next }); };
    const call = (...args) => fetchRef.current(...args);
    (async () => {
      const direct = await pageAddressAnswers(src, call, abort.signal);
      if (abort.signal.aborted) return;
      known.current = { src, direct };
      if (direct) { set({ mode: 'src' }); return; }
      if (kind !== 'static') { set({ mode: 'dev' }); return; }
      try {
        const whole = await fetchWholePage(id, path, call, abort.signal);
        loads.current += 1;
        set({ mode: 'whole', ...whole, n: loads.current });
      } catch (cause) {
        set({ mode: 'error', message: String(cause?.message || cause) });
      }
    })();
    return () => abort.abort();
  }, [remote, src, id, kind, path, reloads]);
  const at = state.path;
  const go = useCallback((href) => {
    const next = pageLinkPath(href, at);
    if (next) setTarget({ src, path: next });
  }, [src, at]);
  const blocked = useCallback((url) => setState((s) => {
    if (s.mode !== 'whole') return s;
    let name = url;
    try { name = new URL(url).pathname; } catch { /* as it came */ }
    if (s.left.length >= 60 || s.left.some((f) => f.path === name)) return s;
    return { ...s, left: [...s.left, { path: name, why: 'asked' }] };
  }), []);
  if (!remote) return { mode: 'src', src, go, blocked };
  return state.src === src ? { ...state, src, go, blocked } : { mode: 'wait', src, go, blocked };
}
