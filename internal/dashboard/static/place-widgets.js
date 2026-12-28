// SPDX-License-Identifier: AGPL-3.0-or-later

import { button, element, field, input, select } from './dom.js';
import { expandProviderURL, preference, serviceChoice } from './provider-settings.js';

const modes = [['driving', 'Drive'], ['walking', 'Walk'], ['bicycling', 'Bike'], ['transit', 'Transit']];
const osm = 'https://www.openstreetmap.org';
const weatherCache = new Map();
const weekday = new Intl.DateTimeFormat(undefined, { weekday: 'short', timeZone: 'UTC' });
const temperature = new Intl.NumberFormat(undefined, { maximumFractionDigits: 0 });
const forecastTime = new Intl.DateTimeFormat(undefined, { dateStyle: 'medium', timeStyle: 'short' });
const forecastMaxAge = 6 * 60 * 60 * 1000;

function placeFields(container, title, saved, connectors, maxLatitude = 90, onSelect) {
  const name = input({ value: saved?.label ?? '', maxlength: '140', required: '' });
  const latitude = input({ type: 'number', min: String(-maxLatitude), max: String(maxLatitude), step: 'any', required: '', value: saved?.latitude ?? '' });
  const longitude = input({ type: 'number', min: '-180', max: '180', step: 'any', required: '', value: saved?.longitude ?? '' });
  const query = input({ maxlength: '100', autocomplete: 'off' });
  const results = element('div', { class: 'place-matches', 'aria-live': 'polite' });
  const search = button('Find places', findPlaces);
  const provider = serviceChoice(connectors, 'places');
  const group = element('fieldset', { class: 'place-fields' }, element('legend', {}, title));
  if (provider) group.append(element('div', { class: 'place-search' }, field('City or postal code', query, `Search uses ${provider.name}. You can also enter coordinates directly.`), search), results);
  else group.append(element('p', { class: 'help' }, 'Enter coordinates directly, or enable place search in Settings.'));
  group.append(field('Place name', name), element('div', { class: 'coordinates' }, field('Latitude', latitude), field('Longitude', longitude)));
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
        onSelect?.(place);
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

function locationChoice(container, label, checked, title, saved, connectors, maxLatitude, onSelect) {
  const box = input({ type: 'checkbox' });
  box.checked = checked;
  const custom = element('div');
  container.append(element('label', { class: 'wide-toggle' }, box, ` ${label}`), custom);
  const read = placeFields(custom, title, saved, connectors, maxLatitude, onSelect);
  return { box, custom, read };
}

function showLocation({ box, custom }, show) {
  const update = () => {
    custom.hidden = !show(box.checked);
    custom.querySelector('fieldset').disabled = custom.hidden;
  };
  box.addEventListener('change', update);
  update();
}

export function pagePlaceEditor(container, page, connectors) {
  const zone = input({ value: page?.timeZone ?? '', maxlength: '80', spellcheck: 'false', placeholder: 'Asia/Tokyo' });
  const choice = locationChoice(container, 'Set a page location', Boolean(page?.place), 'Page location',
    page?.place, connectors, 90, (place) => { if (place.timeZone) zone.value = place.timeZone; });
  showLocation(choice, (checked) => checked);
  container.append(field('Page time zone', zone, 'City search can fill this in. Use an IANA name, or leave it blank for the usual time zone.'));
  return () => ({
    place: choice.box.checked ? choice.read() : undefined,
    timeZone: zone.value.trim() || undefined,
  });
}

function widgetPlaceEditor(container, title, widget, connectors, maxLatitude) {
  const pagePlace = connectors.page?.place;
  const usePage = widget.usePagePlace ?? (!widget.place && Boolean(pagePlace));
  if (!pagePlace && !widget.usePagePlace) {
    const read = placeFields(container, title, widget.place, connectors, maxLatitude);
    return () => ({ place: read() });
  }
  const choice = locationChoice(container, pagePlace ? `Use page location (${pagePlace.label})` : 'Use page location',
    usePage, title, widget.place ?? pagePlace, connectors, maxLatitude);
  showLocation(choice, (checked) => !checked);
  return () => choice.box.checked ? { usePagePlace: true } : { place: choice.read() };
}

export const placeEditors = {
  weather(container, widget, { connectors }) {
    const read = widgetPlaceEditor(container, 'Forecast location', widget, connectors);
    const units = select([['celsius', 'Celsius'], ['fahrenheit', 'Fahrenheit']], widget.units ?? 'celsius');
    container.append(field('Temperature units', units));
    return () => ({ ...read(), units: units.value });
  },
  map(container, widget, { connectors }) {
    return widgetPlaceEditor(container, 'Map location', widget, connectors, 85);
  },
  route(container, widget, { connectors }) {
    const origin = placeFields(container, 'Start', widget.origin, connectors);
    const destination = widgetPlaceEditor(container, 'Destination', widget, connectors);
    const provider = select([['default', 'Use Settings'], ['osm', 'OpenStreetMap'], ['google', 'Google Maps']], widget.provider ?? 'default');
    const mode = select(modes, widget.mode ?? 'driving');
    const transit = mode.querySelector('option[value="transit"]');
    function syncModes() {
      const effective = routeProvider(connectors, provider.value);
      transit.disabled = effective === 'osm';
      if (transit.disabled && mode.value === 'transit') mode.value = 'driving';
    }
    provider.addEventListener('change', syncModes);
    syncModes();
    container.append(field('Directions provider', provider), field('Travel mode', mode));
    return () => ({ origin: origin(), ...destination(), provider: provider.value, mode: mode.value });
  },
};

function externalLink(label, target) {
  return element('a', { href: target, rel: 'noreferrer' }, label);
}

function coords(place) {
  return `${place.latitude},${place.longitude}`;
}

function map(container, widget, _save, connectors) {
  const { place } = widget;
  const { latitude, longitude } = place;
  container.append(element('p', {}, place.label));
  const provider = preference(connectors, 'map');
  if (provider === 'off') {
    container.append(element('p', { class: 'empty' }, 'Maps are off. Choose a provider in Settings.'));
    return;
  }
  if (provider === 'custom') {
    const target = expandProviderURL(connectors.preferences.mapUrl, { latitude, longitude });
    container.append(element('div', { class: 'connector-actions' }, externalLink('Open custom map', target)));
    return;
  }
  if (provider === 'google') {
    const target = new URL('https://www.google.com/maps/search/');
    target.search = new URLSearchParams({ api: '1', query: coords(place) });
    container.append(element('div', { class: 'connector-actions' }, externalLink('Open Google Maps', target)));
    return;
  }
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
  container.append(element('div', { class: 'connector-actions' }, toggle,
    externalLink('OpenStreetMap', full)));
}

function routeProvider(connectors, selected) {
  const configured = preference(connectors, 'route');
  return configured === 'off' || selected === 'default' ? configured : selected;
}

function route(container, widget, _save, connectors) {
  const { place, origin, mode } = widget;
  const provider = routeProvider(connectors, widget.provider);
  container.append(element('dl', { class: 'route-points' },
    element('dt', {}, 'From'), element('dd', {}, origin.label), element('dt', {}, 'To'), element('dd', {}, place.label)));
  if (provider === 'off') {
    container.append(element('p', { class: 'empty' }, 'Directions are off. Choose a provider in Settings.'));
    return;
  }
  if (provider === 'custom') {
    const url = expandProviderURL(connectors.preferences.routeUrl, { origin: coords(origin), destination: coords(place), mode });
    container.append(externalLink('Open custom directions', url));
    return;
  }
  if (provider === 'osm' && mode === 'transit') {
    container.append(element('p', { class: 'empty' }, 'Choose a different travel mode or a provider that supports transit.'));
    return;
  }
  let url;
  if (provider === 'google') {
    url = new URL('https://www.google.com/maps/dir/');
    url.search = new URLSearchParams({ api: '1', origin: coords(origin), destination: coords(place), travelmode: mode });
  } else {
    const engines = { driving: 'fossgis_osrm_car', walking: 'fossgis_valhalla_foot', bicycling: 'fossgis_valhalla_bicycle' };
    url = new URL(`${osm}/directions`);
    url.search = new URLSearchParams({ engine: engines[mode], route: `${coords(origin)};${coords(place)}` });
  }
  container.append(externalLink(`Open directions in ${provider === 'google' ? 'Google Maps' : 'OpenStreetMap'}`, url));
}

function conditions(code) {
  if (code === 0) return ['clear', 'Clear'];
  if (code === 1) return ['partly-cloudy', 'Mostly clear'];
  if (code === 2) return ['partly-cloudy', 'Partly cloudy'];
  if (code === 3) return ['cloudy', 'Overcast'];
  if ([45, 48].includes(code)) return ['fog', 'Fog'];
  if ([51, 53, 55].includes(code)) return ['drizzle', 'Drizzle'];
  if ([56, 57, 66, 67].includes(code)) return ['sleet', 'Freezing rain'];
  if ([61, 63, 65, 80, 81, 82].includes(code)) return ['rain', 'Rain'];
  if ([71, 73, 75, 77, 85, 86].includes(code)) return ['snow', 'Snow'];
  if ([95, 96, 99].includes(code)) return ['storm', 'Thunderstorms'];
  return ['unknown', 'Conditions unavailable'];
}

function weatherCondition(code, className) {
  const [kind, label] = conditions(code);
  return element('span', { class: className },
    element('span', { class: 'weather-icon', 'data-condition': kind, 'aria-hidden': 'true' },
      element('span', { class: 'weather-sun' }),
      element('span', { class: 'weather-cloud' }),
      element('span', { class: 'weather-detail' }, kind === 'unknown' ? '?' : '')),
    element('span', {}, label));
}

function weather(container, widget, _save, connectors) {
  container.append(element('p', { class: 'clock-date' }, widget.place.label));
  const provider = serviceChoice(connectors, 'weather');
  if (!provider) {
    container.append(element('p', { class: 'empty' }, 'Choose an available weather provider in Settings.'));
    return;
  }
  const result = element('div', { 'data-weather': '' });
  const status = element('p', { class: 'empty', role: 'status' });
  const refresh = button('Refresh weather', () => load(true));
  const key = `${connectors.accountKey}:${provider.id}:${widget.id}:${coords(widget.place)}:${widget.units}`;
  const scale = widget.units === 'fahrenheit' ? 'F' : 'C';
  let last;
  const credit = `Weather by ${provider.name}`;
  const attribution = provider.siteUrl ? externalLink(credit, provider.siteUrl) : element('span', {}, credit);
  container.append(result, status, element('div', { class: 'connector-actions forecast-attribution' }, refresh, attribution));
  result.addEventListener('refresh-weather', () => load(true));
  void load();

  async function load(force = false) {
    if (refresh.disabled) return;
    let entry = weatherCache.get(key);
    if (force || !entry || entry.until <= Date.now()) {
      const promise = fetch(`/api/weather/${encodeURIComponent(widget.id)}`, { cache: 'no-store' }).then(async (response) => {
        const data = await response.json();
        return response.ok ? { data } : { error: data.error };
      });
      entry = { promise, until: Date.now() + 60000 };
      if (weatherCache.size >= 64 && !weatherCache.has(key)) weatherCache.delete(weatherCache.keys().next().value);
      weatherCache.set(key, entry);
    }
    refresh.disabled = true;
    if (!last) status.textContent = 'Loading forecast…';
    const failure = 'Could not load the forecast from Overlook. Try again shortly.';
    try {
      const { data, error } = await entry.promise;
      if (!data) {
        showFailure(typeof error === 'string' && error ? error : failure);
        return;
      }
      const degrees = (value) => `${temperature.format(value)}°${scale}`;
      const days = data.days.map((day) => {
        const row = element('li', {},
          element('time', { datetime: day.date }, weekday.format(new Date(`${day.date}T00:00:00Z`))),
          weatherCondition(day.code, 'weather-condition'),
          element('span', {}, `${degrees(day.low)} to ${degrees(day.high)}`));
        const daylight = [];
        if (day.sunrise) daylight.push(element('span', {}, `Sunrise ${day.sunrise}`));
        if (day.sunset) daylight.push(element('span', {}, `Sunset ${day.sunset}`));
        if (daylight.length) row.append(element('div', { class: 'forecast-daylight' }, ...daylight));
        return row;
      });
      result.replaceChildren(element('div', { class: 'weather-current' }, element('p', { class: 'clock' }, degrees(data.temperature)),
        weatherCondition(data.code, 'weather-condition')),
        element('ul', { class: 'forecast', 'aria-label': 'Forecast' }, ...days));
      last = data;
      status.textContent = data.warning ? expiredMessage(data.warning) : '';
    } catch {
      showFailure(failure);
    } finally {
      refresh.disabled = false;
    }

    function showFailure(reason) {
      if (weatherCache.get(key) === entry) weatherCache.delete(key);
      if (last && Date.now() - Date.parse(last.updatedAt) < forecastMaxAge) {
        status.textContent = expiredMessage(reason);
        return;
      }
      last = undefined;
      result.replaceChildren();
      status.textContent = reason;
    }
  }

  function expiredMessage(reason) {
    const updated = new Date(last.updatedAt);
    if (!Number.isFinite(updated.getTime())) return `${reason} Showing the last forecast.`;
    return `${reason} Showing the forecast retrieved ${forecastTime.format(updated)}.`;
  }
}

// weatherSummary is the current weather and today's range, for Today.
export function weatherSummary(widget, data) {
  const degrees = (value) => `${temperature.format(value)}°${widget.units === 'fahrenheit' ? 'F' : 'C'}`;
  const today = data.days[0];
  return [`Weather in ${widget.place?.label ?? 'your place'}`,
    element('div', { class: 'weather-current' }, element('p', { class: 'clock' }, degrees(data.temperature)),
      weatherCondition(data.code, 'weather-condition')),
    ...(today ? [element('p', { class: 'tidings-story-meta' }, element('span', {}, `${degrees(today.low)} to ${degrees(today.high)} today`),
      ...(today.sunset ? [element('span', {}, `Sunset ${today.sunset}`)] : []))] : [])];
}

export function refreshWeather() {
  if (!document.hidden) {
    for (const region of document.querySelectorAll('[data-weather]')) region.dispatchEvent(new Event('refresh-weather'));
  }
}

export const placeRenderers = { weather, map, route };
