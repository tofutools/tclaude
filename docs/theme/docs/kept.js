// kept.js -- what a reader chose, for the next page and the next visit. Browsers can refuse to keep it.

export function kept(name) {
  try { return localStorage.getItem(`tclaude-docs-${name}`); } catch { return null; }
}
export function keep(name, value) {
  try { localStorage.setItem(`tclaude-docs-${name}`, value); } catch { /* then it holds for this page */ }
}
