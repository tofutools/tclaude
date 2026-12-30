// relaunchNotes is what the message after a wake or a restart adds about the
// relaunch: text to append, and fellBack when the agent runs under its old
// sandbox rules because the current ones could not be applied, which is shown
// as an error. Other warnings are standing access notices repeated on every
// wake, so the message leaves them to the CLI and the agent's detail.
export function relaunchNotes(out) {
  const fallbacks = (out?.warnings || []).filter((w) =>
    w.includes('relaunched under the sandbox policy stored at its last launch'));
  const notes = [...fallbacks.map((w) => `⚠ ${w}`),
    ...(out?.changes || []).map((c) => `changed: ${c}`)];
  return { text: notes.length ? ` — ${notes.join('; ')}` : '', fellBack: fallbacks.length > 0 };
}
