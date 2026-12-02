// SPDX-License-Identifier: AGPL-3.0-or-later

import { button, element, field, select } from './dom.js';

export function taskListEditor(container, widget, { connectors }) {
  const options = connectors.taskSources.map(({ id, name }) => [id, name]);
  if (widget.provider && !options.some(([id]) => id === widget.provider)) {
    options.push([widget.provider, 'Previously selected source']);
  }
  const source = select([['', 'Choose a source'], ...options], widget.provider ?? '');
  source.required = true;
  container.append(field('Task source', source, options.length
    ? 'This widget reads pending tasks from your configured export.'
    : 'An operator can configure a Taskwarrior or todo.txt export for your account.'));
  return () => ({ provider: source.value });
}

const date = new Intl.DateTimeFormat(undefined, { dateStyle: 'medium' });
const calendarDate = new Intl.DateTimeFormat(undefined, { dateStyle: 'medium', timeZone: 'UTC' });

export function taskList(container, widget, _save, connectors) {
  const source = connectors.taskSources.find(({ id }) => id === widget.provider);
  if (!source) {
    container.append(element('p', { class: 'empty' }, 'Choose an available task source in the widget settings.'));
    return;
  }
  const list = element('ul', { class: 'external-tasks', 'aria-label': 'Pending tasks' });
  const status = element('p', { class: 'empty', role: 'status' });
  const refresh = button('Refresh tasks', load, { class: 'button quiet' });
  container.append(list, status, element('div', { class: 'connector-actions' }, refresh));
  status.textContent = 'Loading tasks…';
  void load();

  async function load() {
    refresh.disabled = true;
    try {
      const response = await fetch(`/api/tasks/${encodeURIComponent(widget.id)}`, { cache: 'no-store' });
      const tasks = await response.json();
      if (!response.ok) {
        status.textContent = tasks.error;
        return;
      }
      list.replaceChildren(...tasks.map((task) => {
        const details = element('span', { class: 'external-task-details' });
        if (task.priority) details.append(element('span', {}, `Priority ${task.priority}`));
        if (task.project) details.append(element('span', {}, task.project));
        if (task.due) {
          const day = task.due.length === 10;
          const timestamp = new Date(task.due);
          details.append(element('time', { datetime: task.due }, `Due ${(day ? calendarDate : date).format(timestamp)}`));
        }
        return element('li', {}, element('span', {}, task.text), details);
      }));
      status.textContent = tasks.length ? '' : 'No pending tasks.';
    } catch {
      status.textContent = 'Could not load the task list.';
    } finally {
      refresh.disabled = false;
    }
  }
}
