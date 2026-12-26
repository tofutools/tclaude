// spawn-icon.js -- the sign of "Spawn agent" (and, with subgroup, of a new subgroup).

import { h } from 'preact';
import htm from 'htm';

const html = htm.bind(h);

export function SpawnIcon({ subgroup = false }) {
  return subgroup
    ? html`<svg class="subgroup-ico" viewBox="0 0 28 24" width="17" height="13" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><circle cx="7" cy="7" r="3"></circle><circle cx="15" cy="7" r="3"></circle><path d="M1 21v-2a5 5 0 0 1 5-5h2a5 5 0 0 1 5 5v2"></path><path d="M12 14h3a5 5 0 0 1 5 5v2"></path><line x1="24" y1="7" x2="24" y2="13"></line><line x1="27" y1="10" x2="21" y2="10"></line></svg>`
    : html`<svg class="spawn-ico" viewBox="0 0 24 24" width="13" height="13" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M16 21v-2a4 4 0 0 0-4-4H5a4 4 0 0 0-4 4v2"></path><circle cx="8.5" cy="7" r="4"></circle><line x1="20" y1="8" x2="20" y2="14"></line><line x1="23" y1="11" x2="17" y2="11"></line></svg>`;
}
