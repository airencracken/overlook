// SPDX-License-Identifier: AGPL-3.0-or-later

export function element(tag, attributes = {}, ...children) {
  const node = document.createElement(tag);
  for (const [name, value] of Object.entries(attributes)) node.setAttribute(name, value);
  node.append(...children);
  return node;
}

export function button(label, action, attributes = {}) {
  const node = element('button', { type: 'button', class: 'button quiet', ...attributes }, label);
  node.addEventListener('click', action);
  return node;
}

// refreshable lets the page reload a widget when the viewer comes back. The
// load function receives true then, and keeps showing the old contents until
// the new ones arrive.
export function refreshable(container, load) {
  container.dataset.refreshes = '';
  container.addEventListener('refresh-contents', () => load(true));
}

let fieldID = 0;

export function field(label, control, help = '') {
  const id = `field-${++fieldID}`;
  control.id = id;
  const wrapper = element('div', { class: 'field' }, element('label', { for: id }, label), control);
  if (help) {
    control.setAttribute('aria-describedby', `${id}-help`);
    wrapper.append(element('small', { class: 'help', id: `${id}-help` }, help));
  }
  return wrapper;
}

export function input(attributes = {}) {
  return element('input', { type: 'text', ...attributes });
}

export function select(choices, value) {
  const node = element('select', {}, ...choices.map(([key, label]) => element('option', { value: key }, label)));
  node.value = value;
  return node;
}
