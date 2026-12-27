// chat-tab-one-line.js -- a field for a post is one line, its buttons beside the text, for as
// long as the text fits there. Then the buttons go under it, and the text has the full width.
//
// It makes a canvas to measure text with, which is never put into the page.
// dashboard-imperative-boundary: browser-io

import { useEffect, useLayoutEffect, useRef, useState } from 'preact/hooks';

// How much room must be left for it to be one line again: else it would go to and fro at the border.
const SPARE = 40;
// What the buttons take, until that was seen.
const TAKEN = 190;

// textWidth is how wide the text in a field is, Infinity when it has more than one line.
function textWidth(field, text) {
  const lines = field.querySelectorAll('.cm-line');
  if (!lines.length) {
    const plain = field.querySelector('textarea');
    const pen = plain?.ownerDocument.createElement('canvas').getContext?.('2d');
    if (!pen) return 0;
    pen.font = globalThis.getComputedStyle(plain).font;
    return pen.measureText(text).width;
  }
  if (lines.length > 1) return Infinity;
  const range = lines[0].ownerDocument.createRange();
  range.selectNodeContents(lines[0]);
  const { height, right } = range.getBoundingClientRect();
  const { lineHeight } = globalThis.getComputedStyle(lines[0]);
  return height > parseFloat(lineHeight) * 1.6 ? Infinity : right - lines[0].getBoundingClientRect().left;
}

// useOneLine says whether the field in the box (root) is one line. under: something else needs
// the buttons under the text. While a post is sent (busy) it stays as it is.
export function useOneLine({ root, text, under, busy, off = false }) {
  const [wide, setWide] = useState(false);
  const last = useRef(true);
  const oneLine = busy ? last.current : !off && !under && !text.includes('\n') && (!text || !wide);
  last.current = oneLine;
  const taken = useRef(TAKEN);
  const measure = useRef(null);
  measure.current = () => {
    const field = root.current?.querySelector('.chat-textarea');
    // Out of sight, it is measured when it is shown.
    if (off || busy || !field?.clientWidth) return;
    if (oneLine) taken.current = root.current.clientWidth - field.clientWidth;
    // The text has 2px at each side, and the cursor stands after it.
    const room = root.current.clientWidth - taken.current - 6;
    setWide(!!text && (text.includes('\n') || textWidth(field, text) > (wide ? room - SPARE : room)));
  };
  useLayoutEffect(() => measure.current(), [text, oneLine, busy, off]);
  useEffect(() => {
    if (off || !globalThis.ResizeObserver) return undefined;
    const observer = new globalThis.ResizeObserver(() => measure.current());
    observer.observe(root.current);
    return () => observer.disconnect();
  }, [off]);
  return oneLine;
}
