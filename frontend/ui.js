import { initMotion } from './motion.js';

export const $ = (id) => document.getElementById(id);
export const call = (method, ...args) => window.mygo.call(`Terminal.${method}`, ...args);
export const bytes = (n) => {
  if (n < 1024) return `${n} B`;
  const scale = Math.min(4, Math.floor(Math.log(n) / Math.log(1024)));
  return `${(n / 1024 ** scale).toFixed(1)} ${['B', 'KiB', 'MiB', 'GiB', 'TiB'][scale]}`;
};
export const text = (id, value) => {
  if ($(id).textContent !== String(value)) $(id).textContent = value;
};
export const pressed = (id) => $(id).getAttribute('aria-pressed') === 'true';
export const press = (id, state) => $(id).setAttribute('aria-pressed', state);
export function element(tag, content, className) {
  const el = document.createElement(tag);
  if (content !== undefined) el.textContent = content;
  if (className) el.className = className;
  return el;
}
const svgNS = 'http://www.w3.org/2000/svg';
export function icon(el, name) {
  let svg = el.querySelector(':scope > svg.glyph');
  if (!svg) {
    svg = document.createElementNS(svgNS, 'svg');
    svg.classList.add('glyph');
    svg.setAttribute('aria-hidden', 'true');
    svg.append(document.createElementNS(svgNS, 'use'));
    el.prepend(svg);
  }
  svg.firstChild.setAttribute('href', `icons.svg#${name}`);
}
export function report(err) {
  const message = String(err?.message || err).replace(/^Terminal\.\w+: /, '');
  const actions = document.querySelector('dialog[open] .actions');
  if (actions) {
    let error = actions.querySelector('.dialog-error');
    if (!error) {
      error = element('span', '', 'dialog-error');
      error.setAttribute('role', 'alert');
      actions.prepend(error);
    }
    error.textContent = message;
  } else {
    text('noticeText', message);
    $('notice').hidden = false;
  }
}
export function clearNotice() {
  $('notice').hidden = true;
  document.querySelector('.dialog-error')?.remove();
}
export function on(id, event, fn) {
  $(id).addEventListener(event, async (e) => {
    try {
      await fn(e);
    } catch (err) {
      report(err);
    }
  });
}
// A native insertion belongs to the current draft only. Drop it on programmatic replacement.
export function guardSingleLine(id, reject, edit) {
  const lineBreak = /[\r\n]/;
  const field = $(id);
  let pending = '';
  function check(e, data, next) {
    // A noncancelable transfer may be followed by an already sanitized beforeinput.
    const continuation = pending && (pending === e.inputType ||
      pending === 'composition' && ['insertFromComposition', 'insertCompositionText'].includes(e.inputType));
    pending = '';
    if (!continuation && !lineBreak.test(data ?? '') && !lineBreak.test(e.data ?? '')) return;
    e.preventDefault();
    if (e.cancelable === false) pending = next;
    if (continuation) field.value = '';
    else reject(e);
  }
  on(id, 'paste', e => check(e, e.clipboardData?.getData('text/plain'), 'insertFromPaste'));
  on(id, 'drop', e => check(e, e.dataTransfer?.getData('text/plain'), 'insertFromDrop'));
  on(id, 'beforeinput', e => check(e, e.dataTransfer?.getData('text/plain') || e.data, 'input'));
  on(id, 'input', e => {
    // Preserve the original rejection and its reason through the trailing native edit.
    if (pending && !(pending === 'composition' && e?.isComposing)) field.value = '';
    else if (lineBreak.test(e?.data ?? '') || lineBreak.test(field.value)) reject(e);
    else edit(e);
    pending = '';
  });
  return (next = '') => { pending = next; };
}
// Each field owns its pending native events. check() returns null while an IME
// replacement is incomplete, a message on rejection, or '' for a complete edit.
export function bindSingleLineDraft(id, label, update, available) {
  const field = $(id);
  const multiline = label + '不能含换行，请重新输入。';
  const stale = '输入已变化，请重新输入' + label + '。';
  const lineBreak = /[\r\n]/;
  let error = '', composition, committed, staleCommit = false;
  function check() {
    if (composition) return null;
    if (error) return error;
    if (lineBreak.test(field.value)) return multiline;
    // Some WebViews commit the replacement after compositionend.
    return committed !== undefined && committed !== field.value ? null : '';
  }
  function clear() {
    reset();
    // Keep only the fact that the old draft has a pending IME edit.
    staleCommit ||= !!composition || (committed !== undefined && committed !== field.value);
    composition = committed = undefined;
    error = field.value = '';
  }
  function reject(message) {
    field.value = '';
    error = message;
    update();
  }
  const reset = guardSingleLine(id, () => reject(multiline), e => {
    if (!available()) return clear();
    if (lineBreak.test(e?.dataTransfer?.getData('text/plain') ?? '')) return reject(multiline);
    if (composition) return;
    const continuation = e?.isComposing || e?.inputType?.includes('Composition') ||
      (!e?.inputType && (staleCommit || error || committed !== undefined));
    if (continuation) {
      if (committed === undefined || field.value !== committed) return reject(error || stale);
    } else {
      staleCommit = false;
      committed = undefined;
      error = '';
    }
    update();
  });
  on(id, 'compositionstart', () => {
    if (!available()) return;
    reset();
    staleCommit = false;
    error = '';
    committed = undefined;
    composition = {
      original: field.value,
      prefix: field.value.slice(0, field.selectionStart ?? 0),
      suffix: field.value.slice(field.selectionEnd ?? field.value.length),
    };
    update();
  });
  on(id, 'blur', () => {
    // Some WebViews lose compositionend on blur. Only a fresh edit can confirm a value.
    if (!composition) return;
    composition = undefined;
    staleCommit = true;
    reject(error || stale);
  });
  on(id, 'compositionend', e => {
    if (!available()) return clear();
    const edit = composition;
    composition = undefined;
    if (!edit || error || lineBreak.test(e.data ?? '') || lineBreak.test(field.value)) {
      staleCommit = true;
      reset('composition');
      return reject(error || (edit ? multiline : stale));
    }
    committed = e.data ? edit.prefix + e.data + edit.suffix : edit.original;
    update();
  });
  return { clear, check };
}
// Read the complete decimal draft at each action, including after asynchronous validation.
export function bindDecimalInput(id, label, min, max, { update, onReject } = {}) {
  const lineBreaks = /[\r\n]/;
  const field = $(id), digits = String(max).length;
  const multiline = label + '不能含换行，请重新输入。';
  const staleCommit = label + '已重新载入，请重新输入。';
  let rejected = '', composition, committed, loaded = false;
  function read() {
    const value = field.value;
    // Check the original digits before Number can round a fraction to an integer.
    const n = value.length <= digits && /^[0-9]+$/.test(value) ? Number(value) : null;
    let error = rejected;
    if (composition) error = '请先完成输入。';
    else if (!error && committed !== undefined && value !== committed) error = label + '输入尚未完成，请重新输入。';
    else if (!error && (n === null || n < min || n > max)) error = `${label}须为 ${min}–${max}，最多 ${digits} 位十进制数字。`;
    field.setCustomValidity(error);
    return error ? null : n;
  }
  update ??= read;
  function reject(message) {
    rejected = message;
    if (composition) composition.error = message;
    field.value = '';
    update();
    onReject?.(message);
  }
  const reset = guardSingleLine(id, e => {
    if (e?.isComposing) composition ??= {};
    reject(multiline);
  }, e => {
    if (e?.isComposing) composition ??= {};
    if (lineBreaks.test(e?.dataTransfer?.getData('text/plain') ?? '')) return reject(multiline);
    // An IME continuation from the previous draft cannot replace a loaded setting.
    if (loaded && !composition && e?.inputType?.includes('Composition')) return reject(staleCommit);
    loaded = false;
    // A separate edit also recovers from a WebView that omitted compositionend.
    if (!e?.isComposing && e?.inputType && !e.inputType.includes('Composition')) {
      composition = committed = undefined;
      rejected = '';
    } else if (!composition && committed === undefined && !e?.inputType) rejected = '';
    update();
  });
  on(id, 'compositionstart', () => {
    reset();
    loaded = false;
    composition = {
      original: field.value,
      prefix: field.value.slice(0, field.selectionStart ?? 0),
      suffix: field.value.slice(field.selectionEnd ?? field.value.length),
    };
    update();
  });
  on(id, 'compositionend', e => {
    if (loaded) return reject(staleCommit);
    const { original, prefix = '', suffix = '', error } = composition || {};
    composition = undefined;
    const data = e.data || '';
    const canceledEdit = !data && original !== field.value;
    if (error || canceledEdit || data.length > digits || /[^0-9]/.test(data)) {
      reset('composition');
      reject(error || (lineBreaks.test(data) ? multiline : label + '输入无效，请重新输入单行十进制数字。'));
      return;
    }
    // Some WebViews commit after compositionend. Check the complete replacement,
    // including any unchanged prefix/suffix, even after a trailing IME input.
    if (data) {
      rejected = '';
      committed = prefix + data + suffix;
    } else committed ??= original;
    update();
  });
  return {
    read,
    load(value) {
      reset();
      loaded = true;
      composition = committed = undefined;
      // Assigning a string to a single-line input removes CR/LF before the next read.
      const raw = typeof value === 'number' || typeof value === 'string' ? String(value) : '';
      rejected = lineBreaks.test(raw) ? multiline : '';
      field.value = !rejected && raw.length <= digits ? raw : '';
      update();
    },
  };
}
export const click = (id, fn) => on(id, 'click', fn);
let timer;
export function notify(message) {
  text('toast', message);
  $('toast').hidden = false;
  clearTimeout(timer);
  timer = setTimeout(() => {
    $('toast').hidden = true;
  }, 2800);
}
export function confirmAction(title, message, action) {
  const d = $('confirmDialog');
  text('confirmHeading', title);
  text('confirmMessage', message);
  text('confirmAction', action);
  d.returnValue = '';
  return new Promise((resolve) => {
    d.addEventListener('close', () => resolve(d.returnValue === 'confirm'), { once: true });
    d.showModal();
  });
}

export let prefs;
let revision;
// Settings writes share one file. Merge against the last successful write
// when this request starts, so a divider release and a theme change can overlap.
let writing = Promise.resolve();
export function save(change) {
  const baseProfiles = prefs.profiles;
  const task = writing.then(async () => {
    if (change.profiles && baseProfiles !== prefs.profiles)
      throw new Error('方案已更新，请重试。');
    const next = { ...prefs, ...change };
    revision = await call('SaveSettings', next, revision);
    prefs = next;
    display();
  });
  writing = Promise.allSettled([task]);
  return task;
}

export async function syncSettings(latest, guard) {
  if (latest <= revision) return;
  await writing;
  if (latest <= revision) return;
  const data = await call('Startup');
  if (data.revision <= revision) return;
  guard?.check();
  revision = data.revision;
  prefs = data.settings;
  display();
  document.dispatchEvent(new Event('settingschange'));
  document.dispatchEvent(new Event('viewchange'));
  guard?.rebase();
}

const root = document.documentElement;
const dark = matchMedia('(prefers-color-scheme: dark)');
function appearance(theme) {
  const isDark = theme === 'system' ? dark.matches : theme === 'dark';
  root.dataset.theme = isDark ? 'dark' : 'light';
  icon($('theme'), isDark ? 'sun' : 'moon');
  $('theme').title = isDark ? '切换到浅色' : '切换到深色';
  $('theme').setAttribute('aria-label', $('theme').title);
}

function display() {
  appearance(prefs.theme);
  root.style.setProperty('--log-size', `${prefs.fontSize / 16}rem`);
  $('log').classList.toggle('no-time', !prefs.timestamps);
  $('log').classList.toggle('no-wrap', !prefs.wrap);
  press('highlight', prefs.highlights.length > 0);
}

export function initUI(startup) {
  prefs = startup.settings;
  revision = startup.revision;
  root.dataset.os = startup.os;
  initMotion();
  if (startup.os === 'darwin') {
    for (const el of document.querySelectorAll('kbd')) el.textContent = el.textContent.replace('Ctrl', '⌘');
    for (const el of document.querySelectorAll('[title]')) el.title = el.title.replace('Ctrl+', '⌘');
  }
  for (const el of document.querySelectorAll('[data-icon]')) icon(el, el.dataset.icon);
  for (const el of document.querySelectorAll('[data-close]'))
    el.addEventListener('click', () => el.closest('dialog').close());
  for (const dialog of document.querySelectorAll('dialog')) {
    dialog.addEventListener('close', () => dialog.querySelector('.dialog-error')?.remove());
  }
  display();
  dark.addEventListener('change', () => appearance(prefs.theme));
  click('dismiss', clearNotice);
  click('shortcuts', () => $('shortcutDialog').showModal());
  click('theme', async () => {
    const theme = root.dataset.theme === 'dark' ? 'light' : 'dark';
    appearance(theme);
    try {
      await save({ theme });
    } catch (error) {
      appearance(prefs.theme);
      throw error;
    }
  });
  for (let size = 12; size <= 20; size++) $('fontSize').add(new Option(`${size} px`, size));
  const form = $('viewForm');
  click('viewSettings', () => {
    form.elements.theme.value = prefs.theme;
    $('timestamps').checked = prefs.timestamps;
    $('wrap').checked = prefs.wrap;
    $('fontSize').value = prefs.fontSize;
    $('viewDialog').showModal();
  });
  on('viewForm', 'submit', async (e) => {
    e.preventDefault();
    await save({
      theme: form.elements.theme.value,
      timestamps: $('timestamps').checked,
      wrap: $('wrap').checked,
      fontSize: +$('fontSize').value,
    });
    $('viewDialog').close();
    if (pressed('follow')) $('log').scrollTop = $('log').scrollHeight;
    document.dispatchEvent(new Event('viewchange'));
  });
}
