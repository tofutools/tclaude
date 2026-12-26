// Playwright runs against a sandbox ui.sh has already started: SANDBOX_URL is
// its URL. It drives the host's Chrome (channel: 'chrome'), so nothing is
// downloaded; set SANDBOX_CHROME to a binary path to use another one,
// or SANDBOX_ENGINE to webkit or firefox (npx playwright install <engine> gets those).
import { defineConfig } from '@playwright/test';

const url = process.env.SANDBOX_URL;
if (!url) throw new Error('SANDBOX_URL is not set: run this through scripts/sandbox/ui.sh');

const engine = process.env.SANDBOX_ENGINE || 'chrome';
if (!['chrome', 'webkit', 'firefox'].includes(engine)) throw new Error(`SANDBOX_ENGINE is ${engine}: chrome, webkit or firefox`);
const other = engine !== 'chrome';

export default defineConfig({
  testDir: './tests',
  // One sandbox, one browser: the tests share the seeded world.
  workers: 1,
  // In another engine a step can wait for what never comes there: the rest is to run too.
  timeout: other ? 60 * 1000 : 10 * 60 * 1000,
  reporter: [['list']],
  outputDir: process.env.SANDBOX_OUT || 'test-results',
  use: {
    baseURL: url,
    headless: true,
    viewport: { width: 1440, height: 900 },
    ...(other ? { browserName: engine, actionTimeout: 10 * 1000 } : process.env.SANDBOX_CHROME
      ? { launchOptions: { executablePath: process.env.SANDBOX_CHROME } }
      : { channel: 'chrome' }),
  },
});
