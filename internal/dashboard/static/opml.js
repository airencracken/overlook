// SPDX-License-Identifier: AGPL-3.0-or-later

import { button, element, field, input } from './dom.js';

export function importFeedOptions(container, choose) {
  const panel = element('details', { class: 'opml' }, element('summary', {}, 'Choose from an OPML file'));
  const file = input({ type: 'file', accept: '.opml,.xml,text/xml,application/xml' });
  const filter = input({ type: 'search', placeholder: 'Filter by name or address' });
  const filterField = field('Filter imported feeds', filter);
  filterField.hidden = true;
  const status = element('p', { role: 'status', class: 'help' });
  const results = element('div', { class: 'place-matches' });
  panel.append(field('OPML file', file, 'Use a feed subscription export from Tidings or another reader.'), filterField, status, results);
  container.append(panel);
  let feeds = [];
  let generation = 0;

  function show() {
    const query = filter.value.trim().toLowerCase();
    const matches = feeds.filter(({ label, url }) => `${label} ${url}`.toLowerCase().includes(query));
    status.textContent = matches.length > 12 ? `Showing 12 of ${matches.length} feeds. Filter to narrow the list.` : `${matches.length} matching ${matches.length === 1 ? 'feed' : 'feeds'}.`;
    results.replaceChildren(...matches.slice(0, 12).map(({ label, url }) => button(label, () => {
      choose(label, url);
      panel.open = false;
    }, { title: url })));
  }

  filter.addEventListener('input', show);
  filter.addEventListener('keydown', (event) => {
    if (event.key === 'Enter' && !event.isComposing) event.preventDefault();
  });
  file.addEventListener('change', async () => {
    const selected = file.files[0];
    file.value = '';
    if (!selected) return;
    const request = ++generation;
    feeds = [];
    filter.value = '';
    filterField.hidden = true;
    results.replaceChildren();
    try {
      if (selected.size > 256 * 1024) throw new Error('Choose an OPML file under 256 KiB.');
      const text = await selected.text();
      if (request !== generation) return;
      if (/<!DOCTYPE/i.test(text)) throw new Error('Choose an OPML file without a document type declaration.');
      const doc = new DOMParser().parseFromString(text, 'application/xml');
      if (doc.documentElement.localName !== 'opml' || doc.querySelector('parsererror')) throw new Error('Choose a valid OPML file.');
      const known = new Set();
      for (const node of doc.querySelectorAll('outline[xmlUrl]')) {
        const address = node.getAttribute('xmlUrl').trim();
        try {
          const url = new URL(address);
          if (!['https:', 'http:'].includes(url.protocol) || url.username || url.password || address.length > 2048 || known.has(url.href)) continue;
          known.add(url.href);
          feeds.push({ label: node.getAttribute('title') || node.getAttribute('text') || url.hostname, url: url.href });
        } catch {
          // A malformed feed does not prevent the other subscriptions from being imported.
        }
      }
      filterField.hidden = feeds.length === 0;
      show();
    } catch (error) {
      if (request === generation) status.textContent = error.message;
    }
  });
}
