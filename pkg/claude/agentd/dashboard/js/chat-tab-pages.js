// chat-tab-pages.js -- how much of the lists that only grow is asked for at a time: the
// operator's direct messages, those between agents ("pairs") and archived channels.

export const PAIRS_FIRST = 10;
export const DIRECT_FIRST = 50;
export const ARCHIVED_FIRST = 20;
export const MORE = 50;

// keepMore puts a new first page before the rows that were there, as many as are shown. When the
// page has none of them, nobody knows what came between, and it is the whole list again.
export function keepMore(page, before, shown) {
  const ids = new Set(page.map(({ id }) => id));
  if (!before.some(({ id }) => ids.has(id))) return page;
  return [...page, ...before.filter(({ id }) => !ids.has(id)).slice(0, Math.max(0, shown - page.length))];
}
