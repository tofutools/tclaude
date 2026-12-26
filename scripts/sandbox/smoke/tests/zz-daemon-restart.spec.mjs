// The Chat tab over a restart of the daemon. In a file of its own that sorts last:
// the server after the restart has the old database and a freshly seeded HOME, which
// no other test should run on.
//
//   scripts/sandbox/ui.sh smoke zz-daemon-restart
import { execFile } from 'node:child_process';
import { fileURLToPath } from 'node:url';
import { promisify } from 'node:util';
import { test, expect } from '@playwright/test';

test.use({ viewport: { width: 1440, height: 860 }, actionTimeout: 15000 });

// The seeded group's other channels are in the list: a group starts folded, as in Groups.
test.beforeEach(async ({ page, baseURL }) => {
  for (const key of ['tclaude.dash.group.webshop', 'tclaude.dash.groups.fused.subgroups.webshop']) {
    const answer = await page.request.post('/api/dashboard/prefs', { headers: { Origin: new URL(baseURL).origin }, data: { key, value: '1' } });
    expect(answer.ok()).toBe(true);
  }
});

const channel = (page, name) => page.locator('.chat-channel').filter({ has: page.locator('.chat-channel-name').getByText(name, { exact: true }) });
const field = (page, pane = 'channel') => page.locator(`.chat-${pane}-pane .chat-composer:not(.chat-edit) .cm-content`);
// written is what stands in a field, as it will be sent. The field draws it otherwise.
const written = (where) => expect.poll(() => where.evaluate((box) => (box.cmTile || box.cmView).view.state.doc.toString()));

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

test('the daemon restarts under an open tab: the text stays, the news come, and a post is sent once', async ({ page, request }) => {
  test.setTimeout(120000);
  const sockets = [];
  page.on('websocket', (socket) => { if (socket.url().includes('/api/chat/live')) sockets.push(socket); });
  await open(page, 'releases');
  await expect.poll(() => sockets.length).toBe(1);
  await send(page, 'releases', ['Before the restart']);
  await field(page).fill('Half a thought');
  const script = fileURLToPath(new URL('../../ui.sh', import.meta.url));
  const restarted = promisify(execFile)(script, ['restart', process.env.SANDBOX_NAME || 'ui']);
  restarted.catch(() => {}); // said below
  // Sent while nobody is there: it is said, and the text stays.
  await expect.poll(() => request.get('/v1/chat/channels').then(() => 'up', () => 'down'), { timeout: 30000 }).toBe('down');
  await field(page).press('Enter');
  await expect(page.locator('.chat-composer [role="alert"]')).toBeVisible();
  await written(field(page)).toBe('Half a thought');
  await restarted;

  const answer = await request.post('/v1/chat/posts', { data: { channel: 'ch:webshop/releases', body: 'Right after the restart' }, headers: { Origin: new URL(page.url()).origin } });
  expect(answer.ok(), await answer.text()).toBe(true);
  const posts = (text) => page.locator('.chat-channel-pane .chat-post').filter({ hasText: text });
  await expect(posts('Right after the restart')).toHaveCount(1, { timeout: 40000 });
  await expect(posts('Before the restart')).toHaveCount(1);
  await written(field(page)).toBe('Half a thought');
  await field(page).press('Enter');
  await written(field(page)).toBe('');
  await expect(posts('Half a thought')).toHaveCount(1);
  // The live connection is there again too.
  await expect.poll(() => sockets.some((socket, index) => index > 0 && !socket.isClosed()), { timeout: 40000 }).toBe(true);
  await page.reload();
  await expect(posts('Half a thought')).toHaveCount(1);
});
