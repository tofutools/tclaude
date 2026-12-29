// base.js -- small things that every part of the page uses.

// With reduced motion everything goes to its place at once.
export const still = matchMedia('(prefers-reduced-motion: reduce)').matches;

export const $ = (selector, root = document) => root.querySelector(selector);
export const $$ = (selector, root = document) => [...root.querySelectorAll(selector)];

export const isPhone = () => innerWidth <= 820; // as in home.css

export const clamp = (value, low, high) => Math.max(low, Math.min(high, value));
export const lerp = (from, to, part) => from + (to - from) * part;
// smooth begins and ends softly, for a part from 0 to 1.
export const smooth = (part) => { const p = clamp(part, 0, 1); return p * p * (3 - 2 * p); };

// Colours are [red, green, blue].
export const rgb = (hex) => [1, 3, 5].map((i) => parseInt(hex.slice(i, i + 2), 16));
export const mix = (from, to, part) => from.map((value, i) => lerp(value, to[i], part));
export const css = (colour, alpha = 1) => `rgba(${colour.map(Math.round).join(',')},${alpha})`;
