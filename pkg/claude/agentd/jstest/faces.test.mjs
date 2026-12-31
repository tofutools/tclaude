// js/faces.js, js/chat-tab-profile.js: what agents and the operator say of themselves.
import test from 'node:test';
import assert from 'node:assert/strict';
import { createPreactHarness } from './preact-harness.mjs';

async function load(t, about = {}) {
  const harness = await createPreactHarness(t);
  const { dashboardState } = await harness.importDashboardModule('js/snapshot-store.js');
  const say = (next, more = {}) => harness.act(() => { dashboardState.snapshot.value = { ...more, about: next }; });
  dashboardState.snapshot.value = { about };
  t.after(() => { dashboardState.snapshot.value = null; });
  const faces = await harness.importDashboardModule('js/faces.js');
  const model = await harness.importDashboardModule('js/chat-tab-model.js');
  return { harness, say, ...faces, ...model };
}

test('a picture stands for the initials, and an image has its version in the address', async (t) => {
  const { harness, say, Face } = await load(t);
  const { html } = harness;
  const mounted = await harness.mount(html`<${Face} id="agt_a" class="x" plain="x-3" title="ann">AN<//>`);
  const face = () => mounted.container.firstElementChild;
  assert.deepEqual([face().className, face().textContent], ['x x-3', 'AN']);
  await say({ agt_a: { emoji: '🦊', color: 'teal' } });
  assert.deepEqual([face().className, face().textContent, face().getAttribute('style')], ['x face face-emoji', '🦊', 'background:var(--face-teal)']);
  await say({ agt_a: { picture: 'abc1' } });
  assert.equal(face().querySelector('img').getAttribute('src'), '/v1/about/agt_a/picture?size=small&v=abc1');
  assert.equal(face().title, 'ann');
  await say({});
  assert.equal(face().textContent, 'AN');
  await mounted.unmount();
});

test('the same words in the next snapshot draw nothing again', async (t) => {
  const { harness, say, aboutOf } = await load(t, { agt_a: { about: 'x' } });
  let drawn = 0;
  const Reads = () => { drawn += 1; return aboutOf('agt_a').about; };
  const mounted = await harness.mount(harness.html`<${Reads} />`);
  await say({ agt_a: { about: 'x' } });
  await say({ agt_a: { about: 'x' } }, { agents: [] });
  assert.equal(drawn, 1);
  await say({ agt_a: { about: 'y' } });
  assert.equal(mounted.container.textContent, 'y');
  await mounted.unmount();
});

test('the operator has their name and a mark in posts, and a status its emoji until it is gone', async (t) => {
  const { harness, say, authorName, authorLook } = await load(t);
  const { PostRow } = await harness.importDashboardModule('js/chat-tab-posts.js');
  await (await harness.importDashboardModule('js/markdown-model.js')).loadMarkdownParser();
  const post = { id: 'po_1', author: 'operator', body: 'hi @operator', created_at: '2026-01-02T10:00:00Z', mentions: [{ id: 'operator', name: 'operator' }] };
  const mounted = await harness.mount(harness.html`<${PostRow} post=${post} />`);
  const head = () => mounted.container.querySelector('.chat-post-head');
  assert.equal(head().querySelector('.chat-author').textContent, 'You');
  assert.equal(head().querySelector('.face-operator'), null);
  await say({ operator: { name: 'Kari Moe', status: { emoji: '🍽', text: 'back at 15:00' } } });
  assert.equal(head().querySelector('.chat-author').textContent, 'Kari Moe');
  assert.ok(head().querySelector('.face-operator'));
  assert.deepEqual([head().querySelector('.face-status').textContent, head().querySelector('.face-status').title], ['🍽', '🍽 back at 15:00']);
  assert.equal(mounted.container.querySelector('.chat-mention-you').textContent, '@Kari Moe');
  assert.deepEqual([authorName(post), authorLook('operator').initials], ['Kari Moe', 'KM']);
  const agent = await harness.mount(harness.html`<${PostRow} post=${{ ...post, author: 'agt_a', author_name: 'Karl' }} />`);
  await say({ operator: { name: 'Kari Moe' }, agt_a: { status: { emoji: '☑️', text: 'done' } } });
  assert.equal(agent.container.querySelector('.face-status').textContent, '💬', 'no check mark behind the name of an agent');
  assert.equal(agent.container.querySelector('.face-operator'), null);
  await agent.unmount();
  assert.equal(head().querySelector('.face-status'), null);
  await mounted.unmount();
});

// saves mounts the form, does to it what steps say, and saves: what was sent.
async function saves(t, about, of) {
  const { harness } = await load(t, about);
  const { ProfileFields, useProfile } = await harness.importDashboardModule('js/chat-tab-profile.js');
  return async (...steps) => {
    const sent = [];
    const api = { change: async (...call) => { sent.push(call); }, upload: async (...call) => { sent.push(call); } };
    let now;
    const Form = () => { now = useProfile({ of, api, refresh: async () => {}, onDone: () => sent.push('done') }); return harness.html`<${ProfileFields} of=${of} form=${now} />`; };
    const mounted = await harness.mount(harness.html`<${Form} />`);
    assert.equal(now.dirty, false);
    for (const step of steps) await harness.act(() => step(now, mounted.container));
    await harness.act(() => now.submit());
    await mounted.unmount();
    return sent;
  };
}

test('the form sends what was changed in it and nothing else', async (t) => {
  const until = '2099-01-01T10:00:00Z';
  const save = await saves(t, { operator: { name: 'Kari', about: 'x', status: { text: 'away', until } } }, { id: 'operator' });
  assert.deepEqual(await save((f) => f.setText('y ')), [['operator', { about: 'y' }], 'done']);
  assert.deepEqual(await save((f) => f.setSign('🌙')), [['operator', { status: { emoji: '🌙', text: 'away', until } }], 'done'], 'the end stays');
  assert.deepEqual(await save((f) => f.setWords(' ')), [['operator', { status: {} }], 'done']);
  assert.deepEqual(await save((f) => f.setName('')), [['operator', { name: '' }], 'done']);
});

test('a picture is an emoji on a colour, an image, or none', async (t) => {
  const save = await saves(t, { agt_a: { picture: 'v1' } }, { id: 'agt_a', name: 'ann' });
  const none = (f, root) => assert.equal(root.querySelector('[name="chat-profile-name"]'), null, 'an agent has its title');
  assert.deepEqual(await save(none, (f) => f.setEmoji('🦊'), (f) => f.setColor('teal')), [['agt_a', { emoji: '🦊', color: 'teal' }], 'done']);
  assert.deepEqual(await save((f) => f.clearFace(), (f, root) => assert.match(root.querySelector('.chat-avatar-large').textContent, /AN/)), [['agt_a', { emoji: '', picture: '' }], 'done']);
  const file = new Blob(['x'], { type: 'image/png' });
  assert.deepEqual(await save((f) => f.setFile({ size: 11 * 1024 * 1024 }), (f) => { assert.match(f.error, /at most 10 MB/); f.setFile(file); }), [['agt_a', file], 'done']);
});

test('a status ends when it says', async (t) => {
  const { harness } = await load(t);
  const { ENDS } = await harness.importDashboardModule('js/chat-tab-profile.js');
  const at = (key, now) => ENDS.find((end) => end.key === key).at(now);
  const friday = new Date(2027, 0, 1, 15, 30);
  assert.deepEqual([at('1h', friday), at('day', friday), at('week', friday)], [new Date(2027, 0, 1, 16, 30), new Date(2027, 0, 2), new Date(2027, 0, 4)]);
  assert.deepEqual(at('week', new Date(2027, 0, 3, 9)), new Date(2027, 0, 4), 'a Sunday is the last day');
});

test('a rename follows the id in a mounted post, even when another agent takes the old name', async (t) => {
  const { harness, say, authorName, shownLine } = await load(t);
  const { PostRow } = await harness.importDashboardModule('js/chat-tab-posts.js');
  await (await harness.importDashboardModule('js/markdown-model.js')).loadMarkdownParser();
  const post = {
    id: 'po_1', author: 'agt_a', author_name: 'old-name', created_at: '2026-01-02T10:00:00Z',
    body: 'Ask @old-name, then `@old-name`.', mentions: [{ id: 'agt_a', name: 'old-name' }],
  };
  const mounted = await harness.mount(harness.html`<${PostRow} post=${post} />`);
  const mention = () => mounted.container.querySelector('.chat-mention');
  const author = () => mounted.container.querySelector('.chat-author');
  assert.equal(author().textContent, 'old-name');
  assert.equal(mention().textContent, '@old-name');
  await say({}, { agents: [{ agent_id: 'agt_b', title: 'old-name' }, { agent_id: 'agt_a', title: 'doc' }] });
  assert.deepEqual([author().textContent, author().dataset.cardName], ['doc', 'doc']);
  assert.equal(shownLine({ ...post, body: 'Ask @old-name' }), 'Ask @doc');
  assert.deepEqual([mention().textContent, mention().dataset.card, mention().dataset.cardName], ['@doc', 'agt_a', 'doc']);
  assert.equal(mounted.container.querySelector('.chat-avatar').textContent, 'DO');
  assert.equal(mounted.container.querySelector('code').textContent, '@old-name');
  await say({});
  assert.equal(mention().textContent, '@old-name');
  assert.equal(authorName(post), 'old-name');
  await mounted.unmount();
});

test('personal Chat names follow the agent across handovers and disambiguate mentions', async (t) => {
  const { harness, say, mentionChoices, chatNames, asYou, authorName, cardFor, bothNames, threadStatus, mentionParts, chatAliases, peopleInEdit } = await load(t);
  const { PostText } = await harness.importDashboardModule('js/chat-tab-posts.js');
  const { html } = harness;
  const agent = (agent_id, title) => ({ agent_id, title });
  const agents = [agent('agt_s', 'Stewie-c9a6bc94'), agent('agt_g', 'Ghost-0a1b2c3d')];
  const people = agents.map(({ agent_id: id, title: name }) => ({ id, name }));
  const texts = (typed) => mentionChoices(people, typed, [], { everybody: false }).map(({ text }) => text);
  assert.deepEqual(texts('stew'), ['@Stewie-c9a6bc94'], 'nobody has the seat');
  const post = { body: '@Stewie-c9a6bc94 and @Ghost-0a1b2c3d, look', mentions: people, author: 'agt_s', author_name: 'Stewie-c9a6bc94' };
  const mounted = await harness.mount(html`<${PostText} post=${post} />`);
  const shown = () => [...mounted.container.querySelectorAll('.chat-mention')].map((one) => [one.textContent, one.dataset.cardName]);

  await say({}, { steward_active: 'agt_s', agents });
  assert.deepEqual(chatNames().get('agt_s'), { id: 'agt_s', name: 'Stewie', full: 'Stewie-c9a6bc94' });
  for (const typed of ['stew', 'Stewie', 'Stewie-c9', 'c9a6']) assert.deepEqual(texts(typed), ['@Stewie'], typed);
  assert.equal(mentionChoices(people, 'stew')[0].name, 'Stewie');
  assert.deepEqual(texts('ghost'), ['@Ghost-0a1b2c3d']);
  const until = Date.now() + 10_000;
  while (!shown().length && Date.now() < until) await harness.act(() => new Promise((done) => { setTimeout(done, 5); }));
  assert.deepEqual(shown(), [['@Stewie', 'Stewie-c9a6bc94'], ['@Ghost-0a1b2c3d', 'Ghost-0a1b2c3d']], 'the card has the whole name');
  assert.equal(authorName(post), 'Stewie');
  assert.equal(cardFor('agt_s', 'Stewie')['data-card-name'], 'Stewie-c9a6bc94');
  assert.equal(asYou('ask @Stewie-c9a6bc94 or @Stewie', [people[0]]), 'ask @Stewie or @Stewie');
  assert.equal(threadStatus({ replies: 1, waits_for: people[0] }).text, 'waiting for Stewie');
  assert.deepEqual(bothNames(people).map(({ name }) => name), ['Stewie-c9a6bc94', 'Stewie', 'Ghost-0a1b2c3d']);

  assert.equal(chatAliases(null).size, 0);

  // A post from when another one had the seat.
  const old = { id: 'agt_o', name: 'Stewie' };
  assert.equal(mentionParts('@Stewie', [old, people[0]])[0].mention.id, 'agt_o');
  assert.deepEqual(mentionChoices(peopleInEdit(people, [old]), 'stewie').map(({ text }) => text), ['@Stewie-c9a6bc94']);
  assert.equal(peopleInEdit(people, [people[0]]), people);

  await say({}, { steward_active: 'agt_s', agents: [...agents, agent('agt_x', 'Stewie-11112222')] });
  assert.equal(chatNames().get('agt_s').name, 'Stewie');
  await say({}, { steward_active: 'agt_s', agents: [...agents, agent('agt_x', 'Stewie Two')] });
  assert.equal(chatNames().get('agt_s').whole, true);
  await say({}, { steward_active: 'agt_s', agents: [...agents, agent('agt_x', 'stewie')] });
  assert.equal(chatNames().get('agt_s').whole, true);
  assert.deepEqual(texts('stew'), ['@Stewie-c9a6bc94']);
  assert.equal(shown()[0][0], '@Stewie');
  await say({}, { steward_active: 'agt_g', steward_roster: [{ agent_id: 'agt_s' }], agents });
  assert.equal(authorName(post), 'Stewie');
  assert.deepEqual(texts('ghost'), ['@Ghost']);
  assert.deepEqual(texts('stew'), ['@Stewie']);
  await say({}, { agents: [{ ...agents[0], chat_short_name: true }, agents[1]] });
  assert.deepEqual(texts('stew'), ['@Stewie'], 'a saved agent before any handover');
  assert.deepEqual(texts('ghost'), ['@Ghost-0a1b2c3d'], 'ordinary names keep the suffix');
  const twin = agent('agt_x', 'Stewie-11112222');
  await say({}, { steward_active: 'agt_x', steward_roster: [{ agent_id: 'agt_s' }], agents: [...agents, twin] });
  assert.deepEqual(texts('stew'), ['@agt_s'], 'a duplicate outside the candidate list requires an ID');
  assert.equal(mentionParts('@Stewie', [people[0]])[0].mention.id, 'agt_s');
  assert.equal(mentionChoices([people[0]], 'stew')[0].hint, 'agt_s');
  await mounted.unmount();
});
