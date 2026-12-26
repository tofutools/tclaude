// use-steady.js -- a list to choose from that does not reorder by itself while it is open.

import { useRef } from 'preact/hooks';

// steadyOrder keeps rows in the order they were first given in. What
// is new comes at the end, and what comes back is where it was.
export function steadyOrder(keyOf = (row) => row.id) {
  const places = new Map();
  return (rows) => {
    for (const row of rows) if (!places.has(keyOf(row))) places.set(keyOf(row), places.size);
    return [...rows].sort((a, b) => places.get(keyOf(a)) - places.get(keyOf(b)));
  };
}

// useSteady keeps the order of an open list for as long as key is the same: somebody aims
// at a row. It answers steady(rows, part) for a list in parts; key is what was typed,
// and keyOf tells one row from another, else by its id.
export function useSteady(key, keyOf = undefined) {
  const kept = useRef(null);
  if (!kept.current || kept.current.key !== key) kept.current = { key, parts: new Map() };
  const { parts } = kept.current;
  return (rows, part = '') => {
    if (!parts.has(part)) parts.set(part, steadyOrder(keyOf));
    return parts.get(part)(rows);
  };
}
