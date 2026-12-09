// SPDX-License-Identifier: AGPL-3.0-or-later

import { button, element } from './dom.js';

const checkedFormat = new Intl.DateTimeFormat(undefined, { timeStyle: 'short' });
const loaders = new Set();

export function appHealthEditor(container) {
  container.append(element('p', { class: 'help' },
    'Shows whether each Comfyware app configured for this Overlook instance answers its health check. Results are shared and refresh each minute.'));
  return () => ({});
}

function appRow(app) {
  const name = element('a', { href: app.url, rel: 'noreferrer' }, app.name);
  const state = element('span', { class: app.up ? 'health-state up' : 'health-state down' }, app.up ? 'Up' : 'Down');
  const details = app.up
    ? [`${app.responseMs} ms`, app.version ? `Version ${app.version}` : ''].filter(Boolean).join(' · ')
    : app.reason;
  return element('li', {}, element('span', { class: 'health-name' }, name, state),
    element('span', { class: 'health-detail' }, details));
}

export function appHealthWidget(container, widget) {
  const list = element('div', { 'aria-live': 'polite' }, element('p', { class: 'empty' }, 'Checking apps…'));
  const refresh = button('Refresh status', () => load());
  container.append(list, refresh);

  async function load() {
    refresh.disabled = true;
    let data;
    try {
      const response = await fetch(`/api/app-health/${encodeURIComponent(widget.id)}`, { cache: 'no-store' });
      data = await response.json();
      if (!response.ok) throw new Error(data.error);
    } catch (error) {
      data = { error: error.message || 'Could not check the apps. Try again.' };
    }
    if (!list.isConnected) {
      loaders.delete(load);
      return;
    }
    refresh.disabled = false;
    if (data.error) {
      list.replaceChildren(element('p', { class: 'empty' }, data.error));
      return;
    }
    if (!data.apps.length) {
      list.replaceChildren(element('p', { class: 'empty' }, 'Configure app addresses with OVERLOOK_APPS.'));
      return;
    }
    const checked = new Date(data.checkedAt);
    list.replaceChildren(element('ul', { class: 'app-health' }, ...data.apps.map(appRow)),
      element('p', { class: 'help' }, 'Checked ', element('time', { datetime: checked.toISOString() }, checkedFormat.format(checked))));
  }
  loaders.add(load);
  void load();
}

export function refreshAppHealth() {
  for (const load of loaders) void load();
}
