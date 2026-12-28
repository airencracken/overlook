// SPDX-License-Identifier: AGPL-3.0-or-later
import assert from 'node:assert/strict';
import test from 'node:test';
import { firstWeather, isNew, openTasks } from '../../internal/dashboard/static/today.js';
import { unreadSummary } from '../../internal/dashboard/static/hubs.js';

test('only what arrived after the last visit is new', () => {
  assert.equal(isNew(5000, 0), false, 'a first visit marks nothing');
  assert.equal(isNew(NaN, 4), false, 'an unknown time is not new');
  for (let since = 1; since < 50; since++) {
    for (let at = 0; at < 60000; at += 500) assert.equal(isNew(at, since), at > since * 1000);
  }
});

test('Today lists open checklist items and only tasks that are due', () => {
  const page = { id: 'p' };
  const list = { id: 'a', kind: 'tasks', tasks: [{ text: 'Done', done: true }, { text: 'Open', done: false }] };
  const external = { id: 'b', kind: 'task-list' };
  const entries = [
    { page, widget: external, data: [{ text: 'Late', due: '2026-12-26T10:00:00Z' }, { text: 'Now', due: '2026-12-27' },
      { text: 'Later', due: '2026-12-28' }, { text: 'Someday' }] },
    { page, widget: external }, { page, widget: external, data: { error: 'no' } },
    { page, widget: list }, { page, widget: { id: 'c', kind: 'tasks' } },
  ];
  const tasks = openTasks(entries, '2026-12-27');
  assert.deepEqual(tasks.map(({ text, index, due }) => [text, index, due]),
    [['Open', 1, undefined], ['Late', undefined, 'Was due 2026-12-26'], ['Now', undefined, 'Due today']]);
});

test('Today shows the first weather widget that is set up', () => {
  const entry = (id, more) => ({ widget: { id, kind: 'weather', ...more } });
  assert.equal(firstWeather([entry('a', { needsSetup: true }), { widget: { kind: 'notes' } }, entry('b'), entry('c')]).widget.id, 'b');
  assert.equal(firstWeather([]), undefined);
});

test('the reply summary leaves out what is zero', () => {
  assert.equal(unreadSummary({ replies: 4, conversations: 1, mentions: 0 }), '4 unread replies in 1 conversation');
  assert.equal(unreadSummary({ replies: 0, conversations: 0, mentions: 1 }), '1 mention');
  assert.equal(unreadSummary({ replies: 1, conversations: 1, mentions: 2 }), '1 unread reply in 1 conversation, 2 mentions');
  assert.equal(unreadSummary({ replies: 0, conversations: 0, mentions: 0 }), '');
});
