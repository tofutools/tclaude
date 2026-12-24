// Images in web terminals (experimental, features.terminal_images).
//
// Claude Code sends pictures with the kitty graphics protocol: the PNG travels
// in an escape sequence (ESC _ G … ESC \) with an id, and the cells where it
// goes hold the placeholder character U+10EEEE. The cell's foreground colour
// is the image id; combining marks after the placeholder give the cell's row
// and column within the picture. xterm.js knows neither, so this module takes
// the sequences out of the output before xterm parses it, and paints over the
// placeholder cells. tmux moves those cells like any text, so scrolling and
// resizing need nothing more. Nothing is ever sent back to the program.
//
// Only what Claude Code uses is supported: PNG data in the stream, placed by
// placeholders. File paths, animations and direct placement are ignored.
// dashboard-imperative-boundary: platform-layout

const PLACEHOLDER = 0x10eeee;
const PLACEHOLDER_CHAR = '\u{10eeee}';
const PLACEHOLDER_CELL = /\u{10eeee}\p{M}*/gu;
const ESC = 0x1b;
// One escape sequence, one picture's data, and everything kept, in bytes (the
// first two base64). Over a limit the picture is dropped, never the text.
const MAX_SEQUENCE = 24 * 1024 * 1024;
const MAX_PICTURE = 24 * 1024 * 1024;
const MAX_PIXELS = 40e6;
const MAX_KEPT_PIXELS = 80e6;
const MAX_KEPT = 200;
// Pictures waiting to be decoded, one at a time.
const MAX_WAITING = 200;
const MAX_WAITING_SIZE = 64 * 1024 * 1024;
const MAX_CHUNKS = 20000;

// Kitty's row/column marks in order: code point (hex), "+n" for a run of n.
// https://sw.kovidgoyal.net/kitty/graphics-protocol/#unicode-placeholders
const MARKS = '305 30d+2 310 312 33d+3 346 34a+3 350+3 357 35b 363+13 483+5 592+4 597+3 59c+6 5a8+2 5ab+2 5af 5c4 610+8 657+5 65d+2 6d6+7 6df+4 6e4 6e7+2 6eb+2 730 732+2 735+2 73a 73d 73f+3 743 745 747 749+2 7eb+7 7f3 816+4 81b+9 825+3 829+5 951 953+2 f82+2 f86+2 135d+3 17dd 193a 1a17 1a75+8 1b6b 1b6d+7 1cd0+3 1cda+2 1ce0 1dc0+2 1dc3+7 1dcb+2 1dd1+22 1dfe 20d0+2 20d4+4 20db+2 20e1 20e7 20e9 20f0 2cef+3 2de0+32 a66f a67c+2 a6f0+2 a8e0+18 aab0 aab2+2 aab7+2 aabe+2 aac1 fe20+7 10a0f 10a38 1d185+5 1d1aa+4 1d242+3';
export const MARK_INDEX = new Map();
for (const part of MARKS.split(' ')) {
  const [start, run = '1'] = part.split('+');
  for (let i = 0; i < Number(run); i++) MARK_INDEX.set(parseInt(start, 16) + i, MARK_INDEX.size);
}

let enabled = false;
export function setTerminalImages(on) { enabled = !!on; }
export function terminalImagesEnabled() { return enabled; }

// createGraphicsFilter returns feed(bytes): the bytes without kitty graphics
// sequences, which go to onCommand(keys, payload) instead. A sequence may be
// split across calls anywhere. Every other byte passes through unchanged.
export function createGraphicsFilter(onCommand) {
  // 0 text, 1 after ESC, 2 after ESC _, 3 in a sequence, 4 ESC in a sequence.
  let state = 0;
  let parts = [];
  let size = 0;
  const keep = (bytes) => {
    size += bytes.length;
    if (size <= MAX_SEQUENCE) parts.push(bytes.slice());
    else parts = [];
  };
  const finish = () => {
    if (size <= MAX_SEQUENCE) {
      let text = '';
      const decoder = new TextDecoder('latin1');
      for (const part of parts) text += decoder.decode(part);
      const split = text.indexOf(';');
      const keys = {};
      for (const pair of (split < 0 ? text : text.slice(0, split)).split(',')) {
        const eq = pair.indexOf('=');
        if (eq > 0) keys[pair.slice(0, eq)] = pair.slice(eq + 1);
      }
      onCommand(keys, split < 0 ? '' : text.slice(split + 1));
    }
    parts = [];
    size = 0;
  };
  return (bytes) => {
    // The usual case: plain output, nothing pending.
    if (state === 0 && bytes.indexOf(ESC) < 0) return bytes;
    const out = new Uint8Array(bytes.length + 2);
    let at = 0;
    let i = 0;
    while (i < bytes.length) {
      if (state === 0) {
        const esc = bytes.indexOf(ESC, i);
        const end = esc < 0 ? bytes.length : esc;
        out.set(bytes.subarray(i, end), at);
        at += end - i;
        i = end;
        if (esc >= 0) { state = 1; i++; }
      } else if (state === 1) {
        if (bytes[i] === 0x5f) { state = 2; i++; continue; }
        out[at++] = ESC;
        state = 0; // the byte is read again as text: it may be another ESC
      } else if (state === 2) {
        if (bytes[i] === 0x47) { state = 3; i++; continue; }
        out[at++] = ESC;
        out[at++] = 0x5f;
        state = 0;
      } else if (state === 3) {
        const esc = bytes.indexOf(ESC, i);
        const end = esc < 0 ? bytes.length : esc;
        if (end > i) keep(bytes.subarray(i, end));
        i = end;
        if (esc >= 0) { state = 4; i++; }
      } else if (bytes[i] === 0x5c) {
        state = 0;
        i++;
        finish();
      } else {
        // ESC without "\" aborts the sequence and starts another.
        parts = [];
        size = 0;
        state = 1;
      }
    }
    return out.subarray(0, at);
  };
}

function pngSize(bytes) {
  if (bytes.length < 24 || bytes[0] !== 0x89 || bytes[1] !== 0x50 || bytes[2] !== 0x4e || bytes[3] !== 0x47) return null;
  const view = new DataView(bytes.buffer, bytes.byteOffset);
  return { width: view.getUint32(16), height: view.getUint32(20) };
}

function decodeBase64(text) {
  const raw = atob(text);
  const bytes = new Uint8Array(raw.length);
  for (let i = 0; i < raw.length; i++) bytes[i] = raw.charCodeAt(i);
  return bytes;
}

// createImageStore keeps decoded pictures by id and applies graphics commands
// to them, calling onChange when what is drawn may differ.
export function createImageStore({
  onChange,
  decode = (bytes) => createImageBitmap(new Blob([bytes], { type: 'image/png' })),
} = {}) {
  const images = new Map(); // id → {bitmap, cols, rows, pixels}, oldest first
  let pending = null; // a picture arriving in chunks (m=1)
  const waiting = new Map(); // id → {id, keys, payload} to decode, the latest only
  let decoding = null; // the entry being decoded; null once something overtook it
  let busy = false;
  let disposed = false;

  const drop = (id) => {
    const image = images.get(id);
    if (!image) return false;
    images.delete(id);
    image.bitmap?.close?.();
    return true;
  };
  const trim = () => {
    let pixels = 0;
    for (const image of images.values()) pixels += image.pixels;
    for (const [id, image] of images) {
      if (images.size <= 1 || (images.size <= MAX_KEPT && pixels <= MAX_KEPT_PIXELS)) break;
      pixels -= image.pixels;
      drop(id);
    }
  };
  const box = (keys) => ({ cols: Number(keys.c) || 0, rows: Number(keys.r) || 0 });
  // One at a time, so what a program sends cannot decode into more memory than
  // the kept pictures plus one.
  const decodeWaiting = async () => {
    if (busy) return;
    busy = true;
    while (!disposed && waiting.size) {
      const entry = waiting.values().next().value;
      const { id } = entry;
      waiting.delete(id);
      decoding = entry;
      let bitmap = null;
      let size = null;
      try {
        const bytes = decodeBase64(entry.payload);
        size = pngSize(bytes);
        if (size && size.width * size.height > 0 && size.width * size.height <= MAX_PIXELS) bitmap = await decode(bytes);
      } catch (_) { /* not a picture */ }
      if (!bitmap) continue;
      // A newer picture or a delete for this id overtook the decoding.
      if (disposed || decoding !== entry) { bitmap.close?.(); continue; }
      drop(id);
      images.set(id, { bitmap, pixels: size.width * size.height, ...box(entry.keys) });
      trim();
      onChange();
    }
    decoding = null;
    busy = false;
  };
  const forget = (id) => {
    waiting.delete(id);
    if (decoding?.id === id) decoding = null;
  };
  // place sets the box of a picture, also of one not decoded yet.
  const place = (id, { c, r }) => {
    for (const entry of [waiting.get(id), decoding]) if (entry?.id === id) entry.keys = { ...entry.keys, c, r };
    const image = images.get(id);
    if (!image) return;
    Object.assign(image, box({ c, r }));
    onChange();
  };
  const store = (keys, payload) => {
    const id = Number(keys.i);
    if (!(id > 0) || keys.f !== '100' || (keys.t && keys.t !== 'd') || payload.length > MAX_PICTURE) return;
    forget(id);
    let size = payload.length;
    for (const entry of waiting.values()) size += entry.payload.length;
    for (const [oldest, entry] of waiting) {
      if (waiting.size < MAX_WAITING && size <= MAX_WAITING_SIZE) break;
      size -= entry.payload.length;
      waiting.delete(oldest);
    }
    waiting.set(id, { id, keys, payload });
    void decodeWaiting();
  };

  return {
    get: (id) => images.get(id),
    get size() { return images.size; },
    // A new connection never finishes the last one's picture.
    reset() { pending = null; },
    command(keys, payload) {
      // Later chunks carry only m (and q); anything else starts afresh.
      if (pending && keys.a === undefined && keys.i === undefined && keys.m !== undefined) {
        pending.size += payload.length;
        if (pending.size <= MAX_PICTURE && pending.chunks.length < MAX_CHUNKS) pending.chunks.push(payload);
        else pending.size = Infinity;
        if (keys.m === '1') return;
        const { keys: first, chunks, size } = pending;
        pending = null;
        if (size <= MAX_PICTURE) store(first, chunks.join(''));
        return;
      }
      pending = null;
      const action = keys.a || 't';
      const id = Number(keys.i);
      if (action === 'T' || action === 't') {
        if (keys.m === '1') pending = { keys, chunks: [payload], size: payload.length };
        else store(keys, payload);
      } else if (action === 'p') {
        if (keys.c && keys.r) place(id, keys);
      } else if (action === 'd' && (keys.d === 'i' || keys.d === 'I')) {
        // "i" takes the picture off the screen but keeps it for a later a=p;
        // "I" also frees it. "a" and "A" spare pictures placed by placeholders.
        if (keys.d === 'i') { place(id, {}); return; }
        forget(id);
        if (drop(id)) onChange();
      }
    },
    dispose() {
      disposed = true;
      pending = null;
      waiting.clear();
      for (const id of [...images.keys()]) drop(id);
    },
  };
}

// placeholderRuns finds the placeholder cells on screen and groups them into
// horizontal runs {id, x, y, length, col, row}: length cells from (x, y) show
// picture id from its cell (col, row). A cell that leaves out its marks
// continues the cell to its left, as the protocol says.
export function placeholderRuns(buffer, rows) {
  const runs = [];
  let cell;
  for (let y = 0; y < rows; y++) {
    const line = buffer.getLine(buffer.viewportY + y);
    if (!line) continue;
    let run = null;
    for (let x = 0; x < line.length; x++) {
      cell = line.getCell(x, cell);
      const chars = cell?.getChars();
      if (!chars || chars.codePointAt(0) !== PLACEHOLDER) { run = null; continue; }
      const marks = Array.from(chars).slice(1).map((c) => MARK_INDEX.get(c.codePointAt(0)) ?? 0);
      const low = cell.isFgDefault() ? 0 : cell.getFgColor();
      const next = run && (run.id % 0x1000000) === low ? run : null;
      const row = marks[0] ?? next?.row ?? 0;
      const joins = next && next.row === row;
      const col = marks[1] ?? (joins ? next.col + next.length : 0);
      const id = (marks[2] ?? (joins ? Math.floor(next.id / 0x1000000) : 0)) * 0x1000000 + low;
      if (joins && next.id === id && col === next.col + next.length) next.length++;
      else {
        run = { id, x, y, length: 1, col, row };
        runs.push(run);
      }
    }
  }
  return runs;
}

// measureMarks makes xterm count every row/column mark as zero cells wide, as
// tmux does. Its own table is Unicode 6 and gives 134 of the 297 a cell of
// their own, which would push the rest of the row aside. Every other character
// is still measured by that table, which has no public accessor.
export function measureMarks(term) {
  const base = term._core?.unicodeService?._activeProvider;
  if (!base?.charProperties || !term.unicode?.register) return false;
  const known = MARK_INDEX.keys().next().value;
  const as = (cp) => (MARK_INDEX.has(cp) ? known : cp);
  term.unicode.register({
    version: 'tclaude-images',
    wcwidth: (cp) => base.wcwidth(as(cp)),
    charProperties: (cp, preceding) => base.charProperties(as(cp), preceding),
  });
  term.unicode.activeVersion = 'tclaude-images';
  return true;
}

// attachTerminalImages connects one xterm to the feature. feed() takes the
// socket's bytes and returns what xterm should parse.
export function attachTerminalImages(term, {
  documentRef = globalThis.document,
  requestFrame = globalThis.requestAnimationFrame,
  cancelFrame = globalThis.cancelAnimationFrame,
  MutationObserverCtor = globalThis.MutationObserver,
  decode,
} = {}) {
  let canvas = null;
  let frame = null;
  let seen = false; // no picture sent yet: nothing to look for on the screen
  let disposed = false;
  let changes = 0; // of the stored pictures
  let painted = ''; // what the canvas shows
  let measured = false;
  const schedule = () => {
    if (disposed || !seen || frame !== null) return;
    frame = requestFrame(() => { frame = null; paint(); });
  };
  const store = createImageStore({ onChange: () => { changes++; schedule(); }, ...(decode ? { decode } : {}) });
  const command = (keys, payload) => { seen = true; followRows(); store.command(keys, payload); };
  let filter = createGraphicsFilter(command);

  function paint() {
    const screen = term.element?.querySelector('.xterm-screen');
    if (!screen) return;
    const runs = placeholderRuns(term.buffer.active, term.rows);
    if (!canvas) {
      if (!runs.length) return;
      canvas = documentRef.createElement('canvas');
      canvas.className = 'term-images';
      canvas.setAttribute('aria-hidden', 'true');
      canvas.style.cssText = 'position:absolute;left:0;top:0;pointer-events:none';
      screen.append(canvas);
    }
    canvas.hidden = !runs.length;
    const width = screen.clientWidth;
    const height = screen.clientHeight;
    const scale = documentRef.defaultView?.devicePixelRatio || 1;
    // xterm renders for every blink of the cursor; the pictures seldom change.
    const next = JSON.stringify([changes, width, height, scale, term.cols, term.rows, runs]);
    if (next === painted) return;
    painted = next;
    if (!runs.length) return;
    canvas.style.width = `${width}px`;
    canvas.style.height = `${height}px`;
    canvas.width = Math.round(width * scale);
    canvas.height = Math.round(height * scale);
    const ctx = canvas.getContext('2d');
    const cellW = canvas.width / term.cols;
    const cellH = canvas.height / term.rows;
    // Edges on whole pixels, so neighbouring runs leave no seam.
    const px = (x) => Math.round(x * cellW);
    const py = (y) => Math.round(y * cellH);
    for (const run of runs) {
      const x = px(run.x);
      const y = py(run.y);
      const w = px(run.x + run.length) - x;
      const h = py(run.y + 1) - y;
      const image = store.get(run.id);
      if (!image?.cols || !image.rows) continue;
      // The picture fits its box of cells, centred, keeping its proportions.
      const boxW = image.cols * cellW;
      const boxH = image.rows * cellH;
      const fit = Math.min(boxW / image.bitmap.width, boxH / image.bitmap.height);
      const drawW = image.bitmap.width * fit;
      const drawH = image.bitmap.height * fit;
      ctx.save();
      ctx.beginPath();
      ctx.rect(x, y, w, h);
      ctx.clip();
      ctx.drawImage(image.bitmap,
        (run.x - run.col) * cellW + (boxW - drawW) / 2,
        (run.y - run.row) * cellH + (boxH - drawH) / 2, drawW, drawH);
      ctx.restore();
    }
  }

  // xterm's drawn rows still hold the placeholder characters, which most fonts
  // show as boxes of uneven width that push the rest of the row aside. Blank
  // them in the row, not in the buffer. xterm rebuilds rows on selection and
  // focus without a render event, so follow the rows themselves; the observer
  // runs before the browser paints.
  function blankGlyphs(root) {
    if (!root.textContent?.includes(PLACEHOLDER_CHAR)) return;
    const spans = root.children?.length ? [...root.children].flatMap((el) => (el.children.length ? [...el.children] : [el])) : [root];
    for (const span of spans) {
      if (!span.textContent.includes(PLACEHOLDER_CHAR)) continue;
      span.textContent = span.textContent.replace(PLACEHOLDER_CELL, '\u00a0');
      if (span.style) span.style.letterSpacing = '';
    }
  }
  let observer = null;
  function followRows() {
    const lines = term.element?.querySelector('.xterm-rows');
    if (observer || !lines || !MutationObserverCtor) return;
    observer = new MutationObserverCtor((records) => {
      for (const record of records) for (const node of record.addedNodes) blankGlyphs(node);
    });
    observer.observe(lines, { childList: true, subtree: true });
    blankGlyphs(lines);
  }

  // xterm renders after a resize too.
  const subscription = term.onRender?.(schedule);
  return {
    // Off, output passes untouched; pictures already on screen stay drawn.
    feed(bytes) {
      if (!enabled && !seen) return bytes;
      if (!measured) { measured = true; measureMarks(term); }
      return filter(bytes);
    },
    // A new connection starts between sequences.
    reset() { filter = createGraphicsFilter(command); store.reset(); },
    dispose() {
      if (disposed) return;
      disposed = true;
      if (frame !== null) cancelFrame(frame);
      subscription?.dispose();
      observer?.disconnect();
      store.dispose();
      canvas?.remove();
    },
  };
}
