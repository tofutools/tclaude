// Usage on a phone (js/phone-usage.js) in a real browser on the sandbox's
// data: the subnav is a chip row, Quota is one card per window with its prediction choice, Costs is the
// daily spend bars (tap a day), the totals per provider and model plus the top agents, a span chip reloads and
// is a history step, and the desktop views under them stay hidden.
//
//   scripts/sandbox/ui.sh smoke phone-usage
import { test, expect, devices } from '@playwright/test';

const { defaultBrowserType: _ignored, ...IPHONE } = devices['iPhone 13'];
test.use(IPHONE);

async function booted(page) {
  await page.waitForFunction(() => !document.body.classList.contains('dashboard-booting'), null, { timeout: 60_000 });
}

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

const views = (page) => page.locator('.phone-usage-chips');

test('Usage: chips, a card per quota window, and the Costs totals', async ({ page }) => {
  const errors = collectErrors(page);
  await page.goto('/usage');
  await booted(page);
  await expect(page.locator('.phone-bar-title')).toHaveText('Usage');
  await expect(page.locator('.usage-overview')).toBeVisible();
  await expect(page.locator('.usage-subnav')).toHaveCount(0);

  await views(page).getByRole('tab', { name: /^Quota/ }).click();
  await expect(page).toHaveURL(/\/usage\/quota$/);
  const cards = page.locator('.phone-quota-card');
  await expect(cards.first()).toBeVisible();
  expect(await cards.count()).toBeGreaterThan(0);
  await expect(cards.first().locator('.phone-quota-pct')).toHaveText(/^\d+%$/);
  await expect(cards.first().locator('.phone-quota-meta')).toContainText('sampled');
  await expect(page.locator('#usage-root')).toBeHidden();
  await expectNoSideScroll(page, 'Usage › Quota');

  // Each card has the desktop's three predictions, finger-sized, and a tap picks one.
  const choices = cards.first().getByRole('radiogroup', { name: /^Prediction/ });
  await expect(choices.getByRole('radio')).toHaveText(['Span', 'Recent', 'Fit']);
  await expect(choices.getByRole('radio', { name: 'Span' })).toBeChecked();
  const note = await cards.first().locator('.phone-quota-note').textContent();
  await choices.getByRole('radio', { name: 'Fit' }).tap();
  await expect(choices.getByRole('radio', { name: 'Fit' })).toBeChecked();
  await expect(cards.first().locator('.phone-quota-note')).not.toHaveText(note);

  await views(page).getByRole('tab', { name: /^Costs/ }).click();
  await expect(page).toHaveURL(/\/usage\/costs$/);
  const costs = page.locator('.phone-usage-costs');
  await expect(costs.locator('.phone-cost-big')).toHaveText(/^\$/);
  for (const title of ['By provider', 'By model', 'Top agents']) {
    await expect(costs.getByRole('group', { name: title }).locator('.phone-cost-row').first()).toBeVisible();
  }
  await expect(page.locator('#costs-root')).toBeHidden();
  await expectNoSideScroll(page, 'Usage › Costs');

  // The daily spend bars: nothing tapped shows the latest day; a tap picks one.
  const chart = costs.getByRole('group', { name: 'Daily spend' });
  const days = chart.locator('.phone-spend-day');
  expect(await days.count()).toBeGreaterThan(1);
  await expect(chart.locator('.phone-spend-legend span').first()).toBeVisible();
  await expect(chart.locator('.phone-spend-detail-head')).toContainText('latest');
  const first = days.first();
  await first.click();
  await expect(first).toHaveAttribute('aria-pressed', 'true');
  const label = (await first.getAttribute('aria-label')).split(',')[0];
  await expect(chart.locator('.phone-spend-detail-head')).toHaveText(new RegExp(`^${label}\\s*\\$`));

  // A span chip is the desktop's span button: a reload and a history step.
  const total = await costs.locator('.phone-cost-big').textContent();
  await costs.locator('.phone-cost-spans').getByRole('tab', { name: 'Last 7d' }).click();
  await expect(page).toHaveURL(/\/usage\/costs\?period=7d$/);
  await expect(costs.locator('.phone-cost-spans').getByRole('tab', { name: 'Last 7d' })).toHaveAttribute('aria-selected', 'true');
  await expect(costs.getByRole('group', { name: /^Total Last 7d/ })).toBeVisible();
  await page.goBack();
  await expect(page).toHaveURL(/\/usage\/costs$/);
  await expect(costs.locator('.phone-cost-big')).toHaveText(total);
  expect(errors).toEqual([]);
});

test('Usage › Quota: a prediction choice is shared, and an open page picks it up without undoing newer ones', async ({ page, browser, baseURL }) => {
  const desktop = await (await browser.newContext({ ...devices['Desktop Chrome'], baseURL })).newPage();
  for (const p of [page, desktop]) { await p.goto('/usage/quota'); await booted(p); }
  const phoneCard = page.locator('.phone-quota-card[data-series="openai:seven_day"]');
  const deskCard = desktop.locator('[data-series-key="openai:seven_day"]');
  await expect(phoneCard).toBeVisible();
  await expect(deskCard).toBeVisible();
  // What a phone does when it comes back to the front.
  const foreground = (p) => p.evaluate(() => document.dispatchEvent(new Event('visibilitychange')));
  const saved = (p) => p.waitForResponse((r) => r.url().includes('/api/dashboard/prefs') && r.request().method() === 'POST');

  let write = saved(desktop);
  await deskCard.getByRole('button', { name: /^Prediction Recent/ }).click();
  await write;
  write = saved(desktop);
  await deskCard.getByRole('button', { name: /^History 24h/ }).click();
  await write;
  // The phone still holds the old copy: its own choice keeps the new range.
  write = saved(page);
  await phoneCard.getByRole('radio', { name: 'Fit' }).tap();
  await write;
  await foreground(desktop);
  await expect(deskCard.getByRole('button', { name: /^Prediction Fit/ })).toHaveAttribute('aria-pressed', 'true');
  await expect(deskCard.getByRole('button', { name: /^History 24h/ })).toHaveAttribute('aria-pressed', 'true');

  write = saved(desktop);
  await deskCard.getByRole('button', { name: /^Prediction Span/ }).click();
  await write;
  await foreground(page);
  await expect(phoneCard.getByRole('radio', { name: 'Span' })).toBeChecked();
  await expect(phoneCard.locator('.phone-quota-note')).toContainText('last 24h');
  await desktop.context().close();
});
