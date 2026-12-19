import assert from 'node:assert/strict';
import { test } from 'node:test';

const nodes = new Map(), calls = [];
function get(id) {
  if (!nodes.has(id)) nodes.set(id, {
    events: {}, children: [], open: false, value: '',
    addEventListener(k, fn) { this.events[k] = fn; },
    setAttribute(k, v) { this[k] = String(v); },
    removeAttribute(k) { delete this[k]; },
    append(...children) { this.children.push(...children); },
    replaceChildren(...children) { this.children = children; },
    scrollIntoView() {}, focus() {},
    showModal() { this.open = true; }, close() { this.open = false; },
    click() { calls.push(id); },
  });
  return nodes.get(id);
}
const listeners = {};
globalThis.document = {
  addEventListener(event, handler, capture) { if (capture) listeners[event] = handler; },
  documentElement: {dataset: {os: 'linux'}}, getElementById: get,
  createElement() { return get(Symbol()); },
};
globalThis.matchMedia = () => ({});
const { initPalette } = await import('../frontend/palette.js');
initPalette(() => calls.push('filter'));
const input = get('paletteQuery'), list = get('paletteList'), dialog = get('paletteDialog');
async function open() { await get('palette').events.click(); }
async function type(value) { input.value = value; await input.events.input(); }
async function key(key, extra) {
  const event = { key, target: { closest: () => dialog.open ? dialog : null }, preventDefault() {}, stopPropagation() {}, stopImmediatePropagation() {}, ...extra };
  listeners.keydown(event);
  await input.events.keydown(event);
}

test('palette filters locally, ignores composition and modified Enter and dispatches once', async () => {
  await open();
  await type('BOOKmark');
  assert.equal(list.children.length, 1);
  await key('Enter', { isComposing: true });
  await key('Enter', { ctrlKey: true });
  await key('Enter', { repeat: true });
  assert.deepEqual(calls, []);
  await key('Enter');
  assert.equal(dialog.open, false);
  assert.deepEqual(calls, ['bookmarks']);
});

test('empty matches never run input or stale selections and arrow keys wrap', async () => {
  await open();
  assert.equal(input.value, '');
  const first = input['aria-activedescendant'];
  assert.ok(first);
  await key('ArrowUp');
  assert.equal(input['aria-activedescendant'], list.children.at(-1).id);
  await key('ArrowDown');
  assert.equal(input['aria-activedescendant'], first);
  for (const name of ['Terminal.Send', 'connect', 'clear', '录制', '<img onerror=bad()>']) {
    await type(name);
    assert.equal(list.children.length, 0);
    assert.equal(input['aria-activedescendant'], undefined);
    await key('Enter');
    assert.equal(dialog.open, true);
  }
  await type('搜索');
  await key('Enter');
  assert.deepEqual(calls, ['bookmarks', 'filter']);
});

test('disabled actions cannot be invoked after the list is displayed', async () => {
  await open();
  await type('书签');
  get('bookmarks').disabled = true;
  await key('Enter');
  assert.equal(dialog.open, true);
  assert.deepEqual(calls, ['bookmarks', 'filter']);
});

test('held Enter cannot submit the previously focused form after closing the panel', async () => {
  await open();
  await type('pause');
  await key('Enter');
  let prevented = 0, stopped = 0;
  const event = { key: 'Enter', repeat: true, preventDefault() { prevented++; }, stopImmediatePropagation() { stopped++; } };
  listeners.keydown(event);
  listeners.keydown(event);
  assert.equal(prevented, 2);
  assert.equal(stopped, 2);
  listeners.keyup({ key: 'Enter' });
  listeners.keydown(event);
  assert.equal(prevented, 2);
  assert.equal(calls.at(-1), 'pause');
});

test('Escape with a nonempty query closes immediately except during composition', async () => {
  await open();
  await type('xx');
  await key('Escape', { isComposing: true });
  assert.equal(dialog.open, true);
  await key('Escape');
  assert.equal(dialog.open, false);
});

test('Enter on a dialog close button cannot spill over into a send form', async () => {
  await open();
  listeners.keydown({ key: 'Enter', repeat: false, target: { closest: () => dialog } });
  dialog.close();
  let blocked = false;
  listeners.keydown({ key: 'Enter', repeat: true, preventDefault() { blocked = true; }, stopImmediatePropagation() {} });
  assert.equal(blocked, true);
  listeners.keydown({ key: 'Enter', repeat: false });
  listeners.keydown({ key: 'Enter', repeat: true });
});
