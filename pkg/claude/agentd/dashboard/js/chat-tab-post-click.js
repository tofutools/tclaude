// chat-tab-post-click.js -- a click anywhere on a post of the channel opens its thread
// (chat.click_opens_thread), as its Thread button or the line with its replies does.
// For the mouse: the keyboard and a screen reader have those two.

import { useEffect, useMemo, useRef } from 'preact/hooks';

// What has a click of its own inside a post, the phone's taps too. A miss beside Start
// opens no thread.
export const CONTROLS = '[data-card-click], .chat-offer, .chat-choices, .chat-proposed, .chat-reactions, .chat-textarea, a, button, input, textarea, summary, audio, video, [role="dialog"]';
const KEEPS = `${CONTROLS}, label, select, details, .chat-post-tools, .chat-file, .file-link`;
// What a press elsewhere closes, a file's viewer too. That press is for closing it.
const OPEN = '.chat-card, .chat-post-menu, .chat-emoji-popover, .chat-head .gr-add-menu, .modal-overlay.show';
// So long a second press can come: a double-click marks a word.
export const SECOND_CLICK_MS = 200;
// A mouse that moved further was marking text.
const MOVED_PX = 5;

const marked = () => !!globalThis.getSelection?.()?.toString();
const opener = (row) => (row.matches('.chat-post-open') ? null : row.querySelector('.chat-thread-chip, .chat-post-reply'));

// usePostClicks gives the handler for a click in what holds all of the chat.
export function usePostClicks(on) {
  const latest = useRef(on);
  latest.current = on;
  const clicks = useMemo(() => {
    let press = null;
    let timer = null;
    const forget = () => { clearTimeout(timer); timer = null; };
    return {
      forget,
      // Before the document hears of it, and closes what is open.
      onPress: (event) => {
        forget();
        press = { x: event.clientX, y: event.clientY, taken: marked() || !!globalThis.document.querySelector(OPEN) };
      },
      onClick: (event) => {
        const { x, y, taken } = press || {};
        press = null;
        if (!latest.current || taken || event.defaultPrevented || event.button || event.detail > 1) return;
        if (event.ctrlKey || event.metaKey || event.shiftKey || event.altKey || event.target.closest(KEEPS)) return;
        if (Math.abs(event.clientX - x) > MOVED_PX || Math.abs(event.clientY - y) > MOVED_PX) return;
        const row = event.target.closest('.chat-channel-pane .chat-post');
        if (!row || !opener(row)) return;
        forget();
        timer = setTimeout(() => {
          // What is being changed, in the thread that is open too, would be lost.
          if (latest.current && row.isConnected && !marked() && !globalThis.document.querySelector('.chat-edit')) opener(row)?.click();
        }, SECOND_CLICK_MS);
      },
    };
  }, []);
  useEffect(() => {
    if (!on) return undefined;
    globalThis.window.addEventListener('pointerdown', clicks.onPress, true);
    globalThis.window.addEventListener('keydown', clicks.forget, true);
    return () => {
      globalThis.window.removeEventListener('pointerdown', clicks.onPress, true);
      globalThis.window.removeEventListener('keydown', clicks.forget, true);
      clicks.forget();
    };
  }, [on]);
  return clicks.onClick;
}
