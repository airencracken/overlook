// SPDX-License-Identifier: AGPL-3.0-or-later

import { button, element, field, input, select } from './dom.js';
import { placeEditors, placeRenderers } from './place-widgets.js';
import { calendarDay, countdownEditor, dateRenderers, refreshDateWidgets } from './date-widgets.js';
import { importFeedOptions } from './opml.js';
import { widgetName } from './widget-gallery.js';
import { taskList, taskListEditor } from './task-lists.js';
import { dailyEditors, dailyRenderers } from './daily-widgets.js';
import { tidingsEditor, tidingsWidget } from './tidings.js';
import { imvaultEditor, imvaultWidget } from './imvault.js';
import { folkweaveEditor, folkweaveWidget, songsteadEditor, songsteadWidget, witmootEditor, witmootWidget } from './hubs.js';
import { appHealthEditor, appHealthWidget } from './app-health.js';

const dateFormats = new Map();
const feedCache = new Map();

const pageDate = new Intl.DateTimeFormat(undefined, { dateStyle: 'full', timeZone: 'UTC' });
export function updateClocks(today, timeZone) {
  const now = new Date();
  const day = new Date(calendarDay(timeZone, now));
  const date = pageDate.format(day);
  if (today.textContent !== date) {
    today.textContent = date;
    today.dateTime = day.toISOString().slice(0, 10);
    refreshDateWidgets();
  }
  for (const node of document.querySelectorAll('[data-clock]')) {
    const zone = node.dataset.clock;
    const format = node.dataset.clockFormat;
    const key = `${zone}:${format}`;
    if (!dateFormats.has(key)) {
      const timeZone = zone === 'local' ? undefined : zone;
      const hourCycle = format === '24' ? 'h23' : format === '12' ? 'h12' : undefined;
      try {
        if (dateFormats.size >= 96) dateFormats.delete(dateFormats.keys().next().value);
        dateFormats.set(key, {
          time: new Intl.DateTimeFormat(undefined, { timeZone, hourCycle, timeStyle: 'short' }),
          date: new Intl.DateTimeFormat(undefined, { timeZone, dateStyle: 'full' }),
        });
      } catch {
        node.textContent = 'Time zone unavailable';
        continue;
      }
    }
    const formatter = dateFormats.get(key);
    const time = formatter.time.format(now);
    if (node.textContent !== time) {
      node.dateTime = now.toISOString();
      node.textContent = time;
      node.nextElementSibling.textContent = formatter.date.format(now);
    }
  }
}

function editLinks(container, links, feeds = false) {
  const noun = feeds ? 'feed' : 'link';
  const limit = feeds ? 6 : 30;
  const rows = element('div', { class: 'links-edit' });
  const group = element('fieldset', {}, element('legend', {}, feeds ? 'Feeds' : 'Links'), rows);
  const entries = new Map();
  function add(link, focus = false) {
    const label = input({ value: link.label, maxlength: '80', required: '' });
    const address = input({ type: 'url', value: link.url, maxlength: '2048', required: '' });
    const row = element('div', { class: 'link-row' }, field(feeds ? 'Feed name' : 'Link name', label), field('Address', address));
    row.append(button(`Remove ${noun}`, () => {
      entries.delete(row);
      row.remove();
      addLink.disabled = false;
      addLink.focus();
    }));
    entries.set(row, { label, address });
    rows.append(row);
    addLink.disabled = entries.size >= limit;
    if (focus) label.focus();
  }
  const addLink = button(`Add ${noun}`, () => add({ label: '', url: '' }, true));
  links.forEach((link) => add(link));
  group.append(addLink);
  container.append(group);
  if (feeds) {
    const message = element('p', { class: 'help', role: 'status' });
    if (!links.length) add({ label: '', url: '' });
    importFeedOptions(container, (name, url) => {
      message.textContent = '';
      const rows = [...entries.values()];
      const existing = rows.find(({ address }) => address.value.trim() === url);
      if (existing) {
        existing.address.focus();
        return;
      }
      const blank = rows.find(({ label, address }) => !label.value && !address.value);
      if (blank) {
        blank.label.value = name.slice(0, 80);
        blank.address.value = url;
        blank.address.focus();
        return;
      }
      if (addLink.disabled) message.textContent = 'Remove a feed to make room for another.';
      else add({ label: name.slice(0, 80), url }, true);
    });
    container.append(message);
  }
  return () => ({ links: Array.from(entries.values(), ({ label, address }) => ({ label: label.value.trim(), url: address.value.trim() })) });
}

const editors = {
  links(container, widget) { return editLinks(container, widget.links ?? []); },
  notes(container, widget) {
    const text = element('textarea', { maxlength: '5000', rows: '6' }, widget.text ?? '');
    text.value = widget.text ?? '';
    container.append(field('Note', text));
    return () => ({ text: text.value });
  },
  clock(container, widget) {
    const zones = element('textarea', { rows: '4', maxlength: '647', spellcheck: 'false' });
    zones.value = (widget.zones ?? (widget.timeZone ? [widget.timeZone] : [])).join('\n');
    const format = select([['system', 'Browser default'], ['12', '12-hour'], ['24', '24-hour']], widget.timeFormat ?? 'system');
    container.append(field('Time zones', zones, 'Enter one per line, such as Europe/London or Asia/Tokyo. Use Local for your browser’s time zone, or leave it blank to use the page time zone or your browser’s time zone.'), field('Time format', format));
    return () => ({ zones: zones.value.split('\n').map((zone) => zone.trim()).filter(Boolean).map((zone) => /^local$/i.test(zone) ? 'local' : zone), timeFormat: format.value });
  },
  tasks(container, widget) {
    const previous = widget.tasks ?? [];
    const tasks = element('textarea', { rows: '6', maxlength: '6440' });
    tasks.value = previous.map((item) => item.text).join('\n');
    container.append(field('Items', tasks, 'Enter one item per line.'));
    return () => {
      const remaining = previous.slice();
      return {
        tasks: tasks.value.split('\n').map((text) => text.trim()).filter(Boolean).map((text) => {
          const index = remaining.findIndex((task) => task.text === text);
          const [existing] = index < 0 ? [] : remaining.splice(index, 1);
          return { text, done: existing?.done ?? false };
        }),
      };
    };
  },
  feed(container, widget, { nameFeed }) {
    const url = input({ type: 'url', maxlength: '2048', value: widget.feedUrl ?? '', required: '' });
    container.append(field('Feed address', url, 'Use the public RSS or Atom address from the publisher.'));
    importFeedOptions(container, (label, address) => {
      nameFeed(label);
      url.value = address;
      url.focus();
    });
    return () => ({ feedUrl: url.value.trim() });
  },
  headlines(container, widget) {
    const limit = input({ type: 'number', min: '1', max: '12', required: '', value: widget.limit ?? 8 });
    container.append(field('Headlines to show', limit));
    const read = editLinks(container, widget.links ?? [], true);
    return () => ({ limit: limit.valueAsNumber, ...read() });
  },
  'task-list': taskListEditor,
  tidings: tidingsEditor,
  imvault: imvaultEditor,
  folkweave: folkweaveEditor,
  songstead: songsteadEditor,
  witmoot: witmootEditor,
  'app-health': appHealthEditor,
  calendar: () => () => ({}),
  countdown: countdownEditor,
  apps(container) {
    container.append(element('p', { class: 'help' }, 'Shows the Comfyware apps configured for this Overlook instance.'));
    return () => ({});
  },
  ...placeEditors,
  ...dailyEditors,
};

export function widgetEditor(container, widget, connectors) {
  const { kind } = widget;
  const name = widgetName(kind);
  const title = input({ required: '', maxlength: '60', value: widget.title ?? name });
  const wide = input({ type: 'checkbox', ...(widget.wide ? { checked: '' } : {}) });
  const details = element('div', { class: 'fields' });
  container.append(field('Title', title), element('label', { class: 'wide-toggle' }, wide, ' Span two columns'), details);
  const read = editors[kind](details, widget, {
    connectors,
    nameFeed(label) {
      if (!widget.id && title.value === name) title.value = label.trim().slice(0, 60) || title.value;
    },
  });
  return () => ({ kind, title: title.value.trim(), wide: wide.checked, ...read() });
}

function empty(text) {
  return element('p', { class: 'empty' }, text);
}

function link(text, url) {
  return element('a', { href: url, rel: 'noreferrer' }, text);
}

function checklist(container, widget, save) {
  const tasks = widget.tasks ?? [];
  const list = element('ul', { class: 'tasks' });
  const card = `[data-id="${widget.id}"]`;
  tasks.forEach((task, index) => {
    const check = input({ type: 'checkbox', ...(task.done ? { checked: '' } : {}) });
    check.addEventListener('change', async () => {
      check.disabled = true;
      const updated = await save((next) => { next.tasks[index].done = check.checked; });
      if (!updated) check.checked = task.done;
      if (updated) document.querySelector(`${card} .tasks li:nth-child(${index + 1}) input`)?.focus();
      check.disabled = false;
    });
    const remove = button('×', async () => {
      remove.disabled = true;
      const updated = await save((next) => { next.tasks.splice(index, 1); });
      if (updated) {
        const next = Math.min(index + 1, tasks.length - 1);
        (document.querySelector(`${card} .tasks li:nth-child(${next}) button`) ??
          document.querySelector(`${card} .add-task input`))?.focus();
      }
      remove.disabled = false;
    }, { class: 'button quiet remove-task', 'aria-label': `Remove ${task.text}` });
    list.append(element('li', {}, element('label', {}, check, element('span', {}, task.text)), remove));
  });
  container.append(tasks.length ? list : empty('No items yet.'));
  if (tasks.some(({ done }) => done)) {
    const clear = button('Clear completed', async () => {
      clear.disabled = true;
      const updated = await save((next) => { next.tasks = next.tasks.filter(({ done }) => !done); });
      if (updated) document.querySelector(`${card} .add-task input`)?.focus();
      clear.disabled = false;
    });
    container.append(clear);
  }
  if (tasks.length >= 40) return;
  const text = input({ required: '', maxlength: '160', placeholder: 'New item', 'aria-label': 'New checklist item' });
  const add = element('button', { class: 'button quiet', type: 'submit' }, 'Add');
  const form = element('form', { class: 'add-task' }, text, add);
  form.addEventListener('submit', async (event) => {
    event.preventDefault();
    const value = text.value.trim();
    if (!value) return;
    add.disabled = true;
    const updated = await save((next) => {
      next.tasks ??= [];
      next.tasks.push({ text: value, done: false });
    });
    add.disabled = false;
    if (updated) document.querySelector(`[data-id="${widget.id}"] .add-task input`)?.focus();
  });
  container.append(form);
}

function headlines(container, widget) {
  const list = element('div', { 'aria-live': 'polite' });
  const digest = widget.kind === 'headlines';
  const key = digest ? JSON.stringify([widget.id, widget.limit, widget.links]) : `${widget.id}\n${widget.feedUrl}`;
  const reload = button(digest ? 'Reload headlines' : 'Reload feed', () => load(true));
  const endpoint = digest ? 'headlines' : 'feeds';
  container.append(list, reload);

  async function load(refresh = false) {
    let cached = feedCache.get(key);
    if (refresh || !cached || cached.until < Date.now()) {
      const promise = fetch(`/api/${endpoint}/${encodeURIComponent(widget.id)}`).then(async (response) => {
        if (!response.ok) throw new Error('Feed request failed.');
        return response.json();
      }).catch(() => ({ error: digest ? 'Could not load headlines. Try again.' : 'Could not load this feed. Try again.' }));
      cached = { promise, until: Date.now() + 60000 };
      if (feedCache.size >= 64 && !feedCache.has(key)) feedCache.delete(feedCache.keys().next().value);
      feedCache.set(key, cached);
    }
    list.replaceChildren(empty('Loading headlines…'));
    reload.disabled = true;
    const data = await cached.promise;
    if (!list.isConnected) return;
    reload.disabled = false;
    if (data.error) list.replaceChildren(empty(data.error));
    else if (!data.headlines?.length) list.replaceChildren(empty('No headlines found.'));
    else list.replaceChildren(element('ul', { class: 'headlines' }, ...data.headlines.map(({ title, url, source }) =>
      element('li', {}, link(title, url), ...(source ? [element('span', { class: 'headline-source' }, source)] : [])))));
    if (data.unavailable?.length) list.append(empty(`Unavailable: ${data.unavailable.join(', ')}`));
  }
  void load();
}

const renderers = {
  links(container, widget) {
    const links = widget.links ?? [];
    if (!links.length) container.append(empty('No links yet. Use Edit to add some.'));
    else container.append(element('ul', { class: 'links' }, ...links.map(({ label, url }) => element('li', {}, link(label, url)))));
  },
  notes(container, widget) {
    container.append(widget.text ? element('p', { class: 'note' }, widget.text) : empty('No note yet.'));
  },
  clock(container, widget) {
    const zones = widget.zones?.length ? widget.zones : [widget.timeZone ?? 'local'];
    for (const zone of zones) {
      const clock = element('div', { class: 'clock-row' });
      if (zones.length > 1 || zone !== 'local') {
        const label = zone === 'local' ? 'Local time' : zone.replaceAll('_', ' ');
        clock.append(element('span', { class: 'clock-zone' }, label));
      }
      clock.append(element('time', { class: 'clock', 'data-clock': zone, 'data-clock-format': widget.timeFormat ?? 'system' }), element('p', { class: 'clock-date' }));
      container.append(clock);
    }
  },
  tasks: checklist,
  'task-list': taskList,
  tidings: tidingsWidget,
  imvault: imvaultWidget,
  folkweave: folkweaveWidget,
  songstead: songsteadWidget,
  witmoot: witmootWidget,
  'app-health': appHealthWidget,
  feed: headlines,
  headlines,
  apps(container) {
    const configured = [...document.querySelectorAll('nav[aria-label="Comfyware apps"] a')];
    if (configured.length === 0) container.append(empty('Configure app addresses with OVERLOOK_APPS.'));
    else container.append(element('ul', { class: 'links' }, ...configured.map((app) => element('li', {}, link(app.textContent, app.href)))));
  },
  ...placeRenderers,
  ...dateRenderers,
  ...dailyRenderers,
};

export function widgetBody(container, widget, save, connectors) {
  const page = connectors.page;
  const effective = { ...widget };
  if (widget.usePagePlace) {
    effective.place = page?.place;
    if (!effective.place) {
      container.append(empty('Choose a location in Page settings.'));
      return;
    }
  }
  if (widget.kind === 'map' && Math.abs(effective.place.latitude) > 85) {
    container.append(empty('Choose a map latitude between -85 and 85.'));
    return;
  }
  if (!widget.timeZone && !widget.zones?.length && ['clock', 'agenda', 'calendar', 'countdown'].includes(widget.kind)) {
    effective.timeZone = page?.timeZone;
  }
  renderers[widget.kind](container, effective, save, connectors);
}
