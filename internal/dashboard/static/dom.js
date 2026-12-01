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
