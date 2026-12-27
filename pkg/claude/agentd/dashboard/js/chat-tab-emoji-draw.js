// chat-tab-emoji-draw.js -- emojis as pictures, for the picker on the desktop. Some fonts,
// such as that of Windows, have emojis that are dear to draw, and the browser draws them
// anew each time they come into view. Here each is drawn once and copied after that.

const SIZE = 21; // of the font, as .chat-emoji-row button in chat-tab.css
const BOX = 30; // wide and high enough for one emoji
const BUDGET = 8; // ms of drawing in a frame
const drawn = new Map(); // emoji -> its bitmap, in the look below
let look = '';

// canDraw says whether the browser makes bitmaps; without it the letters are shown.
export const canDraw = () => typeof globalThis.OffscreenCanvas?.prototype.transferToImageBitmap === 'function';

// A bitmap and not a canvas for each: to copy from a canvas takes the browser many times longer.
function draw(emoji, { fontFamily, color, ratio }) {
  const box = Math.ceil(BOX * ratio);
  const canvas = new globalThis.OffscreenCanvas(box, box);
  const pen = canvas.getContext('2d', { willReadFrequently: true }); // so not on the graphics card
  pen.font = `${SIZE * ratio}px ${fontFamily}`;
  pen.fillStyle = color;
  pen.textAlign = 'center';
  const { actualBoundingBoxAscent: up = 0, actualBoundingBoxDescent: down = 0 } = pen.measureText(emoji);
  pen.fillText(emoji, box / 2, (box + up - down) / 2);
  drawn.set(emoji, canvas.transferToImageBitmap());
}

// createPainter paints rows of `columns` emojis, `row` high, in the grid. It does so a few
// milliseconds at a time, so that dear ones never hold up the page: the rows in sight first,
// then the others, and those of ahead() while nothing else is to do.
export function createPainter({ grid, row, columns, now = () => performance.now(), frame = globalThis.requestAnimationFrame, idle = globalThis.requestIdleCallback }) {
  const { fontFamily, color } = globalThis.getComputedStyle(grid);
  const style = { fontFamily, color, ratio: Math.max(1, globalThis.devicePixelRatio || 1) };
  const width = Math.round(grid.clientWidth * style.ratio);
  const height = Math.round(row * style.ratio);
  let top = 0;
  const rows = new Map(); // canvas -> { emojis, y } still to paint
  let later = [];
  let asked = false;
  let stopped = false;
  if (look !== JSON.stringify(style)) { for (const one of drawn.values()) one.close(); drawn.clear(); look = JSON.stringify(style); }

  const copy = (canvas, emojis) => {
    // To set the size is dear, also to the same.
    if (canvas.width !== width) canvas.width = width;
    if (canvas.height !== height) canvas.height = height;
    const pen = canvas.getContext('2d');
    pen.clearRect(0, 0, width, height);
    emojis.forEach((emoji, column) => {
      const picture = drawn.get(emoji);
      if (picture) pen.drawImage(picture, Math.round((column + .5) * width / columns - picture.width / 2), Math.round((height - picture.height) / 2));
    });
  };
  // Those above what is in sight come after those below it.
  const next = () => {
    const far = ([, { y }]) => (y + row > top ? y - top : 1e6 + top - y);
    return [...rows].reduce((best, one) => (!best || far(one) < far(best) ? one : best), null);
  };
  const work = () => {
    asked = false;
    if (stopped) return;
    const until = now() + BUDGET;
    while (rows.size && now() < until) {
      const [canvas, { emojis }] = next();
      for (const emoji of emojis) if (!drawn.has(emoji) && now() < until) draw(emoji, style);
      copy(canvas, emojis);
      if (emojis.every((emoji) => drawn.has(emoji))) rows.delete(canvas);
    }
    if (rows.size) ask(frame); else aside();
  };
  const ask = (when) => { if (!asked) { asked = true; when(work); } };
  let resting = false;
  const aside = () => {
    if (!idle || resting || !later.length) return;
    resting = true;
    idle((deadline) => {
      resting = false;
      if (stopped || rows.size) return;
      do { const emoji = later.shift(); if (emoji && !drawn.has(emoji)) draw(emoji, style); } while (later.length && deadline.timeRemaining() > 5);
      aside();
    });
  };
  return {
    // at says how far down the list one is. The grid is not asked in the middle of a change.
    at(y) { top = y; },
    // paint shows emojis in a row's canvas, y down in the list. The answer forgets the row.
    // The canvas had another row's before, which must not stand over this one's buttons
    // while it waits for its turn.
    paint(canvas, emojis, y) {
      canvas.getContext('2d').clearRect(0, 0, canvas.width, canvas.height);
      rows.set(canvas, { emojis, y });
      ask(globalThis.queueMicrotask);
      return () => { rows.delete(canvas); };
    },
    ahead(emojis) { later = emojis.filter((emoji) => !drawn.has(emoji)); aside(); },
    stop() { stopped = true; },
  };
}
