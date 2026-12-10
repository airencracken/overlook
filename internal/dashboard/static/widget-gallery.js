// SPDX-License-Identifier: AGPL-3.0-or-later

import { button, element, field, input, select } from './dom.js';

function sample(text, className = '') {
  return element('span', className ? { class: className } : {}, text);
}

function rows(...items) {
  return element('span', { class: 'preview-rows' }, ...items);
}

const catalog = {
  links: { name: 'Quick links', preview: () => rows(sample('Local library', 'preview-link'), sample('Radio club', 'preview-link')) },
  notes: { name: 'Notes', preview: () => rows(sample('Pack the charger.'), sample('Bring a notebook.')) },
  tasks: { name: 'Checklist', preview: () => rows(sample('Read the news', 'preview-check done'), sample('Water the plants', 'preview-check')) },
  'task-list': { name: 'Task list', preview: () => rows(sample('Renew library books'), sample('Due Friday', 'preview-muted')) },
  clock: { name: 'Clock', preview: () => rows(sample('14:32', 'preview-number'), sample('Europe/London', 'preview-muted')) },
  weather: { name: 'Weather', preview: () => element('span', { class: 'preview-weather' }, element('span', { class: 'preview-sun' }),
    rows(sample('18°C', 'preview-number'), sample('Clear', 'preview-muted'))) },
  feed: { name: 'RSS or Atom feed', preview: () => rows(sample('A new trail opens'), sample('Notes from the field', 'preview-rule')) },
  headlines: { name: 'Headlines', preview: () => rows(sample('The new library opens'), sample('City news', 'preview-muted'),
    sample('Geminids this weekend', 'preview-rule')) },
  tidings: { name: 'Tidings reading shelf', preview: () => rows(sample('Your saved stories', 'preview-muted'),
    sample('The quiet work of repairing a radio'), sample('Open Saved in Tidings', 'preview-link')) },
  imvault: { name: 'Imvault photos', preview: () => rows(element('span', { class: 'preview-photo' }, element('span', { class: 'preview-sun' })),
    sample('3 photos from 2 years ago', 'preview-muted')) },
  folkweave: { name: 'Folkweave timeline', preview: () => rows(sample('Alice', 'preview-muted'),
    sample('Picnic at the lake on Saturday'), sample('Open the group', 'preview-link')) },
  songstead: { name: 'Songstead queue', preview: () => rows(sample('Hoppípolla'),
    sample('Sigur Rós', 'preview-muted'), sample('4 more in your queue', 'preview-link')) },
  witmoot: { name: 'Witmoot unread', preview: () => rows(sample('Sunday lunch'),
    sample('The kitchen table · 4 new', 'preview-muted'), sample('Open Unread replies', 'preview-link')) },
  calendar: { name: 'Calendar', preview: () => rows(sample('November', 'preview-month'),
    element('span', { class: 'preview-week' }, ...['3', '4', '5', '6', '7', '8', '9'].map((day) => sample(day, day === '6' ? 'preview-current' : '')))) },
  countdown: { name: 'Countdown', preview: () => rows(sample('8 days', 'preview-number'), sample('Camping trip', 'preview-muted')) },
  agenda: { name: 'Upcoming dates', preview: () => rows(sample('Dec 12 · Radio club'), sample('Dec 19 · Sam’s birthday', 'preview-rule')) },
  timer: { name: 'Timer', preview: () => rows(sample('09:32', 'preview-number'), sample('Reset timer', 'preview-muted')) },
  photo: { name: 'Photo', preview: () => element('span', { class: 'preview-photo' }, element('span', { class: 'preview-sun' })) },
  map: { name: 'Map', preview: () => element('span', { class: 'preview-map' }, element('span', { class: 'preview-pin' })) },
  route: { name: 'Directions', preview: () => rows(sample('Home', 'preview-stop'), sample('Library', 'preview-stop preview-destination')) },
  apps: { name: 'Comfyware apps', preview: () => rows(sample('Tidings', 'preview-link'), sample('Folkweave', 'preview-link')) },
  'app-health': { name: 'App health', preview: () => rows(sample('Imvault · Up'), sample('Tidings · 18 ms', 'preview-muted')) },
};

export function widgetName(kind) {
  return catalog[kind].name;
}

const groups = {
  daily: ['clock', 'weather', 'calendar', 'countdown', 'agenda', 'timer'],
  work: ['notes', 'tasks', 'task-list'],
  reading: ['links', 'feed', 'headlines', 'tidings', 'imvault', 'folkweave', 'songstead', 'witmoot', 'apps', 'app-health', 'photo'],
  places: ['map', 'route'],
};
const keywords = {
  tasks: 'todo to-do reminders',
  'task-list': 'taskwarrior todo.txt todo work',
  clock: 'time timezone world',
  feed: 'news headlines subscriptions newsletters',
  headlines: 'news rss atom digest subscriptions opml',
  tidings: 'news unread saved private stories reader',
  imvault: 'photos pictures album collage memories on this day',
  folkweave: 'group posts family friends timeline events',
  songstead: 'music songs listening queue playlist',
  witmoot: 'forum unread replies mentions conversations messages',
  agenda: 'calendar events appointments birthdays anniversaries',
  timer: 'countdown minutes kitchen',
  photo: 'image picture imvault album',
  route: 'travel commute route',
  'app-health': 'status uptime health monitor version comfyware',
};

export function widgetGallery(container, choose, allowed = () => true) {
  const search = input({ type: 'search', placeholder: 'Search widgets', maxlength: '80' });
  const group = select([['', 'All categories'], ['daily', 'Time and weather'], ['work', 'Notes and tasks'], ['reading', 'Reading and media'], ['places', 'Maps and travel']], '');
  const choices = Object.entries(catalog).filter(([kind]) => allowed(kind) && (kind !== 'tidings' || document.body.hasAttribute('data-tidings')) &&
    (kind !== 'imvault' || document.body.hasAttribute('data-imvault')) &&
    (!['folkweave', 'songstead', 'witmoot'].includes(kind) || (document.body.dataset.hubs ?? '').split(' ').includes(kind))).map(([kind, { name, preview }]) => {
    const option = button(name, () => choose(kind), { class: 'gallery-option', 'data-widget-kind': kind });
    option.prepend(element('span', { class: 'gallery-preview', 'aria-hidden': 'true' }, preview()));
    const tile = element('li', {}, option);
    return { kind, tile, query: `${name} ${keywords[kind] ?? ''}`.toLowerCase() };
  });
  const empty = element('p', { class: 'empty', role: 'status', hidden: '' }, 'No widgets match your filters.');
  container.append(element('div', { class: 'widget-filters' }, field('Find a widget', search), field('Category', group)),
    element('ul', { class: 'widget-gallery', role: 'list' }, ...choices.map(({ tile }) => tile)), empty);
  search.addEventListener('input', filter);
  group.addEventListener('change', filter);

  function filter() {
    const query = search.value.trim().toLowerCase().split(/\s+/);
    for (const choice of choices) {
      choice.tile.hidden = Boolean(group.value && !groups[group.value].includes(choice.kind)) ||
        !query.every((word) => choice.query.includes(word));
    }
    empty.hidden = choices.some(({ tile }) => !tile.hidden);
  }
}
