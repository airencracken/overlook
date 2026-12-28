// SPDX-License-Identifier: AGPL-3.0-or-later

import { button, element, field, input, refreshable, select } from './dom.js';

const storyDate = new Intl.DateTimeFormat(undefined, { dateStyle: 'medium' });
const shelfNames = { unread: 'Unread', saved: 'Saved' };

export function tidingsEditor(container, widget) {
  const shelf = select(Object.entries(shelfNames), widget.shelf ?? 'unread');
  const limit = input({ type: 'number', min: '1', max: '12', required: '', value: widget.limit ?? 6 });
  container.append(field('Reading shelf', shelf), field('Stories to show', limit));
  return () => ({ shelf: shelf.value, limit: limit.valueAsNumber });
}

export function headline(story, shelf) {
  const link = element('a', { href: story.url, rel: 'noreferrer' }, story.title);
  const details = element('div', { class: 'tidings-story-meta' });
  if (story.source) details.append(element('span', {}, story.source));
  if (story.published) {
    const time = new Date(story.published * 1000);
    details.append(element('time', { datetime: time.toISOString() }, storyDate.format(time)));
  }
  if (shelf === 'saved' && story.read) details.append(element('span', {}, 'Read'));
  return element('li', {}, link, details);
}

export function tidingsWidget(container, widget) {
  const shelf = shelfNames[widget.shelf];
  const status = element('p', { class: 'empty', role: 'status' });
  const list = element('ul', { class: 'headlines', 'aria-label': `${shelf} stories from Tidings` });
  const link = element('a', { rel: 'noreferrer', hidden: '' }, `Open ${shelf} in Tidings`);
  const refresh = button('Refresh shelf', load);
  container.append(status, list, element('div', { class: 'connector-actions' }, link, refresh));

  async function load(quiet) {
    if (refresh.disabled) return;
    refresh.disabled = true;
    if (quiet !== true) {
      status.textContent = 'Loading stories…';
      status.hidden = false;
    }
    let failure = 'Could not load your reading shelf.';
    try {
      const response = await fetch(`/api/tidings/${encodeURIComponent(widget.id)}`, { cache: 'no-store' });
      const data = await response.json();
      if (!response.ok) {
        failure = data.error || failure;
        throw new Error('Reading shelf request failed');
      }
      list.replaceChildren(...data.stories.map((story) => headline(story, widget.shelf)));
      link.href = data.url;
      link.textContent = data.more ? `More ${shelf.toLowerCase()} stories in Tidings` : `Open ${shelf} in Tidings`;
      link.hidden = false;
      status.textContent = data.stories.length ? '' : `No ${shelf.toLowerCase()} stories.`;
      status.hidden = data.stories.length > 0;
    } catch {
      if (quiet === true) return;
      list.replaceChildren();
      link.hidden = true;
      status.textContent = failure;
    } finally {
      refresh.disabled = false;
    }
  }

  refreshable(container, load);
  void load();
}
