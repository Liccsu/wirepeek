// Run with Node >= 22.7: node --test scripts/captures.test.mjs
import assert from 'node:assert/strict';
import { test } from 'node:test';
import { setImmediate as nextTurn } from 'node:timers/promises';

// Exercise the actual module imports, event handlers and IPC arguments without a WebView.
class Element {
  children = [];
  dataset = {};
  style = { setProperty() {}, getPropertyValue() {}, removeProperty() {} };
  classList = { toggle() {}, add() {}, remove() {} };
  events = {};
  get childElementCount() { return this.children.length; }
  addEventListener(type, fn) { this.events[type] = fn; }
  setAttribute(k, v) { this[k] = String(v); }
  getAttribute(k) { return this[k]; }
  removeAttribute(k) { delete this[k]; }
  add() {}
  append(...nodes) {
    for (const n of nodes) this.children.push(...(n.fragment ? n.children : [n]));
  }
  replaceChildren(...nodes) { this.children = nodes; }
  querySelector(selector) {
    const id = selector.match(/^\[data-line="(\d+)"\]$/)?.[1];
    if (id) return this.children.find((n) => String(n.dataset.line) === id);
    return null;
  }
  querySelectorAll() { return []; }
  get firstChild() { return this.children[0]; }
  prepend(node) { this.children.unshift(node); }
  click() { if (!this.disabled) return this.events.click(); }
}

const nodes = new Map();
function $(id) {
  if (!nodes.has(id)) nodes.set(id, new Element());
  return nodes.get(id);
}
globalThis.document = Object.assign(new Element(), {
  documentElement: $('root'), getElementById: $,
  createElement: () => new Element(), createElementNS: () => new Element(),
  createTextNode: String, createDocumentFragment: () => Object.assign(new Element(), { fragment: true }),
});
globalThis.Option = class { constructor(text) { this.text = text; } };
globalThis.ResizeObserver = class { observe() {} };
globalThis.matchMedia = () => new Element();
globalThis.getComputedStyle = () => ({ fontSize: '16px' });
globalThis.window = new Element();
$('workspace').clientWidth = 1200;
const captures = new Map(), calls = [];
window.mygo = {
  preferences: {}, on() {},
  call(method, value) {
    if (method === 'Terminal.Capture') return captures.get(value);
    calls.push([method, value]);
  },
};
const { initUI } = await import('../frontend/ui.js');
const { initPanels } = await import('../frontend/panels.js');
const { initCaptures, updateCaptures } = await import('../frontend/captures.js');
const { resume, updateFrame, pollRequest } = await import('../frontend/terminal.js');
initUI({ settings: { rules: [], highlights: [] } });
initPanels();
initCaptures([]);

function capture(id, after = 30, before = 100) {
  return {
    id, after, complete: after === 30, rule: 'HardFault', before, triggerId: before + 1,
    lines: Array.from({ length: before + 1 + after }, (_, i) => ({
      id: i + 1, text: 'capture-' + id, hex: '41', time: '12:00:00',
    })),
  };
}
async function publish(...items) {
  for (const c of items) captures.set(c.id, c);
  updateCaptures(items.map(({ lines, ...summary }) => ({ ...summary, at: 0 })));
  await nextTurn();
}
function select(id) {
  $('captureList').value = String(id);
  return $('captureList').events.change();
}

test('A → slow B → cached A never copies or exports B', async (t) => {
  t.mock.method(globalThis, 'setTimeout', () => 0); // No timer for the copy confirmation.
  await publish(capture(1), capture(2));
  await select(1);
  const slow = Promise.withResolvers();
  captures.set(2, slow.promise);
  const switching = select(2);
  for (const id of ['copyCapture', 'export', 'expandCapture', 'locate']) {
    assert.equal($(id).disabled, true);
    $(id).click();
  }
  assert.deepEqual(calls, []);
  await select(1);
  slow.resolve(capture(2));
  await switching;
  assert.equal($('captureList').value, '1');
  assert.equal($('captureDetail').getAttribute('aria-busy'), 'false');
  await $('copyCapture').click();
  await $('export').click();
  assert.equal(calls[0][0], 'Terminal.Copy');
  assert.match(calls[0][1], /capture-1/);
  assert.deepEqual(calls[1], ['Terminal.Export', 1]);
});

test('a late error from the abandoned selection does not replace current state', async () => {
  await publish(capture(7), capture(8));
  const slow = Promise.withResolvers();
  captures.set(7, slow.promise);
  $('notice').hidden = true;
  const switching = select(7);
  await select(8);
  slow.reject(new Error('stale'));
  await switching;
  assert.equal($('notice').hidden, true);
  assert.equal($('captureList').value, '8');
  assert.equal($('export').disabled, false);
});

test('failed selection restores the displayed snapshot and reports the error', async () => {
  await publish(capture(3), capture(4));
  captures.set(3, Promise.reject(new Error('capture expired')));
  await select(3);
  assert.equal($('noticeText').textContent, 'capture expired');
  assert.equal($('captureList').value, '4');
  await $('export').click();
  assert.deepEqual(calls.at(-1), ['Terminal.Export', 4]);
});

test('post-trigger rows append without replacing the expanded trigger or following another ID', async () => {
  await publish(capture(5, 0));
  await $('expandCapture').click();
  const trigger = $('rows').children[100];
  assert.equal(trigger.dataset.line, 101);
  Object.assign(trigger, { isConnected: true, offsetTop: 2000, offsetHeight: 20 });
  Object.assign($('log'), { clientHeight: 400, scrollTop: 1810 });
  await publish(capture(5, 4), capture(6));
  assert.equal($('log').scrollTop, 1810);
  assert.equal($('rows').childElementCount, 105);
  await select(6);
  assert.match($('reviewText').textContent, /已冻结/);
  await publish(capture(5), capture(6));
  assert.equal($('rows').childElementCount, 105);
  await select(5);
  assert.equal($('rows').childElementCount, 131);
  assert.equal($('snapshot').childElementCount, 131);
  assert.equal($('rows').children[100], trigger);
  assert.doesNotMatch($('reviewText').textContent, /已冻结/);
  $('log').clientHeight = 0;
  resume();
});

test('a pending rule shows a provisional alert and can be withdrawn', () => {
  const frame = {
    stats: { rx: 9, tx: 0, memory: 0, lines: 0, evicted: 0, droppedBytes: 0 },
    version: 1, epoch: 1, lines: [], partial: 'HardFault', partialHex: '486172644661756c74',
  };
  updateFrame({ ...frame, partialRule: 'HardFault' }, pollRequest());
  assert.equal($('partialAlert').hidden, false);
  assert.match($('partialAlert').textContent, /疑似 HardFault/);
  updateFrame({ ...frame, version: 2 }, pollRequest());
  assert.equal($('partialAlert').hidden, true);
});

test('only a full 100 + 1 + 30 window gets the success badge', async (t) => {
  const badge = $('completion');
  const toggle = t.mock.method(badge.classList, 'toggle');
  function check(status, full = false) {
    assert.equal(badge.textContent, status);
    assert.deepEqual(toggle.mock.calls.at(-1).arguments, ['complete', full]);
  }

  await publish(capture(9));
  check('已完成', true);
  await publish(capture(10, 29, 99));
  check('捕获中');
  await publish(capture(10, 30, 99));
  check('前文不足');
  assert.equal($('beforeCount').textContent, '前 99 / 100 行');
  assert.equal($('afterCount').textContent, '后 30 / 30 行');
  await publish(capture(11, 30, 0));
  check('前文不足');

  const partial = capture(12, 2);
  await publish(partial);
  check('捕获中');
  await publish({ ...partial, reason: 'manual disconnect' });
  check('已截断');
  assert.equal($('reason').textContent, '手动断开');
  await publish(capture(13));
  check('已完成', true);
  assert.equal($('reason').hidden, true);
});

test('file captures identify the trigger line and separate import time from live RX', async () => {
  const file = capture(50);
  file.metadata = { transport: 'file', endpoint: 'fault.raw', imported_at: '2026-12-18T02:03:04Z' };
  captures.set(file.id, file);
  updateCaptures([{ id: 50, rule: file.rule, triggerId: 101, at: '' }]);
  await nextTurn();
  assert.equal($('captureList').firstChild.text, '#50  HardFault · 文件 · 日志行 #101');
  assert.match($('captureMeta').textContent, /文件 · fault.raw · 导入时间 .+$/);
  assert.doesNotMatch($('captureMeta').textContent, /Invalid Date/);

  const live = capture(51);
  captures.set(live.id, live);
  updateCaptures([{ id: 51, rule: live.rule, triggerId: 101, at: '2026-12-18T02:03:04Z' }]);
  await nextTurn();
  assert.match($('captureList').firstChild.text, /主机接收 [0-9]{2}:[0-9]{2}:04$/);
  assert.doesNotMatch($('captureMeta').textContent, /导入时间/);
});

test('host spans distinguish a single read from missing timestamps', async () => {
  const c = capture(52, 1);
  await publish({ ...c, beforeMs: 35, afterMs: 0 });
  assert.equal($('captureSpan').hidden, false);
  assert.equal($('captureSpan').textContent, '主机接收跨度 · 前 35 ms · 后 0 ms');
  await publish({ ...c, id: 53, beforeMs: 0 });
  assert.equal($('captureSpan').textContent, '主机接收跨度 · 前 0 ms · 后 —');
  await publish(capture(54));
  assert.equal($('captureSpan').hidden, true);
});
