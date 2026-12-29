// chat-tab-post-click.js -- a click anywhere on a post of the channel opens its thread
// (chat.click_opens_thread), as its Thread button or the bubble with its replies does, and one
// on a row of Waiting for you as its Open button.
// For the mouse: the keyboard and a screen reader have those.

import { useEffect, useMemo, useRef } from 'preact/hooks';

// What has a click of its own inside a post, the phone's taps too. A miss beside Start
// opens no thread.
export const CONTROLS = '[data-card-click], .chat-waking, .chat-cover, .chat-offer, .chat-cannot, .chat-choices, .chat-ended, .chat-proposed, .chat-proposed-bare, .chat-reactions, .chat-textarea, a, button, input, textarea, summary, audio, video, [role="dialog"]';
const KEEPS = `${CONTROLS}, label, select, details, .chat-post-tools, .chat-file, .file-link`;
// What a press elsewhere closes, a file's viewer too. That press is for closing it.
const OPEN = '.chat-card, .chat-post-menu, .chat-emoji-popover, .chat-head .gr-add-menu, .modal-overlay.show';
// The same for a popover of the page around the chat. One that comes with the pointer goes with it.
const POPOVERS = '.ui-popover:is([role="dialog"], [role="group"]):not(.ci-panel, .activity-hover-panel)';
// A mouse that moved further was marking text. A finger moves with any tap.
const MOVED_PX = 5;

const SECOND = ['mousedown', 'mouseup', 'click', 'dblclick'];

const isOpen = () => !!globalThis.document.querySelector(OPEN) || [...globalThis.document.querySelectorAll(POPOVERS)].some((one) => one.checkVisibility?.() ?? true);
// What is being changed or written in a line of its own, in the thread that is open too, would be lost.
const isWriting = () => !!globalThis.document.querySelector('.chat-edit') || [...globalThis.document.querySelectorAll('.chat-words-line input')].some((one) => one.value.trim());
const marked = () => !!globalThis.getSelection?.()?.toString();
const ROWS = '.chat-channel-pane .chat-post, .chat-waiting-row';
const opener = (row) => (row.matches('.chat-post-open') ? null : row.querySelector('.chat-thread-chip, .chat-post-reply, .chat-waiting-open'));

// usePostClicks gives the handler for a click in what holds the posts or rows.
export function usePostClicks(on) {
  const latest = useRef(on);
  latest.current = on;
  const clicks = useMemo(() => {
    let press = null;
    let opened = false; // by the click before
    return {
      // Before the document hears of it, and closes what is open.
      onPress: (event) => {
        press = { x: event.clientX, y: event.clientY, finger: event.pointerType === 'touch', taken: marked() || isOpen() };
      },
      // The channel gets narrower as the thread opens: what is under the mouse at the second
      // click of a double-click is something else, maybe a button.
      onSecond: (event) => {
        if (event.detail > 1 && opened) { event.preventDefault(); event.stopImmediatePropagation(); } else if (event.type === 'mousedown') opened = false;
      },
      onClick: (event) => {
        const { x, y, finger, taken } = press || {};
        press = null;
        if (!latest.current || taken || event.defaultPrevented || event.button || event.detail > 1) return;
        if (event.ctrlKey || event.metaKey || event.shiftKey || event.altKey || event.target.closest(KEEPS)) return;
        if (!finger && (Math.abs(event.clientX - x) > MOVED_PX || Math.abs(event.clientY - y) > MOVED_PX)) return;
        const row = event.target.closest(ROWS);
        if (!row || !opener(row) || marked() || isWriting()) return;
        opened = true;
        opener(row).click();
      },
    };
  }, []);
  useEffect(() => {
    if (!on) return undefined;
    globalThis.window.addEventListener('pointerdown', clicks.onPress, true);
    for (const type of SECOND) globalThis.window.addEventListener(type, clicks.onSecond, true);
    return () => {
      globalThis.window.removeEventListener('pointerdown', clicks.onPress, true);
      for (const type of SECOND) globalThis.window.removeEventListener(type, clicks.onSecond, true);
    };
  }, [on]);
  return clicks.onClick;
}
