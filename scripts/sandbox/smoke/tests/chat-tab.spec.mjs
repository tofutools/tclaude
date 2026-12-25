// The Chat tab in a real browser: a new post shows at once and with no request
// while nothing happens, scrolling keeps its place, threads open by keyboard
// and by address, and without a socket the tab asks for news itself.
//
//   scripts/sandbox/ui.sh smoke chat-tab
import { test, expect } from '@playwright/test';

test.use({ viewport: { width: 1440, height: 860 }, actionTimeout: 15000 });
test.describe.configure({ timeout: 60000 });

const channel = (page, name) => page.locator('.chat-channel').filter({ has: page.locator('.chat-channel-name').getByText(name, { exact: true }) });
const scroll = (page) => page.locator('.chat-channel-pane .chat-scroll');
const chip = (page) => page.locator('.chat-thread-chip[data-waits="you"]');

// send posts as the operator, from inside the page.
const send = (page, name, bodies) => page.evaluate(async ([to, texts]) => {
  for (const body of texts) {
    const response = await fetch('/v1/chat/posts', { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ channel: `ch:webshop/${to}`, body }) });
    if (!response.ok) throw new Error(await response.text());
  }
}, [name, bodies]);

async function open(page, name) {
  await page.goto('/chat');
  await channel(page, name).click();
  await expect(channel(page, name)).toHaveAttribute('aria-current', 'page');
}

const gapToEnd = (page) => scroll(page).evaluate((box) => Math.round(box.scrollHeight - box.scrollTop - box.clientHeight));
const place = (page) => scroll(page).evaluate((box) => {
  const top = box.getBoundingClientRect().top;
  const row = [...box.querySelectorAll('[data-post]')].find((entry) => entry.getBoundingClientRect().bottom > top);
  return [row.dataset.post, Math.round(row.getBoundingClientRect().top - top)];
});

test('a long channel follows new posts at its end, and keeps its place above', async ({ page }) => {
  await page.goto('/chat');
  await send(page, 'design', Array.from({ length: 120 }, (_, i) => (i % 9 ? `Note ${i}.` : `Note ${i}.\n\n- one\n- two`)));
  await channel(page, 'design').click();
  await expect(page.getByText('Note 119.')).toBeVisible();
  await expect.poll(() => gapToEnd(page)).toBe(0);
  await send(page, 'design', ['reading along']);
  await expect(page.getByText('reading along')).toBeVisible();
  await expect.poll(() => gapToEnd(page)).toBe(0);

  await scroll(page).evaluate((box) => { box.scrollTop = 700; });
  await expect.poll(() => gapToEnd(page)).toBeGreaterThan(100);
  const reading = await place(page);
  await send(page, 'design', ['while you read above']);
  await expect(page.locator('.chat-newer')).toBeVisible();
  expect(await place(page)).toEqual(reading);

  // Near the top the posts before come in, above what is being read.
  const rows = await page.locator('.chat-channel-pane .chat-post').count();
  await scroll(page).evaluate((box) => { box.scrollTop = 150; });
  const before = await place(page);
  await expect.poll(() => page.locator('.chat-channel-pane .chat-post').count()).toBeGreaterThan(rows);
  expect(await place(page)).toEqual(before);
  await page.locator('.chat-newer').click();
  await expect(page.getByText('while you read above')).toBeInViewport();
});

test('a thread opens and closes by keyboard, straight after a load', async ({ page }) => {
  await open(page, 'webshop');
  await expect(chip(page)).toBeVisible();
  for (let i = 0; i < 3; i += 1) {
    await page.goto('/chat');
    await chip(page).focus();
    await page.keyboard.press('Enter');
    await expect(page.locator('.chat-thread-pane .chat-post').first()).toBeVisible();
    await page.keyboard.press('Escape');
    await expect(page.locator('.chat-thread-pane')).toHaveCount(0);
    await expect(chip(page)).toBeFocused();
  }
});

test('a thread has an address of its own, and Back closes it', async ({ page }) => {
  await open(page, 'webshop');
  await chip(page).click();
  await expect(page).toHaveURL(/\/chat\/ch_\w+\/po_\w+$/);
  const url = page.url();
  await page.goBack();
  await expect(page.locator('.chat-thread-pane')).toHaveCount(0);
  await page.goto('/config');
  await page.goto(url);
  await expect(page.locator('.chat-thread-pane .chat-post').first()).toBeVisible();
  await expect(channel(page, 'webshop')).toHaveAttribute('aria-current', 'page');
});

test('without a socket the news still come', async ({ page }) => {
  await page.addInitScript(() => { delete window.WebSocket; });
  await open(page, 'releases');
  await send(page, 'releases', ['no socket here']);
  await expect(page.getByText('no socket here')).toBeVisible();
});

test('a narrow window shows one pane at a time', async ({ page }) => {
  await page.setViewportSize({ width: 640, height: 800 });
  await page.goto('/chat');
  await expect(page.locator('.chat-channel-pane')).toBeVisible();
  await expect(page.locator('.chat-list')).toBeHidden();
  await page.locator('.chat-back').click();
  await expect(page.locator('.chat-list')).toBeVisible();
  await channel(page, 'webshop').click();
  await expect(page.locator('.chat-list')).toBeHidden();
  await chip(page).click();
  await expect(page.locator('.chat-thread-pane')).toBeVisible();
  await expect(page.locator('.chat-channel-pane')).toBeHidden();
  await page.keyboard.press('Escape');
  await expect(page.locator('.chat-channel-pane')).toBeVisible();
  // Back: the thread, the channel, and then the list it was picked in.
  await page.goBack();
  await expect(page.locator('.chat-thread-pane')).toBeVisible();
  await page.goBack();
  await expect(page.locator('.chat-channel-pane')).toBeVisible();
  await page.goBack();
  await expect(page.locator('.chat-list')).toBeVisible();
});
