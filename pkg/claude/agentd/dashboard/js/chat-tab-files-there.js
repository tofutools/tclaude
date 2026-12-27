// chat-tab-files-there.js -- a file of a post on a linked machine. Each load asks that machine, and
// crosses to here the first time, so nothing is loaded before somebody sees it.
//
//   PictureThere   loads in view, up to a size by itself and above that on a click
//   ButtonsThere   View and Download ask first, so that a refusal is a sentence and not a broken file

import { h } from 'preact';
import { useEffect, useRef, useState } from 'preact/hooks';
import htm from 'htm';
import { formatAttachmentSize } from './attachment-files.js';
import { Button } from './ui-components.js';

const html = htm.bind(h);

const MB = 1024 * 1024;
const BY_ITSELF = 10 * MB;
const BY_ITSELF_PHONE = 2 * MB; // it may be on mobile data
const SHOWS_PROGRESS = 2 * MB;
const PROGRESS_MS = 1000;
const AT_ONCE = 3; // a browser has some six connections to a host, and the rest of the page needs them

export const isThere = (post) => String(post?.id || '').includes('@');
const byItself = () => (globalThis.document?.documentElement?.dataset?.layout === 'phone' ? BY_ITSELF_PHONE : BY_ITSELF);

// whyNot is what keeps a file from coming, '' when it comes. It asks for the first byte alone.
export async function whyNot(url, fetchImpl = fetch) {
  try {
    const answer = await fetchImpl(url, { credentials: 'same-origin', headers: { Range: 'bytes=0-0' } });
    // A machine without the file yet sends it as it arrives: that is a yes, and not waited for.
    if (answer.ok) { void answer.body?.cancel?.().catch(() => {}); return ''; }
    const { error } = await answer.json().catch(() => ({}));
    return error || 'The file does not come.';
  } catch {
    return 'tclaude does not answer.';
  }
}

// useSeen is whether the element has been in view while the tab was in front.
function useSeen(box) {
  const [seen, setSeen] = useState(false);
  useEffect(() => {
    if (seen || !box.current) return undefined;
    let inView = !globalThis.IntersectionObserver;
    const look = () => { if (inView && globalThis.document.visibilityState !== 'hidden') setSeen(true); };
    const watch = inView ? null : new IntersectionObserver((entries) => { inView = entries.at(-1).isIntersecting; look(); }, { rootMargin: '100px' });
    watch?.observe(box.current);
    globalThis.document.addEventListener('visibilitychange', look);
    look();
    return () => { watch?.disconnect(); globalThis.document.removeEventListener('visibilitychange', look); };
  }, [seen]);
  return seen;
}

let loading = 0;
const waiting = [];

// useTurn is whether a picture that wants to load may. The one that was seen or clicked last is next.
function useTurn(wants) {
  const [may, setMay] = useState(false);
  useEffect(() => {
    if (!wants) return undefined;
    let has = false;
    const go = () => { has = true; loading += 1; setMay(true); };
    if (loading < AT_ONCE) go(); else waiting.push(go);
    return () => {
      setMay(false);
      if (!has) { waiting.splice(waiting.indexOf(go), 1); return; }
      loading -= 1;
      waiting.pop()?.();
    };
  }, [wants]);
  return may;
}

// useProgress is how much of a large file is here, while it comes.
function useProgress(file, on) {
  const [have, setHave] = useState(0);
  useEffect(() => {
    if (!on || file.size_bytes < SHOWS_PROGRESS) return undefined;
    let live = true;
    let timer = 0;
    const ask = async () => {
      try {
        const answer = await (await fetch(`${file.url}?state=1`, { credentials: 'same-origin' })).json();
        if (live && answer.state === 'fetching') setHave(answer.have_bytes || 0);
      } catch { /* the picture itself says what is wrong */ }
      if (live) timer = setTimeout(ask, PROGRESS_MS);
    };
    timer = setTimeout(ask, PROGRESS_MS);
    return () => { live = false; clearTimeout(timer); };
  }, [on]);
  return have;
}

// cameWhole is whether the whole file is on this machine.
async function cameWhole(url) {
  try { return (await (await fetch(`${url}?state=1`, { credentials: 'same-origin' })).json()).state === 'here'; } catch { return false; }
}

// Until it is here, the picture's place is as large as the picture is going to be (chat-tab.css).
export const placeOf = ({ width, height }) => {
  if (!(width > 0 && height > 0)) return null;
  return { width: `${Math.max(40, Math.round(width * Math.min(1, 200 / height)))}px`, aspectRatio: `${width} / ${height}` };
};

// alone: a picture beside others is a tile, which has its size already.
// onBroken: it came, and is no picture that a browser shows.
export function PictureThere({ file, alone, onView, onBroken }) {
  const box = useRef(null);
  const seen = useSeen(box);
  const [asked, setAsked] = useState(false);
  const [turn, setTurn] = useState(0);
  const [here, setHere] = useState(false);
  const [why, setWhy] = useState('');
  const small = file.size_bytes <= byItself();
  const again = useRef(false);
  const wants = (asked || (seen && small)) && !here && !why;
  const loads = useTurn(wants) && wants;
  const have = useProgress(file, loads);
  const size = formatAttachmentSize(file.size_bytes);
  const failed = async () => {
    const reason = await whyNot(file.url) || (await cameWhole(file.url) ? '' : 'It did not come whole.');
    if (reason) { setWhy(reason); return; }
    // It is here. The line to the browser can have broken, so it is no picture only the second time.
    if (again.current) { onBroken(); return; }
    again.current = true;
    setTurn((now) => now + 1);
  };
  const click = () => {
    if (here) onView(file);
    else { setWhy(''); setAsked(true); }
  };
  const says = why ? `${why} Try again?` : !asked && !small ? `Load, ${size}` : have ? `${formatAttachmentSize(have)} of ${size}` : 'Loading…';
  return html`<button data-ui-exempt type="button" ref=${box} class=${`chat-picture chat-picture-there${here ? '' : ' chat-picture-waits'}${why ? ' chat-picture-why' : ''}`} title=${file.filename}
    style=${here || why || !alone ? null : placeOf(file)} aria-label=${here ? `View ${file.filename}` : `${file.filename}: ${says}`} onClick=${click}>
    ${(loads || here) && html`<img key=${turn} src=${file.url} alt="" hidden=${!here} onLoad=${() => setHere(true)} onError=${failed} />`}
    ${!here && html`<span class="chat-picture-says" aria-hidden="true">${says}</span>`}
  </button>`;
}

export function ButtonsThere({ file, onView }) {
  const [asking, setAsking] = useState('');
  const [why, setWhy] = useState('');
  const first = (what, then) => async () => {
    setAsking(what);
    setWhy('');
    const reason = await whyNot(file.url);
    setAsking('');
    setWhy(reason);
    if (!reason) then(file);
  };
  const button = (what, then) => html`<${Button} size="sm" busy=${asking === what} disabled=${!!asking} onClick=${first(what, then)}>${asking === what ? 'Asking…' : what}<//>`;
  return html`${onView && button('View', onView)}${button('Download', save)}${why && html`<small class="chat-file-why" role="status">${why}</small>`}`;
}

// dashboard-imperative-boundary: browser-io
// The link lives for the one click that hands the file to the browser.
function save(file) {
  const link = Object.assign(document.createElement('a'), { href: file.url, download: file.filename });
  document.body.append(link);
  link.click();
  link.remove();
}
