// SPDX-License-Identifier: AGPL-3.0-or-later

import { button, element, field, input, select } from './dom.js';

const modes = [['driving', 'Drive'], ['walking', 'Walk'], ['bicycling', 'Bike'], ['transit', 'Transit']];
const osm = 'https://www.openstreetmap.org';
const weatherCache = new Map();
const weekday = new Intl.DateTimeFormat(undefined, { weekday: 'short', timeZone: 'UTC' });
const temperature = new Intl.NumberFormat(undefined, { maximumFractionDigits: 0 });

function placeFields(container, title, saved, maxLatitude = 90) {
  const name = input({ value: saved?.label ?? '', maxlength: '140', required: '' });
  const latitude = input({ type: 'number', min: String(-maxLatitude), max: String(maxLatitude), step: 'any', required: '', value: saved?.latitude ?? '' });
  const longitude = input({ type: 'number', min: '-180', max: '180', step: 'any', required: '', value: saved?.longitude ?? '' });
  const query = input({ maxlength: '100', autocomplete: 'off' });
  const results = element('div', { class: 'place-matches', 'aria-live': 'polite' });
  const search = button('Find places', findPlaces);
  const group = element('fieldset', { class: 'place-fields' }, element('legend', {}, title),
    element('div', { class: 'place-search' }, field('City or postal code', query, 'Search uses Open-Meteo. You can also enter coordinates directly.'), search),
    results, field('Place name', name), element('div', { class: 'coordinates' }, field('Latitude', latitude), field('Longitude', longitude)));
  container.append(group);
  query.addEventListener('keydown', (event) => {
    if (event.key === 'Enter' && !event.isComposing) {
      event.preventDefault();
      void findPlaces();
    }
  });

  async function findPlaces() {
    if (search.disabled) return;
    const value = query.value.trim();
    if ([...value].length < 2) {
      results.textContent = 'Enter at least two characters.';
      return;
    }
    search.disabled = true;
    results.textContent = 'Finding places…';
    try {
      const params = new URLSearchParams({ q: value });
      const response = await fetch(`/api/places?${params}`);
      const data = await response.json();
      if (!response.ok) throw new Error(data.error);
      const matches = data.filter((place) => Math.abs(place.latitude) <= maxLatitude);
      results.replaceChildren(...matches.map((place) => button(place.label, () => {
        name.value = place.label;
        latitude.value = place.latitude;
        longitude.value = place.longitude;
        results.textContent = 'Place selected.';
        name.focus();
      })));
      if (!matches.length) results.textContent = 'No places found. Try a nearby city or enter coordinates.';
    } catch (error) {
      results.textContent = error.message || 'Could not search for places.';
    } finally {
      search.disabled = false;
    }
  }
  return () => ({ label: name.value.trim(), latitude: latitude.valueAsNumber, longitude: longitude.valueAsNumber });
}

export const placeEditors = {
  weather(container, widget) {
    const read = placeFields(container, 'Forecast location', widget.place);
    const units = select([['celsius', 'Celsius'], ['fahrenheit', 'Fahrenheit']], widget.units ?? 'celsius');
    container.append(field('Temperature units', units));
    return () => ({ place: read(), units: units.value });
  },
  map(container, widget) {
    const read = placeFields(container, 'Map location', widget.place, 85);
    return () => ({ place: read() });
  },
  route(container, widget) {
    const origin = placeFields(container, 'Start', widget.origin);
    const destination = placeFields(container, 'Destination', widget.place);
    const provider = select([['osm', 'OpenStreetMap'], ['google', 'Google Maps']], widget.provider ?? 'osm');
    const mode = select(modes, widget.mode ?? 'driving');
    const transit = mode.querySelector('option[value="transit"]');
    function syncModes() {
      transit.disabled = provider.value !== 'google';
      if (provider.value !== 'google' && mode.value === 'transit') mode.value = 'driving';
    }
    provider.addEventListener('change', syncModes);
    syncModes();
    container.append(field('Directions provider', provider), field('Travel mode', mode));
    return () => ({ origin: origin(), place: destination(), provider: provider.value, mode: mode.value });
  },
};

function externalLink(label, target) {
  return element('a', { href: target, rel: 'noreferrer' }, label);
}

function coords(place) {
  return `${place.latitude},${place.longitude}`;
}

function map(container, widget) {
  const { place } = widget;
  const { latitude, longitude } = place;
  const bbox = [Math.max(-180, longitude - .04), latitude - .025, Math.min(180, longitude + .04), latitude + .025];
  const embed = new URL(`${osm}/export/embed.html`);
  embed.search = new URLSearchParams({ bbox: bbox.join(','), layer: 'mapnik', marker: coords(place) });
  const full = new URL(osm);
  full.search = new URLSearchParams({ mlat: latitude, mlon: longitude });
  full.hash = `map=13/${latitude}/${longitude}`;
  let frame;
  const toggle = button('Show map', () => {
    if (frame) {
      frame.remove();
      frame = null;
      toggle.textContent = 'Show map';
    } else {
      frame = element('iframe', { class: 'map-preview', title: `Map of ${place.label}`,
        src: embed, sandbox: 'allow-scripts allow-same-origin', referrerpolicy: 'no-referrer' });
      container.append(frame);
      toggle.textContent = 'Hide map';
    }
    toggle.setAttribute('aria-expanded', String(Boolean(frame)));
  }, { 'aria-expanded': 'false', title: 'Load map from OpenStreetMap' });
  container.append(element('p', {}, place.label), element('div', { class: 'connector-actions' }, toggle,
    externalLink('OpenStreetMap', full)));
}

function route(container, widget) {
  const { place, origin, mode, provider } = widget;
  let url;
  if (provider === 'google') {
    url = new URL('https://www.google.com/maps/dir/');
    url.search = new URLSearchParams({ api: '1', origin: coords(origin), destination: coords(place), travelmode: mode });
  } else {
    const engines = { driving: 'fossgis_osrm_car', walking: 'fossgis_valhalla_foot', bicycling: 'fossgis_valhalla_bicycle' };
    url = new URL(`${osm}/directions`);
    url.search = new URLSearchParams({ engine: engines[mode], route: `${coords(origin)};${coords(place)}` });
  }
  container.append(element('dl', { class: 'route-points' },
    element('dt', {}, 'From'), element('dd', {}, origin.label), element('dt', {}, 'To'), element('dd', {}, place.label)),
  externalLink(`Open ${modes.find(([value]) => value === mode)[1].toLowerCase()} directions in ${provider === 'google' ? 'Google Maps' : 'OpenStreetMap'}`, url));
}

function conditions(code) {
  if (code === 0) return 'Clear';
  if (code === 1) return 'Mostly clear';
  if (code === 2) return 'Partly cloudy';
  if (code === 3) return 'Overcast';
  if ([45, 48].includes(code)) return 'Fog';
  if ([51, 53, 55].includes(code)) return 'Drizzle';
  if ([56, 57, 66, 67].includes(code)) return 'Freezing rain';
  if ([61, 63, 65, 80, 81, 82].includes(code)) return 'Rain';
  if ([71, 73, 75, 77, 85, 86].includes(code)) return 'Snow';
  if ([95, 96, 99].includes(code)) return 'Thunderstorms';
  return 'Conditions unavailable';
}

function weather(container, widget) {
  const result = element('div', { 'data-weather': '' });
  const status = element('p', { class: 'empty', role: 'status' });
  const refresh = button('Refresh weather', () => load(true));
  const key = `${widget.id}:${coords(widget.place)}:${widget.units}`;
  const scale = widget.units === 'fahrenheit' ? 'F' : 'C';
  let last;
  container.append(element('p', { class: 'clock-date' }, widget.place.label), result, status,
    element('div', { class: 'connector-actions forecast-attribution' }, refresh, externalLink('Weather by Open-Meteo', 'https://open-meteo.com/')));
  result.addEventListener('refresh-weather', () => load(true));
  void load();

  async function load(force = false) {
    if (refresh.disabled) return;
    let entry = weatherCache.get(key);
    if (force || !entry || entry.until <= Date.now()) {
      const promise = fetch(`/api/weather/${encodeURIComponent(widget.id)}`).then(async (response) => {
        const data = await response.json();
        if (!response.ok) throw new Error(data.error);
        return data;
      });
      entry = { promise, until: Date.now() + 60000 };
      if (weatherCache.size >= 64 && !weatherCache.has(key)) weatherCache.delete(weatherCache.keys().next().value);
      weatherCache.set(key, entry);
    }
    refresh.disabled = true;
    if (!last) status.textContent = 'Loading forecast…';
    try {
      const data = await entry.promise;
      const degrees = (value) => `${temperature.format(value)}°${scale}`;
      result.replaceChildren(element('p', { class: 'clock' }, degrees(data.temperature)), element('p', {}, conditions(data.code)),
        element('ul', { class: 'forecast', 'aria-label': 'Forecast' }, ...data.days.map((day) => element('li', {},
          element('time', { datetime: day.date }, weekday.format(new Date(`${day.date}T00:00:00Z`))),
          element('span', { class: 'empty' }, conditions(day.code)),
          element('span', {}, `${degrees(day.low)} to ${degrees(day.high)}`)))));
      last = data;
      status.textContent = '';
    } catch {
      if (weatherCache.get(key) === entry) weatherCache.delete(key);
      status.textContent = last ? 'Could not refresh. Showing the last forecast.' : 'Could not load the forecast. Try again shortly.';
    } finally {
      refresh.disabled = false;
    }
  }
}

export function refreshWeather() {
  if (!document.hidden) {
    for (const region of document.querySelectorAll('[data-weather]')) region.dispatchEvent(new Event('refresh-weather'));
  }
}

export const placeRenderers = { weather, map, route };
