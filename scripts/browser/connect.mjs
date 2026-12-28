// SPDX-License-Identifier: AGPL-3.0-or-later

// Checks Connect and Today in a real browser. Overlook is opened at
// "localhost" and the apps at "127.0.0.1", so the browser treats them as
// different sites, as they are when every app has its own address.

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
const bin = (name) => fileURLToPath(new URL(`../../bin/${name}`, import.meta.url));
const shots = process.env.OVERLOOK_SCREENSHOTS;
const data = await mkdtemp(join(tmpdir(), 'overlook-connect-'));
const children = [];

// start runs a program and waits until its output matches.
async function start(program, args, env, pattern) {
  const child = spawn(program, args, { env: { ...process.env, ...env }, stdio: ['ignore', 'pipe', 'pipe'] });
  children.push(child);
  let output = '';
  return new Promise((resolve, reject) => {
    const timer = setTimeout(() => reject(new Error(`${program} did not start: ${output}`)), 10000);
    for (const stream of [child.stdout, child.stderr]) {
      stream.setEncoding('utf8').on('data', (chunk) => {
        output += chunk;
        const match = output.match(pattern);
        if (match) { clearTimeout(timer); resolve(match); }
      });
    }
    child.on('exit', () => reject(new Error(`${program} stopped: ${output}`)));
  });
}

let browser;
let shown;
try {
  const users = join(data, 'users');
  await writeFile(users, ['owner', 'guest'].map((name) => execFileSync(bin('overlook'), ['user-hash', '--password-stdin', name],
    { input: `fixture-${name}-password\n`, encoding: 'utf8' })).join(''), { mode: 0o600 });
  const [, tidings, witmoot] = await start(bin('browser-apps'), [], {}, /tidings (\S+)\nwitmoot (\S+)\n/);
  const [, port] = await start(bin('overlook'), ['-addr', '127.0.0.1:0', '-data-dir', data],
    { OVERLOOK_PASSWORD_FILE: '', OVERLOOK_USERS_FILE: users }, /url=http:\/\/127\.0\.0\.1:(\d+)/);
  const origin = `http://localhost:${port}`;
  browser = await chromium.launch({ executablePath: process.env.OVERLOOK_CHROMIUM || undefined });
  const errors = [];

  async function open(user, options = {}) {
    const context = await browser.newContext({ viewport: { width: 1280, height: 900 }, locale: 'en-US', ...options });
    const page = await context.newPage();
    page.setDefaultTimeout(8000);
    shown ??= page;
    page.on('pageerror', (error) => errors.push(error.message));
    page.on('console', (entry) => { if (/Content.Security.Policy/i.test(entry.text())) errors.push(entry.text()); });
    await page.goto(origin);
    await page.getByLabel('Username').fill(user);
    await page.getByLabel('Password').fill(`fixture-${user}-password`);
    await page.getByRole('button', { name: 'Sign in' }).click();
    await page.getByRole('heading', { name: 'Today', exact: true, level: 1 }).waitFor();
    return page;
  }
  async function accessible(page) {
    const found = await new AxeBuilder({ page }).withTags(['wcag2a', 'wcag2aa', 'wcag21aa']).analyze();
    assert.deepEqual(found.violations.map(({ id, nodes }) => [id, nodes[0].html]), []);
  }
  async function shot(page, name) {
    if (shots) await page.screenshot({ path: join(shots, `${name}.png`), fullPage: true });
  }

  // With no apps, Today asks the admin to add some.
  const page = await open('owner');
  const card = (name) => page.getByRole('article', { name, exact: true });
  await card('Bring in your apps').getByRole('link', { name: 'Add your apps' }).click();
  await page.getByRole('heading', { name: 'Your apps', exact: true }).waitFor();
  await page.getByLabel('Address').fill('http://10.0.0.8');
  await page.getByRole('button', { name: 'Add app' }).click();
  await page.getByRole('alert').getByText(/starts with https/).waitFor();
  for (const address of [tidings, witmoot]) {
    await page.getByLabel('Address').fill(address);
    await page.getByRole('button', { name: 'Add app' }).click();
    await page.getByText(address, { exact: true }).waitFor();
  }
  await accessible(page);
  await shot(page, 'apps');

  // Cancel comes back without a connection.
  await page.getByRole('button', { name: 'Connect Tidings' }).click();
  await page.waitForURL((url) => url.origin === tidings);
  await accessible(page);
  await shot(page, 'approve');
  await page.getByRole('button', { name: 'Cancel' }).click();
  await page.getByText('Tidings was not connected.').waitFor();

  // A wrong password keeps the page, the right one returns to Today.
  await page.getByRole('button', { name: 'Connect Tidings' }).click();
  await page.locator('input[type=password]').fill('wrong');
  await page.getByRole('button', { name: 'Allow' }).click();
  await page.getByText('That is not your password.').waitFor();
  await page.locator('input[type=password]').fill('app-password');
  await page.getByRole('button', { name: 'Allow' }).click();
  await page.waitForURL(`${origin}/#today`);
  await page.getByText('Tidings is connected.', { exact: true }).waitFor();
  const stories = card('Unread stories');
  await stories.getByRole('link', { name: 'The quiet work of repairing a radio' }).waitFor();
  assert.equal(await stories.getByText('New', { exact: true }).count(), 0, 'nothing is new on a first visit');

  await card('More to connect').getByRole('link', { name: 'Connect your apps' }).click();
  await page.getByRole('button', { name: 'Connect Witmoot' }).click();
  await page.locator('input[type=password]').fill('app-password');
  await page.getByRole('button', { name: 'Allow' }).click();
  await card('Replies waiting').getByRole('link', { name: 'Sunday <b>lunch</b>' }).waitFor();
  assert.equal(await card('More to connect').count(), 0);
  await accessible(page);

  // A checklist item can be finished on Today, and the next one gets focus.
  await page.locator('#pages').getByRole('link', { name: 'Home', exact: true }).click();
  const entry = page.getByRole('textbox', { name: 'New checklist item' });
  for (const text of ['Water the plants', 'Return library books']) {
    await entry.fill(text);
    await entry.press('Enter');
    await page.getByRole('checkbox', { name: text }).waitFor();
  }
  await page.locator('#pages').getByRole('link', { name: 'Today', exact: true }).click();
  await page.getByRole('heading', { name: 'Today', exact: true, level: 1 }).waitFor();
  assert.equal(await page.locator('#add-widget').isVisible(), false);
  await shot(page, 'today');
  await card('To do').getByRole('checkbox', { name: 'Water the plants' }).check();
  await card('To do').getByText('Water the plants').waitFor({ state: 'detached' });
  assert.equal(await page.evaluate(() => document.activeElement.type), 'checkbox');

  // Coming back after a while shows what arrived, marked in words.
  assert.equal((await fetch(`${tidings}/test/arrive`, { method: 'POST' })).status, 200);
  const again = Promise.all(['/api/today/visit', '/api/tidings/.today', '/api/witmoot/.today']
    .map((path) => page.waitForResponse((response) => response.url() === origin + path)));
  const later = Date.now() + 5 * 60 * 1000;
  await page.evaluate((now) => {
    Date.now = () => now;
    document.dispatchEvent(new Event('visibilitychange'));
  }, later);
  await again;
  const fresh = stories.getByRole('listitem').filter({ hasText: 'A new trail opens' });
  await fresh.waitFor();
  await page.route('**/api/today/visit', (route) => route.fulfill({ json: { since: Math.floor(Date.now() / 1000) - 3600 } }));
  // A group's posts: the reader's own is never new, and the label stays small.
  await page.route('**/api/apps', async (route) => {
    const reply = await (await route.fetch()).json();
    reply.apps = reply.apps.filter(({ id }) => id !== 'folkweave').concat({ id: 'folkweave', name: 'Folkweave', state: 'connected', reads: '' });
    await route.fulfill({ json: reply });
  });
  const post = (text, more) => ({ url: `${tidings}/`, kind: 'post', author: 'Sam', username: 'sam', createdAt: new Date().toISOString(), text, photos: 0, clips: 0, replies: 0, ...more });
  await page.route('**/api/folkweave/.today', (route) => route.fulfill({ json: { group: 'The folks', url: `${tidings}/`, posts: [post('From Sam'), post('From me', { mine: true })] } }));
  await page.reload();
  await fresh.getByText('New', { exact: true }).waitFor();
  assert.equal(await stories.getByText('New', { exact: true }).count(), 1);
  const labels = card('New in The folks').getByText('New', { exact: true });
  await labels.waitFor();
  assert.equal(await labels.count(), 1, 'your own post is marked new');
  assert.ok((await labels.boundingBox()).width < 80, 'the New label fills the card');

  // Another member sees no connection of the owner's, and a phone shows
  // the first card within the first half of the screen.
  const guest = await open('guest', { viewport: { width: 390, height: 844 }, hasTouch: true, isMobile: true });
  await guest.getByRole('heading', { name: 'Connect your apps' }).waitFor();
  assert.equal(await guest.getByText('The quiet work of repairing a radio').count(), 0);
  const top = await guest.locator('.card').first().evaluate((node) => node.getBoundingClientRect().top);
  assert.ok(top < 844 / 2, `the first card starts at ${top}px`);
  assert.ok(await guest.evaluate(() => document.documentElement.scrollWidth <= innerWidth), 'the page scrolls sideways');
  await accessible(guest);
  await shot(guest, 'today-phone-empty');
  await page.setViewportSize({ width: 390, height: 844 });
  await shot(page, 'today-phone');
  assert.ok(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth), 'the page scrolls sideways');
  await guest.goto(`${origin}/settings/apps`);
  assert.equal(await guest.getByLabel('Address').count(), 0, 'a guest can add apps');

  // Disconnecting ends the key in the app too.
  await page.goto(`${origin}/settings/apps`);
  await page.getByRole('button', { name: 'Disconnect Tidings' }).click();
  await page.getByText('Tidings is disconnected.').waitFor();
  await page.getByRole('button', { name: 'Connect Tidings' }).waitFor();
  assert.deepEqual(errors, []);
  console.log('Overlook connection and Today checks passed.');
} catch (error) {
  console.error(await shown?.locator('body').innerText().catch(() => ''));
  throw error;
} finally {
  await browser?.close();
  for (const child of children) {
    if (child.exitCode !== null || child.signalCode !== null) continue;
    const exited = once(child, 'exit');
    child.kill();
    await exited;
  }
  await rm(data, { recursive: true, force: true });
}
