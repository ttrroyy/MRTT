// SPDX-License-Identifier: GPL-3.0-only
import {
  bytes, busyLine, button, card, choice, column, confirmDialog, copy, date, digits, failed, field, h, icon, iconButton, muted,
  noSpaces, openDialog, openMenu, row, segments, slot, stats, text, toast, toggle,
} from './ui.js';
import { letItSnow } from './snow.js';

const root = document.getElementById('app');
const SECTIONS = [['configs', 'Конфиги'], ['subscriptions', 'Подписки'], ['accounts', 'Аккаунты'], ['cascade', 'Каскад'],
  ['routing', 'Маршрутизация'], ['outbounds', 'Исходящие'], ['monitoring', 'Мониторинг']];
let servers = [];

// ---- API ----

async function api(method, path, body) {
  let response;
  try {
    response = await fetch(`/api/v1${path}`, {
      method, headers: body === undefined ? {} : { 'Content-Type': 'application/json' },
      body: body === undefined ? undefined : JSON.stringify(body),
    });
  } catch {
    throw new Error('Панель не отвечает. Проверьте соединение с VPS');
  }
  const reply = await response.json().catch(() => null);
  if (response.ok) return reply;
  const error = reply?.error || { message: `HTTP ${response.status}` };
  if (response.status === 401 && path !== '/login') showLogin();
  if ((error.code === 'host_key_unknown' || error.code === 'host_key_changed') && await trustKey(error)) return api(method, path, body);
  throw Object.assign(new Error(error.message), { code: error.code });
}
const get = (path) => api('GET', path);
const post = (path, body = {}) => api('POST', path, body);

function trustKey(error) {
  const { server_id: id, fingerprint } = error.details;
  const server = servers.find((item) => item.id === id);
  return new Promise((resolve) => {
    const view = openDialog(error.code === 'host_key_changed' ? 'SSH-ключ сервера изменился' : 'Новый SSH-сервер', () => ({
      body: [
        text(server ? `${name(server)} · ${server.host}` : 'Сервер', 'bold'),
        error.code === 'host_key_changed'
          ? failed('Если вы не переустанавливали VPS, это может быть перехват соединения. Сверьте отпечаток в консоли хостинга.')
          : text('Панель подключается к этому серверу впервые. Сверьте отпечаток, если есть с чем.'),
        h('code', { class: 'block mono' }, fingerprint),
      ],
      actions: [
        button('Отмена', 'text', () => view.close()),
        button('Доверять', 'filled', () => view.run(async () => {
          await post(`/servers/${id}/host-key`, { fingerprint });
          resolve(true);
          view.close();
        })),
      ],
    }), () => resolve(false)); // Esc closes the dialog too
  });
}

const name = (server) => server.name || server.host;
const node = (server) => `${server.name || 'VPS'} [${server.host}]`;
const exitName = (exit) => `${exit.name} [${exit.host}]`;

function flag(server) {
  if (!/^[A-Z]{2}$/.test(server.country)) return null;
  return h('img', { class: 'flag', src: `https://flagcdn.com/32x24/${server.country.toLowerCase()}.png`, alt: server.country,
    onerror: (event) => event.target.remove() });
}

// ---- Navigation: #/server/section ----

let screen = 0; // changes with every screen, so late answers of the previous one are dropped

function show(...children) {
  root.replaceChildren(...children.filter(Boolean));
}

async function open() {
  const current = ++screen;
  for (const dialog of document.querySelectorAll('dialog')) dialog.remove();
  const [, id, section] = location.hash.split('/');
  try {
    servers = (await get('/servers')).servers;
  } catch (error) {
    if (current === screen && error.code !== 'unauthorized') {
      show(h('div', { class: 'page' }, card(failed(error.message), button('Повторить', 'outlined', open))));
    }
    return;
  }
  if (current !== screen) return;
  const server = servers.find((item) => item.id === id);
  if (server) showServer(server, SECTIONS.some(([key]) => key === section) ? section : 'configs');
  else showServers();
}
const go = (path) => {
  if (location.hash === `#/${path}`) open();
  else location.hash = `/${path}`;
};
addEventListener('hashchange', open);

function showLogin() {
  screen++;
  let token = '';
  const view = slot(() => {
    const input = field('Ключ доступа', token, (value) => { token = value; }, { type: 'password', autocomplete: 'current-password' });
    return h('form', { class: 'card wide', onsubmit: async (event) => {
      event.preventDefault();
      try {
        await post('/login', { token });
        open();
      } catch (error) {
        toast(error.message);
      }
    } }, h('h1', {}, 'MRTT'), muted('Ключ показал установщик панели. Новый можно создать на VPS командой: mrtt-panel token create имя', 'small'),
    input, h('button', { class: 'filled full' }, 'Войти'));
  }, 'login');
  show(view);
  view.querySelector('input').focus();
}

// ---- Theme and panel settings ----

function applyTheme() {
  const mode = localStorage.theme || 'system';
  const winter = localStorage.palette === 'winter'; // this palette has no light side
  const dark = winter || mode === 'dark' || mode === 'system' && matchMedia('(prefers-color-scheme: dark)').matches;
  document.documentElement.dataset.theme = dark ? 'dark' : 'light';
  document.documentElement.dataset.palette = localStorage.palette || 'mrtt';
  letItSnow(winter);
}
matchMedia('(prefers-color-scheme: dark)').addEventListener('change', applyTheme);
applyTheme();

function showSettings() {
  openDialog('Настройки', (view) => ({
    body: [
      choice('Оформление', localStorage.theme || 'system', [['system', 'Системное'], ['light', 'Светлое'], ['dark', 'Тёмное']],
        (value) => { localStorage.theme = value; applyTheme(); }),
      choice('Палитра', localStorage.palette || 'mrtt', [['mrtt', 'MRTT'], ['indigo', 'Индиго'], ['forest', 'Лес'], ['espresso', 'Эспрессо'], ['winter', 'Зима']],
        (value) => { localStorage.palette = value; applyTheme(); }),
      button('Базы GeoIP и GeoSite', 'text start', showGeo),
      button('Ключи API', 'text start', showTokens),
      button('Выйти', 'text error start', async () => { await post('/logout').catch(() => {}); view.close(); showLogin(); }),
    ],
    actions: [button('Закрыть', 'text', view.close)],
  }));
}

function showGeo() {
  let sources = [];
  const view = openDialog('Базы GeoIP и GeoSite', ({ close }) => ({
    body: sources.map((source) => row(h('div', { class: 'column tight grow' },
      text(`${source.name} · ${source.kind === 'geoip' ? 'GeoIP' : 'GeoSite'}`),
      muted(source.installed ? `Обновлена ${date(source.updated_at)}` : 'Не установлена')))),
    actions: [button('Закрыть', 'text', close), button('Обновить', 'filled', () => view.run(async () => {
      sources = (await post('/geo/update')).sources;
    }))],
  }));
  view.run(async () => { sources = (await get('/geo')).sources; });
}

function showTokens() {
  let tokens = [];
  let created = null;
  let title = '';
  let scope = 'full';
  const load = async () => { tokens = (await get('/tokens')).tokens; };
  const view = openDialog('Ключи API', () => ({
    body: [
      muted('Запросам нужен заголовок Authorization: Bearer с ключом. Описание методов: /api/v1/openapi.json'),
      created && card(text('Новый ключ. Больше он не будет показан.'), h('code', { class: 'block mono' }, created),
        button('Скопировать', 'outlined full', () => copy(created))),
      tokens.map((token) => row(h('div', { class: 'column tight grow' }, text(token.name, 'ellipsis'),
        muted(`${token.scope === 'full' ? 'Полный доступ' : 'Только просмотр'} · ${date(token.created_at)}`)),
      iconButton('delete', `Отозвать ${token.name}`, () => confirmDialog('Отозвать ключ?', `Программы с ключом «${token.name}» потеряют доступ.`,
        'Отозвать', async () => { await api('DELETE', `/tokens/${token.id}`); view.run(load); }, true)))),
      h('div', { class: 'fields' }, field('Название нового ключа', title, (value) => { title = value; }, { maxLength: 64 })),
      choice('Доступ', scope, [['full', 'Полный'], ['read', 'Только просмотр']], (value) => { scope = value; }),
    ],
    actions: [button('Закрыть', 'text', () => view.close()), button('Создать', 'filled', () => view.run(async () => {
      created = (await post('/tokens', { name: title, scope })).token;
      title = '';
      await load();
    }))],
  }));
  view.run(load);
}

// ---- Server list ----

function showServers() {
  let selected = null; // a Set in multiselect mode
  const view = slot(serverList, '');
  show(view);

  function serverList() {
    const many = selected !== null;
    const redraw = () => view.update();
    return [
      h('div', { class: 'head row' },
        h('div', { class: 'column tight grow' }, h('h1', {}, many ? 'Выберите серверы' : 'Серверы'),
          muted(many ? `Выбрано: ${selected.size}` : 'VPS, на которые вы ставите MRTT. Установка и настройка подключения выполняются по SSH.')),
        many ? button('Отмена', 'text', () => { selected = null; redraw(); }) : iconButton('settings', 'Настройки', showSettings)),
      h('div', { class: 'page' },
        servers.length > 1 && !many && h('button', { type: 'button', class: 'outlined with-icon', onclick: () => { selected = new Set(); redraw(); } },
          icon('upload', 's20'), 'Обновить несколько серверов'),
        servers.length === 0 && card(row(icon('server'), text('Серверов пока нет', 'bold')),
          muted('1. Добавьте VPS: адрес, SSH-логин и пароль или ключ.\n2. Откройте сервер и установите MRTT.\n'
            + '3. Создайте конфиги и подписки и раздайте их ссылкой или QR-кодом.', 'small pre')),
        servers.map((server) => h('div', {
          class: 'card link', role: 'button', tabIndex: 0, onkeydown: (event) => { if (event.key === 'Enter') event.currentTarget.click(); },
          onclick: () => {
            if (!many) return go(server.id);
            if (!selected.delete(server.id)) selected.add(server.id);
            redraw();
          },
        }, row(many ? h('input', { type: 'checkbox', checked: selected.has(server.id), tabIndex: -1, 'aria-label': name(server) }) : icon('server'),
          h('div', { class: 'column tight grow' }, h('h2', { class: 'ellipsis' }, name(server)),
            h('div', { class: 'row' }, flag(server), muted(server.local ? `${server.host} · VPS с панелью · UDP ${server.port}`
              : `${server.host} · SSH ${server.ssh_port} · UDP ${server.port}`, 'small ellipsis')))))),
        !many && h('button', { type: 'button', class: 'add', onclick: () => serverForm(null) }, icon('add'), 'Добавить сервер'),
        many && selected.size > 0 && button(`Установить на выбранные (${selected.size})`, 'filled full', () => {
          const targets = servers.filter((server) => selected.has(server.id));
          confirmDialog('Установка на серверы', targets.map((server) => (server.name ? `${server.name} · ${server.host}` : server.host)).join('\n'),
            'Установить', async () => {
              const errors = [];
              for (const server of targets) {
                await post(`/servers/${server.id}/install`).catch((error) => errors.push(`${name(server)}: ${error.message}`));
              }
              selected = null;
              if (errors.length) throw new Error(errors.join('\n'));
              showJobs();
            });
        })),
    ];
  }
}

const jobTitle = { install: 'Установка MRTT', uninstall: 'Удаление MRTT' };

function jobStatus(job, title) {
  return column(
    row(job.state === 'running' && h('span', { class: 'spinner' }), job.state === 'failed' && h('span', { class: 'error row' }, icon('alert', 's18')),
      job.state === 'done' && icon('check', 's18'), text(title, 'grow bold ellipsis'), job.state === 'running' && muted(`${Math.floor(job.progress * 100)}%`)),
    job.state === 'running' && text(job.message, 'tiny ellipsis'),
    job.state === 'running' && h('progress', { value: job.progress, max: 1 }),
    job.state === 'failed' && failed(job.message), job.state === 'cancelled' && muted('Остановлено'), job.warning && failed(job.warning),
  );
}

function showJobs() {
  let jobs = [];
  const view = openDialog('Установка на серверы', () => ({
    body: jobs.map((job) => jobStatus(job, name(servers.find((server) => server.id === job.server_id) || { host: 'Сервер' }))),
    actions: [button('Закрыть', 'text', () => { view.close(); open(); })],
  }));
  (async () => {
    while (view.open) {
      try {
        const latest = new Map();
        for (const job of (await get('/jobs')).jobs) if (!latest.has(job.server_id)) latest.set(job.server_id, job);
        jobs = [...latest.values()];
        view.update();
        if (jobs.every((job) => job.state !== 'running')) return;
      } catch { /* the next attempt may work */ }
      await sleep(1500);
    }
  })();
}

const sleep = (ms) => new Promise((resolve) => { setTimeout(resolve, ms); });

const tunnelDomain = /^(?:[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?\.){2,}[a-z0-9-]{2,63}$/;

function tunnelHint(domain, host) {
  if (!domain) return 'Через MDTT конфиги с серверной привязкой получают TURN. Укажите поддомен своего домена.';
  if (!tunnelDomain.test(domain)) return 'Нужен поддомен, например t.example.com.';
  const dot = domain.indexOf('.');
  const ns = `${domain.slice(0, dot)}-ns.${domain.slice(dot + 1)}`;
  return `У регистратора добавьте две записи:\nA  ${ns} → ${/^[0-9.]+$/.test(host) ? host : 'IP сервера'}\nNS ${domain} → ${ns}\nMDTT поставится при установке MRTT.`;
}

function serverForm(server) {
  const form = server ? { ...server } : { name: '', host: '', local: false, ssh_login: 'root', ssh_port: 22, port: 56000, api_port: 56002,
    raw_port: 56003, docker: false, dns1: '1.1.1.1', dns2: '1.0.0.1', dns_domain: '' };
  Object.assign(form, { ssh_password: '', ssh_key: '', ssh_key_passphrase: '' });
  let auth = server?.ssh_auth === 'key' ? 'key' : 'password';
  const canBeLocal = !server && !servers.some((item) => item.local);
  const bind = (key, label, options) => field(label, form[key], (value) => { form[key] = value; }, options);
  const port = (key, label) => field(label, form[key], (value) => { form[key] = value; }, { inputMode: 'numeric', filter: digits(5) });
  const saved = server && auth === server.ssh_auth ? { placeholder: 'Сохранён, пусто — не менять' } : {};
  const file = h('input', { type: 'file', hidden: true, onchange: async () => {
    const chosen = file.files[0];
    file.value = '';
    if (!chosen) return;
    const key = chosen.size <= 65536 ? (await chosen.text()).trim() : '';
    if (!/^-----BEGIN (?:[A-Z0-9]+ )*PRIVATE KEY-----/.test(key)) return toast('Не удалось прочитать приватный SSH-ключ');
    form.ssh_key = key;
    view.update();
  } });
  const view = openDialog(server ? 'Сервер' : 'Новый сервер', () => {
    const hint = slot(() => h('p', { class: `small pre ${form.dns_domain && !tunnelDomain.test(form.dns_domain) ? 'error' : 'muted'}` },
      tunnelHint(form.dns_domain, form.host)), '');
    return {
      body: h('div', { class: 'fields' },
        canBeLocal && row(h('div', { class: 'column tight grow' }, text('Этот VPS'), muted('Сервер, на котором работает панель. SSH не нужен.')),
          toggle('Этот VPS', form.local, (value) => { form.local = value; view.update(); })),
        bind('name', 'Название (необязательно)', { maxLength: 64 }),
        field(form.local ? 'Внешний IP (пусто — определить)' : 'IP или домен VPS', form.host, (value) => { form.host = value; hint.update(); }, { filter: noSpaces }),
        !form.local && [
          h('h3', {}, 'Доступ по SSH'),
          row(bind('ssh_login', 'SSH-логин', { filter: noSpaces }), port('ssh_port', 'SSH-порт')),
          segments([['password', 'Пароль'], ['key', 'SSH-ключ']], auth, (value) => { auth = value; view.update(); }),
          auth === 'key' ? [
            button('Выбрать файл SSH-ключа', 'outlined full', () => file.click()),
            bind('ssh_key', 'Приватный ключ (PEM / OpenSSH)', { tag: 'textarea', rows: 3, ...(auth === server?.ssh_auth ? saved : {}) }),
            bind('ssh_key_passphrase', 'Пароль ключа (если есть)', { type: 'password', autocomplete: 'new-password' }),
          ] : bind('ssh_password', 'SSH-пароль', { type: 'password', autocomplete: 'new-password', ...(auth === server?.ssh_auth ? saved : {}) }),
        ],
        h('hr'),
        h('h3', {}, 'Порты MRTT'),
        row(port('port', 'Порт MRTT'), port('api_port', 'TCP-порт API')),
        port('raw_port', 'UDP-порт raw-режима'),
        h('hr'),
        row(h('div', { class: 'column tight grow' }, text('Установить в Docker'), muted('Сервер работает в контейнере с сетью VPS, Docker ставится сам.')),
          toggle('Установить в Docker', form.docker, (value) => { form.docker = value; })),
        row(bind('dns1', 'DNS 1', { filter: noSpaces }), bind('dns2', 'DNS 2', { filter: noSpaces })),
        field('Домен MDTT', form.dns_domain, (value) => { form.dns_domain = value; hint.update(); },
          { filter: (value) => noSpaces(value.toLowerCase()).slice(0, 120) }),
        hint),
      actions: [
        button('Отмена', 'outlined grow', () => view.close()),
        button('Сохранить', 'filled grow', () => view.run(save)),
      ],
    };
  });

  async function save() {
    const body = { name: form.name, host: form.host, port: Number(form.port), api_port: Number(form.api_port), raw_port: Number(form.raw_port),
      docker: form.docker, dns1: form.dns1, dns2: form.dns2, dns_domain: form.dns_domain };
    if (form.local) {
      if (!server) body.local = true;
    } else {
      Object.assign(body, { ssh_login: form.ssh_login, ssh_port: Number(form.ssh_port) });
      if (auth === 'password' && form.ssh_password) body.ssh_password = form.ssh_password;
      if (auth === 'key' && form.ssh_key) Object.assign(body, { ssh_key: form.ssh_key, ssh_key_passphrase: form.ssh_key_passphrase });
      if (server && auth !== server.ssh_auth && !body.ssh_password && !body.ssh_key) {
        throw new Error(auth === 'key' ? 'Вставьте приватный SSH-ключ' : 'Укажите SSH-пароль');
      }
    }
    const result = server ? await api('PATCH', `/servers/${server.id}`, body) : await post('/servers', body);
    view.close();
    if (!server || !result.installed) {
      servers = [...servers.filter((item) => item.id !== result.id), result];
      // An installation made by the app is taken over as it is.
      await post(`/servers/${result.id}/connect`).then(() => toast('Найден установленный MRTT'),
        (error) => { if (error.code !== 'not_installed') toast(error.message); });
    }
    go(result.id);
  }
}

// ---- Server screen ----

function showServer(server, section) {
  const current = screen;
  const alive = () => current === screen;
  const path = `/servers/${server.id}`;
  let job = null;

  const install = () => confirmDialog('Установка MRTT', `Установить или обновить MRTT на ${server.host}?`, 'Установить', async () => {
    job = await post(`${path}/install`);
    watch();
  });
  const uninstall = () => confirmDialog('Удаление MRTT', `Удалить MRTT с ${server.host}?`, 'Удалить', async () => {
    job = await post(`${path}/uninstall`);
    watch();
  }, true);
  const rename = () => {
    let value = name(server);
    openDialog('Название сервера', (view) => ({
      body: h('div', { class: 'fields' }, field('Например, Frankfurt #1', value, (next) => { value = next; }, { maxLength: 64 })),
      actions: [button('Отмена', 'text', view.close), button('Сохранить', 'filled', () => view.run(async () => {
        await api('PATCH', path, { name: value });
        view.close();
        open();
      }))],
    }));
  };
  const remove = () => {
    let force = false;
    const view = openDialog('Удалить VPS?', () => ({
      body: [
        text('Каскады с этим VPS будут удалены, а его профили исчезнут из подписок. Связанные правила серверной маршрутизации переключатся на «Напрямую».'),
        force && text('Можно удалить VPS только из панели. Каскады и подписки, которые ссылаются на него на других VPS, тогда останутся — уберите их вручную.'),
      ],
      actions: [button('Отмена', 'text', () => view.close()), button(force ? 'Удалить без очистки' : 'Удалить', 'filled danger', () => view.run(async () => {
        try {
          await api('DELETE', `${path}${force ? '?force=1' : ''}`);
        } catch (error) {
          force = true;
          throw error;
        }
        view.close();
        go('');
      }))],
    }));
  };

  const content = h('div');
  const status = slot(() => (job && job.state !== 'done' ? h('div', { class: 'page' }, card(
    jobStatus(job, job.state === 'failed' ? (job.kind === 'install' ? 'Установка не удалась' : 'Удаление не удалось') : jobTitle[job.kind]),
    job.state === 'running' ? button('Остановить', 'text start', () => post(`/jobs/${job.id}/cancel`).catch((error) => toast(error.message)))
      : h('div', { class: 'stats' }, button('Ещё раз', 'filled', job.kind === 'install' ? install : uninstall),
        button('Изменить доступ', 'outlined', () => serverForm(server))),
  )) : null), '');

  async function watch() {
    while (alive() && job) {
      status.update();
      content.hidden = tabs.hidden = job.state === 'running';
      if (job.state !== 'running') {
        if (job.warning) toast(job.warning);
        if (job.state === 'done') open();
        return;
      }
      await sleep(1500);
      job = await get(`/jobs/${job.id}`).catch(() => job);
    }
  }

  const tabs = h('div', { class: 'tabs', role: 'tablist' }, SECTIONS.map(([key, title]) => h('button', {
    type: 'button', role: 'tab', 'aria-selected': String(key === section), onclick: () => go(`${server.id}/${key}`),
  }, title)));
  const menu = iconButton('more', 'Действия с сервером', () => openMenu(menu, [
    ['edit', 'Изменить доступ'], ['install', 'Установить / обновить', '', job?.state === 'running'],
    ['uninstall', 'Удалить MRTT с сервера', '', job?.state === 'running'], ['rename', 'Переименовать'], ['remove', 'Убрать из списка', 'error'],
  ], undefined, (action) => ({ edit: () => serverForm(server), install, uninstall, rename, remove })[action]()));

  show(h('div', { class: 'bar row' }, iconButton('back', 'Назад к серверам', () => go('')),
    h('div', { class: 'column tight grow' }, h('h2', { class: 'ellipsis' }, name(server)),
      server.name && server.name !== server.host && h('div', { class: 'row' }, flag(server), muted(server.host))), menu),
  status, tabs, content);
  tabs.querySelector('[aria-selected="true"]').scrollIntoView({ block: 'nearest', inline: 'center' });

  if (server.installed) {
    ({ configs: configsSection, subscriptions: subscriptionsSection, accounts: accountsSection, cascade: cascadeSection,
      routing: routingSection, outbounds: outboundsSection, monitoring: monitoringSection })[section]({ server, path, content, alive });
  } else {
    content.replaceChildren(h('div', { class: 'page' }, card(text('MRTT на этом сервере ещё не установлен'),
      button('Установить MRTT', 'filled full', install),
      button('Найти установленный', 'outlined full', async () => {
        try {
          await post(`${path}/connect`);
          open();
        } catch (error) {
          toast(error.message);
        }
      }))));
  }
  get('/jobs').then(({ jobs }) => {
    if (!alive() || job) return;
    job = jobs.find((item) => item.server_id === server.id) || null;
    if (job?.state === 'done') job = null;
    if (job) watch();
  }, () => {});
}

/** Draws a section: state is loaded with load() and shown with draw(). */
function section({ content, alive }, load, draw) {
  const view = {
    data: null, busy: false, message: '', error: '',
    update() {
      if (alive()) content.replaceChildren(h('div', { class: 'page' }, draw(view)));
    },
    /** Runs work, then reads the state again. */
    async run(work, done = '') {
      if (view.busy) return;
      view.busy = true;
      view.message = view.error = '';
      view.update();
      try {
        await work?.();
        view.message = done;
      } catch (error) {
        view.error = error.message;
      }
      try {
        view.data = await load();
      } catch (error) {
        view.error ||= error.message;
      }
      view.busy = false;
      view.update();
    },
  };
  queueMicrotask(() => view.run()); // draw() uses the returned view
  return view;
}

const loading = (view) => (view.error ? card(failed(view.error), button('Повторить', 'text start', () => view.run())) : busyLine());

// ---- Accounts of a config or subscription ----

/** value: {accounts: {vk: [], max: []}, provider}; changed in place. */
function accountSlots(server, value) {
  let available = null;
  let error = '';
  const view = slot(() => {
    const own = (provider) => (available || []).filter((account) => account.provider === provider).map((account) => account.id);
    const rows = [['vk', 'VK'], ['max', 'MAX']].flatMap(([provider, title]) => {
      const chosen = value.accounts[provider] || [];
      // One row per account and one more while there is something to add.
      return [...chosen, ''].map((current, index) => {
        const free = own(provider).filter((id) => id === current || !chosen.includes(id));
        if (index > 0 && !current && !free.length) return null;
        const options = [...new Set([...free, current])].filter(Boolean).map((id) => [id, id]);
        return choice(index === 0 ? `Аккаунт ${title}` : `Ещё ${title}`, current, [['', 'Нет'], ...options], (id) => {
          const next = [...chosen];
          next[index] = id;
          value.accounts[provider] = next.filter(Boolean);
          view.update();
        }, available === null);
      });
    });
    return [rows,
      Object.values(value.accounts).some((ids) => ids.length > 1)
        && muted('Потоки делятся между аккаунтами. Если один не отвечает, сервер берёт следующий.'),
      choice('Сервис по умолчанию', value.provider || 'vk', [['vk', 'VK'], ['max', 'MAX']], (provider) => { value.provider = provider; }),
      error ? failed(error) : available?.length === 0 && muted('Аккаунтов на сервере пока нет. Добавьте их во вкладке «Аккаунты».')];
  });
  get(`/servers/${server.id}/accounts`).then((reply) => { available = reply.accounts; view.update(); },
    (failure) => { error = failure.message; view.update(); });
  return view;
}

const copyAccounts = (list) => ({ vk: [...(list?.vk || [])], max: [...(list?.max || [])] });

// ---- Configs ----

function configsSection(context) {
  const { server, path } = context;
  let query = '';
  const view = section(context, () => get(`${path}/configs`), () => {
    const list = view.data && slot(() => {
      const { configs, warnings } = view.data;
      const found = configs.filter((config) => `${config.label} ${config.password}`.toLowerCase().includes(query.toLowerCase()));
      return [
        view.error && h('section', { class: 'card alarm' }, view.error),
        warnings.map((warning) => h('section', { class: 'card alarm small' }, warning)),
        !configs.length && h('div', { class: 'center muted' }, 'Паролей пока нет'),
        configs.length > 0 && !found.length && h('div', { class: 'center muted' }, `Ничего не найдено по запросу «${query}»`),
        found.map(configCard),
      ];
    }, 'column list');
    return [
      button('Создать конфиг', 'filled full', () => configForm(null), !view.data),
      view.data && h('div', { class: 'search flush' }, icon('search'), h('input', { value: query, placeholder: 'Поиск', 'aria-label': 'Поиск',
        oninput: (event) => { query = event.target.value; list.update(); } })),
      view.busy && busyLine(),
      view.data ? list : view.error && loading(view),
    ];
  });

  const exitLabel = (config) => {
    const exit = view.data.exits.find((item) => item.id === (config.exit || view.data.default_exit));
    return exit ? exitName(exit) : `Входная нода [${server.host}]`;
  };
  const devices = (config) => `${config.devices.length + config.subscriptions.length}/${config.max_devices || '∞'}`;
  const traffic = (config) => bytes(config.up_bytes + config.down_bytes);
  const replace = (config) => {
    view.data.configs = view.data.configs.map((item) => (item.id === config.id ? config : item));
    view.update();
  };

  function configCard(config) {
    const own = (event) => (work) => { event.stopPropagation(); work(); };
    return h('section', { class: 'card wide link', onclick: () => configDetails(config) },
      row(h('h2', { class: 'grow ellipsis' }, config.label || 'Конфиг MRTT'),
        toggle('Доступ к конфигу', config.enabled, async (enabled) => {
          try {
            replace(await api('PATCH', `${path}/configs/${config.id}`, { enabled }));
          } catch (error) {
            toast(error.message);
            view.update();
          }
        }),
        iconButton('edit', 'Редактировать конфиг', (event) => own(event)(() => configForm(config))),
        iconButton('delete', 'Удалить', (event) => own(event)(() => confirmDialog('Удалить пароль?',
          `Пароль «${config.label}» и все привязанные устройства будут удалены безвозвратно.`, 'Удалить', async () => {
            await api('DELETE', `${path}/configs/${config.id}`);
            view.run();
          }, true)))),
      stats(['Аккаунт VK', config.accounts.vk?.join(', ') || 'нет'], ['Аккаунт MAX', config.accounts.max?.join(', ') || 'нет']),
      stats(['Выход по умолчанию', exitLabel(config)]),
      config.subscriptions.map((title) => text(`Подписка - ${title}`, 'small')),
      stats(['Истекает', config.expires_at ? date(config.expires_at) : 'бессрочно'], ['Устройства', devices(config)], ['Трафик', traffic(config)]));
  }

  function configForm(config) {
    const form = { label: config?.label || '', days: config ? '' : '30', devices: config?.max_devices ? String(config.max_devices) : '',
      accounts: copyAccounts(config?.accounts), exit: config?.exit || '',
      provider: config?.provider || (config?.accounts.max && !config?.accounts.vk ? 'max' : 'vk') };
    const slots = accountSlots(server, form);
    openDialog(config ? 'Редактировать профиль' : 'Новый профиль', (dialog) => ({
      body: [h('div', { class: 'fields' },
        field('Имя (кому выдан)', form.label, (value) => { form.label = value; }, { placeholder: 'например, Иван Петров', maxLength: 128 }),
        row(field(config ? 'Продлить (дней)' : 'Дней', form.days, (value) => { form.days = value; },
          { inputMode: 'numeric', filter: digits(3), hint: '0 — бессрочно' }),
        field('Устройств', form.devices, (value) => { form.devices = value; }, { inputMode: 'numeric', filter: digits(2), placeholder: 'Без лимита' })),
        config && muted('Оставьте «Продлить» пустым, чтобы не менять срок действия.')),
      slots,
      choice('Выходной IP', form.exit, [['', 'Как на сервере'], ['direct', 'Этот сервер'], ...view.data.exits.map((exit) => [exit.id, exit.name])],
        (value) => { form.exit = value; })],
      actions: [button('Отмена', 'text', dialog.close), button(config ? 'Сохранить' : 'Создать', 'filled', () => dialog.run(async () => {
        const body = { label: form.label, max_devices: Number(form.devices) };
        if (form.days !== '') body.days = Number(form.days);
        const bound = form.accounts.vk.length + form.accounts.max.length > 0;
        const before = copyAccounts(config?.accounts);
        if (JSON.stringify(before) !== JSON.stringify(form.accounts) || config && bound && body.days !== undefined) body.accounts = form.accounts;
        if (bound && form.provider !== config?.provider) body.provider = form.provider;
        if (form.exit !== (config?.exit || '')) body.exit = form.exit;
        const saved = config ? await api('PATCH', `${path}/configs/${config.id}`, body) : await post(`${path}/configs`, body);
        dialog.close();
        if (!config) configDetails(saved);
        view.run();
      }))],
    }));
  }

  function configDetails(config) {
    const dialog = openDialog(config.label || 'Конфиг MRTT', () => ({
      body: [
        config.link ? [qr(`${path}/configs/${config.id}/qr.svg`), muted('Ссылка подключения', 'tiny'),
          row(text(config.link, 'grow mono small ellipsis'), iconButton('copy', 'Скопировать', () => copy(config.link)))]
          : muted('Ссылка доступна с ключом полного доступа.'),
        h('hr'),
        config.password && stats(['Пароль', config.password]),
        stats(['Устройства', devices(config)], ['Трафик', traffic(config)]),
        muted(`Скачано ${bytes(config.down_bytes)} · отдано ${bytes(config.up_bytes)}`),
        button('Сбросить трафик', 'text start', () => dialog.run(async () => {
          await post(`${path}/configs/reset-traffic`, { configs: [config.id] });
          config = { ...config, down_bytes: 0, up_bytes: 0 };
          replace(config);
          toast('Трафик сброшен');
        })),
        view.data.routing_profiles.length > 0 && choice('Профиль маршрутизации', config.routing_profile,
          [['', 'Без профиля маршрутизации'], ...view.data.routing_profiles.map((profile) => [profile.id, profile.name])],
          (value) => dialog.run(async () => {
            config = await api('PATCH', `${path}/configs/${config.id}`, { routing_profile: value });
            replace(config);
          })),
        config.devices.length + config.subscriptions.length > 0 && [h('hr'), h('h3', { class: 'muted' }, 'Привязанные устройства'),
          config.subscriptions.map((title) => text(`Подписка - ${title}`)),
          config.devices.map((device) => row(text(device, 'grow mono small ellipsis'), iconButton('close', 'Открепить устройство', () => dialog.run(async () => {
            await api('DELETE', `${path}/configs/${config.id}/devices/${encodeURIComponent(device)}`);
            config = await get(`${path}/configs/${config.id}`);
            replace(config);
          }))))],
      ],
      actions: [button('Закрыть', 'text', () => dialog.close())],
    }));
  }
}

const qr = (path) => h('img', { class: 'qr', src: `/api/v1${path}`, alt: 'QR-код для подключения',
  onerror: (event) => event.target.replaceWith(muted('Ссылка слишком длинная для QR-кода, скопируйте её.')) });

// ---- Subscriptions ----

function subscriptionsSection(context) {
  const { server, path } = context;
  const view = section(context, async () => (await get(`${path}/subscriptions`)).subscriptions, () => [
    button('Создать подписку', 'filled full', () => subscriptionForm(null), !view.data),
    view.data && view.error && failed(view.error),
    view.busy && busyLine(),
    view.data?.length > 0 && button('Настройки всех подписок', 'outlined start', bulk),
    view.data ? view.data.map((item) => card(row(
      h('div', { class: 'column tight grow link', onclick: () => details(item) }, h('h2', { class: 'ellipsis' }, item.name), muted(`Конфигов · ${item.configs}`)),
      toggle('Подписка включена', item.enabled, (enabled) => view.run(() => post(`${path}/subscriptions/${item.id}/enabled`, { enabled })), view.busy),
      iconButton('edit', 'Редактировать подписку', () => subscriptionForm(item), view.busy),
      iconButton('delete', 'Удалить подписку', () => confirmDialog('Удалить подписку?', `Сервер отзовёт все ключи подписки «${item.name}».`, 'Удалить', async () => {
        await api('DELETE', `${path}/subscriptions/${item.id}`);
        view.run();
      }, true), view.busy)))) : view.error && loading(view),
    view.data?.length === 0 && text('Подписок пока нет'),
  ]);

  function bulk() {
    const form = { accounts: { vk: [], max: [] }, provider: 'vk' };
    const slots = accountSlots(server, form);
    openDialog('Для всех подписок', (dialog) => ({
      body: slots,
      actions: [button('Отмена', 'text', dialog.close), button('Применить', 'filled', () => dialog.run(async () => {
        reportBulk(await post(`${path}/subscriptions/accounts`, form));
        dialog.close();
        view.run();
      }))],
    }));
  }

  function details(item) {
    let full = null;
    const dialog = openDialog(item.name, () => ({
      body: [
        text(item.enabled ? 'Подписка включена' : 'Подписка отключена'),
        full && [
          full.servers.filter((part) => part.configs.length).map((part) => text(`${part.name || 'VPS'} · ${part.host} · ${part.configs.length}`)),
          text(`Устройства · ${full.devices.length} / ${full.max_devices || '∞'}`),
          full.devices.map((device) => muted(device.slice(0, 12), 'tiny mono')),
          full.link ? qr(`${path}/subscriptions/${item.id}/qr.svg`) : text('Нет доступной ссылки подписки.'),
        ],
      ],
      actions: [button('Закрыть', 'text', () => dialog.close()), full?.link && button('Копировать ссылку', 'filled', () => copy(full.link))],
    }));
    dialog.run(async () => { full = await get(`${path}/subscriptions/${item.id}`); });
  }

  function subscriptionForm(item) {
    const nodes = [server, ...servers.filter((other) => other.id !== server.id && other.installed)];
    const form = { name: item?.name || '', devices: String(item?.max_devices || 0), days: '', provider: item?.provider || 'vk', exit: 'keep' };
    const parts = Object.fromEntries(nodes.map((other) => [other.id, { configs: new Set(), accounts: { vk: [], max: [] } }]));
    const lists = {};
    let exits = [];
    let accountNode = server.id;
    let ready = false;
    const slots = {};
    const slotsFor = (id) => {
      // One service for the whole subscription, separate accounts on every server.
      slots[id] ||= accountSlots(nodes.find((other) => other.id === id), {
        accounts: parts[id].accounts, get provider() { return form.provider; }, set provider(value) { form.provider = value; } });
      slots[id].update();
      return slots[id];
    };
    const dialog = openDialog('Подписка MRTT', () => ({
      body: [h('div', { class: 'fields' },
        field('Название', form.name, (value) => { form.name = value; }, { maxLength: 100 }),
        field('Лимит устройств подписки', form.devices, (value) => { form.devices = value; },
          { inputMode: 'numeric', filter: digits(5), hint: '0 — без лимита устройств подписки' }),
        field('Срок действия, дней', form.days, (value) => { form.days = value; }, { inputMode: 'numeric', filter: digits(3),
          hint: item?.expires_at ? `До ${date(item.expires_at)}. Пусто — сохранить` : '0 — без собственного срока. Действуют сроки профилей' })),
      ready && [
        nodes.length > 1 && choice('Аккаунты подписки на VPS', accountNode, nodes.map((other) => [other.id, `${other.name || 'VPS'} · ${other.host}`]),
          (value) => { accountNode = value; dialog.update(); }),
        slotsFor(accountNode),
        exits.length > 0 && choice('Каскад', form.exit, [['keep', 'Сохранить текущий'], ['', 'Общий каскад сервера'], ['direct', 'Напрямую'],
          ...exits.map((exit) => [exit.id, exit.name])], (value) => { form.exit = value; }),
        h('h3', {}, 'Профили подписки'),
        nodes.map((other) => {
          const chosen = parts[other.id].configs;
          const list = lists[other.id];
          const shown = Array.isArray(list) ? list.filter((config) => config.enabled || chosen.has(config.id)) : [];
          return [h('hr'), h('h3', {}, other.name || 'VPS'), row(flag(other), muted(other.host)),
            !list ? busyLine() : !Array.isArray(list) ? failed(list.error) : !shown.length ? muted('Нет доступных профилей')
              : shown.map((config) => h('label', { class: 'check' }, h('input', { type: 'checkbox', checked: chosen.has(config.id),
                onchange: (event) => (event.target.checked ? chosen.add(config.id) : chosen.delete(config.id)) }),
              h('span', { class: 'column tight' }, text(config.label || 'Профиль MRTT', '', 'span'),
                config.max_devices > 0 && !config.subscriptions.includes(item?.name)
                  && config.devices.length + config.subscriptions.length >= config.max_devices && muted('Лимит устройств профиля заполнен'))))];
        }),
      ]],
      actions: [button('Отмена', 'text', () => dialog.close()), button('Сохранить', 'filled', () => dialog.run(async () => {
        const body = { name: form.name, max_devices: Number(form.devices), provider: form.provider,
          servers: Object.fromEntries(Object.entries(parts).map(([id, part]) => [id, { configs: [...part.configs], accounts: part.accounts }])) };
        if (form.days !== '') body.days = Number(form.days);
        if (form.exit !== 'keep') body.exit = form.exit;
        if (item) await api('PUT', `${path}/subscriptions/${item.id}`, body);
        else await post(`${path}/subscriptions`, body);
        dialog.close();
        view.run();
      }), !ready)],
    }));
    dialog.run(async () => {
      if (item) {
        for (const part of (await get(`${path}/subscriptions/${item.id}`)).servers) {
          parts[part.server_id] = { configs: new Set(part.configs), accounts: copyAccounts(part.accounts) };
        }
      }
      ready = true;
      for (const other of nodes) {
        get(`/servers/${other.id}/configs`).then((reply) => {
          lists[other.id] = reply.configs;
          if (other.id === server.id) exits = reply.exits;
        }, (error) => { lists[other.id] = { error: error.message }; }).then(() => dialog.update());
      }
    });
  }
}

function reportBulk(result) {
  const failures = Object.entries(result.failed);
  if (failures.length) {
    throw new Error(`Применено: ${result.applied} из ${result.total}. Не применено: ${failures.map(([label, reason]) => `${label} (${reason})`).join(', ')}`);
  }
  toast(`Применено: ${result.applied}`);
}

// ---- Accounts ----

// Runs in the console of the owner's own signed-in page and copies what the server needs.
const maxSnippet = `(() => {
  const parse = v => { try { return JSON.parse(v) } catch { return v } };
  const auth = parse(localStorage.getItem('__oneme_auth'));
  const ids = v => [v?.deviceId, v?.device_id, v?.deviceID, v?.device?.id];
  const all = [...ids(auth)];
  for (const k of ['__oneme_device_id', '__oneme_deviceId', 'oneme_device_id', 'deviceId', 'device_id', 'deviceID']) {
    const v = parse(localStorage.getItem(k)); all.push(v, ...ids(v));
  }
  for (const k of Object.keys(localStorage)) if (k.startsWith('__oneme_')) all.push(...ids(parse(localStorage.getItem(k))));
  const device_id = all.find(v => typeof v === 'string' && /^\\S{4,128}$/.test(v));
  const group_id = location.href.match(/\\/(-[0-9]{1,62})(?=[/?#]|$)/)?.[1];
  if (!auth?.token || !device_id) return 'Сначала войдите в аккаунт';
  if (!group_id) return 'Откройте группу, а не личный чат';
  copy(JSON.stringify({ token: auth.token, device_id, group_id, user_agent: { headerUserAgent: navigator.userAgent,
    locale: navigator.language.split('-')[0], deviceLocale: navigator.language, timezone: Intl.DateTimeFormat().resolvedOptions().timeZone,
    screen: screen.width + 'x' + screen.height + ' ' + devicePixelRatio + 'x' } }));
  return 'Скопировано, вставьте в панель MRTT';
})()`;

function accountsSection(context) {
  const { server, path } = context;
  let tab = 'vk';
  const all = { accounts: { vk: [], max: [] }, provider: 'vk' };
  let slots = accountSlots(server, all);
  const view = section(context, async () => (await get(`${path}/accounts`)).accounts, () => [
    segments([['vk', 'VK', 'vk'], ['max', 'MAX', 'max']], tab, (value) => { tab = value; view.update(); }),
    view.busy && busyLine(),
    view.data ? [
      view.error && failed(view.error),
      view.data.filter((account) => account.provider === tab).map((account) => card(
        row(icon(tab), h('h3', { class: 'grow clamp' }, account.id), iconButton('delete', 'Удалить аккаунт', () => confirmDialog('Удалить аккаунт?',
          `${account.id} будет удалён с сервера. Выданные для него привязки перестанут работать.`, 'Удалить', async () => {
            await api('DELETE', `${path}/accounts/${account.id}`);
            reload();
          }, true), view.busy)),
        button('Обновить привязку', 'outlined full', () => bindAccount(account.id), view.busy))),
      !view.data.some((account) => account.provider === tab) && muted('Аккаунтов пока нет'),
      button(`Привязать ${tab.toUpperCase()}`, 'filled full', () => bindAccount(''), view.busy),
      card(h('h2', {}, 'Для всех конфигов'), slots, button('Применить ко всем конфигам', 'filled full', () => view.run(async () => {
        reportBulk(await post(`${path}/configs/accounts`, all));
      }), view.busy)),
    ] : view.error && loading(view),
  ]);
  const reload = () => { slots = accountSlots(server, all); view.run(); };

  function bindAccount(existing) {
    const provider = tab;
    const title = provider.toUpperCase();
    let id = existing || `${provider}-owner`;
    let session = '';
    openDialog(existing ? `Обновить ${title}` : `Привязка ${title}`, (dialog) => ({
      body: h('div', { class: 'fields' },
        !existing && field('Имя аккаунта на сервере', id, (value) => { id = value; }, { filter: (value) => value.replace(/[^A-Za-z0-9_-]/g, '').slice(0, 64) }),
        provider === 'vk' ? [
          text('1. В обычном браузере войдите в свой аккаунт на vk.com или vk.ru.\n2. Откройте инструменты разработчика (F12) → «Сеть», обновите страницу '
            + 'и найдите запрос к login.vk.com или login.vk.ru.\n3. В заголовках запроса скопируйте значение Cookie целиком и вставьте сюда.', 'pre small'),
          field('Cookie', session, (value) => { session = value; }, { type: 'password', autocomplete: 'new-password' }),
        ] : [
          text('1. В обычном браузере войдите на web.max.ru и откройте группу, в которой будут звонки.\n2. Откройте консоль (F12 → «Консоль»), вставьте '
            + 'этот код и нажмите Enter. Он скопирует данные входа.', 'pre small'),
          h('code', { class: 'block mono' }, maxSnippet),
          button('Скопировать код', 'outlined full', () => copy(maxSnippet)),
          text('3. Вставьте скопированное сюда. Вкладку закройте, но из аккаунта не выходите: выход отменит привязку.', 'small'),
          field('Данные входа', session, (value) => { session = value; }, { type: 'password', autocomplete: 'new-password' }),
        ],
        muted('Это доступ к вашему аккаунту: панель передаст его на сервер и у себя не сохранит. '
          + 'При первой привязке служба MRTT перезапустится.')),
      actions: [button('Закрыть', 'text', dialog.close), button('Сохранить', 'filled', () => dialog.run(async () => {
        const body = { id, provider };
        if (provider === 'vk') body.cookies = session;
        else {
          let data = null;
          try { data = JSON.parse(session); } catch { /* reported below */ }
          if (!data?.token) throw new Error('Вставьте данные, которые скопировал код из шага 2');
          Object.assign(body, { token: data.token, device_id: data.device_id, group_id: data.group_id, user_agent: data.user_agent });
        }
        await post(`${path}/accounts`, body);
        session = '';
        dialog.close();
        reload();
      }))],
    }));
  }
}

// ---- Cascade ----

function cascadeSection(context) {
  const { server, path } = context;
  let route = '';
  let status = null;
  const load = async () => {
    const data = await get(`${path}/exits`);
    route = data.default_exit;
    status = null;
    get(`${path}/exits/status`).then((reply) => { status = reply.status; }, () => { status = {}; }).then(() => { if (!view.busy) view.update(); });
    return data;
  };
  const view = section(context, load, () => {
    if (!view.data) return card(h('h2', {}, 'Выход по умолчанию'), loading(view));
    const { exits, targets, default_exit: current } = view.data;
    const save = button('Сохранить маршрут', 'filled full',
      () => view.run(() => api('PUT', `${path}/exits/default`, { exit: route }), 'Настройки выхода сохранены'), view.busy || route === current);
    return card(h('h2', {}, 'Выход по умолчанию'),
      choice('Маршрут', route, [['', `Входная нода [${server.host}]`], ...exits.map((exit) => [exit.id, exitName(exit)]),
        ...targets.map((target) => [target.id, target.label])], (value) => { route = value; save.disabled = view.busy || route === current; }, view.busy),
      muted('Этот маршрут используется, если у профиля нет своего выхода. Каскад передаёт TCP и UDP через MRTT. '
        + 'Если выход недоступен, трафик через него блокируется.'),
      save,
      targets.length > 0 && button('Добавить выход', 'outlined full', () => add(targets), view.busy),
      view.busy ? muted('Применяем изменения…') : view.error ? failed(view.error) : view.message && muted(view.message),
      exits.filter((exit) => exit.kind === 'cascade' || exit.kind === 'remote-warp' || exit.id === current).map((exit) => {
        const managed = exit.kind === 'cascade' || exit.kind === 'remote-warp';
        const state = status?.[exit.id];
        return [h('hr'), row(h('div', { class: 'column tight grow' }, text(exitName(exit), 'bold'), exit.id === current && text('По умолчанию', 'tiny'),
          h('p', { class: `small ${state === 'blocked' || state === 'disabled' ? 'error' : 'muted'}` }, status === null ? 'Проверяем…'
            : { active: 'Работает', blocked: 'Нет связи: клиенты этого выхода без интернета', disabled: 'Туннель не запущен' }[state] || 'Статус недоступен')),
        managed && button('Удалить', 'text', () => remove(exit), view.busy)),
        managed && servers.some((other) => other.host.toLowerCase() === exit.host.toLowerCase())
          && button('Обновить каскад', 'outlined full', () => view.run(() => post(`${path}/exits/${exit.id}/update`), 'Каскад обновлён'), view.busy)];
      }));
  });

  function add(targets) {
    let chosen = targets[0].id;
    openDialog('Добавить выход', (dialog) => ({
      body: [choice('Сервер', chosen, targets.map((target) => [target.id, target.label]), (value) => { chosen = value; }),
        muted('Маршрут по умолчанию останется прежним. Выход можно назначить профилю или выбрать в правиле.')],
      actions: [button('Отмена', 'text', dialog.close), button('Добавить', 'filled', () => {
        dialog.close();
        view.run(() => post(`${path}/exits`, { type: 'server', server: chosen }), 'Выход добавлен');
      })],
    }));
  }
  const remove = (exit) => confirmDialog('Убрать выход', `Профили с выходом ${exitName(exit)} вернутся к маршруту сервера. `
    + 'Связанные правила сохранятся и переключатся на выход подключения.', 'Убрать', async () => {
    view.run(() => api('DELETE', `${path}/exits/${exit.id}`), `Выход ${exit.name} убран`);
  });
}

// ---- Routing ----

function routingSection(context) {
  const { server, path } = context;
  const view = section(context, () => get(`${path}/exits?warps=1`), () => card(h('h2', {}, 'Профили маршрутизации'),
    view.data ? [
      view.busy && busyLine(),
      !view.data.routing_profiles.length && muted('Профилей пока нет', ''),
      view.data.routing_profiles.map((profile) => row(h('div', { class: 'column tight grow' }, text(profile.name, 'large ellipsis'),
        muted(`Правил · ${profile.rules.length}`)), iconButton('edit', `Редактировать ${profile.name}`, () => edit(profile), view.busy))),
      !view.data.supports.routing && muted('Обновите MRTT на VPS, чтобы сохранять профили маршрутизации.', ''),
      button('Создать профиль', 'outlined start', () => edit(null), view.busy || !view.data.supports.routing),
      view.error && failed(view.error),
    ] : loading(view)));

  function edit(profile) {
    const options = [['direct', 'Выход подключения'], ['entry', `Входная нода [${server.host}]`], ['block', 'Блокировать'],
      ...view.data.exits.map((exit) => [exit.id, exitName(exit)]), ...view.data.targets.map((target) => [target.id, target.label])];
    let title = profile?.name || '';
    const rules = (profile?.rules || []).map((rule) => ({ selectors: rule.selectors, exit: rule.exit }));
    const move = (rule, step) => {
      const from = rules.indexOf(rule);
      const to = from + step;
      if (to < 0 || to >= rules.length) return false;
      rules.splice(to, 0, ...rules.splice(from, 1));
      list.update();
      return true;
    };
    let dragged = null;
    const list = slot(() => rules.map((rule) => [h('hr'), h('div', { class: `row ${rule === dragged ? 'dragged' : ''}` }, handle(rule),
      h('div', { class: 'column tight grow' }, h('p', { class: 'clamp' }, rule.selectors.join(', ')),
        muted(options.find(([id]) => id === rule.exit)?.[1] || 'Выход подключения')),
      iconButton('edit', 'Редактировать правило', () => editRule(rule)),
      iconButton('delete', 'Убрать правило', () => { rules.splice(rules.indexOf(rule), 1); list.update(); }))]));

    function handle(rule) {
      const control = iconButton('drag', 'Перетащить правило', null);
      control.classList.add('drag');
      control.onkeydown = (event) => {
        const step = { ArrowUp: -1, ArrowDown: 1 }[event.key];
        if (!step) return;
        event.preventDefault();
        move(rule, step);
        list.querySelectorAll('.drag')[rules.indexOf(rule)].focus();
      };
      control.onpointerdown = (event) => {
        event.preventDefault();
        let start = event.clientY;
        dragged = rule;
        list.update(); // replaces the handle, so the pointer is followed on the document
        const follow = (next) => {
          if (next.clientY - start > 60 && move(rule, 1)) start += 60;
          if (next.clientY - start < -60 && move(rule, -1)) start -= 60;
        };
        const stop = () => {
          document.removeEventListener('pointermove', follow);
          document.removeEventListener('pointerup', stop);
          document.removeEventListener('pointercancel', stop);
          dragged = null;
          list.update();
        };
        document.addEventListener('pointermove', follow);
        document.addEventListener('pointerup', stop);
        document.addEventListener('pointercancel', stop);
      };
      return control;
    }

    const dialog = openDialog(profile ? 'Профиль маршрутизации' : 'Новый профиль маршрутизации', () => ({
      body: [h('div', { class: 'fields' }, field('Название', title, (value) => { title = value; }, { maxLength: 64 })),
        muted('Верхнее совпавшее правило имеет приоритет. «Выход подключения» использует выход профиля, включая выход каскада.'),
        list,
        button('Добавить правило', 'text start', () => (rules.length < 64 ? editRule(null) : toast('Не больше 64 правил в профиле'))),
        profile && button('Удалить профиль', 'text error start', () => confirmDialog('Удалить профиль маршрутизации?',
          `Подключения с профилем «${profile.name}» продолжат использовать свой обычный выход.`, 'Удалить', async () => {
            await api('DELETE', `${path}/routing/${profile.id}`);
            dialog.close();
            view.run();
          }, true))],
      actions: [button('Закрыть', 'text', () => dialog.close()), button('Сохранить', 'filled', () => dialog.run(async () => {
        const body = { name: title, rules };
        if (profile) await api('PUT', `${path}/routing/${profile.id}`, body);
        else await post(`${path}/routing`, body);
        dialog.close();
        view.run();
      }))],
    }));

    function editRule(rule) {
      let value = rule?.selectors.join('\n') || '';
      let exit = rule?.exit || 'direct';
      let found = [];
      let request = 0;
      const suggestions = slot(() => found.map((name_) => button(name_, '', () => {
        const before = value.split('\n').slice(0, -1).join('\n');
        value = `${before ? `${before}\n` : ''}${name_}\n`;
        found = [];
        input.input.value = value;
        input.input.focus();
        suggestions.update();
      })), 'suggestions');
      const suggest = async () => {
        const id = ++request;
        const current = value.split('\n').at(-1).trim().toLowerCase();
        await sleep(200);
        if (id !== request) return;
        const reply = current.startsWith('geo') ? await get(`/geo/suggestions?prefix=${encodeURIComponent(current)}`).catch(() => null) : null;
        if (id !== request) return;
        found = reply?.suggestions || [];
        suggestions.update();
      };
      const input = field('Домены, адреса и геокатегории', value, (next) => { value = next; suggest(); },
        { tag: 'textarea', rows: 3, maxLength: 4096, placeholder: '2ip.io, geosite:youtube\ngeoip:ru, 1.1.1.1, 192.0.2.0/24' });
      openDialog('Правило маршрутизации', (inner) => ({
        body: [choice('Выход', exit, options, (next) => { exit = next; }), h('div', { class: 'fields' }, input), suggestions],
        actions: [button('Отмена', 'text', inner.close), button('Применить', 'filled', () => inner.run(async () => {
          const selectors = [...new Set(value.toLowerCase().split(/[\s,]+/).filter(Boolean))];
          if (!selectors.length || selectors.length > 64) throw new Error('В правиле должно быть от 1 до 64 записей');
          if (rule) Object.assign(rule, { selectors, exit });
          else rules.push({ selectors, exit });
          inner.close();
          list.update();
        }))],
      }));
    }
  }
}

// ---- Outbounds and the local proxy ----

const DEFAULT_PROBE = 'https://www.google.com/generate_204';

function outboundsSection(context) {
  const { path, content, alive } = context;
  const outbounds = h('div', { class: 'above' });
  const proxies = h('div', { class: 'column list' });
  content.replaceChildren(outbounds, proxies);
  const results = new Map();
  const checking = new Set();
  let probe = localStorage.probe || DEFAULT_PROBE;

  const view = section({ content: outbounds, alive }, () => get(`${path}/exits`), () => {
    const exits = view.data?.exits || [];
    const warp = exits.find((exit) => exit.kind === 'warp');
    const blocked = view.busy || checking.size > 0 || !view.data?.supports.outbounds;
    return card(row(h('h2', { class: 'grow' }, 'Исходящие'),
      iconButton('bolt', 'Проверить все исходящие', () => ping(exits), blocked || !exits.length),
      iconButton('settings', 'Адрес проверки', editProbe)),
    (view.busy || checking.size > 0) && busyLine(),
    view.data && !view.data.supports.outbounds && muted('Обновите MRTT на VPS, чтобы добавлять исходящие.', ''),
    exits.map((exit) => [h('hr'), row(h('div', { class: 'column tight grow' }, text(exit.name, 'large ellipsis'),
      muted(checking.has(exit.id) ? 'Проверяем…' : results.get(exit.id) || exit.host)),
    iconButton('bolt', `Проверить ${exit.name}`, () => ping([exit]), view.busy || checking.size > 0),
    iconButton('delete', `Удалить ${exit.name}`, () => confirmDialog(`Удалить ${exit.name}?`,
      'Исходящее будет удалено с VPS. Его правила переключатся на «Выход подключения».', 'Удалить', async () => {
        view.run(() => api('DELETE', `${path}/exits/${exit.id}`));
      }, true), blocked))]),
    button('Добавить VLESS, Hysteria 2 или MRTT', 'outlined full', addLink, blocked),
    button(warp ? 'Перерегистрировать WARP MASQUE' : 'Установить WARP MASQUE', 'text start', () => confirmDialog(
      warp ? 'Перерегистрировать WARP MASQUE?' : 'Установить WARP MASQUE?',
      'MRTT зарегистрирует новое устройство в Cloudflare и проверит через него выход в интернет.', 'Зарегистрировать', async () => {
        if (warp) results.delete(warp.id);
        view.run(() => post(`${path}/exits`, { type: 'warp' }));
      }), blocked),
    view.error && failed(view.error), !view.data && !view.busy && button('Повторить', 'text start', () => view.run()));
  });

  async function ping(exits) {
    exits.forEach((exit) => checking.add(exit.id));
    view.update();
    const address = probe;
    for (const exit of exits) {
      let result = 'Нет ответа';
      try {
        result = `${(await post(`${path}/exits/${exit.id}/ping`, { url: address })).ms} мс`;
      } catch { /* shown as no answer */ }
      if (address === probe) results.set(exit.id, result);
      checking.delete(exit.id);
      view.update();
    }
  }
  function addLink() {
    let link = '';
    openDialog('Исходящее по ссылке', (dialog) => ({
      body: h('div', { class: 'fields' }, field('Ссылка', link, (value) => { link = value; }, { type: 'password', autocomplete: 'new-password', maxLength: 16384 })),
      actions: [button('Отмена', 'text', dialog.close), button('Добавить', 'filled', () => {
        dialog.close();
        view.run(() => post(`${path}/exits`, { type: 'link', link }));
      })],
    }));
  }
  function editProbe() {
    let draft = probe;
    openDialog('Адрес проверки исходящих', (dialog) => ({
      body: [h('div', { class: 'fields' }, field('URL', draft, (value) => { draft = value; }, { maxLength: 2048 })),
        button('По умолчанию', 'text start', () => { draft = DEFAULT_PROBE; dialog.update(); })],
      actions: [button('Отмена', 'text', dialog.close), button('Сохранить', 'filled', () => dialog.run(async () => {
        if (!/^https?:\/\/[^\s/]+/.test(draft)) throw new Error('Некорректный адрес проверки');
        localStorage.probe = probe = draft;
        results.clear();
        dialog.close();
        view.update();
      }))],
    }));
  }

  const proxy = section({ content: proxies, alive }, () => get(`${path}/local-proxy`), () => {
    const state = proxy.data;
    const active = state?.profiles.find((profile) => profile.id === state.active_profile_id);
    return [card(h('h2', {}, 'Локальный прокси'),
      muted('Локальный SOCKS5 на сервере: весь трафик клиентов можно отправить через прокси на 127.0.0.1 этого VPS, '
        + 'например через клиент Xray. Локальные и частные адреса идут напрямую.'),
      !state ? loading(proxy) : [
        active ? [text(`Активен: ${active.name} · 127.0.0.1:${active.port}`),
          state.port_listening === false && failed('Порт прокси не слушает: клиенты без интернета'),
          button('Выключить', 'outlined full', () => proxy.run(() => post(`${path}/local-proxy/active`, { id: '' }), 'Прокси выключен'), proxy.busy)]
          : text('Выключен: клиенты выходят напрямую'),
        state.error && failed(state.error)]),
    state && card(h('h2', {}, 'Профили SOCKS5'),
      state.profiles.map((profile) => h('div', { class: 'column tight' }, text(profile.name, 'large'),
        muted(`127.0.0.1:${profile.port}${profile.username ? ' · с авторизацией' : ''}`),
        row(profile.id !== state.active_profile_id && button('Сделать активным', 'text',
          () => proxy.run(() => post(`${path}/local-proxy/active`, { id: profile.id }), 'Прокси включён'), proxy.busy),
        button('Изменить', 'text', () => editProxy(profile), proxy.busy)))),
      button('Добавить профиль SOCKS5', 'outlined full', () => editProxy(null), proxy.busy)),
    state && (proxy.error ? failed(proxy.error) : proxy.message && muted(proxy.message))];
  });

  function editProxy(profile) {
    const form = { name: '', port: 1080, username: '', password: '', ...profile };
    const bind = (key, label, options) => field(label, form[key], (value) => { form[key] = value; }, options);
    openDialog(profile ? profile.name : 'Новый SOCKS5', (dialog) => ({
      body: [h('div', { class: 'fields' }, bind('name', 'Название', { maxLength: 64 }), bind('port', 'Порт на 127.0.0.1', { inputMode: 'numeric', filter: digits(5) }),
        bind('username', 'Логин, необязательно', { maxLength: 255 }), bind('password', 'Пароль', { maxLength: 255, autocomplete: 'new-password' })),
      profile && button('Удалить профиль', 'text error start', () => {
        dialog.close();
        proxy.run(() => api('DELETE', `${path}/local-proxy/${profile.id}`), 'Профиль удалён');
      })],
      actions: [button('Отмена', 'text', dialog.close), button('Сохранить', 'filled', () => dialog.run(async () => {
        if (!form.username !== !form.password) throw new Error('Логин и пароль задаются вместе');
        const body = { name: form.name.trim(), port: Number(form.port), username: form.username, password: form.password };
        if (profile) await api('PUT', `${path}/local-proxy/${profile.id}`, body);
        else await post(`${path}/local-proxy`, body);
        dialog.close();
        proxy.run(null, 'Профиль сохранён');
      }))],
    }));
  }
}

// ---- Monitoring ----

function monitoringSection({ path, content, alive }) {
  let state = null;
  let error = '';
  let log = null;
  let logError = '';
  const duration = (seconds) => {
    if (seconds >= 86400) return `${Math.floor(seconds / 86400)} д ${Math.floor(seconds % 86400 / 3600)} ч`;
    if (seconds >= 3600) return `${Math.floor(seconds / 3600)} ч ${Math.floor(seconds % 3600 / 60)} мин`;
    return `${Math.floor(seconds / 60)} мин`;
  };
  const rate = (value) => `${(value * 8 / 1e6).toFixed(1)} Мбит/с`;
  const usage = (title, value, share) => column(text(`${title}: ${value}`), h('progress', { value: share, max: 1, class: share >= 0.9 ? 'high' : '' }));
  const share = (used, total) => (total > 0 ? used / total : 0);

  const live = slot(() => {
    if (!state) return error ? failed(error) : busyLine();
    const memory = state.mem_total - state.mem_available;
    const disk = state.disk_total - state.disk_free;
    return [error && failed(error),
      card(h('h2', {}, 'Сервер'),
        usage('Процессор', `${state.cpu_percent.toFixed(0)}% · ядер: ${state.cpu_cores} · нагрузка ${state.load}`, state.cpu_percent / 100),
        usage('Память', `${bytes(memory)} из ${bytes(state.mem_total)}`, share(memory, state.mem_total)),
        usage('Диск', `${bytes(disk)} из ${bytes(state.disk_total)}`, share(disk, state.disk_total)),
        stats(['VPS работает', duration(state.host_uptime)], ['MRTT работает', duration(state.uptime)])),
      card(h('h2', {}, 'Подключения'), stats(['Устройства в сети', state.devices], ['Потоки', state.connections]),
        stats(['Действующие конфиги', `${state.active_configs} из ${state.configs}`], ['Память MRTT', bytes(state.server_memory)])),
      card(h('h2', {}, 'Трафик'), stats(['Клиентам', rate(state.tunnel_down_bps)], ['От клиентов', rate(state.tunnel_up_bps)]),
        stats(['VPS принимает', rate(state.net_in_bps)], ['VPS отправляет', rate(state.net_out_bps)]),
        stats(['Клиентам с запуска', bytes(state.tunnel_down)], ['От клиентов с запуска', bytes(state.tunnel_up)]))];
  }, 'column list');
  const journal = slot(() => card(h('h2', {}, 'Журнал сервера'),
    button(log ? 'Обновить' : 'Показать', 'outlined full', async (event) => {
      event.target.disabled = true;
      try {
        log = (await get(`${path}/log`)).lines.reverse();
        logError = '';
      } catch (failure) {
        logError = failure.message;
      }
      journal.update();
    }),
    logError && failed(logError),
    log && [muted(log.length ? 'Последние строки, новые сверху' : 'Журнал пуст'), h('p', { class: 'mono small log' }, log.join('\n'))]), '');
  content.replaceChildren(h('div', { class: 'page' }, live, journal));

  (async () => {
    while (alive()) {
      if (!document.hidden) {
        try {
          state = await get(`${path}/monitoring`);
          error = '';
        } catch (failure) {
          error = failure.message;
        }
        if (alive()) live.update();
      }
      await sleep(3000);
    }
  })();
}

open();
