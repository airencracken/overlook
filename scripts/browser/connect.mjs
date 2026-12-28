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
  const [, tidings, witmoot, folkweave, songstead, imvault] = await start(bin('browser-apps'), [], {},
    /tidings (\S+)\nwitmoot (\S+)\nfolkweave (\S+)\nsongstead (\S+)\nimvault (\S+)\n/);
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
  const personal = card('For you');
  // A story somebody sent is listed once, with their words as plain text.
  await personal.getByText('This made me think of your shed. <b>Really</b>').waitFor();
  assert.equal(await personal.getByRole('link', { name: 'The quiet work of repairing a radio' }).getAttribute('href'), `${tidings}/story/1?return_to=%2Fshared`);
  await stories.waitFor({ state: 'detached' });
  const answer = (address, as) => fetch(`${address}/test/for-you?as=${as}`, { method: 'POST' }).then(({ status }) => assert.equal(status, 200));
  // Dealt with in Tidings, it leaves, and so does the empty card.
  await answer(tidings, 'dealt');
  await page.reload();
  await stories.getByRole('link', { name: 'The quiet work of repairing a radio' }).waitFor();
  assert.equal(await personal.count(), 0, 'an empty card is shown');
  assert.equal(await stories.getByText('New', { exact: true }).count(), 0, 'nothing is new on a first visit');

  await card('More to connect').getByRole('link', { name: 'Connect your apps' }).click();
  await page.getByRole('button', { name: 'Connect Witmoot' }).click();
  await page.locator('input[type=password]').fill('app-password');
  await page.getByRole('button', { name: 'Allow' }).click();
  await card('Replies waiting').getByRole('link', { name: 'Sunday <b>lunch</b>' }).waitFor();
  assert.equal(await card('More to connect').count(), 0);
  // A mention is for you; its conversation has nothing else unread, so the
  // replies leave it out.
  await personal.getByText('sam mentioned you').waitFor();
  assert.equal(await personal.getByRole('link', { name: 'Who has the ladder?' }).getAttribute('href'), `${witmoot}/topics/12#post-44`);
  assert.equal(await card('Replies waiting').getByText('Who has the ladder?').count(), 0);
  await card('Replies waiting').getByText('4 unread replies in 1 conversation', { exact: true }).waitFor();
  await accessible(page);

  // Every app's words in one list, newest first, each linking to its place.
  await page.goto(`${origin}/settings/apps`);
  for (const [name, address] of [['Folkweave', folkweave], ['Songstead', songstead]]) {
    await page.getByLabel('Address').fill(address);
    await page.getByRole('button', { name: 'Add app' }).click();
    await page.getByText(address, { exact: true }).waitFor();
    await page.getByRole('button', { name: `Connect ${name}` }).click();
    await page.locator('input[type=password]').fill('app-password');
    await page.getByRole('button', { name: 'Allow' }).click();
    await page.getByText(`${name} is connected.`, { exact: true }).waitFor();
    await page.goto(`${origin}/settings/apps`);
  }
  await answer(tidings, '');
  await page.goto(`${origin}/#today`);
  await personal.getByText('Play it loud').waitFor();
  await personal.getByText('This made me think').waitFor();
  const rows = personal.getByRole('listitem');
  assert.deepEqual(await rows.locator('.for-you-who').allInnerTexts(), ['sam mentioned you', 'sam replied to your post', 'sam sent you a story', 'sam sent you a song', 'sam commented on your song']);
  assert.deepEqual(await rows.getByRole('link').evaluateAll((links) => links.map((link) => link.getAttribute('href'))), [`${witmoot}/topics/12#post-44`,
    `${folkweave}/posts/7#reply-31`, `${tidings}/story/1?return_to=%2Fshared`, `${songstead}/recommendations/3`, `${songstead}/recommendations/4#comment-5`]);
  await personal.getByRole('link', { name: 'Shall we take her on Sunday? photos.example', exact: true }).waitFor();
  assert.deepEqual(await personal.locator('.connector-actions a').allInnerTexts(), ['New replies in Folkweave']);
  assert.equal((await page.content()).includes('shr_secret'), false, 'a share key reached the page');
  assert.equal(await page.locator('.card').first().getAttribute('data-id'), '.today-for-you', 'the card is not first');
  assert.equal(await page.getByRole('article').getByText('The quiet work of repairing a radio').count(), 1, 'a sent story is listed twice');
  assert.equal(await personal.getByRole('button').count(), 0, 'the card offers an action');
  await accessible(page);
  await shot(page, 'for-you');

  // One app fails and says so in a line; an older one says nothing.
  await answer(folkweave, 'broken');
  await answer(songstead, 'older');
  await answer(tidings, 'older');
  await page.reload();
  await personal.getByText('Could not check Folkweave.', { exact: true }).waitFor();
  await personal.getByText('sam mentioned you').waitFor();
  await stories.getByRole('link', { name: 'The quiet work of repairing a radio' }).waitFor();
  assert.equal(await personal.getByText(/Songstead|Tidings/).count(), 0, 'an older app is reported');
  assert.equal(await card('More to connect').count(), 0);

  // A connection approved for less asks to be made again, and then works.
  await answer(folkweave, '');
  await answer(songstead, 'approval');
  await page.reload();
  await card('More to connect').getByText('Connect again to see here what people send you').waitFor();
  await card('More to connect').getByRole('link', { name: 'Connect your apps' }).click();
  await page.getByText(/You connected Songstead before/).waitFor();
  assert.equal(await page.getByRole('button', { name: /again$/ }).count(), 1);
  await accessible(page);
  await shot(page, 'connect-again');
  await page.getByRole('button', { name: 'Connect Songstead again' }).click();
  await page.locator('input[type=password]').fill('app-password');
  await page.getByRole('button', { name: 'Allow' }).click();
  await personal.getByText('Play it loud').waitFor();
  assert.equal(await card('More to connect').count(), 0);

  // A long list starts short, and opening it moves to the first new row.
  await answer(folkweave, 'many');
  await answer(songstead, 'many');
  await page.reload();
  await personal.getByText('sam sent a song to Kitchen band').waitFor();
  const more = personal.getByRole('button', { name: /^Show \d+ more$/ });
  await more.waitFor();
  assert.equal(await personal.getByRole('listitem').count(), 6);
  await more.click();
  assert.equal(await more.count(), 0);
  assert.equal(await personal.getByRole('listitem').count(), 13);
  assert.equal(await personal.getByRole('listitem').nth(6).getByRole('link').evaluate((link) => link === document.activeElement), true);
  await accessible(page);

  // With nothing waiting anywhere there is no card.
  for (const address of [tidings, folkweave, songstead]) await answer(address, 'dealt');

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

  // One search looks in every connected app, chosen in the search box.
  await page.setViewportSize({ width: 1280, height: 900 });
  await page.goto(`${origin}/settings/apps`);
  await page.getByLabel('Address').fill(imvault);
  await page.getByRole('button', { name: 'Add app' }).click();
  await page.getByRole('button', { name: 'Connect Imvault' }).click();
  await page.locator('input[type=password]').fill('app-password');
  await page.getByRole('button', { name: 'Allow' }).click();
  await page.getByRole('heading', { name: 'Today', exact: true, level: 1 }).waitFor();
  const sent = [];
  page.on('request', (request) => sent.push(request.url()));
  const scope = page.getByLabel('Search in', { exact: true });
  assert.equal(await scope.inputValue(), 'web', 'web search is not the default');
  await scope.selectOption({ label: 'Your apps' });
  await page.getByRole('searchbox', { name: 'Search your apps' }).fill('lake');
  assert.equal(sent.some((address) => address.includes('lake')), false, 'typing sent the words');
  await page.getByRole('button', { name: 'Search', exact: true }).click();
  await page.waitForURL(`${origin}/search?q=lake`);
  await page.getByRole('heading', { name: 'Search your apps', level: 1 }).waitFor();
  assert.deepEqual(await page.getByRole('heading', { level: 2 }).allInnerTexts(), ['Tidings', 'Imvault', 'Witmoot', 'Folkweave', 'Songstead']);
  const results = page.locator('.search-results li');
  assert.deepEqual(await results.getByRole('link').evaluateAll((links) => links.map((link) => link.getAttribute('href'))), [`${tidings}/story/7`,
    `${imvault}/a/lake-weekend`, `${imvault}/f/ab12`, `${witmoot}/topics/7`, `${folkweave}/posts/7`, `${folkweave}/posts/7#reply-31`, `${songstead}/recommendations/7`]);
  await results.getByRole('link', { name: 'The lake was <b>freezing</b>', exact: true }).waitFor();
  await results.getByText('Started by sam in The kitchen table · last post Aug 3, 2026', { exact: true }).waitFor();
  assert.equal((await page.content()).includes('shr_secret'), false, 'a share key reached the page');
  assert.equal((await page.title()).includes('lake'), false, 'the title has the words');
  assert.deepEqual(await results.locator('img').evaluateAll((images) => images.map((image) => image.complete && image.naturalWidth > 0)), [true, true]);
  assert.equal(await page.getByRole('link', { name: 'All results in Tidings' }).getAttribute('href'), `${tidings}/?q=lake&view=search`);
  await accessible(page);
  await shot(page, 'search');
  assert.ok(sent.every((address) => address.startsWith(origin)), 'the search page asked another site');

  // Following a result tells the app nothing about the search.
  const referrers = [];
  await page.route(`${witmoot}/**`, (route) => {
    referrers.push(route.request().headers().referer);
    return route.fulfill({ contentType: 'text/html', body: '<title>Topic</title>' });
  });
  await results.getByRole('link', { name: 'Who is driving to the lake?' }).click();
  await page.waitForURL(`${witmoot}/topics/7`);
  assert.deepEqual(referrers, [undefined]);
  await page.unroute(`${witmoot}/**`);
  await page.goBack();

  // Each app that cannot answer gets a line, and a slow one only waits.
  const finds = (address, as) => fetch(`${address}/test/search?as=${as}`, { method: 'POST' }).then(({ status }) => assert.equal(status, 200));
  await finds(tidings, 'older');
  await finds(witmoot, 'broken');
  await finds(songstead, 'approval');
  await finds(imvault, 'slow');
  const done = page.goto(`${origin}/search?q=lake`);
  await page.getByText('Still waiting for Imvault.').waitFor();
  assert.equal(await results.count(), 2, 'a slow app hides the others');
  await done;
  await page.getByText('Imvault did not answer.').waitFor();
  assert.equal(await page.getByText('Still waiting').isVisible(), false);
  await page.getByText('Witmoot did not answer.').waitFor();
  await page.getByText('This version of Tidings can’t be searched from here yet.').waitFor();
  assert.equal(await page.getByRole('link', { name: 'Search in Tidings' }).getAttribute('href'), `${tidings}/?q=lake&view=search`);
  await accessible(page);
  await shot(page, 'search-problems');
  await page.getByRole('link', { name: 'Connect again to allow it' }).click();
  await page.getByRole('button', { name: 'Connect Songstead again' }).click();
  await page.locator('input[type=password]').fill('app-password');
  await page.getByRole('button', { name: 'Allow' }).click();
  await page.getByRole('heading', { name: 'Today', exact: true, level: 1 }).waitFor();
  for (const address of [tidings, witmoot, imvault]) await finds(address, '');

  // A phone fits it, and a member sees only what their own connections find.
  await page.setViewportSize({ width: 390, height: 844 });
  await page.goto(`${origin}/search?q=lake`);
  assert.equal(await results.count(), 7);
  assert.ok((await page.getByRole('search').boundingBox()).height < 70, 'the search box is stacked');
  assert.ok(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth), 'the page scrolls sideways');
  await accessible(page);
  await shot(page, 'search-phone');
  await guest.goto(`${origin}/search?q=lake`);
  await guest.getByText('Not connected: Tidings, Imvault, Witmoot, Folkweave and Songstead.').waitFor();
  assert.equal(await guest.locator('.search-results li').count(), 0);

  // The dashboard's own dates and to-dos are found too, and lead to their page.
  const dashboard = await (await page.request.get(`${origin}/api/dashboard`)).json();
  dashboard.pages[0].widgets.push(
    { id: 'own-dates', kind: 'agenda', title: 'Upcoming dates', timeZone: 'UTC', events: [{ label: 'Mum’s birthday', date: '1961-06-14', yearly: true }] },
    { id: 'own-list', kind: 'tasks', title: 'Checklist', tasks: [{ text: 'Wrap Mum’s present', done: false }, { text: 'Post Mum’s card', done: true }] });
  assert.equal((await page.request.put(`${origin}/api/dashboard`, { data: dashboard, headers: { 'X-Dashboard-Request': '1', Origin: origin } })).status(), 200);
  for (const [width, name] of [[390, 'search-own-phone'], [1280, 'search-own']]) {
    await page.setViewportSize({ width, height: 844 });
    await page.goto(`${origin}/search?q=${encodeURIComponent("mum's")}`);
    const own = page.getByRole('region', { name: 'Your dashboard' });
    assert.deepEqual(await own.getByRole('link').allInnerTexts(), ['Mum’s birthday', 'Wrap Mum’s present', 'Post Mum’s card']);
    assert.match(await own.getByRole('listitem').first().innerText(), /Upcoming dates on Home · \w{3}, Jun 14, 20\d\d/);
    await own.getByText('Done, in Checklist on Home', { exact: true }).waitFor();
    assert.ok(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth), 'the page scrolls sideways');
    await accessible(page);
    await shot(page, name);
  }
  await page.getByRole('link', { name: 'Mum’s birthday' }).click();
  await page.getByRole('heading', { name: 'Upcoming dates' }).waitFor();

  // Without JavaScript the dashboard links to a search that works.
  const plain = await browser.newContext({ javaScriptEnabled: false, storageState: await page.context().storageState() });
  const still = await plain.newPage();
  await still.goto(origin);
  await still.getByRole('link', { name: 'Search your apps' }).click();
  await still.getByRole('searchbox', { name: 'Search your apps' }).fill('lake');
  await still.getByRole('button', { name: 'Search', exact: true }).click();
  await still.waitForURL(`${origin}/search?q=lake`);
  assert.equal(await still.locator('.search-results li').count(), 7);
  await still.getByRole('searchbox', { name: 'Search your apps' }).fill('zebra');
  await still.getByRole('searchbox', { name: 'Search your apps' }).press('Enter');
  await still.getByText('Nothing matches in your dashboard, Tidings, Imvault, Witmoot, Folkweave or Songstead.').waitFor();
  await plain.close();

  // Disconnecting ends the key in the app too.
  await page.goto(`${origin}/settings/apps`);
  await page.getByRole('button', { name: 'Disconnect Tidings' }).click();
  await page.getByText('Tidings is disconnected.').waitFor();
  await page.getByRole('button', { name: 'Connect Tidings' }).waitFor();
  assert.deepEqual(errors, []);
  console.log('Overlook connection, Today and search checks passed.');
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
