// SPDX-License-Identifier: GPL-3.0-only
// Building blocks that look like the app's own (MrttDialog, MrttChoice, AppSectionCard).

const ICONS = {
  back: 'M20 11H7.83l5.59-5.59L12 4l-8 8 8 8 1.41-1.41L7.83 13H20v-2z',
  more: 'M12 8c1.1 0 2-.9 2-2s-.9-2-2-2-2 .9-2 2 .9 2 2 2zm0 2c-1.1 0-2 .9-2 2s.9 2 2 2 2-.9 2-2-.9-2-2-2zm0 6c-1.1 0-2 .9-2 2s.9 2 2 2 2-.9 2-2-.9-2-2-2z',
  add: 'M19 13h-6v6h-2v-6H5v-2h6V5h2v6h6v2z',
  search: 'M15.5 14h-.79l-.28-.27C15.41 12.59 16 11.11 16 9.5 16 5.91 13.09 3 9.5 3S3 5.91 3 9.5 5.91 16 9.5 16c1.61 0 3.09-.59 4.23-1.57l.27.28v.79l5 4.99L20.49 19l-4.99-5zm-6 0C7.01 14 5 11.99 5 9.5S7.01 5 9.5 5 14 7.01 14 9.5 11.99 14 9.5 14z',
  close: 'M19 6.41L17.59 5 12 10.59 6.41 5 5 6.41 10.59 12 5 17.59 6.41 19 12 13.41 17.59 19 19 17.59 13.41 12z',
  edit: 'M3 17.25V21h3.75L17.81 9.94l-3.75-3.75L3 17.25zM20.71 7.04c.39-.39.39-1.02 0-1.41l-2.34-2.34c-.39-.39-1.02-.39-1.41 0l-1.83 1.83 3.75 3.75 1.83-1.83z',
  delete: 'M6 19c0 1.1.9 2 2 2h8c1.1 0 2-.9 2-2V7H6v12zM8 9h8v10H8V9zm7.5-5l-1-1h-5l-1 1H5v2h14V4h-3.5z',
  server: 'M20 13H4c-.55 0-1 .45-1 1v6c0 .55.45 1 1 1h16c.55 0 1-.45 1-1v-6c0-.55-.45-1-1-1zM7 19c-1.1 0-2-.9-2-2s.9-2 2-2 2 .9 2 2-.9 2-2 2zM20 3H4c-.55 0-1 .45-1 1v6c0 .55.45 1 1 1h16c.55 0 1-.45 1-1V4c0-.55-.45-1-1-1zM7 9c-1.1 0-2-.9-2-2s.9-2 2-2 2 .9 2 2-.9 2-2 2z',
  upload: 'M19.35 10.04C18.67 6.59 15.64 4 12 4 9.11 4 6.6 5.64 5.35 8.04 2.34 8.36 0 10.91 0 14c0 3.31 2.69 6 6 6h13c2.76 0 5-2.24 5-5 0-2.64-2.05-4.78-4.65-4.96zM14 13v4h-4v-4H7l5-5 5 5h-3z',
  bolt: 'M11 21h-1l1-7H7.5c-.58 0-.57-.32-.38-.66.19-.34.05-.08.07-.12C8.48 10.94 10.42 7.54 13 3h1l-1 7h3.5c.49 0 .56.33.47.51l-.07.15C12.96 17.55 11 21 11 21z',
  settings: 'M19.14 12.94c.04-.3.06-.61.06-.94 0-.32-.02-.64-.07-.94l2.03-1.58c.18-.14.23-.41.12-.61l-1.92-3.32c-.12-.22-.37-.29-.59-.22l-2.39.96c-.5-.38-1.03-.7-1.62-.94l-.36-2.54c-.04-.24-.24-.41-.48-.41h-3.84c-.24 0-.43.17-.47.41l-.36 2.54c-.59.24-1.13.57-1.62.94l-2.39-.96c-.22-.08-.47 0-.59.22L2.74 8.87c-.12.21-.08.47.12.61l2.03 1.58c-.05.3-.09.63-.09.94s.02.64.07.94l-2.03 1.58c-.18.14-.23.41-.12.61l1.92 3.32c.12.22.37.29.59.22l2.39-.96c.5.38 1.03.7 1.62.94l.36 2.54c.05.24.24.41.48.41h3.84c.24 0 .44-.17.47-.41l.36-2.54c.59-.24 1.13-.56 1.62-.94l2.39.96c.22.08.47 0 .59-.22l1.92-3.32c.12-.22.07-.47-.12-.61l-2.01-1.58zM12 15.6c-1.98 0-3.6-1.62-3.6-3.6s1.62-3.6 3.6-3.6 3.6 1.62 3.6 3.6-1.62 3.6-3.6 3.6z',
  drag: 'M20 9H4v2h16V9zM4 15h16v-2H4v2z',
  copy: 'M16 1H4c-1.1 0-2 .9-2 2v14h2V3h12V1zm3 4H8c-1.1 0-2 .9-2 2v14c0 1.1.9 2 2 2h11c1.1 0 2-.9 2-2V7c0-1.1-.9-2-2-2zm0 16H8V7h11v14z',
  check: 'M9 16.17L4.83 12l-1.42 1.41L9 19 21 7l-1.41-1.41z',
  down: 'M7 10l5 5 5-5z',
  alert: 'M12 2C6.48 2 2 6.48 2 12s4.48 10 10 10 10-4.48 10-10S17.52 2 12 2zm1 15h-2v-2h2v2zm0-4h-2V7h2v6z',
  vk: 'M2,6L6,6C6.3,11 8,14 9,14L9,6L13,6L13,11C15,10 16,8 17,6L22,6C21,9 19,11 17,12C19,13 21,16 22,18L17,18C16,16 14,14 13,14L13,18L11,18C5,18 2,12 2,6Z',
  max: 'M12.7,2.2 C17.9,2.2 21.9,6.2 21.9,11.3 C21.9,16.4 17.8,20.4 12.6,20.4 C10.7,20.4 9.2,19.9 7.9,19.1 C7.1,20.3 5.9,21.4 4.5,21.8 C4,21.9 3.7,21.6 3.7,21.1 L3.7,11.3 C3.7,6.2 7.6,2.2 12.7,2.2 Z M12.7,6.7 C10.1,6.7 8.1,8.8 8.1,11.4 L8.1,14.7 C8.1,15.1 8.5,15.3 8.8,15 L9.3,14.6 C10.2,15.5 11.4,16 12.7,16 C15.3,16 17.4,13.9 17.4,11.35 C17.4,8.8 15.3,6.7 12.7,6.7 Z',
};

export function h(tag, props, ...children) {
  const element = document.createElement(tag);
  for (const [name, value] of Object.entries(props || {})) {
    if (value === undefined || value === null) continue;
    if (name === 'class') element.className = value;
    else if (name in element) element[name] = value;
    else element.setAttribute(name, value);
  }
  element.append(...children.flat(Infinity).filter((child) => child !== null && child !== undefined && child !== false && child !== ''));
  return element;
}

export function icon(name, size = '') {
  const svg = document.createElementNS('http://www.w3.org/2000/svg', 'svg');
  svg.setAttribute('viewBox', '0 0 24 24');
  svg.setAttribute('aria-hidden', 'true');
  svg.setAttribute('class', `${size} ${name === 'vk' || name === 'max' ? name : ''}`);
  const path = document.createElementNS(svg.namespaceURI, 'path');
  path.setAttribute('d', ICONS[name]);
  path.setAttribute('fill-rule', 'evenodd');
  svg.append(path);
  return svg;
}

export const text = (value, style = '', tag = 'p') => h(tag, { class: style }, value);
export const muted = (value, style = 'small') => text(value, `muted ${style}`);
export const failed = (value) => text(value, 'error', 'p');
export const row = (...children) => h('div', { class: 'row' }, ...children);
export const column = (...children) => h('div', { class: 'column' }, ...children);
export const card = (...children) => h('section', { class: 'card' }, ...children);
export const busyLine = () => h('div', { class: 'busy', role: 'progressbar', 'aria-label': 'Загрузка' });
export const button = (label, style, onclick, disabled = false) => h('button', { type: 'button', class: style, onclick, disabled }, label);
export const iconButton = (name, label, onclick, disabled = false) =>
  h('button', { type: 'button', class: 'icon', title: label, 'aria-label': label, onclick, disabled }, icon(name));

export const stat = (label, value) => h('div', { class: 'column tight' },
  text(label, 'tiny muted ellipsis'), h('p', { class: 'bold ellipsis', title: String(value) }, String(value)));
export const stats = (...pairs) => h('div', { class: 'stats' }, pairs.map(([label, value]) => stat(label, value)));

/** A part of the page that redraws itself. */
export function slot(render, style = 'column') {
  const element = h('div', { class: style });
  element.update = () => element.replaceChildren(...[render()].flat(Infinity).filter(Boolean));
  element.update();
  return element;
}

export function field(label, value, onInput, options = {}) {
  const { hint, tag = 'input', filter, ...props } = options;
  const input = h(tag, { value, autocomplete: 'off', spellcheck: false, placeholder: ' ', ...props });
  input.oninput = () => {
    if (filter) {
      const clean = filter(input.value);
      if (clean !== input.value) input.value = clean;
    }
    onInput(input.value);
  };
  const box = h('label', { class: 'field grow' }, input, text(label, '', 'span'), hint && text(hint, '', 'small'));
  box.input = input;
  return box;
}

export const digits = (length) => (value) => value.replace(/\D/g, '').slice(0, length);
export const noSpaces = (value) => value.replace(/\s/g, '');

export const toggle = (label, checked, onChange, disabled = false) => h('input', {
  type: 'checkbox', class: 'switch', role: 'switch', 'aria-label': label, checked, disabled,
  onchange: (event) => onChange(event.target.checked), onclick: (event) => event.stopPropagation(),
});

/** options: [value, label, style?, disabled?] */
export function openMenu(anchor, options, selected, onSelect) {
  const items = options.map(([value, label, style = '', disabled = false]) => h('button', {
    type: 'button', class: style, role: selected === undefined ? 'menuitem' : 'menuitemradio', disabled,
    'aria-checked': selected === undefined ? null : String(value === selected),
    onclick: () => { menu.hidePopover(); onSelect(value); },
  }, label));
  const menu = h('div', { class: 'menu', role: 'menu', popover: 'auto' }, items);
  menu.addEventListener('toggle', (event) => { if (event.newState === 'closed') { menu.remove(); anchor.focus(); } });
  menu.addEventListener('keydown', (event) => {
    const step = { ArrowDown: 1, ArrowUp: -1 }[event.key];
    if (!step) return;
    event.preventDefault();
    const enabled = items.filter((item) => !item.disabled);
    enabled[(enabled.indexOf(document.activeElement) + step + enabled.length) % enabled.length]?.focus();
  });
  (anchor.closest('dialog') || document.body).append(menu); // the rest of the page is inert under a dialog
  menu.showPopover();
  const place = anchor.getBoundingClientRect();
  const left = Math.min(place.left, innerWidth - menu.offsetWidth - 12);
  const below = place.bottom + 4;
  const top = below + menu.offsetHeight > innerHeight - 8 ? place.top - menu.offsetHeight - 4 : below;
  menu.style.left = `${Math.max(12, left)}px`;
  menu.style.top = `${Math.max(8, top)}px`;
  (items[options.findIndex(([value]) => value === selected)] || items.find((item) => !item.disabled))?.focus();
}

/** Like MrttChoice: a title and a pill with the chosen option. */
export function choice(title, selected, options, onSelect, disabled = false) {
  const caption = h('span', { class: 'clamp' });
  const control = h('button', { type: 'button', disabled, 'aria-haspopup': 'menu', onclick: () => openMenu(control, options, selected, (value) => {
    if (value === selected) return;
    selected = value;
    show();
    onSelect(value);
  }) }, caption, icon('down', 's20'));
  const show = () => {
    caption.textContent = options.find(([value]) => value === selected)?.[1] ?? selected;
    control.setAttribute('aria-label', `${title}: ${caption.textContent}`);
  };
  show();
  return h('div', { class: 'choice' }, text(title, '', 'span'), control);
}

export function segments(options, selected, onSelect) {
  return h('div', { class: 'segments', role: 'radiogroup' }, options.map(([value, label, image]) => h('button', {
    type: 'button', role: 'radio', 'aria-checked': String(value === selected), onclick: () => value !== selected && onSelect(value),
  }, value === selected && icon('check', 's18'), image && icon(image), label)));
}

/**
 * build(view) returns {body, actions}; view.update() redraws, view.run(work)
 * blocks the dialog while work runs and shows its error.
 */
export function openDialog(title, build, onClose) {
  const heading = h('h2', {}, title);
  const body = h('section', {});
  const actions = h('footer', {});
  const element = h('dialog', { autofocus: true, tabIndex: -1 }, h('header', {}, heading), body, actions);
  const view = {
    busy: false, error: '', open: true,
    title: (value) => { heading.textContent = value; },
    close() {
      if (!view.open) return;
      view.open = false;
      element.close();
      element.remove();
      onClose?.();
    },
    update() {
      if (!view.open) return;
      const top = body.scrollTop;
      const built = build(view);
      body.replaceChildren(column(built.body, view.busy && busyLine(), view.error && failed(view.error)));
      actions.replaceChildren(...built.actions.flat().filter(Boolean));
      if (view.busy) for (const control of element.querySelectorAll('button, input, textarea')) control.disabled = true;
      body.scrollTop = top;
    },
    async run(work) {
      if (view.busy) return;
      view.busy = true;
      view.error = '';
      view.update();
      try {
        await work();
      } catch (error) {
        view.error = error.message;
      }
      view.busy = false;
      view.update();
      if (view.error) body.scrollTop = body.scrollHeight;
    },
  };
  element.addEventListener('cancel', (event) => { event.preventDefault(); if (!view.busy) view.close(); });
  document.body.append(element);
  view.update();
  element.showModal();
  return view;
}

/** A question with one action. work may throw: the error stays in the dialog. */
export function confirmDialog(title, message, action, work, danger = false) {
  return openDialog(title, (view) => ({
    body: text(message, 'pre'),
    actions: [
      button('Отмена', 'text', view.close),
      button(action, danger ? 'filled danger' : 'filled', () => view.run(async () => { await work(); view.close(); })),
    ],
  }));
}

export function toast(message) {
  document.querySelector('.toast')?.remove();
  const element = h('div', { class: 'toast', role: 'status', popover: 'manual' }, message);
  document.body.append(element);
  element.showPopover();
  setTimeout(() => element.remove(), 3500);
}

export async function copy(value) {
  try {
    await navigator.clipboard.writeText(value);
  } catch { // no clipboard API on plain HTTP
    const area = h('textarea', { value });
    (document.querySelector('dialog[open]:last-of-type') || document.body).append(area);
    area.select();
    document.execCommand('copy');
    area.remove();
  }
  toast('Скопировано');
}

export function bytes(value) {
  if (value >= 2 ** 30) return `${(value / 2 ** 30).toFixed(2)} ГБ`;
  if (value >= 2 ** 20) return `${(value / 2 ** 20).toFixed(1)} МБ`;
  if (value >= 2 ** 10) return `${(value / 2 ** 10).toFixed(0)} КБ`;
  return `${value || 0} Б`;
}

export const date = (seconds) => new Date(seconds * 1000).toLocaleDateString('ru-RU', { day: '2-digit', month: '2-digit', year: 'numeric' });
