// Compatibility seam for the authoritative snapshot poll. Preact owns every
// descendant of #processes-root; the legacy poll only controls feature-level
// visibility and redirects an active hidden tab.
import { $ } from './helpers.js';
import { showTab } from './page-marks.js';
import { processesAvailable } from './feature-availability.js';

export function applyProcessesTabVisibility(data) {
  const visible = processesAvailable(data);
  document.body.classList.toggle('hide-processes', !visible);
  if (!visible && $('#tab-processes')?.classList.contains('active')) {
    showTab('groups');
  }
}
