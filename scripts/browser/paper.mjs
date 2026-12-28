// SPDX-License-Identifier: AGPL-3.0-or-later

// Checks the Sunday paper in a real browser: the reader's own week, a phone,
// the dark, print, a quiet week, and an app that has nothing to say.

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
const data = await mkdtemp(join(tmpdir(), 'overlook-paper-'));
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
  await writeFile(users, execFileSync(bin('overlook'), ['user-hash', '--password-stdin', 'owner'], { input: 'fixture-owner-password\n', encoding: 'utf8' }), { mode: 0o600 });
  const [, ...addresses] = await start(bin('browser-apps'), [], {}, /tidings (\S+)\nwitmoot (\S+)\nfolkweave (\S+)\nsongstead (\S+)\nimvault (\S+)\n/);
  const [tidings, witmoot, folkweave, songstead, imvault] = addresses;
  const [, port] = await start(bin('overlook'), ['-addr', '127.0.0.1:0', '-data-dir', data],
    { OVERLOOK_PASSWORD_FILE: '', OVERLOOK_USERS_FILE: users }, /url=http:\/\/127\.0\.0\.1:(\d+)/);
  const origin = `http://localhost:${port}`;
  browser = await chromium.launch({ executablePath: process.env.OVERLOOK_CHROMIUM || undefined });
  const context = await browser.newContext({ viewport: { width: 1280, height: 900 }, locale: 'en-US', timezoneId: 'Pacific/Auckland' });
  const page = await context.newPage();
  shown = page;
  page.setDefaultTimeout(8000);
  const errors = [];
  page.on('pageerror', (error) => errors.push(error.message));
  page.on('console', (entry) => { if (/Content.Security.Policy/i.test(entry.text())) errors.push(entry.text()); });
  const answer = (address, as) => fetch(`${address}/test/shared?as=${as}`, { method: 'POST' }).then(({ status }) => assert.equal(status, 200));
  const accessible = async () => assert.deepEqual((await new AxeBuilder({ page }).analyze()).violations.map(({ id, nodes }) => [id, nodes[0].html]), []);
  const pictures = () => page.evaluate(async () => {
    for (const picture of document.images) picture.loading = 'eager';
    await Promise.allSettled([...document.images].map((picture) => picture.decode()));
    return [...document.images].filter((picture) => !picture.naturalWidth).map((picture) => picture.src);
  });
  const sideways = () => page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth);
  const shot = async (name) => { if (shots) await page.screenshot({ path: join(shots, `${name}.png`), fullPage: true }); };

  await page.goto(origin);
  await page.getByLabel('Username').fill('owner');
  await page.getByLabel('Password').fill('fixture-owner-password');
  await page.getByRole('button', { name: 'Sign in' }).click();
  await page.getByRole('heading', { name: 'Today', exact: true, level: 1 }).waitFor();
  assert.equal(await page.getByRole('link', { name: 'Sunday paper' }).count(), 0, 'a paper is offered with no apps');
  await page.goto(`${origin}/settings/apps`);
  for (const address of addresses) {
    await page.getByLabel('Address').fill(address);
    await page.getByRole('button', { name: 'Add app' }).click();
    await page.getByText(address, { exact: true }).waitFor();
  }
  for (const name of ['Tidings', 'Witmoot', 'Folkweave', 'Songstead', 'Imvault']) {
    await page.goto(`${origin}/settings/apps`);
    await page.getByRole('button', { name: `Connect ${name}` }).click();
    await page.locator('input[type=password]').fill('app-password');
    await page.getByRole('button', { name: 'Allow' }).click();
    await page.waitForURL(`${origin}/#today`);
  }

  // Today links to it, in the reader's time zone, and only Today does.
  await page.getByRole('link', { name: 'Sunday paper' }).click();
  await page.getByRole('heading', { name: 'The Sunday Paper', level: 1 }).waitFor();
  assert.equal(new URL(page.url()).searchParams.get('zone'), 'Pacific/Auckland');
  for (const name of ['Lake weekend', 'The week ahead', 'Talk of the house', 'Overheard', 'In pictures', 'Around the house', 'Passed along', 'On the turntable']) {
    await page.getByRole('heading', { name, exact: true }).waitFor();
  }
  assert.equal(await page.getByRole('link', { name: 'Who has the ladder?' }).getAttribute('href'), `${witmoot}/topics/12`);
  assert.equal(await page.getByRole('link', { name: 'Lake weekend' }).getAttribute('href'), `${imvault}/a/lake-weekend`);
  assert.equal(await page.getByRole('link', { name: 'Lunch at ours' }).getAttribute('href'), `${folkweave}/posts/9`);
  assert.equal(await page.getByRole('link', { name: 'What a hundred-year-old radio still picks up' }).getAttribute('href'), `${tidings}/story/8`);
  assert.equal(await page.getByText('shr_secret').count(), 0, 'a share code is printed');
  await page.getByText('Clip', { exact: true }).waitFor();
  const year = page.getByRole('region', { name: /^This week in 20\d\d(–\d\d)?$/ });
  assert.equal(await year.getByRole('link', { name: 'Low Tide' }).getAttribute('href'), `${songstead}/recommendations/21`);
  assert.equal(await year.getByRole('link', { name: 'The old gate, before it was painted' }).getAttribute('href'), `${imvault}/f/ab21`);
  assert.equal(await year.getByRole('article').count(), 2);
  assert.deepEqual(await pictures(), [], 'pictures that did not load');
  assert.equal(await sideways(), 0);
  await accessible();
  await shot('desktop');

  // Without a zone the page asks the browser, and keeps the date.
  await page.goto(`${origin}/paper`);
  await page.waitForURL(/zone=Pacific%2FAuckland/);
  const latest = await page.locator('.dateline span').first().innerText();
  await page.getByRole('link', { name: 'The week before' }).click();
  await page.waitForURL(/date=/);
  assert.notEqual(await page.locator('.dateline span').first().innerText(), latest);
  await page.getByRole('link', { name: 'The week after' }).click();
  await page.getByText(latest, { exact: true }).waitFor();
  assert.equal(await page.getByRole('link', { name: 'The week after' }).count(), 0, 'there is a paper from the future');

  await page.setViewportSize({ width: 360, height: 740 });
  await page.reload();
  assert.equal(await sideways(), 0, 'a phone scrolls sideways');
  await accessible();
  await pictures();
  await shot('phone');

  await page.setViewportSize({ width: 1280, height: 900 });
  await page.emulateMedia({ colorScheme: 'dark' });
  await accessible();
  await shot('dark');

  // Printing starts from the button, on white, without the controls.
  await page.evaluate(() => { window.print = () => { document.title = 'printed'; }; });
  await page.getByRole('button', { name: 'Print' }).click();
  await page.waitForFunction(() => document.title === 'printed');
  await page.emulateMedia({ media: 'print', colorScheme: 'dark' });
  assert.equal(await page.locator('.paper-bar').isVisible(), false);
  assert.equal(await page.locator('.paper').evaluate((paper) => getComputedStyle(paper).backgroundColor), 'rgb(255, 255, 255)');
  if (shots) await page.pdf({ path: join(shots, 'print.pdf'), preferCSSPageSize: true });
  await page.emulateMedia({ media: 'screen', colorScheme: 'light' });

  // An app that cannot take part gets a line, and the rest still appears.
  await answer(tidings, 'broken');
  await answer(witmoot, 'older');
  await answer(imvault, 'approval');
  await page.reload();
  await page.getByText('Tidings did not answer', { exact: false }).waitFor();
  await page.getByText('This version of Witmoot can’t add to the paper yet.').waitFor();
  await page.getByText('You connected Imvault before it could be in the paper.', { exact: false }).waitFor();
  await page.getByRole('heading', { name: 'The bread finally worked' }).waitFor();
  await accessible();
  await shot('gaps');
  for (const address of addresses) await answer(address, 'quiet');
  await page.reload();
  await page.getByText('A quiet week. Nobody shared anything where you can see it.').waitFor();
  assert.equal(await page.getByRole('heading', { level: 2 }).count(), 0, 'an empty section is printed');
  await accessible();
  await shot('quiet');
  assert.deepEqual(errors, []);
  console.log('Sunday paper checks passed.');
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
