import { dashboardState } from './snapshot-store.js';

// The snapshot reports a local subscription window, not a per-agent
// diagnosis. Don't infer readiness from a running process or a low reading.
export function stewardLimit(agent, usage = dashboardState.snapshot.value?.usage, now = Date.now()) {
  const name = agent?.harness;
  const source = name === 'claude' ? usage :
    name === 'codex' || name === 'copilot' ? usage?.[name] : null;
  if (!source?.available) return null;
  const windows = [source.five_hour, source.seven_day, source.monthly]
    .filter(w => w?.pct >= 100 && Date.parse(w.resets_at) > now);
  if (!windows.length) return null;
  const reset = new Date(Math.max(...windows.map(w => Date.parse(w.resets_at))));
  const provider = { claude: 'Claude', codex: 'Codex', copilot: 'Copilot' }[name];
  return { label: 'Limit reached', hint: provider + ' subscription usage reached 100%. Reported reset ' + reset.toLocaleString() + '. Check the account this agent uses.' };
}
