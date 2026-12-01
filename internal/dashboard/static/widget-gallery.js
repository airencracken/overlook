// SPDX-License-Identifier: AGPL-3.0-or-later

import { button, element } from './dom.js';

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
  clock: { name: 'Clock', preview: () => rows(sample('14:32', 'preview-number'), sample('Europe/London', 'preview-muted')) },
  weather: { name: 'Weather', preview: () => element('span', { class: 'preview-weather' }, element('span', { class: 'preview-sun' }),
    rows(sample('18°C', 'preview-number'), sample('Clear', 'preview-muted'))) },
  feed: { name: 'RSS or Atom feed', preview: () => rows(sample('A new trail opens'), sample('Notes from the field', 'preview-rule')) },
  calendar: { name: 'Calendar', preview: () => rows(sample('November', 'preview-month'),
    element('span', { class: 'preview-week' }, ...['3', '4', '5', '6', '7', '8', '9'].map((day) => sample(day, day === '6' ? 'preview-current' : '')))) },
  countdown: { name: 'Countdown', preview: () => rows(sample('8 days', 'preview-number'), sample('Camping trip', 'preview-muted')) },
  map: { name: 'Map', preview: () => element('span', { class: 'preview-map' }, element('span', { class: 'preview-pin' })) },
  route: { name: 'Directions', preview: () => rows(sample('Home', 'preview-stop'), sample('Library', 'preview-stop preview-destination')) },
  apps: { name: 'Comfyware apps', preview: () => rows(sample('Tidings', 'preview-link'), sample('Folkweave', 'preview-link')) },
};

export function widgetName(kind) {
  return catalog[kind].name;
}

export function widgetGallery(container, choose) {
  const choices = Object.entries(catalog).map(([kind, { name, preview }]) => {
    const option = button(name, () => choose(kind), { class: 'gallery-option', 'data-widget-kind': kind });
    option.prepend(element('span', { class: 'gallery-preview', 'aria-hidden': 'true' }, preview()));
    return element('li', {}, option);
  });
  container.append(element('ul', { class: 'widget-gallery', role: 'list' }, ...choices));
}
