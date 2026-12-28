// SPDX-License-Identifier: AGPL-3.0-or-later

import { button, element, field, input, select } from './dom.js';
import { widgetEditor, widgetBody, updateClocks } from './widgets.js';
import { pagePlaceEditor, refreshWeather } from './place-widgets.js';
import { providerEditor } from './provider-settings.js';
import { widgetGallery, widgetName } from './widget-gallery.js';
import { refreshAgendas, refreshTimers } from './daily-widgets.js';
import { dayView } from './day.js';
import { appNames, todayView } from './today.js';
import { refreshAppHealth } from './app-health.js';
import { arranged, draftChanged, draftFrom, dragCards, layoutCards, moveTo } from './arrange.js';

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
// While arranging, a draft of the page's order and wide widgets, saved
// together on Done. null otherwise.
let arranging = null;
let saving = false;
let dragger = null;
let cardRects = new Map();
let editor = null;
let today = null;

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

// Today is the first thing a signed-in viewer sees. Without sign-in no app
// can connect, so the first page stays the front page.
function onToday() {
  if (location.hash === '#today') return true;
  return location.hash === '' && document.body.hasAttribute('data-today');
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
    actions.append(element('a', { class: 'button quiet', href: '/settings/apps' }, 'Your apps'));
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

function pageKey(page) {
  return page.shared ? 'shared' : page.id;
}

function announce(text) {
  const live = $('arrange-status');
  live.textContent = '';
  // A fresh node each time makes screen readers repeat the same words.
  live.append(element('span', {}, text));
}

// applyDraft shows a changed draft without rebuilding the cards, so their
// contents stay as they are and the layout can animate.
function applyDraft(page, focus) {
  const widgets = arranged(page.widgets, arranging);
  const cards = new Map([...grid.querySelectorAll('.card')].map((card) => [card.dataset.id, card]));
  const active = document.activeElement;
  widgets.forEach((widget, index) => {
    const card = cards.get(widget.id);
    if (!card) return;
    grid.append(card);
    card.classList.toggle('wide', Boolean(widget.wide));
    card.querySelector('[data-arrange="earlier"]').disabled = index === 0;
    card.querySelector('[data-arrange="later"]').disabled = index === widgets.length - 1;
    const size = card.querySelector('[data-arrange="size"]');
    size.setAttribute('aria-pressed', String(Boolean(widget.wide)));
  });
  cardRects = layoutCards(grid, { animate: true });
  const target = focus ?? (grid.contains(active) ? active : null);
  if (target?.disabled) target.closest('.order-controls')?.querySelector('button:not(:disabled)')?.focus();
  else target?.focus();
  updateArrangeButtons(page);
}

function positionText(page, id) {
  const order = arranged(page.widgets, arranging);
  const index = order.findIndex((widget) => widget.id === id);
  return `${order[index].title}, ${index + 1} of ${order.length}.`;
}

function move(page, id, target, focus) {
  arranging = { ...arranging, order: moveTo(arranging.order, id, target) };
  applyDraft(page, focus);
  announce(`Moved ${positionText(page, id)}`);
}

function resize(page, id, control) {
  const wide = new Set(arranging.wide);
  if (wide.has(id)) wide.delete(id);
  else wide.add(id);
  arranging = { ...arranging, wide: [...wide] };
  applyDraft(page, control);
  const widget = page.widgets.find((item) => item.id === id);
  announce(`${widget.title} is ${wide.has(id) ? 'wide' : 'normal width'}.`);
}

function updateArrangeButtons(page) {
  const changed = Boolean(arranging) && draftChanged(page.widgets, arranging);
  $('arrange').textContent = arranging ? (changed ? 'Save arrangement' : 'Done arranging') : 'Arrange';
}

// finishArranging saves the draft once. A conflict means the page changed
// elsewhere: the draft no longer fits, so it is dropped and the message
// stays. Other failures keep the draft so Save can be tried again.
async function finishArranging() {
  const page = currentPage();
  if (!arranging) return;
  if (!draftChanged(page.widgets, arranging)) {
    stopArranging();
    return;
  }
  const draft = arranging;
  let saved;
  if (page.shared) {
    const widgets = arranged(page.widgets, draft);
    saved = await saveSharedLayout({ ...page, widgets }, { wide: widgets.filter(({ wide }) => wide).map(({ id }) => id) });
  } else {
    saved = await save((data) => {
      const target = data.pages.find((item) => item.id === page.id);
      if (target) target.widgets = arranged(target.widgets, draft);
    });
  }
  const now = currentPage();
  if (saved || !now || pageKey(now) !== draft.page || draftFits(now, draft) === false) stopArranging(saved ? 'Arrangement saved.' : '');
}

function draftFits(page, draft) {
  const ids = page.widgets.map(({ id }) => id).sort().join('\n');
  return ids === [...draft.order].sort().join('\n');
}

function startArranging() {
  const page = currentPage();
  arranging = { page: pageKey(page), ...draftFrom(page.widgets) };
  render();
  announce('Arranging. Drag cards or use Earlier, Later and Wide, then save.');
}

function stopArranging(note = '') {
  arranging = null;
  render();
  if (note) announce(note);
}

// cardFor builds one card. page lists the widgets in the order shown;
// source is the page as saved, which the draft is applied to.
function cardFor(page, widget, position, source = page) {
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

  // While arranging, a card's contents cannot be used, so a drag can start
  // anywhere on it, and Edit waits until arranging is done.
  body.inert = true;
  edit.hidden = true;
  header.prepend(element('span', { class: 'grip', 'aria-hidden': 'true', title: 'Drag to move' }));
  const earlier = button('Earlier', () => move(source, widget.id, arranging.order.indexOf(widget.id) - 1, earlier),
    { 'aria-label': `Move ${widget.title} earlier`, 'data-arrange': 'earlier' });
  const later = button('Later', () => move(source, widget.id, arranging.order.indexOf(widget.id) + 1, later),
    { 'aria-label': `Move ${widget.title} later`, 'data-arrange': 'later' });
  const size = button('Wide', () => resize(source, widget.id, size),
    { 'aria-label': `Show ${widget.title} wide`, 'aria-pressed': String(Boolean(widget.wide)), 'data-arrange': 'size' });
  earlier.disabled = position === 0;
  later.disabled = position === page.widgets.length - 1;
  card.append(element('div', { class: 'order-controls' }, earlier, later, size));
  return card;
}

function tabs(page) {
  const today = onToday();
  $('pages').replaceChildren(element('a', {
    class: 'button page', href: '#today', ...(today ? { 'aria-current': 'page' } : {}),
  }, 'Today'), ...dashboard.pages.map((item) => element('a', {
    class: 'button page', href: `#page-${item.id}`, ...(!today && !page.shared && page.id === item.id ? { 'aria-current': 'page' } : {}),
  }, item.name)));
  const household = sharedPage();
  if (household) {
    $('pages').append(element('a', {
      class: 'button page shared-tab', href: '#shared', ...(!today && page.shared ? { 'aria-current': 'page' } : {}),
    }, household.name, ' ', element('span', { class: 'page-badge' }, 'Shared')));
  }
  if (dashboard.pages.length < 8) $('pages').append(button('Add page', () => editPage(), { class: 'button new-page' }));
}

// renderToday draws Today's cards, and leaves the grid alone when they are
// the ones already there.
function renderToday() {
  const cards = today.cards();
  const same = grid.childElementCount === cards.length && cards.every((card, index) => grid.children[index] === card);
  if (!same) {
    const at = [...grid.querySelectorAll('input')].indexOf(document.activeElement);
    grid.replaceChildren(...cards);
    // A finished task leaves the list, so focus moves to the next one.
    if (at >= 0) {
      const checks = [...grid.querySelectorAll('input')];
      (checks[Math.min(at, checks.length - 1)] ?? $('main')).focus({ preventScroll: true });
    }
  }
  cardRects = layoutCards(grid);
}

function render() {
  const page = currentPage();
  document.body.classList.toggle('on-today', onToday());
  if (onToday()) {
    arranging = null;
    dragger?.stop();
    dragger = null;
    document.documentElement.dataset.theme = dashboard.theme;
    document.documentElement.dataset.palette = dashboard.palette ?? 'sage';
    document.title = 'Today | Overlook';
    $('page-title').textContent = 'Today';
    message($('page-context'));
    $('cancel-arrange').hidden = true;
    $('pages').inert = false;
    grid.classList.remove('arranging');
    grid.dataset.columns = '3';
    tabs(page);
    renderToday();
    updateClocks($('today'), page.timeZone);
    return;
  }
  if (arranging && pageKey(page) !== arranging.page) arranging = null;
  const saved = { ...page, widgets: page.widgets ?? [] };
  const widgets = arranging ? arranged(saved.widgets, arranging) : saved.widgets;
  dragger?.stop();
  dragger = null;
  document.documentElement.dataset.theme = dashboard.theme;
  document.documentElement.dataset.palette = dashboard.palette ?? 'sage';
  document.title = `${page.name} | Overlook`;
  $('page-title').textContent = page.name;
  message($('page-context'), [page.shared ? 'Shared with everyone signed in' : '', page.place?.label, page.timeZone].filter(Boolean).join(' · '));
  $('arrange').setAttribute('aria-pressed', String(Boolean(arranging)));
  $('arrange').disabled = !widgets.length && !arranging;
  $('cancel-arrange').hidden = !arranging;
  updateArrangeButtons(saved);
  $('add-widget').disabled = widgets.length >= 24 || Boolean(arranging);
  $('edit-page').disabled = Boolean(arranging);
  $('pages').inert = Boolean(arranging);
  grid.dataset.columns = page.columns;
  grid.classList.toggle('arranging', Boolean(arranging));
  tabs(page);
  grid.replaceChildren(...widgets.map((widget, index) => cardFor({ ...page, widgets }, widget, index, saved)));
  if (!widgets.length) grid.append(element('p', { class: 'empty wide-empty' }, 'Add a widget to this page.'));
  cardRects = layoutCards(grid);
  if (arranging) {
    dragger = dragCards(grid, {
      order: () => arranging.order,
      rects: () => cardRects,
      onMove: (order) => {
        arranging = { ...arranging, order };
        applyDraft(saved);
      },
      onDrop: (order, canceled) => {
        arranging = { ...arranging, order };
        applyDraft(saved);
        announce(canceled ? 'Move canceled.' : 'Order changed. Save arrangement to keep it.');
      },
    });
  }
  updateClocks($('today'), currentPage().timeZone);
}

$('settings').addEventListener('click', settings);
$('edit-page').addEventListener('click', () => editPage(currentPage()));
$('add-widget').addEventListener('click', () => chooseWidget(currentPage()));
$('arrange').addEventListener('click', () => {
  if (arranging) void finishArranging();
  else startArranging();
});
$('cancel-arrange').addEventListener('click', () => stopArranging('Arrangement canceled.'));

// Cards change height as their contents load, and the grid width follows
// the window, so the layout follows both.
let layoutFrame = 0;
const relayout = new ResizeObserver(() => {
  if (layoutFrame || dragger?.active) return;
  layoutFrame = requestAnimationFrame(() => {
    layoutFrame = 0;
    cardRects = layoutCards(grid);
  });
});
relayout.observe(grid);
new MutationObserver((records) => {
  for (const record of records) {
    for (const node of record.addedNodes) if (node.classList?.contains('card')) relayout.observe(node);
    for (const node of record.removedNodes) if (node.classList?.contains('card')) relayout.unobserve(node);
  }
}).observe(grid, { childList: true });
window.addEventListener('beforeunload', (event) => {
  if (arranging && draftChanged(currentPage().widgets ?? [], arranging)) event.preventDefault();
});

// Coming back to Overlook after a minute brings everything up to date.
const returnAge = 60 * 1000;
// Today lists things to deal with, so it is read again at once.
const todayAge = 2 * 1000;
const openAge = 5 * 60 * 1000;
let contentsAt = Date.now();

function refreshContents(age, visit) {
  if (document.hidden || saving || dialog.open || $('day-view').open || arranging) return;
  if (onToday()) {
    if (today.age() > age) void today.load({ visit });
    return;
  }
  if (Date.now() - contentsAt <= age) return;
  contentsAt = Date.now();
  for (const body of grid.querySelectorAll('[data-refreshes]')) body.dispatchEvent(new Event('refresh-contents'));
}

const comeBack = () => { if (today) refreshContents(onToday() ? todayAge : returnAge, true); };
document.addEventListener('visibilitychange', comeBack);
// The Back button can restore the page as it was left.
window.addEventListener('pageshow', (event) => { if (event.persisted) comeBack(); });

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
  const label = option.dataset.label ?? `Search ${option.textContent}`;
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
    const destination = new URL(appURL, location.origin);
    destination.searchParams.set('q', query);
    location.assign(destination.href);
    return;
  }
  const template = searchProviders.find(({ id }) => id === dashboard.search)?.address ?? dashboard.searchUrl;
  if (!template) return;
  location.assign(template.replace('{query}', encodeURIComponent(query)));
});
window.addEventListener('hashchange', () => {
  if (!dashboard || (location.hash && !location.hash.startsWith('#page-') && location.hash !== '#shared' && location.hash !== '#today')) return;
  if (arranging) {
    const dropped = (onToday() || arranging.page !== pageKey(currentPage())) && draftChanged(
      (arranging.page === 'shared' ? sharedPage() : dashboard.pages.find((page) => page.id === arranging.page))?.widgets ?? [], arranging);
    arranging = null;
    if (dropped) message($('status'), 'Your unsaved arrangement was discarded when you changed page.');
  }
  if (onToday() && today.age() > todayAge) void today.load({ visit: true });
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
  const allPages = () => [...dashboard.pages, sharedPage()].filter(Boolean);
  const saveWidget = ({ page, widget }, update, status = $('status')) => {
    if (page.shared) {
      const next = structuredClone(widget);
      try { update(next); } catch (error) { message(status, error.message); return false; }
      return saveShared('PUT', '/api/shared-page/widgets/' + encodeURIComponent(widget.id),
        { version: sharedVersion(widget.id), widget: next }, status);
    }
    return save(data => {
      update(data.pages.find(p => p.id === page.id).widgets.find(w => w.id === widget.id));
    }, status);
  };
  // The paper goes by the reader's week, so it opens in their time zone.
  const zone = Intl.DateTimeFormat().resolvedOptions().timeZone;
  if (zone && $('open-paper')) $('open-paper').href = `/paper?${new URLSearchParams({ zone })}`;
  today = todayView({
    pages: allPages, save: saveWidget, openDay: () => $('open-day').click(),
    changed: () => { if (onToday()) renderToday(); },
  });
  dayView({
    pages: allPages,
    save: saveWidget,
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
  // An app sends the viewer back here once it is connected.
  const connected = new URLSearchParams(location.search).get('connected');
  if (connected !== null) {
    history.replaceState(null, '', `/${location.hash}`);
    if (Object.hasOwn(appNames, connected)) message($('status'), `${appNames[connected]} is connected.`);
  }
  if (onToday()) {
    void today.load({ visit: true }).then(() => {
      // An empty app has no section, which would look like a failure.
      if (Object.hasOwn(appNames, connected ?? '') && onToday() && !today.shows(connected)) {
        message($('status'), `${appNames[connected]} is connected. Nothing is waiting there right now.`);
      }
    });
  }
  render();
  setInterval(() => refreshContents(openAge, false), 60 * 1000);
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
