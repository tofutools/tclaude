import test from 'node:test';
import assert from 'node:assert/strict';
import { createPreactHarness } from './preact-harness.mjs';

test('100-repository dialog retains hidden selections and freezes the submitted options', async (t) => {
  const harness = await createPreactHarness(t);
  const { GitRepositoriesDialog } = await harness.importDashboardModule('js/git-repositories-island.js');
  const repos = Array.from({ length: 100 }, (_, i) => ({
    name: `repo-${i}`, path: `/repo-${i}`, groups: ['team'], branch: 'feature', default_branch: 'main', dirty: false,
  }));
  let submitted;
  let finish;
  const pending = new Promise((resolve) => { finish = resolve; });
  const host = harness.document.body.appendChild(harness.document.createElement('div'));
  await harness.mount(harness.html`<${GitRepositoriesDialog} current=${{ mode: 'pull', group: 'team' }} state=${{ close() {} }} actions=${{
    scan: async () => ({ repos, issues: [] }),
    run: async (requests) => { submitted = requests; await pending; },
  }} />`, host);
  await harness.act(async () => { await Promise.resolve(); });
  assert.equal(host.querySelectorAll('.git-repo-row').length, 100);
  const options = host.querySelectorAll('.git-repos-options input');
  assert.equal(options[0].checked ?? options[0].hasAttribute('checked'), true);
  assert.equal(options[1].checked ?? options[1].hasAttribute('checked'), false);
  await harness.input(host.querySelector('input[type=search]'), 'repo-99');
  assert.equal(host.querySelectorAll('.git-repo-row').length, 1);
  await harness.act(() => harness.fireEvent(host.querySelector('.git-repos-toolbar button'), 'click'));
  assert.match(host.querySelector('.git-repos-footer').textContent, /99 of 100 selected/);
  await harness.act(() => harness.fireEvent(host.querySelector('.git-repos-footer .git-repos-submit'), 'click'));
  assert.equal(submitted.length, 99);
  assert.equal(submitted.some((r) => r.path === '/repo-99'), false);
  assert.equal(submitted.every((r) => r.switch_default === true && r.discard === false && r.group === 'team'), true);
  assert.equal(host.querySelector('.git-repos-footer .git-repos-submit').disabled, true);
  assert.ok(host.querySelector('.theme-copy-wizard').textContent.includes('Summon'));
  await harness.act(async () => { finish(); await pending; });
});

for (const concurrency of [1, 7, 100, 101]) {
  test(`one batch request streams incremental progress with concurrency ${concurrency}`, async (t) => {
    const harness = await createPreactHarness(t);
    const { createGitRepositoriesActions } = await harness.importDashboardModule('js/git-repositories-actions.js');
    let stream;
    let calls = 0;
    const actions = createGitRepositoriesActions({ fetchImpl: async (url, init) => {
      calls++;
      assert.equal(url, '/api/git-repositories/batch');
      assert.equal(JSON.parse(init.body).concurrency, concurrency <= 100 ? concurrency : 4);
      return new Response(new ReadableStream({ start(controller) { stream = controller; } }));
    } });
    const results = [];
    const run = actions.run([{path:'/one'}, {path:'/two'}], result => results.push(result), concurrency);
    await new Promise(resolve => setImmediate(resolve));
    const bytes = new TextEncoder().encode(JSON.stringify({path:'/one',status:'updated',detail:'Förnyad'}) + '\n');
    for (const byte of bytes) stream.enqueue(new Uint8Array([byte]));
    await new Promise(resolve => setImmediate(resolve));
    assert.deepEqual(results, [{path:'/one',status:'updated',detail:'Förnyad'}], 'progress visible before stream closes');
    stream.enqueue(new TextEncoder().encode('{"path":"/two","status":"failed"}\n{"status":"complete"}\n'));
    stream.close();
    await run;
    assert.equal(calls, 1);
    assert.equal(results.length, 2);
  });
}

test('interrupted batch preserves completed rows and does not retry mutations', async (t) => {
  const harness = await createPreactHarness(t);
  const { createGitRepositoriesActions } = await harness.importDashboardModule('js/git-repositories-actions.js');
  let calls = 0;
  const actions = createGitRepositoriesActions({ fetchImpl: async () => {
    calls++;
    return new Response('{"path":"/one","status":"updated"}\n{"path":');
  } });
  const results = [];
  await assert.rejects(actions.run([{path:'/one'}, {path:'/two'}], r => results.push(r)), /mid-record/);
  assert.equal(calls, 1);
  assert.deepEqual(results.map(r => [r.path,r.status]), [['/one','updated'], ['/two','failed']]);
  assert.match(results[1].detail, /Check the checkout before retrying/);
});

test('palette exposes all/group Git commands in plain and wizard modes', async (t) => {
  const harness = await createPreactHarness(t);
  await harness.replaceDashboardModule('js/dashboard.js', `export let lastSnapshot = null; export function setLastSnapshot(v) { lastSnapshot=v; } export function webTerminalDefault() { return false; }`);
  const { buildCommands } = await harness.importDashboardModule('js/palette.js');
  const { registerGitRepositoriesController } = await harness.importDashboardModule('js/git-repositories-controller.js');
  const calls = [];
  t.after(registerGitRepositoriesController({ open: (...args) => calls.push(args) }));
  for (const wizard of [false, true]) {
    harness.document.body.classList.toggle('wizard', wizard);
    const commands = buildCommands({ groups: [{ name: 'tclaude', agents: [] }], agents: [] });
    const git = commands.filter((c) => c.keywords?.startsWith('git pull ') || c.keywords?.startsWith('git sync '));
    assert.equal(git.length, 4);
    git.forEach((command) => command.run());
  }
  assert.deepEqual(calls, [
    ['pull', '', ''], ['sync', '', ''], ['pull', 'tclaude', ''], ['sync', 'tclaude', ''],
    ['pull', '', ''], ['sync', '', ''], ['pull', 'tclaude', ''], ['sync', 'tclaude', ''],
  ]);
});

for (const modifier of ['ctrlKey', 'metaKey']) {
  for (const wizard of [false, true]) {
    test(`${modifier}+Enter submits once and Escape respects the running batch (${wizard ? 'wizard' : 'plain'})`, async (t) => {
      const harness = await createPreactHarness(t);
      harness.document.body.classList.toggle('wizard', wizard);
      const { GitRepositoriesDialog } = await harness.importDashboardModule('js/git-repositories-island.js');
      let resolveScan;
      const scan = new Promise((resolve) => { resolveScan = resolve; });
      let finish;
      const pending = new Promise((resolve) => { finish = resolve; });
      let submissions = 0;
      let closes = 0;
      const host = harness.document.body.appendChild(harness.document.createElement('div'));
      await harness.mount(harness.html`<${GitRepositoriesDialog} current=${{ mode: 'pull', group: '' }}
        state=${{ close: () => { closes++; } }} actions=${{
          scan: () => scan,
          run: async () => { submissions++; await pending; },
        }} />`, host);
      const press = async (key, mods = {}) => {
        const event = new harness.window.Event('keydown', { bubbles: true, cancelable: true });
        Object.entries({ key, ...mods }).forEach(([name, value]) => Object.defineProperty(event, name, { value }));
        await harness.act(() => host.querySelector('input[type=search]').dispatchEvent(event));
      };
      await press('Enter', { [modifier]: true });
      assert.equal(submissions, 0, 'loading cannot submit');
      await harness.act(async () => {
        resolveScan({ repos: [{ name: 'repo', path: '/repo', groups: ['team'], branch: 'main', default_branch: 'main' }], issues: [] });
        await scan;
      });
      await harness.act(() => harness.fireEvent(host.querySelector('.git-repos-toolbar button'), 'click'));
      await press('Enter', { [modifier]: true });
      assert.equal(submissions, 0, 'empty selection cannot submit');
      await harness.act(() => harness.fireEvent(host.querySelector('.git-repos-toolbar button'), 'click'));
      await press('Enter');
      assert.equal(submissions, 0, 'plain Enter cannot submit');
      assert.equal(closes, 0, 'plain Enter cannot close before completion');
      await press('Enter', { [modifier]: true, isComposing: true });
      assert.equal(submissions, 0, 'IME composition cannot submit');
      await press('Enter', { [modifier]: true });
      assert.equal(submissions, 1);
      await press('Enter', { [modifier]: true });
      await press('Enter');
      await press('Escape');
      assert.equal(submissions, 1, 'busy shortcut cannot start a second batch');
      assert.equal(closes, 0, 'busy Escape cannot hide the batch');
      await harness.act(async () => { finish(); await pending; });
      await press('Enter', { [modifier]: true, isComposing: true });
      await press('Enter', { isComposing: true });
      assert.equal(closes, 0, 'IME composition cannot close the results');
      await press('Enter', { [modifier]: true });
      assert.equal(submissions, 1, 'completed batch cannot be submitted again');
      assert.equal(closes, 1, 'modified Enter closes the results');
      await press('Enter');
      assert.equal(closes, 2, 'plain Enter closes the results');
      await press('Escape');
      assert.equal(closes, 3, 'Escape closes the results');
    });
  }
}

for (const wizard of [false, true]) {
  test(`parallel update choice persists and is passed to the batch (${wizard ? 'wizard' : 'plain'})`, async (t) => {
    const harness = await createPreactHarness(t);
    harness.document.body.classList.toggle('wizard', wizard);
    const stored = new Map();
    t.mock.method(globalThis, 'fetch', async (_url, options = {}) => {
      if (options.method === 'POST') {
        const { key, value } = JSON.parse(options.body);
        stored.set(key, value);
      }
      return new Response(JSON.stringify(Object.fromEntries(stored)));
    });
    const { dashPrefs, initDashPrefs } = await harness.importDashboardModule('js/prefs.js');
    await initDashPrefs();
    const { GitRepositoriesDialog } = await harness.importDashboardModule('js/git-repositories-island.js');
    const { readGitConcurrency } = await harness.importDashboardModule('js/git-repositories-actions.js');
    let submitted;
    let finish;
    const pending = new Promise((resolve) => { finish = resolve; });
    const host = harness.document.body.appendChild(harness.document.createElement('div'));
    const mount = async (key) => {
      await harness.mount(harness.html`<${GitRepositoriesDialog} key=${key} current=${{ mode: 'pull', group: '' }} state=${{ close() {} }} actions=${{
        scan: async () => ({ repos: [{ name: 'repo', path: '/repo', groups: [], branch: 'main' }], issues: [] }),
        run: async (_requests, _onResult, concurrency) => { submitted = concurrency; await pending; },
      }} />`, host);
      await harness.act(async () => { await Promise.resolve(); });
    };
    await mount(1);
    assert.equal(readGitConcurrency(), 4);
    const select = host.querySelector('select');
    assert.equal(select.options.length, 100);
    select.querySelector('option[value="100"]').selected = true;
    await harness.act(() => harness.fireEvent(select, 'change'));
    assert.equal(readGitConcurrency(), 100);
    harness.window.dispatchEvent(new harness.window.Event('pagehide'));
    assert.equal(stored.get('tclaude.dash.git.concurrency'), '100');
    await initDashPrefs();
    await mount(2);
    // LinkeDOM does not reflect controlled select.value on option.selected.
    // Submitting the remounted dialog verifies its restored state instead.
    await harness.act(() => harness.fireEvent(host.querySelector('.git-repos-submit'), 'click'));
    assert.equal(submitted, 100);
    assert.equal(host.querySelector('select').disabled, true);
    await harness.act(async () => { finish(); await pending; });
    dashPrefs.setItem('tclaude.dash.git.concurrency', 'bad');
    assert.equal(readGitConcurrency(), 4);
    harness.window.dispatchEvent(new harness.window.Event('pagehide'));
  });
}

test('palette opens a web terminal in a group home dir only when the group has one', async (t) => {
  const harness = await createPreactHarness(t);
  await harness.replaceDashboardModule('js/dashboard.js', `export let lastSnapshot = null; export function setLastSnapshot(v) { lastSnapshot=v; } export function webTerminalDefault() { return false; }`);
  const { buildCommands } = await harness.importDashboardModule('js/palette.js');
  const { registerTerminalShellController } = await harness.importDashboardModule('js/terminals-tab.js');
  const opened = [];
  t.after(registerTerminalShellController({ openPane: (seed) => { opened.push([seed.ws, seed.label, seed.key]); return seed; } }));
  for (const wizard of [false, true]) {
    harness.document.body.classList.toggle('wizard', wizard);
    const commands = buildCommands({
      groups: [{ name: 'tclaude', default_cwd: ' ~/git/tclaude ', agents: [] }, { name: 'homeless', agents: [] }],
      agents: [],
    });
    const term = commands.filter((c) => c.keywords?.startsWith('open terminal shell'));
    assert.equal(term.length, 1);
    assert.match(term[0].label, wizard ? /Open party portal: tclaude/ : /Open terminal in group: tclaude/);
    assert.match(term[0].hint, /~\/git\/tclaude$/);
    term[0].run();
  }
  await new Promise((resolve) => setTimeout(resolve, 0));
  const want = ['/api/group-term-ws/tclaude', 'tclaude', 'groupterm:tclaude'];
  assert.deepEqual(opened, [want, want]);
});

test("another node's group scans and cleans its checkouts and worktrees there", async (t) => {
  const harness = await createPreactHarness(t);
  const { createGitRepositoriesActions } = await harness.importDashboardModule('js/git-repositories-actions.js');
  const { createWorktreeCleanupActions } = await harness.importDashboardModule('js/worktree-cleanup-actions.js');
  const urls = [];
  const fetchImpl = async (url) => { urls.push(url); return new Response('{"repos":[],"issues":[]}', { status: 200 }); };
  const node = 'inst_abcdefghijklmnop';
  await createGitRepositoriesActions({ fetchImpl }).scan('crew', undefined, node);
  const worktrees = createWorktreeCleanupActions({ fetchImpl });
  await worktrees.scan('crew', node);
  await worktrees.scan('crew');
  assert.deepEqual(urls, [`/api/peer/${node}/git-repositories?group=crew`, `/api/peer/${node}/groups/crew/worktrees`, '/api/groups/crew/worktrees']);
});

test('a finished pull says what was left out, failed and is missing', async (t) => {
  const harness = await createPreactHarness(t);
  const { GitRepositoriesDialog } = await harness.importDashboardModule('js/git-repositories-island.js');
  const repo = (name) => ({ name, path: `/${name}`, groups: ['team'], branch: 'main', default_branch: 'main', dirty: false });
  const host = harness.document.body.appendChild(harness.document.createElement('div'));
  await harness.mount(harness.html`<${GitRepositoriesDialog} current=${{ mode: 'pull', group: 'team' }} state=${{ close() {} }} actions=${{
    scan: async () => ({ repos: [repo('here'), repo('there'), repo('plain')], issues: [] }),
    run: async (requests, report) => {
      report({ path: '/here', status: 'updated', detail: '', git_left_out: [{ id: '1', repo: '/here/.git', kind: 'hook', name: 'post-merge' }], git_lfs_missing: true, git_lfs_missing_why: 'no route' });
      report({ path: '/there', status: 'updated', detail: '', git_left_out_count: 2 });
      report({ path: '/plain', status: 'updated', detail: '' });
    },
  }} />`, host);
  await harness.act(async () => { await Promise.resolve(); });
  await harness.act(() => harness.fireEvent(host.querySelector('.git-repos-footer .git-repos-submit'), 'click'));
  await harness.act(async () => { await Promise.resolve(); });
  const [here, there, plain] = [...host.querySelectorAll('.git-repo-entry')].map((entry) => entry.textContent);
  assert.match(here, /post-merge/);
  assert.match(here, /Git LFS files couldn't be fetched\. .* no route/);
  assert.match(there, /Its own machine's operator can allow them/);
  assert.doesNotMatch(plain, /Hooks|LFS|allow/);
});
