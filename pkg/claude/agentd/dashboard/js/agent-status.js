// agent-status.js -- what an agent is doing, in words and as a class for its colour:
// the one set of rules, for the pill in Groups and for the dots in the chat.

import { relTime } from './helpers.js';

// App-server observer provenance is retained in the session model for
// diagnostics, but it is not an activity state or an operational detail. Keep
// this UI boundary defensive even when a snapshot contains the raw model value
// (for example, a stale browser response during a daemon upgrade), while
// preserving similarly prefixed operational details.
const APP_SERVER_STATUS_PROVENANCE = new Set([
  'app-server snapshot',
  'app-server daemon reconnect',
  'app-server reconnect',
]);

function statusDetailForDisplay(detail) {
  const value = String(detail || '').trim();
  return APP_SERVER_STATUS_PROVENANCE.has(value.toLowerCase()) ? '' : value;
}

export function statusInfo(state, online) {
  const recovery = state?.recovery_status || '';
  if (recovery) {
    const labels = {
      crashed: 'crashed', restarting: 'restarting', backoff: 'crash loop / backoff',
      recovered: 'recovered automatically', suppressed: 'recovery suppressed',
    };
    const status = labels[recovery] || recovery;
    const detail = state?.recovery_detail || '';
    return { status, detail, title: detail ? `${status}: ${detail}` : status };
  }
  if (!online) {
	    if (state?.harness === 'shell' && String(state?.exit_reason || '').startsWith('command_')) {
	      const outcome = String(state.exit_reason).replaceAll('_', ' ');
	      return { status: outcome, detail: '', title: outcome };
	    }
    const status = state?.exit_reason === 'unexpected' ? 'crashed' : 'offline';
    const age = relTime(state?.last_hook);
    return {
      status,
      detail: '',
      title: status === 'crashed'
        ? `process ended without a clean exit — crash, kill, or reboot${age ? ` · last active ${age}` : ''}`
        : age ? `offline — last active ${age}` : 'offline',
    };
  }
  const status = state?.status || '';
  const detail = statusDetailForDisplay(state?.status_detail);
  return { status: status || 'online', detail, title: status && detail ? `${status}: ${detail}` : status || 'online' };
}

// statusClass is the class that colours a status (dashboard.css, .state-*).
export function statusClass(status, online) {
  if (status === 'crashed') return 'state-crashed';
  if (status === 'restarting' || status === 'recovered automatically') return 'state-working';
  if (status === 'crash loop / backoff' || status === 'recovery suppressed') return 'state-error';
  if (status === 'working' || status === 'main_agent_idle') return 'state-working';
  if (status === 'idle') return 'state-idle';
  if (status === 'awaiting_permission' || status === 'awaiting_input') return 'state-awaiting';
  if (status === 'error') return 'state-error';
  if (status === 'exited') return 'state-exited';
  return online ? 'state-idle' : 'state-offline';
}
