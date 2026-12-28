// SPDX-License-Identifier: AGPL-3.0-or-later

import { button, element, field, input, refreshable } from './dom.js';

// Folkweave, Songstead, and Witmoot widgets read the member's own account through a
// read-only key kept by Overlook. Everything they show is plain text.

const postTime = new Intl.DateTimeFormat(undefined, { dateStyle: 'medium', timeStyle: 'short' });
const eventTime = new Intl.DateTimeFormat(undefined, { weekday: 'short', month: 'short', day: 'numeric', hour: 'numeric', minute: '2-digit' });

const appNames = { folkweave: 'Folkweave', songstead: 'Songstead', witmoot: 'Witmoot' };

function limitEditor(app, noun, max, fallback) {
  return (container, widget) => {
    const limit = input({ type: 'number', min: '1', max: String(max), required: '', value: widget.limit ?? fallback });
    container.append(field(`${noun} to show`, limit),
      element('p', { class: 'help' }, 'Read with the key connected in ',
        element('a', { href: `/settings/${app}` }, `${appNames[app]} settings`), '. Only you see it.'));
    return () => ({ limit: limit.valueAsNumber });
  };
}

export const folkweaveEditor = limitEditor('folkweave', 'Posts', 20, 5);
export const songsteadEditor = limitEditor('songstead', 'Songs', 20, 5);
export const witmootEditor = limitEditor('witmoot', 'Conversations', 20, 5);

function plural(n, one, many) {
  return n === 1 ? `1 ${one}` : `${n} ${many}`;
}

function counts(post) {
  const parts = [];
  if (post.photos && !post.photo) parts.push(plural(post.photos, 'photo', 'photos'));
  if (post.photo && post.photos > 1) parts.push(`${post.photos - 1} more ${post.photos === 2 ? 'photo' : 'photos'}`);
  if (post.clips) parts.push(plural(post.clips, 'clip', 'clips'));
  if (post.replies) parts.push(plural(post.replies, 'reply', 'replies'));
  if (post.poll) parts.push('Poll');
  return parts;
}

export function folkweavePost(post) {
  const who = post.repostOf ? `${post.author} reposted ${post.repostOf}` : post.author;
  const created = new Date(post.createdAt);
  const head = element('div', { class: 'hub-post-head' }, element('strong', {}, who),
    element('time', { datetime: created.toISOString() }, postTime.format(created)));
  const text = element('a', { class: 'hub-post-text', href: post.url, rel: 'noreferrer' }, post.text || 'Open the post');
  const item = element('li', { class: 'hub-post' }, head, text);
  if (post.event) {
    const starts = new Date(post.event.startsAt);
    item.append(element('p', { class: 'hub-event' }, `${post.event.title}, `,
      element('time', { datetime: starts.toISOString() }, eventTime.format(starts))));
  }
  if (post.photo) {
    item.append(element('img', { class: 'hub-photo', src: post.photo.thumbnail, alt: post.photo.alt || '', loading: 'lazy', decoding: 'async',
      width: String(post.photo.width), height: String(post.photo.height) }));
  }
  const details = counts(post);
  if (details.length) item.append(element('p', { class: 'tidings-story-meta' }, ...details.map((part) => element('span', {}, part))));
  return item;
}

export function queueSong(song) {
  const title = element('a', { href: song.link, rel: 'noreferrer' }, song.title);
  const meta = element('div', { class: 'tidings-story-meta' });
  if (song.artist) meta.append(element('span', {}, song.artist));
  meta.append(element('span', {}, song.serviceName));
  if (song.status === 'revisit') meta.append(element('span', {}, song.statusName));
  return element('li', {}, title, meta);
}

export function unreadThread(thread) {
  return element('li', {}, element('a', { href: thread.url, rel: 'noreferrer' }, thread.title),
    element('div', { class: 'tidings-story-meta' }, element('span', {}, thread.board), element('span', {}, `${thread.unread} new`)));
}

export function unreadMention(mention) {
  const created = new Date(mention.createdAt);
  return element('li', { class: 'hub-mention' }, element('a', { href: mention.url, rel: 'noreferrer' }, `${mention.author} mentioned you in ${mention.title}`),
    element('div', { class: 'tidings-story-meta' }, element('span', {}, mention.board),
      element('time', { datetime: created.toISOString() }, postTime.format(created))));
}

export function unreadSummary(data) {
  if (!data.conversations && !data.mentions) return '';
  return [
    data.conversations && `${plural(data.replies, 'unread reply', 'unread replies')} in ${plural(data.conversations, 'conversation', 'conversations')}`,
    data.mentions && plural(data.mentions, 'mention', 'mentions'),
  ].filter(Boolean).join(', ');
}

// hubWidget loads one widget's JSON and draws it, with the same loading,
// error and refresh behavior as the other connector widgets.
function hubWidget({ app, name, label, empty, draw, summary = () => '' }) {
  return (container, widget) => {
    const status = element('p', { class: 'empty', role: 'status' });
    const lead = element('p', { class: 'hub-summary', hidden: '' });
    const list = element('ul', { class: 'headlines hub-list', 'aria-label': label });
    const link = element('a', { rel: 'noreferrer', hidden: '' }, `Open ${name}`);
    const settings = element('a', { href: `/settings/${app}`, hidden: '' }, `${name} settings`);
    const refresh = button('Refresh', load);
    container.append(status, lead, list, element('div', { class: 'connector-actions' }, link, settings, refresh));

    async function load(quiet) {
      if (refresh.disabled) return;
      refresh.disabled = true;
      if (quiet !== true) {
        status.textContent = 'Loading…';
        status.hidden = false;
      }
      let failure = `Could not load your ${label.toLowerCase()}.`;
      try {
        const response = await fetch(`/api/${app}/${encodeURIComponent(widget.id)}`, { cache: 'no-store' });
        const data = await response.json();
        if (!response.ok) {
          failure = data.error || failure;
          throw new Error(`${name} request failed`);
        }
        const { items, more } = draw(data);
        list.replaceChildren(...items);
        lead.textContent = summary(data);
        lead.hidden = !lead.textContent;
        link.href = data.url ?? data.unreadUrl;
        link.textContent = more || `Open ${name}`;
        link.hidden = false;
        settings.hidden = true;
        status.textContent = items.length ? '' : empty;
        status.hidden = items.length > 0;
      } catch {
        if (quiet === true) return;
        list.replaceChildren();
        lead.hidden = true;
        link.hidden = true;
        settings.hidden = false;
        status.textContent = failure;
      } finally {
        refresh.disabled = false;
      }
    }

    refreshable(container, load);
    void load();
  };
}

export const folkweaveWidget = hubWidget({
  app: 'folkweave', name: 'Folkweave', label: 'Group timeline', empty: 'No posts yet.',
  draw: (data) => ({ items: data.posts.map(folkweavePost), more: `Open ${data.group}` }),
});

export const songsteadWidget = hubWidget({
  app: 'songstead', name: 'Songstead', label: 'Listening queue', empty: 'Your listening queue is empty.',
  draw: (data) => ({
    items: data.items.map(queueSong),
    more: data.total > data.items.length ? `${data.total - data.items.length} more in your queue` : 'Open your queue',
  }),
});

export const witmootWidget = hubWidget({
  app: 'witmoot', name: 'Witmoot', label: 'Unread replies', empty: 'Nothing unread in Witmoot.', summary: unreadSummary,
  draw: (data) => ({
    items: [...data.threads.map(unreadThread), ...data.mentioned.map(unreadMention)],
    more: data.conversations > data.threads.length ? `${data.conversations - data.threads.length} more in Unread replies` : 'Open Unread replies',
  }),
});
