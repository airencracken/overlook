// SPDX-License-Identifier: AGPL-3.0-or-later

import { element, input } from './dom.js';
import { upcoming } from './day.js';
import { caption, collage } from './imvault.js';
import { folkweavePost, queueSong, unreadSummary, unreadThread } from './hubs.js';
import { headline } from './tidings.js';
import { forYouApps, forYouCard, forYouItems, repliesBeyond, unsentStories } from './for-you.js';
import { weatherSummary } from './place-widgets.js';

// Today gathers what is waiting in the connected apps and on every page. A
// section with nothing in it is left out.

export const appNames = { tidings: 'Tidings', imvault: 'Imvault', witmoot: 'Witmoot', folkweave: 'Folkweave', songstead: 'Songstead' };
const taskLimit = 8;
const postAge = 7 * 24 * 60 * 60 * 1000;
const loadWait = 1500;

const external = (href, text) => element('a', { href, rel: 'noreferrer' }, text);
const footer = (link) => element('div', { class: 'connector-actions' }, link);

// isNew reports whether something from the given time arrived after the last
// visit. Nothing is new on a first visit, when everything would be.
export function isNew(milliseconds, since) {
  return since > 0 && Number.isFinite(milliseconds) && milliseconds > since * 1000;
}

function marked(item, milliseconds, since) {
  if (isNew(milliseconds, since)) item.prepend(element('span', { class: 'new-label' }, 'New'));
  return item;
}

function list(label, items) {
  return element('ul', { class: 'headlines hub-list', 'aria-label': label }, ...items);
}

// Each builder returns the parts of one app's card, or null when it has
// nothing to show.
const builders = {
  witmoot(data) {
    if (!data.threads.length && !data.conversations) return null;
    return ['Replies waiting', element('p', { class: 'hub-summary' }, unreadSummary(data)),
      data.threads.length ? list('Unread replies', data.threads.map(unreadThread)) : '',
      footer(external(data.unreadUrl, 'Open Unread replies'))];
  },
  tidings(data, since) {
    if (!data.stories.length) return null;
    return ['Unread stories', list('Unread stories', data.stories.map((story) => marked(headline(story, 'unread'), story.published * 1000, since))),
      footer(external(data.url, data.more ? 'More unread stories in Tidings' : 'Open Unread in Tidings'))];
  },
  imvault(data) {
    if (data.off || !data.count) return null;
    return ['On this day', element('a', { class: 'imvault-cover comfy-collage-host', href: data.url, rel: 'noreferrer' },
      collage(data), element('span', { class: 'imvault-caption' }, caption(data)))];
  },
  folkweave(data, since, now) {
    const posts = data.posts.filter((post) => now - Date.parse(post.createdAt) < postAge);
    if (!posts.length) return null;
    return [`New in ${data.group}`, list('Group posts', posts.map((post) => marked(folkweavePost(post), post.mine ? NaN : Date.parse(post.createdAt), since))),
      footer(external(data.url, `Open ${data.group}`))];
  },
  songstead(data) {
    if (!data.items.length) return null;
    const more = data.total - data.items.length;
    return ['Songs in your queue', list('Listening queue', data.items.map(queueSong)),
      footer(external(data.url, more > 0 ? `${more} more in your queue` : 'Open your queue'))];
  },
};

// openTasks lists what is left to do: open checklist items, then tasks from
// task lists that are due by today.
export function openTasks(entries, today) {
  const tasks = [];
  for (const { page, widget } of entries) {
    if (widget.kind === 'tasks') {
      (widget.tasks ?? []).forEach((task, index) => { if (!task.done) tasks.push({ page, widget, index, text: task.text }); });
    }
  }
  for (const { page, widget, data } of entries) {
    if (widget.kind !== 'task-list' || !Array.isArray(data)) continue;
    for (const task of data) {
      const due = task.due?.slice(0, 10);
      if (due && due <= today) tasks.push({ page, widget, text: task.text, due: due < today ? `Was due ${due}` : 'Due today' });
    }
  }
  return tasks;
}

// firstWeather picks the forecast Today shows: the first one on the viewer's
// own pages, then the shared page's.
export function firstWeather(entries) {
  return entries.find(({ widget }) => widget.kind === 'weather' && !widget.needsSetup);
}

function dateIn(now) {
  const pad = (value) => String(value).padStart(2, '0');
  return `${now.getFullYear()}-${pad(now.getMonth() + 1)}-${pad(now.getDate())}`;
}

const endpoints = { agenda: 'agenda', 'task-list': 'tasks' };

async function read(path, options = {}) {
  const response = await fetch(path, { cache: 'no-store', ...options });
  const data = await response.json();
  if (!response.ok) throw new Error(typeof data.error === 'string' ? data.error : 'The request failed.');
  return data;
}

// todayView keeps Today's data and draws it as cards. pages() returns the
// viewer's pages, save changes one widget, and changed runs when the cards
// should be drawn again.
export function todayView({ pages, save, openDay, changed }) {
  let apps = null;
  let since = 0;
  const appData = {};
  const forYou = {};
  const forYouShown = {};
  const widgetData = new Map();
  let weather = null;
  let loadedAt = 0;
  let loading = null;
  let ready = false;
  const drawn = new Map();

  const entries = () => pages().flatMap((page) => (page.widgets ?? []).map((widget) => ({
    page, widget, data: widgetData.get(widget.id),
  })));

  async function loadApp(id) {
    try {
      appData[id] = { data: await read(`/api/${id}/.today`) };
    } catch (error) {
      // Keep what was shown when a later refresh fails.
      if (!appData[id]?.data) appData[id] = { error: error.message };
    }
  }

  async function loadForYou(id) {
    try {
      forYou[id] = { data: await read(`/api/for-you/${id}`) };
    } catch {
      // Keep what was shown when a later refresh fails.
      if (!forYou[id]?.data) forYou[id] = { failed: true };
    }
  }

  async function loadWidget({ widget }) {
    try {
      widgetData.set(widget.id, await read(`/api/${endpoints[widget.kind]}/${encodeURIComponent(widget.id)}`));
    } catch {
      // The widget on its own page says what went wrong.
    }
  }

  async function loadWeather(entry) {
    try {
      weather = { widget: entry.widget, data: await read(`/api/weather/${encodeURIComponent(entry.widget.id)}`) };
    } catch {
      weather = weather?.widget.id === entry.widget.id ? weather : null;
    }
  }

  async function loadApps(visit) {
    const [states, visited] = await Promise.all([
      read('/api/apps').catch(() => null),
      visit ? read('/api/today/visit', { method: 'POST', headers: { 'X-Dashboard-Request': '1' } }).catch(() => null) : null,
    ]);
    if (visited) since = visited.since;
    if (!states) return;
    apps = states;
    const connected = apps.apps.filter(({ state }) => state === 'connected').map(({ id }) => id);
    for (const kept of [appData, forYou]) for (const id of Object.keys(kept)) if (!connected.includes(id)) delete kept[id];
    await Promise.all([...connected.map((id) => loadApp(id).then(show)),
      ...connected.filter((id) => forYouApps.includes(id)).map((id) => loadForYou(id).then(show))]);
  }

  function show() {
    if (ready) changed();
  }

  // load fetches everything again. visit says the viewer has just arrived,
  // rather than left the page open.
  function load({ visit = false } = {}) {
    if (loading) return loading;
    const current = entries().filter(({ widget }) => !widget.needsSetup);
    const forecast = firstWeather(current);
    if (!forecast) weather = null;
    const all = Promise.all([
      loadApps(visit),
      ...current.filter(({ widget }) => endpoints[widget.kind]).map((entry) => loadWidget(entry).then(show)),
      forecast ? loadWeather(forecast).then(show) : null,
    ]);
    // Wait a moment before the first drawing, so cards appear together
    // rather than push one another down.
    if (!ready) setTimeout(() => { if (!ready) { ready = true; changed(); } }, loadWait);
    loading = all.finally(() => {
      loading = null;
      loadedAt = Date.now();
      ready = true;
      changed();
    });
    return loading;
  }

  // card draws one section, or returns the node drawn before when nothing in
  // it changed, which keeps focus and scrolling where they were.
  function card(id, source, build) {
    const signature = JSON.stringify(source);
    const old = drawn.get(id);
    if (old?.signature === signature) return old.node;
    const parts = build();
    let node = null;
    if (parts) {
      const [title, ...body] = parts;
      const heading = `today-${id}`;
      node = element('article', { class: 'card today-card', 'data-id': `.today-${id}`, 'aria-labelledby': heading },
        element('div', { class: 'card-heading' }, element('h2', { id: heading }, title)),
        element('div', { class: 'card-body' }, ...body));
    }
    drawn.set(id, { signature, node });
    return node;
  }

  function connectCard() {
    if (!apps) return null;
    if (!apps.signedIn) {
      return card('connect', 'signed-out', () => ['Bring in your apps',
        element('p', {}, 'Turn on sign-in and Overlook can show your unread stories, replies, photos and more here.'),
        footer(element('a', { href: '/settings/apps' }, 'How to turn on sign-in'))]);
    }
    const ready = apps.apps.filter(({ state }) => state === 'ready');
    const connected = apps.apps.some(({ state }) => state === 'connected');
    const again = apps.apps.filter(({ id }) => forYou[id]?.data?.reconnect);
    if (!ready.length && !again.length && (connected || !apps.admin)) return null;
    return card('connect', [ready, connected, again], () => {
      const app = ({ name }, reads) => element('li', {}, element('strong', {}, name), element('div', { class: 'tidings-story-meta' }, reads));
      if (again.length) {
        const href = `/settings/apps?${new URLSearchParams({ again: again.map(({ id }) => id).join(' ') })}`;
        return ['More to connect', element('ul', { class: 'headlines' },
          ...again.map((one) => app(one, 'Connect again to see here what people send you')), ...ready.map((one) => app(one, one.reads))),
        footer(element('a', { class: 'button primary', href }, 'Connect your apps'))];
      }
      const link = element('a', { class: 'button primary', href: '/settings/apps' }, ready.length ? 'Connect your apps' : 'Add your apps');
      if (!ready.length) {
        return ['Bring in your apps', element('p', {}, 'Add your Tidings, Imvault, Witmoot, Folkweave or Songstead to see what is new in it here.'), footer(link)];
      }
      return [connected ? 'More to connect' : 'Connect your apps',
        element('ul', { class: 'headlines' }, ...ready.map((one) => app(one, one.reads))), footer(link)];
    });
  }

  function taskCard(all, today) {
    const tasks = openTasks(all, today);
    if (!tasks.length) return null;
    const shown = tasks.slice(0, taskLimit);
    return card('tasks', [tasks.length, shown.map(({ page, widget, index, text, due }) => [page.id, page.name, widget.id, index, text, due])], () => {
      const items = shown.map(({ page, widget, index, text, due }) => {
        const meta = element('div', { class: 'tidings-story-meta' }, ...[due, widget.title].filter(Boolean).map((part) => element('span', {}, part)));
        if (index === undefined) return element('li', {}, element('span', {}, text), meta);
        const check = input({ type: 'checkbox' });
        // A disabled box would lose keyboard focus, so a flag stops a second press.
        let busy = false;
        check.addEventListener('change', async () => {
          if (busy) { check.checked = true; return; }
          busy = true;
          const saved = await save({ page, widget }, (next) => {
            // Another window may have changed the list meanwhile.
            const task = next.tasks?.[index];
            if (task?.text !== text) throw new Error('This checklist changed. Try again.');
            task.done = true;
          });
          busy = false;
          if (!saved) check.checked = false;
        });
        return element('li', {}, element('label', { class: 'today-task' }, check, element('span', {}, text)), meta);
      });
      const parts = ['To do', element('ul', { class: 'headlines', 'aria-label': 'Open tasks' }, ...items)];
      if (tasks.length > shown.length) {
        const more = element('button', { class: 'button quiet', type: 'button' }, `${tasks.length - shown.length} more in Day view`);
        more.addEventListener('click', openDay);
        parts.push(more);
      }
      return parts;
    });
  }

  function dateCard(all, now) {
    const dates = upcoming(all, now).filter(({ remaining }) => remaining <= 1);
    if (!dates.length) return null;
    return card('dates', dates.map(({ event, label }) => [event.label, event.calendar, label]), () => ['Dates',
      element('ul', { class: 'headlines', 'aria-label': 'Today and tomorrow' }, ...dates.map(({ event, label }) => element('li', {},
        element('span', {}, event.label),
        element('div', { class: 'tidings-story-meta' }, ...[label, event.calendar].filter(Boolean).map((part) => element('span', {}, part))))))]);
  }

  function appCard(id, now) {
    const loaded = appData[id];
    if (!loaded) return null;
    if (loaded.error) {
      return card(id, loaded, () => [appNames[id], element('p', { class: 'empty' }, loaded.error),
        footer(element('a', { href: '/settings/apps' }, 'Your apps'))]);
    }
    // What is listed for you is not listed a second time.
    let { data } = loaded;
    if (id === 'witmoot') data = repliesBeyond(data);
    if (id === 'tidings') data = unsentStories(data, forYou.tidings?.data);
    return card(id, [data, since, id === 'folkweave' ? dateIn(now) : ''], () => builders[id](data, since, now));
  }

  function personalCard() {
    const lists = {};
    const places = {};
    for (const [id, { data }] of Object.entries(forYou)) if (data) [lists[id], places[id]] = [data, { url: data.url, more: data.more }];
    const witmoot = appData.witmoot?.data;
    if (witmoot) places.witmoot = { url: witmoot.mentionsUrl, more: witmoot.mentions > witmoot.mentioned.length };
    // An app that cannot be reached at all says so in its own card.
    const unread = Object.keys(forYou).filter((id) => forYou[id].failed && !appData[id]?.error);
    const items = forYouItems(lists, witmoot);
    return card('for-you', [items, unread, places], () => forYouCard(items, { unread, places, shown: forYouShown }));
  }

  function cards(now = new Date()) {
    if (!ready) return [element('p', { class: 'empty wide-empty', role: 'status' }, 'Gathering today…')];
    const all = entries();
    const connect = connectCard();
    const first = apps && !apps.apps.some(({ state }) => state === 'connected');
    const forecast = weather && card('weather', weather, () => weatherSummary(weather.widget, weather.data));
    const sections = [first ? connect : null, personalCard(), appCard('witmoot', now), dateCard(all, now), taskCard(all, dateIn(now)), appCard('tidings', now),
      forecast, appCard('imvault', now), appCard('folkweave', now), appCard('songstead', now)].filter(Boolean);
    if (!sections.length) sections.push(card('clear', '', () => ['All caught up', element('p', {}, 'Nothing is waiting for you.')]));
    if (!first && connect) sections.push(connect);
    return sections;
  }

  // shows reports whether anything from an app is on the page.
  function shows(id) {
    const found = forYou[id]?.data;
    return Boolean(drawn.get(id)?.node || found?.items.length || found?.reconnect || appData[id]?.data?.mentioned?.length);
  }

  return { cards, load, shows, age: () => (loadedAt ? Date.now() - loadedAt : Infinity) };
}
