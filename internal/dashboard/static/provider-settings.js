// SPDX-License-Identifier: AGPL-3.0-or-later

import { element, field, input, select } from './dom.js';

const defaults = { weather: 'open-meteo', places: 'open-meteo', map: 'osm', route: 'osm' };
const mapChoices = [['osm', 'OpenStreetMap'], ['google', 'Google Maps'], ['custom', 'Custom URL'], ['off', 'Off']];

export function preference(context, kind) {
  return context.preferences[kind] || defaults[kind];
}

export function serviceChoice(context, kind) {
  const wanted = preference(context, kind);
  return context.choices.find((item) => item.id === wanted && item[kind]);
}

export function expandProviderURL(template, values) {
  return template.replace(/\{([a-z]+)\}/g, (token, key) => Object.hasOwn(values, key) ? encodeURIComponent(values[key]) : token);
}

export function providerEditor(container, context) {
  const details = element('details', { class: 'provider-editor' }, element('summary', {}, 'Connector providers'));
  const controls = element('div', { class: 'fields' });

  function service(kind, label) {
    const current = preference(context, kind);
    const choices = context.choices.filter((item) => item[kind]).map((item) => [item.id, item.name]);
    choices.push(['off', 'Off']);
    if (!choices.some(([id]) => id === current)) choices.push([current, `Unavailable (${current})`]);
    const control = select(choices, current);
    controls.append(field(label, control));
    return control;
  }

  function withTemplate(kind, label, explanation) {
    const control = select(mapChoices, preference(context, kind));
    const template = input({ maxlength: '2048', value: context.preferences[`${kind}Url`] ?? '', spellcheck: 'false' });
    const custom = field(`${label} URL`, template, explanation);
    function sync() {
      custom.hidden = control.value !== 'custom';
      template.required = !custom.hidden;
    }
    sync();
    control.addEventListener('change', sync);
    controls.append(field(`${label} provider`, control), custom);
    return () => ({
      [kind]: control.value,
      [`${kind}Url`]: custom.hidden ? (context.preferences[`${kind}Url`] ?? '') : template.value.trim(),
    });
  }

  const weather = service('weather', 'Weather provider');
  const places = service('places', 'Place search provider');
  const map = withTemplate('map', 'Map', 'Use an HTTPS URL with {latitude} and {longitude}, for example https://maps.example/?lat={latitude}&lon={longitude}.');
  const route = withTemplate('route', 'Directions', 'Use an HTTPS URL with {origin} and {destination} as latitude,longitude pairs. {mode} is optional.');
  if (context.accountKey) {
    controls.append(field('Connector account key', input({ value: context.accountKey, readonly: '' }),
      'Use this value when your operator connects private data to this dashboard.'));
  }
  details.append(controls);
  container.append(details);
  return () => ({ weather: weather.value, places: places.value, ...map(), ...route() });
}
