// SPDX-License-Identifier: AGPL-3.0-or-later

import { button, element, field, input, refreshable, select } from './dom.js';

const modes = [['on-this-day', 'On this day'], ['album', 'Album']];

// albumRef accepts a pasted album address from Imvault, such as
// https://photos.example/a/summer-2026, or just the part after /a/.
export function albumRef(value) {
  let ref = value.trim();
  const marker = ref.lastIndexOf('/a/');
  if (marker >= 0) ref = ref.slice(marker + 3).split(/[?#/]/)[0];
  try {
    ref = decodeURIComponent(ref);
  } catch {
    // Leave it for the server to refuse.
  }
  return ref.toLowerCase();
}

export function imvaultEditor(container, widget) {
  const mode = select(modes, widget.mode ?? 'on-this-day');
  const album = input({ maxlength: '300', spellcheck: 'false', value: widget.album ?? '' });
  const albumField = field('Album', album, 'Paste the album’s address from Imvault, or the part after /a/. Only your own albums appear.');
  const show = () => {
    albumField.hidden = mode.value !== 'album';
    album.required = mode.value === 'album';
  };
  mode.addEventListener('change', show);
  show();
  container.append(field('Show', mode), albumField,
    element('p', { class: 'help' }, 'Photos come from the Imvault key connected in ',
      element('a', { href: '/settings/imvault' }, 'Imvault settings'), '. Only you see them.'));
  return () => (mode.value === 'album' ? { mode: 'album', album: albumRef(album.value) } : { mode: 'on-this-day' });
}

// collage builds the same markup as Comfylib's ui.Collage, which components.css
// styles. It is decorative; the caption beside it names the photos.
export function collage({ tiles, more, empty }) {
  if (!tiles.length) {
    return element('div', { class: 'comfy-collage comfy-collage-blank', 'aria-hidden': 'true' }, ...(empty ? [element('span', {}, empty)] : []));
  }
  const cover = element('div', { class: 'comfy-collage', 'data-tiles': String(tiles.length), 'aria-hidden': 'true' },
    ...tiles.map((src) => element('span', { class: 'comfy-collage-tile' },
      element('img', { src, alt: '', loading: 'lazy', decoding: 'async', width: '160', height: '120' }))));
  if (more > 0) cover.append(element('span', { class: 'comfy-collage-more' }, `+${more}`));
  return cover;
}

function photos(count) {
  return count === 1 ? '1 photo' : `${count} photos`;
}

function yearsAgo(years) {
  const list = years.length > 1 ? `${years.slice(0, -1).join(', ')} and ${years.at(-1)}` : String(years[0]);
  return `${list} ${years.length === 1 && years[0] === 1 ? 'year' : 'years'} ago`;
}

export function caption(data) {
  if (data.mode === 'album') return `${data.title} · ${photos(data.count)}`;
  if (data.off) return 'On this day is turned off in Imvault.';
  if (!data.count) return 'No photos from this day in earlier years.';
  return `${photos(data.count)} from ${yearsAgo(data.yearsAgo)}`;
}

export function imvaultWidget(container, widget) {
  const status = element('p', { class: 'empty', role: 'status' });
  const cover = element('a', { class: 'imvault-cover comfy-collage-host', rel: 'noreferrer', hidden: '' });
  const settings = element('a', { href: '/settings/imvault', hidden: '' }, 'Imvault settings');
  const refresh = button('Refresh photos', load);
  container.append(status, cover, element('div', { class: 'connector-actions' }, settings, refresh));

  async function load(quiet) {
    if (refresh.disabled) return;
    refresh.disabled = true;
    if (quiet !== true) {
      status.textContent = 'Loading photos…';
      status.hidden = false;
    }
    let failure = 'Could not load your photos.';
    try {
      const response = await fetch(`/api/imvault/${encodeURIComponent(widget.id)}`, { cache: 'no-store' });
      const data = await response.json();
      if (!response.ok) {
        failure = data.error || failure;
        throw new Error('Imvault request failed');
      }
      cover.href = data.url;
      cover.replaceChildren(collage(data), element('span', { class: 'imvault-caption' }, caption(data)));
      cover.hidden = false;
      settings.hidden = true;
      status.textContent = '';
      status.hidden = true;
    } catch {
      if (quiet === true) return;
      cover.replaceChildren();
      cover.hidden = true;
      settings.hidden = false;
      status.textContent = failure;
    } finally {
      refresh.disabled = false;
    }
  }

  refreshable(container, load);
  void load();
}
