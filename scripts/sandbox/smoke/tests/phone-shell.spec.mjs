// The phone shell (js/phone-shell-island.js) in a real browser: a phone lands
// on Now, the bottom nav and the More sheet reach every view without the page
// scrolling sideways, a deep link lands on its tab, and Desktop site / Phone
// view switch between the layouts. A desktop browser gets none of it.
//
//   scripts/sandbox/ui.sh smoke phone-shell
import { test, expect, devices } from '@playwright/test';

const { defaultBrowserType: _ignored, ...IPHONE } = devices['iPhone 13'];

async function booted(page) {
  await page.waitForFunction(() => !document.body.classList.contains('dashboard-booting'), null, { timeout: 60_000 });
}

// The page never scrolls sideways: a wide tab scrolls inside <main>.
async function expectNoSideScroll(page, where) {
  const { scroll, width } = await page.evaluate(() => ({
    scroll: document.documentElement.scrollWidth, width: document.documentElement.clientWidth,
  }));
  expect(scroll, `${where}: the page is ${scroll}px wide on a ${width}px phone`).toBeLessThanOrEqual(width);
}

function collectErrors(page) {
  const errors = [];
  page.on('pageerror', (error) => errors.push(`page error: ${error.message}`));
  page.on('console', (message) => {
    if (message.type() === 'error' && !/429 \/api\/companion\/presence/.test(message.text())) errors.push(`console: ${message.text()}`);
  });
  return errors;
}

test('a desktop browser has no phone shell', async ({ page }) => {
  await page.goto('/');
  await booted(page);
  await expect(page.locator('#phone-shell-root > *')).toHaveCount(0);
  await expect(page.locator('body > header')).toBeVisible();
  await expect(page.locator('body > nav [data-tab="groups"]')).toBeVisible();
  await expect(page.locator('.meta-phone-view')).toHaveCount(0);
});

test('a desktop browser previewing the phone layout keeps it in a phone-wide column', async ({ page }) => {
  await page.setViewportSize({ width: 1440, height: 900 });
  await page.goto('/?layout=phone');
  await booted(page);
  for (const layer of ['.phone-bar', '.phone-nav', '.phone-view']) {
    const box = await page.locator(layer).boundingBox();
    expect(box.width, `${layer} width`).toBeLessThanOrEqual(480);
    expect(Math.abs(box.x + box.width / 2 - 720), `${layer} is centred`).toBeLessThanOrEqual(2);
  }
  await page.goto('/?layout=auto');
});

test.describe('on a phone', () => {
  test.use(IPHONE);

  test('lands on Now and reaches every view from the bottom nav and More', async ({ page }) => {
    const errors = collectErrors(page);
    await page.goto('/');
    await booted(page);
    const nav = page.getByRole('navigation', { name: 'Views' });
    const title = page.locator('.phone-bar-title');
    await expect(title).toHaveText('Now');
    await expect(nav.getByRole('button', { name: /Now/ })).toHaveAttribute('aria-current', 'page');
    await expect(page.getByRole('group', { name: 'Needs you' })).toBeVisible();
    await expect(page.locator('body > header')).toBeHidden();
    await expect(page.locator('#agent-dock')).toBeHidden();
    await expectNoSideScroll(page, 'Now');

    for (const [slot, heading, section] of [['Groups', 'Groups', '#tab-groups'], ['Mail', 'Mail', '#tab-messages']]) {
      await nav.getByRole('button', { name: new RegExp(slot) }).click();
      await expect(title).toHaveText(new RegExp(`^${heading}`));
      await expect(page.locator(section)).toBeVisible();
      await expectNoSideScroll(page, slot);
    }

    await nav.getByRole('button', { name: /Board/ }).click();
    await expect(title).toHaveText(/^Board/);
    await expect(page.locator('#tab-messages')).toBeHidden();
    await expect(page.getByRole('tablist', { name: 'Column' })).toBeVisible();
    await expectNoSideScroll(page, 'Board');

    await nav.getByRole('button', { name: /More/ }).click();
    const sheet = page.getByRole('dialog', { name: 'More' });
    await expect(sheet).toBeVisible();
    await sheet.getByRole('button', { name: /Settings/ }).click();
    await expect(sheet).toBeHidden();
    await expect(title).toHaveText('Settings');
    await expect(page.locator('#tab-config')).toBeVisible();
    await expect(nav.getByRole('button', { name: /More/ })).toHaveAttribute('aria-current', 'page');
    await expectNoSideScroll(page, 'Settings');

    await nav.getByRole('button', { name: /Now/ }).click();
    await expect(title).toHaveText('Now');
    expect(errors).toEqual([]);
  });

  test('Agents lists agents by group: a row opens its terminal, ⋯ its sheet, ＋ a short spawn, Board › the board', async ({ page }) => {
    const errors = collectErrors(page);
    await page.goto('/');
    await booted(page);
    await page.getByRole('navigation', { name: 'Views' }).getByRole('button', { name: /Groups/ }).click();
    const items = page.locator('.phone-agent:not(.phone-agent-off)');
    await expect(items.first()).toBeVisible();
    await expect(page.locator('#groups-list')).not.toBeInViewport();
    await expectNoSideScroll(page, 'Groups');
    const name = await items.first().locator('.phone-agent-title').textContent();
    // ⋯ is the agent's sheet, with the desktop's confirmations behind it.
    await items.first().locator('.phone-agent-more').click();
    const sheet = page.getByRole('dialog', { name, exact: true });
    await expect(sheet).toBeVisible();
    await sheet.getByRole('button', { name: 'Restart…' }).click();
    await expect(sheet).toBeHidden();
    const confirm = page.getByRole('dialog', { name: `Restart ${name}?` });
    await expect(confirm).toBeVisible();
    await confirm.getByRole('button', { name: 'Cancel' }).click();
    await expect(confirm).toBeHidden();
    // The row itself docks the agent's terminal.
    await items.first().locator('.phone-agent-row').click();
    const terminal = page.locator('.phone-term[role=dialog]');
    await expect(terminal).toBeVisible();
    await terminal.getByRole('button', { name: 'Back' }).click();
    await expect(terminal).toBeHidden();
    // ＋ is the short spawn sheet, never the desktop form.
    await page.getByRole('button', { name: 'Start an agent', exact: true }).click();
    const spawn = page.getByRole('dialog', { name: 'Start an agent' });
    await expect(spawn.getByLabel('Prompt')).toBeVisible();
    await expect(page.getByText('Spawn a new agent')).toHaveCount(0);
    await expectNoSideScroll(page, 'Spawn sheet');
    await page.keyboard.press('Escape');
    await expect(spawn).toBeHidden();
    // A group's Board › shows that group's board.
    await page.getByRole('button', { name: "webshop's board" }).click();
    await expect(page.locator('.phone-bar-title')).toHaveText(/^Board\s*webshop/);
    expect(errors).toEqual([]);
  });

  test('a Board task opens its phone page, and closing it comes back to the Board', async ({ page }) => {
    const errors = collectErrors(page);
    await page.goto('/');
    await booted(page);
    const nav = page.getByRole('navigation', { name: 'Views' });
    await nav.getByRole('button', { name: /Board/ }).click();
    const card = page.locator('.phone-board-card').first();
    const name = (await card.locator('.phone-board-title').textContent()).trim();
    await card.locator('.phone-board-open').click();
    await expect(page.locator('.phone-task-page-title')).toHaveText(name);
    // Not the desktop's task form, and nothing takes the focus to raise the
    // keyboard (B2).
    await expect(page.locator('.modal-overlay').getByRole('dialog')).toHaveCount(0);
    expect(await page.evaluate(() => ['INPUT', 'TEXTAREA'].includes(document.activeElement?.tagName))).toBe(false);
    await expectNoSideScroll(page, 'the task page');
    // ‹ and the phone's Back both come back to the Board, never Agents (B1).
    await page.locator('.phone-bar-back').click();
    await expect(page.locator('.phone-bar-title')).toHaveText(/^Board/);
    await expect(nav.getByRole('button', { name: /Board/ })).toHaveAttribute('aria-current', 'page');
    await card.locator('.phone-board-open').click();
    await expect(page.locator('.phone-task-page')).toBeVisible();
    await page.goBack();
    await expect(page.locator('.phone-task-page')).toHaveCount(0);
    await expect(page.locator('.phone-bar-title')).toHaveText(/^Board/);
    expect(errors).toEqual([]);
  });

  test('Open docks the agent terminal full screen; Back closes it where it was opened', async ({ page }) => {
    const errors = collectErrors(page);
    await page.goto('/');
    await booted(page);
    await page.getByRole('group', { name: 'Needs you' }).getByRole('button', { name: 'Open', exact: true }).first().click();
    const terminal = page.locator('.phone-term[role=dialog]');
    await expect(terminal).toBeVisible();
    await expect(terminal.locator('.xterm')).toBeVisible();
    await expect(terminal.getByRole('group', { name: 'Keys' }).getByRole('button')).toHaveCount(9);
    await expect(page).toHaveURL(/[?&]terminal=window%3A/);
    await expectNoSideScroll(page, 'Terminal');
    // The phone's Back closes the terminal, and Now is still there.
    await page.goBack();
    await expect(terminal).toBeHidden();
    await expect(page.locator('.phone-bar-title')).toHaveText('Now');
    await expect(page.locator('#terminals-root .xterm')).toHaveCount(0);
    // Forward brings it back; the ‹ closes it.
    await page.goForward();
    await expect(terminal).toBeVisible();
    await terminal.getByRole('button', { name: 'Back' }).click();
    await expect(terminal).toBeHidden();
    await expect(page).not.toHaveURL(/terminal=/);
    expect(errors).toEqual([]);
  });

  test('🔍 finds an agent and opens its terminal; the node chip names the node', async ({ page }) => {
    const errors = collectErrors(page);
    await page.goto('/');
    await booted(page);
    const bar = page.locator('.phone-bar');
    await expect(bar.locator('.phone-node-chip')).toBeVisible();
    await bar.getByRole('button', { name: 'Search' }).click();
    const sheet = page.getByRole('dialog', { name: 'Search' });
    const field = sheet.getByRole('searchbox', { name: 'Search' });
    await expect(field).toBeFocused();
    await field.fill('checkout');
    const hit = sheet.getByRole('group', { name: 'Agents' }).locator('.phone-search-hit').first();
    await expect(hit).toContainText('checkout-ui');
    await hit.click();
    await expect(sheet).toBeHidden();
    await expect(page.locator('.phone-term[role=dialog]')).toBeVisible();
    expect(errors).toEqual([]);
  });

  test('Settings lists the sections; one opens as a page to edit or to read', async ({ page }) => {
    const errors = collectErrors(page);
    await page.goto('/');
    await booted(page);
    await page.getByRole('navigation', { name: 'Views' }).getByRole('button', { name: /More/ }).click();
    await page.getByRole('dialog', { name: 'More' }).getByRole('button', { name: /Settings/ }).click();
    const title = page.locator('.phone-bar-title');
    await expect(title).toHaveText('Settings');
    await expect(page.getByRole('group', { name: 'This phone' })).toBeVisible();
    await expect(page.locator('#config-root')).toBeHidden();
    await expectNoSideScroll(page, 'Settings');

    await page.locator('.phone-config-row', { hasText: 'Notifications' }).click();
    await expect(title).toHaveText('Notifications');
    await expect(page.locator('#cfg-save')).toBeVisible();
    await expect(page.locator('.cfg-rail')).toBeHidden();
    await expectNoSideScroll(page, 'Notifications');
    await page.goBack();
    await expect(title).toHaveText('Settings');

    await page.locator('.phone-config-row', { hasText: 'Daemon' }).click();
    await expect(title).toHaveText('Daemon & network');
    await expect(page.getByRole('note')).toContainText('Read-only on a phone');
    await expect(page.locator('#cfg-save')).toBeHidden();
    await page.getByRole('button', { name: 'Back' }).click();
    await expect(page.getByRole('group', { name: 'This phone' })).toBeVisible();
    expect(errors).toEqual([]);
  });

  test('a deep link lands on its tab inside the shell', async ({ page }) => {
    await page.goto('/messages');
    await booted(page);
    await expect(page.locator('.phone-bar-title')).toHaveText(/^Mail/);
    await expect(page.locator('#tab-messages')).toBeVisible();
  });

  test('the wizard link (/?wizard=1) still lands on Now, in the wizard skin', async ({ page }) => {
    await page.goto('/?wizard=1');
    await booted(page);
    await expect(page.locator('body')).toHaveClass(/\bwizard\b/);
    await expect(page.locator('.phone-bar-title')).toHaveText('Now');
    const now = page.getByRole('navigation', { name: 'Views' }).getByRole('button', { name: /Now/ });
    await expect(now).toHaveAttribute('aria-current', 'page');
    // The wizard skin's primary is a gradient; the picked slot keeps its pill.
    const pill = await now.locator('.phone-nav-icon').evaluate((el) => getComputedStyle(el).backgroundColor);
    expect(pill, 'the picked nav slot has its pill in the wizard skin').not.toBe('rgba(0, 0, 0, 0)');
  });

  test('Desktop site shows the desktop page, and Phone view comes back', async ({ page }) => {
    await page.goto('/');
    await booted(page);
    await page.getByRole('navigation', { name: 'Views' }).getByRole('button', { name: /More/ }).click();
    // Both switches reload the page: wait for the new one before reading it,
    // or the old page (already booted) answers.
    await Promise.all([
      page.waitForEvent('load'),
      page.getByRole('dialog', { name: 'More' }).getByRole('button', { name: /Desktop site/ }).click(),
    ]);
    await booted(page);
    await expect(page.locator('#phone-shell-root > *')).toHaveCount(0);
    expect(await page.evaluate(() => document.documentElement.dataset.layout ?? null)).toBeNull();
    const back = page.locator('.meta-phone-view');
    await expect(back).toHaveText('Phone view');
    await Promise.all([page.waitForEvent('load'), back.click()]);
    await booted(page);
    await expect(page.locator('.phone-bar-title')).toBeVisible();
    expect(await page.evaluate(() => localStorage.getItem('tclaude.layout'))).toBe('phone');
  });
});
