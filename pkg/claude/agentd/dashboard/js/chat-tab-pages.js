// chat-tab-pages.js -- how much of the lists that only grow is asked for at a time: the
// operator's direct messages, those between agents ("pairs") and archived channels.

export const PAIRS_FIRST = 10;
export const DIRECT_FIRST = 50;
export const ARCHIVED_FIRST = 20;
export const MORE = 50;

// keepMore puts a new first page before the rows that were there, as many as are shown. The
// newest post is first, so when the page's last row has no new one, what came after it does so
// still. When it has one, or is new, nobody knows what lies between: then the page is all.
export function keepMore(page, before, shown) {
  const last = page.at(-1);
  const at = before.findIndex(({ id, last_seq: seq }) => id === last?.id && seq === last.last_seq);
  if (at < 0) return page;
  const ids = new Set(page.map(({ id }) => id));
  return [...page, ...before.slice(at + 1).filter(({ id }) => !ids.has(id)).slice(0, Math.max(0, shown - page.length))];
}
