// SPDX-License-Identifier: AGPL-3.0-or-later

import assert from 'node:assert/strict';
import { execFileSync, spawn } from 'node:child_process';
import { once } from 'node:events';
import { mkdtemp, readFile, rm, writeFile } from 'node:fs/promises';
import { createRequire } from 'node:module';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { fileURLToPath } from 'node:url';
import { setTimeout as delay } from 'node:timers/promises';

const require = createRequire(import.meta.url);
const dependencies = process.env.OVERLOOK_BROWSER_MODULES;
const { chromium } = require(dependencies ? join(dependencies, 'playwright') : 'playwright');
const { AxeBuilder } = require(dependencies ? join(dependencies, '@axe-core/playwright') : '@axe-core/playwright');
const data = await mkdtemp(join(tmpdir(), 'overlook-test-'));
const binary = fileURLToPath(new URL('../../bin/overlook', import.meta.url));
const users = join(data, 'users');
const profiles = join(data, 'providers.json');
const taskSources = join(data, 'task-sources.json');
const tidingsFile = join(data, 'tidings.json');
const readingToken = 'tds_' + 'a'.repeat(64);
await writeFile(tidingsFile, JSON.stringify([{ user: 'owner', token: readingToken }]), { mode: 0o600 });
const taskExport = join(data, 'taskwarrior.json');
await writeFile(taskSources, JSON.stringify([{ id: 'my-tasks', name: 'My Taskwarrior', format: 'taskwarrior', path: taskExport, users: ['owner'] }]), { mode: 0o600 });
await writeFile(taskExport, JSON.stringify([{ description: 'Return library books', status: 'pending', priority: 'H' }]), { mode: 0o600 });
await writeFile(profiles, JSON.stringify([{
  id: 'office-weather', name: 'Office weather', forecastUrl: 'http://127.0.0.1:9876/forecast',
}]), { mode: 0o600 });
const passwords = { owner: 'fixture-owner-password', guest: 'fixture-guest-password' };
await writeFile(users, Object.entries(passwords).map(([name, password]) => execFileSync(binary,
  ['user-hash', '--password-stdin', name], { input: `${password}\n`, encoding: 'utf8' })).join(''), { mode: 0o600 });
const legacyDashboard = JSON.stringify({
  schema: 1, revision: 7, theme: 'system', search: 'duckduckgo',
  pages: [{id: 'home', name: 'Home', columns: 3, widgets: [
    {id: 'quick-links', kind: 'links', title: 'Quick links', links: [
      {label: 'Tidings', url: 'https://tidings.example.com/reader'},
      {label: 'Imvault', url: 'https://imvault.example.com/photo'},
    ]},
    {id: 'notes', kind: 'notes', title: 'Notes'},
    {id: 'clock', kind: 'clock', title: 'Clock'},
    {id: 'checklist', kind: 'tasks', title: 'Checklist'},
  ]}],
}, null, 2);
const legacyDashboardPath = join(data, 'dashboard.json');
await writeFile(legacyDashboardPath, legacyDashboard, {mode: 0o600});
const server = spawn(binary, ['-addr', '127.0.0.1:0', '-data-dir', data], {
  env: {
    ...process.env,
    OVERLOOK_PASSWORD_FILE: '',
    OVERLOOK_USERS_FILE: users,
    OVERLOOK_PROVIDERS_FILE: profiles,
    OVERLOOK_TASK_SOURCES_FILE: taskSources,
    OVERLOOK_TIDINGS_FILE: tidingsFile,
    OVERLOOK_APPS: JSON.stringify([
      { id: 'tidings', url: 'https://tidings.example.com/reader' },
      { id: 'imvault', url: 'https://imvault.example.com/photo' },
      { id: 'folkweave', url: 'https://people.example.com' },
      { id: 'songstead', url: 'https://music.example.com' },
      { id: 'witmoot', url: 'https://forum.example.com' },
    ]),
  },
  stdio: ['ignore', 'ignore', 'pipe'],
});
let browser;
let log = '';
server.stderr.setEncoding('utf8').on('data', (chunk) => { log += chunk; });

async function waitForOrigin() {
  for (let attempt = 0; attempt < 100; attempt++) {
    if (server.exitCode !== null || server.signalCode !== null) break;
    const url = log.match(/url=(http:\/\/127\.0\.0\.1:\d+)/)?.[1];
    if (url && (await fetch(`${url}/healthz`)).ok) return url;
    await delay(50);
  }
  throw new Error(`Overlook did not start. ${log}`);
}

try {
  const origin = await waitForOrigin();
  browser = await chromium.launch({ executablePath: process.env.OVERLOOK_CHROMIUM || undefined });
  const context = await browser.newContext({ viewport: { width: 1440, height: 900 }, locale: 'en-US', timezoneId: 'UTC' });
  const page = await context.newPage();
  page.setDefaultTimeout(8000);
  const errors = [];
  page.on('pageerror', (error) => errors.push(error.message));
  await page.clock.setFixedTime(new Date('2026-12-01T22:30:00Z'));
  await page.goto(origin);
  async function signIn(user) {
    await page.getByRole('heading', { name: 'Sign in' }).waitFor();
    await page.getByLabel('Username').fill(user);
    await page.getByLabel('Password').fill(passwords[user]);
    const login = page.waitForResponse((response) => response.url() === `${origin}/login` && response.request().method() === 'POST');
    await page.getByRole('button', { name: 'Sign in' }).click();
    const response = await login;
    assert.equal(response.status(), 303, await page.locator('body').innerText());
    await page.getByRole('heading', { name: 'Today', exact: true }).waitFor();
    await homeTab();
  }
  // Overlook opens on Today; the first page is a tab beside it.
  async function homeTab(target = page) {
    await target.locator('#pages').getByRole('link', { name: 'Home', exact: true }).click();
    await target.getByRole('heading', { name: 'Quick links' }).waitFor();
  }
  async function openHome(target = page) {
    await target.goto(origin);
    await homeTab(target);
  }
  await signIn('owner');
  await page.getByRole('button', { name: 'Jump to' }).click();
  const jump = page.getByRole('dialog', { name: 'Jump to' });
  const queryPage = jump.getByRole('combobox');
  await queryPage.fill('missing-page');
  assert.equal(await jump.getByRole('option').count(), 0);
  await queryPage.press('Enter');
  assert.match(await jump.getByRole('status').innerText(), /No matching/);
  await jump.getByRole('button', {name:'Browse app shortcuts'}).click();
  for (const [label, address] of [['tidings radar', 'https://tidings.example.com/reader/radar'],
    ['imvault moments','https://imvault.example.com/photo/moments'], ['songstead playlists','https://music.example.com/playlists'],
    ['folkweave catch','https://people.example.com/catch-up'], ['witmoot unread','https://forum.example.com/recent/unread']]) {
    await queryPage.fill('@' + label);
    assert.equal(await jump.getByRole('option').getAttribute('href'),address);
  }
  const searches = [];
  const appHosts = /^https:\/\/[^/]+\.example\.com\//;
  await page.route(appHosts, async route => {
    const request = route.request();
    searches.push([request.url(), request.headers().referer]);
    await route.fulfill({ contentType: 'text/html', body: '<title>Reader</title>' });
  });
  await queryPage.fill('Garden & coffee');
  assert.equal(await jump.locator('a[href*="Garden"]').count(), 0);
  assert.deepEqual(searches, []);
  await jump.getByRole('button', {name: 'Search in Tidings'}).click();
  await page.waitForURL('https://tidings.example.com/reader/?view=search&q=Garden+%26+coffee');
  assert.deepEqual(searches, [[page.url(), undefined]]);
  await page.unroute(appHosts);
  await openHome();
  await page.getByRole('button', {name: 'Jump to'}).click();
  await queryPage.fill('Home');
  assert.equal(new URL(await jump.getByRole('option').first().getAttribute('href')).hash, '#page-home');
  await queryPage.press('Enter');
  await page.waitForURL(origin + '/#page-home');
  assert.equal((await (await context.request.get(`${origin}/api/dashboard`)).json()).revision, 7);
  await page.locator('summary').filter({ hasText: /^owner$/ }).click();
  await page.getByRole('link', { name: 'Invitations', exact: true }).click();
  const joinMode = page.getByLabel('Who can create an account');
  assert.equal(await joinMode.inputValue(), 'invite');
  await page.getByLabel('Expires after (days)').fill('2');
  const creation = page.waitForResponse((response) => response.url() === `${origin}/settings/invitations/create`);
  await page.getByRole('button', { name: 'Create invitation', exact: true }).click();
  assert.equal((await creation).status(), 200, await page.locator('body').innerText());
  const invitation = await page.getByLabel('Link shown once').inputValue();
  await page.evaluate(() => {
    Object.defineProperty(navigator, 'clipboard', {value: {
      writeText: async text => { window.copied = text; }
    }});
  });
  await page.getByRole('button', {name: 'Copy link', exact: true}).click();
  await page.getByText('Link copied.', {exact: true}).waitFor();
  assert.equal(await page.evaluate(() => window.copied === document.querySelector('[data-comfy-copy]').value), true);
  const guestContext = await browser.newContext();
  const guestPage = await guestContext.newPage();
  await guestPage.goto(new URL(invitation, origin).href);
  await guestPage.getByLabel('Username').fill('invited');
  await guestPage.getByLabel('Password', { exact: true }).fill('fixture-invited-password');
  const joining = guestPage.waitForResponse((response) => response.url() === `${origin}/join` && response.request().method() === 'POST');
  await guestPage.getByRole('button', { name: 'Create account', exact: true }).click();
  assert.equal((await joining).status(), 303, await guestPage.locator('body').innerText());
  await guestPage.getByText('Your account is ready.', { exact: false }).waitFor();
  await guestContext.close();

  // Requests to join: the owner turns them on and sets the limits.
  await joinMode.selectOption('requests');
  await page.getByRole('button', { name: 'Save registration settings', exact: true }).click();
  await page.getByRole('heading', { name: 'Requests to join', exact: true }).waitFor();
  await page.getByText('No requests are waiting.').waitFor();
  await page.getByLabel('Requests that may wait at once').fill('3');
  await page.getByLabel('Requests one visitor may send an hour').fill('10');
  const limits = page.waitForResponse((response) => response.url() === `${origin}/settings/invitations/limits`);
  await page.getByRole('button', { name: 'Save', exact: true }).click();
  assert.equal((await limits).status(), 303);
  assert.equal(await page.getByLabel('Requests that may wait at once').inputValue(), '3');
  assert.equal(await page.getByLabel('Requests one visitor may send an hour').inputValue(), '10');
  const askers = {};
  async function ask(name, message) {
    const askContext = await browser.newContext();
    const askPage = await askContext.newPage();
    askPage.setDefaultTimeout(8000);
    await askPage.goto(`${origin}/login`);
    await askPage.getByRole('link', { name: 'Ask to join', exact: true }).click();
    await askPage.getByLabel('Username').fill(name);
    await askPage.getByLabel('Password', { exact: true }).fill(`fixture-${name}-password`);
    await askPage.getByLabel('Password again').fill(`fixture-${name}-password`);
    await askPage.getByLabel(/Message to the owners/).fill(message);
    await askPage.getByRole('button', { name: 'Send request', exact: true }).click();
    await askPage.getByRole('heading', { name: 'Your request is waiting for an owner to approve it' }).waitFor();
    askers[name] = { context: askContext, page: askPage };
    return askPage;
  }
  async function askerSignIn(askPage, name) {
    await askPage.goto(`${origin}/login`);
    await askPage.getByLabel('Username').fill(name);
    await askPage.getByLabel('Password').fill(`fixture-${name}-password`);
    await askPage.getByRole('button', { name: 'Sign in' }).click();
  }
  const asker = await ask('asker', 'Hi, it is your neighbor.');
  const waitingAccessibility = await new AxeBuilder({ page: asker }).withTags(['wcag2a', 'wcag2aa', 'wcag21aa']).analyze();
  assert.deepEqual(waitingAccessibility.violations.map((violation) => violation.id), []);
  // A pending account sees only the waiting page, whatever it opens.
  await asker.goto(origin);
  await asker.getByRole('heading', { name: 'Your request is waiting for an owner to approve it' }).waitFor();
  assert.equal((await asker.context().request.get(`${origin}/api/dashboard`)).status(), 401);
  await asker.getByRole('button', { name: 'Sign out', exact: true }).click();
  await asker.getByRole('heading', { name: 'Sign in' }).waitFor();
  await askerSignIn(asker, 'asker');
  await asker.getByRole('heading', { name: 'Your request is waiting for an owner to approve it' }).waitFor();
  await asker.getByText('Hi, it is your neighbor.').waitFor();
  const declinee = await ask('declinee', 'Please let me in.');
  // The owner sees the count and answers both.
  await page.reload();
  await page.getByText('2 requests to join').first().waitFor();
  await page.getByText('Hi, it is your neighbor.').waitFor();
  await page.getByRole('button', { name: 'Approve asker', exact: true }).click();
  await page.getByRole('button', { name: 'Approve asker', exact: true }).waitFor({ state: 'detached' });
  await page.getByRole('button', { name: 'Decline and delete declinee', exact: true }).click();
  await page.getByText('No requests are waiting.').waitFor();
  await page.getByRole('heading', { name: 'Joined by request', exact: true }).waitFor();
  await page.getByText(/approved by owner/).waitFor();
  // The approved account is an ordinary member with a dashboard of its own.
  await asker.goto(`${origin}/ask/waiting`);
  await asker.getByRole('heading', { name: 'Your request was approved' }).waitFor();
  await askerSignIn(asker, 'asker');
  await asker.waitForURL(`${origin}/`);
  assert.equal((await asker.context().request.get(`${origin}/api/dashboard`)).status(), 200);
  assert.equal((await asker.context().request.get(`${origin}/settings/invitations`)).status(), 403);
  // The declined request is gone.
  await askerSignIn(declinee, 'declinee');
  await declinee.getByText('The username or password was incorrect.').waitFor();
  for (const { context: askContext } of Object.values(askers)) await askContext.close();
  await joinMode.selectOption('invite');
  await page.getByRole('button', { name: 'Save registration settings', exact: true }).click();
  await page.getByRole('heading', { name: 'Recent invitations', exact: true }).waitFor();
  assert.equal(await joinMode.inputValue(), 'invite');
  await page.getByRole('link', { name: 'Back to your dashboard' }).click();
  await homeTab();
  await page.getByRole('button', { name: 'Settings', exact: true }).click();
  await page.getByRole('link', { name: 'Terminal access', exact: true }).click();
  await page.getByRole('heading', { name: 'Terminal access', exact: true }).waitFor();
  await page.getByLabel('Token name').fill('Test reader');
  await page.getByRole('button', { name: 'Create token' }).click();
  const issued = await page.getByLabel('New terminal token').inputValue();
  assert.ok(/^[a-f0-9]{64}$/.test(issued), 'Generate a terminal token from Settings');
  const terminal = () => context.request.get(`${origin}/terminal/widgets/notes?format=json`, {
    headers: { Authorization: `Bearer ${issued}` },
  });
  assert.equal((await terminal()).status(), 200, 'New token works without restarting');
  await page.getByRole('button', { name: 'Revoke Test reader' }).click();
  await page.getByText('You have no terminal credentials.').waitFor();
  assert.equal((await terminal()).status(), 401, 'Revoked token stops working immediately');
  await page.getByRole('link', { name: 'Back to dashboard' }).click();
  await homeTab();
  await page.getByRole('button', { name: 'Settings', exact: true }).click();
  await page.getByRole('link', { name: 'Calendar connections', exact: true }).click();
  const privateCalendarURL = 'webcal://calendar.example/private-browser-test.ics';
  await page.getByLabel('Calendar name', { exact: true }).fill('Personal calendar');
  await page.getByLabel('Calendar address', { exact: true }).fill(privateCalendarURL);
  await page.getByRole('button', { name: 'Connect calendar', exact: true }).click();
  await page.locator('summary').filter({hasText: /^Personal calendar$/}).waitFor();
  assert.ok(!(await page.content()).includes('private-browser-test'));
  const calendarChoices = await (await context.request.get(origin + '/api/calendar-sources')).json();
  assert.equal(calendarChoices.length, 1);
  assert.deepEqual(Object.keys(calendarChoices[0]).sort(), ['id', 'label']);
  await page.getByRole('link', { name: 'Back to dashboard' }).click();
  await homeTab();
  await page.getByRole('heading', { name: 'Home', exact: true }).waitFor();
  await page.getByRole('heading', { name: 'Quick links' }).waitFor();
  await page.getByRole('link', { name: 'Tidings', exact: true }).filter({ visible: true }).waitFor();
  assert.match(await page.locator('.clock').textContent(), /\d/);
  await page.getByRole('button', { name: 'Edit Clock', exact: true }).click();
  await page.getByLabel('Time zones').fill('UTC\nAsia/Tokyo');
  await page.getByLabel('Time format').selectOption('24');
  await page.getByRole('button', { name: 'Save', exact: true }).click();
  await page.getByText('22:30', { exact: true }).waitFor();
  await page.getByText('07:30', { exact: true }).waitFor();

  await page.getByRole('button', { name: 'Day view' }).click();
  const dayView = page.getByRole('dialog', { name: 'Day view' });
  const dayFind = dayView.getByLabel('Find across pages');
  await dayView.getByText('Quick add').click();
  await dayView.getByLabel('New content').fill('Print a <b>photo</b>\nCafé supplies');
  await dayView.getByRole('button', {name: 'Add', exact:true}).click();
  await dayView.getByText(/Added to Home/).waitFor();
  assert.equal(await dayView.locator('b').count(),0);
  await dayFind.fill('cafe');
  assert.equal(await dayView.getByRole('checkbox').count(),1);
  await dayFind.clear();
  for (const name of ['Café supplies','Print a <b>photo</b>']) {
    await dayView.getByRole('checkbox', {name}).check();
    await dayView.locator('details:not([open])').getByText(name, {exact:true}).waitFor({ state:'attached' });
  }
  await page.keyboard.press('Escape');
  await page.getByRole('button', {name:'Clear completed', exact:true}).click();
  await page.getByText('Café supplies').waitFor({state:'hidden'});
  const task = page.getByRole('textbox', { name: 'New checklist item' });
  await task.fill('Read Tidings');
  await task.press('Enter');
  const item = page.getByRole('checkbox', { name: 'Read Tidings' });
  await item.check();
  await page.waitForFunction(() => document.activeElement?.type === 'checkbox');
  await page.reload();
  await item.waitFor();
  assert.equal(await item.isChecked(), true);
  await task.fill('Remove this checklist item');
  await task.press('Enter');
  await page.getByRole('button', { name: 'Remove Remove this checklist item' }).click();
  await page.getByRole('checkbox', { name: 'Remove this checklist item' }).waitFor({ state: 'hidden' });
  await page.getByRole('button', { name: 'Clear completed', exact: true }).click();
  await item.waitFor({ state: 'hidden' });

  // Arranging edits a draft: order and widths change on screen at once and
  // are saved together, or dropped with Cancel.
  const titles = page.locator('.card h2');
  const savedOrder = async () => (await (await page.request.get(`${origin}/api/dashboard`)).json())
    .pages[0].widgets.map(({ id, wide }) => id + (wide ? '*' : ''));
  async function dragCard(target, from, to, { escape = false } = {}) {
    const a = await target.locator(`[data-id="${from}"]`).boundingBox();
    const b = await target.locator(`[data-id="${to}"]`).boundingBox();
    await target.mouse.move(a.x + a.width / 2, a.y + 40);
    await target.mouse.down();
    await target.mouse.move(b.x + b.width / 2, b.y + b.height / 2, { steps: 12 });
    // While held, a dashed slot shows where the card will land.
    assert.equal(await target.locator('.drop-slot').count(), 1);
    if (escape) await target.keyboard.press('Escape');
    await target.mouse.up();
    assert.equal(await target.locator('.drop-slot').count(), 0);
  }
  async function cardBoxes(target) {
    return target.locator('#widgets').evaluate((grid) => ({
      height: grid.getBoundingClientRect().height,
      top: grid.getBoundingClientRect().top,
      cards: [...grid.querySelectorAll('.card')].map((card) => {
        const box = card.getBoundingClientRect();
        return { id: card.dataset.id, left: box.left, top: box.top, right: box.right, bottom: box.bottom, width: box.width };
      }),
    }));
  }
  const originalOrder = await savedOrder();
  assert.deepEqual(originalOrder, ['quick-links', 'notes', 'clock', 'checklist']);
  await page.getByRole('button', { name: 'Arrange', exact: true }).click();
  await page.getByRole('button', { name: 'Cancel', exact: true }).waitFor();
  assert.equal(await page.getByRole('button', { name: 'Add widget', exact: true }).isDisabled(), true);
  await page.getByRole('button', { name: 'Move Clock earlier' }).press('Enter');
  assert.deepEqual(await titles.allTextContents(), ['Quick links', 'Clock', 'Notes', 'Checklist']);
  assert.equal(await page.evaluate(() => document.activeElement?.getAttribute('aria-label')), 'Move Clock earlier');
  await page.locator('#arrange-status').getByText('Moved Clock, 2 of 4.').waitFor();
  await page.getByRole('button', { name: 'Save arrangement', exact: true }).waitFor();
  await dragCard(page, 'checklist', 'quick-links');
  assert.deepEqual(await titles.allTextContents(), ['Checklist', 'Quick links', 'Clock', 'Notes']);
  // Escape puts a card back where the drag began.
  await dragCard(page, 'notes', 'checklist', { escape: true });
  assert.deepEqual(await titles.allTextContents(), ['Checklist', 'Quick links', 'Clock', 'Notes']);
  const wideNotes = page.getByRole('button', { name: 'Show Notes wide' });
  await wideNotes.click();
  assert.equal(await wideNotes.getAttribute('aria-pressed'), 'true');
  assert.equal(await page.locator('[data-id="notes"]').evaluate((card) => card.classList.contains('wide')), true);
  await assertAccessible();
  assert.deepEqual(await savedOrder(), originalOrder, 'arranging saved before Save arrangement');
  await page.getByRole('button', { name: 'Cancel', exact: true }).click();
  await page.getByRole('button', { name: 'Arrange', exact: true }).waitFor();
  assert.deepEqual(await titles.allTextContents(), ['Quick links', 'Notes', 'Clock', 'Checklist']);
  assert.equal(await page.locator('.card.wide').count(), 0);
  // Done with no changes saves nothing.
  await page.getByRole('button', { name: 'Arrange', exact: true }).click();
  await page.getByRole('button', { name: 'Done arranging', exact: true }).click();
  await page.getByRole('button', { name: 'Arrange', exact: true }).waitFor();
  assert.deepEqual(await savedOrder(), originalOrder);

  await page.getByRole('button', { name: 'Arrange', exact: true }).click();
  await page.getByRole('button', { name: 'Move Clock earlier' }).click();
  await dragCard(page, 'checklist', 'quick-links');
  await page.getByRole('button', { name: 'Show Notes wide' }).click();
  const arrangementSaved = page.waitForResponse((response) => response.url() === `${origin}/api/dashboard` && response.request().method() === 'PUT');
  await page.getByRole('button', { name: 'Save arrangement', exact: true }).click();
  assert.equal((await arrangementSaved).status(), 200);
  await page.getByRole('button', { name: 'Arrange', exact: true }).waitFor();
  assert.deepEqual(await savedOrder(), ['checklist', 'quick-links', 'clock', 'notes*']);
  await page.reload();
  await page.getByRole('heading', { name: 'Quick links' }).waitFor();
  assert.deepEqual(await titles.allTextContents(), ['Checklist', 'Quick links', 'Clock', 'Notes']);
  // Masonry: cards never overlap, the wide card spans two columns, and the
  // grid is exactly as tall as its lowest card.
  await page.waitForFunction(() => document.querySelector('#widgets').classList.contains('masonry'));
  const boxes = await cardBoxes(page);
  for (const [i, a] of boxes.cards.entries()) {
    for (const b of boxes.cards.slice(i + 1)) {
      const apart = a.right <= b.left + 0.5 || b.right <= a.left + 0.5 || a.bottom <= b.top + 0.5 || b.bottom <= a.top + 0.5;
      assert.ok(apart, `${a.id} overlaps ${b.id}`);
    }
  }
  const narrow = boxes.cards.find(({ id }) => id === 'clock').width;
  const wide = boxes.cards.find(({ id }) => id === 'notes').width;
  assert.ok(wide > narrow * 2 && wide < narrow * 2.2, `wide card is ${wide}px beside ${narrow}px`);
  assert.ok(Math.abs(boxes.top + boxes.height - Math.max(...boxes.cards.map(({ bottom }) => bottom))) < 1, 'grid height');

  // Touch drags from the grip; a finger anywhere else on a card scrolls.
  const touchContext = await browser.newContext({ storageState: await context.storageState(), hasTouch: true,
    viewport: { width: 700, height: 900 }, locale: 'en-US', timezoneId: 'UTC' });
  const touchPage = await touchContext.newPage();
  touchPage.setDefaultTimeout(8000);
  touchPage.on('pageerror', (error) => errors.push(error.message));
  await openHome(touchPage);
  await touchPage.getByRole('heading', { name: 'Quick links' }).waitFor();
  await touchPage.getByRole('button', { name: 'Arrange', exact: true }).click();
  const touch = await touchContext.newCDPSession(touchPage);
  async function touchDrag(from, to) {
    await touch.send('Input.dispatchTouchEvent', { type: 'touchStart', touchPoints: [{ x: from.x, y: from.y }] });
    for (let step = 1; step <= 10; step++) {
      await touch.send('Input.dispatchTouchEvent', { type: 'touchMove', touchPoints: [{
        x: from.x + (to.x - from.x) * step / 10, y: from.y + (to.y - from.y) * step / 10 }] });
    }
    await touch.send('Input.dispatchTouchEvent', { type: 'touchEnd', touchPoints: [] });
  }
  const touchTitles = touchPage.locator('.card h2');
  const center = async (selector) => {
    const box = await touchPage.locator(selector).boundingBox();
    return { x: box.x + box.width / 2, y: box.y + box.height / 2 };
  };
  await touchDrag(await center('[data-id="clock"] .card-body'), await center('[data-id="checklist"]'));
  assert.deepEqual(await touchTitles.allTextContents(), ['Checklist', 'Quick links', 'Clock', 'Notes'], 'a touch on the card body moved it');
  // That swipe scrolled the page, which may still be gliding: wait for it to stop.
  await touchPage.waitForFunction(() => new Promise((done) => {
    const before = scrollY;
    requestAnimationFrame(() => requestAnimationFrame(() => done(scrollY === before)));
  }));
  assert.ok(await touchPage.evaluate(() => scrollY) > 0, 'a swipe on a card body did not scroll the page');
  // A sideways swipe on a card body neither drags the card nor goes back a
  // page, which would lose the arrangement.
  const clockBody = await center('[data-id="clock"] .card-body');
  await touchDrag(clockBody, { x: clockBody.x + 300, y: clockBody.y });
  assert.deepEqual(await touchTitles.allTextContents(), ['Checklist', 'Quick links', 'Clock', 'Notes'], 'a sideways touch on the card body moved it');
  assert.equal(new URL(touchPage.url()).origin, origin, 'a sideways swipe left the page');
  await touchDrag(await center('[data-id="clock"] .grip'), await center('[data-id="checklist"]'));
  assert.deepEqual(await touchTitles.allTextContents(), ['Clock', 'Checklist', 'Quick links', 'Notes'], 'the grip did not move the card');
  await touchPage.getByRole('button', { name: 'Cancel', exact: true }).click();
  assert.deepEqual(await touchTitles.allTextContents(), ['Checklist', 'Quick links', 'Clock', 'Notes']);
  await touchContext.close();

  await page.getByRole('button', { name: 'Add page' }).click();
  await page.getByLabel('Page name').fill('Reading');
  await page.getByLabel('Columns').selectOption('2');
  await page.getByRole('button', { name: 'Save', exact: true }).click();
  await page.getByRole('heading', { name: 'Reading', exact: true }).waitFor();
  assert.equal(await page.locator('#widgets').getAttribute('data-columns'), '2');

  const gallery = page.getByRole('dialog', { name: 'Add widget', exact: true });
  async function openGallery() {
    await page.getByRole('button', { name: 'Add widget', exact: true }).click();
    await gallery.waitFor();
  }
  async function addWidget(name) {
    await openGallery();
    await gallery.getByRole('button', { name, exact: true }).click();
    await page.getByRole('dialog', { name: `Add ${name}`, exact: true }).waitFor();
  }
  async function assertAccessible() {
    const accessibility = await new AxeBuilder({ page }).withTags(['wcag2a', 'wcag2aa', 'wcag21aa']).analyze();
    assert.deepEqual(accessibility.violations.map(({ id, nodes }) => ({ id, targets: nodes.map(({ target }) => target) })), []);
  }

  const revisionBeforeGallery = (await (await page.request.get(`${origin}/api/dashboard`)).json()).revision;
  const galleryTraffic = [];
  const trackGalleryTraffic = (request) => galleryTraffic.push(request.url());
  page.on('request', trackGalleryTraffic);
  await openGallery();
  const previewNames = ['Quick links', 'Notes', 'Checklist', 'Task list', 'Clock', 'Weather', 'RSS or Atom feed',
    'Headlines', 'Tidings reading shelf', 'Imvault photos', 'Folkweave timeline', 'Songstead queue', 'Witmoot unread', 'Calendar', 'Countdown', 'Upcoming dates', 'Timer', 'Photo', 'Map', 'Directions', 'Comfyware apps', 'App health'];
  for (const name of previewNames) {
    const tile = gallery.getByRole('button', { name, exact: true });
    assert.equal(await tile.locator('.gallery-preview').count(), 1);
    assert.equal(await tile.locator('.gallery-preview').getAttribute('aria-hidden'), 'true');
    assert.equal(await tile.locator('.gallery-preview').isVisible(), true);
  }
  assert.equal(await gallery.getByRole('button', { name: 'Save' }).count(), 0);
  const firstTile = gallery.getByRole('button', { name: 'Quick links', exact: true });
  assert.equal(await firstTile.evaluate((tile) => tile === document.activeElement), true);
  await gallery.getByLabel('Find a widget').fill('taskwarrior');
  assert.equal(await gallery.getByRole('button', { name: 'Task list', exact: true }).isVisible(), true);
  assert.equal(await gallery.getByRole('button', { name: 'Weather', exact: true }).count(), 0);
  await gallery.getByLabel('Category', { exact: true }).selectOption('places');
  await gallery.getByText('No widgets match your filters.').waitFor();
  await gallery.getByLabel('Find a widget').fill('');
  await gallery.getByLabel('Category', { exact: true }).selectOption('');
  await firstTile.press('Enter');
  assert.equal(await page.getByLabel('Title').inputValue(), 'Quick links');
  await page.getByRole('button', { name: 'Back to widgets', exact: true }).click();
  assert.equal(await firstTile.evaluate((tile) => tile === document.activeElement), true);
  await page.keyboard.press('Escape');
  await gallery.waitFor({ state: 'hidden' });
  assert.equal(await page.getByRole('button', { name: 'Add widget', exact: true }).evaluate((control) => control === document.activeElement), true);
  page.off('request', trackGalleryTraffic);
  assert.deepEqual(galleryTraffic, []);
  assert.equal((await (await page.request.get(`${origin}/api/dashboard`)).json()).revision, revisionBeforeGallery);

  await openGallery();
  await assertAccessible();
  if (process.env.OVERLOOK_GALLERY_SCREENSHOT) await page.screenshot({ path: process.env.OVERLOOK_GALLERY_SCREENSHOT });
  await gallery.getByRole('button', { name: 'Notes', exact: true }).click();
  await page.getByLabel('Title').fill('Next reads');
  await page.getByLabel('Span two columns').check();
  await page.getByRole('textbox', { name: 'Note', exact: true }).fill('<script>literal text</script>\nLook up old radio manuals.');
  await page.getByRole('button', { name: 'Save', exact: true }).click();
  await page.getByRole('heading', { name: 'Next reads' }).waitFor();
  assert.equal(await page.locator('.card.wide').count(), 1);

  await page.route('**/api/feeds/*', (route) => route.fulfill({ json: { headlines: [
    { title: 'A new reading list', url: 'https://example.net/a' },
  ] } }));
  await addWidget('RSS or Atom feed');
  await page.getByText('Choose from an OPML file').click();
  await page.getByLabel('OPML file').setInputFiles({ name: 'tidings.opml', mimeType: 'application/xml', buffer: Buffer.from(
    '<opml version="2.0"><body><outline text="A group"><outline text="Radio news" xmlUrl="https://example.net/atom.xml"/><outline text="Other news" xmlUrl="https://example.net/other.xml"/></outline></body></opml>') });
  await page.getByLabel('Filter imported feeds').fill('adio');
  assert.equal(await page.getByRole('button', { name: 'Other news' }).count(), 0);
  await page.getByRole('button', { name: 'Radio news' }).click();
  assert.equal(await page.getByLabel('Feed address').inputValue(), 'https://example.net/atom.xml');
  await page.getByRole('button', { name: 'Save', exact: true }).click();
  await page.getByRole('link', { name: 'A new reading list' }).waitFor();

  const sg = { label: 'Singapore', latitude: 1.2897, longitude: 103.8501 };
  await page.route('**/api/places?*', (route) => {
    assert.equal(new URL(route.request().url()).searchParams.get('q'), 'Singapore');
    return route.fulfill({ json: [{...sg,timeZone:"Asia/Singapore"}] });
  });
  let forecastRequests = 0;
  let forecastStatus = 504;
  let forecastWarning;
  const forecastTime = '2026-12-01T22:30:00Z';
  await page.route('**/api/weather/*', (route) => {
    forecastRequests++;
    if (forecastStatus === 504) return route.fulfill({ status: 504, json: { error: 'Open-Meteo took too long to respond.' } });
    return route.fulfill({ json: {
      temperature: 27, code: 2, days: [{ date: '2026-12-01', low: 22, high: 30, code: 61, sunrise: '06:47', sunset: '17:08' }], updatedAt: forecastTime, warning: forecastWarning,
    } });
  });
  async function saveWidget(name) {
    await page.getByRole('button', { name: 'Save', exact: true }).click();
    const card = page.getByRole('article', { name, exact: true });
    await card.waitFor();
    return card;
  }
  async function enterPlace(group, place) {
    const form = page.getByRole('group', { name: group, exact: true });
    await form.getByLabel('Place name').fill(place.label);
    await form.getByLabel('Latitude').fill(String(place.latitude));
    await form.getByLabel('Longitude').fill(String(place.longitude));
  }
  await addWidget('Task list');
  await page.getByLabel('Task source', { exact: true }).selectOption('my-tasks');
  const externalTasks = await saveWidget('Task list');
  await externalTasks.getByText('Return library books', { exact: true }).waitFor();
  await writeFile(taskExport, JSON.stringify([{ description: 'Return library books', status: 'completed' }]), { mode: 0o600 });
  await externalTasks.getByRole('button', { name: 'Refresh tasks' }).click();
  await externalTasks.getByText('No pending tasks.', { exact: true }).waitFor();
  await addWidget('Weather');
  await page.getByLabel('City or postal code').fill('Singapore');
  await page.getByRole('button', { name: 'Find places' }).click();
  await page.getByRole('button', { name: 'Singapore', exact: true }).click();
  const weather = await saveWidget('Weather');
  const weatherStatus = weather.getByRole('status');
  await weatherStatus.getByText('Open-Meteo took too long to respond.').waitFor();
  forecastStatus = 200;
  await weather.getByRole('button', { name: 'Refresh weather' }).click();
  await weather.getByText('27°C', { exact: true }).waitFor();
  await weather.getByText('Rain', { exact: true }).waitFor();
  await weather.getByText('Sunrise 06:47', { exact: true }).waitFor();
  await weather.getByText('Sunset 17:08', { exact: true }).waitFor();
  const originalSize = page.viewportSize();
  for (const width of [320, originalSize.width]) {
    await page.setViewportSize({ ...originalSize, width });
    const layout = await weather.locator('.forecast li').first().evaluate(row => {
      const daylight = row.lastElementChild;
      const summaryBottom = Math.max(...Array.from(row.children).slice(0, -1).map(part => part.getBoundingClientRect().bottom));
      const lines = Array.from(daylight.children, part => {
        const range = document.createRange();
        range.selectNodeContents(part);
        return range.getClientRects().length;
      });
      return { separateRow: daylight.getBoundingClientRect().top >= summaryBottom, lines, overflows: row.scrollWidth > row.clientWidth };
    });
    assert.deepEqual(layout, { separateRow: true, lines: [1, 1], overflows: false }, `forecast at ${width}px`);
  }
  assert.equal(await weather.locator('[data-condition="partly-cloudy"][aria-hidden="true"]').count(), 1);
  assert.equal(await weather.locator('[data-condition="rain"][aria-hidden="true"]').count(), 1);
  forecastWarning = 'Open-Meteo returned HTTP 503 for the forecast.';
  await weather.getByRole('button', { name: 'Refresh weather' }).click();
  await weatherStatus.getByText(/Open-Meteo returned HTTP 503 for the forecast\. Showing the forecast retrieved/).waitFor();
  await weather.getByText('27°C', { exact: true }).waitFor();
  forecastWarning = undefined;
  forecastStatus = 504;
  await weather.getByRole('button', { name: 'Refresh weather' }).click();
  await weatherStatus.getByText(/Open-Meteo took too long to respond\. Showing the forecast retrieved/).waitFor();
  await weather.getByText('27°C', { exact: true }).waitFor();
  forecastStatus = 200;
  await weather.getByRole('button', { name: 'Refresh weather' }).click();
  await weatherStatus.getByText(/Showing the forecast retrieved/).waitFor({ state: 'hidden' });
  await addWidget('Weather');
  await page.getByLabel('Title', { exact: true }).fill('Helsinki weather');
  await enterPlace('Forecast location', { label: 'Helsinki', latitude: 60.17, longitude: 24.94 });
  await page.getByLabel('Temperature units').selectOption('fahrenheit');
  const helsinki = await saveWidget('Helsinki weather');
  await helsinki.getByText('Helsinki', { exact: true }).waitFor();
  await helsinki.getByText('27°F', { exact: true }).waitFor();
  await weather.getByText('Singapore', { exact: true }).waitFor();

  let mapContacts = 0;
  await page.route('https://www.openstreetmap.org/export/embed.html?*', (route) => {
    mapContacts++;
    assert.equal(new URL(route.request().url()).searchParams.get('marker'), '1.2897,103.8501');
    return route.fulfill({ contentType: 'text/html', body: '<title>Sample map preview</title>' });
  });
  await addWidget('Map');
  await enterPlace('Map location', sg);
  const map = await saveWidget('Map');
  assert.equal(mapContacts, 0);
  assert.equal(await map.locator('iframe').count(), 0);
  const mapRequest = page.waitForRequest('https://www.openstreetmap.org/export/embed.html?*');
  await map.getByRole('button', { name: 'Show map' }).click();
  await mapRequest;
  assert.equal(await map.locator('iframe').getAttribute('title'), 'Map of Singapore');
  await map.getByRole('button', { name: 'Hide map' }).click();
  assert.equal(await map.locator('iframe').count(), 0);

  await addWidget('Directions');
  await enterPlace('Start', sg);
  await enterPlace('Destination', { label: 'Botanic Gardens', latitude: 1.315, longitude: 103.816 });
  await page.getByLabel('Directions provider').selectOption('google');
  await page.getByLabel('Travel mode').selectOption('transit');
  const directions = await saveWidget('Directions');
  const trip = new URL(await directions.getByRole('link', { name: /Google Maps/ }).getAttribute('href'));
  assert.equal(trip.searchParams.get('origin'), '1.2897,103.8501');
  assert.equal(trip.searchParams.get('destination'), '1.315,103.816');
  assert.equal(trip.searchParams.get('travelmode'), 'transit');

  await addWidget('Comfyware apps');
  const apps = await saveWidget('Comfyware apps');
  await apps.getByRole('link', { name: 'Tidings' }).waitFor();
  await addWidget('Calendar');
  const calendar = await saveWidget('Calendar');
  await calendar.getByRole('table', { name: 'December 2026' }).waitFor();
  await calendar.getByRole('button', { name: 'Next month' }).click();
  await calendar.getByRole('table', { name: 'January 2027' }).waitFor();
  await addWidget('Countdown');
  await page.getByLabel('Target date').fill('2026-12-05');
  const countdown = await saveWidget('Countdown');
  await countdown.getByText('4 days', { exact: true }).waitFor();

  async function editProviders() {
    await page.getByRole('button', { name: 'Settings', exact: true }).click();
    await page.getByText('Connector providers', { exact: true }).click();
    assert.equal(await page.getByLabel('Connector account key', { exact: true }).inputValue(), 'owner');
  }
  await editProviders();
  await page.getByLabel('Weather provider', { exact: true }).selectOption('office-weather');
  await page.getByLabel('Place search provider', { exact: true }).selectOption('off');
  await page.getByLabel('Map provider', { exact: true }).selectOption('custom');
  const mapTemplate = 'https://maps.example.net/?lat={latitude}&lon={longitude}';
  await page.getByLabel('Map URL', { exact: true }).fill(mapTemplate);
  await page.getByLabel('Directions provider', { exact: true }).selectOption('custom');
  await page.getByLabel('Directions URL', { exact: true }).fill('https://routes.example.net/?a={origin}&b={destination}&travel={mode}');
  await page.getByRole('button', { name: 'Save', exact: true }).click();
  await weather.getByText('Weather by Office weather', { exact: true }).waitFor();
  await helsinki.getByText('27°F', { exact: true }).waitFor();
  assert.equal(await map.getByRole('link', { name: 'Open custom map' }).getAttribute('href'), 'https://maps.example.net/?lat=1.2897&lon=103.8501');
  await directions.getByRole('link', { name: 'Open directions in Google Maps' }).waitFor();
  await directions.getByRole('button', { name: 'Edit Directions' }).click();
  assert.equal(await page.getByRole('button', { name: 'Find places' }).count(), 0);
  await page.getByLabel('Directions provider', { exact: true }).selectOption('default');
  await saveWidget('Directions');
  const customDirections = new URL(await directions.getByRole('link', { name: 'Open custom directions' }).getAttribute('href'));
  assert.equal(customDirections.searchParams.get('a'), '1.2897,103.8501');
  assert.equal(customDirections.searchParams.get('b'), '1.315,103.816');
  assert.equal(customDirections.searchParams.get('travel'), 'transit');

  await editProviders();
  await page.getByLabel('Map provider', { exact: true }).selectOption('off');
  await page.getByLabel('Directions provider', { exact: true }).selectOption('off');
  await page.getByLabel('Weather provider', { exact: true }).selectOption('off');
  const requestsBeforeOff = forecastRequests;
  await page.getByRole('button', { name: 'Save', exact: true }).click();
  await map.getByText(/Maps are off/).waitFor();
  await directions.getByText(/Directions are off/).waitFor();
  await weather.getByText(/Choose an available weather provider/).waitFor();
  assert.equal(forecastRequests, requestsBeforeOff);
  await page.getByRole('button', { name: 'Reload feed' }).click();
  await page.getByRole('link', { name: 'A new reading list' }).waitFor();

  await page.reload();
  await page.getByRole('heading', { name: 'Reading', exact: true }).waitFor();
  await page.getByText('Look up old radio manuals.', { exact: false }).waitFor();
  assert.equal(await page.locator('.note').textContent(), '<script>literal text</script>\nLook up old radio manuals.');
  assert.equal(await page.locator('.note script').count(), 0);

  await page.getByRole('button', { name: 'Settings', exact: true }).click();
  await page.getByLabel('Theme').selectOption('dark');
  await page.getByLabel('Colors').selectOption('slate');
  assert.ok(await page.getByLabel('Search provider', { exact: true }).locator('option[value="bing"]').count());
  await page.getByLabel('Search provider', { exact: true }).selectOption('searxng');
  assert.ok(await page.getByLabel('Search address').isVisible());
  await page.getByLabel('Search provider', { exact: true }).selectOption('custom');
  await page.getByLabel('Search address').fill('https://search.example.net/?q={query}');
  await page.getByRole('button', { name: 'Save', exact: true }).click();
  await page.waitForFunction(() => document.documentElement.dataset.theme === 'dark');
  assert.equal(await page.locator('html').getAttribute('data-palette'), 'slate');
  await page.getByRole('button', { name: 'Settings', exact: true }).click();
  const exportEvent = page.waitForEvent('download');
  await page.getByRole('link', { name: 'Download backup' }).click();
  const download = await exportEvent;
  const backup = JSON.parse(await readFile(await download.path(), 'utf8'));
  assert.equal(backup.searchUrl, 'https://search.example.net/?q={query}');
  assert.equal(backup.palette, 'slate');
  assert.equal(backup.providers.mapUrl, mapTemplate);
  assert.equal(backup.pages.length, 2);
  const invalidBackup = { ...backup, schema: 99 };
  for (const [payload, accepted] of [[invalidBackup, false], [{ ...backup, theme: 'light' }, true]]) {
    page.once('dialog', (modal) => modal.accept());
    await page.locator('#dashboard-backup-file').setInputFiles({
      name: 'overlook.json', mimeType: 'application/json', buffer: Buffer.from(JSON.stringify(payload)),
    });
    if (!accepted) await page.getByRole('alert').filter({ hasText: 'unsupported dashboard schema' }).waitFor();
  }
  await page.waitForFunction(() => document.documentElement.dataset.theme === 'light');
  assert.equal(await page.getByRole('link', { name: 'Saved stories' }).getAttribute('href'), 'https://tidings.example.com/reader/?view=saved');
  assert.equal(await page.getByRole('link', { name: 'Imvault albums' }).getAttribute('href'), 'https://imvault.example.com/photo/albums');
  for (const app of [
    { id: 'tidings', name: 'Tidings', host: 'tidings.example.com', path: '/reader/', view: 'search' },
    { id: 'imvault', name: 'Imvault', host: 'imvault.example.com', path: '/photo/gallery', view: null },
  ]) {
    const target = `https://${app.host}/**`;
    await page.route(target, (route) => route.fulfill({ body: 'Application search result' }));
    await page.getByLabel('Search in', { exact: true }).selectOption(app.id);
    const terms = '日本 & q=photos # ?';
    await page.getByRole('searchbox', { name: `Search ${app.name}` }).fill(terms);
    const navigation = page.waitForURL(target);
    const request = page.waitForRequest(target);
    await page.getByRole('button', { name: 'Search', exact: true }).click();
    await navigation;
    const opening = await request;
    const result = new URL(opening.url());
    assert.equal(opening.method(), 'GET');
    assert.equal(opening.headers().authorization, undefined);
    assert.equal(result.pathname, app.path);
    assert.equal(result.searchParams.get('view'), app.view);
    assert.deepEqual(result.searchParams.getAll('q'), [terms]);
    assert.equal(result.hash, '');
    await openHome();
    await page.getByRole('heading', { name: 'Quick links' }).waitFor();
    assert.equal(await page.getByLabel('Search in', { exact: true }).inputValue(), 'web');
  }
  const search = page.waitForRequest('https://search.example.net/**');
  await page.route('https://search.example.net/**', (route) => route.fulfill({ body: 'Search result' }));
  await page.getByRole('searchbox', { name: 'Search the web' }).fill('radio & circuits');
  await page.getByRole('button', { name: 'Search', exact: true }).click();
  assert.equal(new URL((await search).url()).searchParams.get('q'), 'radio & circuits');
  await openHome();
  await page.getByRole('heading', { name: 'Quick links' }).waitFor();
  assert.deepEqual(await titles.allTextContents(), ['Checklist', 'Quick links', 'Clock', 'Notes']);
  await assertAccessible();
  if (process.env.OVERLOOK_SCREENSHOT) await page.screenshot({ path: process.env.OVERLOOK_SCREENSHOT });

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
  await openGallery();
  assert.equal(await gallery.locator('.widget-gallery').evaluate((list) => getComputedStyle(list).gridTemplateColumns.split(' ').length), 2);
  assert.equal(await gallery.locator('#editor-fields').evaluate((fields) => fields.scrollWidth <= fields.clientWidth), true);
  await gallery.getByRole('button', { name: 'Comfyware apps', exact: true }).scrollIntoViewIfNeeded();
  await gallery.getByRole('button', { name: 'Cancel', exact: true }).click();
  await page.evaluate(() => { document.documentElement.style.removeProperty('font-size'); });
  await page.getByRole('button', { name: 'Edit Quick links' }).click();
  await page.getByRole('button', { name: 'Add link', exact: true }).click();
  await page.getByLabel('Link name').last().fill('Radio notes');
  await page.getByLabel('Address', { exact: true }).last().fill('http://localhost:8000/notes');
  await page.getByRole('button', { name: 'Save', exact: true }).click();
  const link = page.getByRole('link', { name: 'Radio notes' });
  await link.waitFor();
  assert.equal(await link.getAttribute('href'), 'http://localhost:8000/notes');

  await page.getByRole('button', { name: 'Add page', exact: true }).click();
  await page.getByLabel('Page name', { exact: true }).fill('Daily');
  await page.getByRole('button', { name: 'Save', exact: true }).click();
  await page.getByRole('heading', { name: 'Daily', exact: true }).waitFor();

  await page.route('**/api/headlines/*', (route) => route.fulfill({ json: {
    headlines: [{ title: 'The new library opens', url: 'https://news.example.org/library', source: 'Local news' }],
    unavailable: ['Club news'],
  } }));
  await addWidget('Headlines');
  await page.getByLabel('Headlines to show').fill('7');
  await page.getByLabel('Feed name', { exact: true }).fill('Local news');
  await page.getByLabel('Address', { exact: true }).fill('https://news.example.org/feed');
  await page.getByText('Choose from an OPML file', { exact: true }).click();
  await page.getByLabel('OPML file').setInputFiles({
    name: 'tidings.opml', mimeType: 'text/xml',
    buffer: Buffer.from('<opml><body><outline text="Club news" xmlUrl="https://club.example.org/rss"/></body></opml>'),
  });
  await page.getByRole('button', { name: 'Club news', exact: true }).click();
  await page.getByRole('button', { name: 'Save', exact: true }).click();
  await page.getByRole('link', { name: 'The new library opens', exact: true }).waitFor();
  await page.getByText('Unavailable: Club news', { exact: true }).waitFor();

  await addWidget('Upcoming dates');
  await page.getByRole('button', { name: 'Add date', exact: true }).click();
  await page.getByLabel('Event name', { exact: true }).fill('Radio club anniversary');
  await page.getByLabel('Date', { exact: true }).fill('2098-12-27');
  await page.getByLabel('Repeat yearly', { exact: true }).check();
  await page.getByRole('button', { name: 'Save', exact: true }).click();
  await page.getByText('Radio club anniversary', { exact: true }).waitFor();
  await page.route('**/api/agenda/*', (route) => route.fulfill({json: {
    today: '2026-12-01', timeZone: 'UTC',
    events: [
      {date: '2026-12-01', label: 'Calendar appointment', startsAt: '2026-12-01T14:45:00Z', calendar: 'Personal calendar'},
      {date: '2026-12-27', label: 'Radio club anniversary', yearly: true},
    ],
  }}));
  await page.getByRole('button', { name: 'Edit Upcoming dates', exact: true }).click();
  await page.getByRole('checkbox', { name: 'Personal calendar', exact: true }).check();
  await page.getByRole('button', { name: 'Save', exact: true }).click();
  const connectedAgenda = page.getByRole('article', { name: 'Upcoming dates', exact: true });
  await connectedAgenda.getByText('Personal calendar', { exact: true }).waitFor();
  assert.equal(await connectedAgenda.locator('time[datetime="2026-12-01T14:45:00Z"]').innerText(), 'Today, 2:45 PM');
  const dashboardBackup = await (await context.request.get(origin + '/api/export')).text();
  assert.ok(dashboardBackup.includes(calendarChoices[0].id));
  assert.ok(!dashboardBackup.includes('private-browser-test'));

  await addWidget('Timer');
  await page.getByLabel('Duration in minutes', { exact: true }).fill('1');
  await page.getByRole('button', { name: 'Save', exact: true }).click();
  await page.getByRole('button', { name: 'Start timer', exact: true }).click();
  await page.getByRole('button', { name: 'Reset timer', exact: true }).waitFor();
  await page.reload();
  await page.getByRole('button', { name: 'Reset timer', exact: true }).waitFor();
  await page.clock.setFixedTime(new Date('2026-12-01T22:31:01Z'));
  await page.getByText('Timer finished', { exact: true }).waitFor();
  await page.getByRole('button', { name: 'Restart timer', exact: true }).click();
  await page.getByRole('button', { name: 'Reset timer', exact: true }).click();
  await page.getByRole('button', { name: 'Start timer', exact: true }).waitFor();

  const imageAddress = 'https://images.example.org/cover.png';
  const fixtureImage = await readFile(new URL('../../internal/dashboard/static/favicon-32.png', import.meta.url));
  let photoRequests = 0;
  await page.route(imageAddress, (route) => {
    photoRequests++;
    assert.equal(route.request().headers().referer, undefined);
    return route.fulfill({ contentType: 'image/png', body: fixtureImage });
  });
  await addWidget('Photo');
  await page.getByLabel('HTTPS image address').fill(imageAddress);
  await page.getByLabel('Photo description').fill('A fire lookout in winter');
  await page.getByLabel('Photo or album page (optional)').fill('https://imvault.example.com/photo/a/winter');
  await page.getByRole('button', { name: 'Save', exact: true }).click();
  await page.getByRole('button', { name: 'Show photo' }).waitFor();
  assert.equal(photoRequests, 0);
  await page.getByRole('button', { name: 'Show photo' }).click();
  await page.waitForFunction(() => document.querySelector('.widget-photo')?.naturalWidth > 0);
  assert.equal(photoRequests, 1);
  assert.equal(await page.getByRole('img', { name: 'A fire lookout in winter' }).count(), 1);
  assert.equal(await page.getByRole('link', { name: 'Open photo or album' }).getAttribute('href'), 'https://imvault.example.com/photo/a/winter');

  await page.route('**/api/tidings/*', (route) => route.fulfill({ json: {
    shelf: 'saved', url: 'https://tidings.example.com/reader/?view=saved', more: true,
    stories: [{ id: 25, title: 'A recipe for quiet Saturday mornings', source: 'The Radio Notebook',
      published: 1796164200, read: true, url: 'https://tidings.example.com/reader/story/25' }],
  } }));
  await addWidget('Tidings reading shelf');
  await page.getByLabel('Reading shelf', { exact: true }).selectOption('saved');
  await page.getByLabel('Stories to show').fill('3');
  await page.getByRole('button', { name: 'Save', exact: true }).click();
  const opening = page.getByRole('link', { name: 'A recipe for quiet Saturday mornings', exact: true });
  await opening.waitFor();
  assert.equal(await opening.getAttribute('href'), 'https://tidings.example.com/reader/story/25');
  const readingShelf = page.getByRole('list', { name: 'Saved stories from Tidings' });
  assert.match(await readingShelf.innerText(), /The Radio Notebook/);
  assert.equal(await readingShelf.getByText('Read', { exact: true }).count(), 1);
  await page.getByRole('link', { name: 'More saved stories in Tidings' }).waitFor();
  assert.equal((await page.content()).includes(readingToken), false);

  const savedDashboard = await (await page.request.get(`${origin}/api/dashboard`)).json();
  const daily = savedDashboard.pages.find(({ name }) => name === 'Daily');
  assert.deepEqual(daily.widgets.map(({ kind }) => kind), ['headlines', 'agenda', 'timer', 'photo', 'tidings']);
  assert.equal(daily.widgets[0].links.length, 2);
  assert.equal(daily.widgets[0].limit, 7);
  assert.equal(daily.widgets[1].events[0].yearly, true);
  assert.equal(daily.widgets[2].timer.endsAt ?? 0, 0);
  assert.equal(daily.widgets[4].shelf, 'saved');
  assert.equal(daily.widgets[4].limit, 3);
  assert.equal(JSON.stringify(savedDashboard).includes(readingToken), false);
  await assertMobileWidth();
  await assertAccessible();
  if (process.env.OVERLOOK_NEW_WIDGETS_SCREENSHOT) {
    await page.setViewportSize({ width: 1280, height: 860 });
    await page.screenshot({ path: process.env.OVERLOOK_NEW_WIDGETS_SCREENSHOT });
  }
  await page.getByRole('button', { name: 'Settings', exact: true }).click();
  const exportedLayout = await (await context.request.get(new URL(await page.getByRole('link', {name: 'Download page template'}).getAttribute('href'), origin).href)).text();
  assert.ok(exportedLayout.includes('"kind":"headlines"') && !exportedLayout.includes('https://news.example.org/feed'));
  await page.locator('#page-template-file').setInputFiles({
    name: 'overlook-page.json', mimeType: 'application/json', buffer: Buffer.from(exportedLayout),
  });
  await page.getByRole('heading', { name: 'Imported page', exact: true }).waitFor();
  assert.ok(await page.getByText('Choose Edit to set up this widget.').count() > 0);
  await page.getByRole('button', { name: 'Edit Headlines', exact: true }).click();
  assert.equal(await page.getByLabel('Address', { exact: true }).first().inputValue(), '');
  await page.getByRole('button', { name: 'Cancel', exact: true }).click();

  await editProviders();
  await page.getByLabel('Map provider', { exact: true }).selectOption('osm');
  await page.getByLabel('Place search provider', { exact: true }).selectOption('open-meteo');
  await page.getByRole('button', {name:'Save',exact:true}).click();
  await page.getByRole('dialog', {name:'Settings',exact:true}).waitFor({state:'hidden'});
  await page.getByRole('button', { name: 'Add page', exact: true }).click();
  await page.getByLabel('Page name').fill('Trip to Singapore');
  await page.getByLabel('Set a page location').check();
  await page.getByRole('group', {name:'Page location',exact:true}).getByLabel('City or postal code').fill('Singapore');
  await page.getByRole('button', {name:'Find places',exact:true}).click();
  await page.getByRole('button', {name:'Singapore',exact:true}).click();
  assert.equal(await page.getByLabel('Page time zone').inputValue(), 'Asia/Singapore');
  await page.getByRole('button', { name: 'Save', exact: true }).click();
  await page.getByRole('heading', { name: 'Trip to Singapore', exact: true }).waitFor();
  assert.equal(await page.locator('#page-context').innerText(), 'Singapore · Asia/Singapore');
  await addWidget('Clock');
  await saveWidget('Clock');
  assert.equal(await page.locator('[data-clock]').getAttribute('data-clock'), 'Asia/Singapore');
  await addWidget('Map');
  assert.equal(await page.getByLabel('Use page location (Singapore)').isChecked(), true);
  const tripMap = await saveWidget('Map');
  assert.match(await tripMap.getByRole('link', { name: 'OpenStreetMap' }).getAttribute('href'), /mlon=103\.8501/);
  const tripSettings = (await (await page.request.get(`${origin}/api/dashboard`)).json()).pages.find(({ name }) => name === 'Trip to Singapore');
  assert.equal(tripSettings.place.label, 'Singapore');
  assert.equal(tripSettings.timeZone, 'Asia/Singapore');
  assert.equal(tripSettings.widgets[1].usePagePlace, true);
  assert.equal(tripSettings.widgets[1].place, undefined);
  await page.reload();
  await page.getByRole('heading', { name: 'Trip to Singapore', exact: true }).waitFor();
  assert.equal(await page.locator('[data-clock]').getAttribute('data-clock'), 'Asia/Singapore');
  await page.locator('#edit-page').click();
  await page.getByLabel('Set a page location').uncheck();
  await page.getByRole('button', { name: 'Save', exact: true }).click();
  await page.getByText('Choose a location in Page settings.', { exact: true }).waitFor();
  await assertMobileWidth();
  await assertAccessible();

  // App health shows each configured app with a plain status. The server's
  // checks are covered by the Go tests, so the browser gets a fixed result.
  await page.route('**/api/app-health/*', (route) => route.fulfill({ json: { checkedAt: '2026-12-01T22:29:00Z', apps: [
    { id: 'tidings', name: 'Tidings', url: 'https://tidings.example.com/reader', up: true, responseMs: 18, version: '0.9.0' },
    { id: 'imvault', name: 'Imvault', url: 'https://imvault.example.com/photo', up: false, reason: 'No answer within 3 seconds.' },
  ] } }));
  await addWidget('App health');
  const health = await saveWidget('App health');
  await health.getByText('18 ms · Version 0.9.0', { exact: true }).waitFor();
  await health.getByText('No answer within 3 seconds.', { exact: true }).waitFor();
  assert.equal(await health.getByText('Down', { exact: true }).count(), 1);
  assert.equal(await health.getByRole('link', { name: 'Tidings', exact: true }).getAttribute('href'), 'https://tidings.example.com/reader');
  await health.getByText(/^Checked /).waitFor();
  await assertAccessible();

  // The Imvault widget draws Comfylib's collage from tiles Overlook serves. The
  // key checks and the tile proxy are covered by the Go tests, so the browser
  // gets fixed answers here.
  const tile = Buffer.from('iVBORw0KGgoAAAANSUhEUgAAAAIAAAACCAIAAAD91JpzAAAAEklEQVR4nGM4UWFzosKGAUIBACvOBfFN/kCrAAAAAElFTkSuQmCC', 'base64');
  let imvaultAlbumID = '';
  const tileRequests = [];
  await page.route('**/api/imvault/*/tiles/*', (route) => {
    tileRequests.push(new URL(route.request().url()).pathname);
    return route.fulfill({ status: 200, contentType: 'image/png', body: tile });
  });
  await page.route('**/api/imvault/*', (route) => {
    const id = new URL(route.request().url()).pathname.split('/').at(-1);
    const album = id === imvaultAlbumID;
    if (!album) return route.fulfill({ status: 404, json: { error: 'Connect Imvault in Settings to show your photos.' } });
    return route.fulfill({ json: { mode: 'album', title: 'Summer <b>trip</b>', count: 5, more: 1, url: 'https://imvault.example.com/photo/a/summer-2026',
      tiles: [0, 1, 2, 3].map((n) => `/api/imvault/${id}/tiles/${n}`) } });
  });
  await addWidget('Imvault photos');
  await page.getByLabel('Show', { exact: true }).selectOption('album');
  await page.getByLabel('Album', { exact: true }).fill('https://imvault.example.com/photo/a/Summer-2026?view=grid');
  await page.getByLabel('Title').fill('Summer');
  const imvaultSaved = page.waitForResponse((response) => response.url() === `${origin}/api/dashboard` && response.request().method() === 'PUT');
  await page.getByRole('button', { name: 'Save', exact: true }).click();
  assert.equal((await imvaultSaved).status(), 200);
  const storedAlbum = (await (await page.request.get(`${origin}/api/dashboard`)).json()).pages.flatMap(({ widgets }) => widgets).find(({ kind }) => kind === 'imvault');
  assert.equal(storedAlbum.mode, 'album');
  assert.equal(storedAlbum.album, 'summer-2026');
  imvaultAlbumID = storedAlbum.id;
  await page.reload();
  const albumCard = page.getByRole('article', { name: 'Summer', exact: true });
  const albumLink = albumCard.getByRole('link', { name: 'Summer <b>trip</b> · 5 photos', exact: true });
  await albumLink.waitFor();
  assert.equal(await albumLink.getAttribute('href'), 'https://imvault.example.com/photo/a/summer-2026');
  await page.keyboard.press('Alt+Shift+d');
  await dayView.waitFor();
  await dayView.getByText('Calendar appointment', {exact:true}).waitFor();
  await page.waitForFunction(() => !document.querySelector('#day-progress').textContent.includes('Loading'));
  assert.equal(await dayView.getByText('Radio club anniversary', {exact:true}).count(),1);
  if (process.env.OVERLOOK_DAY_SCREENSHOT) await page.screenshot({path: process.env.OVERLOOK_DAY_SCREENSHOT});
  await dayView.getByRole('button',{name:'Catch up'}).click();
  await dayView.getByRole('link',{name:'A recipe for quiet Saturday mornings'}).waitFor();
  await dayView.getByRole('link',{name:'Summer <b>trip</b> · 5 photos'}).waitFor();
  await dayFind.fill('summer');
  assert.equal(await dayView.locator('b').count(),0);
  await page.setViewportSize({width:320,height:850});
  assert.equal(await dayView.evaluate(el => el.scrollWidth <= el.clientWidth),true);
  await page.setViewportSize({width:1440,height:900});
  await assertAccessible();
  await dayView.getByRole('button',{name:'Close'}).click();
  const collage = albumCard.locator('.comfy-collage');
  assert.equal(await collage.getAttribute('data-tiles'), '4');
  assert.equal(await collage.getAttribute('aria-hidden'), 'true');
  assert.equal(await collage.locator('.comfy-collage-more').textContent(), '+1');
  assert.equal(await albumCard.locator('b').count(), 0);
  await page.waitForFunction((id) => [...document.querySelectorAll(`img[src^="/api/imvault/${id}/tiles/"]`)].every((img) => img.complete && img.naturalWidth === 2), imvaultAlbumID);
  assert.equal(new Set(tileRequests).size, 4);
  await addWidget('Imvault photos');
  assert.equal(await page.getByLabel('Album', { exact: true }).isVisible(), false);
  const memories = await saveWidget('Imvault photos');
  await memories.getByText('Connect Imvault in Settings to show your photos.', { exact: true }).waitFor();
  assert.equal(await memories.getByRole('link', { name: 'Imvault settings', exact: true }).getAttribute('href'), '/settings/imvault');
  await assertAccessible();
  await page.getByRole('button', { name: 'Settings', exact: true }).click();
  assert.equal(await page.getByRole('link', { name: 'Your apps', exact: true }).getAttribute('href'), '/settings/apps');
  await page.keyboard.press('Escape');
  await page.goto(`${origin}/settings/imvault`);
  await page.getByRole('heading', { name: 'Imvault connection', exact: true }).waitFor();
  assert.equal(await page.getByRole('link', { name: 'API keys', exact: true }).getAttribute('href'), 'https://imvault.example.com/photo/settings/api-keys');
  await page.getByLabel('Imvault API key').fill('imv_not_a_real_key');
  await page.getByRole('button', { name: 'Connect Imvault', exact: true }).click();
  await page.getByText(/is not an Imvault API key/).waitFor();
  assert.equal(await page.getByLabel('Imvault API key').inputValue(), '');
  await assertAccessible();
  await openHome();
  await page.getByRole('button', { name: 'Settings', exact: true }).waitFor();

  // The Folkweave and Songstead widgets draw what Overlook's routes return.
  // Key checks, the photo proxy and the contracts are covered by the Go
  // tests, so the browser gets fixed answers here.
  let folkweaveID = '';
  await page.route('**/api/folkweave/*/photos/*', (route) => route.fulfill({ status: 200, contentType: 'image/png', body: tile }));
  await page.route('**/api/folkweave/*', (route) => {
    const id = new URL(route.request().url()).pathname.split('/').at(-1);
    if (id !== folkweaveID) return route.fulfill({ status: 503, json: { error: 'Folkweave no longer accepts your key. It may have been revoked. Connect a new read-only key in Settings.' } });
    return route.fulfill({ json: { group: 'The Test Folks', url: 'https://people.example.com/', posts: [
      { url: 'https://people.example.com/posts/42', kind: 'post', author: 'Alice <i>A</i>', username: 'alice', createdAt: '2026-12-09T18:00:00Z',
        text: 'Summer at the lake', photos: 2, clips: 0, replies: 4, event: { title: 'Picnic', startsAt: '2026-12-12T12:00:00Z' },
        photo: { alt: 'The jetty', width: 1920, height: 1280, thumbnail: `/api/folkweave/${id}/photos/0` } },
      { url: 'https://people.example.com/posts/41', kind: 'repost', author: 'Sam', username: 'sam', createdAt: '2026-12-08T09:30:00Z',
        text: '', photos: 0, clips: 1, replies: 0, poll: true, repostOf: 'Bob' },
    ] } });
  });
  await page.route('**/api/songstead/*', (route) => route.fulfill({ json: { total: 7, url: 'https://music.example.com/queue', items: [
    { position: 1, title: 'Hoppípolla', artist: 'Sigur Rós', service: 'youtube', serviceName: 'YouTube', link: 'https://www.youtube.com/watch?v=1', status: 'saved', statusName: 'Listen later' },
    { position: 2, title: 'Teardrop', service: 'other', serviceName: 'music.example.org', link: 'https://music.example.org/t', status: 'revisit', statusName: 'Listen again' },
  ] } }));
  await addWidget('Folkweave timeline');
  assert.equal(await page.getByLabel('Posts to show').inputValue(), '5');
  await page.getByLabel('Title').fill('Family');
  const folkweaveSaved = page.waitForResponse((response) => response.url() === `${origin}/api/dashboard` && response.request().method() === 'PUT');
  await page.getByRole('button', { name: 'Save', exact: true }).click();
  assert.equal((await folkweaveSaved).status(), 200);
  const storedTimeline = (await (await page.request.get(`${origin}/api/dashboard`)).json()).pages.flatMap(({ widgets }) => widgets).find(({ kind }) => kind === 'folkweave');
  assert.equal(storedTimeline.limit, 5);
  folkweaveID = storedTimeline.id;
  await page.reload();
  const family = page.getByRole('article', { name: 'Family', exact: true });
  await family.getByRole('link', { name: 'Summer at the lake', exact: true }).waitFor();
  assert.equal(await family.getByRole('link', { name: 'Summer at the lake', exact: true }).getAttribute('href'), 'https://people.example.com/posts/42');
  await family.getByText('Alice <i>A</i>', { exact: true }).waitFor();
  assert.equal(await family.locator('i').count(), 0);
  await family.getByText('Sam reposted Bob', { exact: true }).waitFor();
  await family.getByRole('link', { name: 'Open the post', exact: true }).waitFor();
  await family.getByText('1 more photo', { exact: true }).waitFor();
  await family.getByText('Poll', { exact: true }).waitFor();
  assert.equal(await family.getByRole('img', { name: 'The jetty' }).getAttribute('src'), `/api/folkweave/${folkweaveID}/photos/0`);
  assert.equal(await family.getByRole('link', { name: 'Open The Test Folks', exact: true }).getAttribute('href'), 'https://people.example.com/');
  await addWidget('Folkweave timeline');
  const revoked = await saveWidget('Folkweave timeline');
  await revoked.getByText(/no longer accepts your key/).waitFor();
  assert.equal(await revoked.getByRole('link', { name: 'Folkweave settings', exact: true }).getAttribute('href'), '/settings/folkweave');
  await addWidget('Songstead queue');
  const queueCard = await saveWidget('Songstead queue');
  await queueCard.getByRole('link', { name: 'Hoppípolla', exact: true }).waitFor();
  await queueCard.getByText('Listen again', { exact: true }).waitFor();
  assert.equal(await queueCard.getByText('Listen later', { exact: true }).count(), 0);
  assert.equal(await queueCard.getByRole('link', { name: '5 more in your queue', exact: true }).getAttribute('href'), 'https://music.example.com/queue');
  let personal = false;
  await page.route('**/api/witmoot/*', (route) => personal
    ? route.fulfill({ status: 503, json: { error: 'This Witmoot is in Personal mode, so only its owners can read it. Overlook can show your unread replies once an owner turns Personal mode off.' } })
    : route.fulfill({ json: { conversations: 6, replies: 11, mentions: 1, unreadUrl: 'https://forum.example.com/recent/unread',
      mentionsUrl: 'https://forum.example.com/recent/mentions',
      threads: [{ title: 'Sunday <b>lunch</b>', board: 'The kitchen table', unread: 4, url: 'https://forum.example.com/topics/12?page=2#post-310' }],
      mentioned: [{ title: 'Garden plans', board: 'Outdoors', author: 'sam', createdAt: '2026-12-09T18:04:00Z', url: 'https://forum.example.com/topics/15#post-311' }] } }));
  await addWidget('Witmoot unread');
  assert.equal(await page.getByLabel('Conversations to show').inputValue(), '5');
  const forum = await saveWidget('Witmoot unread');
  await forum.getByText('11 unread replies in 6 conversations, 1 mention', { exact: true }).waitFor();
  assert.equal(await forum.getByRole('link', { name: 'Sunday <b>lunch</b>', exact: true }).getAttribute('href'), 'https://forum.example.com/topics/12?page=2#post-310');
  assert.equal(await forum.locator('b').count(), 0);
  await forum.getByText('4 new', { exact: true }).waitFor();
  assert.equal(await forum.getByRole('link', { name: 'sam mentioned you in Garden plans', exact: true }).getAttribute('href'), 'https://forum.example.com/topics/15#post-311');
  assert.equal(await forum.getByRole('link', { name: '5 more in Unread replies', exact: true }).getAttribute('href'), 'https://forum.example.com/recent/unread');
  personal = true;
  await forum.getByRole('button', { name: 'Refresh', exact: true }).click();
  await forum.getByText(/in Personal mode/).waitFor();
  assert.equal(await forum.getByRole('link', { name: 'Witmoot settings', exact: true }).getAttribute('href'), '/settings/witmoot');
  assert.equal(await forum.locator('.hub-summary').isHidden(), true);
  await assertAccessible();
  for (const width of [320, 1280]) {
    await page.setViewportSize({ width, height: 900 });
    assert.equal(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth), true, `the dashboard overflows at ${width} pixels`);
  }
  await page.setViewportSize({ width: 1440, height: 900 });
  await page.getByRole('button', { name: 'Settings', exact: true }).click();
  assert.equal(await page.getByRole('link', { name: 'Your apps', exact: true }).getAttribute('href'), '/settings/apps');
  await page.keyboard.press('Escape');
  for (const [app, name, keys, prefix] of [['folkweave', 'Folkweave', 'https://people.example.com/account/api-keys', 'fwk'],
    ['songstead', 'Songstead', 'https://music.example.com/account', 'sgs'],
    ['witmoot', 'Witmoot', 'https://forum.example.com/account', 'wit']]) {
    await page.goto(`${origin}/settings/${app}`);
    await page.getByRole('heading', { name: `${name} connection`, exact: true }).waitFor();
    assert.equal(await page.getByRole('link', { name: 'API keys', exact: true }).getAttribute('href'), keys);
    await page.getByLabel(`${name} API key`).fill(`${prefix}_not_a_real_key`);
    await page.getByRole('button', { name: `Connect ${name}`, exact: true }).click();
    await page.getByText(`That is not a ${name} API key`, { exact: false }).waitFor();
    assert.equal(await page.getByLabel(`${name} API key`).inputValue(), '');
    await assertAccessible();
  }
  await openHome();
  await page.getByRole('button', { name: 'Settings', exact: true }).waitFor();

  // The owner turns on the shared household page and both accounts edit it.
  await page.getByRole('button', { name: 'Settings', exact: true }).click();
  await page.getByLabel('Show a shared page to everyone signed in').check();
  await page.getByLabel('Shared page name').fill('Fridge door');
  await page.getByRole('button', { name: 'Save', exact: true }).click();
  await page.getByRole('link', { name: 'Fridge door Shared', exact: true }).click();
  await page.getByRole('heading', { name: 'Fridge door', exact: true, level: 1 }).waitFor();
  await page.getByText('Shared with everyone signed in', { exact: true }).waitFor();
  await openGallery();
  for (const name of ['Tidings reading shelf', 'Task list', 'Imvault photos', 'Folkweave timeline', 'Songstead queue', 'Witmoot unread']) {
    assert.equal(await gallery.getByRole('button', { name, exact: true }).count(), 0, `${name} is offered on the shared page`);
  }
  await gallery.getByRole('button', { name: 'Checklist', exact: true }).click();
  await page.getByLabel('Title').fill('Shopping');
  await page.getByLabel('Items').fill('Milk\n<img src=x onerror=alert(1)>');
  const sharedList = await saveWidget('Shopping');
  await sharedList.getByText('<img src=x onerror=alert(1)>', { exact: true }).waitFor();
  assert.equal(await sharedList.locator('img').count(), 0);
  await sharedList.getByText(/^Changed by owner, /).waitFor();
  await assertAccessible();
  // Widths on the shared page save with its layout.
  await page.getByRole('button', { name: 'Arrange', exact: true }).click();
  await page.getByRole('button', { name: 'Show Shopping wide' }).click();
  const sharedLayoutSaved = page.waitForResponse((response) => response.url() === `${origin}/api/shared-page/layout`);
  await page.getByRole('button', { name: 'Save arrangement', exact: true }).click();
  assert.equal((await sharedLayoutSaved).status(), 200);
  assert.equal((await (await page.request.get(`${origin}/api/shared-page`)).json()).page.widgets[0].wide, true);
  await page.getByRole('button', { name: 'Arrange', exact: true }).waitFor();
  assert.equal(await sharedList.evaluate((card) => card.classList.contains('wide')), true);
  const householdContext = await browser.newContext({ locale: 'en-US', timezoneId: 'UTC' });
  const housemate = await householdContext.newPage();
  housemate.setDefaultTimeout(8000);
  housemate.on('pageerror', (error) => errors.push(error.message));
  await housemate.goto(origin);
  await housemate.getByLabel('Username').fill('guest');
  await housemate.getByLabel('Password').fill(passwords.guest);
  await housemate.getByRole('button', { name: 'Sign in' }).click();
  await housemate.getByRole('link', { name: 'Fridge door Shared', exact: true }).click();
  const theirList = housemate.getByRole('article', { name: 'Shopping', exact: true });
  await theirList.getByText(/^Changed by owner, /).waitFor();
  const sharedSave = (target) => target.waitForResponse((response) => response.url().startsWith(`${origin}/api/shared-page/widgets/`) &&
    response.request().method() === 'PUT');
  let saved = sharedSave(page);
  await page.locator('#open-day').click();
  await dayView.getByText('Quick add').click();
  await dayView.getByLabel('Save to').selectOption({label:'Shared · Fridge door · Shopping'});
  await dayView.getByText('Everyone signed in will see this addition.').waitFor();
  await dayView.getByRole('checkbox', { name: 'Milk', exact: true }).check();
  assert.equal((await saved).status(), 200);
  await dayView.getByText(/Completed ·/).waitFor();
  await page.keyboard.press('Escape');
  saved = sharedSave(housemate);
  await theirList.getByRole('checkbox', { name: '<img src=x onerror=alert(1)>', exact: true }).check();
  assert.equal((await saved).status(), 409);
  await housemate.getByText('Someone else changed this widget first. Reload to see their change, then try again.', { exact: true }).waitFor();
  assert.equal(await theirList.getByRole('checkbox', { name: 'Milk', exact: true }).isChecked(), true);
  assert.equal(await theirList.getByRole('checkbox', { name: '<img src=x onerror=alert(1)>', exact: true }).isChecked(), false);
  saved = sharedSave(housemate);
  await theirList.getByRole('checkbox', { name: '<img src=x onerror=alert(1)>', exact: true }).check();
  assert.equal((await saved).status(), 200);
  await theirList.getByText(/^Changed by guest, /).waitFor();
  assert.equal(await housemate.getByRole('button', { name: 'Settings', exact: true }).isEnabled(), true);
  await householdContext.close();
  await page.reload();
  await page.getByRole('article', { name: 'Shopping', exact: true }).getByText(/^Changed by guest, /).waitFor();
  await page.getByRole('button', { name: 'Settings', exact: true }).click();
  await page.getByLabel('Show a shared page to everyone signed in').uncheck();
  const turnedOff = page.waitForResponse((response) => response.url() === `${origin}/api/shared-page/settings`);
  await page.getByRole('button', { name: 'Save', exact: true }).click();
  assert.equal((await turnedOff).status(), 200);
  await page.getByRole('heading', { name: 'Fridge door', exact: true, level: 1 }).waitFor({ state: 'detached' });
  assert.equal(await page.getByRole('link', { name: 'Fridge door Shared', exact: true }).count(), 0);
  const keptShared = await (await page.request.get(`${origin}/api/shared-page`)).json();
  assert.equal(keptShared.enabled, false);
  assert.equal(keptShared.name, 'Fridge door');

  await page.locator('summary').filter({ hasText: 'owner' }).click();
  await page.getByRole('button', { name: 'Sign out' }).click();
  const anonymous = await page.request.get(`${origin}/api/dashboard`);
  assert.equal(anonymous.status(), 401);
  await signIn('guest');
  assert.equal(await page.getByRole('link', { name: 'Reading' }).count(), 0);
  assert.equal(await page.getByRole('link', { name: 'Daily' }).count(), 0);
  assert.equal(await page.getByRole('link', { name: 'Radio notes' }).count(), 0);
  assert.equal(await page.getByRole('link', { name: 'Fridge door Shared', exact: true }).count(), 0);
  const guestShared = await (await page.request.get(`${origin}/api/shared-page`)).json();
  assert.equal(guestShared.admin, false);
  assert.equal(guestShared.page, undefined);
  await openGallery();
  // Every member can connect Tidings, so the widget is offered; the owner's connection is not theirs.
  assert.equal(await gallery.getByRole('button', { name: 'Tidings reading shelf', exact: true }).count(), 1);
  const guestApps = await (await page.request.get(`${origin}/api/apps`)).json();
  assert.equal(guestApps.apps.find(({ id }) => id === 'tidings').state, 'ready');
  await gallery.getByRole('button', { name: 'Cancel', exact: true }).click();
  assert.equal(await readFile(legacyDashboardPath, 'utf8'), legacyDashboard);
  assert.equal(await page.locator('html').getAttribute('data-palette'), 'sage');
  assert.deepEqual(errors, []);
  console.log('Overlook browser and accessibility checks passed.');
} finally {
  await browser?.close();
  if (server.exitCode === null && server.signalCode === null) {
    const exited = once(server, 'exit');
    server.kill();
    await exited;
  }
  await rm(data, { recursive: true, force: true });
}
