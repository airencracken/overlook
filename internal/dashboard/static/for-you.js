// SPDX-License-Identifier: AGPL-3.0-or-later

import { element } from './dom.js';

// What people in the household sent or said to the viewer, from every app,
// as one list. Everything here is plain text another member wrote.

export const forYouApps = ['tidings', 'folkweave', 'songstead'];

const names = { tidings: 'Tidings', folkweave: 'Folkweave', songstead: 'Songstead', witmoot: 'Witmoot' };
const shortList = 6;
const sentTime = new Intl.DateTimeFormat(undefined, { dateStyle: 'medium', timeStyle: 'short' });

// lists holds each app's list, and witmoot its unread replies and mentions.
// Newest comes first, whichever app it is from.
export function forYouItems(lists, witmoot) {
  const items = Object.entries(lists).flatMap(([app, list]) => list.items.map((item) => ({ ...item, app })));
  for (const mention of witmoot?.mentioned ?? []) {
    items.push({ app: 'witmoot', kind: 'mention', from: mention.author, text: '', about: mention.title, at: mention.createdAt, url: mention.url });
  }
  return items.sort((a, b) => Date.parse(b.at) - Date.parse(a.at) || a.url.localeCompare(b.url));
}

// A Witmoot link ends in the post it opens, such as #post-31.
function postIn(url) {
  const link = new URL(url);
  return { topic: link.pathname, post: Number(link.hash.replace('#post-', '')) };
}

// repliesBeyond leaves the mentions out of Witmoot's replies, since they are
// listed for you, with every conversation where nothing else is unread.
export function repliesBeyond(witmoot) {
  const mentions = witmoot.mentioned.map((mention) => postIn(mention.url));
  const covered = witmoot.threads.filter((thread) => {
    const first = postIn(thread.url);
    return mentions.filter(({ topic, post }) => topic === first.topic && post >= first.post).length === thread.unread;
  });
  return {
    ...witmoot, mentioned: [], mentions: 0, threads: witmoot.threads.filter((thread) => !covered.includes(thread)),
    conversations: witmoot.conversations - covered.length,
    replies: covered.reduce((left, thread) => left - thread.unread, witmoot.replies),
  };
}

// unsentStories leaves out of the unread shelf the stories listed for you.
export function unsentStories(tidings, list) {
  const sent = new Set((list?.items ?? []).map(({ url }) => new URL(url).pathname));
  return { ...tidings, stories: tidings.stories.filter(({ url }) => !sent.has(new URL(url).pathname)) };
}

const deeds = {
  reply: () => 'replied to your post',
  followed: () => 'replied in a discussion you follow',
  story: () => 'sent you a story',
  song: ({ group }) => (group ? `sent a song to ${group}` : 'sent you a song'),
  comment: () => 'commented on your song',
  answer: () => 'commented on the song they sent you',
  mention: () => 'mentioned you',
};
// What was sent has a name to follow; what was said is followed by its words.
const named = new Set(['story', 'song', 'mention']);

function row(item) {
  const link = (text) => element('a', { class: 'hub-post-text', href: item.url, rel: 'noreferrer' }, text);
  const at = new Date(item.at);
  const parts = [element('p', { class: 'for-you-who' }, element('strong', {}, item.from), ` ${deeds[item.kind](item)}`)];
  if (named.has(item.kind)) {
    if (item.text) parts.push(element('p', { class: 'for-you-words' }, item.text));
    parts.push(link(item.about || 'Open it'));
  } else {
    parts.push(link(item.text || 'Open it'));
    if (item.about) parts.push(element('p', { class: 'for-you-about' }, `On: ${item.about}`));
  }
  parts.push(element('p', { class: 'tidings-story-meta' }, element('span', {}, names[item.app]),
    element('time', { datetime: at.toISOString() }, sentTime.format(at))));
  return element('li', { class: 'hub-post' }, ...parts);
}

// forYouCard returns the parts of the card, or null with nothing to show.
// unread names the apps that could not be asked, places the page in each app
// where its items wait and whether it has more there, and shown.all remembers
// that the list was opened up.
export function forYouCard(items, { unread = [], places = {}, shown = {} } = {}) {
  if (!items.length && !unread.length) return null;
  const parts = ['For you'];
  if (items.length) {
    const rows = items.map(row);
    parts.push(element('ul', { class: 'headlines hub-list', 'aria-label': 'Sent or said to you' }, ...rows));
    const rest = shown.all ? [] : rows.slice(shortList);
    if (rest.length) {
      for (const item of rest) item.hidden = true;
      const more = element('button', { class: 'button quiet', type: 'button' }, `Show ${rest.length} more`);
      more.addEventListener('click', () => {
        shown.all = true;
        for (const item of rest) item.hidden = false;
        rest[0].querySelector('a').focus();
        more.remove();
      });
      parts.push(more);
    }
  }
  for (const app of unread) parts.push(element('p', { class: 'help' }, `Could not check ${names[app]}.`));
  // Folkweave's replies leave once its Replies page is marked as seen.
  const apps = Object.keys(places).filter((app) => places[app].more || (app === 'folkweave' && items.some((item) => item.app === app)));
  if (apps.length) {
    parts.push(element('div', { class: 'connector-actions' }, ...apps.map((app) => element('a', { href: places[app].url, rel: 'noreferrer' }, places[app].more ? `More for you in ${names[app]}` : 'New replies in Folkweave'))));
  }
  return parts;
}
