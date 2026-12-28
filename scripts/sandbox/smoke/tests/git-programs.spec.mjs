// Hooks and filters of a repository, from the new agent form to the worktree,
// with the repositories of scripts/sandbox/git-repos.sh. What ran is looked up
// in the files, not taken from the page.
//
//   scripts/sandbox/ui.sh smoke git-programs
//
// With SHOTS_DIR set it saves pictures of the line, the dialog, the notice, Config and the phone.
import { execFileSync } from 'node:child_process';
import { existsSync, readFileSync } from 'node:fs';
import { dirname, join, resolve } from 'node:path';
import { fileURLToPath } from 'node:url';
import { test, expect, devices } from '@playwright/test';

const here = dirname(fileURLToPath(import.meta.url));
const script = resolve(here, '../../git-repos.sh');
const work = readFileSync(resolve(here, '../../../../sandbox-out', process.env.SANDBOX_NAME, 'work'), 'utf8').trim();
const repos = join(work, 'home/repos');
const make = (what) => execFileSync(script, [what, repos], { encoding: 'utf8' });
const ran = (what) => make('ran').split('\n').filter((line) => line.startsWith(what)).length;
const words = (repo, branch) => readFileSync(`${repos}/${repo}-${branch}/words.txt`, 'utf8').trim();

test.describe.configure({ mode: 'serial' });
test.use({ actionTimeout: 8000 });
test.beforeAll(() => { if (!existsSync(repos)) make('make'); });

async function shot(target, name) {
  if (process.env.SHOTS_DIR) await target.screenshot({ path: `${process.env.SHOTS_DIR}/${name}.png` });
}

async function open(page, path) {
  await page.goto(path);
  await page.waitForFunction(() => !document.body.classList.contains('dashboard-booting'), null, { timeout: 60_000 });
}

// form fills in the new agent form for a new worktree of repo, and says what its line is.
async function form(page, repo, branch) {
  await open(page, '/groups/members');
  const box = page.locator('#groups-list .group-box[data-group-key="webshop"]');
  const toggle = box.locator(':scope > .group-summary > .group-toggle');
  if (await toggle.getAttribute('aria-expanded') !== 'true') await toggle.click();
  await box.locator('[data-act="spawn-agent"]').locator('visible=true').first().click();
  const dialog = page.locator('#agent-spawn-modal');
  await dialog.locator('#agent-spawn-name').fill(`${repo}-${branch}`);
  await dialog.locator('#agent-spawn-cwd').fill(`${repos}/${repo}`);
  const asked = page.waitForResponse((r) => r.url().includes('/api/git-programs/worktree') && decodeURIComponent(r.url()).endsWith(`/${repo}`));
  await dialog.locator('#agent-spawn-wt-repo').fill(`${repos}/${repo}`);
  await expect(dialog.locator('#agent-spawn-wt-sync')).toBeEnabled();
  await dialog.locator('#agent-spawn-wt-new-row').waitFor();
  await dialog.locator('#agent-spawn-wt-branch').fill(branch);
  await dialog.locator('#agent-spawn-wt-fetch').uncheck(); // the remote is a folder, which isn't fetched from
  await asked;
  return { dialog, line: dialog.locator('.git-left-out') };
}

async function start(page, dialog, repo, branch) {
  const made = page.waitForResponse((r) => r.url().endsWith('/api/worktrees') && r.request().method() === 'POST');
  await dialog.locator('#agent-spawn-submit').click();
  const answer = await (await made).json();
  await expect(dialog).toBeHidden({ timeout: 15_000 });
  expect(existsSync(`${repos}/${repo}-${branch}/words.txt`)).toBe(true);
  return answer;
}

// allow goes through the dialog, one look for each: it moves on only by Next.
async function allow(page, opener, name = '') {
  await opener.getByRole('button', { name: 'Look and allow' }).click();
  const box = page.locator('#git-program-modal');
  const next = box.getByRole('button', { name: 'Next' });
  for (;;) {
    await expect(box).toContainText('outside the sandbox, with your rights');
    if (name) await shot(page, name);
    await box.getByRole('button', { name: 'Allow this content' }).click();
    await expect(box.getByRole('button', { name: 'Allowed' })).toBeVisible();
    if (!await next.count() || await next.isDisabled()) break;
    await next.click();
  }
  await box.getByRole('button', { name: 'Close', exact: true }).last().click();
  await expect(box).toHaveCount(0);
}

test('nothing is said when there is nothing to allow', async ({ page }) => {
  for (const repo of ['plain', 'lfs']) {
    const { dialog, line } = await form(page, repo, 'one');
    await expect(line).toHaveCount(0);
    const answer = await start(page, dialog, repo, 'one');
    expect(answer.git_left_out).toBeUndefined();
    expect(answer.git_failed).toBeUndefined();
  }
  expect(readFileSync(`${repos}/lfs-one/picture.bin`).length).toBe(20000);
  expect(ran('')).toBe(1); // the empty last line
});

test('a hook runs once it is allowed', async ({ page }) => {
  let { dialog, line } = await form(page, 'hooks', 'one');
  await expect(line).toContainText('post-checkout');
  await expect(line).not.toContainText('post-merge');
  await line.evaluate((el) => el.scrollIntoView({ block: 'center' }));
  await shot(page, 'line');
  await start(page, dialog, 'hooks', 'one');
  expect(ran('hooks')).toBe(0);

  ({ dialog, line } = await form(page, 'hooks', 'two'));
  await allow(page, line, 'dialog');
  await expect(line).toHaveCount(0);
  await start(page, dialog, 'hooks', 'two');
  expect(make('ran')).toContain(`hooks post-checkout in ${repos}/hooks-two\n`);
  expect(ran('hooks')).toBe(1);
});

for (const repo of ['filter', 'script', 'all']) {
  test(`a filter runs once it is allowed: ${repo}`, async ({ page }) => {
    let { dialog, line } = await form(page, repo, 'one');
    await expect(line).toContainText('filter.capitals');
    await expect(line).not.toContainText('smudge');
    await expect(line).not.toContainText('lfs');
    await start(page, dialog, repo, 'one');
    expect(words(repo, 'one')).toBe(`some words of ${repo}`);
    ({ dialog, line } = await form(page, repo, 'two'));
    await line.getByRole('button', { name: 'Look and allow' }).click();
    const box = page.locator('#git-program-modal'); // both lines on one page
    await expect(box).toContainText('tr A-Z a-z');
    await expect(box).toContainText(repo === 'script' ? 'sh tools/capitals.sh' : 'tr a-z A-Z');
    if (repo === 'script') await shot(page, 'dialog-filter');
    await box.getByRole('button', { name: 'Not now' }).click();
    await allow(page, line);
    await start(page, dialog, repo, 'two');
    expect(words(repo, 'two')).toBe(`SOME WORDS OF ${repo.toUpperCase()}`);
    if (repo === 'all') expect(readFileSync(`${repos}/all-two/picture.bin`).length).toBe(20000);
  });
}

test('other content is another question', async ({ page }) => {
  for (const repo of ['changed', 'script']) {
    const { line } = await form(page, repo, 'before');
    if (await line.count()) await allow(page, line);
  }
  make('change');
  execFileSync('git', ['-C', `${repos}/script`, '-c', 'user.name=Ada', '-c', 'user.email=ada@example.invalid', 'commit', '-qam', 'Other content']);
  for (const repo of ['changed', 'script']) {
    const { dialog, line } = await form(page, repo, 'after');
    await expect(line).toContainText('(changed)');
    await start(page, dialog, repo, 'after');
  }
  expect(ran('changed')).toBe(0);
  expect(words('script', 'after')).toBe('some words of script');
});

test('a hook that fails is told, and the worktree is there', async ({ page }) => {
  const { dialog, line } = await form(page, 'fails', 'one');
  await allow(page, line);
  const answer = await start(page, dialog, 'fails', 'one');
  expect(answer.git_failed).toEqual([{ kind: 'hook', name: 'post-checkout', exit_code: 3, output: expect.stringContaining('no room left') }]);
  await expect(page.getByText(/^spawned fails-one.*failed with exit code 3.*no room left/)).toBeVisible();
  await shot(page, 'notice');
});

test('a clone and a deployment tell it too', async ({ page }) => {
  await open(page, '/groups/members');
  const box = page.locator('#groups-list .group-box[data-group-key="webshop"]');
  const toggle = box.locator(':scope > .group-summary > .group-toggle');
  if (await toggle.getAttribute('aria-expanded') !== 'true') await toggle.click();
  await box.locator('tbody tr', { hasText: 'fails-one' }).first().locator('.cog-glyph').first().click();
  await page.locator('[data-act="send-elsewhere"][data-mode="clone"]').locator('visible=true').click();
  await page.getByRole('radio', { name: /this node/ }).click();
  await page.locator('#lt-ok').click(); // Clone here…
  const clone = page.locator('#clone-agent-modal');
  await clone.locator('#clone-agent-worktree').click();
  await page.getByRole('option', { name: /create new worktree/ }).click();
  await clone.locator('#clone-agent-wt-branch').fill('cloned');
  await clone.locator('#clone-agent-submit').click();
  await expect(page.getByText(/^cloned fails-one.*failed with exit code 3.*no room left/)).toBeVisible({ timeout: 15_000 });
  expect(existsSync(`${repos}/fails-one-cloned/words.txt`)).toBe(true);

  await page.locator('[data-dock-act="manage-all"][data-dock-kind="templates"]').click();
  await page.locator('[data-tact="deploy"][data-template="feature-squad"]').click();
  await page.locator('#template-deploy-group').fill('squad');
  await page.locator('#template-deploy-mission').fill('Try the hooks');
  await page.locator('#template-deploy-cwd').fill(`${repos}/fails`);
  await page.locator('#template-deploy-wt-repo').fill(`${repos}/fails`);
  await page.locator('#template-deploy-wt-per-agent').check();
  const deployed = page.waitForResponse((r) => r.request().method() === 'POST' && /\/(deploy|instantiate)$/.test(r.url()));
  await page.locator('#template-deploy-submit').click();
  const { agents: members } = await (await deployed).json();
  expect(members.filter((one) => one.git_failed?.[0]?.output.includes('no room left')).length).toBe(members.length);
  const notice = page.getByText(/^squad: .*failed with exit code 3/);
  await expect(notice).toBeVisible();
  expect((await notice.textContent()).match(/exit code 3/g).length).toBe(1); // once, not for each
});

test('what cannot be shown cannot be allowed', async ({ page }) => {
  for (const repo of ['toolong', 'binary']) {
    const { dialog, line } = await form(page, repo, 'one');
    await expect(line).toContainText('post-checkout');
    await start(page, dialog, repo, 'one');
    expect(ran(repo)).toBe(0);
  }
});

test('Config takes back, and has the switch', async ({ page }) => {
  await open(page, '/config/git');
  const list = page.locator('.git-programs');
  await expect(list).toContainText('Waiting for you');
  await list.scrollIntoViewIfNeeded();
  await shot(page, 'config');
  const row = list.locator('li', { hasText: '/hooks' }).filter({ has: page.getByRole('button', { name: 'Take back' }) });
  await row.getByRole('button', { name: 'Take back' }).click();
  await page.locator('[role=alertdialog], [role=dialog]').getByRole('button', { name: 'Take back' }).last().click();
  await expect(row).toHaveCount(0);
  let { dialog, line } = await form(page, 'hooks', 'three');
  await expect(line).toContainText('post-checkout');
  await start(page, dialog, 'hooks', 'three');
  expect(ran('hooks')).toBe(1);

  const turn = async (on) => {
    await open(page, '/config/git');
    const box = page.getByRole('checkbox', { name: "Run repositories' hooks and filters without asking" })
      .or(page.getByRole('switch', { name: "Run repositories' hooks and filters without asking" }));
    await expect(box).toBeChecked({ checked: !on });
    await box.click();
    if (on) await page.getByRole('button', { name: 'Run without asking' }).click();
    await expect(box).toBeChecked({ checked: on });
  };
  await turn(true);
  ({ dialog, line } = await form(page, 'hooks', 'four'));
  await expect(line).toHaveCount(0);
  await start(page, dialog, 'hooks', 'four');
  expect(ran('hooks')).toBe(2);
  await turn(false);
  ({ line } = await form(page, 'hooks', 'five'));
  await expect(line).toContainText('post-checkout');
});

test.describe('on a phone', () => {
  const { defaultBrowserType: _ignored, ...IPHONE } = devices['iPhone 13'];
  test.use(IPHONE);
  test('Config allows there too', async ({ page }) => {
    await open(page, '/config/git');
    const list = page.locator('.git-programs');
    await list.scrollIntoViewIfNeeded();
    await shot(page, 'phone');
    const row = list.locator('li', { hasText: '/hooks' }).filter({ has: page.getByRole('button', { name: 'Look and allow' }) }).first();
    await expect(row).toBeVisible();
    await allow(page, row, 'phone-dialog');
    await expect(list.locator('li', { hasText: '/hooks' }).getByRole('button', { name: 'Take back' }).first()).toBeVisible();
    expect(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth)).toBe(true);
  });
});
