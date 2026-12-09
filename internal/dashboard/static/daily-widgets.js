// SPDX-License-Identifier: AGPL-3.0-or-later

import { button, element, field, input } from './dom.js';

const formatDate = new Intl.DateTimeFormat(undefined, { dateStyle: 'medium', timeZone: 'UTC' });

function toggle(label, checked) {
  const control = input({ type: 'checkbox', ...(checked ? { checked: '' } : {}) });
  return [control, element('label', { class: 'wide-toggle' }, control, ` ${label}`)];
}

function editAgenda(container, widget, { connectors }) {
  const timeZone = input({ maxlength: '80', spellcheck: 'false',
    value: widget.timeZone ?? (connectors.page?.timeZone ? '' : Intl.DateTimeFormat().resolvedOptions().timeZone ?? 'UTC') });
  const rows = element('div', { class: 'agenda-rows' });
  const events = new Map();
  const addDate = button('Add date', () => add({}, true));

  function add(event, focus = false) {
    const label = input({ value: event.label ?? '', maxlength: '80', required: '' });
    const date = input({ type: 'date', value: event.date ?? '', min: '0001-01-01', max: '9999-12-31', required: '' });
    const [yearly, repeat] = toggle('Repeat yearly', event.yearly);
    const row = element('div', { class: 'agenda-row' }, field('Event name', label), field('Date', date));
    row.append(repeat, button('Remove date', () => {
      events.delete(row);
      row.remove();
      addDate.disabled = false;
      addDate.focus();
    }));
    events.set(row, { label, date, yearly });
    rows.append(row);
    addDate.disabled = events.size >= 20;
    if (focus) label.focus();
  }

  for (const event of widget.events ?? []) add(event);
  container.append(field('Time zone', timeZone, 'Use an IANA time zone or leave it blank to follow the page time zone.'), rows, addDate);

  const calendars = new Map();
  const selected = widget.calendars ?? [];
  if (connectors.calendarAccess || selected.length) {
    const group = element('fieldset', { class: 'agenda-calendars' }, element('legend', {}, 'Calendars'));
    const options = [...connectors.calendarSources];
    for (const id of selected) {
      if (!options.some((calendar) => calendar.id === id)) options.push({ id, label: 'Disconnected calendar' });
    }
    for (const { id, label } of options) {
      const [check, field] = toggle(label, selected.includes(id));
      calendars.set(id, check);
      group.append(field);
    }
    if (connectors.calendarAccess) {
      group.append(element('a', { href: '/settings/calendars' }, 'Manage calendar connections'));
    }
    container.append(group);
  }
  return () => ({
    timeZone: timeZone.value.trim(),
    events: Array.from(events.values(), ({ label, date, yearly }) =>
      ({ label: label.value.trim(), date: date.value, yearly: yearly.checked })),
    calendars: Array.from(calendars, ([id, check]) => check.checked ? id : null).filter(Boolean),
  });
}

function editTimer(container, widget) {
  const minutes = input({ type: 'number', min: '1', max: '1440', required: '', value: widget.timer?.minutes ?? 10 });
  container.append(field('Duration in minutes', minutes));
  return () => ({
    timer: { minutes: minutes.valueAsNumber, endsAt: minutes.valueAsNumber === widget.timer?.minutes ? widget.timer.endsAt : 0 },
  });
}

function editPhoto(container, widget) {
  const photo = widget.photo ?? {};
  const address = input({ type: 'url', maxlength: '2048', required: '', value: photo.imageUrl ?? '' });
  const description = input({ maxlength: '200', required: '', value: photo.description ?? '' });
  const link = input({ type: 'url', maxlength: '2048', value: photo.linkUrl ?? '' });
  const [autoLoad, automatic] = toggle('Load photo automatically', photo.autoLoad);
  container.append(field('HTTPS image address', address, 'Use a direct link to the image, such as an Imvault thumbnail.'),
    field('Photo description', description), field('Photo or album page (optional)', link), automatic,
    element('p', { class: 'help' }, 'Your browser contacts the image host when the photo loads.'));
  return () => ({
    photo: { imageUrl: address.value.trim(), description: description.value.trim(), linkUrl: link.value.trim(), autoLoad: autoLoad.checked },
  });
}

function agenda(container, widget) {
  const list = element('div', { 'aria-live': 'polite' });
  const message = (text) => element('p', { class: 'empty' }, text);
  const reload = button('Refresh dates', load);
  let dateFormat;
  let timeFormat;
  try {
    const timeZone = widget.timeZone ?? 'UTC';
    dateFormat = new Intl.DateTimeFormat(undefined, { dateStyle: 'full', timeZone });
    timeFormat = new Intl.DateTimeFormat(undefined, { timeStyle: 'short', timeZone });
  } catch {
    // The server has newer zone data than this browser. Keep manual refresh available.
  }
  let checkedDay;
  let checkedAt;

  async function load() {
    if (reload.disabled) return;
    checkedDay = dateFormat?.format();
    checkedAt = Date.now();
    reload.disabled = true;
    list.replaceChildren(message('Loading dates…'));
    try {
      const response = await fetch(`/api/agenda/${encodeURIComponent(widget.id)}`);
      if (!response.ok) throw new Error('Agenda request failed');
      const data = await response.json();
      list.replaceChildren(data.events.length ? element('ul', { class: 'agenda-list' },
        ...data.events.map(({ date, label, startsAt, calendar }) => {
          let day = date === data.today ? 'Today' : formatDate.format(new Date(`${date}T00:00:00Z`));
          if (startsAt) day += `, ${timeFormat?.format(new Date(startsAt)) ?? startsAt.slice(11, 16)}`;
          const name = element('span', {}, label);
          if (calendar) name.append(element('small', { class: 'agenda-calendar-name' }, calendar));
          return element('li', {}, element('time', { datetime: startsAt ?? date }, day), name);
        })) : message('No upcoming dates.'));
      for (const warning of data.warnings ?? []) list.append(message(warning));
      if (data.more) list.append(message('Showing the first 40 dates.'));
    } catch {
      list.replaceChildren(message('Could not load dates. Try refreshing.'));
    } finally {
      reload.disabled = false;
    }
  }

  container.dataset.agenda = '';
  container.addEventListener('agenda-tick', () => {
    if (checkedDay !== dateFormat?.format() || (widget.calendars?.length && Date.now() - checkedAt >= 300_000)) void load();
  });
  container.append(list, reload);
  void load();
}

function secondsText(seconds) {
  const hours = Math.floor(seconds / 3600);
  const minutes = Math.floor(seconds / 60) % 60;
  const padded = (value) => String(value).padStart(2, '0');
  return hours ? `${hours}:${padded(minutes)}:${padded(seconds % 60)}` : `${minutes}:${padded(seconds % 60)}`;
}

function timer(container, widget, save) {
  const duration = widget.timer.minutes * 60;
  const end = widget.timer.endsAt ?? 0;
  const remaining = element('p', { class: 'clock timer' });
  const status = element('p', { class: 'help', role: 'status' });
  const now = () => Math.floor(Date.now() / 1000);
  const secondsLeft = () => end ? Math.min(duration, Math.max(0, end - now())) : duration;
  const action = button('Start timer', async () => {
    action.disabled = true;
    const endsAt = end && secondsLeft() > 0 ? 0 : now() + duration;
    if (await save((next) => { next.timer.endsAt = endsAt; })) {
      document.getElementById(action.id)?.focus();
    }
    action.disabled = false;
  }, { id: `timer-${widget.id}` });
  function refresh() {
    const left = secondsLeft();
    const display = secondsText(left);
    if (remaining.textContent !== display) remaining.textContent = display;
    const state = end ? left ? 'Running' : 'Timer finished' : 'Ready';
    if (status.textContent !== state) status.textContent = state;
    const label = end ? left ? 'Reset timer' : 'Restart timer' : 'Start timer';
    if (action.textContent !== label) action.textContent = label;
  }

  container.dataset.timer = '';
  container.addEventListener('timer-tick', refresh);
  container.append(remaining, status, action);
  refresh();
}

function photo(container, widget) {
  const { imageUrl, description, linkUrl, autoLoad } = widget.photo;
  const content = element('div', { class: 'photo-content' });
  const open = linkUrl ? element('a', { href: linkUrl, rel: 'noreferrer' }, 'Open photo or album') : null;
  const show = button('Show photo', () => load(true));
  const status = element('p', { class: 'help', role: 'status', hidden: '' });
  function load(focus = false) {
    const image = element('img', { class: 'widget-photo', alt: description, referrerpolicy: 'no-referrer' });
    image.addEventListener('error', () => {
      image.remove();
      show.hidden = false;
      status.textContent = 'Could not load this photo.';
      status.hidden = false;
      if (focus) show.focus();
    });
    image.addEventListener('load', () => {
      if (focus && !open) status.textContent = 'Photo loaded.';
      status.hidden = Boolean(open) || !focus;
    });
    status.hidden = true;
    show.hidden = true;
    content.replaceChildren(image);
    image.src = imageUrl;
    if (focus) (open ?? content).focus();
  }
  content.tabIndex = -1;
  content.append(element('p', { class: 'empty' }, description));
  container.append(content, status, show);
  if (open) container.append(open);
  if (autoLoad) load();
}

export function refreshTimers() {
  for (const node of document.querySelectorAll('[data-timer]')) node.dispatchEvent(new Event('timer-tick'));
}

export function refreshAgendas() {
  for (const node of document.querySelectorAll('[data-agenda]')) node.dispatchEvent(new Event('agenda-tick'));
}

export const dailyEditors = { agenda: editAgenda, timer: editTimer, photo: editPhoto };
export const dailyRenderers = { agenda, timer, photo };
