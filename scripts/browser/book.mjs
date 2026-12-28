// SPDX-License-Identifier: AGPL-3.0-or-later

// Checks the family book in a real browser: starting it, adding an export,
// leaving something out, reading it offline, and pages that hold their text.

import assert from 'node:assert/strict';
import { execFileSync, spawn } from 'node:child_process';
import { once } from 'node:events';
import { mkdtemp, rm, writeFile } from 'node:fs/promises';
import { createRequire } from 'node:module';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { fileURLToPath } from 'node:url';

const require = createRequire(import.meta.url);
const dependencies = process.env.OVERLOOK_BROWSER_MODULES;
const { chromium } = require(dependencies ? join(dependencies, 'playwright') : 'playwright');
const { AxeBuilder } = require(dependencies ? join(dependencies, '@axe-core/playwright') : '@axe-core/playwright');
const overlook = fileURLToPath(new URL('../../bin/overlook', import.meta.url));
const data = await mkdtemp(join(tmpdir(), 'overlook-book-'));
let server;
let browser;
let page;

// Text of every awkward length, on songs spread over the year.
const text = (n) => 'the kettle was on '.repeat(n).trim();
const songs = Array.from({ length: 40 }, (_, n) => ({
  SenderID: 1, CreatedAt: Date.UTC(2026, 0, 3 + n * 8) / 1000,
  Title: n % 3 ? `Song ${n}` : `Song ${n} ${'W'.repeat(140)}`, Artist: text(n % 9), Note: n % 5 ? text(n) : 'Z'.repeat(400),
}));

// overflow lists pages whose text or pictures run past the page or its foot.
const overflow = () => page.evaluate(() => [...document.querySelectorAll('.page')].filter((one) => {
  const box = one.getBoundingClientRect();
  const foot = one.querySelector('footer')?.getBoundingClientRect().top ?? box.bottom;
  return [...one.querySelectorAll('p, cite, figcaption, li, strong, h1, h2, figure')].some((part) => {
    const inner = part.getBoundingClientRect();
    return inner.bottom > foot + 1 || inner.top < box.top - 1 || inner.right > box.right + 1;
  });
}).map((one) => one.id));

try {
  const users = join(data, 'users');
  const secret = 'fixture-owner-password';
  await writeFile(users, execFileSync(overlook, ['user-hash', '--password-stdin', 'owner'], { input: `${secret}\n`, encoding: 'utf8' }), { mode: 0o600 });
  const songFile = join(data, 'songs.json');
  await writeFile(songFile, JSON.stringify({ format: 'songstead-account', user: { id: 1, username: 'june' }, recommendations: songs }));
  const wrongFile = join(data, 'wrong.zip');
  await writeFile(wrongFile, 'not an export');

  server = spawn(overlook, ['-addr', '127.0.0.1:0', '-data-dir', data],
    { env: { ...process.env, OVERLOOK_PASSWORD_FILE: '', OVERLOOK_USERS_FILE: users }, stdio: ['ignore', 'ignore', 'pipe'] });
  const port = await new Promise((resolve, reject) => {
    let output = '';
    const timer = setTimeout(() => reject(new Error(`Overlook did not start: ${output}`)), 10000);
    server.stderr.setEncoding('utf8').on('data', (chunk) => {
      output += chunk;
      const match = output.match(/url=http:\/\/127\.0\.0\.1:(\d+)/);
      if (match) { clearTimeout(timer); resolve(match[1]); }
    });
  });
  const origin = `http://localhost:${port}`;
  browser = await chromium.launch({ executablePath: process.env.OVERLOOK_CHROMIUM || undefined });
  const context = await browser.newContext({ viewport: { width: 1700, height: 1000 }, timezoneId: 'Europe/London' });
  page = await context.newPage();
  page.setDefaultTimeout(8000);
  const errors = [];
  page.on('pageerror', (error) => errors.push(error.message));
  page.on('console', (entry) => { if (/Content.Security.Policy/i.test(entry.text())) errors.push(entry.text()); });
  const accessible = async () => assert.deepEqual((await new AxeBuilder({ page }).analyze()).violations.map((v) => `${v.id}: ${v.nodes[0].html}`), []);

  await page.goto(origin);
  await page.getByLabel('Username').fill('owner');
  await page.getByLabel('Password').fill(secret);
  await page.getByRole('button', { name: 'Sign in' }).click();
  await page.getByRole('link', { name: 'Family book' }).click();
  assert.equal(await page.getByLabel('Time zone at home').inputValue(), 'Europe/London');
  await accessible();
  await page.getByLabel('Title').fill('The year at home');
  await page.getByLabel('Year', { exact: true }).fill('2026');
  await page.getByRole('button', { name: 'Start the book' }).click();

  const add = page.getByRole('button', { name: 'Add to the book' });
  await page.getByLabel('Your export').setInputFiles(wrongFile);
  await add.click();
  await page.getByRole('status').filter({ hasText: 'could not read that file' }).waitFor();
  await page.getByLabel('Your export').setInputFiles(songFile);
  await add.click();
  await page.getByRole('heading', { name: 'june, Songstead' }).waitFor();
  await accessible();

  await page.getByRole('link', { name: 'Leave things out' }).click();
  const drops = page.getByRole('button', { name: 'Leave out' });
  assert.equal(await drops.count(), songs.length);
  await accessible();
  await drops.first().click();
  await page.waitForURL(/#p\d+$/);
  assert.equal(await drops.count(), songs.length - 1);
  await page.getByRole('link', { name: 'Back to the family book' }).click();
  await page.getByRole('button', { name: /^Put back: Song: Song 0/ }).click();

  await page.getByRole('link', { name: 'Read the book' }).click();
  assert.deepEqual(await overflow(), []);
  await page.emulateMedia({ media: 'print' });
  assert.equal(await page.getByRole('link', { name: 'Back to the family book' }).count(), 0, 'the bar would be printed');
  await page.emulateMedia({ media: 'screen' });
  await page.setViewportSize({ width: 390, height: 844 });
  assert.equal(await page.evaluate(() => document.documentElement.scrollWidth > innerWidth), false, 'the book scrolls sideways on a phone');

  // The same book as a folder, opened with no network at all.
  const out = join(data, 'folder');
  execFileSync(overlook, ['book', '--out', out, '--year', '2026', '--timezone', 'UTC', songFile]);
  await context.setOffline(true);
  await page.setViewportSize({ width: 1700, height: 1000 });
  await page.goto(`file://${out}/index.html`);
  assert.deepEqual(await overflow(), []);
  assert.equal(await page.evaluate(() => getComputedStyle(document.querySelector('.page')).position !== 'static' || document.styleSheets.length > 0), true);
  assert.deepEqual(errors, []);
  console.log('family book: ok');
} catch (error) {
  console.error(await page?.locator('body').innerText().catch(() => ''));
  throw error;
} finally {
  await browser?.close();
  if (server && server.exitCode === null) { server.kill(); await once(server, 'exit'); }
  await rm(data, { recursive: true, force: true });
}
