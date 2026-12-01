// SPDX-License-Identifier: AGPL-3.0-or-later

import assert from 'node:assert/strict';
import { spawn } from 'node:child_process';
import { once } from 'node:events';
import { mkdtemp, readFile, rm } from 'node:fs/promises';
import { createRequire } from 'node:module';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { fileURLToPath } from 'node:url';
import { setTimeout as delay } from 'node:timers/promises';

const require = createRequire(import.meta.url);
const dependencies = process.env.HEARTHSTEAD_BROWSER_MODULES;
const { chromium } = require(dependencies ? join(dependencies, 'playwright') : 'playwright');
const { AxeBuilder } = require(dependencies ? join(dependencies, '@axe-core/playwright') : '@axe-core/playwright');
const data = await mkdtemp(join(tmpdir(), 'hearthstead-test-'));
const binary = fileURLToPath(new URL('../../bin/hearthstead', import.meta.url));
const server = spawn(binary, ['-addr', '127.0.0.1:0', '-data-dir', data], {
  env: {
    ...process.env,
    HEARTHSTEAD_PASSWORD_FILE: '',
    HEARTHSTEAD_APPS: '[{"id":"tidings","url":"https://tidings.example.com"}]',
  },
  stdio: ['ignore', 'ignore', 'pipe'],
});
let browser;
let log = '';
server.stderr.setEncoding('utf8').on('data', (chunk) => { log += chunk; });

async function waitForOrigin() {
  for (let attempt = 0; attempt < 100; attempt++) {
    if (server.exitCode !== null) break;
    const url = log.match(/url=(http:\/\/127\.0\.0\.1:\d+)/)?.[1];
    if (url && (await fetch(`${url}/healthz`)).ok) return url;
    await delay(50);
  }
  throw new Error(`Hearthstead did not start. ${log}`);
}

try {
  const origin = await waitForOrigin();
  browser = await chromium.launch({ executablePath: process.env.HEARTHSTEAD_CHROMIUM || undefined });
  const context = await browser.newContext({ viewport: { width: 1440, height: 900 } });
  const page = await context.newPage();
  page.setDefaultTimeout(8000);
  const errors = [];
  page.on('pageerror', (error) => errors.push(error.message));
  await page.goto(origin);
  await page.getByRole('heading', { name: 'Home', exact: true }).waitFor();
  await page.getByRole('heading', { name: 'Quick links' }).waitFor();
  await page.getByRole('link', { name: 'Tidings', exact: true }).filter({ visible: true }).waitFor();
  assert.match(await page.locator('.clock').textContent(), /\d/);

  const task = page.getByRole('textbox', { name: 'New checklist item' });
  await task.fill('Read Tidings');
  await task.press('Enter');
  const item = page.getByRole('checkbox', { name: 'Read Tidings' });
  await item.check();
  await page.waitForFunction(() => document.activeElement?.type === 'checkbox');
  await page.reload();
  await item.waitFor();
  assert.equal(await item.isChecked(), true);

  await page.getByRole('button', { name: 'Arrange', exact: true }).click();
  await page.getByRole('button', { name: 'Move Clock earlier' }).press('Enter');
  const titles = page.locator('.card h2');
  await page.waitForFunction(() => document.querySelectorAll('.card h2')[1]?.textContent === 'Clock');
  assert.deepEqual(await titles.allTextContents(), ['Quick links', 'Clock', 'Notes', 'Checklist']);
  await page.locator('[data-id="checklist"] .card-heading').dragTo(page.locator('[data-id="quick-links"]'));
  await page.waitForFunction(() => document.querySelector('.card h2')?.textContent === 'Checklist');
  await page.getByRole('button', { name: 'Done arranging' }).click();

  await page.getByRole('button', { name: 'Add page' }).click();
  await page.getByLabel('Page name').fill('Reading');
  await page.getByLabel('Columns').selectOption('2');
  await page.getByRole('button', { name: 'Save', exact: true }).click();
  await page.getByRole('heading', { name: 'Reading', exact: true }).waitFor();
  assert.equal(await page.locator('#widgets').getAttribute('data-columns'), '2');

  await page.getByRole('button', { name: 'Add widget' }).click();
  await page.getByLabel('Widget type').selectOption('notes');
  await page.getByLabel('Title').fill('Next reads');
  await page.getByLabel('Span two columns').check();
  await page.getByRole('textbox', { name: 'Note', exact: true }).fill('<script>literal text</script>\nLook up old radio manuals.');
  await page.getByRole('button', { name: 'Save', exact: true }).click();
  await page.getByRole('heading', { name: 'Next reads' }).waitFor();
  assert.equal(await page.locator('.card.wide').count(), 1);

  await page.route('**/api/feeds/*', (route) => route.fulfill({ json: { headlines: [
    { title: 'A new reading list', url: 'https://example.net/a' },
  ] } }));
  await page.getByRole('button', { name: 'Add widget' }).click();
  await page.getByLabel('Widget type').selectOption('feed');
  await page.getByLabel('Feed address').fill('https://example.net/atom.xml');
  await page.getByRole('button', { name: 'Save', exact: true }).click();
  await page.getByRole('link', { name: 'A new reading list' }).waitFor();
  await page.getByRole('button', { name: 'Reload feed' }).click();
  await page.getByRole('link', { name: 'A new reading list' }).waitFor();

  await page.reload();
  await page.getByRole('heading', { name: 'Reading', exact: true }).waitFor();
  await page.getByText('Look up old radio manuals.', { exact: false }).waitFor();
  assert.equal(await page.locator('.note').textContent(), '<script>literal text</script>\nLook up old radio manuals.');
  assert.equal(await page.locator('.note script').count(), 0);

  await page.getByRole('button', { name: 'Settings', exact: true }).click();
  await page.getByLabel('Theme').selectOption('dark');
  await page.getByLabel('Search provider').selectOption('custom');
  await page.getByLabel('Search address').fill('https://search.example.net/?q={query}');
  await page.getByRole('button', { name: 'Save', exact: true }).click();
  await page.waitForFunction(() => document.documentElement.dataset.theme === 'dark');
  await page.getByRole('button', { name: 'Settings', exact: true }).click();
  const exportEvent = page.waitForEvent('download');
  await page.getByRole('link', { name: 'Download backup' }).click();
  const download = await exportEvent;
  const backup = JSON.parse(await readFile(await download.path(), 'utf8'));
  assert.equal(backup.searchUrl, 'https://search.example.net/?q={query}');
  assert.equal(backup.pages.length, 2);
  const invalidBackup = { ...backup, schema: 99 };
  for (const [payload, accepted] of [[invalidBackup, false], [{ ...backup, theme: 'light' }, true]]) {
    page.once('dialog', (modal) => modal.accept());
    await page.locator('input[type=file]').setInputFiles({
      name: 'hearthstead.json', mimeType: 'application/json', buffer: Buffer.from(JSON.stringify(payload)),
    });
    if (!accepted) await page.getByRole('alert').filter({ hasText: 'unsupported dashboard schema' }).waitFor();
  }
  await page.waitForFunction(() => document.documentElement.dataset.theme === 'light');
  const search = page.waitForRequest('https://search.example.net/**');
  await page.route('https://search.example.net/**', (route) => route.fulfill({ body: 'Search result' }));
  await page.getByRole('searchbox', { name: 'Search the web' }).fill('radio & circuits');
  await page.getByRole('button', { name: 'Search', exact: true }).click();
  assert.equal(new URL((await search).url()).searchParams.get('q'), 'radio & circuits');
  await page.goto(origin);
  await page.getByRole('heading', { name: 'Quick links' }).waitFor();
  assert.deepEqual(await titles.allTextContents(), ['Checklist', 'Quick links', 'Clock', 'Notes']);
  const accessibility = await new AxeBuilder({ page }).withTags(['wcag2a', 'wcag2aa', 'wcag21aa']).analyze();
  assert.deepEqual(accessibility.violations.map(({ id, nodes }) => ({ id, targets: nodes.map(({ target }) => target) })), []);
  if (process.env.HEARTHSTEAD_SCREENSHOT) await page.screenshot({ path: process.env.HEARTHSTEAD_SCREENSHOT });

  await page.setViewportSize({ width: 320, height: 750 });
  await page.waitForFunction(() => matchMedia('(width: 320px)').matches);
  async function assertMobileWidth() {
    const mobile = await page.evaluate(() => ({
      viewport: innerWidth,
      width: document.documentElement.scrollWidth,
      overflowing: [...document.querySelectorAll('body *')]
        .map((node) => ({ tag: node.tagName, id: node.id, class: node.className, right: node.getBoundingClientRect().right }))
        .filter(({ right }) => right > innerWidth),
    }));
    assert.equal(mobile.width, 320, JSON.stringify(mobile));
  }
  await assertMobileWidth();
  await page.evaluate(() => { document.documentElement.style.fontSize = '22px'; });
  await assertMobileWidth();
  await page.evaluate(() => { document.documentElement.style.removeProperty('font-size'); });
  await page.getByRole('button', { name: 'Edit Quick links' }).click();
  await page.getByRole('button', { name: 'Add link', exact: true }).click();
  await page.getByLabel('Link name').last().fill('Radio notes');
  await page.getByLabel('Address', { exact: true }).last().fill('http://localhost:8000/notes');
  await page.getByRole('button', { name: 'Save', exact: true }).click();
  const link = page.getByRole('link', { name: 'Radio notes' });
  await link.waitFor();
  assert.equal(await link.getAttribute('href'), 'http://localhost:8000/notes');
  assert.deepEqual(errors, []);
  console.log('Hearthstead browser and accessibility checks passed.');
} finally {
  await browser?.close();
  if (server.exitCode === null) {
    const exited = once(server, 'exit');
    server.kill();
    await exited;
  }
  await rm(data, { recursive: true, force: true });
}
