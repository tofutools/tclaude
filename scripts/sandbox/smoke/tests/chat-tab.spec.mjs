// The Chat tab in a real browser: a new post shows at once and with no request
// while nothing happens, scrolling keeps its place, threads open by keyboard
// and by address, and without a socket the tab asks for news itself.
//
//   scripts/sandbox/ui.sh smoke chat-tab
import { request } from 'node:http';
import { test, expect, devices } from '@playwright/test';

test.use({ viewport: { width: 1440, height: 860 }, actionTimeout: 15000 });
test.describe.configure({ timeout: 60000 });

// The seeded group's other channels are in the list: a group starts folded, as in Groups.
test.beforeEach(async ({ page, baseURL }) => {
  for (const key of ['tclaude.dash.group.webshop', 'tclaude.dash.groups.fused.subgroups.webshop']) {
    const answer = await page.request.post('/api/dashboard/prefs', { headers: { Origin: new URL(baseURL).origin }, data: { key, value: '1' } });
    expect(answer.ok()).toBe(true);
  }
});

const channel = (page, name) => page.locator('.chat-channel').filter({ has: page.locator('.chat-channel-name').getByText(name, { exact: true }) });
const scroll = (page) => page.locator('.chat-channel-pane .chat-scroll');
const chip = (page) => page.locator('.chat-thread-chip[data-waits="you"]');

// phoneOf is a phone. Firefox has no such mode: there it is its size, touch and name.
const phoneOf = (browser, { defaultBrowserType: _, isMobile, ...device }) => browser.newContext({ ...device, ...(browser.browserType().name() === 'firefox' ? {} : { isMobile }) });

// send posts as the operator, from inside the page.
const send = (page, name, bodies) => page.evaluate(async ([to, texts]) => {
  for (const body of texts) {
    const response = await fetch('/v1/chat/posts', { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ channel: `ch:webshop/${to}`, body }) });
    if (!response.ok) throw new Error(await response.text());
  }
}, [name, bodies]);

// asAgent asks the chat's API as the agent of TCLAUDE_SANDBOX_AGENT_SOCKET, over the
// sandbox's socket.
const asAgent = (method, path, body) => new Promise((resolve, reject) => {
  const asked = request({ socketPath: process.env.SANDBOX_AGENT_SOCKET, path: `/v1/chat/${path}`, method, headers: { 'Content-Type': 'application/json' } }, (answer) => {
    let text = '';
    answer.on('data', (part) => { text += part; });
    answer.on('end', () => (answer.statusCode < 300 ? resolve(JSON.parse(text)) : reject(new Error(`${answer.statusCode} ${text}`))));
  });
  asked.on('error', reject);
  asked.end(JSON.stringify(body));
});
// says posts as that agent: in a channel, or in the thread of a post.
const says = (where, body) => asAgent('POST', 'posts', { ...(where.startsWith('po_') ? { thread: where } : { channel: `ch:webshop/${where}` }), body });

const needsAgent = () => test.skip(!process.env.SANDBOX_AGENT_SOCKET, 'needs TCLAUDE_SANDBOX_AGENT_SOCKET=checkout-ui');

// settled waits for payments-fix, which is stuck in its terminal: the page says so a second after it
// is opened, and then a row comes into the list and a line below the posts. What was measured
// before that is somewhere else after it.
const settled = (page) => expect(page.locator('.chat-channel-stuck, .phone-chat-stuck'), 'the list says that an agent is stuck').toHaveCount(1);

async function open(page, name) {
  await page.goto('/chat');
  await settled(page);
  await channel(page, name).click();
  await expect(channel(page, name)).toHaveAttribute('aria-current', 'page');
}

const gapToEnd = (page) => scroll(page).evaluate((box) => Math.round(box.scrollHeight - box.scrollTop - box.clientHeight) || 0); // Firefox: -0
const place = (page) => scroll(page).evaluate((box) => {
  const top = box.getBoundingClientRect().top;
  const row = [...box.querySelectorAll('[data-post]')].find((entry) => entry.getBoundingClientRect().bottom > top);
  return [row.dataset.post, Math.round(row.getBoundingClientRect().top - top)];
});

test('a long channel follows new posts at its end, and keeps its place above', async ({ page }) => {
  // Not in the channel itself, where the posts would all come in one by one and
  // leave no older ones to load.
  await open(page, 'webshop');
  await send(page, 'design', Array.from({ length: 120 }, (_, i) => (i % 9 ? `Note ${i}.` : `Note ${i}.\n\n- one\n- two`)));
  await channel(page, 'design').click();
  await expect(page.getByText('Note 119.')).toBeVisible();
  await expect.poll(() => gapToEnd(page)).toBe(0);
  await send(page, 'design', ['still at the end']);
  await expect(page.getByText('still at the end')).toBeVisible();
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

test('an answer in your thread lights up on the phone’s list and the desktop, with nothing touched', async ({ page, browser }) => {
  needsAgent();
  await open(page, 'design');
  const { thread, id } = await page.evaluate(async () => {
    const post = await fetch('/v1/chat/posts', { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ channel: 'ch:webshop/releases', body: 'When is the next one?' }) });
    const { channels } = await (await fetch('/v1/chat/channels')).json();
    return { thread: (await post.json()).id, id: channels.find((entry) => entry.address === 'ch:webshop/releases').id };
  });
  const context = await phoneOf(browser, devices['iPhone 13']);
  const phone = await context.newPage();
  await phone.goto('/chat');
  const row = phone.locator('.phone-chat-row').filter({ has: phone.locator('.phone-chat-name').getByText('releases', { exact: true }) });
  await expect(row).toHaveAttribute('aria-label', 'releases');

  await says(thread, 'On Thursday.');
  await expect(row).toHaveAttribute('aria-label', 'releases, new posts, 1 new for you');
  await expect(row).toHaveClass(/phone-chat-new/);
  await expect(channel(page, 'releases')).toHaveAttribute('aria-label', /1 new for you/);
  await says(thread, 'With the retry fix.');
  await expect(row).toHaveAttribute('aria-label', 'releases, new posts, 2 new for you');

  await phone.goto(`/chat/${id}/${thread}`);
  await expect(phone.getByText('With the retry fix.')).toBeVisible();
  await expect(channel(page, 'releases')).not.toHaveAttribute('aria-label', /new for you/);
  await context.close();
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
    await expect(field(page)).toBeFocused();
  }
});

test('a channel that is opened is there to be written in, however it was opened', async ({ page }) => {
  await open(page, 'webshop');
  await expect(field(page)).toBeFocused();
  await page.keyboard.type('half a thought');
  await channel(page, 'design').click();
  await expect(field(page)).toBeFocused();
  await page.getByLabel('Jump to a channel or an agent').fill('webshop');
  await page.locator('.chat-found .chat-channel').first().click();
  await expect(field(page)).toBeFocused();
  await expect(page.locator('.chat-channel-pane .chat-composer')).toContainText('half a thought');
  // The arrows walk the list, and Enter opens.
  await channel(page, 'webshop').focus();
  await page.keyboard.press('ArrowDown');
  await expect(field(page)).not.toBeFocused();
  await page.keyboard.press('Enter');
  await expect(field(page)).toBeFocused();
});

// The field starts plain, and the one that draws takes its place when its code is there. The
// focus can come to the plain one right before that: here it has it only for the draw itself.
test('the focus and what is typed go along when the field that draws takes the plain one\'s place', async ({ page }) => {
  await page.addInitScript(() => {
    let ours = false;
    const plain = () => document.querySelector('.chat-channel-pane .chat-composer textarea');
    document.addEventListener('focusin', ({ target }) => { if (!ours && target === plain()) target.blur(); }, true);
    document.addEventListener('DOMContentLoaded', async () => {
      const { options } = await import('preact');
      options.debounceRendering = (draw) => setTimeout(() => {
        const box = plain();
        ours = true;
        box?.focus();
        draw();
        ours = false;
        if (box && !box.isConnected) globalThis.swapped = true;
        else box?.blur();
      });
    });
  });
  await page.goto('/chat');
  await expect(field(page)).toBeVisible();
  expect(await page.evaluate(() => globalThis.swapped)).toBe(true);
  await expect(field(page)).toBeFocused();
  await page.keyboard.type('half a thought');
  await expect.poll(() => field(page).innerText()).toContain('half a thought');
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

const field = (page, pane = 'channel') => page.locator(`.chat-${pane}-pane .chat-composer:not(.chat-edit) .cm-content`);
// pasteInto pastes a DataTransfer. Firefox makes a paste event without what it is given.
const pasteInto = (where, data) => where.evaluate((box, given) => box.dispatchEvent(Object.defineProperty(new ClipboardEvent('paste', { bubbles: true, cancelable: true }), 'clipboardData', { value: given })), data);
// written is what stands in a field, as it will be sent. The field draws it otherwise.
const written = (where) => expect.poll(() => where.evaluate((box) => (box.cmTile || box.cmView).view.state.doc.toString()));

test('a channel named with # is a link that opens it', async ({ page }) => {
  await open(page, 'releases');
  await field(page).pressSequentially('More of it in #desi');
  await expect(page.locator('.chat-names li')).toHaveCount(1);
  await field(page).press('Enter');
  await written(field(page)).toBe('More of it in #design ');
  await field(page).pressSequentially('and not in #4703');
  await field(page).press('Enter');
  const link = page.locator('.chat-channel-pane .chat-post').filter({ hasText: 'More of it in' }).getByRole('link', { name: '#' });
  await expect(link).toHaveText('#design');
  await link.click();
  await expect(page.locator('.chat-channel-pane .chat-title')).toContainText('design');
});

test('writing: a name from the list, a post, a change and a deletion', async ({ page }) => {
  await open(page, 'releases');
  await field(page).fill('Ready for the shelves, ');
  await field(page).press('End');
  await field(page).pressSequentially('@pay');
  await expect(page.locator('.chat-names li')).toHaveCount(1);
  await field(page).press('Enter');
  await written(field(page)).toBe('Ready for the shelves, @payments-fix ');
  await field(page).press('Shift+Enter');
  await field(page).pressSequentially('and two lines');
  await field(page).press('Enter');
  const mine = page.locator('.chat-channel-pane .chat-post').filter({ hasText: 'Ready for the shelves' });
  await expect(mine).toBeInViewport();
  await expect(mine.locator('.chat-mention')).toHaveText('@payments-fix');
  await written(field(page)).toBe('');
  await expect(field(page)).toBeFocused();

  await mine.hover();
  await mine.getByRole('button', { name: 'Edit' }).click();
  await page.locator('.chat-edit .cm-content').fill('Ready for the shelves, changed');
  await page.keyboard.press('Enter');
  await expect(mine.locator('.chat-edited')).toBeVisible();
  // One goes on in the field, where the arrow up changes the last post.
  await expect(field(page)).toBeFocused();
  await page.keyboard.press('ArrowUp');
  await written(page.locator('.chat-edit .cm-content')).toBe('Ready for the shelves, changed');
  await page.keyboard.type(' again');
  await page.keyboard.press('Enter');
  await expect(mine.locator('.chat-text')).toHaveText('Ready for the shelves, changed again');
  await expect(field(page)).toBeFocused();
  // A name at the end of the post is offered only once one types on.
  await page.keyboard.press('ArrowUp');
  await page.keyboard.type(' @payments-fix');
  await page.keyboard.press('Control+Enter');
  await expect(page.locator('.chat-edit')).toHaveCount(0);
  await page.keyboard.press('ArrowUp');
  await expect(page.locator('.chat-edit')).toBeVisible();
  await expect(page.locator('.chat-names')).toHaveCount(0);
  await page.keyboard.press('Escape');
  await expect(page.locator('.chat-edit')).toHaveCount(0);
  await expect(field(page)).toBeFocused();
  await mine.hover();
  await mine.getByRole('button', { name: 'Delete' }).click();
  await page.getByRole('button', { name: 'Delete', exact: true }).last().click();
  await expect(mine).toHaveCount(0);
  await expect(page.getByText('This post was deleted.')).toBeVisible();
});

test('a long post folds to three lines, stays in its place and folded, and so do all', async ({ page }) => {
  await open(page, 'releases');
  await field(page).fill(`A long story ${'that goes on and on over the whole width '.repeat(40)}and has an end`);
  await field(page).press('Control+Enter');
  const mine = page.locator('.chat-channel-pane .chat-post').filter({ hasText: 'A long story' });
  const arrow = mine.getByRole('button', { name: 'The whole post' });
  const lines = () => mine.locator('.chat-text').evaluate((text) => Math.round(text.offsetHeight / parseFloat(getComputedStyle(text).lineHeight)));
  await mine.hover();
  await expect(arrow).toHaveAttribute('aria-expanded', 'true');
  await arrow.scrollIntoViewIfNeeded();
  const head = async () => (await arrow.boundingBox()).y;
  const was = await head();
  await arrow.click();
  await expect(arrow).toHaveAttribute('aria-expanded', 'false');
  await expect.poll(lines).toBe(3);
  await expect.poll(async () => Math.abs(await head() - was)).toBeLessThan(3);
  const stored = () => page.evaluate(async () => Object.keys(JSON.parse((await (await fetch('/api/dashboard/prefs')).json())['tclaude.dash.chat.shortposts'] || '{}')).length);
  await expect.poll(stored).toBe(1);
  await page.reload();
  await expect(arrow).toHaveAttribute('aria-expanded', 'false');
  const menu = async (what) => {
    await page.locator('.chat-channel-pane .chat-more').click();
    await page.getByRole('menuitem', { name: what, exact: true }).click();
  };
  await menu('Unfold all posts');
  await expect(arrow).toHaveAttribute('aria-expanded', 'true');
  await menu('Fold all posts');
  await expect(arrow).toHaveAttribute('aria-expanded', 'false');
  await menu('Unfold all posts');
  await mine.hover();
  await mine.getByRole('button', { name: 'Delete' }).click();
  await page.getByRole('button', { name: 'Delete', exact: true }).last().click();
  await expect(mine).toHaveCount(0);
});

test('Enter takes a name that is typed whole, and the next one sends', async ({ page }) => {
  await open(page, 'releases');
  await field(page).pressSequentially('Only once, @payments-fix');
  await expect(page.locator('.chat-names li')).toHaveCount(1);
  await field(page).press('Enter');
  await expect(page.locator('.chat-names')).toHaveCount(0);
  await written(field(page)).toBe('Only once, @payments-fix ');
  await field(page).press('Enter');
  await written(field(page)).toBe('');
  await expect(page.locator('.chat-channel-pane .chat-post').filter({ hasText: 'Only once,' })).toHaveCount(1);
});

test('names alone are not sent: the field says why and keeps them, and a post has its menu', async ({ page }) => {
  await open(page, 'webshop');
  const composer = page.locator('.chat-channel-pane .chat-composer');
  const hint = composer.locator('.chat-refused');
  await composer.getByRole('button', { name: 'Send', exact: true }).click();
  await expect(hint).toHaveText('Write something first');
  await field(page).fill('@perf-audit @lead ');
  await page.keyboard.press('Control+Enter');
  await expect(hint).toHaveText('Add a message to @perf-audit, @lead');
  await written(field(page)).toBe('@perf-audit @lead ');
  await expect(hint).toBeEmpty();
  const answer = await page.evaluate(async () => {
    const said = await fetch('/v1/chat/posts', { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ channel: 'ch:webshop/main', body: '@perf-audit' }) });
    return { status: said.status, text: await said.text() };
  });
  expect(answer.status).toBe(400);
  expect(answer.text).toContain('nothing but @perf-audit');

  await field(page).fill('@perf-audit a post with a menu');
  await page.keyboard.press('Control+Enter');
  const mine = page.locator('.chat-channel-pane .chat-post', { hasText: 'a post with a menu' });
  await mine.locator('.chat-text').click({ button: 'right', position: { x: 160, y: 8 } });
  const menu = page.locator('.chat-post-menu');
  await expect(menu.getByRole('menuitem', { name: 'Mark done' })).toBeVisible();
  await page.keyboard.press('Escape');
  await expect(menu).toHaveCount(0);
  await mine.locator('.chat-text').click({ button: 'right', position: { x: 160, y: 8 } });
  await menu.getByRole('menuitem', { name: 'Delete this post…' }).click();
  await page.getByRole('button', { name: 'Delete', exact: true }).last().click();
  await expect(mine).toHaveCount(0);
});

test('a thread keeps its first post in short at the top when one scrolls down', async ({ page }) => {
  await open(page, 'webshop');
  const { id, channel: at } = await page.evaluate(async () => {
    const post = async (body) => (await fetch('/v1/chat/posts', { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(body) })).json();
    const first = await post({ channel: 'ch:webshop/main', body: 'Which shelves are **empty**?' });
    for (let n = 1; n <= 30; n += 1) await post({ thread: first.id, body: `Shelf ${n} is full.` });
    const { channels } = await (await fetch('/v1/chat/channels')).json();
    return { id: first.id, channel: channels.find((entry) => entry.address === 'ch:webshop/main').id };
  });
  await page.goto(`/chat/${at}/${id}`);
  const pane = page.locator('.chat-thread-pane');
  await expect(pane.locator('.chat-post').filter({ hasText: 'Shelf 30 is full.' })).toBeVisible();
  const anchor = pane.locator('.chat-anchor');
  await pane.locator('.chat-scroll').evaluate((box) => { box.scrollTop = box.scrollHeight; });
  await expect(anchor).toBeVisible();
  await expect(anchor).toContainText('Which shelves are empty?');
  await anchor.click();
  await expect(anchor).toBeHidden();
  await expect(pane.locator('.chat-first .chat-post')).toBeInViewport();
  await page.evaluate((thread) => fetch('/v1/chat/threads', { method: 'PATCH', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ thread, done: true }) }), id);
});

test('a thread gets a name from its menu, and loses it again', async ({ page }) => {
  await open(page, 'webshop');
  await page.evaluate(() => fetch('/v1/chat/posts', { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ channel: 'ch:webshop/main', body: 'How wide are the new shelves?' }) }));
  const post = page.locator('.chat-channel-pane .chat-post').filter({ hasText: 'How wide are the new shelves?' });
  const rename = async (name) => {
    await post.locator('.chat-text').click({ button: 'right', position: { x: 40, y: 8 } });
    await page.getByRole('menuitem', { name: 'Rename…' }).click();
    const input = page.locator('input[name="chat-thread-name"]');
    await input.fill(name);
    await input.press('Enter');
    await expect(input).toHaveCount(0);
  };
  await rename('Width of the shelves');
  await expect(post.locator('.chat-post-title')).toHaveText('Width of the shelves');
  await rename('');
  await expect(post.locator('.chat-post-title')).toHaveCount(0);
});

test('a block of code, a list and a quote are drawn while one writes, and sent as Markdown', async ({ page }) => {
  await open(page, 'design');
  const box = field(page);
  await box.click();
  const type = (text) => page.keyboard.type(text);
  const press = (key) => page.keyboard.press(key);
  await type('Otters:');
  await press('Shift+Enter');
  await type('- one');
  await press('Enter');
  await type('two');
  await press('Enter');
  await press('Tab');
  await type('under it');
  await expect(box.locator('.chat-ed-bullet')).toHaveText(['•', '•', '◦']);
  // Out of the list, a level at a time.
  for (let n = 0; n < 3; n += 1) await press('Enter');
  await type('```js');
  await expect(box.locator('.chat-ed-head')).toBeVisible();
  await press('Enter');
  await type('let otter;');
  await press('Shift+Enter');
  await type('let heron;```');
  await expect(box.locator('.chat-ed-language')).toHaveValue('js');
  await type('**After** the box');
  await expect(box.locator('.chat-ed-strong')).toBeVisible();
  await press('Shift+Enter');
  await type('> said so');
  await expect(box.locator('.chat-ed-quote')).toHaveText('said so');
  const text = 'Otters:\n- one\n- two\n  - under it\n\n```js\nlet otter;\nlet heron;\n```\n**After** the box\n> said so';
  await written(box).toBe(text);
  // Enter would go on in the quote.
  await press('Control+Enter');
  await written(box).toBe('');
  const post = page.locator('.chat-channel-pane .chat-post').filter({ hasText: 'Otters:' });
  await expect(post.locator('li li')).toHaveText('under it');
  await expect(post.locator('pre')).toHaveText('let otter;\nlet heron;\n');
  await expect(post.locator('.chat-text strong')).toHaveText('After');
  await expect(post.locator('blockquote')).toHaveText('said so');
  // Changed, it has its box again.
  await post.hover();
  await post.getByRole('button', { name: 'Edit' }).click();
  await expect(page.locator('.chat-edit .chat-ed-language')).toHaveValue('js');
  await written(page.locator('.chat-edit .cm-content')).toBe(text);
  await press('Escape');
  // Opened and taken back.
  await box.click();
  await type('```');
  await expect(box.locator('.chat-ed-head')).toBeVisible();
  await press('Control+z');
  await written(box).toBe('```');
  await press('Control+a');
  await press('Delete');
  await type('```');
  await press('Backspace');
  await written(box).toBe('');
});

test('Enter sends from a block of code, or saves a post that is changed; Shift+Enter is a line there', async ({ page }) => {
  await open(page, 'design');
  const box = page.locator('.chat-channel-pane .cm-content');
  await box.click();
  const type = (text) => page.keyboard.type(text);
  const press = async (...keys) => { for (const key of keys) await page.keyboard.press(key); };
  await type('A coot:');
  await press('Shift+Enter');
  await type('```');
  await expect(box.locator('.chat-ed-head')).toBeVisible();
  await type('let coot;');
  await press('Shift+Enter', 'Shift+Enter');
  await type('let rail;');
  await press('Shift+Enter', 'Shift+Enter');
  await written(box).toBe('A coot:\n```\nlet coot;\n\nlet rail;\n\n\n```');
  await press('ArrowUp', 'ArrowUp', 'Enter');
  await written(box).toBe('');
  const post = page.locator('.chat-channel-pane .chat-post').filter({ hasText: 'A coot:' });
  // toHaveText would not see an empty line too many.
  const code = () => expect.poll(() => post.locator('pre code').textContent());
  await code().toBe('let coot;\n\nlet rail;\n');
  await post.hover();
  await post.getByRole('button', { name: 'Edit' }).click();
  const edit = page.locator('.chat-edit .cm-content');
  await expect(edit).toBeFocused();
  await press('Shift+Enter');
  await type('let crake;');
  await press('Shift+Enter', 'Enter');
  await expect(edit).toHaveCount(0);
  await code().toBe('let coot;\n\nlet rail;\nlet crake;\n');
  // Nothing in it is not sent, and the name of a language isn't either.
  await box.click();
  await type('```');
  await expect(box.locator('.chat-ed-head')).toBeVisible();
  await press('Enter');
  await expect(page.locator('.chat-channel-pane .chat-composer')).toContainText('Write something first');
  await press('Control+a', 'Delete');
  await type('```');
  await expect(box.locator('.chat-ed-head')).toBeVisible();
  await type('mermaid');
  await press('Enter');
  await written(box).toBe('```mermaid\n\n```');
  await press('Control+a', 'Delete');
});

// formatting has the snapshot of a page say whether the phone's field draws what is written.
const formatting = (page, on) => page.route('**/api/snapshot*', async (route) => {
  const answer = await route.fetch();
  const json = await answer.json().catch(() => null);
  if (!json?.chat) { await route.fulfill({ response: answer }); return; }
  await route.fulfill({ response: answer, json: { ...json, chat: { ...json.chat, format_on_phone: on() } } });
});

test('what is cut and pasted with the keys is there again, drawn as before', async ({ page }) => {
  await open(page, 'design');
  const text = 'Cranes are **grey**\n- one\n  two';
  await field(page).click();
  await page.keyboard.type('Cranes are **grey**');
  await page.keyboard.press('Shift+Enter');
  await page.keyboard.type('- one');
  await page.keyboard.press('Shift+Enter');
  await page.keyboard.type('two');
  await written(field(page)).toBe(text);
  await page.keyboard.press('ControlOrMeta+a');
  await page.keyboard.press('ControlOrMeta+x');
  await written(field(page)).toBe('');
  await page.keyboard.press('ControlOrMeta+v');
  await written(field(page)).toBe(text);
  await expect(field(page).locator('.chat-ed-bullet')).toHaveCount(1);
  await page.keyboard.press('ControlOrMeta+a');
  await page.keyboard.press('Backspace');
  await written(field(page)).toBe('');
});

test('on a phone: a channel, its end, a post that is held, a thread, its first post, an answer, and back', async ({ browser }, info) => {
  const context = await phoneOf(browser, devices['iPhone 13']);
  const phone = await context.newPage();
  const errors = [];
  phone.on('pageerror', (error) => errors.push(error.message));
  const look = async (name) => {
    expect(await phone.evaluate(() => document.documentElement.scrollWidth - innerWidth), `${name}: nothing sticks out`).toBeLessThanOrEqual(0);
    await phone.screenshot({ path: info.outputPath(`${name}.png`) });
  };
  await phone.goto('/chat/list?layout=phone');
  await settled(phone);
  const post = (body) => phone.evaluate(async (given) => (await (await fetch('/v1/chat/posts', { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(given) })).json()).id, body);
  for (let n = 1; n <= 12; n += 1) await post({ channel: 'ch:webshop/design', body: `Egret ${n} stands in the reeds.\n\nIt waits.` });
  const thread = await post({ channel: 'ch:webshop/design', body: 'Where do the **egrets** sleep?' });
  for (let n = 1; n <= 30; n += 1) await post({ thread, body: `Tree ${n} has none.` });
  const row = phone.locator('.phone-chat-row').filter({ has: phone.locator('.phone-chat-name').getByText('design', { exact: true }) });
  await expect(row).toBeVisible();
  await look('1-list');
  await row.tap();
  const asked = phone.locator('.chat-post').filter({ hasText: 'Where do the egrets sleep?' }).first();
  await expect(asked).toBeInViewport();
  await look('2-channel');
  await expect(phone.locator('.chat-composer :is(textarea, .cm-content)')).not.toBeFocused();
  // Held: its menu, and nothing is marked.
  const finger = (type) => asked.evaluate((row_, what) => {
    const at = row_.getBoundingClientRect();
    row_.querySelector('.chat-text').dispatchEvent(new PointerEvent(what, { bubbles: true, cancelable: true, pointerType: 'touch', pointerId: 7, isPrimary: true, clientX: at.left + 90, clientY: at.top + 30 }));
  }, type);
  await finger('pointerdown');
  await expect(phone.locator('.phone-chat-menu')).toBeVisible();
  await finger('pointerup');
  await expect(phone.locator('.phone-chat-quote')).toContainText('Where do the egrets sleep?');
  expect(await phone.evaluate(() => String(getSelection()))).toBe('');
  await look('3-menu');
  await phone.goBack();
  await expect(phone.locator('.phone-chat-menu')).toHaveCount(0);
  await asked.locator('.chat-thread-chip').tap();
  const pane = phone.locator('.chat-thread-pane');
  await expect(pane.locator('.chat-post').filter({ hasText: 'Tree 30 has none.' })).toBeVisible();
  await pane.locator('.chat-scroll').evaluate((box) => { box.scrollTop = box.scrollHeight; });
  const anchor = pane.locator('.chat-anchor');
  await expect(anchor).toBeVisible();
  await look('4-thread');
  await anchor.tap();
  await expect(pane.locator('.chat-first .chat-post')).toBeInViewport();
  await expect(pane.locator('.chat-over'), 'nothing lies on the first post').toHaveCount(0);
  const box = pane.locator('.chat-composer :is(textarea, .cm-content)');
  await box.tap();
  await phone.keyboard.type('In the old willow.');
  await look('5-writing');
  await pane.getByRole('button', { name: 'Send', exact: true }).tap();
  await expect(pane.locator('.chat-post').filter({ hasText: 'In the old willow.' })).toBeInViewport();
  await look('6-sent');
  await phone.goBack();
  await expect(asked).toBeInViewport();
  expect(errors).toEqual([]);
  await phone.evaluate((id) => fetch('/v1/chat/threads', { method: 'PATCH', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ thread: id, done: true }) }), thread);
  await context.close();
});

test('on a phone: a finger that begins on a button over the posts scrolls them, and a tap is still a tap', async ({ browser }) => {
  test.skip(browser.browserType().name() !== 'chromium', 'only Chrome takes a finger that moves');
  const context = await phoneOf(browser, devices['iPhone 13']);
  const phone = await context.newPage();
  await phone.goto('/chat/list?layout=phone');
  await settled(phone);
  await send(phone, 'design', Array.from({ length: 25 }, (_, n) => `Heron ${n} looks for fish.\n\nIt waits.`));
  await phone.locator('.phone-chat-row').filter({ has: phone.locator('.phone-chat-name').getByText('design', { exact: true }) }).tap();
  await expect(phone.getByText('Heron 24 looks for fish.')).toBeInViewport();
  const box = scroll(phone);
  await box.evaluate((of) => { of.scrollTop -= 900; });
  await send(phone, 'design', ['A heron flies off.']);
  const cdp = await context.newCDPSession(phone);
  const finger = (type, at) => cdp.send('Input.dispatchTouchEvent', { type, touchPoints: at ? [at] : [] });
  // down puts the finger on a button, and says where, and where the list was. What comes in below the
  // posts meanwhile, such as the line of an agent that waits, moves the button away from where it
  // was measured.
  const down = async (button, name) => {
    await expect(button, `${name} is there`).toBeVisible();
    let at;
    let was;
    await expect(async () => {
      const { x, y, width, height } = await button.boundingBox();
      at = { x: x + width / 2, y: y + height / 2 };
      await box.evaluate((of) => { window.touched = null; addEventListener('touchstart', ({ target }) => { window.touched = { target, top: of.scrollTop }; }, { capture: true, once: true, passive: true }); });
      await finger('touchStart', at);
      const touched = await button.evaluate((of) => ({ on: of.contains(window.touched?.target), top: window.touched?.top }));
      if (!touched.on) await finger('touchCancel');
      expect(touched.on, `the finger is on ${name}`).toBe(true);
      was = touched.top;
    }).toPass({ timeout: 10000 });
    return { at, was };
  };
  // stands waits until the list stands still, and says where.
  const stands = () => box.evaluate((of) => new Promise((done, fail) => {
    const until = performance.now() + 10000;
    let last = NaN;
    let same = 0;
    const look = () => {
      same = of.scrollTop === last ? same + 1 : 0;
      last = of.scrollTop;
      if (same >= 15) done(last);
      else if (performance.now() > until) fail(new Error(`the list still moves after 10 s, at ${last}`));
      else requestAnimationFrame(look);
    };
    look();
  }));
  for (const over of ['.chat-newer', '.chat-over button']) {
    const { at, was } = await down(phone.locator(`.chat-channel-pane ${over}`).first(), over);
    for (let by = 20; by <= 200; by += 20) await finger('touchMove', { ...at, y: at.y + by });
    // The finger rests before it is taken away. Otherwise the list coasts on, the further the faster
    // the moves came, up to where older posts load; and a tap in that time only stops it.
    const now = await stands();
    await finger('touchEnd');
    expect(was - now, `how far a swipe on ${over} scrolls`).toBeGreaterThan(100);
  }
  await phone.locator('.chat-channel-pane .chat-newer').tap();
  await expect(phone.getByText('A heron flies off.')).toBeInViewport();
  await context.close();
});

test('the phone has a plain field, and the one that draws when that is switched on', async ({ browser }) => {
  const context = await phoneOf(browser, devices['iPhone 13']);
  const phone = await context.newPage();
  let on = false;
  await formatting(phone, () => on);
  const { channels } = await (await context.request.get('/v1/chat/channels')).json();
  const { id } = channels.find((entry) => entry.address === 'ch:webshop/design');
  await phone.goto(`/chat/${id}`);
  await expect(phone.locator('.chat-composer textarea')).toBeVisible();
  on = true;
  const box = phone.locator('.chat-composer .cm-content');
  await expect(box).toBeVisible();
  await box.tap();
  await phone.keyboard.type('Swans:');
  await phone.keyboard.press('Enter');
  await phone.keyboard.type('- one');
  await phone.keyboard.press('Enter');
  await phone.keyboard.type('two');
  await expect(box.locator('.chat-ed-bullet')).toHaveCount(2);
  await written(box).toBe('Swans:\n- one\n- two');
  await phone.getByRole('button', { name: 'Send', exact: true }).tap();
  await expect(phone.locator('.chat-post').filter({ hasText: 'Swans:' }).locator('li')).toHaveText(['one', 'two']);
  // Enter is a line of code there, and goes on below the box from the second empty one.
  await box.tap();
  await phone.keyboard.type('```');
  await expect(box.locator('.chat-ed-head')).toBeVisible();
  await phone.keyboard.type('let teal;');
  for (let n = 0; n < 2; n += 1) await phone.keyboard.press('Enter');
  await written(box).toBe('```\nlet teal;\n\n\n```');
  await phone.keyboard.press('Enter');
  await phone.keyboard.type('below');
  await written(box).toBe('```\nlet teal;\n```\nbelow');
  await phone.keyboard.press('Control+a');
  await phone.keyboard.press('Delete');
  // Switched off, the plain one is back with what is written.
  await box.tap();
  await phone.keyboard.type('Geese');
  on = false;
  await expect(phone.locator('.chat-composer textarea')).toHaveValue('Geese');
  await expect(phone.locator('.chat-composer textarea')).toBeFocused();
  await phone.keyboard.type(' stay');
  await expect(phone.locator('.chat-composer textarea')).toHaveValue('Geese stay');
  await context.close();
});

test('on an Android phone Send takes the word that is not finished, and the next post loses none', async ({ browser, browserName }) => {
  test.skip(browserName !== 'chromium', 'only Chrome lets a test compose a word');
  const context = await phoneOf(browser, devices['Pixel 7']);
  const phone = await context.newPage();
  const errors = [];
  phone.on('pageerror', (error) => errors.push(error.message));
  await formatting(phone, () => true);
  const { channels } = await (await context.request.get('/v1/chat/channels')).json();
  await phone.goto(`/chat/${channels.find((entry) => entry.address === 'ch:webshop/design').id}`);
  const box = phone.locator('.chat-composer .cm-content');
  await box.tap();
  // As its keyboard does it: a word grows letter by letter, and is done with what comes after.
  const keys = await context.newCDPSession(phone);
  const put = async (word) => { for (let n = 1; n <= word.length; n += 1) await keys.send('Input.imeSetComposition', { text: word.slice(0, n), selectionStart: n, selectionEnd: n }); };
  const done = (text) => keys.send('Input.insertText', { text });
  for (const words of [['Herons', 'look'], ['Storks', 'stay']]) {
    await put(words[0]);
    await done(words[0]);
    await done(' ');
    await put(words[1]);
    await written(box).toBe(words.join(' '));
    await phone.getByRole('button', { name: 'Send', exact: true }).tap();
    await expect(phone.locator('.chat-post .chat-text').filter({ hasText: words[0] })).toHaveText(words.join(' '));
    await written(box).toBe('');
    await box.tap();
  }
  expect(errors).toEqual([]);
  await context.close();
});

test('asking somebody, answering in the thread, and marking it done', async ({ page }) => {
  await open(page, 'design');
  await field(page).fill('Which blue for the button?');
  await page.locator('.chat-channel-pane').getByRole('button', { name: '? Ask' }).click();
  await page.getByLabel('Whom to ask').fill('checkout');
  await page.keyboard.press('Enter');
  await page.locator('.chat-channel-pane').getByRole('button', { name: 'Send' }).click();
  const chip = page.locator('.chat-thread-chip').filter({ hasText: 'waiting for checkout-ui' });
  await expect(chip).toBeVisible();
  await chip.click();
  await expect(field(page, 'thread')).toBeFocused();
  await field(page, 'thread').fill('The darker one is easier to read.');
  await field(page, 'thread').press('Enter');
  await expect(page.locator('.chat-thread-pane .chat-post').filter({ hasText: 'The darker one' })).toBeVisible();
  await page.locator('.chat-thread-pane .chat-done').click();
  await expect(page.locator('.chat-thread-pane .chat-status-done')).toBeVisible();
  await page.locator('.chat-thread-pane').getByRole('button', { name: 'Reopen' }).click();
  await expect(page.locator('.chat-thread-pane .chat-status-done')).toHaveCount(0);
});

test('waiting for you: a question opens from the list, and leaves it when answered', async ({ page }) => {
  await open(page, 'webshop');
  await page.getByRole('link', { name: /Waiting for you/ }).click();
  await expect(page).toHaveURL(/\/chat\/waiting$/);
  const yours = page.locator('.chat-waiting-yours');
  await expect(yours.first()).toBeVisible();
  const before = await yours.count();
  await yours.first().locator('.chat-waiting-title').click();
  await field(page, 'thread').fill('Yes, do it');
  await field(page, 'thread').press('Enter');
  await expect(page.locator('.chat-thread-pane .chat-post').filter({ hasText: 'Yes, do it' })).toHaveCount(1);
  await page.goBack();
  await expect(page).toHaveURL(/\/chat\/waiting$/);
  await expect(yours).toHaveCount(before - 1);
  await page.reload();
  await expect(page.getByRole('heading', { name: 'Waiting for you' })).toBeVisible();
});

test('the list marks what is new, the same in every window, until it was open', async ({ page, context }) => {
  const other = await context.newPage();
  for (const one of [page, other]) await one.goto('/chat/waiting');
  await expect(channel(page, 'webshop')).toBeVisible();
  // As if the question to the operator, and the answer under it that names
  // them, had just come: other tests may have read them.
  await page.evaluate(async () => {
    const ask = async (path, body) => {
      const response = await fetch(`/v1/chat/${path}`, body ? { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(body) } : {});
      if (!response.ok) throw new Error(await response.text());
      return response.json();
    };
    const { posts } = await ask('history?channel=ch:webshop/main&limit=50');
    const question = posts.find((post) => post.body.startsWith('One address form'));
    const { replies } = await ask(`threads?post=${question.id}`);
    for (const post of [question, replies.find((reply) => reply.body.startsWith('@operator'))]) await ask('read', { post: post.id, unread: true });
  });
  const count = (one) => channel(one, 'webshop').locator('.ui-badge:not(.chat-stuck-count)');
  for (const one of [page, other]) {
    await expect(channel(one, 'webshop')).toHaveClass(/chat-channel-new/);
    await expect(count(one)).toHaveText('2');
  }
  await channel(page, 'webshop').click();
  // The answer was not seen: it is in the thread, and keeps the name bright.
  for (const one of [page, other]) {
    await expect(count(one)).toHaveText('1');
    await expect(channel(one, 'webshop')).toHaveClass(/chat-channel-new/);
  }
  await expect(page.locator('.chat-post').filter({ hasText: 'One address form' }).locator('.chat-thread-chip .ui-badge')).toHaveText('1');
  await page.getByRole('button', { name: '1 new for you in a thread' }).click();
  await expect(page.locator('.chat-thread-pane .chat-new-line')).toBeInViewport();
  for (const one of [page, other]) {
    await expect(count(one)).toHaveCount(0);
    await expect(channel(one, 'webshop')).not.toHaveClass(/chat-channel-new/);
  }
  await expect(page.locator('.chat-thread-news')).toHaveCount(0);
  // On a phone the thread covers the channel, which is then not read with it.
  await page.setViewportSize({ width: 400, height: 800 });
  await page.goto('/chat/waiting');
  const address = await page.evaluate(async () => {
    const { channel: main, posts } = await (await fetch('/v1/chat/history?channel=ch:webshop/main&limit=50')).json();
    const starts = (text) => posts.find((entry) => entry.body.startsWith(text)).id;
    await fetch('/v1/chat/read', { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ post: starts('I can take the category pages'), unread: true }) });
    return `/chat/${main.id}/${starts('One address form')}`;
  });
  await expect(channel(other, 'webshop')).toHaveClass(/chat-channel-new/);
  const read = [];
  page.on('request', (request) => { if (request.url().endsWith('/v1/chat/read')) read.push(request.postDataJSON()); });
  await page.goto(address);
  await expect.poll(() => read.length).toBeGreaterThan(0);
  expect(read.filter((what) => what.channel), 'the thread is read, the channel is not').toEqual([]);
  await expect(channel(other, 'webshop')).toHaveClass(/chat-channel-new/);
  await page.getByRole('button', { name: 'Close this pane' }).click();
  await expect(channel(other, 'webshop')).not.toHaveClass(/chat-channel-new/);
  await page.setViewportSize({ width: 1440, height: 860 });
  // What the operator writes is not new to them.
  await send(page, 'design', ['mine']);
  await page.reload();
  await expect(channel(page, 'design')).toBeVisible();
  await expect(channel(page, 'design')).not.toHaveClass(/chat-channel-new/);
  await other.close();
});

test('the line "New" is above the first new post, and a button goes there', async ({ page }) => {
  await page.goto('/chat/waiting');
  await expect(channel(page, 'releases')).toBeVisible();
  // More of the operator's own than a page holds, after the post that is new.
  await send(page, 'releases', Array.from({ length: 120 }, (_, i) => `Item ${i}`));
  const unread = () => page.evaluate(async () => {
    let before = '';
    for (;;) {
      const { posts, more } = await (await fetch(`/v1/chat/history?channel=ch:webshop/releases&limit=50${before}`)).json();
      const found = posts.find((post) => post.body.startsWith('2.4 goes out'));
      if (found) {
        const response = await fetch('/v1/chat/read', { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ post: found.id, unread: true }) });
        if (!response.ok) throw new Error(await response.text());
        return;
      }
      if (!more) throw new Error('no such post');
      before = `&before=${posts[0].seq}`;
    }
  });
  await unread();
  await expect(channel(page, 'releases')).toHaveClass(/chat-channel-new/);
  await channel(page, 'releases').click();
  await expect(page.getByText('Item 119')).toBeInViewport();
  const button = page.getByRole('button', { name: 'To the first new post' });
  await button.click();
  const line = page.locator('.chat-new-line');
  await expect(line).toBeInViewport();
  await expect(button).toHaveCount(0);
  await expect(page.locator('.chat-new-line + .chat-post')).toContainText('2.4 goes out');
  await expect(channel(page, 'releases')).not.toHaveClass(/chat-channel-new/);
  // Another day: the first post since then, and back to the newest.
  // The day shows once its own line is out of view.
  await page.locator('.chat-channel-pane .chat-scroll').evaluate((el) => { el.scrollTop = 400; });
  await page.getByLabel('Go to a day').fill('2020-01-01');
  await expect(page.locator('.chat-channel-pane .chat-post').first()).toBeInViewport();
  await page.getByRole('button', { name: 'To the newest' }).click();
  await expect(page.getByText('Item 119')).toBeInViewport();
  // Gone once the channel was left.
  await channel(page, 'design').click();
  await channel(page, 'releases').click();
  await expect(page.getByText('Item 119')).toBeInViewport();
  await expect(line).toHaveCount(0);
  await expect(button).toHaveCount(0);
  // Back from another tab the button is there, and the end stays in view.
  await page.locator('nav [data-tab="groups"]').click();
  await send(page, 'releases', Array.from({ length: 10 }, (_, i) => `Later ${i}`));
  await unread();
  await page.locator('nav [data-tab="chat"]').click();
  await expect(button).toBeVisible();
  await expect.poll(() => gapToEnd(page)).toBe(0);
  await send(page, 'releases', ['One more']);
  await expect(page.getByText('One more')).toBeInViewport();
});

test('a post whose answer was lost is there once after sending it again', async ({ page }) => {
  await open(page, 'releases');
  let lost = 0;
  await page.route('**/v1/chat/posts', async (route) => {
    if (lost) { await route.continue(); return; }
    lost += 1;
    await route.fetch(); // the daemon stores it
    await route.abort();
  });
  await field(page).fill('Only one of me');
  await field(page).press('Enter');
  await expect(page.locator('.chat-composer [role="alert"]')).toContainText('No connection. It\'s safe to send it again');
  await written(field(page)).toBe('Only one of me');
  await field(page).press('Enter');
  await written(field(page)).toBe('');
  await page.reload();
  await expect(page.locator('.chat-channel-pane .chat-post').filter({ hasText: 'Only one of me' })).toHaveCount(1);
});

test('a post whose answer was lost, deleted and sent again, is there', async ({ page }) => {
  await open(page, 'releases');
  let lost = 0;
  await page.route('**/v1/chat/posts', async (route) => {
    if (lost || route.request().method() !== 'POST') { await route.continue(); return; }
    lost += 1;
    await route.fetch();
    await route.abort();
  });
  await field(page).fill('Deleted and wanted again');
  await field(page).press('Enter');
  const mine = page.locator('.chat-channel-pane .chat-post').filter({ hasText: 'Deleted and wanted again' });
  await mine.hover();
  await mine.getByRole('button', { name: 'Delete' }).click();
  await page.getByRole('button', { name: 'Delete', exact: true }).last().click();
  await expect(mine).toHaveCount(0);
  await field(page).press('Enter');
  await expect(mine).toHaveCount(1);
  await written(field(page)).toBe('');
});

// transfer makes what a paste or a drop carries, in the page.
const transfer = (page, files) => page.evaluateHandle((list) => {
  const data = new DataTransfer();
  for (const { name, type, base64 } of list) data.items.add(new File([Uint8Array.from(atob(base64), (c) => c.charCodeAt(0))], name, { type }));
  return data;
}, files.map(({ name, type, bytes }) => ({ name, type, base64: Buffer.from(bytes).toString('base64') })));

test('files: pasted, dropped and picked, sent, seen large, and gone with the post', async ({ page }) => {
  await open(page, 'design');
  const picture = await page.locator('.chat-list').screenshot();
  const composer = page.locator('.chat-channel-pane .chat-composer');
  await field(page).focus();
  const pasted = await transfer(page, [{ name: 'list.png', type: 'image/png', bytes: picture }]);
  await pasteInto(field(page), pasted);
  await expect(composer.locator('.att-thumb')).toHaveCount(1);
  // Anywhere on the pane, not only on the field.
  const dropped = await transfer(page, [{ name: 'notes.md', type: 'text/markdown', bytes: '# Notes\n\nThe list, on a small screen.' }]);
  for (const type of ['dragenter', 'dragover', 'drop']) await scroll(page).dispatchEvent(type, { dataTransfer: dropped });
  await composer.locator('input[type="file"]').setInputFiles({ name: 'data.bin', mimeType: 'application/octet-stream', buffer: Buffer.from([1, 2, 3]) });
  await expect(composer.locator('.att-name')).toHaveText(['list.png', 'notes.md', 'data.bin']);
  await composer.getByRole('button', { name: 'Remove data.bin' }).click();
  await field(page).fill('How the list looks');
  await field(page).press('Enter');

  const mine = page.locator('.chat-channel-pane .chat-post').filter({ hasText: 'How the list looks' });
  await expect(mine.locator('.chat-file')).toHaveCount(1);
  await expect.poll(() => mine.locator('.chat-picture img').evaluate((img) => img.naturalWidth)).toBeGreaterThan(100);
  await expect(composer.locator('.att-name')).toHaveCount(0);
  const [frame, img, file] = await Promise.all(['.chat-picture', '.chat-picture img', '.chat-file'].map((part) => mine.locator(part).boundingBox()));
  expect(frame.width - img.width, 'the frame fits the picture').toBeLessThan(4);
  expect(file.y, 'the other files are under the pictures').toBeGreaterThan(frame.y + frame.height);
  await expect.poll(() => gapToEnd(page)).toBe(0);
  const [download] = await Promise.all([page.waitForEvent('download'), mine.getByRole('link', { name: 'Download' }).click()]);
  expect(download.suggestedFilename()).toBe('notes.md');

  // In a thread, Esc closes what is seen large and leaves the thread open.
  await mine.hover();
  await mine.getByRole('button', { name: 'Thread', exact: true }).press('Enter');
  const thread = page.locator('.chat-thread-pane');
  await thread.getByRole('button', { name: 'View list.png' }).click();
  const viewer = page.getByRole('dialog').filter({ hasText: 'list.png' });
  await expect(viewer).toBeVisible();
  await page.keyboard.press('Escape');
  await expect(viewer).toHaveCount(0);
  await expect(thread).toBeVisible();
  await thread.locator('.chat-post').getByRole('button', { name: 'View notes.md', exact: true }).click();
  await expect(page.getByRole('dialog').getByText('The list, on a small screen.')).toBeVisible();
  await page.keyboard.press('Escape');

  // A picture alone is a post as well.
  await field(page, 'thread').focus();
  await pasteInto(field(page, 'thread'), pasted);
  await field(page, 'thread').press('Enter');
  await expect(thread.locator('.chat-picture')).toHaveCount(2);

  // Its text can go and leave the files.
  const own = page.locator(`.chat-channel-pane .chat-post[data-post="${await mine.getAttribute('data-post')}"]`);
  await own.hover();
  await own.getByRole('button', { name: 'Edit' }).click();
  await own.locator('.cm-content').fill('');
  await own.getByRole('button', { name: 'Save' }).click();
  await expect(own.locator('.cm-content')).toHaveCount(0);
  await expect(own).not.toContainText('How the list looks');
  await expect(own.locator('.chat-picture')).toHaveCount(1);

  await own.hover();
  const url = await own.locator('.chat-picture img').getAttribute('src');
  await own.getByRole('button', { name: 'Delete' }).click();
  await page.getByRole('button', { name: 'Delete', exact: true }).last().click();
  await expect(own).toContainText('This post was deleted.');
  await expect(own.locator('.chat-files')).toHaveCount(0);
  expect((await page.request.head(url)).status()).toBe(410);
});

test('a direct message is started from the list, and has its own address after the first post', async ({ page }) => {
  await open(page, 'webshop');
  await page.getByRole('button', { name: 'New direct message' }).click();
  await page.getByRole('dialog').getByRole('combobox').fill('checkout-ui');
  await page.getByRole('option', { name: /checkout-ui/ }).first().click();
  await expect(page).toHaveURL(/\/chat\/dm:agt_/);
  await expect(page.locator('.chat-channel-pane .chat-title')).toContainText('checkout-ui');
  await expect(page.getByText('Nothing here yet.')).toBeVisible();
  // It has the focus, and keeps it, with what is typed next, when the address changes.
  await expect(field(page)).toBeFocused();
  let slow = true;
  await page.route('**/v1/chat/channels*', async (route) => { if (slow) await new Promise((resolve) => { setTimeout(resolve, 600); }); await route.continue(); });
  await page.keyboard.type('Do you have a minute?');
  await page.keyboard.press('Enter');
  await written(field(page)).toBe('');
  await expect(field(page)).toBeEditable();
  await page.keyboard.type('It is about');
  await expect(page).toHaveURL(/\/chat\/ch_/);
  slow = false;
  await page.keyboard.type(' the form');
  await written(field(page)).toBe('It is about the form');
  await field(page).fill('');
  await expect(page.locator('.chat-channel-pane .chat-post').filter({ hasText: 'Do you have a minute?' })).toHaveCount(1);
  const row = page.locator('.chat-direct .chat-channel').filter({ hasText: 'checkout-ui' });
  await expect(row).toHaveAttribute('aria-current', 'page');
  // Picked again, it is the same one.
  await channel(page, 'webshop').click();
  await page.getByRole('button', { name: 'New direct message' }).click();
  await page.getByRole('dialog').getByRole('combobox').fill('checkout-ui');
  await page.getByRole('option', { name: /checkout-ui/ }).first().click();
  await expect(page.getByText('Do you have a minute?')).toBeVisible();
  await expect(page).toHaveURL(/\/chat\/ch_/);
});

// letIn finds an agent or a group by name in the dialog for a new channel. An option's name
// for a screen reader begins with what the agent is doing, so it is found by the name in it.
async function letIn(dialog, name) {
  await dialog.getByLabel('Who is in it: agents or groups').fill(name);
  await dialog.getByRole('option').filter({ has: dialog.page().getByText(name, { exact: true }) }).first().click();
}

test('a channel in no group has those who were chosen, and a place of its own', async ({ page }) => {
  await open(page, 'webshop');
  await page.getByRole('button', { name: 'New channel in no group' }).click();
  const dialog = page.getByRole('dialog');
  await dialog.getByLabel('Name', { exact: true }).fill('winter-sale');
  await letIn(dialog, 'lead');
  await dialog.getByRole('button', { name: 'Create' }).click();
  await expect(dialog).toHaveCount(0);
  await expect(page.locator('.chat-free .chat-channel', { hasText: 'winter-sale' })).toHaveAttribute('aria-current', 'page');
  await expect(page.locator('.chat-channel-pane .chat-facts')).toContainText('in no group');
  const { channel: made, members } = await page.evaluate(async () => (await fetch(`/v1/chat/members?channel=${location.pathname.split('/')[2]}`)).json());
  expect(made.no_group).toBe(true);
  expect(members.map(({ name }) => name)).toContain('lead');
});

test('a private channel is made with those who are invited', async ({ page }) => {
  await open(page, 'webshop');
  await page.getByRole('button', { name: 'New channel', exact: true }).click();
  const dialog = page.getByRole('dialog');
  await dialog.getByLabel('Name', { exact: true }).fill('budget');
  await dialog.getByLabel('What for').fill('What it may cost');
  await dialog.getByLabel(/^Private/).check();
  await letIn(dialog, 'lead');
  await dialog.getByRole('button', { name: 'Create' }).click();
  await expect(dialog).toHaveCount(0);
  await expect(channel(page, 'budget')).toHaveAttribute('aria-current', 'page');
  await expect(page.locator('.chat-channel-pane')).toContainText('What it may cost');
  const members = await page.evaluate(async () => (await fetch(`/v1/chat/members?channel=${location.pathname.split('/')[2]}`)).json());
  expect(JSON.stringify(members)).toContain('"lead"');
  // A name that is taken is refused, and the form stays.
  await page.getByRole('button', { name: 'New channel', exact: true }).click();
  await dialog.getByLabel('Name', { exact: true }).fill('budget');
  await dialog.getByRole('button', { name: 'Create' }).click();
  await expect(dialog.getByRole('alert')).toBeVisible();
});

// inMenu picks an entry of the ⋯ at the top of a channel.
async function inMenu(page, name) {
  await page.getByRole('button', { name: 'More about this channel' }).click();
  await page.getByRole('menuitem', { name }).click();
}

test('a channel is renamed, added to, archived and opened again', async ({ page }) => {
  await open(page, 'webshop');
  await page.getByRole('button', { name: 'New channel', exact: true }).click();
  const dialog = page.getByRole('dialog');
  await dialog.getByLabel('Name', { exact: true }).fill('trial-run');
  await dialog.getByLabel(/^Private/).check();
  await letIn(dialog, 'lead');
  await dialog.getByRole('button', { name: 'Create' }).click();
  await expect(channel(page, 'trial-run')).toHaveAttribute('aria-current', 'page');

  await inMenu(page, 'Edit name and description…');
  await dialog.getByLabel('Name', { exact: true }).fill('trial-two');
  await dialog.getByLabel('What for').fill('What we try first');
  await dialog.getByRole('button', { name: 'Save' }).click();
  await expect(dialog).toHaveCount(0);
  await expect(channel(page, 'trial-two')).toHaveAttribute('aria-current', 'page');
  await expect(page.locator('.chat-description')).toHaveText('What we try first');

  await page.locator('.chat-channel-pane .chat-members-button').click();
  const members = page.locator('.chat-member');
  await expect(members).toHaveCount(2); // lead, and the Steward
  await page.getByRole('button', { name: '＋ Add' }).click();
  await dialog.getByLabel(/^perf-audit/).check();
  await dialog.getByRole('button', { name: 'Add 1' }).click();
  await expect(members).toHaveCount(3);
  await members.filter({ hasText: 'perf-audit' }).locator('.chat-member-row').click();
  await page.locator('.chat-card').getByText('Take out', { exact: true }).click();
  await expect(members).toHaveCount(2);
  await page.getByRole('button', { name: 'Undo' }).click();
  await expect(members).toHaveCount(3);
  await page.locator('.chat-members .chat-close').click();

  await inMenu(page, 'Archive the channel');
  await expect(field(page)).toHaveCount(0);
  await page.getByRole('button', { name: 'Archived channels' }).click();
  await expect(page.getByRole('group', { name: 'Archived channels' })).toContainText('trial-two');
  await page.getByRole('button', { name: 'Open it again' }).click();
  await expect(field(page)).toBeEditable();
  await expect(page.locator('.chat-group .chat-channel').filter({ hasText: 'trial-two' })).toBeVisible();
});

test('a reaction shows at once and on other pages, is found by name, and is taken back', async ({ page, context }) => {
  await open(page, 'webshop');
  await send(page, 'design', ['What do you think of this one?']);
  const other = await context.newPage();
  for (const one of [page, other]) await open(one, 'design');
  const post = (one) => one.locator('.chat-channel-pane .chat-post').filter({ hasText: 'What do you think of this one?' });
  const pill = (one, emoji) => post(one).locator('.chat-reaction').filter({ hasText: emoji });
  await post(page).hover();
  await post(page).locator('.chat-post-react').click();
  await page.getByRole('combobox', { name: 'Search an emoji' }).fill('rocket');
  await page.keyboard.press('Enter');
  await expect(page.locator('.chat-emoji-popover')).toHaveCount(0);
  for (const one of [page, other]) await expect(pill(one, '🚀')).toHaveAttribute('aria-pressed', 'true');
  await expect(post(page).locator('.chat-edited')).toHaveCount(0);

  // The thread has it on its first post, and there it is taken back.
  await post(page).hover();
  await post(page).getByRole('button', { name: 'Thread', exact: true }).press('Enter');
  const first = page.locator('.chat-thread-pane .chat-first');
  await first.locator('.chat-reaction').filter({ hasText: '🚀' }).click();
  await expect(first.locator('.chat-reactions')).toHaveCount(0);
  for (const one of [page, other]) await expect(pill(one, '🚀')).toHaveCount(0);
  await page.reload();
  await expect(post(page)).toBeVisible();
  await expect(pill(page, '🚀')).toHaveCount(0);
  await other.close();
});

test('a group folds here and in Groups together, also on another page, until that is switched off', async ({ page, context }) => {
  await open(page, 'webshop');
  const groups = await context.newPage();
  await groups.goto('/groups');
  const box = groups.locator('.group-box[data-group-key="webshop"]');
  await expect(box).toHaveClass(/\bopen\b/);
  await expect(channel(page, 'design')).toBeVisible();

  await channel(page, 'webshop').focus();
  await page.keyboard.press('ArrowLeft');
  await expect(channel(page, 'webshop')).toHaveAttribute('aria-expanded', 'false');
  await expect(channel(page, 'design')).toHaveCount(0);
  await expect(box).not.toHaveClass(/\bopen\b/);
  await box.locator('.group-toggle').first().click();
  await expect(channel(page, 'design')).toBeVisible();

  const sync = page.getByRole('button', { name: 'Fold and order together with the Groups tab' });
  await sync.click();
  await page.locator('.chat-tree-row').filter({ has: channel(page, 'webshop') }).locator('.chat-tree-fold').click();
  await expect(channel(page, 'design')).toHaveCount(0);
  await expect(box).toHaveClass(/\bopen\b/);
  // The open one stays in sight, and nothing unfolds for it.
  await page.goto('/chat/waiting');
  await page.getByLabel('Jump to a channel or an agent').fill('design');
  await page.locator('.chat-found .chat-channel').first().click();
  await expect(channel(page, 'design')).toHaveAttribute('aria-current', 'page');
  await expect(channel(page, 'releases')).toHaveCount(0);
  await sync.click();
  await expect(channel(page, 'releases')).toBeVisible();
  await groups.close();
});

test('reading along: off at first, then what the operator is not in, to read only', async ({ page }) => {
  await open(page, 'webshop');
  const along = page.getByRole('switch', { name: /Reading along/ });
  const block = page.getByRole('group', { name: 'Reading along' });
  await expect(along).not.toBeChecked();
  await expect(channel(page, 'design')).toBeVisible();
  await expect(page.locator('.chat-list')).not.toContainText('release-keys');
  await along.check();
  await expect(block).toContainText('Between agents');
  await expect(block.locator('.chat-channel-new, .ui-badge')).toHaveCount(0);
  await block.locator('.chat-channel').filter({ hasText: /lead.*checkout-ui|checkout-ui.*lead/ }).first().click();
  await expect(page.locator('.chat-channel-pane')).toContainText('I rebase on main in ten minutes');
  await expect(page.locator('.chat-reads-along')).toContainText('they do not see that you read it');
  await expect(field(page)).toHaveCount(0);
  await expect(page.locator('.chat-channel-pane').getByRole('button', { name: 'Join' })).toHaveCount(0);
  // Off: it goes, and so does what was open.
  await along.uncheck();
  await expect(block).toHaveCount(0);
  await expect(page.locator('.chat-reads-along')).toHaveCount(0);

  // A private channel is joined, and is then as any other, until it is left.
  await along.check();
  await block.getByRole('button', { name: 'Join release-keys' }).click();
  await expect(page.locator('.chat-group .chat-channel').filter({ hasText: 'release-keys' })).toBeVisible();
  await channel(page, 'release-keys').click();
  await expect(field(page)).toBeEditable();
  await inMenu(page, 'Leave');
  await expect(block).toContainText('You left');
  await expect(block.getByRole('button', { name: 'Join release-keys' })).toBeVisible();
  await page.reload();
  await expect(channel(page, 'design')).toBeVisible();
  await expect(along).not.toBeChecked();
  await expect(page.locator('.chat-list')).not.toContainText('release-keys');
});

test('an agent that is offline: said before sending, and offered to start after', async ({ page }) => {
  await open(page, 'webshop');
  const line = page.locator('.chat-offline');
  const offer = page.locator('.chat-offer');
  await expect(line).toHaveCount(0); // the group's owner is online
  await field(page).fill('@perf-audit is the budget met?');
  await expect(line).toContainText('perf-audit is offline and gets this when it starts');
  await field(page).fill('Is the budget met?');
  await expect(line).toHaveCount(0);
  await field(page).fill('@perf-audit is the budget met?');
  await field(page).press('Enter');
  await expect(offer).toContainText('perf-audit is offline. Do you want to start it?');
  // Its folder is not there in the sandbox: the dashboard's own dialog asks.
  await offer.getByRole('button', { name: 'Start perf-audit' }).click();
  await page.getByRole('dialog').getByRole('button', { name: 'Cancel' }).click();
  await expect(offer.getByRole('button', { name: 'Start perf-audit' })).toBeEnabled();
  await offer.getByRole('button', { name: 'Hide this' }).click();
  await expect(offer).toHaveCount(0);
  await field(page).fill('@perf-audit and today?');
  await field(page).press('Enter');
  await written(field(page)).toBe('');
  await expect(page.locator('.chat-post').filter({ hasText: 'and today?' })).toHaveCount(1);
  await expect(offer).toHaveCount(0); // asked once
});

test('the list is made wider by dragging its edge, and stays so', async ({ page }) => {
  await open(page, 'webshop');
  const width = async () => Math.round((await page.locator('.chat-list').boundingBox()).width);
  const before = await width();
  const drag = async (by) => {
    const grip = await page.locator('.chat-grip-list').boundingBox();
    const [x, y] = [grip.x + grip.width / 2, grip.y + 200];
    await page.mouse.move(x, y);
    await page.mouse.down();
    await page.mouse.move(x + by, y, { steps: 5 });
    await page.mouse.up();
  };
  await drag(70);
  await expect.poll(width).toBe(before + 70);
  await page.reload();
  await expect(channel(page, 'webshop')).toBeVisible();
  await expect.poll(width).toBe(before + 70);
  await drag(-70);
  await expect.poll(width).toBe(before);
});

test('members, their status, and the field that finds agents and channels', async ({ page }) => {
  await open(page, 'webshop');
  await expect(page.locator('.chat-members')).toHaveCount(0);
  await page.locator('.chat-channel-pane .chat-members-button').click();
  const members = page.locator('.chat-member');
  await expect(members.filter({ hasText: 'perf-audit' })).toContainText('offline');
  await expect(members.locator('.chat-dot').first()).toBeVisible();
  await page.getByRole('searchbox', { name: 'Find a member by name or id' }).fill('perf-au');
  await expect(members).toHaveCount(1);
  await members.locator('.chat-member-row').click();
  const card = page.locator('.chat-card');
  await expect(card.getByRole('button', { name: 'Start', exact: true })).toBeVisible();
  // Beside the panel, over none of its rows.
  const [its, panel] = [await card.boundingBox(), await page.locator('.chat-members').boundingBox()];
  expect(its.x + its.width).toBeLessThanOrEqual(panel.x);
  await members.locator('.chat-member-row').click();
  await expect(card).toHaveCount(0);
  await members.locator('.chat-member-row').click();
  await card.getByText('Message', { exact: true }).click();
  await expect(page.locator('.chat-channel-pane .chat-title')).toContainText('perf-audit');
  await page.locator('.chat-members .chat-close').click();
  await expect(page.locator('.chat-members')).toHaveCount(0);

  const jump = page.getByRole('searchbox', { name: 'Jump to a channel or an agent' });
  await jump.fill('desig');
  await jump.press('Enter');
  await expect(channel(page, 'design')).toHaveAttribute('aria-current', 'page');
  // What the operator is not in is found too, and the switch stays off.
  await jump.fill('between agents');
  await page.locator('.chat-found .chat-channel').first().click();
  await expect(page.locator('.chat-reads-along').first()).toBeVisible();
  await expect(page.getByRole('switch', { name: /Reading along/ })).not.toBeChecked();
});

test('the operator\'s own card, by a click on their name', async ({ page }) => {
  await open(page, 'design');
  await field(page).fill('Mine, for the card.');
  await page.locator('.chat-channel-pane').getByRole('button', { name: 'Send' }).click();
  await expect(page.locator('.chat-channel-pane .chat-post').filter({ hasText: 'Mine, for the card.' })).toHaveCount(1);
  // A post that follows on from another has no name of its own.
  const me = page.locator('.chat-channel-pane .chat-author[data-card="operator"]').last();
  await me.click();
  const card = page.getByRole('dialog', { name: 'About you' });
  await expect(card).toContainText('operator (you)');
  await card.getByRole('menuitem', { name: 'Notifications…' }).click();
  await expect(card).toHaveCount(0);
  await expect(page.getByRole('dialog').filter({ hasText: 'Push me when' })).toBeVisible();
  await page.getByRole('dialog').getByRole('button', { name: 'Close', exact: true }).click();
  await me.click();
  await card.getByRole('menuitem', { name: 'Your posts' }).click();
  await expect(page.locator('.chat-search .chat-hit').filter({ hasText: 'Mine, for the card.' })).toHaveCount(1);
});

test('the details of an agent and of a channel, by right-click, click and keyboard', async ({ page }) => {
  await open(page, 'webshop');
  const card = page.locator('.chat-card');
  await page.locator('.chat-author[data-card^="agt_"]').last().click({ button: 'right' });
  await expect(card).toContainText('webshop');
  await expect(card).toContainText('Runs on');
  await card.getByRole('button', { name: 'More details' }).click();
  await expect(card).toContainText('Folder');
  await page.keyboard.press('Escape');
  await expect(card).toHaveCount(0);
  await page.keyboard.press('Enter'); // the focus is back at the name
  await expect(card).toBeVisible();
  await page.keyboard.press('Escape');
  await expect(card).toHaveCount(0);

  // A pointer that rests on a picture opens it too, and takes it along when it leaves.
  await page.locator('.chat-list').hover({ position: { x: 5, y: 5 } });
  await page.locator('.chat-post:not(:has(> .chat-stuck)) > .chat-avatar[data-card^="agt_"]').last().hover();
  await expect(card).toContainText('Runs on');
  await card.hover();
  await page.locator('.chat-list').hover({ position: { x: 5, y: 5 } });
  await expect(card).toHaveCount(0);

  // One that is stuck in its terminal says that instead.
  await page.getByRole('button', { name: /^payments-fix is stuck in its terminal/ }).last().hover();
  await expect(card).toContainText('payments-fix needs you in its terminal');
  await expect(card.getByRole('button', { name: 'Open terminal' })).toBeVisible();
  await page.keyboard.press('Escape');
  await expect(card).toHaveCount(0);

  await channel(page, 'design').click({ button: 'right' });
  await expect(card).toContainText('design');
  await expect(channel(page, 'webshop')).toHaveAttribute('aria-current', 'page');
  await card.getByRole('menuitem', { name: 'Show in Groups' }).click();
  await expect(page).not.toHaveURL(/\/chat/);
  await expect(page.locator('.group-box[data-group-key="webshop"]').first()).toBeInViewport();
});

test('search: names at first, messages when asked, and a hit far up opens at its place', async ({ page }) => {
  await open(page, 'webshop');
  await send(page, 'design', ['A heron stands in the water.', ...Array.from({ length: 110 }, (_, i) => `Reed ${i}.`)]);
  const jump = page.getByRole('searchbox', { name: 'Jump to a channel or an agent' });
  await jump.fill('heron');
  await jump.press('Enter');
  const pane = page.getByRole('region', { name: 'Search' });
  await expect(pane).toContainText('Nothing found');
  await expect(pane).toContainText('Messages were not searched');
  await pane.getByRole('checkbox', { name: 'Also search in messages' }).check();
  const hit = pane.locator('.chat-hit').filter({ hasText: 'A heron stands' });
  await expect(hit.locator('mark')).toHaveText('heron');
  await hit.click();
  const post = page.locator('.chat-post-found');
  await expect(post).toContainText('A heron stands');
  await expect(post).toBeInViewport();
  await expect(page.getByText('Reed 109.')).toHaveCount(0);
  await page.getByRole('button', { name: 'To the newest' }).click();
  await expect(page.getByText('Reed 109.')).toBeInViewport();
  // Back, and a load of the address, find the same.
  await page.goBack();
  await expect(hit).toBeVisible();
  await page.reload();
  await expect(hit).toBeVisible();
});

test('a picked option stands in the open thread at once, with Undo', async ({ page }) => {
  needsAgent();
  const { id } = await asAgent('POST', 'posts', { channel: 'ch:webshop/design', body: '@operator Which paper for the plover?', ask: 'operator', options: [{ label: 'Rough paper' }, { label: 'Smooth paper' }] });
  const { channels } = await page.goto('/').then(() => page.evaluate(async () => (await fetch('/v1/chat/channels')).json()));
  await page.goto(`/chat/${channels.find((entry) => entry.address === 'ch:webshop/design').id}/${id}`);
  const pane = page.locator('.chat-thread-pane');
  const answer = pane.getByRole('log').locator('.chat-post').filter({ has: page.locator('.chat-text', { hasText: /^Rough paper$/ }) });
  await pane.getByRole('button', { name: 'Rough paper' }).click();
  await expect(pane.locator('.chat-post-sending')).toContainText('Rough paper', { timeout: 1000 });
  await pane.locator('.chat-sending-undo').click();
  await expect(answer).toHaveCount(0);
  await pane.getByRole('button', { name: 'Rough paper' }).click();
  await expect(answer).toHaveCount(1);
  await expect(pane.locator('.chat-post-sending')).toHaveCount(0, { timeout: 15000 });
  await expect(answer).toHaveCount(1);
});

test('a question with options: a click picks, and nothing waits any more', async ({ page }) => {
  await page.goto('/chat/waiting');
  const row = page.locator('.chat-waiting-yours').filter({ hasText: 'When does it go out?' });
  await row.getByRole('button', { name: /^Now/ }).click();
  await row.getByRole('button', { name: 'Undo' }).click();
  await expect(row.getByRole('button', { name: 'Undo' })).toHaveCount(0);
  await row.getByRole('button', { name: /^With 2\.4/ }).click();
  await expect(row.locator('.chat-choice-by')).toHaveText('Sent in a moment');
  await expect(row).toHaveCount(0, { timeout: 20000 });
  await open(page, 'checkout-bug');
  const post = page.locator('.chat-channel-pane .chat-post').filter({ hasText: 'When does it go out?' });
  const chip = post.locator('.chat-thread-chip');
  // In the channel it is one line then, and its thread has the options.
  await expect(post.locator('.chat-settled-how')).toHaveText('✓ With 2.4 · you');
  await expect(post.locator('.chat-choice')).toHaveCount(0);
  await expect(chip).toContainText('1 reply');
  await expect(chip).not.toContainText('waiting');
  // Another one, and leaving the page sends it at once.
  await chip.click();
  const whole = page.locator('.chat-thread-pane .chat-post').filter({ has: page.locator('.chat-choices') });
  await expect(whole.locator('.chat-choice-by')).toHaveText('You picked With 2.4');
  await whole.getByRole('button', { name: /^Now/ }).click();
  await expect(whole.locator('.chat-choice-by')).toHaveText('Sent in a moment');
  await page.reload();
  await expect(chip).toContainText('2 replies');
  await expect(post.locator('.chat-settled-how')).toHaveText('✓ Now · you');
  await expect(page.locator('.chat-thread-pane .chat-post').filter({ hasText: 'Now (was: With 2.4)' })).toBeVisible();
  await page.locator('.chat-thread-pane .chat-done').click();
  await expect(whole.locator('.chat-choices button')).toHaveCount(0);
});

test('a question that needs no answer is ended, by whom it asks and by who asked', async ({ page }) => {
  needsAgent();
  const ask = (body, more) => asAgent('POST', 'posts', { channel: 'ch:webshop/design', body, ask: 'operator', ...more });
  const { id } = await ask('@operator Which frame for the wren?', { options: [{ label: 'Oak' }, { label: 'Pine' }] });
  const plain = await ask('@operator May I hang the wren?');
  await open(page, 'design');
  const row = (post) => page.locator(`.chat-channel-pane .chat-post[data-post="${post}"]`);
  await row(id).getByRole('button', { name: 'Dismiss' }).click();
  await row(id).locator('.chat-ended-undo').click();
  await row(id).getByRole('button', { name: 'Dismiss' }).click();
  await expect(row(id).locator('.chat-settled-how')).toHaveText('Dismissed (you)', { timeout: 15000 });
  await expect(row(id).locator('.chat-thread-chip')).toContainText('1 reply');
  await asAgent('PATCH', 'questions', { question: plain.id, end: true, why: 'it hangs' });
  await expect(row(plain.id).locator('.chat-settled-how')).toContainText('it hangs');
  await expect(row(plain.id)).not.toContainText('waiting');
  await row(id).locator('.chat-thread-chip').click();
  const thread = page.locator('.chat-thread-pane');
  await thread.getByRole('button', { name: 'Reopen' }).click();
  await expect(thread.getByRole('button', { name: 'Oak' })).toBeVisible();
  await expect(row(id).locator('.chat-thread-chip')).toContainText('waiting for you');
  // Something else ends it too, and what is written at once comes after that.
  await thread.getByRole('button', { name: 'Something else…' }).click();
  await expect(field(page, 'thread')).toBeFocused();
  await page.keyboard.type('Leave the wren without a frame.');
  await page.keyboard.press('Enter');
  const texts = thread.getByRole('log').locator('.chat-post .chat-text');
  await expect(texts.last()).toHaveText('Leave the wren without a frame.', { timeout: 15000 });
  await expect(texts.nth(-2)).toContainText('dismissed the question and will explain what to do instead. No option was chosen.');
  await expect(row(id).locator('.chat-settled-how')).toHaveText('Dismissed, to be explained in the thread (you)');
});

test('a post that is done is one line in its channel, unfolds there, and a question in it opens it again', async ({ page }) => {
  await open(page, 'design');
  await field(page).fill('The heron is painted.\n\nWith three coats.');
  await page.locator('.chat-channel-pane').getByRole('button', { name: 'Send' }).click();
  const post = page.locator('.chat-channel-pane .chat-post').filter({ hasText: 'The heron is painted.' });
  await expect(post).toHaveCount(1);
  await expect(post).toContainText('With three coats.');
  const id = await post.getAttribute('data-post');
  await post.hover();
  await post.getByRole('button', { name: 'Mark done' }).click();
  await expect(post).toHaveClass(/chat-post-folded/);
  await expect(post).not.toContainText('With three coats.');
  await post.locator('.chat-folded-line').click();
  await expect(post).toContainText('With three coats.');
  await expect(post.locator('.chat-fold')).toBeFocused();
  await post.locator('.chat-fold').click();
  await expect(post.locator('.chat-folded-line')).toBeFocused();
  // Folded from the end of a post that is higher than the view, its line is in the view.
  const long = await page.evaluate(async () => {
    const send = async (method, path, body) => (await fetch(`/v1/chat/${path}`, { method, headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(body) })).json();
    const { id: thread } = await send('POST', 'posts', { channel: 'ch:webshop/design', body: Array.from({ length: 90 }, (_, n) => `Feather ${n}.`).join('\n\n') });
    for (let n = 0; n < 30; n += 1) await send('POST', 'posts', { channel: 'ch:webshop/design', body: `After the feathers ${n}.` });
    await send('PATCH', 'threads', { thread, done: true });
    return thread;
  });
  const tall = page.locator(`.chat-channel-pane [data-post="${long}"]`);
  await tall.locator('.chat-folded-line').click();
  await tall.locator('.chat-fold').click();
  await expect(tall.locator('.chat-folded-line')).toBeInViewport();
  // A question in it opens it again.
  const ask = await page.evaluate(async (thread) => (await fetch('/v1/chat/posts', { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ thread, body: 'A fourth coat?', ask: 'checkout-ui' }) })).ok, id);
  expect(ask).toBe(true);
  await expect(post).not.toHaveClass(/chat-post-folded/);
  await post.hover();
  await post.getByRole('button', { name: 'Mark done' }).click();
  await expect(post).toHaveClass(/chat-post-folded/);
  await page.reload();
  await expect(post).toHaveClass(/chat-post-folded/);
});

test('a thread proposed as done waits for whoever began it: Not yet, then Confirm', async ({ page }) => {
  needsAgent();
  await open(page, 'design');
  await field(page).fill('Please paint the lapwing.');
  await page.locator('.chat-channel-pane').getByRole('button', { name: 'Send' }).click();
  const post = page.locator('.chat-channel-pane .chat-post').filter({ hasText: 'Please paint the lapwing.' });
  await expect(post).toHaveCount(1);
  const id = await post.getAttribute('data-post');
  await asAgent('PATCH', 'threads', { thread: id, propose: true, body: 'Painted, in two coats.' });
  const box = post.getByRole('group', { name: 'Is it done?' });
  await expect(box).toContainText('checkout-ui thinks so');
  await box.getByRole('button', { name: 'Not yet' }).click();
  await box.getByLabel('What is missing').fill('The crest is missing.');
  await page.keyboard.press('Enter');
  await expect(box).toHaveCount(0);
  await expect(post).not.toHaveClass(/chat-post-folded/);
  // The second time from Waiting for you.
  await asAgent('PATCH', 'threads', { thread: id, propose: true, body: 'Now with the crest.' });
  await page.goto('/chat/waiting');
  const row = page.locator('.chat-waiting-confirm').filter({ hasText: 'Please paint the lapwing.' });
  await expect(row).toContainText('Now with the crest.');
  await row.getByRole('button', { name: 'Confirm' }).click();
  await expect(row).toHaveCount(0);
  await page.goBack();
  await expect(post).toHaveClass(/chat-post-folded/);
  // What comes after that is a small grey sign and no number, until the thread is opened.
  await expect(post.locator('.chat-quiet')).toHaveCount(0);
  await asAgent('POST', 'posts', { thread: id, body: '@operator And varnished.' });
  await expect(post.locator('.chat-quiet')).toBeVisible();
  await expect(post.locator('.ui-badge-warn')).toHaveCount(0);
  await post.locator('.chat-folded-replies').click();
  await expect(post.locator('.chat-quiet')).toHaveCount(0);
  await page.keyboard.press('Escape');
  // The other way round the agent is asked, and nothing closes by itself.
  const { id: theirs } = await says('design', 'I will paint the dunlin.');
  await page.locator(`.chat-channel-pane [data-post="${theirs}"]`).hover();
  await page.locator(`.chat-channel-pane [data-post="${theirs}"]`).getByRole('button', { name: 'I think it’s done' }).click();
  await page.getByLabel('What was done').fill('I see the dunlin, fine.');
  await page.keyboard.press('Enter');
  await expect(page.locator('.chat-thread-pane .chat-post').filter({ hasText: 'I see the dunlin, fine.' })).toBeVisible();
  await expect(page.locator('.chat-think-done')).toHaveCount(0);
  await asAgent('PATCH', 'threads', { thread: theirs, done: true, confirm: true });
  await expect(page.locator('.chat-thread-pane .chat-status-done')).toBeVisible();
});

test('several done threads are confirmed in one go, and one with a new answer is not', async ({ page }) => {
  needsAgent();
  await open(page, 'design');
  const ids = {};
  for (const bird of ['heron', 'egret', 'curlew']) {
    ids[bird] = await page.evaluate(async (body) => (await (await fetch('/v1/chat/posts', { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ channel: 'ch:webshop/design', body }) })).json()).id, `Please draw the ${bird}.`);
    await asAgent('PATCH', 'threads', { thread: ids[bird], propose: true, body: `The ${bird} is drawn.` });
  }
  await page.goto('/chat/waiting');
  const row = (bird) => page.locator('.chat-waiting-confirm').filter({ hasText: `Please draw the ${bird}.` });
  for (const bird of ['heron', 'egret', 'curlew']) await row(bird).locator('.chat-confirm-tick input').check();
  const all = page.locator('.chat-confirm-all');
  await expect(all).toHaveText('✓ Confirm 3');
  await all.click();
  await page.locator('.chat-confirm-undo').click();
  await expect(row('heron').getByRole('button', { name: 'Not yet' })).toBeVisible();
  for (const bird of ['heron', 'egret', 'curlew']) await row(bird).locator('.chat-confirm-tick input').check();
  await all.click();
  // It comes while the three wait to be sent.
  await asAgent('POST', 'posts', { thread: ids.egret, body: 'Wait, a leg is missing.' });
  await expect(page.locator('.chat-confirm-kept')).toContainText('2 threads confirmed, 1 not', { timeout: 15000 });
  await expect(row('heron')).toHaveCount(0);
  await expect(row('curlew')).toHaveCount(0);
  await row('egret').getByRole('button', { name: '✓ Confirm' }).click();
  await expect(row('egret')).toHaveCount(0);
});

test('the threads: open and done, in one channel or all, and rows that stay while one looks', async ({ page }) => {
  await open(page, 'design');
  const say = (body, more) => page.evaluate(async (post) => {
    const response = await fetch('/v1/chat/posts', { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(post) });
    if (!response.ok) throw new Error(await response.text());
    return (await response.json()).id;
  }, { body, ...more });
  const [otter, badger] = [await say('The otter thread begins.', { channel: 'ch:webshop/design' }), await say('The badger thread begins.', { channel: 'ch:webshop/design' })];
  await say('One for the otter.', { thread: otter });
  await say('One for the badger.', { thread: badger });
  await page.locator('.chat-threads-button').click();
  const rows = page.locator('.chat-thread-row');
  await expect(rows.nth(0)).toContainText('The badger thread begins.');
  await expect(rows.nth(0)).toContainText('One for the badger.');
  await expect(rows.nth(1)).toContainText('The otter thread begins.');
  await say('Another for the otter.', { thread: otter });
  await expect(rows.nth(1)).toContainText('Another for the otter.');
  await expect(rows.nth(0)).toContainText('badger');
  await page.getByRole('button', { name: 'New answers' }).click();
  await expect(rows.nth(0)).toContainText('otter');
  // Done in the thread, the way back, and in the other list.
  await rows.nth(0).click();
  await page.locator('.chat-thread-pane .chat-done').click();
  await expect(page.locator('.chat-thread-pane .chat-status-done')).toBeVisible();
  await page.getByRole('button', { name: '‹ Threads' }).click();
  await expect(rows.nth(0)).toContainText('otter');
  await expect(rows.nth(0).locator('.ui-tag')).toHaveText('done');
  await page.getByRole('button', { name: 'Done', exact: true }).click();
  await expect(rows.nth(0)).toContainText('marked done by you');
  await expect(rows.nth(0)).toContainText('otter');
  // The one that was done in the sandbox's data is in another channel.
  await expect(rows.filter({ hasText: 'The welcome texts are ready' })).toHaveCount(0);
  await page.locator('.chat-threads select').selectOption('');
  await expect(rows.filter({ hasText: 'The welcome texts are ready' })).toContainText('marked done by onboarding-copy');
  await page.reload();
  await expect(rows.nth(0)).toContainText('otter');
});

test('an agent is spawned from a private channel, invited to it, and the chat stays open', async ({ page }) => {
  await page.goto('/chat');
  const made = await page.evaluate(async () => {
    const response = await fetch('/v1/chat/channels', { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ group: 'webshop', name: 'spawn-here', private: true }) });
    if (!response.ok) throw new Error(await response.text());
    const { groups } = await (await fetch('/api/snapshot')).json();
    return { id: (await response.json()).id, agent: groups.find(({ name }) => name === 'webshop').members.find((member) => member.agent_id).agent_id };
  });
  // No agent is started here: the answer names one that is in the group.
  let asked = null;
  await page.route('**/api/groups/webshop/spawn', (route) => { asked = route.request().postDataJSON(); return route.fulfill({ json: { agent_id: made.agent, conv_id: 'conv-made-up', label: 'made-up', focus_mode: 'browser', focus_ws: '/api/spawn-focus-ws/made-up' } }); });
  await channel(page, 'spawn-here').click();
  await page.getByRole('button', { name: 'More about this channel' }).click();
  await page.getByRole('menuitem', { name: 'Start an agent…' }).click();
  const dialog = page.locator('#agent-spawn-modal');
  await expect(dialog.locator('#agent-spawn-meta')).toHaveText('joining group: webshop');
  await expect(dialog.locator('#agent-spawn-from')).toContainText('spawn-here is private');
  await dialog.locator('#agent-spawn-name').fill('newcomer');
  // It refuses while the preview of the sandbox loads.
  await expect(async () => {
    if (await dialog.count()) await dialog.locator('#agent-spawn-submit').click({ timeout: 1000 });
    await expect(dialog).toHaveCount(0, { timeout: 2000 });
  }).toPass({ timeout: 20000 });
  await expect(page.getByText(/spawned newcomer → webshop/).first()).toBeVisible();
  await expect(page.locator('.chat-channel-pane')).toBeVisible();
  expect(asked.name).toBe('newcomer');
  await expect(page).toHaveURL(new RegExp(`/chat/${made.id}$`));
  await expect.poll(() => page.evaluate(async (id) => (await (await fetch(`/v1/chat/members?channel=${id}`)).json()).members.map((member) => member.id), made.id)).toContain(made.agent);
});

test('admins of a channel, and an agent that is invited: made, seen at the names, and taken back', async ({ page }) => {
  await page.goto('/chat');
  await page.evaluate(async () => {
    const post = async (path, body) => {
      const response = await fetch(`/v1/chat/${path}`, { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(body) });
      if (!response.ok) throw new Error(await response.text());
      return response.json();
    };
    const { groups } = await (await fetch('/api/snapshot')).json();
    const { id } = await post('channels', { group: 'webshop', name: 'who-may', private: true });
    const lead = groups.find(({ name }) => name === 'webshop').members.find(({ title }) => title === 'lead').agent_id;
    await post('members', { channel: id, agent: lead });
  });
  await channel(page, 'who-may').click();
  await page.locator('.chat-channel-pane .chat-members-button').click();
  const lead = page.locator('.chat-member').filter({ hasText: 'lead' });
  const shield = lead.getByRole('img', { name: 'Admin of who-may' });
  await expect(lead).toBeVisible();
  await expect(shield).toHaveCount(0);
  await lead.locator('.chat-member-row').click();
  await page.locator('.chat-card').getByText('Make admin of who-may').click();
  await expect(shield).toBeVisible();
  // The last one: asked first, and Cancel keeps it.
  const last = page.getByRole('dialog').filter({ hasText: 'has no other admin. Only you, and owners of webshop who are in it, can manage it then.' });
  for (const [answer, left] of [['Cancel', 1], ['Remove as admin', 0]]) {
    await lead.locator('.chat-member-row').click();
    await page.locator('.chat-card').getByText('Remove as admin of who-may').click();
    await last.getByRole('button', { name: answer }).click();
    await expect(last).toHaveCount(0);
    await expect(shield).toHaveCount(left);
  }

  await page.getByRole('button', { name: '＋ Add' }).click();
  const dialog = page.locator('#chat-invite');
  await dialog.getByRole('button', { name: 'Invite', exact: true }).click();
  await dialog.getByLabel(/^perf-audit/).check();
  await dialog.getByRole('button', { name: 'Invite 1' }).click();
  const invited = page.locator('.chat-member-pending').filter({ hasText: 'perf-audit' });
  await expect(invited).toContainText('by you');
  await invited.getByRole('button', { name: /^Take back/ }).click();
  await expect(invited).toHaveCount(0);
  await page.locator('.chat-members .chat-close').click();
});

test('the limit on making channels is a number in the permissions, and is there again', async ({ page }) => {
  await page.goto('/chat');
  await channel(page, 'releases').click();
  const editor = page.locator('#perm-edit-modal');
  const row = editor.locator('.perm-may-row[data-slug="chat.channels.create"]');
  const open = async () => {
    await page.locator('.chat-channel-pane .chat-members-button').click();
    const member = page.locator('.chat-member').filter({ hasText: 'lead' });
    await member.locator('.chat-member-row').click();
    await page.locator('.chat-card').getByText('Permissions…', { exact: true }).click();
    await expect(row).toBeVisible();
  };
  const limit = editor.getByLabel(/^At most/);
  await open();
  // It has the right as the owner of webshop: a limit needs a grant of its own.
  await editor.getByRole('button', { name: 'Add a permission' }).click();
  await editor.getByRole('combobox', { name: 'Permission to add' }).fill('chat.channels.create');
  await editor.locator('[role="option"][data-key="chat.channels.create"]').click();
  await limit.fill('two');
  await editor.getByRole('button', { name: 'Save', exact: true }).click();
  await expect(editor).toContainText('must be a whole number from 1');
  await limit.fill('2');
  await expect(row).toContainText('at most 2');
  await editor.getByRole('button', { name: 'Save', exact: true }).click();
  await expect(editor).toHaveCount(0);
  await page.locator('.chat-members .chat-close').click();
  await page.reload();
  await open();
  await expect(row).toContainText('at most 2');
  await row.getByRole('button', { name: 'Remove chat.channels.create', exact: true }).click();
  await editor.getByRole('button', { name: 'Save', exact: true }).click();
  await expect(editor).toHaveCount(0);
  await page.locator('.chat-members .chat-close').click();
});

test('a post that names agents who are not in the channel: added, invited, written to, or left', async ({ page }) => {
  await page.goto('/chat');
  await page.evaluate(async () => {
    const response = await fetch('/v1/chat/channels', { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ group: 'webshop', name: 'who-is-told', private: true }) });
    if (!response.ok) throw new Error(await response.text());
  });
  await channel(page, 'who-is-told').click();
  await field(page).pressSequentially('@perf');
  await expect(page.locator('.chat-names-away')).toHaveText('Not in this channel');
  await field(page).press('Enter');
  await written(field(page)).toBe('@perf-audit ');
  await field(page).fill('@perf-audit @checkout-ui and @lead: who knows the old export?');
  await field(page).press('Enter');
  const post = page.locator('.chat-channel-pane .chat-post').filter({ hasText: 'who knows the old export?' });
  const line = (name) => page.locator('.chat-channel-pane .chat-absent').filter({ hasText: name });
  await expect(page.locator('.chat-channel-pane .chat-absent')).toHaveCount(3);

  await line('perf-audit').getByRole('button', { name: 'Add: perf-audit' }).click();
  await expect(line('perf-audit')).toContainText('was added and told.');
  // The post counts for the agent: its name is a mention now.
  await expect(post.locator('.chat-mention').filter({ hasText: '@perf-audit' })).toBeVisible();

  await line('checkout-ui').getByRole('button', { name: 'Invite: checkout-ui' }).click();
  await expect(line('checkout-ui')).toContainText('was invited.');
  await line('lead').getByRole('button', { name: 'Send a direct message: lead' }).click();
  await expect(line('lead')).toContainText('got it as a direct message.');

  await page.locator('.chat-channel-pane .chat-members-button').click();
  await expect(page.locator('.chat-member').filter({ hasText: 'perf-audit' })).toBeVisible();
  await expect(page.locator('.chat-member-pending').filter({ hasText: 'checkout-ui' })).toBeVisible();
  await page.locator('.chat-members .chat-close').click();
  await channel(page, 'lead').first().click();
  await expect(page.locator('.chat-channel-pane')).toContainText('I named you in #who-is-told (webshop), where you are not a member:');

  // It was for the one who wrote it, and is not said again.
  await page.reload();
  await channel(page, 'who-is-told').click();
  await expect(post).toBeVisible();
  await expect(page.locator('.chat-absent')).toHaveCount(0);
});

test('a file that a post names and that stays where it is: a link under the post downloads it', async ({ page }) => {
  await open(page, 'checkout-bug');
  const post = page.locator('.chat-channel-pane .chat-post').filter({ hasText: 'The whole trace of a declined card' });
  const row = post.locator('.chat-links .file-link');
  await expect(row).toHaveCount(1);
  await expect(row.locator('.file-link-path')).toHaveText(/^\/.*\/checkout-trace\.log$/);
  await expect(row.locator('.file-link-size')).toHaveText(/MiB/);
  const [file] = await Promise.all([page.waitForEvent('download'), row.getByRole('link', { name: 'checkout-trace.log' }).click()]);
  expect(file.suggestedFilename()).toBe('checkout-trace.log');
  expect(await file.failure()).toBeNull();
  await expect(row.getByRole('alert')).toHaveCount(0);
});

test('a page that nobody is at reads nothing: the list of a phone lights up by itself, until somebody is back', async ({ page, browser, browserName }) => {
  needsAgent();
  await page.clock.install();
  await open(page, 'releases');
  const phone = await (await phoneOf(browser, { viewport: { width: 390, height: 844 }, isMobile: true, hasTouch: true })).newPage();
  await phone.goto('/chat/list?layout=phone');
  await settled(phone);
  const row = phone.locator('.phone-chat-row').filter({ has: phone.locator('.phone-chat-name').getByText('releases', { exact: true }) });
  await expect(row).toBeVisible();
  await expect(row).not.toHaveClass(/phone-chat-new/);
  const read = [];
  page.on('request', (sent) => { if (sent.url().endsWith('/v1/chat/read')) read.push(sent.postDataJSON()); });
  await page.clock.fastForward(61000);
  await says('releases', '@operator the desktop is idle');
  await expect(row).toHaveClass(/phone-chat-new/);
  await expect(row.locator('.ui-badge')).toHaveText('1');
  // The line comes where the page would have marked it as read.
  await expect(page.locator('.chat-new-line + .chat-post')).toContainText('the desktop is idle');
  await expect(channel(page, 'releases').locator('.ui-badge')).toHaveText('1');
  // More than the view holds: the button leads to the line, which nobody saw.
  for (let i = 0; i < 12; i += 1) await says('releases', `Idle ${i}\n\n- one\n- two\n- three`);
  await expect(page.getByText('Idle 11')).toBeInViewport();
  await expect(page.getByRole('button', { name: 'To the first new post' })).toBeVisible();
  expect(read).toEqual([]);
  await page.mouse.move(300, 300);
  await page.mouse.move(320, 310);
  // Playwright's WebKit says of every move that it is at 0,0 of the screen: a mouse that lies still.
  if (browserName === 'webkit') await page.keyboard.press('Shift');
  await expect(row).not.toHaveClass(/phone-chat-new/);
  await expect(row.locator('.ui-badge')).toHaveCount(0);
  await page.getByRole('button', { name: 'To the first new post' }).click();
  await expect(page.locator('.chat-new-line')).toBeInViewport();
  await phone.context().close();
});

test.describe('the Chat section of the Config page', () => {
  // The tests after these need the chat, also when one of these fails or runs out of time.
  test.afterEach(async ({ page, baseURL }) => {
    const { raw, version } = await (await page.request.get('/api/config')).json();
    const { chat, ...config } = JSON.parse(raw);
    config.features = { ...config.features, chat: true };
    const res = await page.request.post('/api/config', { headers: { Origin: new URL(baseURL).origin }, data: { config, version } });
    expect(res.ok(), await res.text()).toBe(true);
  });

  test('the switch takes the chat away and brings it back, without a reload', async ({ page }) => {
    const tab = page.locator('nav a[data-tab="chat"]');
    const chatIn = () => page.evaluate(async () => JSON.parse((await (await fetch('/api/config')).json()).raw).features?.chat);
    const save = async () => {
      await page.locator('#cfg-save').click();
      const saved = page.waitForResponse(r => r.url().endsWith('/api/config') && r.request().method() === 'POST');
      await page.locator('#config-diff-confirm').click();
      expect((await saved).ok()).toBe(true);
      await expect(page.locator('#config-diff-modal')).toHaveCount(0);
      await expect(page.locator('#cfg-status')).toContainText('saved');
    };
    await page.goto('/config/chat');
    const toggle = page.locator('#cfg-feature-chat');
    await expect(toggle).toBeChecked();
    await expect(tab).toBeVisible();
    await toggle.uncheck();
    await save();
    await expect(tab).toBeHidden({ timeout: 15000 });
    expect(await chatIn()).toBeUndefined();
    expect(await page.evaluate(async () => (await fetch('/v1/chat/channels')).status)).toBe(404);

    await toggle.check();
    await page.locator('#cfg-chat-max-channels-per-agent').fill('0');
    await save();
    await expect(tab).toBeVisible({ timeout: 15000 });
    await tab.click();
    await expect(channel(page, 'releases')).toBeVisible();
    await page.goto('/config/chat');
    await expect(toggle).toBeChecked();
    await expect(page.locator('#cfg-chat-max-channels-per-agent')).toHaveValue('0');
    await expect(page.locator('#cfg-chat-max-channels')).toHaveValue('');
  });

  test('a click on a post opens its thread unless its switch is off, and marking text does not', async ({ page }) => {
    const set = (on) => page.evaluate(async (value) => {
      const now = await (await fetch('/api/config')).json();
      const config = JSON.parse(now.raw);
      config.chat = { ...config.chat, click_opens_thread: value };
      const saved = await fetch('/api/config', { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ config, base: now.raw }) });
      if (!saved.ok) throw new Error(await saved.text());
    }, on);
    await open(page, 'webshop');
    const text = page.locator('.chat-channel-pane .chat-text p').filter({ hasText: 'No reason to hold it back.' });
    const thread = page.locator('.chat-thread-pane');
    // Longer than a thread takes to open.
    const staysClosed = async () => { await page.waitForTimeout(600); await expect(thread).toHaveCount(0); };
    // Nothing is set: on.
    await expect(page.locator('.chat-tab')).toHaveAttribute('data-click-opens', 'on', { timeout: 15000 });
    const marked = () => page.evaluate(() => getSelection().toString().trim());
    // The first click of a double-click opens it, and the second does nothing.
    await text.dblclick({ position: { x: 12, y: 8 } });
    await expect(thread).toBeVisible();
    expect(await marked()).toBe('');
    // In the post whose thread is open a double-click marks a word.
    await text.dblclick({ position: { x: 12, y: 8 } });
    expect(await marked()).not.toBe('');
    await expect(thread).toBeVisible();
    await page.evaluate(() => getSelection().removeAllRanges());
    await thread.locator('.chat-close').click();
    await expect(thread).toHaveCount(0);
    // Marking by dragging opens nothing.
    const box = await text.boundingBox();
    await page.mouse.move(box.x + 12, box.y + 8);
    await page.mouse.down();
    await page.mouse.move(box.x + 90, box.y + 8, { steps: 5 });
    await page.mouse.up();
    expect(await marked()).not.toBe('');
    await staysClosed();
    // This press takes the mark away, and only the next one opens.
    await text.click({ position: { x: 12, y: 8 } });
    await expect.poll(() => page.evaluate(() => getSelection().toString())).toBe('');
    await staysClosed();
    await text.click({ position: { x: 12, y: 8 } });
    await expect(thread).toBeVisible();
    await page.keyboard.press('Escape');
    await expect(thread).toHaveCount(0);
    await set(false);
    await expect(page.locator('.chat-tab')).not.toHaveAttribute('data-click-opens', 'on', { timeout: 15000 });
    await text.click({ position: { x: 12, y: 8 } });
    await staysClosed();
    // Now the post has its button for the mouse.
    const post = page.locator('.chat-channel-pane .chat-post').filter({ hasText: 'No reason to hold it back.' });
    await post.hover();
    await post.locator('.chat-post-reply, .chat-thread-chip').click();
    await expect(thread).toBeVisible();
    await page.keyboard.press('Escape');
    // As the tests after this one expect it.
    await set(undefined);
    await expect(page.locator('.chat-tab')).toHaveAttribute('data-click-opens', 'on', { timeout: 15000 });
  });

  test('the button installs the agents’ skill, and the page says so', async ({ page }) => {
    await page.goto('/config/chat');
    const status = page.locator('#cfg-chat-skill-status');
    await expect(page.locator('#cfg-chat-skill-state')).toHaveText(/^(Missing|Out of date|Installed)$/);
    await page.locator('#cfg-chat-skill-install').click();
    await expect(status).toContainText('Installed in ');
    await expect(status).toContainText('skills/agent-chat');
    await expect(page.locator('#cfg-chat-skill-state')).toHaveText('Installed');
    await page.reload();
    await expect(page.locator('#cfg-chat-skill-state')).toHaveText('Installed');
  });
});

test('a muted channel says until when, a muted group mutes all its channels, and both are unmuted from the same menu', async ({ page }) => {
  const form = page.locator('#chat-mute');
  const bell = (name) => channel(page, name).locator('.chat-muted-bell');
  const mute = async (name, time, what = '') => {
    await channel(page, name).click({ button: 'right' });
    await page.locator('.chat-card').getByText('Mute…', { exact: true }).click();
    if (what) await form.getByRole('button', { name: what }).click();
    await form.getByRole('button', { name: time }).click();
    await expect(form).toHaveCount(0);
  };
  await open(page, 'webshop');
  await mute('releases', /^Tomorrow/);
  await expect(bell('releases')).toHaveAttribute('title', /^Muted until tomorrow /);
  await expect(bell('webshop')).toHaveCount(0);
  await channel(page, 'releases').click({ button: 'right' });
  await page.locator('.chat-card').getByText('Unmute', { exact: true }).click();
  await expect(bell('releases')).toHaveCount(0);

  await mute('webshop', 'For good', 'All of webshop');
  for (const name of ['webshop', 'releases']) await expect(bell(name)).toHaveAttribute('title', 'Muted with webshop until you unmute it');
  await page.reload();
  await expect(bell('releases')).toHaveCount(1);
  await channel(page, 'webshop').click({ button: 'right' });
  await page.locator('.chat-card').getByText('Unmute webshop', { exact: true }).click();
  await expect(page.locator('.chat-muted-bell')).toHaveCount(0);
});

test('a thread that is muted until later folds to a line, and when the time is over a message says that it is back', async ({ page }) => {
  needsAgent();
  const { id } = await says('releases', 'Which day is best for the next one?');
  const mute = (until) => page.evaluate((body) => fetch('/v1/chat/mutes', { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(body) }).then((r) => r.status), { thread: id, until: new Date(Date.now() + until).toISOString() });
  await open(page, 'releases');
  const post = page.locator(`[data-post="${id}"]`);
  expect(await mute(3600_000)).toBe(200);
  await post.locator('.chat-post-mute').click();
  await expect(post.locator('.chat-folded-muted')).toBeVisible();
  await page.reload();
  await post.locator('.chat-folded-line').click();
  await expect(post.locator('.chat-post-mute')).toBeVisible();

  expect(await mute(1500)).toBe(200);
  await page.locator('.chat-list').getByText('Waiting for you', { exact: true }).click();
  const back = page.locator('.chat-return');
  await expect(back).toContainText('Which day is best for the next one?', { timeout: 15_000 });
  await expect(back).toBeVisible();
  await back.getByRole('button', { name: 'Got it' }).click();
  await expect(back).toHaveCount(0);
});

test('the top of a channel and of a thread beside it takes more rows, and no button leaves its pane', async ({ page }) => {
  await page.setViewportSize({ width: 1500, height: 860 });
  await open(page, 'webshop');
  await send(page, 'main', ['Which buttons fit?']);
  const post = page.locator('.chat-channel-pane .chat-post').filter({ hasText: 'Which buttons fit?' });
  await post.hover();
  await post.getByRole('button', { name: 'Thread', exact: true }).press('Enter');
  await expect(page.locator('.chat-thread-pane .chat-post').first()).toBeVisible();
  for (const pane of ['channel', 'thread']) {
    const heights = await page.evaluate(async (which) => {
      const tab = document.querySelector('.chat-tab');
      const head = document.querySelector(`.chat-${which}-pane .chat-head`);
      const shown = [];
      // What is cut away by a part around it is neither seen nor clicked.
      const seen = (part, until) => {
        let { left, right, top, bottom } = part.getBoundingClientRect();
        for (let over = part.parentElement; over && over !== until; over = over.parentElement) {
          if (getComputedStyle(over).overflowX === 'visible') continue;
          const box = over.getBoundingClientRect();
          [left, right, top, bottom] = [Math.max(left, box.left), Math.min(right, box.right), Math.max(top, box.top), Math.min(bottom, box.bottom)];
        }
        return { left, right, top, bottom };
      };
      for (let width = 240; width <= 900; width += 20) {
        tab.style.gridTemplateColumns = which === 'thread' ? `200px minmax(0, 1fr) ${width}px` : `200px ${width}px minmax(0, 1fr)`;
        await new Promise((done) => { requestAnimationFrame(() => requestAnimationFrame(done)); });
        const box = head.getBoundingClientRect();
        const parts = [...head.querySelectorAll('button, .chat-title, .ui-tag')].filter((part) => part.getClientRects().length)
          .map((part) => [part, seen(part, head)]).filter(([, at]) => at.right > at.left && at.bottom > at.top);
        for (const [part, at] of parts) {
          const text = `${part.getAttribute('aria-label') || part.textContent} at ${width}`;
          if (at.left < box.left - 1 || at.right > box.right + 1 || at.bottom > box.bottom + 1) throw new Error(`${text} is out of its pane`);
          for (const [other, to] of parts) {
            if (other !== part && !other.contains(part) && !part.contains(other) && at.left < to.right - 2 && to.left < at.right - 2 && at.top < to.bottom - 2 && to.top < at.bottom - 2) throw new Error(`${text} is over another`);
          }
        }
        shown.push(Math.round(box.height));
      }
      tab.style.gridTemplateColumns = '';
      return shown;
    }, pane);
    expect(heights.at(-1), 'one row where all fits').toBeLessThan(50);
    expect(heights[0]).toBeGreaterThan(heights.at(-1));
  }
});

test('Ctrl+K in the message field opens the palette, Esc gives the cursor back, and a name goes there', async ({ page }) => {
  await open(page, 'webshop');
  const palette = page.locator('#command-palette-modal');
  await field(page).click();
  await page.keyboard.type('Hello world');
  for (let i = 0; i < 6; i += 1) await page.keyboard.press('ArrowLeft');
  await page.keyboard.press('ControlOrMeta+k');
  await expect(palette.locator('#palette-input')).toBeFocused();
  await page.keyboard.press('Escape');
  await expect(field(page)).toBeFocused();
  await page.keyboard.type(' wide');
  await expect(field(page)).toHaveText('Hello wide world');
  await page.keyboard.press('ControlOrMeta+a');
  await page.keyboard.press('Delete');
  await page.keyboard.press('ControlOrMeta+k');
  await palette.locator('#palette-input').fill('#design');
  await expect(palette.locator('.palette-item').first()).toContainText('Go to #design');
  await page.keyboard.press('Enter');
  await expect(palette).not.toHaveClass(/show/);
  await expect(page.locator('.chat-channel-pane .chat-head')).toContainText('design');
});

test('a channel is filtered by words and done threads, the link keeps it, and done ones stay hidden', async ({ page }) => {
  await open(page, 'webshop');
  await send(page, 'design', ['The violet button is ready.', 'The green one is not.']);
  await open(page, 'design');
  const post = (text) => page.locator('.chat-channel-pane .chat-post').filter({ hasText: text });
  const button = page.locator('.chat-filter-button');
  const row = page.locator('.chat-filter');
  const search = page.locator('.chat-channel-pane .chat-channel-search');
  const words = search.locator('input[type=search]');
  await field(page).click();
  await page.keyboard.press('ControlOrMeta+f');
  await expect(words).toBeFocused();
  await page.keyboard.type('violet');
  await expect(search).toContainText('1 of ');
  await expect(post('The green one is not.')).toHaveCount(0);
  await expect(post('The violet button is ready.')).toHaveCount(1);
  await page.reload();
  await expect(words).toHaveValue('violet');
  await expect(post('The green one is not.')).toHaveCount(0);
  await words.press('Escape');
  await expect(words).toHaveValue('');
  await expect(post('The green one is not.')).toHaveCount(1);
  // The switch puts the row away, also after a reload, and the filter is reached at the top then.
  const magnifier = page.locator('.chat-head .chat-search-button');
  await magnifier.click();
  await page.reload();
  await expect(magnifier).toHaveAttribute('aria-pressed', 'false');
  await expect(search).toHaveCount(0);
  await expect(page.locator('.chat-head .chat-filter-button')).toBeVisible();
  await magnifier.click();
  await expect(words).toBeFocused();
  await button.click();

  // Its thread is done, and goes.
  await post('The green one is not.').hover();
  await post('The green one is not.').getByRole('button', { name: 'Thread', exact: true }).press('Enter');
  await field(page, 'thread').fill('Then later.');
  await page.locator('.chat-thread-pane .chat-send').click();
  await page.locator('.chat-thread-pane .chat-done').click();
  await page.keyboard.press('Escape');
  const pick = async (entry) => {
    await row.locator('[data-choice="chat-filter-done"]').click();
    await row.getByRole('menuitemradio', { name: entry, exact: true }).click();
  };
  await pick('7 days');
  await expect(row.locator('[data-choice="chat-filter-done"]')).toContainText('Done hidden after 7 days');
  await expect(post('The green one is not.')).toHaveCount(1);
  await pick('Hide done threads');
  await expect(post('The green one is not.')).toHaveCount(0);
  await button.click();
  await expect(row).toHaveCount(0);
  await channel(page, 'webshop').click();
  await channel(page, 'design').click();
  await expect(button).toContainText('Filter · 1');
  await expect(post('The green one is not.')).toHaveCount(0);
  await expect(post('The violet button is ready.')).toHaveCount(1);
  // It shows while its thread is open, here opened from the list of the threads.
  const address = page.url();
  await page.locator('.chat-threads-button').click();
  await page.locator('.chat-threads').getByRole('button', { name: 'Done', exact: true }).click();
  await page.locator('.chat-thread-row').filter({ hasText: 'The green one is not.' }).click();
  await expect(page.locator('.chat-channel-pane .chat-post-open')).toContainText('The green one is not.');
  await page.goto(address);
  await expect(post('The violet button is ready.')).toHaveCount(1);
  await expect(post('The green one is not.')).toHaveCount(0);
  await button.click();
  await pick('Show done threads');
  await expect(post('The green one is not.')).toHaveCount(1);
});

test('an id in a post is a sign with a card and a preview, goes to its thread, and [[ writes one', async ({ page }) => {
  await open(page, 'webshop');
  await send(page, 'design', ['The teal button is the one.']);
  await open(page, 'design');
  const first = page.locator('.chat-channel-pane .chat-post').filter({ hasText: 'The teal button is the one.' }).first();
  const id = await first.getAttribute('data-post');
  await send(page, 'design', [`As said in ${id}, and not po_00000000000000000000.\n\n${id}`]);
  const post = page.locator('.chat-channel-pane .chat-post').filter({ hasText: 'As said in' });
  const sign = post.locator(`.chat-text [data-ref="${id}"]`).first();
  await expect(sign).toContainText('The teal button is the one.');
  await expect(post).toContainText('po_00000000000000000000');
  await sign.hover();
  await expect(page.locator('.chat-ref-card')).toContainText('The teal button is the one.');
  await page.mouse.move(2, 2);
  await expect(page.locator('.chat-ref-card')).toHaveCount(0);

  // The one alone on a line has a preview, until it is closed.
  await expect(post.locator('.chat-ref-preview')).toHaveCount(1);
  await post.getByRole('button', { name: 'Close the preview' }).click();
  await expect(post.locator('.chat-ref-preview')).toHaveCount(0);
  await page.reload();
  await expect(sign).toContainText('The teal button is the one.');
  await expect(post.locator('.chat-ref-preview')).toHaveCount(0);

  await field(page).click();
  await page.keyboard.type('See [[teal');
  await expect(page.locator('.chat-names li').first()).toContainText('The teal button');
  await page.keyboard.press('Enter');
  await written(field(page)).toMatch(new RegExp(`^See ${id}`));
  await page.keyboard.press('Control+a');
  await page.keyboard.press('Delete');
  // The address of this thread is written as its id, but not in code.
  const paste = async (text) => pasteInto(field(page), await page.evaluateHandle((words) => { const data = new DataTransfer(); data.setData('text/plain', words); return data; }, text));
  const address = await page.evaluate((post) => `${window.location.origin}${window.location.pathname}/${post}`, id);
  await paste(address);
  await written(field(page)).toBe(id);
  await page.keyboard.press('Control+a');
  await page.keyboard.press('Delete');
  await page.keyboard.type('```');
  await paste(address);
  await written(field(page)).toBe(`\`\`\`\n${address}\n\`\`\``);
  await page.keyboard.press('Control+a');
  await page.keyboard.press('Delete');

  await sign.click();
  await expect(page).toHaveURL(new RegExp(`/${id}$`));
  await expect(page.locator('.chat-thread-pane')).toContainText('The teal button is the one.');
});

test('a board task is linked to a thread, follows its board, and is taken off', async ({ page }) => {
  await open(page, 'webshop');
  const task = await page.evaluate(async () => {
    const answer = await fetch('/v1/groups/webshop/taskboard/tasks', { method: 'POST', headers: { 'content-type': 'application/json' }, body: JSON.stringify({ title: 'Teal ribbon on the parcels', stage: 'next' }) });
    const made = await answer.json();
    return made.task || made;
  });
  expect(task.id).toMatch(/^tk_/);
  await send(page, 'design', ['The ribbon is to be teal.']);
  await open(page, 'design');
  const post = page.locator('.chat-channel-pane .chat-post').filter({ hasText: 'The ribbon is to be teal.' });
  await post.hover();
  await post.getByRole('button', { name: 'Link a task' }).click();
  const dialog = page.getByRole('dialog');
  await dialog.getByRole('searchbox').fill('teal ribbon');
  await expect(dialog.locator('li')).toHaveCount(1);
  await dialog.locator('li button').click();
  await expect(dialog).toHaveCount(0);
  await expect(post.locator('.chat-task')).toContainText('Teal ribbon on the parcels');
  await expect(post.locator('.chat-task-stage')).toHaveText('Next');
  await expect(post.locator('.chat-thread-chip')).toHaveCount(0);

  // The board moves on, and the line with it.
  const done = await page.evaluate(async (id) => (await fetch(`/v1/taskboard/tasks/${id}/status`, { method: 'POST', headers: { 'content-type': 'application/json' }, body: JSON.stringify({ status: 'done' }) })).status, task.id);
  expect(done).toBe(200);
  await expect(post.locator('.chat-task-stage')).toHaveText('Done');

  await post.hover();
  await post.getByRole('button', { name: 'Thread', exact: true }).press('Enter');
  const thread = page.locator('.chat-thread-pane');
  await expect(thread.locator('.chat-tasks')).toContainText('Its task is done.');
  await thread.locator('.chat-task').hover();
  await thread.getByRole('button', { name: 'Take Teal ribbon on the parcels off this thread' }).click();
  await expect(thread.locator('.chat-task')).toHaveCount(0);
  await expect(post.locator('.chat-task')).toHaveCount(0);

  // A new one is made from the thread, and its form on the board leads back.
  await thread.getByRole('button', { name: '＋ New task' }).click();
  const form = page.locator('#taskboard-new-modal');
  await expect(form.getByLabel('Title')).toHaveValue('The ribbon is to be teal.');
  await form.getByRole('button', { name: 'Add task' }).click();
  await expect(form).toHaveCount(0);
  await expect(thread.locator('.chat-task')).toContainText('The ribbon is to be teal.');
  await expect(thread.locator('.chat-task-stage')).toHaveText('Idea');
  // Its line goes to the card on the board, Back leads here again, and Enter on the card opens it.
  await thread.locator('.chat-task-line').click();
  await expect(page).toHaveURL(/\/(groups)?\?card=tk_[0-9a-z]+(:|%3A)webshop/);
  const card = page.locator('.tb-card').filter({ hasText: 'The ribbon is to be teal.' });
  await expect(card.locator('.tb-title')).toBeFocused();
  await expect(card).toBeInViewport();
  const edit = page.locator('#taskboard-edit-modal');
  await expect(edit).toHaveCount(0);
  await page.goBack();
  await expect(thread.locator('.chat-task-line')).toBeInViewport();
  await thread.locator('.chat-task-line').click();
  await expect(card.locator('.tb-title')).toBeFocused();
  await page.keyboard.press('Enter');
  await edit.locator('.task-threads a').click();
  await expect(page).toHaveURL(/\/chat\/ch_[0-9a-f]+\/po_/);
  await expect(page.locator('.chat-thread-pane')).toContainText('The ribbon is to be teal.');
});

test('channels and groups are moved by dragging and from the menu, and keep their place', async ({ page }) => {
  await open(page, 'webshop');
  const names = () => page.locator('.chat-tree .chat-channel-name').allTextContents();
  const isBefore = async (one, other) => { const all = await names(); return all.includes(one) && all.indexOf(one) < all.indexOf(other); };
  if (!await channel(page, 'design').count()) await page.locator('.chat-tree-row').filter({ has: channel(page, 'webshop') }).locator('.chat-tree-fold').click();
  await expect(channel(page, 'releases')).toBeVisible();
  expect(await isBefore('design', 'releases')).toBe(true);
  // What is held and where it would go is looked at before it is let go: a row that comes into the
  // list meanwhile moves the others, and the mouse would be on another one.
  const row = (name) => page.locator('.chat-tree-row').filter({ has: channel(page, name) });
  await channel(page, 'releases').hover();
  await page.mouse.down();
  for (const x of [40, 44]) await channel(page, 'design').hover({ position: { x, y: 3 } });
  await expect(row('releases'), 'releases is held').toHaveClass(/chat-dragged/);
  await expect(row('design'), 'it goes before design').toHaveClass(/chat-drop-before/);
  await page.mouse.up();
  await expect.poll(() => isBefore('releases', 'design')).toBe(true);
  await expect(channel(page, 'webshop')).toHaveAttribute('aria-current', 'page');

  // The menu stays for more steps, and the row has the focus after it.
  const item = (name) => page.getByRole('menuitem', { name });
  await channel(page, 'releases').click({ button: 'right' });
  for (let i = 0; i < 20 && !await isBefore('design', 'releases'); i += 1) await item('Move down').click();
  expect(await isBefore('design', 'releases')).toBe(true);
  await page.keyboard.press('Escape');
  await expect(channel(page, 'releases')).toBeFocused();

  // A group's menu moves the group, for the Groups tab too, and it is so after a reload.
  await channel(page, 'webshop').click({ button: 'right' });
  const [way, back] = await item('Move down').isEnabled() ? ['Move down', 'Move up'] : ['Move up', 'Move down'];
  const was = await names();
  const saved = page.waitForResponse((answer) => /dashboard\/prefs/.test(answer.url()) && (answer.request().postData() || '').includes('tclaude.dash.groupOrder'));
  await item(way).click();
  await expect.poll(async () => (await names()).join()).not.toBe(was.join());
  await saved;
  const now = await names();
  await page.reload();
  await expect.poll(async () => (await names()).join()).toBe(now.join());
  await channel(page, 'webshop').click({ button: 'right' });
  await item(back).click();
  await expect.poll(async () => (await names()).join()).toBe(was.join());
});

test('posts of a long thread are ticked and go on in a new one', async ({ page }) => {
  await page.goto('/chat');
  await channel(page, 'design').click();
  const root = await page.evaluate(async () => {
    const send = async (body) => {
      const response = await fetch('/v1/chat/posts', { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(body) });
      if (!response.ok) throw new Error(await response.text());
      return response.json();
    };
    const first = await send({ channel: 'ch:webshop/design', body: 'A thread that turns to something else' });
    for (let n = 1; n < 130; n += 1) await send({ thread: first.id, body: `Answer number ${n}` });
    return first;
  });
  const thread = page.locator('.chat-thread-pane');
  const panel = page.locator('.chat-copy-panel');
  await page.goto(`/chat/${root.channel_id}/${root.id}`);
  await expect(thread.getByText('Answer number 129', { exact: true })).toBeVisible();
  // It opens at its end: what is in between is not loaded yet.
  await thread.locator('.chat-scroll').evaluate((box) => { box.scrollTop = 0; });
  await thread.locator('.chat-first .chat-text').click({ button: 'right' });
  await page.getByRole('menuitem', { name: 'New thread from this post…' }).click();
  await expect(panel.getByRole('status')).toHaveText('1 post');
  await expect(thread.locator('.chat-first .chat-copy-box input')).toBeFocused();
  await panel.getByRole('button', { name: 'All after this' }).click();
  await expect(panel.getByRole('status')).toHaveText('130 posts');
  // The panel hides nothing that is ticked.
  const [left, right] = [await panel.boundingBox(), await thread.boundingBox()];
  expect(left.x + left.width).toBeLessThanOrEqual(right.x);
  await panel.getByLabel('Name (optional)').fill('Something else');
  await thread.locator('.chat-first .chat-copy-box input').press('Escape');
  await expect(page.getByText('Discard input?')).toBeVisible();
  await page.keyboard.press('Escape');
  await expect(panel.getByLabel('Name (optional)')).toHaveValue('Something else');
  // The first post and the last two go on. The two are one line in the old thread then.
  await panel.getByRole('button', { name: 'None' }).click();
  await thread.locator('.chat-first .chat-copy-box input').press('Space');
  await thread.getByLabel(/^Copy the post of/).last().click();
  await thread.getByLabel(/^Copy the post of/).nth(-2).click();
  await expect(panel.getByRole('status')).toHaveText('3 posts');
  await expect(panel.getByLabel('Fold these posts in the old thread')).toBeChecked();
  await panel.getByRole('button', { name: 'Make the thread' }).click();
  await expect(thread.locator('.chat-copied-head')).toContainText('Copied here by you');
  await expect(thread.locator('.chat-copied-end')).toHaveText('End of the copy');
  await expect(panel).toHaveCount(0);
  await thread.locator('.chat-copied-head').getByText('to the original').click();
  await expect(thread.locator('.chat-first .chat-continued')).toContainText('Something else');
  const fold = thread.locator('.chat-copy-fold');
  await page.goto(`/chat/${root.channel_id}/${root.id}`);
  await expect(fold).toContainText('continued in Something else · folded by you');
  await expect(thread.getByText('Answer number 129', { exact: true })).toHaveCount(0);
  await fold.getByRole('button', { name: '2 posts' }).click();
  await expect(thread.getByText('Answer number 129', { exact: true })).toBeVisible();
  await fold.getByRole('button', { name: 'Unfold for everybody' }).click();
  await expect(fold).toHaveCount(0);
  await expect(thread.getByText('Answer number 129', { exact: true })).toBeVisible();
});

test('the open thread is marked on the scroll bar, and its title and the mark lead to its post', async ({ page }) => {
  await page.goto('/chat');
  await channel(page, 'design').click();
  const root = await page.evaluate(async () => {
    const send = async (body) => {
      const response = await fetch('/v1/chat/posts', { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(body) });
      if (!response.ok) throw new Error(await response.text());
      return response.json();
    };
    const first = await send({ channel: 'ch:webshop/design', body: 'The thread that is looked for' });
    for (let n = 1; n < 90; n += 1) await send({ channel: 'ch:webshop/design', body: `Later post ${n}` });
    return first;
  });
  const thread = page.locator('.chat-thread-pane');
  const box = page.locator('.chat-channel-pane .chat-scroll');
  const post = box.locator(`article[data-post="${root.id}"]`);
  const mark = page.locator('.chat-channel-pane .chat-marks-open');
  const toEnd = () => box.evaluate((one) => { one.dispatchEvent(new WheelEvent('wheel')); one.scrollTop = one.scrollHeight; });
  await page.goto(`/chat/${root.channel_id}/${root.id}`);
  await expect(thread.getByRole('paragraph').filter({ hasText: 'The thread that is looked for' })).toBeVisible();
  await expect(mark).toHaveCount(1);
  const title = thread.getByRole('button', { name: 'Thread: show in the channel' });
  await title.click();
  await expect(post).toBeInViewport();
  await expect(post).toHaveClass(/chat-post-found/);
  await expect(thread).toBeVisible();
  // Posts can still be on their way at first.
  await expect(async () => { await toEnd(); await expect(post).not.toBeInViewport({ timeout: 500 }); }).toPass();
  await mark.click();
  await expect(post).toBeInViewport();
  // In a narrow window the thread lies over the channel, and makes room for it.
  await toEnd();
  await page.setViewportSize({ width: 700, height: 800 });
  await expect(box).toBeHidden();
  await title.click();
  await expect(thread).toHaveCount(0);
  await expect(post).toBeInViewport();
});
