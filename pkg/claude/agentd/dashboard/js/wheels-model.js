// wheels-model.js -- the pure side of a wheel of context: a named set of
// reminder messages with uneven weights that a cron job or a trigger's
// message action draws one message from. The editor (wheels-editor.js) shows
// each entry's share, the distribution bar and a preview of draws from what
// is here; the daemon makes the real draws, per recipient agent.
//
// Modes: 'weighted' draws each time independently, in proportion to the
// weights; 'bag' (shuffle bag) deals a bag that holds one slip per weight
// point, in shuffled order, and refills it when it is empty, so a full bag
// sends each entry exactly its weight. noRepeat avoids sending the same entry
// twice in a row wherever another one can go instead. A weight of 0 parks an
// entry: it stays on the wheel but is never drawn.

export const WHEEL_MODES = Object.freeze(['weighted', 'bag']);
export const WHEEL_MODE_LABELS = Object.freeze({ weighted: 'Weighted random', bag: 'Shuffle bag' });
export const MAX_WEIGHT = 100;

// The segment colours of the distribution bar, by entry position; a wheel
// longer than the palette repeats it.
export const WHEEL_COLORS = Object.freeze(['#58a6ff', '#d2a8ff', '#3fb950', '#e3b341', '#f778ba', '#56d4dd', '#ff9b6b', '#a5d6ff']);

export function wheelColor(index) {
  return WHEEL_COLORS[((index % WHEEL_COLORS.length) + WHEEL_COLORS.length) % WHEEL_COLORS.length];
}

// clampWeight makes any input a whole weight in 0..MAX_WEIGHT.
export function clampWeight(value) {
  const n = Math.round(Number(value));
  if (!Number.isFinite(n)) return 0;
  return Math.min(MAX_WEIGHT, Math.max(0, n));
}

export function weightTotal(entries) {
  return (entries || []).reduce((sum, entry) => sum + clampWeight(entry?.weight), 0);
}

// shares is each entry's share of the draws, in percent (0 for a parked one).
export function shares(entries) {
  const total = weightTotal(entries);
  return (entries || []).map((entry) => (total ? (clampWeight(entry?.weight) * 100) / total : 0));
}

// shareLabel prints a share with one decimal: "41.7%".
export function shareLabel(share) {
  return `${(Math.round(share * 10) / 10).toFixed(1)}%`;
}

function pickWeighted(entries, rng, exclude) {
  let total = 0;
  entries.forEach((entry, i) => { if (i !== exclude) total += clampWeight(entry?.weight); });
  if (!total) return -1;
  let roll = rng() * total;
  for (let i = 0; i < entries.length; i += 1) {
    if (i === exclude) continue;
    roll -= clampWeight(entries[i]?.weight);
    if (roll < 0) return i;
  }
  for (let i = entries.length - 1; i >= 0; i -= 1) if (i !== exclude && clampWeight(entries[i]?.weight)) return i;
  return -1;
}

function shuffledBag(entries, rng) {
  const bag = [];
  entries.forEach((entry, i) => { for (let k = clampWeight(entry?.weight); k > 0; k -= 1) bag.push(i); });
  for (let i = bag.length - 1; i > 0; i -= 1) {
    const j = Math.floor(rng() * (i + 1));
    [bag[i], bag[j]] = [bag[j], bag[i]];
  }
  return bag;
}

// previewDraws draws n entries the way the daemon would for one recipient,
// returning their indexes and, for a bag, how much of the current bag is left
// after them and which entries those slips are (bagLeftEntries, by index).
// rng is injectable so a test can pin it.
export function previewDraws({ entries = [], mode = 'weighted', noRepeat = false, n = 10, rng = Math.random } = {}) {
  const draws = [];
  if (!weightTotal(entries)) return { draws, bagLeft: 0, bagSize: 0, bagLeftEntries: [] };
  let last = -1;
  if (mode !== 'bag') {
    for (let k = 0; k < n; k += 1) {
      let pick = pickWeighted(entries, rng, noRepeat ? last : -1);
      if (pick < 0) pick = pickWeighted(entries, rng, -1);
      draws.push(pick);
      last = pick;
    }
    return { draws, bagLeft: 0, bagSize: 0, bagLeftEntries: [] };
  }
  let bag = [];
  for (let k = 0; k < n; k += 1) {
    if (!bag.length) bag = shuffledBag(entries, rng);
    // Deal from the front; with noRepeat, swap in the first slip that differs
    // from the last entry sent, when the bag holds one.
    if (noRepeat && bag[0] === last) {
      const other = bag.findIndex((slip) => slip !== last);
      if (other > 0) [bag[0], bag[other]] = [bag[other], bag[0]];
    }
    const pick = bag.shift();
    draws.push(pick);
    last = pick;
  }
  return { draws, bagLeft: bag.length, bagSize: weightTotal(entries), bagLeftEntries: [...new Set(bag)].sort((a, b) => a - b) };
}

// listLabel joins entry numbers the way the preview reads them:
// "#1", "#1 and #2", "#1, #2 and #4".
export function entryListLabel(indexes) {
  const names = indexes.map((i) => `#${i + 1}`);
  if (names.length < 2) return names.join('');
  return `${names.slice(0, -1).join(', ')} and ${names[names.length - 1]}`;
}

// emptyEntry is a new row of the editor.
export function emptyEntry() {
  return { id: 0, text: '', subject: '', weight: 1 };
}

// wheelDraft is the editor's working copy of a wheel (or of a new one).
export function wheelDraft(wheel = {}) {
  return {
    name: wheel.name || '',
    mode: WHEEL_MODES.includes(wheel.mode) ? wheel.mode : 'bag',
    noRepeat: wheel.no_repeat ?? true,
    enabled: wheel.enabled ?? true,
    entries: (wheel.entries?.length ? wheel.entries : [emptyEntry()]).map((entry) => ({
      id: entry.id || 0, text: entry.text || '', subject: entry.subject || '', weight: clampWeight(entry.weight ?? 1),
    })),
  };
}

// validateWheelDraft names the first thing that keeps the draft from saving,
// or returns '' when it can.
export function validateWheelDraft(draft) {
  if (!String(draft?.name || '').trim()) return 'Give the wheel a name.';
  const entries = draft?.entries || [];
  if (!entries.length) return 'Add at least one message.';
  const blank = entries.findIndex((entry) => !String(entry.text || '').trim());
  if (blank >= 0) return `Message ${blank + 1} is empty: write it or remove it.`;
  if (!weightTotal(entries)) return 'Every message is parked (weight 0): give at least one a weight.';
  return '';
}

// wheelDraftDirty tells whether the draft differs from the wheel it started
// from, so closing it asks before discarding.
export function wheelDraftDirty(wheel, draft) {
  return JSON.stringify(wheelDraft(wheel)) !== JSON.stringify(draft);
}
