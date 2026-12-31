// Use identities, not words in translated labels. A peer can have the same
// group name or agent id as the local node.
export function contextualCommands(commands, snapshot, selectedGroup = '') {
  const here = commands.find((cmd) => cmd.chatContext)?.chatContext;
  const agents = new Map();
  const alike = new Map();
  for (const agent of snapshot.agents || []) {
    const groups = agent.groups || [];
    const key = JSON.stringify([agent.title?.toLowerCase(), groups]);
    if (!alike.has(key)) alike.set(key, []);
    alike.get(key).push(agent.agent_id || agent.conv_id);
    agents.set(agent.agent_id || agent.conv_id, { agent, groups, key });
  }
  const group = here?.group || selectedGroup;
  const members = new Set(here?.members?.map((one) => one.id));
  const writers = new Set(here?.writers?.map((one) => one.id));
  const rows = commands.map((cmd) => {
    const id = cmd.agentTarget;
    const target = id && agents.get(id);
    const groups = target?.groups || [];
    const direct = here && id && (id === here.direct || writers.has(id));
    const local = group && (cmd.groupTarget === group || groups.includes(group));
    const channel = cmd.channelTarget && cmd.channelTarget === here?.channel;
    const priority = cmd.node ? 0
      : direct ? 4
      : members.has(id) || channel ? 3
      : local ? 2 : 0;
    let row = cmd;
    if (target && !cmd.node && cmd.prefix !== 'dm') {
      const where = groups.join(', ') || 'in no group';
      const peers = alike.get(target.key);
      let length = 12;
      while (length < id.length && peers.some((other) => other !== id && other.startsWith(id.slice(0, length)))) length++;
      const short = peers.length > 1 ? ' · ' + id.slice(0, length) : '';
      row = { ...cmd, hint: where + short + ' · ' + cmd.hint,
        keywords: cmd.keywords + ' ' + id, agentName: target.agent.title?.toLowerCase() };
    }
    return priority ? { ...row, priority } : row;
  });
  // Keep the repeat-last block (palette-state) and the existing default
  // command. Only bring navigation and conversations forward on empty input.
  if (!here || !rows.length) return rows;
  const safe = (cmd) => {
    if (here && cmd.id === 'chat-thread:link') return 5;
    if (here && (cmd.id === 'chat-here:search' || cmd.id === 'chat-here:link')) return 3;
    return cmd.names && cmd.lead ? cmd.priority || 0 : 0;
  };
  return [rows[0], ...rows.slice(1).sort((a, b) => safe(b) - safe(a))];
}
