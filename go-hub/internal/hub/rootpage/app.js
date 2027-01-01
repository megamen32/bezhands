'use strict';
const main = document.querySelector('#main');
const errorLine = document.querySelector('#error');
const language = document.documentElement.lang;
const copy = (english, russian) => language === 'ru' ? russian : english;
const machineReasons = new Map([
  ['На Windows команды всегда идут с полными правами.', 'On Windows, commands always run with full privileges.'],
  ['Клиент на машине ещё не умеет спрашивать.', 'The client on this machine does not support approval prompts yet.'],
  ['У клиента нет обычного пользователя, все команды идут от root.', 'The client has no regular user account. All commands run as root.'],
]);
const MODES = { open: copy("Don’t ask", 'Не спрашивать'), window: copy("Ask, then allow for a time", 'Спрашивать, потом окно'), every: copy("Ask every time", 'Спрашивать каждый раз') };
let shown = '';
let busy = false;
let reads = 0;

class Refused extends Error {
  constructor(status, body) { super(body.detail || `HTTP ${status}`); this.status = status; this.body = body; }
}

async function send(path, data) {
  const response = await fetch(path, data === undefined ? { cache: 'no-store' } : {
    method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(data),
  });
  const body = await response.json().catch(() => ({}));
  if (!response.ok) throw new Refused(response.status, body);
  return body;
}

// Phones before iOS 18 have no JSON helpers for passkeys.
const decode = (text) => Uint8Array.from(atob(text.replace(/-/g, '+').replace(/_/g, '/')), (c) => c.charCodeAt(0));
const encode = (buffer) => btoa(Array.from(new Uint8Array(buffer), (b) => String.fromCharCode(b)).join('')).replace(/\+/g, '-').replace(/\//g, '_').replace(/=+$/, '');
const withBytes = (list) => (list || []).map((item) => ({ ...item, id: decode(item.id) }));

async function askPasskey(options) {
  const publicKey = { ...options, challenge: decode(options.challenge), allowCredentials: withBytes(options.allowCredentials) };
  const key = await navigator.credentials.get({ publicKey });
  const { clientDataJSON, authenticatorData, signature, userHandle } = key.response;
  return {
    id: key.id, rawId: encode(key.rawId), type: key.type,
    response: { clientDataJSON: encode(clientDataJSON), authenticatorData: encode(authenticatorData), signature: encode(signature), userHandle: userHandle ? encode(userHandle) : null },
  };
}

async function confirm(decision) {
  const options = await send('begin', decision);
  await send('finish', { decision, assertion: await askPasskey(options.publicKey) });
}

async function addFirstPasskey() {
  const base = '/admin/api/security/mfa/webauthn/register/';
  const { publicKey: options } = await send(`${base}begin`, {});
  const key = await navigator.credentials.create({ publicKey: {
    ...options, challenge: decode(options.challenge), user: { ...options.user, id: decode(options.user.id) }, excludeCredentials: withBytes(options.excludeCredentials),
  } });
  await send(`${base}finish`, { id: key.id, rawId: encode(key.rawId), type: key.type, response: { clientDataJSON: encode(key.response.clientDataJSON), attestationObject: encode(key.response.attestationObject) } });
}

function explain(error) {
  if (error.name === 'NotAllowedError') return copy("Confirmation canceled. Nothing changed.", 'Подтверждение отменено, ничего не изменилось.');
  if (error instanceof TypeError) return copy("Could not reach the hub. Try again.", 'Нет связи с сервером. Попробуй ещё раз.');
  if (error.message === 'BezHands обновляется, ответь через минуту') return copy('BezHands is updating. Try again in a minute.', error.message);
  if (error.status === 409) return copy("This request has already been answered or closed.", 'На этот запрос уже ответили, или он закрыт.');
  if (error.status === 403) return copy("The passkey did not confirm the decision. Try again.", 'Ключ не подтвердил это решение. Попробуй ещё раз.');
  if (error.status === 401) return copy("Sign in again.", 'Нужно войти заново.');
  return copy(`Could not complete the request: ${error.message}`, `Не получилось: ${error.message}`);
}

function fail(text) { errorLine.textContent = text; errorLine.hidden = !text; }

async function act(work) {
  if (busy) return;
  busy = true; fail('');
  document.querySelectorAll('button, select').forEach((node) => { node.disabled = true; });
  try { await work(); } catch (error) { fail(explain(error)); }
  busy = false; shown = '';
  await refresh();
}

function el(tag, props = {}, ...children) {
  const node = Object.assign(document.createElement(tag), props);
  node.append(...children.filter((child) => child !== null && child !== undefined));
  return node;
}
// The hint says what a choice means; the name alone is what is pressed.
const button = (label, hint, className, work) => el('button', { type: 'button', className, onclick: () => act(work) }, label, hint ? el('small', { textContent: hint }) : null);
const section = (title, ...children) => el('section', {}, el('h2', { textContent: title }), ...children);

// Characters that reorder or hide text are shown as codes.
const plain = (text) => text.replace(/[\u200b-\u200f\u202a-\u202e\u2060-\u2069\ufeff]/g, (c) => `\\u${c.charCodeAt(0).toString(16)}`);

function left(until) {
  const minutes = Math.max(1, Math.round((new Date(until) - Date.now()) / 60000));
  return minutes < 60 ? copy(`${minutes} min remaining`, `ещё ${minutes} мин`) : copy(`${Math.floor(minutes / 60)} hr ${minutes % 60} min remaining`, `ещё ${Math.floor(minutes / 60)} ч ${minutes % 60} мин`);
}

// Only translate server-generated presentation labels; never translate the
// command, filenames, account names, or other user data.
function commandForDisplay(command) {
  return command === 'Команду нельзя показать: хранилище секретов не отвечает.'
    ? copy('Cannot display the command: the secret store is unavailable.', command)
    : command;
}

function requestCard(request) {
  const allow = (answer) => () => confirm({ op: 'allow', request: request.id, digest: request.digest, answer });
  const actions = el('div', { className: 'actions' });
  if (request.session) actions.append(button(copy("Until this session ends", 'До конца сессии'), copy("this chat only, for up to 24 hours", 'только этот чат, не дольше суток'), 'main', allow('session')));
  if (request.all) actions.append(button(copy("Allow everyone for 6 hours", 'На 6 часов всем'), copy("any agent on this machine", 'любой агент на этой машине'), '', allow('all')));
  actions.append(button(request.all ? copy("This command only", 'Только эту команду') : copy("Allow", 'Разрешить'), '', request.session ? '' : 'main', allow('once')));
  actions.append(button(copy("Deny", 'Отказать'), '', 'no', () => send('deny', { request: request.id })));
  const time = new Date(request.created_at).toLocaleTimeString(language, { hour: '2-digit', minute: '2-digit' });
  return el('article', { className: 'card' },
    el('h3', { textContent: request.machine }),
    el('p', { className: 'quiet', textContent: copy(`${request.agent} requested access as ${request.user} at ${time}`, `${request.agent} просит ${request.user}, ${time}`) }),
    el('pre', { textContent: plain(commandForDisplay(request.command)) }),
    request.bytes > 8192 ? el('p', { className: 'quiet', textContent: copy(`Only the beginning is shown. Full command: ${Math.ceil(request.bytes / 1024)} KiB.`, `Показано начало. Вся команда: ${Math.ceil(request.bytes / 1024)} КБ.`) }) : null,
    request.all && !request.session ? el('p', { className: 'quiet', textContent: copy("This agent did not identify its chat, so you cannot grant access for the session.", 'Этот агент не называет свой чат, поэтому разрешить до конца сессии нельзя.') }) : null,
    actions);
}

function grantRow(grant) {
  const who = grant.scope === 'all' ? copy("all agents", 'все агенты') : copy(`${grant.agent}, one chat`, `${grant.agent}, один чат`);
  return el('div', { className: 'row' },
    el('div', {}, el('strong', { textContent: grant.machine }), el('div', { className: 'quiet', textContent: `${who}, ${left(grant.expires_at)}` })),
    button(copy("Revoke", 'Закрыть'), '', '', () => send('close', { grant: grant.id })));
}

function machineRow(machine) {
  const choice = el('select', { ariaLabel: copy(`Approval mode for ${machine.name}`, `Режим для ${machine.name}`) });
  for (const [value, label] of Object.entries(MODES)) choice.append(el('option', { value, textContent: label, selected: value === machine.mode }));
  choice.onchange = () => act(() => confirm({ op: 'mode', machine: machine.name, mode: choice.value }));
  return el('div', { className: 'row' }, el('strong', { textContent: machine.name }), choice,
    machine.mode === 'window' ? button(copy("Allow everyone for 6 hours", 'Открыть всем на 6 часов'), '', '', () => confirm({ op: 'open', machine: machine.name })) : null,
    machine.open ? el('p', { className: 'quiet', textContent: copy(`These servers allow root without approval: ${machine.open}`, `Через эти серверы root доступен без разрешения: ${machine.open}`) }) : null);
}

function machinesSection(machines) {
  const ready = machines.filter((machine) => machine.can_ask || machine.mode !== 'open');
  const reasons = Map.groupBy ? Map.groupBy(machines.filter((m) => !ready.includes(m)), (m) => m.why) : new Map();
  if (!Map.groupBy) for (const m of machines) if (!ready.includes(m)) reasons.set(m.why, [...(reasons.get(m.why) || []), m]);
  const card = el('div', { className: 'card' }, ...ready.map(machineRow));
  for (const [why, list] of reasons) {
    const reason = language === 'ru' ? why : (machineReasons.get(why) || '');
    card.append(el('p', { className: 'quiet', textContent: copy(`${list.map((m) => m.name).join(', ')}: no approval prompts. ${reason}`, `${list.map((m) => m.name).join(', ')}: не спрашивает. ${reason}`) }));
  }
  return section(copy("Machines", 'Машины'), card);
}

async function notifications(key) {
  if (!('serviceWorker' in navigator) || !('PushManager' in window)) {
    const phone = /iPhone|iPad/.test(navigator.userAgent);
    return section(copy("Notifications", 'Уведомления'), el('p', { className: 'quiet', textContent: phone ? copy("Tap Share, then Add to Home Screen. Open BezHands from that icon to enable notifications.", 'Нажми «Поделиться», потом «На экран Домой», и открой BezHands с иконки: уведомления включаются там.') : copy("This browser does not support notifications.", 'Этот браузер не умеет присылать уведомления.') }));
  }
  const registration = await navigator.serviceWorker.register('worker.js');
  const present = await registration.pushManager.getSubscription();
  if (present && Notification.permission === 'granted') {
    return section(copy("Notifications", 'Уведомления'), el('div', { className: 'card row' }, el('div', { textContent: copy("Notifications are enabled on this device.", 'Приходят на это устройство.') }), button(copy("Turn off", 'Выключить'), '', '', async () => {
      await send('device', { remove: true, subscription: present.toJSON() });
      await present.unsubscribe();
    })));
  }
  return section(copy("Notifications", 'Уведомления'), button(copy("Enable on this device", 'Включить на этом устройстве'), '', 'main', async () => {
    if (await Notification.requestPermission() !== 'granted') throw new Error(copy("notifications are blocked in your device settings", 'уведомления запрещены в настройках устройства'));
    await navigator.serviceWorker.ready;
    const subscription = present || await registration.pushManager.subscribe({ userVisibleOnly: true, applicationServerKey: decode(key) });
    await send('device', { subscription: subscription.toJSON() });
  }));
}

async function draw(state) {
  const parts = [];
  if (!state.passkey) {
    parts.push(section(copy("Add a passkey first", 'Сначала добавь ключ входа'), el('p', { textContent: copy("Use face or fingerprint recognition on this device to approve root access. The administrator password cannot be used because agents know it.", 'Root подтверждается лицом или отпечатком на этом устройстве. Пароль для этого не подходит: его знают агенты.') }), button(copy("Add a passkey", 'Добавить ключ'), '', 'main', addFirstPasskey)));
  }
  const waiting = state.requests.map(requestCard);
  parts.push(section(waiting.length ? copy("Waiting for approval", 'Ждут ответа') : copy("No requests", 'Запросов нет'), ...(waiting.length ? waiting : [el('p', { className: 'quiet', textContent: copy("When an agent needs root access, its request will appear here.", 'Когда агенту понадобится root, запрос появится здесь.') })])));
  if (state.grants.length) parts.push(section(copy("Active permissions", 'Открыто сейчас'), el('div', { className: 'card' }, ...state.grants.map(grantRow))));
  if (state.passkey) {
    parts.push(await notifications(state.push_key));
    parts.push(machinesSection(state.machines));
  }
  return parts;
}

function signIn(passkey) {
  const byPassword = el('a', { className: passkey ? '' : 'button', href: '/admin/login?next=%2Fadmin%2Froot%2F', textContent: copy("Sign in with the administrator password", 'Войти паролем админки') });
  return [section(copy("Sign in", 'Вход'), ...(passkey ? [el('p', {}, button(copy("Sign in with face or fingerprint recognition", 'Войти лицом или отпечатком'), '', 'main', () => confirm({ op: 'login' })))] : [el('p', { textContent: copy("No passkey has been set up. Sign in with the password to add one.", 'Ключа входа ещё нет. Войди паролем и добавь его.') })]), byPassword)];
}

async function refresh() {
  const read = ++reads;
  let next;
  let parts;
  try {
    const state = await send('state');
    next = JSON.stringify([state, Math.floor(Date.now() / 60000)]);
    if (busy || read !== reads || next === shown) return;
    parts = await draw(state);
  } catch (error) {
    if (error.status !== 401) { fail(explain(error)); return; }
    next = `sign-in ${error.body.passkey}`;
    if (busy || next === shown) return;
    parts = signIn(error.body.passkey);
  }
  if (busy || read !== reads) return;
  shown = next;
  main.replaceChildren(...parts);
}

refresh();
setInterval(() => { if (!document.hidden) refresh(); }, 3000);
document.addEventListener('visibilitychange', () => { if (!document.hidden) refresh(); });
