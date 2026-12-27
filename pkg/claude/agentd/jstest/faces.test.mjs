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
