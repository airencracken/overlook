// SPDX-License-Identifier: AGPL-3.0-or-later

import { button, element, field, input, select } from './dom.js';
import { widgetEditor, widgetBody, updateClocks } from './widgets.js';
import { pagePlaceEditor, refreshWeather } from './place-widgets.js';
import { providerEditor } from './provider-settings.js';
import { widgetGallery, widgetName } from './widget-gallery.js';
import { refreshAgendas, refreshTimers } from './daily-widgets.js';
import { dayView } from './day.js';
import { refreshAppHealth } from './app-health.js';

const $ = (id) => document.getElementById(id);
const grid = $('widgets');
const dialog = $('editor');
const fields = $('editor-fields');
const saveButton = $('save-item');
const removeButton = $('delete-item');
const backButton = $('editor-back');
const searchTarget = $('search-target');
let dashboard;
// The shared household page arrives separately and saves one widget at a time.
let shared = null;
const sharedAccess = document.body.hasAttribute('data-shared-page');
const sharedKinds = new Set(['links', 'notes', 'tasks', 'clock', 'calendar', 'countdown', 'agenda', 'timer',
  'weather', 'map', 'route', 'photo', 'feed', 'headlines', 'apps', 'app-health']);
const changedFormat = new Intl.DateTimeFormat(undefined, { dateStyle: 'medium', timeStyle: 'short' });
let connectorChoices;
let taskSources;
let calendarSources;
let searchProviders;
let arranging = false;
let saving = false;
let dragged = null;
let editor = null;

function connectors(page) {
  // Calendar connections belong to one account, so shared widgets cannot use them.
  const personal = !page?.shared;
  return { preferences: dashboard.providers ?? {}, choices: connectorChoices, taskSources, page,
    calendarSources: personal ? calendarSources : [],
    calendarAccess: personal && $('settings').hasAttribute('data-calendar-access'),
    accountKey: $('settings').dataset.accountKey };
}

function sharedPage() {
  return shared?.enabled && shared.page ? { ...shared.page, widgets: shared.page.widgets ?? [], shared: true } : null;
}

function currentPage(data = dashboard) {
  if (location.hash === '#shared') {
    const page = sharedPage();
    if (page) return page;
  }
  const id = location.hash.slice('#page-'.length);
  return data.pages.find((page) => page.id === id) ?? data.pages[0];
}

function newID(prefix) {
  const bytes = crypto.getRandomValues(new Uint8Array(12));
  return prefix + Array.from(bytes, (value) => value.toString(16).padStart(2, '0')).join('');
}

function message(node, text = '') {
  node.textContent = text;
  node.hidden = !text;
}

async function request(path, options) {
  const response = await fetch(path, options);
  const data = await response.json();
  if (!response.ok) {
    const error = new Error(data.error ?? 'The request failed.');
    error.status = response.status;
    throw error;
  }
  return data;
}

async function persist(errorTarget, write, reload, fallback) {
  if (saving) return false;
  saving = true;
  saveButton.disabled = true;
  removeButton.disabled = true;
  backButton.disabled = true;
  message(errorTarget);
  try {
    await write();
    render();
    return true;
  } catch (error) {
    if (reload(error.status)) {
      try {
        await reload.refresh();
        render();
        if (dialog.open) dialog.close();
        errorTarget = $('status');
      } catch {
        // Keep the last rendered dashboard if the refresh fails.
      }
    }
    message(errorTarget, error.message || fallback);
    return false;
  } finally {
    saving = false;
    saveButton.disabled = false;
    removeButton.disabled = false;
    backButton.disabled = false;
  }
}

function save(change, errorTarget = $('status')) {
  const reload = (status) => status === 409;
  reload.refresh = async () => { dashboard = await request('/api/dashboard'); };
  return persist(errorTarget, async () => {
    const draft = structuredClone(dashboard);
    const next = change(draft) ?? draft;
    dashboard = await request('/api/dashboard', {
      method: 'PUT',
      headers: { 'Content-Type': 'application/json', 'X-Dashboard-Request': '1' },
      body: JSON.stringify(next),
    });
  }, reload, 'Could not save the dashboard.');
}

// A conflict or a page turned off meanwhile reloads the shared page and keeps the server's message.
function saveShared(method, path, body, errorTarget = $('status')) {
  const reload = (status) => status === 409 || status === 404;
  reload.refresh = async () => { shared = await request('/api/shared-page'); };
  return persist(errorTarget, async () => {
    shared = await request(path, {
      method,
      headers: { 'Content-Type': 'application/json', 'X-Dashboard-Request': '1' },
      body: JSON.stringify(body),
    });
  }, reload, 'Could not save the shared page.');
}

function sharedVersion(id) {
  return shared?.widgets?.[id]?.version ?? 0;
}

function saveSharedLayout(page, changes, errorTarget) {
  return saveShared('PUT', '/api/shared-page/layout', {
    layout: shared.layout, columns: page.columns, place: page.place ?? null, timeZone: page.timeZone ?? '',
    order: page.widgets.map(({ id }) => id), ...changes,
  }, errorTarget);
}

function openEditor(title, build, { removal, back, mode = '', focus } = {}) {
  dialog.dataset.mode = mode;
  $('editor-title').textContent = title;
  fields.replaceChildren();
  message($('editor-error'));
  const submit = build(fields);
  saveButton.hidden = !submit;
  removeButton.hidden = !removal;
  removeButton.textContent = removal?.label ?? 'Remove';
  backButton.hidden = !back;
  $('editor-actions').hidden = !submit && !removal && !back;
  editor = { submit, removal, back };
  if (!dialog.open) dialog.showModal();
  dialog.scrollTop = 0;
  (focus?.(fields) ?? fields.querySelector('input:not([type="checkbox"]),select,textarea'))?.focus();
}

$('editor-form').addEventListener('submit', async (event) => {
  event.preventDefault();
  if (editor.submit && await editor.submit()) dialog.close();
});
$('close-editor').addEventListener('click', () => dialog.close());
backButton.addEventListener('click', () => editor.back?.());
removeButton.addEventListener('click', async () => {
  const removal = editor.removal;
  if (removal && confirm(removal.prompt) && await removal.run($('editor-error'))) dialog.close();
});

function editSharedPage(page) {
  openEditor('Shared page settings', (container) => {
    let name;
    if (shared.admin) {
      name = input({ required: '', maxlength: '48', value: page.name });
      container.append(field('Page name', name));
    }
    container.append(element('p', { class: 'help' }, shared.admin
      ? 'Everyone signed in to Overlook sees and edits this page. Turn it off or back it up in Settings.'
      : 'Everyone signed in to Overlook sees and edits this page. The admin can rename it or turn it off.'));
    const columns = select([['1', 'One'], ['2', 'Two'], ['3', 'Three'], ['4', 'Four']], String(page.columns));
    container.append(field('Columns', columns));
    const readContext = pagePlaceEditor(container, page, connectors(page));
    return async () => {
      const context = readContext();
      const renamed = name && name.value.trim() !== page.name;
      if (renamed && !await saveShared('PUT', '/api/shared-page/settings', { enabled: true, name: name.value.trim() }, $('editor-error'))) {
        return false;
      }
      return saveSharedLayout(page, {
        columns: Number(columns.value), place: context.place ?? null, timeZone: context.timeZone ?? '',
      }, $('editor-error'));
    };
  });
}

function editPage(page) {
  if (page?.shared) {
    editSharedPage(page);
    return;
  }
  const id = page?.id ?? newID('p-');
  const removal = page && dashboard.pages.length > 1 ? {
    label: 'Remove page', prompt: `Remove ${page.name} and its widgets?`,
    run: (target) => save((data) => { data.pages = data.pages.filter((item) => item.id !== id); }, target),
  } : null;
  openEditor(page ? 'Page settings' : 'Add page', (container) => {
    const name = input({ required: '', maxlength: '48', value: page?.name ?? '' });
    const columns = select([['1', 'One'], ['2', 'Two'], ['3', 'Three'], ['4', 'Four']], String(page?.columns ?? 3));
    container.append(field('Page name', name), field('Columns', columns));
    const readContext = pagePlaceEditor(container, page, connectors());
    return async () => {
      const updated = await save((data) => {
        const target = data.pages.find((item) => item.id === id);
        const settings = { name: name.value.trim(), columns: Number(columns.value), ...readContext() };
        if (target) Object.assign(target, settings);
        else data.pages.push({ id, ...settings, widgets: [] });
      }, $('editor-error'));
      if (updated) location.hash = `page-${id}`;
      return updated;
    };
  }, { removal });
}

function chooseWidget(page, previousKind) {
  openEditor('Add widget', (container) => {
    if (page.shared) {
      container.append(element('p', { class: 'help' },
        'Everyone signed in can see and change shared widgets. Widgets that use one person’s private connections stay on personal pages.'));
    }
    return widgetGallery(container, (kind) => editWidget(page, kind), page.shared ? (kind) => sharedKinds.has(kind) : undefined);
  }, {
    mode: 'widget-gallery',
    focus: (container) => container.querySelector(previousKind ? `[data-widget-kind="${previousKind}"]` : '.gallery-option'),
  });
}

function editWidget(page, kind, widget) {
  const version = widget && page.shared ? sharedVersion(widget.id) : 0;
  const removal = widget ? {
    label: 'Remove widget', prompt: page.shared ? `Remove ${widget.title} from the shared page for everyone?` : `Remove ${widget.title}?`,
    run: (target) => page.shared
      ? saveShared('DELETE', `/api/shared-page/widgets/${encodeURIComponent(widget.id)}`, { version }, target)
      : save((data) => {
        const list = data.pages.find((item) => item.id === page.id);
        list.widgets = list.widgets.filter((item) => item.id !== widget.id);
      }, target),
  } : null;
  openEditor(widget ? 'Edit widget' : `Add ${widgetName(kind)}`, (container) => {
    const read = widgetEditor(container, widget ?? { kind }, connectors(page));
    if (page.shared) {
      return () => widget
        ? saveShared('PUT', `/api/shared-page/widgets/${encodeURIComponent(widget.id)}`, { version, widget: { id: widget.id, ...read() } }, $('editor-error'))
        : saveShared('POST', '/api/shared-page/widgets', { id: newID('w-'), ...read() }, $('editor-error'));
    }
    return () => save((data) => {
      const target = data.pages.find((item) => item.id === page.id);
      const next = { id: widget?.id ?? newID('w-'), ...read() };
      if (widget) target.widgets[target.widgets.findIndex((item) => item.id === widget.id)] = next;
      else target.widgets.push(next);
    }, $('editor-error'));
  }, { removal, back: widget ? undefined : () => chooseWidget(page, kind) });
}

function pageFromTemplate(data) {
  const selfContained = new Set(['links', 'notes', 'tasks', 'clock', 'calendar', 'apps', 'app-health', 'agenda', 'timer']);
  const connectors = new Set(['weather', 'map', 'route', 'feed', 'headlines', 'tidings', 'imvault', 'folkweave', 'songstead', 'witmoot', 'countdown', 'photo', 'task-list']);
  if (!data || data.version !== 1 || !Number.isInteger(data.columns) || data.columns < 1 || data.columns > 4 ||
      !Array.isArray(data.widgets) || data.widgets.length > 24) {
    throw new Error('Choose a valid Overlook page template.');
  }
  if (dashboard.pages.length >= 8) throw new Error('Remove a page before importing another.');
  const widgets = data.widgets.map((slot) => {
    if (!slot || (!selfContained.has(slot.kind) && !connectors.has(slot.kind)) ||
        (slot.wide !== undefined && typeof slot.wide !== 'boolean')) {
      throw new Error('The template contains an unknown widget or layout.');
    }
    const widget = {id: newID('w-'), kind: slot.kind, title: widgetName(slot.kind), wide: Boolean(slot.wide)};
    if (connectors.has(slot.kind)) widget.needsSetup = true;
    if (slot.kind === 'timer') widget.timer = {minutes: 5};
    return widget;
  });
  return {id: newID('p-'), name: 'Imported page', columns: data.columns, widgets};
}

function settings() {
  openEditor('Settings', (container) => {
    const theme = select([['system', 'System'], ['light', 'Light'], ['dark', 'Dark']], dashboard.theme);
    const palettes = document.documentElement.dataset.palettes.split(' ').filter(Boolean);
    const palette = select(palettes.map((name) => [name, name[0].toUpperCase() + name.slice(1)]), dashboard.palette ?? 'sage');
    const provider = select(searchProviders.map(({ id, name }) => [id, name]), dashboard.search);
    const url = input({ value: dashboard.searchUrl ?? '', maxlength: '2048', spellcheck: 'false' });
    const custom = field('Search address', url, 'Add {query} where the search terms go, for example https://search.example/?q={query}.');
    function showCustom() {
      custom.hidden = Boolean(searchProviders.find(({ id }) => id === provider.value).address);
      url.required = !custom.hidden;
    }
    provider.addEventListener('change', showCustom);
    showCustom();
    const backup = element('a', { class: 'button quiet', href: '/api/export', download: 'overlook.json' }, 'Download backup');
    const upload = input({ id: 'dashboard-backup-file', type: 'file', accept: '.json,application/json', hidden: '' });
    upload.addEventListener('change', async () => {
      const file = upload.files[0];
      upload.value = '';
      if (!file) return;
      try {
        if (file.size > 256 * 1024) throw new Error('Choose an Overlook backup under 256 KiB.');
        const imported = JSON.parse(await file.text());
        if (!imported || Array.isArray(imported) || typeof imported !== 'object') throw new Error('Choose an Overlook backup.');
        if (!dialog.open || editor.submit !== submit || !confirm('Replace this dashboard with the backup?')) return;
        const updated = await save((data) => ({ ...imported, revision: data.revision }), $('editor-error'));
        if (updated) dialog.close();
      } catch (error) {
        message($('editor-error'), error instanceof SyntaxError ? 'Choose a valid Overlook backup.' : error.message);
      }
    });
    const actions = element('div', { class: 'preferences-actions' }, backup,
      button('Restore backup', () => upload.click()), upload);
    const shownPage = currentPage();
    const pageTemplate = element('a', {
      class: 'button quiet', download: 'overlook-page.json',
      href: shownPage.shared ? '/api/shared-page/template' : `/api/pages/${encodeURIComponent(shownPage.id)}/template`,
    }, 'Download page template');
    const templateFile = input({ id: 'page-template-file', type: 'file', accept: '.json,application/json', hidden: '' });
    templateFile.addEventListener('change', async () => {
      const file = templateFile.files[0];
      templateFile.value = '';
      if (!file) return;
      try {
        if (file.size > 8192) throw new Error('Choose an Overlook page template under 8 KiB.');
        const data = JSON.parse(await file.text());
        const page = pageFromTemplate(data);
        if (!dialog.open || editor.submit !== submit) return;
        if (await save((draft) => { draft.pages.push(page); }, $('editor-error'))) {
          dialog.close();
          location.hash = `page-${page.id}`;
        }
      } catch (error) {
        message($('editor-error'), error instanceof SyntaxError ? 'Choose a valid Overlook page template.' : error.message);
      }
    });
    actions.append(pageTemplate, button('Import page template', () => templateFile.click()), templateFile);
    container.append(element('p', { class: 'help' }, 'Page templates share the layout and widget types. Import a template to add a new page.'));
    container.append(field('Theme', theme), field('Colors', palette), field('Search provider', provider), custom);
    const readProviders = providerEditor(container, connectors());
    if ($('settings').hasAttribute('data-terminal-access')) {
      actions.append(element('a', { class: 'button quiet', href: '/settings/terminal' }, 'Terminal access'));
    }
    if ($('settings').hasAttribute('data-calendar-access')) {
      actions.append(element('a', { class: 'button quiet', href: '/settings/calendars' }, 'Calendar connections'));
    }
    if ($('settings').hasAttribute('data-imvault-access')) {
      actions.append(element('a', { class: 'button quiet', href: '/settings/imvault' }, 'Imvault connection'));
    }
    for (const [app, name] of [['folkweave', 'Folkweave'], ['songstead', 'Songstead'], ['witmoot', 'Witmoot']]) {
      if ((document.body.dataset.hubs ?? '').split(' ').includes(app)) {
        actions.append(element('a', { class: 'button quiet', href: `/settings/${app}` }, `${name} connection`));
      }
    }
    container.append(actions);
    const readShared = shared?.admin ? sharedSettings(container, () => dialog.open && editor.submit === submit) : null;
    async function submit() {
      const saved = await save((data) => {
        data.theme = theme.value;
        data.palette = palette.value;
        data.search = provider.value;
        data.searchUrl = custom.hidden ? '' : url.value.trim();
        data.providers = readProviders();
      }, $('editor-error'));
      const next = readShared?.();
      if (!saved || !next || (next.enabled === shared.enabled && next.name === shared.name)) return saved;
      return saveShared('PUT', '/api/shared-page/settings', next, $('editor-error'));
    }
    return submit;
  });
}

function sharedSettings(container, stillOpen) {
  const enabled = input({ type: 'checkbox', ...(shared.enabled ? { checked: '' } : {}) });
  const name = input({ required: '', maxlength: '48', value: shared.name });
  const backup = element('a', { class: 'button quiet', href: '/api/shared-page/export', download: 'overlook-shared-page.json' }, 'Download shared page backup');
  const upload = input({ id: 'shared-backup-file', type: 'file', accept: '.json,application/json', hidden: '' });
  upload.addEventListener('change', async () => {
    const file = upload.files[0];
    upload.value = '';
    if (!file) return;
    try {
      if (file.size > 256 * 1024) throw new Error('Choose a shared page backup under 256 KiB.');
      const imported = JSON.parse(await file.text());
      if (!imported || Array.isArray(imported) || typeof imported !== 'object') throw new Error('Choose an Overlook shared page backup.');
      if (!stillOpen() || !confirm('Replace the shared page for everyone with this backup?')) return;
      if (await saveShared('PUT', '/api/shared-page/restore', { revision: shared.revision, backup: imported }, $('editor-error'))) dialog.close();
    } catch (error) {
      message($('editor-error'), error instanceof SyntaxError ? 'Choose a valid Overlook shared page backup.' : error.message);
    }
  });
  container.append(element('fieldset', { class: 'shared-settings' }, element('legend', {}, 'Shared page'),
    element('label', { class: 'wide-toggle' }, enabled, ' Show a shared page to everyone signed in'),
    field('Shared page name', name, 'Turning the page off keeps its widgets for later.'),
    element('div', { class: 'preferences-actions' }, backup, button('Restore shared page backup', () => upload.click()), upload)));
  return () => ({ enabled: enabled.checked, name: name.value.trim() });
}

async function move(page, id, target, focusLabel) {
  if (target < 0 || target >= page.widgets.length) return;
  const reorder = (list) => {
    const [widget] = list.splice(list.findIndex((item) => item.id === id), 1);
    list.splice(target, 0, widget);
  };
  let updated;
  if (page.shared) {
    const widgets = [...page.widgets];
    reorder(widgets);
    updated = await saveSharedLayout({ ...page, widgets });
  } else {
    updated = await save((data) => { reorder(data.pages.find((item) => item.id === page.id).widgets); });
  }
  if (updated && focusLabel) {
    const card = grid.querySelector(`[data-id="${id}"]`);
    const choices = [...card.querySelectorAll('button:not(:disabled)')];
    (choices.find((control) => control.textContent === focusLabel) ?? choices.at(-1))?.focus();
  }
}

function cardFor(page, widget, position) {
  const titleID = `title-${widget.id}`;
  const edit = button('Edit', () => editWidget(page, widget.kind, widget), { 'aria-label': `Edit ${widget.title}` });
  const header = element('div', { class: 'card-heading' }, element('h2', { id: titleID }, widget.title), edit);
  const body = element('div', { class: 'card-body' });
  const card = element('article', {
    class: widget.wide ? 'card wide' : 'card', 'data-id': widget.id, 'aria-labelledby': titleID,
  }, header, body);
  if (widget.needsSetup) body.append(element('p', { class: 'empty' }, 'Choose Edit to set up this widget.'));
  else if (page.shared) {
    widgetBody(body, widget, async (update) => {
      const next = structuredClone(widget);
      update(next);
      return saveShared('PUT', `/api/shared-page/widgets/${encodeURIComponent(widget.id)}`, { version: sharedVersion(widget.id), widget: next });
    }, connectors(page));
  } else widgetBody(body, widget, async (update) => save((data) => {
    update(data.pages.find((item) => item.id === page.id).widgets.find((item) => item.id === widget.id));
  }), connectors(page));
  const change = page.shared ? shared.widgets?.[widget.id] : null;
  if (change) {
    const at = new Date(change.changedAt);
    card.append(element('p', { class: 'changed' }, `Changed by ${change.changedBy}, `,
      element('time', { datetime: at.toISOString() }, changedFormat.format(at))));
  }
  if (!arranging) return card;

  header.draggable = true;
  header.addEventListener('dragstart', (event) => {
    dragged = widget.id;
    event.dataTransfer.setData('text/plain', widget.id);
    event.dataTransfer.effectAllowed = 'move';
  });
  header.addEventListener('dragend', () => {
    dragged = null;
    grid.querySelectorAll('.drop').forEach((item) => item.classList.remove('drop'));
  });
  card.addEventListener('dragover', (event) => {
    if (!dragged || dragged === widget.id) return;
    event.preventDefault();
    event.dataTransfer.dropEffect = 'move';
    card.classList.add('drop');
  });
  card.addEventListener('dragleave', (event) => {
    if (!card.contains(event.relatedTarget)) card.classList.remove('drop');
  });
  card.addEventListener('drop', (event) => {
    if (!dragged) return;
    event.preventDefault();
    card.classList.remove('drop');
    if (dragged !== widget.id) void move(page, dragged, position);
    dragged = null;
  });
  const earlier = button('Earlier', () => move(page, widget.id, position - 1, 'Earlier'), { 'aria-label': `Move ${widget.title} earlier` });
  const later = button('Later', () => move(page, widget.id, position + 1, 'Later'), { 'aria-label': `Move ${widget.title} later` });
  earlier.disabled = position === 0;
  later.disabled = position === page.widgets.length - 1;
  card.append(element('div', { class: 'order-controls' }, earlier, later));
  return card;
}

function render() {
  const page = currentPage();
  const widgets = page.widgets ?? [];
  document.documentElement.dataset.theme = dashboard.theme;
  document.documentElement.dataset.palette = dashboard.palette ?? 'sage';
  document.title = `${page.name} | Overlook`;
  $('page-title').textContent = page.name;
  message($('page-context'), [page.shared ? 'Shared with everyone signed in' : '', page.place?.label, page.timeZone].filter(Boolean).join(' · '));
  $('arrange').setAttribute('aria-pressed', String(arranging));
  $('arrange').textContent = arranging ? 'Done arranging' : 'Arrange';
  $('arrange').disabled = widgets.length < 2 && !arranging;
  $('add-widget').disabled = widgets.length >= 24;
  grid.dataset.columns = page.columns;
  grid.classList.toggle('arranging', arranging);
  $('pages').replaceChildren(...dashboard.pages.map((item) => element('a', {
    class: 'button page', href: `#page-${item.id}`, ...(!page.shared && page.id === item.id ? { 'aria-current': 'page' } : {}),
  }, item.name)));
  const household = sharedPage();
  if (household) {
    $('pages').append(element('a', {
      class: 'button page shared-tab', href: '#shared', ...(page.shared ? { 'aria-current': 'page' } : {}),
    }, household.name, ' ', element('span', { class: 'page-badge' }, 'Shared')));
  }
  if (dashboard.pages.length < 8) $('pages').append(button('Add page', () => editPage(), { class: 'button new-page' }));
  grid.replaceChildren(...widgets.map((widget, index) => cardFor({ ...page, widgets }, widget, index)));
  if (!widgets.length) grid.append(element('p', { class: 'empty wide-empty' }, 'Add a widget to this page.'));
  updateClocks($('today'), currentPage().timeZone);
}

$('settings').addEventListener('click', settings);
$('edit-page').addEventListener('click', () => editPage(currentPage()));
$('add-widget').addEventListener('click', () => chooseWidget(currentPage()));
$('arrange').addEventListener('click', () => {
  arranging = !arranging;
  render();
});

// Show other people's shared page changes without interrupting an edit in progress.
async function refreshShared() {
  if (saving || dialog.open || $('day-view').open || arranging) return;
  if (grid.contains(document.activeElement) && document.activeElement.matches('input, textarea, select')) return;
  try {
    const next = await request('/api/shared-page');
    if (next.revision === shared?.revision) return;
    shared = next;
    render();
  } catch {
    // Try again at the next interval.
  }
}

function updateSearchLabel() {
  const option = searchTarget.selectedOptions[0];
  const label = option.dataset.url ? `Search ${option.textContent}` : 'Search the web';
  $('query-label').textContent = label;
  $('query').placeholder = label;
}

searchTarget?.addEventListener('change', updateSearchLabel);
$('search').addEventListener('submit', (event) => {
  if (!dashboard) return;
  event.preventDefault();
  const query = $('query').value.trim();
  if (!query) return;
  const appURL = searchTarget?.selectedOptions[0]?.dataset.url;
  if (appURL) {
    const destination = new URL(appURL);
    destination.searchParams.set('q', query);
    location.assign(destination.href);
    return;
  }
  const template = searchProviders.find(({ id }) => id === dashboard.search)?.address ?? dashboard.searchUrl;
  if (!template) return;
  location.assign(template.replace('{query}', encodeURIComponent(query)));
});
window.addEventListener('hashchange', () => {
  if (!dashboard || (location.hash && !location.hash.startsWith('#page-') && location.hash !== '#shared')) return;
  arranging = false;
  render();
  if (location.hash && document.activeElement === document.body) {
    $('pages').querySelector('[aria-current]')?.focus();
  }
});

try {
  [dashboard, connectorChoices, taskSources, searchProviders, calendarSources, shared] = await Promise.all([
    request('/api/dashboard'), request('/api/providers'), request('/api/task-sources'), request('/api/search-providers'),
    $('settings').hasAttribute('data-calendar-access') ? request('/api/calendar-sources').catch(() => []) : [],
    sharedAccess ? request('/api/shared-page').catch(() => null) : null,
  ]);
  dayView({
    pages: () => [...dashboard.pages, sharedPage()].filter(Boolean),
    save: ({ page, widget }, update, status) => {
      if (page.shared) {
        const next = structuredClone(widget);
        try { update(next); } catch (error) { message(status, error.message); return false; }
        return saveShared('PUT', '/api/shared-page/widgets/' + encodeURIComponent(widget.id),
          { version: sharedVersion(widget.id), widget: next }, status);
      }
      return save(data => {
        update(data.pages.find(p => p.id === page.id).widgets.find(w => w.id === widget.id));
      }, status);
    },
    jump: ({ page, widget }) => {
      const target = page.shared ? '#shared' : '#page-' + page.id;
      function focusCard() {
        const card = [...grid.children].find(c => c.dataset.id === widget.id);
        if (!card) return;
        card.tabIndex = -1;
        card.focus();
        card.scrollIntoView({ block: 'center' });
      }
      if (location.hash === target) focusCard();
      else {
        window.addEventListener('hashchange', focusCard, { once: true });
        location.hash = target;
      }
    },
  });
  $('settings').disabled = false;
  $('edit-page').disabled = false;
  if (searchTarget) {
    $('search-scope').hidden = false;
    updateSearchLabel();
  }
  render();
  setInterval(() => {
    updateClocks($('today'), currentPage().timeZone);
    refreshTimers();
  }, 1000);
  setInterval(refreshAgendas, 60 * 1000);
  setInterval(refreshWeather, 5 * 60 * 1000);
  setInterval(refreshAppHealth, 60 * 1000);
  if (sharedAccess) setInterval(refreshShared, 60 * 1000);
} catch {
  message($('status'), 'Could not load your dashboard. Reload the page to try again.');
}
