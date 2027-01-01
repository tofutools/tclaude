// Display only. The generated birth suffix distinguishes successive agents.
// Never shorten arbitrary agent names, role addresses or unstarted profiles.
export function shortStewardName(name) {
  return name?.replace(/-[0-9a-f]{8}$/i, '') || name;
}

export function stewardDisplayEntry(entry) {
  if (!entry?.agent_id) return entry;
  const name = shortStewardName(entry.name);
  return name === entry.name ? entry : { ...entry, name, fullName: entry.name };
}

// Having a short name does not imply holding the role or any permissions.
export function stewardNameIds(snapshot) {
  const ids = new Set((snapshot?.steward_roster || []).map(entry => entry.agent_id));
  if (snapshot?.steward_active) ids.add(snapshot.steward_active);
  for (const agent of snapshot?.agents || []) {
    if (agent.chat_short_name) ids.add(agent.agent_id);
  }
  return ids;
}

export function hasStewardNamesake(entry, others) {
  return !!entry?.agent_id && others.some(other => other?.agent_id && other.agent_id !== entry.agent_id
    && other.name?.toLowerCase() === entry.name?.toLowerCase());
}
