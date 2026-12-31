import test from 'node:test';
import assert from 'node:assert/strict';
import { createPreactHarness } from './preact-harness.mjs';
import {
  authorLook, authorName, canDelete, canEdit, mentionChoices, wakingParts, nameIsWhole, nameQuery, channelChoices, channelLabel, channelParts, latelyIn, putMention, channelTree, chatLocation, firstChannel, jumpIn, jumpIndex, postLine, shownLine, mentionParts, takePosts, postTitle, threadStatus, timeline, waitedFor, waitsForYou,
} from '../dashboard/js/chat-tab-model.js';

const post = (seq, extra = {}) => ({
  id: `po_${seq}`, seq, version: seq, author: 'agt_a', author_name: 'ann', body: `post ${seq}`,
  created_at: new Date(2026, 5, 16, 10, seq).toISOString(), ...extra,
});

test('a thread waits for the operator only while it is open and names them', () => {
  const you = { waits_for: { id: 'operator', name: 'operator' } };
  assert.equal(waitsForYou(you), true);
  assert.equal(waitsForYou({ ...you, done: true }), false);
  assert.equal(waitsForYou({ waits_for: { id: 'agt_operator', name: 'operator' } }), false, 'an agent may be called operator');
  assert.equal(waitsForYou(undefined), false);
  assert.deepEqual([you, { done: true }, { waits_for: { id: 'agt_b', name: 'bob' } }, {}].map((t) => threadStatus(t).kind), ['you', 'done', 'other', 'open']);
  const bob = { waits_for: { id: 'agt_b', name: 'bob@laptop' } };
  assert.deepEqual(['', 'refused', 'closed'].map((why) => threadStatus({ ...bob, waits_untold: why }).text), ['waiting for bob@laptop', 'bob@laptop was not told', 'bob@laptop can’t read it any more']);
  assert.equal(threadStatus({ waits_untold: 'refused' }).text, 'open', 'nobody is waited for');
});

test('channels are listed by group, the main one first and the rest by name', () => {
  const channels = [
    { id: 'z', kind: 'topic', group: 'web', name: 'z-last' }, { id: 'w', kind: 'main', group: 'web', name: 'web' },
    { id: 'a', kind: 'topic', group: 'web', name: 'a-first' }, { id: 'o', kind: 'topic', group: 'Alpha', name: 'only' },
  ];
  assert.deepEqual(channelTree(channels).map((g) => [g.group, g.main?.id, g.topics.map((c) => c.id)]),
    [['Alpha', undefined, ['o']], ['web', 'w', ['a', 'z']]]);
  assert.equal(firstChannel(channels), 'o');
  assert.equal(firstChannel(channels, 'z'), 'z');
  assert.equal(firstChannel(channels, 'gone'), 'o');
  assert.deepEqual(channelTree([{ id: 'd', kind: 'direct', name: 'bob' }]), [], 'a direct message is in no group');
  assert.equal(firstChannel([]), '');
  assert.equal(firstChannel([...channels, { id: 'p', kind: 'topic', group: 'web', name: 'posts', last_seq: 4 }]), 'p', 'one with posts comes before an empty one');
});

test('posts are taken in by id, newest reading first, whatever order they come in', () => {
  const shown = [post(5), post(6)];
  const edited = post(5, { version: 9, body: 'edited' });
  assert.deepEqual(takePosts(shown, [post(7), edited]).map((p) => p.body), ['edited', 'post 6', 'post 7']);
  assert.equal(takePosts([edited], [post(5)])[0].body, 'edited', 'a slow answer does not undo a newer one');
  assert.equal(takePosts(shown, [post(5)]), shown, 'nothing new changes nothing');
  assert.equal(takePosts(shown, [post(6, { state: { version: 12, replies: 1 } })])[1].state.replies, 1, 'a reply changes the first post through its thread');
  assert.deepEqual(takePosts(shown, [post(2, { version: 20 })], 5).map((p) => p.seq), [5, 6], 'a changed post from before what is loaded waits for its page');
  assert.deepEqual(takePosts(shown, [post(2)]).map((p) => p.seq), [2, 5, 6], 'an older page goes on top');
});

test('what the operator wrote on another machine says so, also right below a post from here', () => {
  const at = '2026-01-01T10:00:00Z';
  const posts = [{}, { from_machine: 'hub' }, { from_machine: 'hub' }].map((more, i) => ({ id: `po_${i}`, seq: i + 1, author: 'operator', body: 'x', created_at: at, ...more }));
  assert.deepEqual(timeline(posts).filter((i) => i.kind === 'post').map((i) => [authorName(i.post), i.follows]), [['You', false], ['You, from hub', false], ['You, from hub', true]]);
});

test('a direct conversation reads by day, with following posts joined and notices folded', () => {
  const now = new Date(2026, 5, 16, 12).getTime();
  const items = timeline([
    post(1, { created_at: new Date(2026, 5, 15, 9).toISOString() }),
    post(2), post(3),
    post(4, { source: 'cron', author_name: 'nightly check' }), post(5, { source: 'cron', author_name: 'CI digest' }),
    post(6),
    post(7, { source: 'cron', mentions: [{ id: 'operator', name: 'operator' }] }),
  ], { now });
  assert.deepEqual(items.map((i) => (i.kind === 'post' ? `${i.post.seq}${i.follows ? '+' : ''}` : i.kind === 'day' ? i.label : i.posts.length)),
    ['Yesterday', '1', 'Today', '2', '3+', 2, '6', '7'], 'a notice that names somebody is not folded');
  assert.equal(new Set(items.map((i) => i.key)).size, items.length);
  assert.deepEqual(timeline([post(3)], { now, since: post(1).created_at }).map((i) => i.kind), ['post'], 'the day of the first post is said already');
});

test('a post with replies has its name line, also after one of the same author', () => {
  const joined = (state) => timeline([post(1), post(2, { state })]).at(-1).follows;
  assert.deepEqual([undefined, { replies: 0, tasks: [{ id: 'tk_00000001' }] }, { replies: 1 }, { replies: 0, waits_for: { id: 'operator' } }].map(joined), [true, true, false, false]);
});

test('a post with a thread under it is not joined with the next', () => {
  const items = timeline([post(1, { state: { replies: 2, version: 3 } }), post(2)]);
  assert.equal(items.at(-1).follows, false);
});

test('only the names that the daemon says are marked', () => {
  const mentions = [{ id: 'agt_1', name: 'ann' }, { id: 'agt_2', name: 'ann-marie' }];
  const marked = (text, who = mentions) => mentionParts(text, who).filter((p) => p.mention).map((p) => `${p.text}:${p.mention.id}`);
  assert.deepEqual(marked('@Ann and @ann-marie, see @bob'), ['@Ann:agt_1', '@ann-marie:agt_2']);
  assert.deepEqual(marked('mail ann@ann or @annika'), []);
  assert.deepEqual(marked('hey @agt_1'), ['@agt_1:agt_1']);
  assert.equal(mentionParts('x @ann y', mentions).map((p) => p.text ?? p).join(''), 'x @ann y', 'no text is lost');
  assert.deepEqual(mentionParts('@ann', []), ['@ann']);
  assert.deepEqual(marked('@Kari and @operator', [{ id: 'operator', name: 'Kari (operator)', written: 'Kari' }]), ['@Kari:operator', '@operator:operator']);
});

test('on the operator\'s screen a line says @you, and what goes to agents @operator', () => {
  const asked = post(1, { body: '@operator may @ann? See `x@operator`', mentions: [{ id: 'operator', name: 'operator' }, { id: 'agt_1', name: 'ann' }] });
  assert.equal(shownLine(asked), '@you may @ann? See x@operator');
  assert.equal(postLine(asked), '@operator may @ann? See x@operator');
  assert.equal(shownLine(post(2, { body: 'the word @operator' })), 'the word @operator', 'not a mention');
});

test('an author looks the same everywhere, and the operator is You', () => {
  assert.deepEqual(authorLook('operator'), { initials: 'You', look: 'you' });
  assert.equal(authorLook('agt_1', 'checkout-ui').initials, 'CU');
  assert.equal(authorLook('agt_1', 'lead').initials, 'LE');
  assert.equal(authorLook('agt_1', 'x').look, authorLook('agt_1', 'renamed').look);
});

test('addresses go by id', () => {
  assert.deepEqual(mentionParts('@boss and @bo\u017fs', [{ id: 'agt_b', name: 'boss' }]).map((p) => p.text || p), ['@boss', ' and ', '@bo\u017fs']);
  assert.deepEqual(chatLocation(), { tab: 'chat' });
  assert.deepEqual(chatLocation('ch_1', 'po_2'), { tab: 'chat', selection: 'ch_1', item: 'po_2' });
});

test('a name is written where it is typed, by id when two have it', () => {
  assert.deepEqual(nameQuery('ask @bo', 7), { sign: '@', from: 4, query: 'bo' });
  assert.equal(nameQuery('me@home', 7), null);
  assert.equal(nameQuery('a/@x', 4), null);
  const people = [{ id: 'agt_1', name: 'bob', online: false }, { id: 'agt_2', name: 'Bob', online: true }, { id: 'agt_3', name: 'abo', online: true }];
  assert.deepEqual(mentionChoices(people, 'bo').map((c) => c.text), ['@agt_2', '@agt_1', '@abo']);
  assert.deepEqual(mentionChoices([{ id: 'agt_4', name: 'operator' }, { id: 'agt_5', name: '(unknown)' }], 'o').map((c) => c.text).sort(), ['@agt_4', '@agt_5']);
  // What begins with the operator's name would name them.
  const like = ['Kari', 'kari tests', 'Karin', 'kari-ui', 'operator docs', 'k8s-operator'].map((name) => ({ id: `agt_${name}`, name }));
  const byName = (operator) => mentionChoices(like, '', [], { operator }).filter(({ text, id }) => text !== `@${id}` && id !== 'channel').map(({ name }) => name).sort();
  assert.deepEqual(byName('Kari'), ['Karin', 'k8s-operator', 'kari-ui']);
  assert.deepEqual(byName(''), ['Kari', 'Karin', 'k8s-operator', 'kari tests', 'kari-ui']);
  assert.deepEqual(mentionChoices([], 'ch').map((c) => c.text), ['@channel']);
  // On another machine a name works in a post when it ends as the id does. One without a label
  // here is called by its own name in the one, and by its id in the other.
  const far = [{ id: 'agt_1@laptop', name: 'bob@laptop' }, { id: 'agt_2@laptop', name: 'big carl@laptop' }, { id: 'agt_3@inst_ab12', name: 'ann@rig' }, { id: 'operator@inst_ab12', name: 'operator@rig' }];
  assert.deepEqual(mentionChoices(far, '', [], { everybody: false }).map((c) => c.text).sort(), ['@agt_2@laptop', '@agt_3@inst_ab12', '@bob@laptop', '@operator@inst_ab12']);
  assert.deepEqual(putMention('ask @bo now', 7, { from: 4 }, { text: '@bob' }), { text: 'ask @bob now', caret: 8 });
});

test('the operator changes their own posts and deletes any, but no notice is changed', () => {
  const mine = { author: 'operator' };
  assert.deepEqual([canEdit(mine), canEdit({ author: 'agt_1' }), canEdit({ ...mine, source: 'cron' }), canEdit({ ...mine, deleted_at: 'x' })], [true, false, false, false]);
  assert.deepEqual([canDelete({ author: 'agt_1' }), canDelete({ ...mine, deleted_at: 'x' })], [true, false]);
});

test('a waiting thread is told in one line, without markup, and for how long', () => {
  assert.equal(postTitle('\n## **Which** [layout](http://x)?\nmore'), 'Which layout?');
  assert.deepEqual(['#123 is broken', '- one', '```go\nx := 1', '> > quoted'].map(postTitle), ['#123 is broken', 'one', 'x := 1', 'quoted']);
  const now = Date.parse('2026-06-16T10:00:00Z');
  const ago = (minutes) => waitedFor(new Date(now - minutes * 60000).toISOString(), now);
  assert.deepEqual([0, 12, 90, 47 * 60, 49 * 60].map(ago), ['just now', '12 min', '1 h', '47 h', '2 days']);
});

test('the line "New" is above the first post of somebody else, not above a notice', () => {
  const same = { created_at: post(1).created_at };
  const posts = [post(1, same), post(2, { ...same, author: 'operator' }), post(3, { ...same, source: 'cron' }), post(4, { ...same, deleted_at: 'then' }), post(5, same), post(6, same)];
  const kinds = (after, upTo = 6) => timeline(posts, { now: Date.parse(same.created_at), fresh: { after, upTo } }).map((item) => item.key).filter((key) => !key.startsWith('day'));
  assert.deepEqual(kinds(1), ['po_1', 'po_2', 'notices-po_3', 'po_4', 'new', 'po_5', 'po_6']);
  assert.ok(!kinds(6).includes('new'));
  assert.ok(!kinds(1, 4).includes('new'), 'what came after that is not new');
  assert.equal(timeline(posts, { fresh: { after: 5, upTo: 6 } }).at(-1).follows, false, 'the first new post says who wrote it');
});

test('the field over the list finds everything by name, id, group and role', () => {
  const direct = (id, name, extra) => ({ id, kind: 'direct', address: extra?.along ? id : `dm:${name}`, name, ...extra });
  const index = jumpIndex({
    channels: [{ id: 'ch_1', kind: 'main', group: 'web', name: 'web' }, { id: 'ch_2', kind: 'topic', group: 'web', name: 'bugs', description: 'What annoys' },
      { id: 'ch_3', kind: 'topic', group: 'web', name: 'annex', private: true, along: 'private' }, { id: 'ch_4', kind: 'topic', group: 'web', name: 'old', read_only: true },
      { ...direct('dm_1', 'ann'), address: 'dm:agt_a1' }, direct('dm_2', 'ann, bob', { along: 'direct' })],
    agents: [{ agent_id: 'agt_a1', title: 'ann', groups: ['web'] }, { agent_id: 'agt_b2c3', title: 'bob', groups: ['data'] }],
    groups: [{ name: 'data', members: [{ agent_id: 'agt_b2c3', role: 'reviewer' }] }],
    gone: [{ agent_id: 'agt_z', title: 'anna' }],
  });
  const find = (words) => jumpIn(index, words).map(({ name, hint, channel }) => [name, hint, channel.id]);
  assert.deepEqual(find('ann'), [['ann', 'web', 'dm_1'], ['annex', 'private, you are not in it · web', 'ch_3'], ['ann and bob', 'between agents', 'dm_2'], ['bugs', 'web', 'ch_2'], ['anna', 'retired', 'dm:agt_z']]);
  assert.deepEqual(find('agt_b2'), [['bob', 'data, reviewer', 'dm:agt_b2c3']]);
  assert.deepEqual(find('b2c3'), find('agt_b2'));
  assert.deepEqual(find('review'), find('agt_b2'));
  assert.deepEqual(find('old'), [['old', 'archived · web', 'ch_4']]);
  assert.deepEqual(find('ch_4'), find('old'));
  assert.deepEqual(find('zz'), []);
});

test('of what matches as well, what was opened lately comes first, then channels, then agents at work', () => {
  const agent = (n, status) => ({ agent_id: `agt_${n}`, title: `check-${n}`, online: !!status, state: { status } });
  const index = jumpIndex({
    channels: [{ id: 'ch_1', kind: 'topic', group: 'web', name: 'checkout', version: 3 }, { id: 'ch_2', kind: 'topic', group: 'web', name: 'checks', version: 3 }],
    agents: [agent(1, 'idle'), agent(2, ''), agent(3, 'working'), agent(4, 'awaiting_input'), { ...agent(5, 'idle'), title: 'check' }], lately: ['ch_2', 'dm:agt_2'],
  });
  assert.deepEqual(jumpIn(index, 'check').map(({ name }) => name), ['check', 'checks', 'check-2', 'checkout', 'check-3', 'check-4', 'check-1']);
});

test('a retired agent is last, however well it matches, also one that was written with', () => {
  const index = jumpIndex({
    channels: [{ id: 'ch_1', kind: 'topic', group: 'web', name: 'the-check', version: 3 }, { id: 'dm_1', kind: 'direct', address: 'dm:agt_old', name: 'check', version: 2 }],
    gone: [{ agent_id: 'agt_old', title: 'check' }, { agent_id: 'agt_older', title: 'checks' }], lately: ['dm_1'],
  });
  assert.deepEqual(jumpIn(index, 'check').map(({ name, hint }) => [name, hint]), [['the-check', 'web'], ['check', 'retired'], ['checks', 'retired']]);
});

test('a role that an agent has in several groups is said once', () => {
  const agents = [{ agent_id: 'agt_l', title: 'lena', groups: ['web', 'data'] }];
  const groups = [{ name: 'web', members: [{ agent_id: 'agt_l', role: 'lead' }] }, { name: 'data', members: [{ agent_id: 'agt_l', role: 'lead' }] }, { name: 'ops', members: [{ agent_id: 'agt_l', role: 'tester' }] }];
  const [found] = jumpIn(jumpIndex({ channels: [], agents, groups }), 'lena');
  assert.equal(found.hint, 'web, data, lead, tester');
});

test('the @ list: the beginning of the name, a later word, inside it, the role, the id; then who was here lately', () => {
  const people = [
    { id: 'agt_1', name: 'payments-fix', online: true }, { id: 'agt_2', name: 'fixer' }, { id: 'agt_3', name: 'prefix', online: true },
    { id: 'agt_4', name: 'ann', role: 'fixes things', online: true }, { id: 'agt_f1x', name: 'bob' },
  ];
  const names = (query, lately) => mentionChoices(people, query, lately).map(({ name }) => name);
  assert.deepEqual(names('fix'), ['fixer', 'payments-fix', 'prefix', 'ann']);
  assert.deepEqual(names('f1x'), ['bob']);
  assert.deepEqual(names(''), ['ann', 'payments-fix', 'prefix', 'bob', 'fixer', 'channel']);
  assert.deepEqual(names('', ['agt_f1x', 'agt_2']).slice(0, 3), ['bob', 'fixer', 'ann']);
  assert.deepEqual(latelyIn([{ seq: 1, author: 'agt_1' }, undefined, { seq: 3, author: 'agt_2', mentions: [{ id: 'agt_1' }] }]), ['agt_2', 'agt_1']);
  assert.equal(mentionChoices(Array.from({ length: 80 }, (_, i) => ({ id: `agt_${i}`, name: `a${i}` }))).length, 50);
});

test('the # list: what is typed, and how each channel is written', () => {
  const channels = [
    { id: 'c1', kind: 'main', group: 'web', name: 'web' }, { id: 'c2', kind: 'topic', group: 'web', name: 'plans', private: true }, { id: 'c3', kind: 'topic', group: 'ops', name: 'plans' },
    { id: 'c4', kind: 'main', group: 'ops', name: 'ops' }, { id: 'c5', kind: 'topic', group: 'web', name: 'old', archived_at: 'x' }, { id: 'c6', kind: 'topic', group: 'web', name: '42' },
    { id: 'd1', kind: 'direct', address: 'dm:agt_1', name: 'ann' },
  ];
  const texts = (group, query) => channelChoices(channels, group, query).map(({ text }) => text);
  assert.deepEqual(texts('web', ''), ['#web', '#web/42', '#plans', '#ops/main', '#ops/plans']);
  assert.deepEqual(texts('ops', 'pl'), ['#plans', '#web/plans']);
  assert.deepEqual(texts('', 'web/p'), ['#web/plans']);
  assert.equal(channelChoices(channels, 'web', 'plans')[0].private, true);
  assert.deepEqual(texts('ops', '42'), [], 'the number of a PR');
  // A whole name goes first.
  const more = [...channels, { id: 'c7', kind: 'topic', group: 'qa', name: 'plans-b' }];
  const plans = channelChoices(more.filter(({ id }) => id !== 'c2'), 'qa', 'plans');
  assert.deepEqual(plans.map(({ text }) => text), ['#ops/plans', '#plans-b']);
  assert.equal(nameIsWhole(plans, 'plans'), true);
  assert.equal(nameIsWhole(channelChoices(more, 'qa', 'plans'), 'plans'), false, 'two have that name');
  const ann = mentionChoices([{ id: 'agt_1', name: 'anna', online: true }, { id: 'agt_2', name: 'ann' }], 'ann', ['agt_1']);
  assert.equal(ann[0].name, 'ann');
  assert.equal(nameIsWhole(ann, 'ann'), true);
  assert.equal(nameIsWhole(ann, ''), false);
  assert.equal(nameIsWhole(channelChoices(channels, 'web', 'web/plans'), 'web/plans'), true, 'with its own group in front');
  assert.equal(nameIsWhole(channelChoices(channels, 'web', 'web/main'), 'web/main'), true);
  assert.equal(nameIsWhole(mentionChoices([{ id: 'agt_1', name: 'ann' }], 'agt_1'), 'agt_1'), true);
  for (const [text, query] of [['see #pl', 'pl'], ['#', ''], ['(#web/pl', 'web/pl'], ['# T', null], ['##', null], ['C#', null], ['a/#x', null], ['`#x', null]]) assert.equal(nameQuery(text, text.length)?.query ?? null, query, text);
});

test('a # that is not a channel stays text', () => {
  const channels = [{ text: 'plans', id: 'c2', name: 'ideas', group: 'web' }, { text: 'web/main', id: 'c1', name: 'web', kind: 'main', group: 'web' }];
  const found = (text) => channelParts(text, channels).filter((part) => typeof part !== 'string').map((part) => channelLabel(part.link));
  assert.deepEqual(found('see #Plans, #web/main. and (#plans)'), ['#ideas', '#web/main', '#ideas']);
  assert.deepEqual(found('C#plans ##plans /#plans #plans-b #plansx #plans/x #plans.md \\#plans &#plans #4703'), []);
  assert.equal(channelParts('see #plans now', channels).map((part) => (typeof part === 'string' ? part : part.text)).join(''), 'see #plans now');
  assert.equal(channelLabel(channels[0], { name: 'later', group: 'web' }), '#later');
});

test('who is not in the channel is offered after all others, and only a few until one types', () => {
  const away = 'Not in this channel';
  const people = [...['zed', 'bob', 'bo', 'boris', 'kim'].map((name, at) => ({ id: `agt_x${at}`, name, away })), { id: 'agt_1', name: 'bobby', online: true }, { id: 'agt_2', name: 'kim' }];
  const texts = (query) => mentionChoices(people, query).map((choice) => (choice.away ? `(${choice.text})` : choice.text));
  assert.deepEqual(texts(''), ['@bobby', '@kim', '@channel', '(@bo)', '(@bob)', '(@boris)']);
  assert.deepEqual(texts('bo'), ['@bobby', '(@bo)', '(@bob)', '(@boris)'], 'also when their name fits better');
  assert.deepEqual(texts('kim'), ['@kim', '(@agt_x4)'], 'the one who is here keeps the name');
  assert.deepEqual(texts('zed'), ['(@zed)']);
});

test('a name that is typed whole is left as it is, also when another one comes first', () => {
  const choices = mentionChoices([{ id: 'agt_1', name: 'bobby' }, { id: 'agt_2', name: 'bob', away: 'Not in this channel' }], 'bob');
  assert.deepEqual(choices.map(({ text }) => text), ['@bobby', '@bob']);
  assert.equal(nameIsWhole(choices, 'bob'), true);
  assert.equal(nameIsWhole(choices.slice(0, 1), 'bob'), false);
});

test('what somebody else began can be proposed as done, answered or not', async (t) => {
  const harness = await createPreactHarness(t);
  const { canPropose } = await harness.importDashboardModule('js/chat-tab-propose.js');
  const post = { id: 'po_1', author: 'agt_ann' };
  assert.equal(canPropose(post), true);
  assert.equal(canPropose({ ...post, state: { replies: 2 } }), true);
  for (const not of [{ thread: 'po_0' }, { deleted_at: 'x' }, { source: 'taskboard' }, { author: 'operator' }, { state: { done: true } }, { state: { proposed: {} } }]) assert.equal(canPropose({ ...post, ...not }), false, JSON.stringify(not));
});

test('@silent and @only are offered after the agents', () => {
  const people = [{ id: 'agt_1', name: 'ann', online: true }, { id: 'agt_2', name: 'sam' }, { id: 'agt_3', name: 'only' }];
  const texts = (query, more) => mentionChoices(people, query, ['agt_1'], { waking: true, ...more }).map(({ text }) => text);
  assert.deepEqual(texts('').slice(-3), ['@channel', '@silent', '@only']);
  assert.equal(texts('')[0], '@ann', 'Enter takes an agent');
  assert.deepEqual(texts('si'), ['@silent']);
  assert.deepEqual(texts('on'), ['@agt_3', '@only'], 'an agent of that name goes by its id');
  assert.deepEqual(texts('on', { direct: true }), ['@agt_3']);
  assert.ok(!texts('', { waking: false }).includes('@silent'));
  assert.deepEqual(wakingParts('go @Only @ann, @silent.'), ['go ', { waking: '@Only' }, ' @ann, ', { waking: '@silent' }, '.']);
  assert.deepEqual(wakingParts('@silent, not @only', 'silent'), [{ waking: '@silent' }, ', not @only']);
  for (const none of ['@only-ann', '@silently', 'ann@only', 'a/@only', 'hello', '']) assert.deepEqual(wakingParts(none), none ? [none] : []);
});
