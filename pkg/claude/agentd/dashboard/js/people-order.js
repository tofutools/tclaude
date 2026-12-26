// people-order.js -- the one order in which agents are offered to choose from: in the
// chat's lists for a name, for adding and for asking, in its search, and in the dialog
// that picks an agent. The same people always come in the same order.

// Made once: localeCompare with options makes a collator with each call.
const collator = new Intl.Collator(undefined, { sensitivity: 'base', numeric: true });
export const byName = (a, b) => collator.compare(a, b);
const byText = (a, b) => (a < b ? -1 : a > b ? 1 : 0);

const groupsOf = ({ groups, group }) => groups || (group ? [group] : []);

// byNameAndPlace is by name, then by group, then by id, so that no two are ever equal.
export const byNameAndPlace = (a, b) => byName(a.name, b.name) || byName([...groupsOf(a)].sort(byText).join(', '), [...groupsOf(b)].sort(byText).join(', ')) || byText(String(a.id), String(b.id));

// peopleOrder compares { id, name, online, groups }: who was here lately (ids, the latest
// first), then those of the group, then who is online, then by name. How well a name fits
// what was typed goes before all of it, and is the caller's.
export function peopleOrder({ lately = [], group = '' } = {}) {
  const at = new Map([...lately].reverse().map((id, index) => [id, index]));
  const late = ({ id }) => at.get(id) ?? -1;
  const here = (person) => Number(!!group && groupsOf(person).includes(group));
  return (a, b) => late(b) - late(a) || here(b) - here(a) || Number(b.online === true) - Number(a.online === true) || byNameAndPlace(a, b);
}
