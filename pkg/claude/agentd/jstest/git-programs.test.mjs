import test from 'node:test';
import assert from 'node:assert/strict';
import { createPreactHarness } from './preact-harness.mjs';

const REPO = '/work/app/.git';
const hook = (id, over = {}) => ({ id, repo: REPO, kind: 'hook', name: 'post-checkout', fingerprint: `f${id}`, now: { content: 'echo one\n' }, ...over });

async function setup(t, programs = {}, given = {}) {
  const { leftOut = [], allowed = [], waiting = [] } = given;
  const harness = await createPreactHarness(t);
  const page = await harness.importDashboardModule('js/git-programs.js');
  const calls = [];
  const fetchImpl = async (path, options = {}) => {
    calls.push({ path, method: options.method || 'GET', body: options.body ? JSON.parse(options.body) : null });
    const reply = (status, body) => ({ ok: status < 400, status, json: async () => body });
    if (path === '/api/git-programs') return reply(200, { allowed, waiting, without_asking: given.without_asking });
    if (path.startsWith('/api/git-programs/worktree?')) return reply(200, { git_left_out: leftOut });
    const id = path.split('/')[3];
    if (options.method) return reply(200, {});
    return programs[id] ? reply(200, programs[id]) : reply(404, { error: 'this entry is gone' });
  };
  const settle = async (fn = () => {}) => {
    await harness.act(async () => { await fn(); });
    for (let i = 0; i < 3; i++) await harness.act(async () => { await new Promise((resolve) => setTimeout(resolve)); });
  };
  const show = async (name, props) => {
    const mounted = await harness.mount(harness.html`<${page[name]} fetchImpl=${fetchImpl} ...${props} />`);
    await settle();
    const root = mounted.container;
    const button = (label) => [...root.querySelectorAll('button')].find((b) => b.textContent.trim() === label);
    return { root, button, text: () => root.textContent.replace(/\s+/g, ' '), click: (label) => settle(() => harness.fireEvent(button(label), 'click')) };
  };
  return { page, calls, show, settle, harness };
}

test('what is not seen, or would turn the text around, is written out', async (t) => {
  const { page } = await setup(t);
  assert.deepEqual(page.visibleParts('a\tb\nå 日'), [{ text: 'a\tb\nå 日' }]);
  assert.deepEqual(page.visibleParts('a\u202eb'), [{ text: 'a' }, { mark: 'U+202E' }, { text: 'b' }]);
  for (const char of ['\r', '\u001b', '\u0000', '\u200b', '\u2066', '\u00a0', '\u2028', '\ufeff', '\u3164', '\ufe0f', '\u{e0041}', '\u115f', '\u2800', '\u0335', '\u20dd']) {
    assert.equal(page.visibleParts(`x${char}y`)[1].mark?.slice(0, 2), 'U+', JSON.stringify(char));
  }
});

test('the line names what is left out, and allowing sends the fingerprint that was shown', async (t) => {
  const programs = { 1: hook('1'), 2: hook('2', { kind: 'filter', name: 'filter.notes.smudge', now: { content: 'echo two\n' } }) };
  const { show, calls } = await setup(t, programs, { leftOut: [
    { id: '1', repo: REPO, kind: 'hook', name: 'post-checkout' }, { id: '2', repo: REPO, kind: 'filter', name: 'filter.notes.smudge' }] });
  const line = await show('NewWorktreeLeftOut', { repo: '/work/app' });
  assert.match(line.text(), /1 hook and 1 filter of this repository won't run in the new worktree until you allow them: post-checkout, filter\.notes\.smudge\..*You can start without them\./);
  await line.click('Look and allow');
  assert.match(line.text(), /outside the sandbox, with your rights/);
  assert.match(line.text(), /echo one/);
  assert.equal(line.root.querySelector('.git-program-content').closest('section'), null, 'the dashboard hides every section but the open tab');
  assert.equal(calls.filter((call) => call.method === 'POST').length, 0, 'looking allows nothing');
  await line.click('Allow this content');
  assert.deepEqual(calls.find((call) => call.method === 'POST'), { path: '/api/git-programs/1/allow', method: 'POST', body: { fingerprint: 'f1' } });
  assert.ok(line.button('Allowed').disabled, 'a second click finds nothing to allow');
  assert.match(line.text(), /echo one/, 'the next one comes only by Next');
  await line.click('Next');
  assert.match(line.text(), /echo two/);
  assert.match(line.text(), /1 filter of this repository won't run in the new worktree until you allow it/);
  await line.click('Allow this content');
  assert.ok(line.button('Allowed').disabled);
  await line.click('Close');
  assert.equal(line.root.textContent, '');
});

test('kinds are counted one by one', async (t) => {
  const { page } = await setup(t);
  const of = (...kinds) => page.leftOutSummary(kinds.map((kind) => ({ kind })));
  assert.equal(of('hook'), '1 hook');
  assert.equal(of('hook', 'filter', 'hook'), '2 hooks and 1 filter');
  assert.equal(of('hook', 'lfs', 'ssh_command'), '1 hook, 1 LFS setting and 1 SSH command');
});

test('one that failed is named with what it printed, as text', async (t) => {
  const { show } = await setup(t);
  const failed = await show('GitFailed', { failed: [{ kind: 'hook', name: 'post-checkout', exit_code: 3, output: '<b>no</b>\u001b[2J' }, { kind: 'filter', name: 'f', exit_code: -1 }] });
  assert.match(failed.text(), /The hook post-checkout failed with exit code 3\. The rest is done\..*The filter f did not run to its end\./);
  assert.doesNotMatch((await show('GitFailed', { failed: [{ kind: 'ssh_command', name: 'core.sshCommand', exit_code: 255 }], done: false })).text(), /The rest is done/);
  assert.match(failed.text(), /<b>no<\/b>U\+001B\[2J/);
  assert.equal(failed.root.querySelector('b'), null);
  assert.equal(failed.root.querySelectorAll('details').length, 1, 'no place for output where there is none');
});

test('a notice says what failed, once for worktrees that came out alike', async (t) => {
  const { page } = await setup(t);
  const failed = { git_failed: [{ kind: 'hook', name: 'post-checkout', exit_code: 3, output: 'a\nb\nc\nno \u202e disk\n' }], git_left_out: [{ kind: 'hook', name: 'x' }] };
  assert.equal(page.gitTroubleText({}, undefined, { git_left_out: failed.git_left_out }), '');
  assert.equal(page.gitTroubleText(failed, failed), 'The hook post-checkout failed with exit code 3; the worktree is there all the same. It said: b / c / no [U+202E] disk');
  assert.match(page.gitTroubleText({ git_lfs_missing: true }), /placeholders in their place\.$/);
  assert.match(page.gitTroubleText({ git_left_out_count: 2 }), /^2 of the repository's hooks and filters did not run: only the operator of that machine/);
});

test('nothing is said when nothing is left out, or no folder is chosen', async (t) => {
  const { show, calls } = await setup(t);
  assert.equal((await show('NewWorktreeLeftOut', { repo: '/work/app' })).root.textContent, '');
  const before = calls.length;
  assert.equal((await show('NewWorktreeLeftOut', { repo: '' })).root.textContent, '');
  assert.equal(calls.length, before);
});

test('a changed one shows what changed, and what it calls besides itself', async (t) => {
  const { show } = await setup(t, { 1: hook('1', { before: { content: 'echo zero\n' }, calls_more: ['./tools/x'] }) });
  const dialog = await show('GitProgramDialog', { ids: ['1'], onClose() {} });
  assert.deepEqual([...dialog.root.querySelectorAll('.dl.del, .dl.add')].map((line) => line.textContent), ['- echo zero', '+ echo one']);
  assert.match(dialog.text(), /Repository\/work\/appYou allowed it before, and it has changed since/);
  assert.match(dialog.text(), /which can change without a new question.*\.\/tools\/x/);
  await dialog.click('Show only the new text');
  assert.equal(dialog.root.querySelectorAll('.dl').length, 0);
});

test('a hook from the configuration says when it runs, and that it is a setting', async (t) => {
  const { show } = await setup(t, { 1: hook('1', { name: 'post-merge hook.tidy.up.command' }), 2: hook('2') });
  const dialog = await show('GitProgramDialog', { ids: ['1', '2'], onClose() {} });
  assert.match(dialog.text(), /each time tclaude pulls this repository\..*Setting\s*1 line/);
  assert.match(dialog.text(), /files of this repository that aren't shown here/);
  await dialog.click('Next');
  assert.match(dialog.text(), /each time tclaude makes a worktree.*Content\s*1 line/);
  assert.doesNotMatch(dialog.text(), /aren't shown here/, 'a hook is shown whole');
});

test('what went wrong with the worktree is in the last notice, once', async (t) => {
  const harness = await createPreactHarness(t);
  const failed = { path: '/w', git_failed: [{ kind: 'hook', name: 'post-checkout', exit_code: 3, output: 'no room\n' }] };
  const fetchImpl = async (url) => ({ ok: true, status: 200, text: async () => JSON.stringify(String(url).endsWith('/api/worktrees') ? failed : {}), json: async () => (String(url).endsWith('/api/worktrees') ? failed : {}) });
  const notices = [];
  const deps = { fetchImpl, refresh: async () => {}, notify: (text, error) => notices.push([text, !!error]) };
  const { createAgentSpawnActions } = await harness.importDashboardModule('js/agent-spawn-actions.js');
  const spawn = createAgentSpawnActions(deps);
  await spawn.resolveWorktree({ worktree: '__new__', wtRepo: '/repo', worktreeBranch: 'w' }, { phase: 'ready', repo: '/repo', repoRoot: '/repo', worktrees: [] });
  await spawn.complete({}, { name: 'one', group: 'g' });
  await spawn.complete({}, { name: 'two', group: 'g' });
  const said = 'The hook post-checkout failed with exit code 3; the worktree is there all the same. It said: no room';
  assert.deepEqual(notices.splice(0), [[`spawned one → g. ${said}`, true], ['spawned two → g', false]]);

  const { createActionDialogActions } = await harness.importDashboardModule('js/action-dialog-actions.js');
  const dialog = createActionDialogActions({ ...deps, state: { close() {} } });
  await dialog.createWorktree({ repo: '/repo', branch: 'w' });
  await dialog.cloneAgent({ conv: 'c', label: 'elsewhere', full: true, cwd: '/other' });
  await dialog.cloneAgent({ conv: 'c', label: 'one', full: true, cwd: '/w' });
  await dialog.cloneAgent({ conv: 'c', label: 'two', full: true, cwd: '/w' });
  assert.deepEqual(notices.splice(0), [['cloned elsewhere', false], [`cloned one. ${said}`, true], ['cloned two', false]]);

  const { createRemoteSpawnActions, normalizeRemoteSpawnOptions } = await harness.importDashboardModule('js/agent-spawn-remote.js');
  const options = normalizeRemoteSpawnOptions({ approval: 'automatic', overrides: { cwd: true, worktree: true } });
  const remote = createRemoteSpawnActions({}, { node: 'forge', group: 'g', api: {}, options },
    { notify: deps.notify, peerFetch: async () => ({ ok: true, status: 200, json: async () => ({ path: '/w', git_left_out_count: 1 }) }) });
  await remote.resolveWorktree({ worktree: '__new__', wtRepo: '/repo', worktreeBranch: 'w' }, { phase: 'ready', repo: '/repo', repoRoot: '/repo', worktrees: [] });
  await remote.complete({ status: 'approved' });
  assert.match(notices[0][0], /sent to forge\. 1 of the repository's hooks and filters did not run/);
});

test('a deployment says all that went wrong at the end, and nothing of another worktree', async (t) => {
  const harness = await createPreactHarness(t);
  const { createManagementActions } = await harness.importDashboardModule('js/management-actions.js');
  const notices = [];
  const outcome = { path: '/w', git_failed: [{ kind: 'hook', name: 'post-checkout', exit_code: 3 }] };
  const actions = createManagementActions({
    state: { closeDialog() {}, closeTemplateManager() {} }, refresh: async () => {}, notify: (text) => notices.push(text), onGroupDeployed() {},
    templateAPI: { createWorktree: async () => outcome, deployTemplate: async () => ({ group: 'g', spawned: 1, failed: 2, agents: [], pattern_errors: ['x'] }) },
  });
  await actions.createDeployWorktree({ repo: '/repo', branch: 'w' });
  await actions.deployTemplate('team', 'deploy', { group_name: 'g', cwd: '/other' });
  assert.doesNotMatch(notices.splice(0).join(), /post-checkout/);
  await actions.deployTemplate('team', 'deploy', { group_name: 'g', cwd: '/w' });
  assert.match(notices.at(-1), /^g: 1 spawned, 2 failed — check the group\. Work pattern: 1 step not sent\. The hook post-checkout failed/);
});

test('what can never be allowed says why, and offers nothing', async (t) => {
  const { show } = await setup(t);
  const never = [{ repo: REPO, kind: 'filter', name: 'filter.up.smudge', name_in_command: true }, { repo: REPO, kind: 'lfs', name: 'lfs.x' }];
  const line = await show('GitLeftOut', { notes: never, where: 'in the new worktree' });
  assert.match(line.text(), /^1 filter and 1 LFS setting of this repository won't run in the new worktree and can't be allowed: filter\.up\.smudge, lfs\.x\. It puts the file's name into a command\. Put it into a script and give that %f as an argument\. tclaude fetches/);
  assert.equal(line.root.querySelector('button'), null);
  const both = await show('GitLeftOut', { notes: [{ id: '1', repo: REPO, kind: 'hook', name: 'post-checkout' }, { id: '2', repo: REPO, kind: 'hook', name: 'post-merge', binary: true }, never[0]], done: true });
  assert.match(both.text(), /^Left out: 1 hook of this repository: post-checkout\. Left out: 1 hook and 1 filter of this repository that can't be allowed: post-merge, filter\.up\.smudge\./);
  assert.equal(both.root.querySelectorAll('button').length, 1);
});

test('a line whose file is shown has nothing more to say', async (t) => {
  const { show } = await setup(t, { 1: hook('1', { kind: 'filter', name: 'filter.x.smudge', now: { content: 'sh tools/x', file: 'tools/x', file_content: 'cat\n' } }) });
  const dialog = await show('GitProgramDialog', { ids: ['1'], onClose() {} });
  assert.match(dialog.text(), /What it calls runs too, also this repository's other hooks, scripts and filters\./);
  assert.doesNotMatch(dialog.text(), /aren't shown here/);
});

test('a text of many lines is shown whole instead of compared', async (t) => {
  const { show } = await setup(t, { 1: hook('1', { now: { content: '\n'.repeat(60000) }, before: { content: '\n'.repeat(59999) } }) });
  const dialog = await show('GitProgramDialog', { ids: ['1'], onClose() {} });
  assert.match(dialog.text(), /too much to show line by line/);
  assert.equal(dialog.root.querySelectorAll('.dl').length, 0);
});

for (const refused of ['too_long', 'binary']) {
  test(`what cannot be shown cannot be allowed: ${refused}`, async (t) => {
    const { show } = await setup(t, { 1: hook('1', { refused, now: { content: '' } }) });
    const dialog = await show('GitProgramDialog', { ids: ['1'], onClose() {} });
    assert.match(dialog.text(), /can't be allowed/);
    assert.equal(dialog.button('Allow this content'), undefined);
  });
}

test('Config lists what is allowed and takes it back after a question', async (t) => {
  const { show, calls } = await setup(t, {}, { allowed: [hook('1', { name: 'post\u202e-checkout', allowed_at: '2026-12-01T10:00:00Z' }), hook('3', { name: 'post\u202e-checkout', allowed_at: '2026-12-02T10:00:00Z' })], waiting: [hook('2', { name: 'post-merge', changed: true }), hook('4', { name: 'big', refused: 'too_long' })] });
  const asked = [];
  const list = await show('GitProgramList', { confirm: async (question) => { asked.push(question); return asked.length > 1; } });
  assert.match(list.text(), /Waiting for you.*post-merge hook, changed since you allowed it.*Allowed.*postU\+202E-checkout/);
  assert.match(list.text(), /big hook, can't be allowed\S*\s*Look(?! and)/);
  assert.equal(list.text().match(/version f[13]/g).length, 2, 'two contents of one hook are told apart');
  await list.click('Take back');
  assert.equal(calls.filter((call) => call.method === 'DELETE').length, 0);
  assert.doesNotMatch(asked[0].body, /\u202e/);
  assert.match(asked[0].body, /Other content of it that you allowed stays allowed/);
  await list.click('Take back');
  assert.equal(calls.find((call) => call.method === 'DELETE').path, '/api/git-programs/1');
});

test('keys in the dialog stay there, whatever the dialog around does on them', async (t) => {
  const harness = await createPreactHarness(t);
  const { GitLeftOut } = await harness.importDashboardModule('js/git-programs.js');
  const { Dialog } = await harness.importDashboardModule('js/ui-dialog.js');
  const did = [];
  const fetchImpl = async () => ({ ok: true, status: 200, json: async () => hook('1') });
  const mounted = await harness.mount(harness.html`<${Dialog} id="outer-modal" title="Outer" onClose=${() => did.push('close')}
    onSubmitEnter=${() => did.push('enter')} onSubmitHotkey=${() => did.push('submit')}>
    <p>text</p><${GitLeftOut} notes=${[{ id: '1', kind: 'hook', name: 'post-merge' }]} fetchImpl=${fetchImpl} /></${Dialog}>`);
  const press = (element, init) => harness.act(async () => { harness.fireEvent(element, 'keydown', { key: 'Enter', cancelable: true, ...init }); });
  const find = (label) => [...mounted.container.querySelectorAll('button')].find((b) => b.textContent.trim() === label);
  await press(find('Look and allow'));
  assert.deepEqual(did, []);
  await harness.act(async () => { harness.fireEvent(find('Look and allow'), 'click'); });
  for (let i = 0; i < 3; i++) await harness.act(async () => { await new Promise((resolve) => setTimeout(resolve)); });
  await press(find('Not now'));
  await press(find('Not now'), { ctrlKey: true });
  assert.deepEqual(did, []);
  await harness.act(async () => { harness.fireEvent(find('Not now'), 'click'); });
  await press(mounted.container.querySelector('p'), { ctrlKey: true });
  assert.deepEqual(did, ['submit'], 'alone again, the outer dialog has its keys');
});

test('the switch for running without asking asks once itself, and shows what holds', async (t) => {
  const answer = { allowed: [hook('1')], waiting: [hook('2', { name: 'post-merge' })], without_asking: false };
  const { show, calls, settle, harness } = await setup(t, {}, answer);
  let yes = false;
  const list = await show('GitProgramList', { confirm: async () => yes });
  const puts = () => calls.filter((call) => call.method === 'PUT').map((call) => call.path);
  const flip = async (on) => {
    const input = list.root.querySelector('input[role=switch]');
    input.checked = on;
    await settle(() => harness.fireEvent(input, 'change'));
  };
  const shown = () => list.root.querySelector('input[role=switch]').checked;
  await flip(true);
  assert.deepEqual([puts(), shown()], [[], false], 'a no leaves it off');
  yes = true;
  answer.without_asking = true;
  await flip(true);
  assert.deepEqual([puts(), shown()], [['/api/git-programs/without-asking'], true]);
  assert.match(list.text(), /On: nothing is left out/);
  assert.match(list.text(), /post-checkout/);
  assert.doesNotMatch(list.text(), /Waiting for you|post-merge/);
  yes = false;
  answer.without_asking = false;
  await flip(false);
  assert.equal(puts().length, 2, 'off needs no question');
  assert.equal(shown(), false);
  assert.match(list.text(), /Waiting for you.*post-merge/);
});

const line = (id, end, over = {}) => ({ id, repo: REPO, kind: 'filter', name: `filter.notes.${end}`, fingerprint: `f${id}`, now: { content: `tool ${end}\n` }, ...over });

test('both lines of a filter are one thing to look at and allow', async (t) => {
  const notes = [line('1', 'smudge'), line('2', 'clean'), hook('3')];
  const { show, calls } = await setup(t, { 1: notes[0], 2: notes[1], 3: notes[2] }, { leftOut: notes });
  const form = await show('NewWorktreeLeftOut', { repo: '/work/app' });
  assert.match(form.text(), /^1 filter and 1 hook of this repository won't run in the new worktree until you allow them: filter\.notes, post-checkout\./);
  await form.click('Look and allow');
  assert.match(form.text(), /1 of 2/);
  assert.match(form.text(), /filterfilter\.notes.*runs only when both are allowed.*Setting smudge1 line\s*tool smudge\s*Setting clean1 line\s*tool clean/);
  await form.click('Allow this content');
  assert.deepEqual(calls.filter((call) => call.method === 'POST').map((call) => [call.path, call.body.fingerprint]),
    [['/api/git-programs/1/allow', 'f1'], ['/api/git-programs/2/allow', 'f2']]);
  assert.match(form.text(), /^1 hook of this repository won't run/);
  await form.click('Next');
  assert.match(form.text(), /echo one/);
});

test('of a filter with one line allowed only the other is sent, and both are shown', async (t) => {
  const { show, calls } = await setup(t, { 1: line('1', 'smudge', { allowed_at: '2026-12-01T10:00:00Z' }), 2: line('2', 'clean') });
  const dialog = await show('GitProgramDialog', { ids: [['1', '2']], onClose() {} });
  assert.match(dialog.text(), /tool smudge.*tool clean/);
  await dialog.click('Allow this content');
  assert.deepEqual(calls.filter((call) => call.method === 'POST').map((call) => call.path), ['/api/git-programs/2/allow']);
});

test('a filter with a line that can never be allowed is not offered', async (t) => {
  const { show, page } = await setup(t, { 1: line('1', 'smudge'), 2: line('2', 'clean', { refused: 'binary' }) });
  const never = await show('GitLeftOut', { notes: [line('1', 'smudge'), line(undefined, 'clean', { name_in_command: true })], where: 'in the new worktree' });
  assert.match(never.text(), /^1 filter of this repository won't run in the new worktree and can't be allowed: filter\.notes\. It puts the file's name into a command/);
  assert.equal(never.root.querySelector('button'), null);
  const dialog = await show('GitProgramDialog', { ids: [['1', '2']], onClose() {} });
  assert.match(dialog.text(), /can't be allowed/);
  assert.equal(dialog.button('Allow this content'), undefined);
  assert.deepEqual(page.oneEach([line('1', 'smudge'), line('2', 'clean', { repo: '/other/.git' }), line('3', 'process')]).map((one) => one.name),
    ['filter.notes.smudge', 'filter.notes.clean', 'filter.notes.process'], 'another repository, and a line that stands alone');
  const versions = page.oneEach([line('4', 'smudge'), line('3', 'smudge', { refused: 'binary' }), line('2', 'clean')]);
  assert.deepEqual(versions.map((one) => [one.name, one.ids, one.refused]), [['filter.notes', ['4', '2'], ''], ['filter.notes.smudge', ['3'], 'binary']], 'earlier content is a row of its own');
});

test('Config: a filter that waits is one row, and what is allowed says that it needs both', async (t) => {
  const { show } = await setup(t, { 1: line('1', 'smudge'), 2: line('2', 'clean') }, { waiting: [line('1', 'smudge'), line('2', 'clean', { changed: true })],
    allowed: [line('3', 'clean', { repo: '/b/.git', allowed_at: '2026-12-01T10:00:00Z' })] });
  const list = await show('GitProgramList', {});
  assert.match(list.text(), /Waiting for you\s*filter\.notes filter, changed since you allowed it.*Allowed\s*A filter runs only while both of its lines, smudge and clean, are allowed\.\s*filter\.notes\.clean/);
  await list.click('Look and allow');
  assert.match(list.text(), /tool smudge.*tool clean/);
});
