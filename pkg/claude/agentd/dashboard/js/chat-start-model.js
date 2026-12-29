// chat-start-model.js -- the choice where the task of a new agent becomes a thread: '' for the
// group's channel, 'none', a channel's id, or a thread's.

export const NO_THREAD = 'none';
export const isThreadID = (value) => String(value).startsWith('po_');

// placesThere are the channels on another machine that it lets the operator here post in, from
// its answer what a spawn there may set. null without any, and from an older tclaude.
export const placesThere = (answer) => (answer?.chat?.places?.length ? { ...answer.chat, there: true } : null);

export const placeName = (place) => `${place.private ? '🔒' : '#'} ${place.kind === 'main' ? place.group : place.linked ? `${place.group}/${place.name}` : place.name}`;

// thread, here and below, is { id, title } of where the form was opened: a thread, or a channel in
// no group, which is not among any group's places.
//
// placeOptions are the choices in their order: [{ value, label }], and { label, options } for
// the channels of a group. What the group's own choice is, is not there twice.
export function placeOptions(answer, { thread = null, standard = true } = {}) {
  const { places, default: own } = answer;
  const chosen = places.find((place) => place.id === own);
  const rest = standard ? places.filter((place) => place !== chosen) : places;
  const option = (place) => ({ value: place.id, label: `${placeName(place)}${place.kind === 'main' && !place.linked ? ' (main)' : ''}` });
  const linked = [...new Set(rest.filter((place) => place.linked).map((place) => place.group))];
  const parts = [
    { label: answer.group, options: rest.filter((place) => !place.linked).map(option) },
    ...linked.map((group) => ({ label: `Linked: ${group}`, options: rest.filter((place) => place.linked && place.group === group).map(option) })),
  ].filter((part) => part.options.length);
  if (!standard) return parts;
  return [
    ...(thread ? [{ value: thread.id, label: `In ${isThreadID(thread.id) ? 'the thread' : 'this channel'}: ${thread.title || thread.id}` }] : []),
    { value: '', label: own === NO_THREAD ? (answer.there ? 'No thread, give it the text directly' : "Group's setting: no thread") : `Group's channel${chosen ? `: ${placeName(chosen)}` : ''}` },
    ...(own === NO_THREAD ? [] : [{ value: NO_THREAD, label: 'No thread, give it the text directly' }]),
    ...parts,
  ];
}

// OWN is the key of the group's own choice when its channel is not among the places.
export const OWN = 'own';
// The channels that are listed before anything is typed: of the group itself, of a linked one, and
// of all. PLACES_SHOWN is more than all rows are then.
const CHANNELS_FIRST = { own: 12, linked: 5, all: 30 };
export const PLACES_SHOWN = 60;

// placeItems are the choices as rows of a field with search, in the same order, and then the threads
// ([{ id, title, channel }]). The row of '' has the key of what it stands for, or OWN. names are
// the titles of threads by their ids, for the chosen one. all is once something is typed.
export function placeItems(answer, { thread = null, threads = [], names = new Map(), value = '', all = false } = {}) {
  const own = answer.default || OWN;
  let left = CHANNELS_FIRST.all;
  let hidden = 0;
  const rows = placeOptions(answer, { thread }).flatMap((entry) => {
    if (!entry.options) return [{ key: entry.value || own, label: entry.label, hint: '' }];
    const most = Math.min(left, entry.label === answer.group ? CHANNELS_FIRST.own : CHANNELS_FIRST.linked);
    const some = entry.options.filter((option, at) => all || at < most || option.value === value);
    left = Math.max(0, left - some.length);
    hidden += entry.options.length - some.length;
    return some.map((option) => ({ key: option.value, label: option.label, hint: '', group: entry.label }));
  });
  if (hidden) rows.push({ key: 'more', label: `${hidden} more: type to find ${hidden === 1 ? 'it' : 'them'}`, hint: '', group: 'Other channels', disabled: true });
  const where = new Map(answer.places.map((place) => [place.id, placeName(place)]));
  const listed = threads.filter((one) => one.id !== thread?.id);
  if (isThreadID(value) && value !== thread?.id && names.has(value) && !listed.some((one) => one.id === value)) listed.unshift({ id: value });
  return [...rows, ...listed.map((one) => ({ key: one.id, label: names.get(one.id) || one.title, title: names.get(one.id) || one.title, hint: where.get(one.channel) || '', keywords: one.title || '', group: 'Open threads' }))];
}

// A start that failed keeps its thread, and what was sent with it stands there. The form stays
// open on that thread, { id, title, sent: { text, files } }, for another try, which posts only
// what is new.
const fileMark = ({ name, size, file }) => ({ name, size, ...(file?.lastModified ? { at: file.lastModified } : {}) });
// A file from the queue has no time.
const sameFile = (one, other) => one.name === other.name && one.size === other.size && (!one.at || !other.at || one.at === other.at);

export function threadOfFailure(error, { text = '', files = [], before = null }) {
  const id = error?.body?.chat?.thread;
  if (!id) return null;
  const same = before?.id === id ? before : null;
  return {
    id, title: same?.title || text.trim().split('\n', 1)[0].slice(0, 80),
    sent: { text: text.trim() || same?.sent?.text || '', files: [...(same?.sent?.files || []), ...files.map(fileMark)] },
  };
}

const sentIn = (value, thread) => (thread && thread.id === value ? thread.sent : null);
export const newText = (text, value, thread) => (sentIn(value, thread)?.text && sentIn(value, thread).text === text.trim() ? '' : text);
export const newFiles = (files, value, thread) => files.filter((file) => !sentIn(value, thread)?.files.some((sent) => sameFile(sent, fileMark(file))));

// noThread is whether nothing would be posted, wherever the choice points: there is no message
// and no file.
const noThread = (value, hasText, again = false) => !again && !hasText && !isThreadID(value);

// files is how many are attached. again is for a form with nothing new after a start that failed.
export const chatStartHint = (value, hasText, answer, files = 0, again = false) => {
  if (again) return 'The task is in this thread already. Another try does not post it again.';
  if (isThreadID(value)) return 'The agent reads all of the thread. A message here becomes a post in it.';
  if (noThread(value, hasText)) return answer?.there ? 'Without a message no thread is started.' : 'Without a message or a file no thread is started.';
  if (value === NO_THREAD || (!value && answer?.default === NO_THREAD)) return 'The agent gets the message directly. Nobody sees it in the chat.';
  if (answer?.there) return `The message starts a thread there in your name, as a task for the new agent.${files ? ' The files go to the agent alone.' : ''}`;
  return `${files ? 'The message and the files start' : 'The message starts'} a thread there, as a task for the new agent.`;
};

// whoReads is what stands under the choice for another machine, '' where no thread is started.
export const whoReads = (value, hasText, answer) => (!answer?.there || !hasText || (value || answer.default) === NO_THREAD ? '' : 'Everybody who can read the channel can read the message.');

export const chatStartBody = (value, answer = null) => (!value ? (answer?.there && answer.default === NO_THREAD ? { chat_channel: NO_THREAD } : {}) : isThreadID(value) ? { chat_thread: value } : { chat_channel: value });

// carriedStart is where the opener of a form has the task go: from is { thread: { id, title } }
// or { place }. chosen is what was picked in a form before, '' for the group's channel.
export const carriedStart = (from, chosen) => chosen ?? (from?.thread?.id || from?.place || '');

// startNow is the choice as it counts for a group: a channel or a thread is only one of the group
// it was chosen in. What the form was opened in (thread) is one for every group.
export const startNow = (value, sameGroup, thread = null) => (sameGroup || value === NO_THREAD || (value && value === thread?.id) ? value : '');

// nothingNew is whether a form that failed would only try again.
export const nothingNew = (text, files, value, thread) => !!sentIn(value, thread) && !newText(text, value, thread).trim() && !newFiles(files, value, thread).length;

// keptFiles says that the files are those that the opener of the form keeps.
export const keptFiles = (files, kept = []) => files.length === kept.length && files.every((entry, at) => entry.file === kept[at].file);

const goTo = (path) => { void import('./nav-history.js').then(({ navigateToPath }) => navigateToPath(path)); };

// threadAction is the button of the note after a start: to the thread of the new agent. null
// when it has none. machine is the one that answered, when it is not this one.
export function threadAction(answer, go = goTo, machine = '') {
  const { thread, url } = answer?.chat || {};
  if (thread && machine) return { label: 'Open the thread', run: () => go(`/chat/elsewhere/${encodeURIComponent(`${thread}@${machine}`)}`) };
  if (!thread || !url) return null;
  const { pathname } = new URL(url, 'http://localhost');
  return { label: 'Open the thread', run: () => go(pathname) };
}
