import { useCallback, useEffect, useRef, useState } from 'preact/hooks';
import { stewardDisplayEntry } from './steward-name.js';
import { dashboardState } from './snapshot-store.js';
import { stewardCall } from './steward-roster.js';

export const alternativesPath = '/api/steward/alternatives';

// A saved profile has no agent key until its first start. A former Steward
// may be both saved and on the roster. Show that person once.
export function stewardPeople(data, roster) {
  const active = data.active || null;
  const byId = new Map((data.alternatives || []).map((item) => [item.agent_id || item.id, item]));
  const retained = [];
  for (const entry of data.roster || roster) {
    if (entry.seat === 'active' || entry.agent_id === active?.agent_id) continue;
    // A successful removal can precede the next periodic snapshot.
    // The alternatives response contains every member at reload time.
    if (data.agents && !data.agents[entry.agent_id]) continue;
    const agent = { ...entry, ...data.agents?.[entry.agent_id] };
    if (entry.seat === 'alongside') {
      retained.push(agent);
      byId.delete(entry.agent_id);
    } else {
      byId.set(entry.agent_id, { ...byId.get(entry.agent_id), ...agent });
    }
  }
  if (active) byId.delete(active.agent_id);
  return {
    active: stewardDisplayEntry(active), defaultDir: data.default_dir || '',
    alternatives: [...byId.values()].map(stewardDisplayEntry),
    retained: retained.map(stewardDisplayEntry), checks: data.checks || {},
  };
}

export function useStewardRoster(open, fetchImpl = globalThis.fetch) {
  const [data, setData] = useState(null);
  const [error, setError] = useState('');
  const generation = useRef(0);
  const roster = dashboardState.snapshot.value?.steward_roster || [];
  // Only seat or liveness changes should refresh this view. The roster in
  // the response is authoritative even before the next snapshot arrives.
  const signature = JSON.stringify(roster.map(a => [a.agent_id, a.seat, a.online]));
  const reload = useCallback(async () => {
    const current = ++generation.current;
    try {
      const result = await stewardCall(fetchImpl, alternativesPath, { signal: AbortSignal.timeout(12000) });
      if (current === generation.current) {
        setData(result);
        setError('');
      }
    } catch (cause) {
      if (current === generation.current) setError(cause.message);
    }
  }, [fetchImpl]);
  useEffect(() => {
    if (!open) return;
    reload();
    return () => { generation.current++; };
  }, [open, reload, signature]);
  // Readiness belongs to one session. A dashboard can stay open longer
  // than the reply's lifetime, even without any other snapshot changes.
  useEffect(() => {
    if (!open || !data || error) return;
    const checks = Object.values(data.checks || {});
    const delays = checks.filter(check => check.state === 'ready' && check.expires_at)
      .map(check => Math.max(1000, Date.parse(check.expires_at) - Date.now() + 100));
    if (checks.some(check => check.state === 'waiting')) delays.push(1600);
    if (!delays.length) return;
    const timer = setTimeout(reload, Math.min(...delays));
    return () => clearTimeout(timer);
  }, [open, error, reload, data]);
  return { ...stewardPeople(data || {}, roster), loading: !data && !error, error, reload, fetchImpl };
}
