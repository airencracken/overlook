// SPDX-License-Identifier: AGPL-3.0-or-later

import { button, element, field, input } from './dom.js';

const weekday = new Intl.DateTimeFormat(undefined, { weekday: 'narrow', timeZone: 'UTC' });
const weekdayFull = new Intl.DateTimeFormat(undefined, { weekday: 'long', timeZone: 'UTC' });
const monthHeading = new Intl.DateTimeFormat(undefined, { month: 'long', year: 'numeric', calendar: 'gregory', timeZone: 'UTC' });
const fullDate = new Intl.DateTimeFormat(undefined, { dateStyle: 'full', timeZone: 'UTC' });
const number = new Intl.NumberFormat();
const locale = new Intl.Locale(navigator.language);
const weekStart = (locale.getWeekInfo?.().firstDay ?? 1) % 7;

export function countdownEditor(container, widget) {
  const date = input({ type: 'date', value: widget.date ?? '', min: '0001-01-01', max: '9999-12-31', required: '' });
  container.append(field('Target date', date));
  return () => ({ date: date.value });
}

const dayFormatters = new Map();
export function calendarDay(timeZone, now = new Date()) {
  if (!dayFormatters.has(timeZone)) {
    if (dayFormatters.size >= 16) dayFormatters.delete(dayFormatters.keys().next().value);
    const format = { calendar: 'gregory', numberingSystem: 'latn', year: 'numeric', month: '2-digit', day: '2-digit' };
    try {
      dayFormatters.set(timeZone, new Intl.DateTimeFormat('en', { ...format, timeZone }));
    } catch {
      dayFormatters.set(timeZone, new Intl.DateTimeFormat('en', { ...format, timeZone: 'UTC' }));
    }
  }
  const parts = dayFormatters.get(timeZone).formatToParts(now);
  const { year, month, day } = Object.fromEntries(parts.map(({ type, value }) => [type, value]));
  return Date.parse(`${year.padStart(4, '0')}-${month}-${day}T00:00:00Z`);
}

function countdown(container, widget) {
  const target = new Date(`${widget.date}T00:00:00Z`);
  const remaining = element('p', { class: 'clock' });
  const date = element('time', { class: 'clock-date', datetime: widget.date }, fullDate.format(target));
  function refresh() {
    const days = (target.getTime() - calendarDay(widget.timeZone)) / 86400000;
    if (days === 0) remaining.textContent = 'Today';
    else remaining.textContent = `${number.format(Math.abs(days))} ${Math.abs(days) === 1 ? 'day' : 'days'}${days < 0 ? ' ago' : ''}`;
  }
  container.dataset.dateWidget = '';
  container.addEventListener('date-changed', refresh);
  container.append(remaining, date);
  refresh();
}

function calendar(container, widget) {
  let shown = new Date(calendarDay(widget.timeZone));
  shown.setUTCDate(1);
  const caption = element('caption', { class: 'sr-only' });
  const label = element('p', { 'aria-live': 'polite' });
  const table = element('table', { class: 'month' }, caption);
  const labels = Array.from({ length: 7 }, (_, day) => {
    const sample = new Date(Date.UTC(2026, 0, 4 + (weekStart + day) % 7));
    return element('th', { scope: 'col', 'aria-label': weekdayFull.format(sample) }, weekday.format(sample));
  });
  const body = element('tbody');
  table.append(element('thead', {}, element('tr', {}, ...labels)), body);
  function refresh() {
    const month = shown.getUTCMonth();
    const display = monthHeading.format(shown);
    if (label.textContent !== display) label.textContent = display;
    caption.textContent = display;
    const date = new Date(shown);
    date.setUTCDate(1 - (date.getUTCDay() + 7 - weekStart) % 7);
    const now = calendarDay(widget.timeZone);
    const rows = [];
    do {
      const cells = [];
      for (let i = 0; i < 7; i++) {
        const current = date.getTime() === now;
        cells.push(element('td', current ? { 'aria-current': 'date' } : {}, date.getUTCMonth() === month ? number.format(date.getUTCDate()) : ''));
        date.setUTCDate(date.getUTCDate() + 1);
      }
      rows.push(element('tr', {}, ...cells));
    } while (date.getUTCMonth() === month);
    body.replaceChildren(...rows);
  }
  function move(step) {
    shown.setUTCMonth(shown.getUTCMonth() + step);
    refresh();
  }
  container.dataset.dateWidget = '';
  let last = calendarDay(widget.timeZone);
  container.addEventListener('date-changed', () => {
    const now = calendarDay(widget.timeZone);
    const earlier = new Date(last);
    if (shown.getUTCMonth() === earlier.getUTCMonth() && shown.getUTCFullYear() === earlier.getUTCFullYear()) {
      shown = new Date(now);
      shown.setUTCDate(1);
    }
    last = now;
    refresh();
  });
  container.append(element('div', { class: 'calendar-controls' },
    button('Previous', () => move(-1), { 'aria-label': 'Previous month' }), label,
    button('Next', () => move(1), { 'aria-label': 'Next month' })), table);
  refresh();
}

export function refreshDateWidgets() {
  for (const node of document.querySelectorAll('[data-date-widget]')) node.dispatchEvent(new Event('date-changed'));
}

export const dateRenderers = { calendar, countdown };
