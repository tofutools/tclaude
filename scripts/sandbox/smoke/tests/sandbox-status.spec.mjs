// scripts/sandbox/ui.sh smoke sandbox-status.spec.mjs
import { test, expect } from '@playwright/test';

test('the Groups padlock inspects before it opens either existing sandbox action', async ({ page }) => {
  // The smoke fixture has conversations but no OS enforcement verdict.
  // Supply one recorded launch, leaving the agent's real assignment alone.
  await page.route('**/api/snapshot*', async (route) => {
    const response = await route.fetch();
    const snapshot = await response.json();
    const target = snapshot.groups.flatMap((group) => group.members || []).find((agent) => agent.title === 'db-migrations');
    Object.assign(target.state, {
      os_sandbox_state: 'on', sandbox_implementation: 'tclaude-layer',
      sandbox_profiles_recorded: true, sandbox_profiles: [{ scope: 'global', name: 'no-telemetry' }],
    });
    await route.fulfill({ response, json: snapshot });
  });
  const posts = [];
  await page.route('**/api/agents/*/sandbox-restart', async (route) => {
    posts.push(route.request().method());
    await route.abort();
  });
  await page.goto('/groups');
  const lock = page.locator('.sandbox-badge[data-label="db-migrations"]').first();
  await lock.waitFor({ state: 'attached' });
  if (!await lock.isVisible()) await page.locator('.group-name[data-group-name="webshop"]').click();
  await lock.focus();
  await page.keyboard.press('Enter');
  const status = page.locator('#sandbox-status-modal');
  await expect(status).toContainText('Recorded launch');
  await expect(status).toContainText('no-telemetry');
  await status.locator('summary').filter({ hasText: 'Current profile rules' }).click();
  await expect(status.locator('.sandbox-profile')).toContainText('telemetry.example and subdomains');
  await page.setViewportSize({ width: 1100, height: 520 });
  await expect(status.locator('.modal')).toBeInViewport({ ratio: 0.99 });
  await status.locator('.modal-buttons').scrollIntoViewIfNeeded();
  await expect(status.locator('.modal-buttons')).toBeInViewport({ ratio: 0.99 });
  await status.locator('.sandbox-change').click();
  await expect(page.locator('#sandbox-impl-options')).toBeVisible();
  await page.keyboard.press('Escape');
  await lock.click();
  await status.locator('.sandbox-disable').click();
  await expect(page.getByRole('button', { name: 'Restart without sandbox', exact: true })).toBeVisible();
  await page.keyboard.press('Escape');
  expect(posts).toEqual([]);
});
