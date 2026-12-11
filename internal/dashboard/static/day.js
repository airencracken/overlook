// SPDX-License-Identifier: AGPL-3.0-or-later
import { button, element, input, select } from './dom.js';
import { caption } from './imvault.js';

const dayLength = 86400000;
const dayFormat = new Intl.DateTimeFormat(undefined, { month: 'short', day: 'numeric', timeZone: 'UTC' });
const normalize = (value) => value.toLowerCase().normalize('NFD').replace(/\p{M}/gu, '');
const source = ({ page, widget }) => [page.shared ? 'Shared' : '', page.name, widget.title].filter(Boolean).join(' · ');
const key = ({ page, widget }) => JSON.stringify([!!page.shared, page.id, widget.id]);
const endpoints = { agenda: 'agenda', 'task-list': 'tasks', feed: 'feeds', headlines: 'headlines', tidings: 'tidings', imvault: 'imvault' };
const reading = ['feed', 'headlines', 'tidings', 'imvault'];
const day = (date) => new Date(date + 'T00:00:00Z');
const help = (text) => element('p', { class: 'help' }, text);
const link = (name, url) => element('a', { href: url, rel: 'noreferrer', target: '_blank' }, name);

function localDate(zone, now) {
  const parts = new Intl.DateTimeFormat('en-CA', { timeZone: zone || 'UTC', year: 'numeric', month: '2-digit', day: '2-digit' }).formatToParts(now);
  return ['year', 'month', 'day'].map(k => parts.find(p => p.type === k).value).join('-');
}

// Use each agenda's own "today", including around DST and across date lines.
export function upcoming(entries, now) {
  const dates = [];
  const seen = new Set();
  for (const entry of entries) {
    const { widget, page, data } = entry;
    if (widget.needsSetup) continue;
    const countdown = widget.kind === 'countdown';
    if (!countdown && (widget.kind !== 'agenda' || !data)) continue;
    const today = countdown ? localDate(page.timeZone, now) : data.today;
    const events = countdown ? [{ label: widget.title, date: widget.date }] : data.events;
    for (const event of events) {
      const remaining = (day(event.date) - day(today)) / dayLength;
      const id = JSON.stringify([!!page.shared, event.date, event.startsAt, event.label, event.calendar, remaining]);
      if (!Number.isFinite(remaining) || remaining < 0 || seen.has(id)) continue;
      seen.add(id);
      let label = remaining === 0 ? 'Today' : remaining === 1 ? 'Tomorrow' : dayFormat.format(day(event.date));
      if (event.startsAt) {
        const time = new Intl.DateTimeFormat(undefined, { hour: 'numeric', minute: '2-digit', timeZone: data.timeZone, timeZoneName: 'short' });
        label += ' · ' + time.format(new Date(event.startsAt));
      }
      dates.push({ entry, event, remaining, label });
    }
  }
  return dates.sort((a, b) => a.remaining - b.remaining || (Date.parse(a.event.startsAt) || 0) - (Date.parse(b.event.startsAt) || 0));
}

export function capture(widget, raw, address) {
  const value = raw.trim();
  if (!value) throw new Error('Enter something to save.');
  if (widget.kind === 'tasks') {
    const tasks = value.split(/\r?\n/).map(text => text.trim()).filter(Boolean);
    if ((widget.tasks?.length ?? 0) + tasks.length > 40 || tasks.some(t => [...t].length > 160)) {
      throw new Error('Use up to 160 characters per line and 40 items per checklist.');
    }
    widget.tasks = [...(widget.tasks ?? []), ...tasks.map(text => ({ text, done: false }))];
  } else if (widget.kind === 'links') {
    const url = new URL(address.trim());
    if (!['http:', 'https:'].includes(url.protocol) || url.username || url.password) throw new Error('Enter an HTTP or HTTPS address without credentials.');
    widget.links = [...(widget.links ?? []), { label: value, url: url.href }];
  } else if (widget.kind === 'notes') {
    widget.text = [widget.text, value].filter(Boolean).join('\n');
  }
}

export function dayView({ pages, save, jump }) {
  const dialog = document.getElementById('day-view');
  const open = document.getElementById('open-day');
  const search = input({ type: 'search', placeholder: 'Find a task, note, bookmark or widget', 'aria-label': 'Find across pages', autocomplete: 'off' });
  const status = element('p', { role: 'status', class: 'help' });
  const results = element('div', { class: 'day-results' });
  const tabs = element('div', { class: 'day-bar' });
  const destination = select([], '');
  destination.setAttribute('aria-label', 'Save to');
  const value = element('textarea', { rows: '2', required: '', 'aria-label': 'New content' });
  const address = input({ type: 'url', placeholder: 'https://', 'aria-label': 'Bookmark address' });
  const submit = element('button', { type: 'submit', class: 'button primary' }, 'Add');
  const warning = help('Everyone signed in will see this addition.');
  const form = element('form', { class: 'day-capture' }, destination, warning, value, address, submit);
  const editor = element('details', {}, element('summary', {}, 'Quick add'), form);
  let mode, entries, controller, busy, requested;
  const matches = (...parts) => {
    const terms = normalize(search.value.trim()).split(/\s+/);
    const text = normalize(parts.join(' '));
    return terms.every(term => text.includes(term));
  };
  function showDestination() {
    const target = entries.find(e => key(e) === destination.value);
    warning.hidden = !target?.page.shared;
    const kind = target?.widget.kind;
    value.placeholder = { tasks: 'One task per line', links: 'Bookmark name', notes: 'Append to note' }[kind] ?? 'Choose a destination';
    address.hidden = address.disabled = kind !== 'links';
    address.required = !address.hidden;
    submit.disabled = !target || busy;
  }
  destination.onchange = showDestination;
  function collect() {
    const previous = new Map(entries?.map(e => [key(e), e]));
    entries = pages().flatMap(page => (page.widgets ?? []).map(widget => {
      const item = { page, widget };
      const old = previous.get(key(item));
      return old && old.widget.kind === widget.kind ? Object.assign(old, item) : item;
    }));
    const choices = entries.filter(e => ['tasks', 'notes', 'links'].includes(e.widget.kind) && !e.widget.needsSetup);
    const selected = destination.value;
    editor.hidden = !choices.length;
    destination.replaceChildren(element('option', { value: '' }, 'Choose a destination'),
      ...choices.map(e => element('option', { value: key(e) }, source(e))));
    destination.value = choices.some(e => key(e) === selected) ? selected :
      keyOrEmpty(choices.find(e => !e.page.shared && e.widget.kind === 'tasks'));
    showDestination();
  }
  function keyOrEmpty(e) { return e ? key(e) : ''; }
  async function write(entry, update) {
    if (busy) return false;
    busy = true;
    showDestination();
    const saved = await save(entry, update, status);
    if (!saved && status.hidden) {
      status.hidden = false;
      status.textContent = document.getElementById('status').textContent || 'Please try again.';
    }
    busy = false;
    if (!dialog.open) return false;
    collect();
    render();
    return saved;
  }
  form.onsubmit = async event => {
    event.preventDefault();
    const target = entries.find(e => key(e) === destination.value);
    if (!target || busy) return;
    const text = value.value, url = address.value;
    if (await write(target, widget => capture(widget, text, url))) {
      if (value.value === text && address.value === url) value.value = address.value = '';
      status.textContent = 'Added to ' + source(target);
      status.hidden = false;
      value.focus();
    }
  };

  function row(entry, content, meta = '') {
    const go = button(source(entry), () => { dialog.close(); jump(entry); }, { class: 'day-origin' });
    return element('li', {}, typeof content === 'string' ? element('span', {}, content) : content, element('div', { class: 'day-meta' }, ...(meta ? [meta, ' · '] : []), go));
  }
  function tasks() {
    const pending = [], completed = [];
    for (const entry of entries) {
      const { widget, data } = entry;
      if (widget.kind === 'task-list' && Array.isArray(data)) {
        for (const task of data ?? []) {
          if (matches(source(entry), task.text, task.project)) pending.push(row(entry, task.text,
            [task.due && 'Due ' + task.due.slice(0, 10), task.project, 'Read only'].filter(Boolean).join(' · ')));
        }
      }
      if (widget.kind !== 'tasks') continue;
      (widget.tasks ?? []).forEach((task, index) => {
        if (!matches(source(entry), task.text)) return;
        const check = input({ type: 'checkbox' });
        check.checked = task.done;
        check.dataset.dayFocus = key(entry) + index;
        check.onchange = async () => {
          if (busy) { check.checked = task.done; return; }
          const checked = check.checked;
          check.disabled = true;
          const position = [...results.querySelectorAll('input')].indexOf(check);
          await write(entry, next => { next.tasks[index].done = checked; });
          (results.querySelectorAll('input')[position] ?? search).focus({ preventScroll: true });
        };
        (task.done ? completed : pending).push(row(entry, element('label', {}, check, task.text)));
      });
    }
    return [pending, completed];
  }

  function section(title, items, empty) {
    return element('section', {}, element('h3', {}, title + ' · ' + items.length),
      items.length ? element('ul', {}, ...items) : help(empty));
  }
  function render() {
    if (!dialog.open) return;
    const focused = results.contains(document.activeElement) ? document.activeElement.dataset.dayFocus : null;
    for (const tab of tabs.children) tab.setAttribute('aria-pressed', String(tab.textContent === mode));
    const find = search.value.trim() !== '';
    const blocks = [];
    if (mode === 'My day' || find) {
      const [pending, done] = tasks();
      const dates = upcoming(entries, new Date()).filter(d => matches(d.event.label, d.event.calendar, source(d.entry)))
        .map(d => row(d.entry, d.event.label, [d.label, d.event.calendar].filter(Boolean).join(' · ')));
      const checklist = section('To do', pending, 'No open tasks.');
      if (done.length) checklist.append(element('details', { ...(find ? { open: '' } : {}) }, element('summary', {}, 'Completed · ' + done.length), element('ul', {}, ...done)));
      if (!find || pending.length || done.length) blocks.push(checklist);
      if (!find || dates.length) blocks.push(section('Coming up', dates, 'Add Upcoming dates or a Countdown on any page.'));
    }
    if (mode === 'Browse' || find) {
      const links = [], notes = [], widgets = [];
      for (const e of entries) {
        const w = e.widget;
        if (matches(source(e), w.kind)) widgets.push(row(e, w.title));
        if (w.kind === 'notes' && w.text && matches(source(e), w.text)) notes.push(row(e, element('p', { class: 'day-note' }, w.text)));
        if (w.kind === 'links') for (const l of w.links ?? []) {
          if (matches(source(e), l.label, l.url)) links.push(row(e, link(l.label, l.url)));
        }
      }
      if (links.length) blocks.push(section('Bookmarks', links));
      if (notes.length) blocks.push(section('Notes', notes));
      if (widgets.length) blocks.push(section('Widgets', widgets));
    }
    if (mode === 'Catch up' || find) {
      const seen = new Set(), items = [], photos = [];
      for (const entry of entries) {
        const { widget, data } = entry;
        if (!data || !reading.includes(widget.kind)) continue;
        if (widget.kind === 'imvault' && data.count && matches(source(entry), caption(data))) {
          const cover = link(caption(data), data.url);
          cover.prepend(element('span', { class: 'day-photos' }, ...data.tiles.map(src => element('img', { src, alt: '', loading: 'lazy' }))));
          photos.push(row(entry, cover));
        }
        for (const story of data.stories ?? data.headlines ?? []) {
          if (seen.has(story.url) || !matches(story.title, story.source, source(entry))) continue;
          seen.add(story.url);
          items.push(row(entry, link(story.title, story.url), story.source));
        }
      }
      if (items.length || !find) blocks.push(section('Reading', items, 'No stories yet. Connect a Tidings shelf, feed or headlines widget.'));
      if (photos.length || !find) blocks.push(section('Photos', photos, 'No photos yet. Add an Imvault widget to a personal page.'));
    }
    results.replaceChildren(...(blocks.length ? blocks : [help('No matches across your pages.')]));
    if (focused) [...results.querySelectorAll('[data-day-focus]')].find(node => node.dataset.dayFocus === focused)?.focus({ preventScroll: true });
    const issues = entries.filter(e => e.error || e.data?.warnings?.length || e.data?.unavailable?.length);
    const loading = entries.filter(e => e.loading).length;
    const info = document.getElementById('day-progress');
    info.textContent = [loading && 'Loading ' + loading + ' widgets…', issues.length && 'Some updates unavailable from ' + issues.map(source).join(', ')].filter(Boolean).join(' · ');
  }

  // The browser uses the same viewer-scoped endpoints as each card. Only
  // opening Catch up loads reading and photo connectors across other pages.
  async function load(kinds) {
    const signal = controller.signal;
    const queue = entries.filter(e => kinds.includes(e.widget.kind) && !e.widget.needsSetup);
    for (const e of queue) e.loading = true;
    render();
    async function worker() {
      while (queue.length && !signal.aborted) {
        const entry = queue.shift();
        const w = entry.widget;
        try {
          const response = await fetch('/api/' + endpoints[w.kind] + '/' + encodeURIComponent(w.id), { signal, cache: 'no-store' });
          if (!response.ok) throw new Error();
          entry.data = await response.json();
          entry.error = !!entry.data.error;
        } catch { entry.error = true; }
        entry.loading = false;
        if (!signal.aborted) render();
      }
    }
    await Promise.all(Array.from({ length: Math.min(4, queue.length) }, worker));
  }
  for (const title of ['My day', 'Browse', 'Catch up']) tabs.append(button(title, () => {
    mode = title;
    results.scrollTop = 0;
    search.value = '';
    if (mode === 'Catch up' && !requested) { requested = true; void load(reading); }
    else render();
  }));
  dialog.append(element('div', { class: 'dialog-header' }, element('h2', { id: 'day-heading' }, 'Day view'),
    button('Close', () => dialog.close())), search, tabs, editor, status, element('p', { id: 'day-progress', class: 'help' }), results);
  search.oninput = () => { render(); results.scrollTop = 0; };
  open.disabled = false;
  open.onclick = () => {
    if (busy || dialog.open) return;
    controller = new AbortController();
    search.value = status.textContent = '';
    editor.open = requested = false;
    mode = 'My day';
    collect();
    dialog.showModal();
    search.focus();
    void load(['agenda', 'task-list']);
  };
  dialog.onclose = () => {
    controller.abort();
    results.replaceChildren();
    entries = [];
    destination.replaceChildren();
    value.value = address.value = '';
  };
  document.addEventListener('keydown', event => {
    if (event.altKey && event.shiftKey && !event.ctrlKey && !event.metaKey && event.code === 'KeyD' && !document.querySelector('dialog[open]')) {
      event.preventDefault(); open.click();
    }
  });
}
