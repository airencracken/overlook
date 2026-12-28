// SPDX-License-Identifier: AGPL-3.0-or-later
import assert from 'node:assert/strict';
import test from 'node:test';
import { firstWeather, isNew, openTasks } from '../../internal/dashboard/static/today.js';
import { forYouItems, repliesBeyond, unsentStories } from '../../internal/dashboard/static/for-you.js';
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

const forum = 'https://forum.example';
const thread = (topic, first, unread) => ({ title: `Topic ${topic}`, board: 'Board', unread, url: `${forum}/topics/${topic}#post-${first}` });
const mention = (topic, post, at = '2026-12-28T10:00:00Z') => ({ title: `Topic ${topic}`, board: 'Board', author: 'sam', createdAt: at, url: `${forum}/topics/${topic}#post-${post}` });
const unread = (threads, mentioned, extra = 0) => ({ threads, mentioned, mentions: mentioned.length,
  conversations: threads.length + extra, replies: threads.reduce((sum, one) => sum + one.unread, extra) });

test('For you is newest first across apps', () => {
  const item = (at, url) => ({ kind: 'reply', from: 'sam', text: 'x', about: 'y', at, url });
  const lists = {
    tidings: { items: [item('2026-12-28T09:00:00Z', 'https://t.example/1'), item('2026-12-26T09:00:00Z', 'https://t.example/2')] },
    songstead: { items: [item('2026-12-28T11:00:00Z', 'https://s.example/1')] }, folkweave: { items: [] },
  };
  const witmoot = unread([], [mention(3, 5)]);
  assert.deepEqual(forYouItems(lists, witmoot).map(({ app, url }) => [app, url]), [['songstead', 'https://s.example/1'],
    ['witmoot', `${forum}/topics/3#post-5`], ['tidings', 'https://t.example/1'], ['tidings', 'https://t.example/2']]);
  assert.deepEqual(forYouItems({}, undefined), []);
});

test('replies leave out conversations where only mentions are unread', () => {
  const all = unread([thread(1, 10, 2), thread(2, 20, 1), thread(3, 30, 3)], [mention(1, 10), mention(1, 12), mention(2, 8), mention(3, 31)], 4);
  const rest = repliesBeyond(all);
  assert.deepEqual(rest.threads.map(({ title }) => title), ['Topic 2', 'Topic 3'], 'an earlier mention covers nothing unread');
  assert.deepEqual([rest.conversations, rest.replies, rest.mentions, rest.mentioned], [6, 8, 0, []]);
  assert.equal(all.threads.length, 3, 'the app data was changed');
});

test('nothing unread goes missing between the two cards', () => {
  let seed = 11;
  const random = (n) => { seed = (seed * 48271) % 2147483647; return seed % n; };
  for (let round = 0; round < 300; round++) {
    const threads = Array.from({ length: random(5) }, (_, i) => thread(i, 10, 1 + random(3)));
    const mentioned = threads.flatMap(({ unread: n }, i) => Array.from({ length: n }, (_, k) => k).filter(() => random(2)).map((k) => mention(i, 10 + k)));
    const all = unread(threads, mentioned);
    const rest = repliesBeyond(all);
    for (const [i, one] of threads.entries()) {
      const mine = mentioned.filter(({ url }) => url.startsWith(`${forum}/topics/${i}#`)).length;
      assert.equal(rest.threads.includes(one), mine < one.unread);
    }
    assert.equal(rest.conversations, rest.threads.length);
    assert.equal(rest.replies, rest.threads.reduce((sum, one) => sum + one.unread, 0));
  }
});

test('a story sent to you is not listed as unread too', () => {
  const shelf = { stories: [1, 12].map((id) => ({ url: `https://t.example/news/story/${id}` })) };
  const list = { items: [{ url: 'https://t.example/news/story/1?return_to=%2Fshared' }] };
  assert.deepEqual(unsentStories(shelf, list).stories, [shelf.stories[1]]);
  assert.deepEqual(unsentStories(shelf, undefined).stories, shelf.stories);
});
