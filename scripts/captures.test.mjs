// Run with Node >= 22.7: node --test scripts/captures.test.mjs
import assert from 'node:assert/strict';
import { test } from 'node:test';
import { setImmediate as nextTurn } from 'node:timers/promises';

// Exercise the actual module imports, event handlers and IPC arguments without a WebView.
class Element {
  children = [];
  dataset = {};
  style = { setProperty() {}, getPropertyValue() {}, removeProperty() {} };
  classList = {
    toggle(name, on) { if (name === 'bookmarked') this.bookmarked = on; },
    contains(name) { return this[name] === true; },
    add(name) { if (name === 'anchor' || name === 'bookmarked') this[name] = true; },
    remove(name) { if (name === 'anchor' || name === 'bookmarked') this[name] = false; },
  };
  events = {};
  get childElementCount() { return this.children.length; }
  captureEvents = {};
  addEventListener(type, fn, capture) { (capture === true ? this.captureEvents : this.events)[type] = fn; }
  setCustomValidity(message) { this.validationMessage = message; }
  setAttribute(k, v) { this[k] = String(v); }
  getAttribute(k) { return this[k]; }
  removeAttribute(k) { delete this[k]; }
  add() {}
  showModal() { this.open = true; }
  close() { this.open = false; this.events.close?.(); }
  focus() {}
  append(...nodes) {
    for (const n of nodes) this.children.push(...(n.fragment ? n.children : [n]));
  }
  replaceChildren(...nodes) { this.children = nodes; }
  querySelector(selector) {
    if (selector === '.anchor') return this.children.find(n => n.classList?.anchor);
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
  callWith(method, args) { return this.call(method, ...args); },
  preferences: {}, on() {},
  call(method, value) {
    if (method === 'Terminal.Capture') return captures.get(value);
    calls.push([method, value]);
  },
};
const { initUI } = await import('../frontend/ui.js');
const { initPanels } = await import('../frontend/panels.js');
const { initCaptures, updateCaptures } = await import('../frontend/captures.js');
const { initTerminal, resume, updateFrame, pollRequest } = await import('../frontend/terminal.js');
const { applyView } = await import('../frontend/mcp.js');
initUI({ settings: { rules: [], highlights: [] } });
initPanels();
initTerminal();
const { initChannels } = await import('../frontend/channels.js');
// The mock replaces each listener. Give each case a fresh channel
// selection, as it would have on a new desktop launch.
test.beforeEach(() => {
  $('timelineHex').setAttribute('aria-pressed', 'false');
  initChannels();
});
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
    version: 1, lastId: 0, epoch: 1, lines: [], partial: 'HardFault', partialHex: '486172644661756c74',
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

test('timed captures never infer coverage from 100/30 or a silent postlude', async (t) => {
  const badge = $('completion');
  const toggle = t.mock.method(badge.classList, 'toggle');
  const cut = { ...capture(60), timed: true, beforeReason: 'byte limit' };
  await publish(cut);
  assert.equal(badge.textContent, '前文不足');
  assert.deepEqual(toggle.mock.calls.at(-1).arguments, ['complete', false]);
  assert.equal($('windowMeter').hidden, true);
  assert.equal($('beforeCount').textContent, '前 2 秒 · 100 行');
  assert.equal($('afterCount').textContent, '后 1 秒 · 30 行');
  assert.match($('reason').textContent, /前文.*字节上限/);
  const silent = { ...capture(61, 0, 0), timed: true };
  await publish(silent);
  assert.equal(badge.textContent, '捕获中');
  await publish({ ...silent, complete: true });
  assert.equal(badge.textContent, '已完成');
  assert.deepEqual(toggle.mock.calls.at(-1).arguments, ['complete', true]);
  assert.equal($('captureSpan').hidden, true);
  assert.equal($('reason').hidden, true);
  await publish(capture(62));
  assert.equal($('windowMeter').hidden, false);
  assert.equal($('afterCount').textContent, '后 30 / 30 行');
});

test('copied timed evidence identifies both limits without losing any lines', async (t) => {
  t.mock.method(globalThis, 'setTimeout', () => 0);
  const c = { ...capture(63, 30, 3), timed: true, complete: false,
    beforeReason: 'short history', reason: 'pending fragment', beforeMs: 0 };
  await publish(c);
  assert.equal($('completion').textContent, '已截断');
  assert.match($('reason').textContent, /前文.*不足.*后文.*未结束/);
  await $('copyCapture').click();
  const [method, body] = calls.at(-1);
  assert.equal(method, 'Terminal.Copy');
  assert.match(body, /快照 #63.*前 2 秒.*后 1 秒.*已截断/);
  assert.ok(body.includes($('reason').textContent));
  assert.match(body, /主机接收跨度 · 前 0 ms · 后 —/);
  assert.deepEqual(body.split('\n').slice(-c.lines.length),
    c.lines.map((l) => `${l.id} ${l.time} ${l.text}`));
});

test('large captures page around the trigger without cutting copy or export', async (t) => {
  t.mock.method(globalThis, 'setTimeout', () => 0);
  const c = { ...capture(80, 4096, 8192), timed: true, complete: true };
  await publish(c);
  await $('expandCapture').click();
  const panels = [
    ['snapshot', 'captureOlder', 'captureNewer', (row) => row.firstChild.textContent],
    ['rows', 'older', 'newer', (row) => row.dataset.line],
  ];
  for (const [id, prev, next, number] of panels) {
    const ids = () => $(id).children.map((r) => +number(r));
    assert.ok(ids().length <= 301);
    assert.equal(ids()[150], c.triggerId);
    for (let i = 0; !$(prev).disabled && i < 50; i++) await $(prev).click();
    assert.equal(ids()[0], 1);
    const seen = [];
    for (let i = 0; i < 50; i++) {
      assert.ok(ids().length <= 301);
      seen.push(...ids());
      if ($(next).disabled) break;
      await $(next).click();
    }
    assert.deepEqual(seen, c.lines.map((l) => l.id));
  }
  await $('copyCapture').click();
  assert.equal(calls.at(-1)[1].split('\n').length, c.lines.length + 1);
  await $('export').click();
  assert.deepEqual(calls.at(-1), ['Terminal.Export', c.id]);
  await $('locate').click();
  assert.equal(+$('snapshot').children[150].firstChild.textContent, c.triggerId);
  resume();
  assert.equal($('older').disabled, true);
  assert.equal($('newer').disabled, true);
  await publish(capture(81));
  assert.equal($('capturePaging').hidden, true);
  assert.equal($('snapshot').childElementCount, 131);
});

test('a growing snapshot preserves both page anchors and enables the next page', async () => {
  const make = (n) => ({ ...capture(82, n, 400), timed: true, complete: false });
  await publish(make(4));
  await $('expandCapture').click();
  const trigger = $('rows').children[150];
  await $('captureOlder').click();
  const first = $('snapshot').firstChild;
  assert.equal($('newer').disabled, true);
  await publish(make(160));
  assert.equal($('rows').children[150], trigger);
  assert.equal($('snapshot').firstChild, first);
  assert.equal($('newer').disabled, false);
  await $('newer').click();
  assert.equal($('rows').childElementCount, 10);
  await publish(make(180));
  assert.equal($('rows').childElementCount, 30);
  assert.equal($('rows').firstChild.dataset.line, 552);
  resume();
});

test('paused arrivals survive eviction, snapshot navigation and stale frames', async (t) => {
  resume();
  const frame = (version, lastId) => ({
    stats: { rx: 0, tx: 0, memory: 0, lines: 10000, evicted: lastId - 10000, droppedBytes: 0 },
    version, lastId, epoch: 1, lines: [{ id: lastId, text: 'before', hex: '41' }],
    partial: '', partialHex: '',
  });
  updateFrame(frame(11, 10000), pollRequest());
  const live = pollRequest();
  await $('pause').click();
  assert.equal($('pausedLines').textContent, '新增 0 行');
  const anchor = $('rows').firstChild;
  updateFrame(frame(12, 10001), live);
  assert.equal($('pausedLines').textContent, '新增 1 行');
  assert.equal($('rows').firstChild, anchor);
  const frozen = pollRequest();
  await publish(capture(99));
  await $('expandCapture').click();
  const snapshot = $('rows').firstChild;
  updateFrame({ ...frame(13, 22500), lines: null }, pollRequest());
  assert.match($('reviewText').textContent, /快照 #99/);
  assert.equal($('pausedLines').textContent, '新增 12,500 行');
  assert.equal($('rows').firstChild, snapshot);
  updateFrame(frame(12, 10001), frozen);
  assert.equal($('pausedLines').textContent, '新增 12,500 行');
  t.mock.method(window.mygo, 'call', (method) => {
    if (method === 'Terminal.PermitView') return true;
    assert.equal(method, 'Terminal.Search');
    return { lines: [{ id: 101, text: 'test', hex: '41' }], count: 1, offset: 0, scanned: 10000 };
  });
  await applyView({ search: { text: 'test' } }, 1);
  assert.equal($('pausedLines').textContent, '新增 12,500 行');
  await applyView({ lineId: 101 }, 1);
  assert.equal($('pausedLines').textContent, '新增 12,500 行');
  resume();
  updateFrame(frame(14, 22504), pollRequest());
  await $('pause').click();
  assert.equal($('pausedLines').textContent, '新增 0 行');
  resume();
});

test('timestamps distinguish an unknown previous read from zero milliseconds', () => {
  resume();
  const lines = [{}, {hasDelta: true}, {hasDelta: true, deltaMs: 25}]
    .map((fields, i) => ({id: i + 1, time: '12:00:00.000', text: 'ok', hex: '6f6b', ...fields}));
  updateFrame({ version: 25, epoch: 1, lastId: 3, lines, partial: '', partialHex: '',
    stats: { rx: 6, tx: 0, memory: 0, lines: 3, evicted: 0, droppedBytes: 0 } }, pollRequest());
  const times = $('rows').children.map(row => row.children[1]);
  assert.ok(!times[0].title);
  assert.match(times[1].title, /主机.*0 ms/);
  assert.match(times[2].title, /主机.*25 ms/);
});

test('bookmarks are bounded, jump only to the exact line and clear on reset', async (t) => {
  const { resetView } = await import('../frontend/terminal.js');
  const add = id => {
    $('bookmarkLine').value = String(id);
    return $('bookmarkForm').events.submit({ preventDefault() {} });
  };
  const frame = (first) => ({
    stats: { rx: 0, tx: 0, memory: 0, lines: 70, evicted: first - 1, droppedBytes: 0 },
    version: first, lastId: first + 69, epoch: 5, partial: '', partialHex: '',
    lines: Array.from({ length: 70 }, (_, i) => ({ id: first + i, time: '', text: 'sensitive', hex: '41' })),
  });
  resetView();
  updateFrame(frame(1), pollRequest());
  await $('bookmarks').click();
  await add(71);
  assert.equal($('bookmarkList').childElementCount, 0);
  for (let i = 1; i <= 65; i++) await add(i);
  assert.equal($('bookmarkList').childElementCount, 64);
  assert.match($('bookmarkMessage').textContent, /64/);
  await add(1);
  assert.equal($('bookmarkList').childElementCount, 64);
  const item = $('bookmarkList').firstChild;
  assert.equal(item.firstChild.textContent, '第 1 行');
  updateFrame(frame(101), pollRequest());
  const original = $('rows').firstChild;
  const pending = Promise.withResolvers();
  let count = 0;
  t.mock.method(window.mygo, 'call', (method, q) => {
    assert.equal(method, 'Terminal.Search');
    assert.deepEqual(q, { around: 1 });
    if (++count === 1) throw Error('第 1 行已移出缓冲区');
    return pending.promise;
  });
  await item.firstChild.onclick();
  assert.match($('bookmarkMessage').textContent, /已移出/);
  assert.equal($('rows').firstChild, original);
  const jump = item.firstChild.onclick();
  resetView();
  pending.resolve({ lines: [frame(1).lines[0]], count: 1, offset: 0, scanned: 1 });
  await jump;
  assert.equal($('rows').childElementCount, 0);
  await $('bookmarks').click();
  assert.equal($('bookmarkList').childElementCount, 0);
  $('bookmarkDialog').close();
});

test('a bookmarked snapshot line can be revisited across pages without live search', async () => {
  const c = { ...capture(120, 350, 400), timed: true };
  await publish(c);
  await $('expandCapture').click();
  const row = $('rows').firstChild;
  await $('bookmarks').click();
  $('bookmarkLine').value = String(row.dataset.line);
  await $('bookmarkForm').events.submit({ preventDefault() {} });
  $('bookmarkDialog').close();
  await $('newer').click();
  assert.notEqual($('rows').firstChild.dataset.line, row.dataset.line);
  await $('bookmarks').click();
  const before = calls.length;
  await $('bookmarkList').firstChild.firstChild.onclick();
  assert.equal(calls.length, before);
  assert.equal($('rows').firstChild.dataset.line, row.dataset.line);
  assert.equal($('bookmarkDialog').open, false);
  await $('bookmarks').click();
  $('bookmarkList').firstChild.children[1].onclick();
  assert.equal($('bookmarkList').childElementCount, 0);
  $('bookmarkDialog').close();
  resume();
});

test('only the latest bookmark jump wins and preserves the pause baseline', async t => {
  const { resetView } = await import('../frontend/terminal.js');
  resetView();
  const lines = [1, 2].map(id => ({ id, time: '', text: 'same', hex: '41' }));
  const frame = { version: 1, epoch: 1, lastId: 2, lines, partial: '', partialHex: '',
    stats: { rx: 2, tx: 0, lines: 2, memory: 0, evicted: 0, droppedBytes: 0 } };
  updateFrame(frame, pollRequest());
  await $('pause').click();
  updateFrame({ ...frame, version: 2, lastId: 32, lines: null }, pollRequest());
  await $('bookmarks').click();
  for (const line of lines) {
    $('bookmarkLine').value = String(line.id);
    await $('bookmarkForm').events.submit({ preventDefault() {} });
  }
  const first = Promise.withResolvers();
  const page = line => ({ lines: [line], count: 2, scanned: 2, offset: line.id - 1 });
  t.mock.method(window.mygo, 'call', (_, q) => q.around === 1 ? first.promise : page(lines[1]));
  const pending = $('bookmarkList').firstChild.firstChild.onclick();
  await $('bookmarkList').children[1].firstChild.onclick();
  first.resolve(page(lines[0]));
  await pending;
  assert.equal($('rows').firstChild.dataset.line, 2);
  assert.equal($('pausedLines').textContent, '新增 30 行');
  resetView();
});

test('excluded lines are labeled as retained results and navigation clears the filter', async t => {
  const { terminalState } = await import('../frontend/terminal.js');
  t.mock.method(window.mygo, 'call', (method, q) => {
    if (method === 'Terminal.PermitView') return true;
    assert.equal(method, 'Terminal.Search');
    if (!q.around) assert.equal(q.exclude, true);
    return { lines: [{ id: 123, text: 'ok', hex: '41' }], count: 1, offset: 0, scanned: 10 };
  });
  await applyView({ search: { text: '^DEBUG', regex: true, exclude: true } }, 1);
  assert.equal(terminalState().exclude, true);
  assert.match($('reviewText').textContent, /已排除.*F3 跳转保留行/);
  assert.match($('pageStatus').textContent, /保留/);
  await applyView({ lineId: 123 }, 1);
  assert.equal(terminalState().exclude, false);
  resume();
});

test('excluding every row reports zero retained lines, not zero matches', async t => {
  t.mock.method(window.mygo, 'call', method => method === 'Terminal.PermitView' ||
    { lines: [], count: 0, offset: 0, scanned: 10 });
  await applyView({ search: { text: '.*', regex: true, exclude: true } }, 1);
  assert.match($('reviewText').textContent, /保留 0 行/);
  assert.doesNotMatch($('reviewText').textContent, /0 条匹配/);
  assert.equal($('emptyTitle').textContent, '排除后无剩余行');
  resume();
});

test('buffer coverage shows only a contiguous timed suffix, including zero', () => {
  resume();
  const show = (spanLines, spanMs) => {
    updateFrame({version: 1, lastId: 12, epoch: 1, lines: [], partial: '', partialHex: '',
      stats: { rx: 0, tx: 0, lines: 12, memory: 0, evicted: 0, droppedBytes: 0, spanLines, spanMs }}, pollRequest());
    return $('bufferStats').textContent;
  };
  assert.match(show(3, 2500), /最近 3 行跨 2.50 s/);
  assert.match(show(12, 0), /跨度 0 ms/);
  assert.doesNotMatch(show(1, 0), /跨度|行跨/);
  assert.doesNotMatch(show(0), /ms| s|NaN/);
});

test('register hints link to original lines and disappear on capture replacement', async () => {
  const c = capture(160);
  c.registerHints = [{ lineId: 103, name: 'BFAR', value: '0x4000390C' }];
  await publish(c);
  assert.equal($('registerPanel').hidden, false);
  assert.match($('registerList').firstChild.textContent, /BFAR.*0x4000390C.*103/);
  await publish(capture(161));
  assert.equal($('registerPanel').hidden, true);
  assert.equal($('registerList').childElementCount, 0);
});

test('a register on the next page links to the evidence, then returns to the trigger', async () => {
  const c = capture(162, 30, 300);
  c.registerHints = [{ lineId: 303, name: 'LR', value: '0xA' }];
  await publish(c);
  const snapshot = $('snapshot');
  assert.equal(snapshot.firstChild.dataset.line, 1);
  $('registerList').firstChild.onclick();
  assert.equal(snapshot.firstChild.dataset.line, 302);
  assert.equal(snapshot.children[1].dataset.line, 303);
  $('locate').click();
  assert.equal(snapshot.firstChild.dataset.line, 1);
});

test('Cortex-M4 interpretation keeps unknown bits separate from observed addresses', async () => {
  const c = capture(163);
  c.registerHints = [
    { lineId: 101, name: 'CFSR', value: '0x80000200', cortexM4: { flags: ['PRECISERR'], unknownBits: '0x80000000', bfarValidBit: false } },
    { lineId: 102, name: 'BFAR', value: '0x20' },
    { lineId: 103, name: 'CFSR', value: '0x8000', cortexM4: { flags: ['BFARVALID'], bfarValidBit: true } }
  ];
  await publish(c);
  const entries = $('registerList').children;
  assert.match(entries[1].textContent, /Cortex-M4.*PRECISERR.*0x80000000.*BFARVALID 未置位/);
  assert.match(entries[2].textContent, /BFAR 0x20/);
  assert.match(entries[4].textContent, /BFARVALID.*核对/);
});

test('firmware annotations belong only to the selected finalized capture', async (t) => {
  const c = capture(164);
  c.registerHints = [{ name:'PC', lineId:101, value:'0x1234' }];
  const other = capture(165);
  const result = { sha256:'0'.repeat(64), matches:[{status:'matched',name:'handler',offset:4}] };
  let reply = result;
  const original = window.mygo.call;
  t.mock.method(window.mygo, 'call', async (method, ...args) => {
    if (method !== 'Terminal.ResolveFirmware') return original(method,...args);
    assert.deepEqual(args, [164]);
    return reply;
  });
  await publish(c);
  const button=$('resolveFirmware'), info=$('firmwareInfo');
  assert.equal(button.hidden,false);
  await button.click();
  assert.match(info.textContent,/未核验.*0000/);
  assert.match($('registerList').children[1].textContent,/handler.*0x4/);
  reply=null;
  await button.click();
  assert.equal(info.hidden,true);
  assert.equal($('registerList').childElementCount,1);
  const slow = Promise.withResolvers();
  reply=slow.promise;
  const task=button.click();
  assert.equal(button.disabled,true);
  await publish(other);
  slow.resolve(result);
  await task;
  assert.equal(button.hidden,true);
  assert.equal(info.hidden,true);
  assert.equal($('registerList').childElementCount,0);
});

test('firmware errors clear previous labels and growing captures cannot launch the picker', async (t) => {
  const c = capture(166, 1);
  c.registerHints = [{ name:'LR', lineId:101, value:'0x1235' }];
  const original = window.mygo.call;
  let count = 0;
  t.mock.method(window.mygo, 'call', async (method, ...args) => {
    if (method !== 'Terminal.ResolveFirmware') return original(method,...args);
    if (++count === 1) return { sha256:'1'.repeat(64), matches:[{status:'ambiguous'}] };
    throw new Error('无法读取固件');
  });
  await publish(c);
  assert.equal($('resolveFirmware').hidden,true);
  await publish({...c, reason:'manual disconnect'});
  assert.equal($('resolveFirmware').hidden,false);
  await $('resolveFirmware').click();
  assert.match($('registerList').children[1].textContent,/无法唯一定位/);
  await $('resolveFirmware').click();
  assert.equal($('noticeText').textContent,'无法读取固件');
  assert.equal($('resolveFirmware').disabled,false);
  assert.equal($('firmwareInfo').hidden,true);
  assert.equal($('registerList').childElementCount,1);
});

test('source rows remain local annotations on matched candidates', async (t) => {
  const c = capture(167);
  c.registerHints = [{ name: 'PC', lineId: 101, value: '0x1234' }, { name: 'LR', lineId: 102, value: '0x1239' }];
  const original = window.mygo.call;
  t.mock.method(window.mygo, 'call', async (method, ...args) => {
    if (method !== 'Terminal.ResolveFirmware') return original(method, ...args);
    return { sha256: '0'.repeat(64), matches: [
      { status: 'matched', name: 'handler', offset: 4, source: 'board.c:42' },
      { status: 'unknown', source: 'other.c:5' }
    ] };
  });
  await publish(c);
  await $('resolveFirmware').click();
  assert.match($('registerList').children[1].textContent, /handler.*0x4.*board\.c:42/);
  assert.doesNotMatch($('registerList').children[5].textContent, /other/);
  assert.equal($('registerList').childElementCount, 6);
  assert.match($('firmwareInfo').textContent, /未核验/);
});

test('conflicting build IDs hide candidates and keep original register evidence', async (t) => {
  const c = capture(168);
  c.registerHints = [{ name:'PC', lineId:101, value:'0x1234' }];
  const result = { sha256:'e'.repeat(64), buildId:'a'.repeat(40), triggerBuildId:'b'.repeat(40), matches:[] };
  const original = window.mygo.call;
  t.mock.method(window.mygo, 'call', async (method, ...args) => {
    if (method !== 'Terminal.ResolveFirmware') return original(method,...args);
    return result;
  });
  await publish(c);
  await $('resolveFirmware').click();
  assert.match($('firmwareInfo').textContent,/Build ID 不一致.*101/);
  assert.equal($('registerList').childElementCount,1);
  assert.match($('registerList').firstChild.textContent,/PC 0x1234/);
  result.triggerBuildId=result.buildId;
  result.matches=[{status:'matched',name:'main',offset:0}];
  await $('resolveFirmware').click();
  assert.match($('firmwareInfo').textContent,/Build ID 一致.*未核验/);
  assert.match($('registerList').children[1].textContent,/main/);
});

test('sanitized export uses only the selected capture and resolved file hash', async (t) => {
  const a = capture(169);
  a.registerHints = [{ name: 'PC', lineId: 101, value: '0x1234' }];
  const b = capture(170);
  const original = window.mygo.call;
  const exports = [];
  const sha256 = 'd'.repeat(64);
  t.mock.method(window.mygo, 'call', async (method, ...args) => {
    if (method === 'Terminal.ResolveFirmware') return { sha256, matches: [{ status: 'matched', offset: 4, name: 'secret' }] };
    if (method === 'Terminal.ExportAnnotations') { exports.push(args); return ''; }
    return original(method, ...args);
  });
  await publish(a, b);
  await select(169);
  const button = $('exportAnnotations');
  assert.equal(button.hidden, true);
  await $('resolveFirmware').click();
  assert.equal(button.hidden, false);
  await button.click();
  const slow = Promise.withResolvers();
  captures.set(170, slow.promise);
  const switching = select(170);
  assert.equal(button.disabled, true);
  button.click();
  slow.resolve(b);
  await switching;
  assert.equal(button.hidden, true);
  assert.deepEqual(exports, [[169, sha256]]);
});

test('source chooser sends only selection keys and ignores late answers', async (t) => {
  const c = capture(171), b = capture(172);
  c.registerHints = [{ name: 'PC', lineId: 101 }, { name: 'LR', lineId: 102 }];
  const sha256 = '3'.repeat(64), checks = [];
  const original = window.mygo.call, slow = Promise.withResolvers();
  t.mock.method(window.mygo, 'call', async (method, ...args) => {
    if (method === 'Terminal.ResolveFirmware') return { sha256, matches: [
      { status: 'unknown' }, { status: 'matched', name: 'handler', source: 'board.c:3', offset: 4 },
    ] };
    if (method === 'Terminal.CheckSource') {
      checks.push(args);
      return ['equal', 'different', 'unknown', '', slow.promise][checks.length - 1];
    }
    return original(method, ...args);
  });
  await publish(c, b);
  await select(171);
  await $('resolveFirmware').click();
  const button = $('registerList').children[4];
  assert.match(button?.textContent || '', /选择源码/);
  for (const state of [/校验值一致/, /校验值不同/, /无法核对/, /选择源码/]) {
    await button.click();
    assert.match(button.textContent, state);
  }
  const pending = button.click();
  assert.ok($('resolveFirmware').disabled && $('exportAnnotations').disabled);
  await select(172);
  slow.resolve('equal');
  await pending;
  assert.equal($('registerList').childElementCount, 0);
  assert.deepEqual(checks, Array(5).fill([171, sha256, 1]));
});

test('editor action passes only capture, digest and candidate, and serializes dialogs', async (t) => {
  const c = capture(173);
  c.registerHints = [{ name:'PC', lineId:101 }, { name:'LR', lineId:102 }];
  const sha256 = '4'.repeat(64), opened = [], slow = Promise.withResolvers();
  const original = window.mygo.call;
  t.mock.method(window.mygo, 'call', async (method, ...args) => {
    if (method === 'Terminal.ResolveFirmware') return { sha256, matches: [
      {status:'unknown'}, {status:'matched', name:'main', source:'main.c:4', offset:0},
    ] };
    if (method === 'Terminal.CheckSource') return 'equal';
    if (method === 'Terminal.OpenSource') { opened.push(args); return slow.promise; }
    return original(method, ...args);
  });
  await publish(c);
  await $('resolveFirmware').click();
  const [check, editor] = $('registerList').children.slice(4);
  assert.match(editor?.textContent || '', /VS Code/);
  assert.deepEqual(opened, []);
  await check.click();
  assert.match(check.textContent, /校验值一致/);
  const pending = editor.click();
  assert.doesNotMatch(check.textContent, /校验值一致/);
  editor.click();
  assert.ok(check.disabled && editor.disabled && $('exportAnnotations').disabled);
  slow.resolve(false);
  await pending;
  assert.deepEqual(opened, [[173, sha256, 1]]);
  assert.ok(!check.disabled && !editor.disabled);
  await $('resolveFirmware').click();
  await editor.click();
  assert.equal(opened.length, 1);
});

test('device evidence stays local, rejects partial IDs and clears on pending selection', async () => {
  const a = capture(174), b = capture(175);
  a.triggerDeviceId = '0123456789abcdef';
  a.metadata = {transport:'file'};
  b.metadata = {transport:'serial', endpoint:'COM3', probe_serial:'0123456789abcdef'};
  await publish(a,b);
  await select(174);
  const input = $('expectedDevice'), result = $('deviceComparison');
  assert.equal($('deviceEvidence').hidden, false);
  assert.match($('deviceContext').textContent, /文件.*101/);
  calls.length = 0;
  for (const [value, want] of [['0123456',/完整/],['0123456789ABCDEF',/一致.*未核验/],['0123456789abcdef00',/不一致/],['0123456789abcdee',/不一致/],['',/^$/]]) {
    input.value = value;
    input.events.input();
    assert.match(result.textContent, want);
  }
  assert.deepEqual(calls, []);
  input.value = a.triggerDeviceId;
  input.events.input();
  const slow = Promise.withResolvers();
  captures.set(175, slow.promise);
  const pending = select(175);
  assert.equal(input.value, '');
  assert.equal(result.textContent, '');
  slow.resolve(b);
  await pending;
  assert.equal($('deviceEvidence').hidden, true);
  await select(174);
  input.value = a.triggerDeviceId;
  input.events.input();
  await publish();
  assert.equal(input.value, '');
});

test('clearing the capture list invalidates a delayed device comparison', async () => {
  const a = capture(176), b = capture(177);
  a.triggerDeviceId = b.triggerDeviceId = 'abcdef12';
  await publish(a, b);
  await select(176);
  const slow = Promise.withResolvers();
  captures.set(177, slow.promise);
  const pending = select(177);
  await publish();
  slow.resolve(b);
  await pending;
  assert.equal($('captureDetail').hidden, true);
  assert.equal($('deviceEvidence').hidden, true);
  assert.equal($('captureBlank').hidden, false);
  await publish(a);
  assert.equal($('captureDetail').hidden, false);
  assert.equal($('expectedDevice').value, '');
});

test('offline snapshots page independently, preserve HEX and never overwrite live selection', async (t) => {
  const live = capture(178), file = capture(178, 400, 500);
  file.triggeredAt = '';
  file.reason = 'disconnect';
  file.timed = true;
  file.metadata = {imported_at:'2026-12-18T00:00:00Z',receive_encoding:'gb18030'};
  file.lines[500].text = '<img onerror=bad>';
  file.lines[500].hex = 'ff000a';
  file.lines[500].session = 'session\n999 fake' + 'x'.repeat(5000);
  file.beforeReason = 'short history\r\n' + 'y'.repeat(5000);
  file.registerHints = [
    {lineId:501,name:'PC',value:'0x1234'},
    {lineId:502,name:'CFSR',value:'0x0',cortexM4:{flags:[]}},
  ];
  await publish(live);
  const original = window.mygo.call, requests = [];
  const slow = Promise.withResolvers();
  t.mock.method(window.mygo, 'call', async (method,...args) => {
    if (method !== 'Terminal.OpenSnapshot') return original(method,...args);
    requests.push(args);
    return requests.length === 1 ? slow.promise : null;
  });
  const open = $('openSnapshot');
  const pending = open.click();
  open.click();
  slow.resolve(file);
  await pending;
  assert.equal($('offlineDialog').open,true);
  assert.match($('offlineInfo').textContent,/接收时间未知.*gb18030/);
  assert.match($('offlineHints').textContent,/PC.*0x1234/);
  assert.match($('offlineHints').textContent,/CFSR.*已知标志位均为 0/);
  const rows = $('offlineRows');
  assert.equal(rows.childElementCount,301);
  assert.match(rows.children[150].textContent,/<img onerror=bad>/);
  assert.doesNotMatch(rows.children[150].textContent, /[\r\n]/);
  assert.match(rows.children[150].textContent, /已截断/);
  assert.ok(rows.children[150].textContent.length < 300);
  assert.ok($('offlineInfo').textContent.length < 400);
  await $('offlineHex').click();
  assert.match(rows.children[150].textContent,/ff000a/);
  await $('offlineNext').click();
  assert.equal(rows.firstChild.dataset.line,'652');
  assert.equal($('offlineNext').disabled,true);
  await $('offlineTrigger').click();
  assert.equal(rows.children[150].dataset.line,'501');
  await $('offlinePrev').click();
  assert.equal(rows.firstChild.dataset.line,'50');
  assert.equal($('captureList').value,'178');
  assert.equal(String($('snapshot').children[100].dataset.line),'101');
  $('offlineDialog').close();
  assert.equal(rows.childElementCount,0);
  assert.equal($('offlineHints').textContent,'');
  await open.click();
  assert.equal($('offlineDialog').open,false);
  assert.deepEqual(requests,[[],[]]);
});

test('whole-file search uses a fresh picker, not a live filter or a path', async t => {
  const jobs = [];
  t.mock.method(window.mygo, 'call', async (method, ...args) => {
    assert.equal(method, 'Terminal.SearchRaw');
    jobs.push(args);
    return { name: '<bad>.raw', size: 1048576, indexed: true, count: 130, offsets: [0, 65535],
      contexts: [{ before: '', after: '10FF' }, { before: 'AABB', after: '' }] };
  });
  await $('openRaw').click();
  $('rawQuery').value = '41 41';
  $('rawMode').value = 'hex';
  await $('rawForm').events.submit({ preventDefault() {} });
  assert.deepEqual(jobs[0].slice(1), ['41 41', 'hex']);
  assert.match($('rawStatus').textContent, /<bad>.raw.*已核验.*130/);
  assert.match($('rawHits').textContent, /0  ·  —  \[命中\]  10 FF\n65535  ·  AA BB  \[命中\]  —/);
  await $('rawQuery').events.input();
  assert.equal($('rawHits').textContent, '');
  $('rawDialog').close();
  assert.equal($('rawQuery').value, '');
});

test('whole-file progress, cancellation and late replies stay within their job', async t => {
  const slow = Promise.withResolvers(), progress = Promise.withResolvers();
  let first, signal, poll;
  t.mock.method(window.mygo, 'callWith', (method, args, options) => {
    signal = options.signal;
    return window.mygo.call(method, ...args);
  });
  t.mock.method(window.mygo, 'call', async (method, token) => {
    if (method === 'Terminal.RawSearchProgress') { poll = token; return progress.promise; }
    assert.equal(method, 'Terminal.SearchRaw');
    if (!first) { first = token; return slow.promise; }
    assert.notEqual(token, first);
    return { name: 'next', size: 11, count: 0, offsets: null };
  });
  const submit = () => $('rawForm').events.submit({ preventDefault() {} });
  await $('openRaw').click();
  $('rawQuery').value = 'A';
  const pending = submit();
  await submit();
  await new Promise(resolve => setTimeout(resolve, 250));
  assert.equal(poll, first);
  await $('rawCancel').click();
  assert.equal(signal.aborted, true);
  slow.resolve({ name: 'old', count: 1, offsets: [999] });
  await pending;
  assert.match($('rawStatus').textContent, /已取消/);
  await submit();
  progress.resolve({ done: 1, size: 4 });
  await nextTurn();
  assert.match($('rawStatus').textContent, /next.*0 处/);
  assert.equal($('rawHits').textContent, '');
  $('rawDialog').close();
});

test('closing before native dispatch aborts the pending IPC request', async t => {
  const pending = Promise.withResolvers();
  let signal;
  t.mock.method(window.mygo, 'callWith', (name, args, options) => {
    signal = options.signal;
    return pending.promise;
  });
  await $('openRaw').click();
  $('rawQuery').value = 'A';
  const running = $('rawForm').events.submit({ preventDefault() {} });
  $('rawDialog').close();
  pending.resolve(null);
  await running;
  assert.equal(signal?.aborted, true);
  assert.equal($('rawStatus').textContent, '');
});

test('clock details keep device, host and import distinct even in legacy file snapshots', async t => {
  const device = '2026-01-02T03:04:05.000000001+08:00';
  const host = '2026-01-02T03:04:06.002Z';
  const imported = '2026-02-03T02:03:04Z';
  const live = { ...capture(201), metadata: { transport: 'serial' }, triggeredAt: host, triggerDeviceTime: device };
  await publish(live);
  assert.ok($('captureClocks').textContent.includes('主机接收 ' + host));
  assert.ok($('captureClocks').textContent.includes('设备自报 ' + device));
  const file = { ...capture(202), metadata: { transport: 'file', imported_at: imported } };
  await publish(file);
  assert.match($('captureClocks').textContent, /主机接收时间未知.*设备时间未知.*原日志导入 /);
  assert.ok($('captureClocks').textContent.includes(imported));
  assert.ok(!$('captureClocks').textContent.includes(device));
  t.mock.method(window.mygo, 'call', async () => ({ ...file, triggeredAt: host, triggerDeviceTime: device }));
  await $('openSnapshot').click();
  const info = $('offlineInfo').textContent;
  assert.ok(info.includes('设备自报 ' + device));
  assert.ok(info.includes('主机接收时间未知'));
  assert.ok(info.includes('原记录时间（来源未核实）' + host));
  assert.ok(info.includes('原日志导入 ' + imported));
  $('offlineDialog').close();
});

test('channel panes discard late frames after switching and closing, with isolated IDs', async t => {
  const slow = Promise.withResolvers(), old = Promise.withResolvers();
  let reads = 0;
  const sample = value => ({
    status: {state:'CONNECTED', endpoint:'local'},
    frame: { version: 1, lines:[{id:1, text:value, hex:'ff0a', gap:7}], partial:'tail', stats:{rx:2, droppedBytes:7, evicted:3} },
  });
  const requests = [];
  t.mock.method(window.mygo,'call', async (method,...args) => {
    requests.push([method,...args]);
    if (method==='Terminal.ChannelList') return [1,2].map(id=>({id,kind:'tcp',address:'localhost:'+id}));
    if (method==='Terminal.PollChannels') {
      reads++;
      if (reads===1) return slow.promise;
      if (args[0]===1) return old.promise;
      return {id:2,primary:sample('main'),secondary:sample('<img>')};
    }
    throw Error(method);
  });
  await $('openChannels').click();
  await nextTurn();
  const tabs=$('channelTabs');
  assert.equal(tabs.children.length,2);
  tabs.children[1].onclick();
  slow.resolve({id:1,primary:sample('old'),secondary:sample('stale')});
  await nextTurn();
  assert.match($('extraLog').textContent,/缺失 7.*<img>.*tail/s);
  assert.match($('mainLog').textContent,/main/);
  assert.doesNotMatch($('extraLog').textContent,/stale/);
  await $('channelHex').click();
  assert.match($('extraLog').textContent,/ff0a/);
  tabs.children[0].onclick();
  $('channelDialog').close();
  old.resolve({id:1,primary:sample('old'),secondary:sample('stale')});
  await nextTurn();
  assert.equal($('extraLog').textContent,'');
  assert.ok(requests.every(([m])=>['Terminal.ChannelList','Terminal.PollChannels'].includes(m)));
});

test('channel creation is explicit and single flight, removal only affects its own ID', async t => {
  const pending=Promise.withResolvers(),calls=[];
  t.mock.method(window.mygo,'call',async(method,...args)=>{
    if (method==='Terminal.ChannelList') return [];
    if (method==='Terminal.PollChannels') return {id:args[0],primary:{status:{state:'DISCONNECTED'}},secondary:{status:{state:'CONNECTING'}}};
    calls.push([method,...args]);
    if (method==='Terminal.AddChannel') return pending.promise;
    if (method!=='Terminal.RemoveChannel') throw Error(method);
  });
  await $('openChannels').click();
  $('channelAddress').value='127.0.0.1:7150';
  await $('channelAddress').events.input();
  $('channelKind').value='rtt';
  $('channelEncoding').value='gbk';
  const add=$('addChannel').click();
  $('addChannel').click();
  pending.resolve(8);
  await add;
  await $('removeChannel').click();
  assert.deepEqual(calls,[['Terminal.AddChannel','rtt','127.0.0.1:7150','gbk'],['Terminal.RemoveChannel',8]]);
  assert.equal($('channelTabs').childElementCount,0);
  $('channelDialog').close();
});

test('rapid removal never targets a different channel, and list failures are visible', async t => {
  const removed = [];
  let failed = false;
  t.mock.method(window.mygo, 'call', async (method, id) => {
    if (method === 'Terminal.ChannelList') {
      if (failed) throw Error('list failed');
      return [41,42].map(id=>({id,kind:'tcp',address:'localhost:'+id}));
    }
    if (method === 'Terminal.RemoveChannel') removed.push(id);
    if (method === 'Terminal.PollChannels') return {id, primary:{status:{}}, secondary:{status:{}}};
  });
  await $('openChannels').click();
  try {
    await $('removeChannel').click();
    await $('removeChannel').click();
    assert.deepEqual(removed,[41]);
    assert.equal($('removeChannel').disabled,true);
  } finally { $('channelDialog').close(); }
  failed = true;
  await $('openChannels').click();
  assert.match($('noticeText').textContent,/list failed/);
});

test('extra TX requires a fresh preview for this draft, tab and live connection', async t => {
  const sent = [], pending = Promise.withResolvers();
  let link = 10, refresh, fail = false;
  t.mock.method(globalThis, 'setTimeout', fn => { refresh = fn; });
  t.mock.method(window.mygo, 'call', async (method, ...args) => {
    if (method === 'Terminal.ChannelList') return [11,12].map(id => ({id,kind:'tcp',address:'localhost:'+id}));
    if (method === 'Terminal.PollChannels') {
      if (fail) throw Error('poll');
      return {id:args[0], primary:{status:{}}, secondary:{status:{state:'CONNECTED'},connectionId:link}};
    }
    if (method === 'Terminal.PreviewSend') return {bytes:2,hex:'41 0A'};
    sent.push([method,...args]);
    return pending.promise;
  });
  await $('openChannels').click();
  try {
    await nextTurn();
    $('extraTX').open = true;
    const preview = $('extraPreview'), send = $('extraSend'), input = $('extraInput');
    const draft = async () => {
      input.value = 'A';
      await input.events.input();
      await preview.click();
    };
    $('extraMode').value = 'ascii';
    $('extraEnding').value = 'lf';
    assert.equal(send.disabled,true);
    await draft();
    assert.match($('extraBytes').textContent,/#11.*localhost:11.*41 0A/s);
    await $('extraEnding').events.change();
    assert.equal(send.disabled,true);
    await draft();
    $('channelTabs').children[1].onclick();
    await nextTurn();
    assert.equal(send.disabled,true);
    assert.equal(input.value,'');
    await draft();
    link++;
    await refresh();
    assert.equal(send.disabled,true);
    await draft();
    fail = true;
    await refresh();
    assert.equal(send.disabled,true);
    fail = false;
    await refresh();
    await draft();
    input.value = 'changed silently';
    await send.click();
    assert.equal(sent.length,0);
    await draft();
    const once = send.click();
    send.click();
    pending.resolve();
    await once;
    assert.deepEqual(sent,[['Terminal.SendChannel',12,11,'A','ascii','lf']]);
    assert.equal(send.disabled,true);
    assert.equal(input.value,'');
  } finally { $('channelDialog').close(); }
});

test('late secondary preview and uncertain send cannot be reused', async t => {
  const slow = Promise.withResolvers();
  let previews = 0, sends = 0;
  t.mock.method(window.mygo, 'call', async (method, id) => {
    if (method === 'Terminal.ChannelList') return [{id:21,kind:'tcp',address:'localhost:21'}];
    if (method === 'Terminal.PollChannels') return {id,primary:{status:{}},secondary:{status:{state:'CONNECTED'}, connectionId:4}};
    if (method === 'Terminal.PreviewSend') return ++previews === 1 ? slow.promise : {bytes:1,hex:'FF'};
    if (method === 'Terminal.SendChannel') { sends++; throw Error('uncertain'); }
    throw Error(method);
  });
  const begin = async () => {
    await $('openChannels').click();
    await nextTurn();
    $('extraTX').open = true;
    $('extraInput').value = 'ff';
    $('extraMode').value = 'hex';
    $('extraEnding').value = 'raw';
    await $('extraInput').events.input();
  };
  await begin();
  const pending = $('extraPreview').click();
  $('channelDialog').close();
  slow.resolve({bytes:1,hex:'FF'});
  await pending;
  assert.equal($('extraBytes').textContent,'');
  await begin();
  try {
    await $('extraPreview').click();
    await $('extraSend').click();
    assert.match($('channelActionError').textContent,/uncertain/);
    await $('extraSend').click();
    assert.equal(sends,1);
    assert.equal($('extraSend').disabled,true);
  } finally { $('channelDialog').close(); }
});

test('frozen timeline keeps server ordering, loss and excluded rows without mixing IDs', async t => {
  const pending = Promise.withResolvers(), calls = [];
  const tabs = [9,17].map(id=>({id,kind:'tcp',address:'localhost:'+id}));
  const pane = {status:{}};
  const row = (value, id=1) => ({id, text:value,hex:'ff0a',session:'open',gap:6,trigger:4});
  const ts = '2026-12-19T01:02:03.000000001Z';
  const lane = (...rows) => ({Lines:rows,Received:rows.map(()=>ts),Omitted:5,Evicted:2,PendingGap:8,DroppedBytes:90});
  const sample = {
    Channels:[lane(row('first')), {...lane(row('clock jump')),ClockRegression:true},
      {...lane(row('<first>'),row('offline',2)), Received:[ts,'0001-01-01T00:00:00Z']}],
    Order:[{Channel:2,Row:0},{Channel:0,Row:0}],
  };
  t.mock.method(window.mygo,'call',async(method,id)=>{
    if (method==='Terminal.ChannelList') return tabs;
    if (method==='Terminal.PollChannels') return {id,primary:pane,secondary:pane};
    calls.push(method);
    return calls.length===1 ? {tabs,sample} : pending.promise;
  });
  await $('openChannels').click();
  try {
    await $('freezeChannels').click();
    assert.ok($('timelineDialog').open);
    const log = $('timelineRows').textContent;
    assert.match(log,/#17.*000000001Z.*缺失 6.*触发 #4.*<first>.*主通道.*first/s);
    assert.match(log,/回拨.*#9.*clock jump.*未知.*#17.*offline/s);
    assert.doesNotMatch(log,/0001-01-01/);
    assert.match($('timelineStats').textContent,/省略 5.*淘汰 2.*待归属 8.*丢弃 90/s);
    await $('timelineHex').click();
    assert.match($('timelineRows').textContent,/ff0a/);
    assert.doesNotMatch($('timelineRows').textContent,/offline/);
    $('timelineDialog').close();
    assert.equal($('timelineRows').textContent,'');
    const next = $('freezeChannels').click();
    $('channelDialog').close();
    pending.resolve({tabs,sample});
    await next;
    assert.equal($('timelineDialog').open,false);
    assert.deepEqual(calls,['Terminal.ChannelTimeline','Terminal.ChannelTimeline']);
  } finally { $('channelDialog').close(); }
});

test('timeline export transmits only the frozen ID, serializes dialogs and releases closed data', async t => {
  const pending = Promise.withResolvers(), calls = [];
  let seq = 80;
  t.mock.method(window.mygo,'call',async(method,...args)=>{
    if (method==='Terminal.ChannelList') return [{id:13,kind:'tcp',address:'localhost:1'}];
    if (method==='Terminal.PollChannels') return {id:args[0],primary:{status:{}},secondary:{status:{}}};
    if (method==='Terminal.ChannelTimeline') return {id:++seq,tabs:[{id:13,kind:'tcp',address:'localhost:1'}],sample:{Channels:[{Lines:null},{}],Order:null}};
    calls.push([method,...args]);
    if (method==='Terminal.ExportTimeline') return pending.promise;
    if (method!=='Terminal.ReleaseTimeline') throw Error(method);
  });
  await $('openChannels').click();
  try {
    await $('freezeChannels').click();
    const saving = $('timelineExport').click();
    $('timelineExport').click();
    $('timelineDialog').close();
    await $('freezeChannels').click();
    await $('timelineDialog').events.close(); // prior close dispatched after reopening
    assert.deepEqual(calls.at(-1),['Terminal.ReleaseTimeline',81]);
    assert.equal($('timelineExport').disabled,false);
    assert.match($('timelineRows').textContent,/暂无/);
    pending.resolve('/private/path');
    await saving;
    assert.equal($('timelineMessage').textContent,'');
    assert.deepEqual(calls,[['Terminal.ExportTimeline',81],['Terminal.ReleaseTimeline',81]]);
  } finally { $('timelineDialog').close(); $('channelDialog').close(); }
  assert.deepEqual(calls.at(-1),['Terminal.ReleaseTimeline',82]);
});

test('one-shot joint capture ignores old alerts and pins only the selected source and next ID', async t => {
  let refresh, observed=3;
  const calls=[];
  t.mock.method(globalThis,'setTimeout',fn=>{refresh=fn;});
  const pane=id=>({status:{state:'CONNECTED'},connectionId:1,frame:{version:1,stats:{rx:1},captures:[{id}]}});
  t.mock.method(window.mygo,'call',async(method,...args)=>{
    if (method==='Terminal.ChannelList') return [{id:22,kind:'rtt',address:'localhost:22'}];
    if (method==='Terminal.PollChannels') return {id:22,primary:pane(99),secondary:pane(observed)};
    calls.push([method,...args]);
    if (method==='Terminal.ChannelTriggerMark') return 3;
    if (method==='Terminal.TriggerTimeline') return {id:51,tabs:[{id:22,kind:'rtt',address:'localhost:22'}],sample:{Channels:[{},{}],Order:null},
      trigger:{channel:22,rule:'HardFault',line:{id:8,trigger:4,hex:'ff',text:'old'},at:'',inTail:false}};
    if (method!=='Terminal.ReleaseTimeline') throw Error(method);
  });
  await $('openChannels').click();
  try {
    await nextTurn();
    await $('armExtra').click();
    await refresh();
    assert.equal(calls.length,1);
    assert.equal($('removeChannel').disabled,true);
    await $('cancelArm').click();
    observed=4;
    await refresh();
    assert.equal(calls.length,1);
    await $('armExtra').click();
    observed=6;
    await refresh();
    await refresh();
    assert.deepEqual(calls,[['Terminal.ChannelTriggerMark',22],['Terminal.ChannelTriggerMark',22],['Terminal.TriggerTimeline',22,4]]);
    assert.match($('timelineTrigger').textContent,/#22.*HardFault.*未知.*窗口外/s);
    assert.equal($('timelineDialog').open,true);
  } finally { $('timelineDialog').close(); $('channelDialog').close(); }
});

test('joint capture closes safely during mark or freeze and reports canceled waits persistently', async t => {
  const mark=Promise.withResolvers(), freeze=Promise.withResolvers(), released=[];
  let refresh, marks=0, failed=false;
  t.mock.method(globalThis,'setTimeout',fn=>{refresh=fn;});
  t.mock.method(window.mygo,'call',async(method,id)=>{
    if (method==='Terminal.ChannelList') return [{id:22,kind:'rtt',address:'localhost:22'}];
    if (method==='Terminal.PollChannels') {
      if (failed) throw Error('lost');
      return {id,primary:{status:{},frame:{version:1,stats:{rx:1},captures:[{id:1}]}},secondary:{status:{}}};
    }
    if (method==='Terminal.ChannelTriggerMark') return ++marks===1 ? mark.promise : 0;
    if (method==='Terminal.TriggerTimeline') return freeze.promise;
    if (method==='Terminal.ReleaseTimeline') released.push(id);
  });
  await $('openChannels').click();
  const start=$('armMain').click();
  $('channelDialog').close();
  mark.resolve(0);
  await start;
  assert.equal($('openChannels').disabled,false);
  await $('openChannels').click();
  try {
    await nextTurn();
    await $('armMain').click();
    failed=true;
    await refresh();
    failed=false;
    await refresh();
    assert.match($('channelActionError').textContent,/已取消/);
    await $('armMain').click();
    const pending=refresh();
    await nextTurn();
    $('channelDialog').close();
    freeze.resolve({id:83});
    await pending;
    assert.deepEqual(released,[83]);
    assert.ok(!$('timelineDialog').open);
  } finally { $('channelDialog').close(); }
});

test('offline field plots show values, threshold and fault marks without inventing host times', async t => {
  const file=capture(64,2,3);
  file.lines.forEach((line,i)=>{line.text='temp='+i;line.time='legacy';});
  file.lines[2].gap=7;
  t.mock.method(window.mygo,'call',async method=>{
    assert.equal(method,'Terminal.OpenSnapshot');
    return file;
  });
  await $('openSnapshot').click();
  try {
    await $('offlinePlot').click();
    assert.ok($('plotDialog').open);
    assert.equal($('plotField').value,'temp');
    assert.equal($('plotCursor').max,'5');
    assert.match($('plotFaults').d,/M/);
    assert.equal($('plotTrace').d.match(/M/g).length,2);
    $('plotThreshold').value='4';
    $('plotUnit').value='°C';
    await $('plotApply').click();
    assert.match($('plotLimit').d,/M/);
    assert.match($('plotReading').textContent,/5 °C.*主机时间未知/);
    $('plotCursor').value='0';
    await $('plotCursor').events.input();
    assert.match($('plotReading').textContent,/0 °C/);
    $('plotThreshold').value='NaN';
    await $('plotApply').click();
    assert.match($('plotStatus').textContent,/阈值/);
    assert.equal($('plotTrace').d,'');
  } finally { $('plotDialog').close(); $('offlineDialog').close(); }
  assert.equal($('plotReading').textContent,'');
});

test('offline plots skip page-leading continuations, including a missing trigger prefix', async t => {
  const file=capture(18,310,0);
  file.lines.forEach((line,i)=>{line.text='v='+i;});
  file.lines[300].continued=true;
  file.lines[301].text='invalid=88';
  file.lines[0].text='cut=13';
  file.metadata={trigger_prefix_missing:'true'};
  t.mock.method(window.mygo,'call',async method=>{
    assert.equal(method,'Terminal.OpenSnapshot');
    return file;
  });
  await $('openSnapshot').click();
  try {
    await $('offlinePlot').click();
    assert.equal($('plotField').value,'v');
    $('plotDialog').close();
    await $('offlineNext').click();
    await $('offlinePlot').click();
    assert.equal($('plotField').value,'v');
    assert.equal($('plotCursor').max,'8');
    $('plotField').value='invalid';
    await $('plotApply').click();
    assert.equal($('plotTrace').d,'');
  } finally { $('plotDialog').close(); $('offlineDialog').close(); }
});

test('offline plots attribute a host clock only to a live trigger and never to imported data', async t => {
  const file=capture(12,1,0);
  file.triggeredAt='2026-12-19T10:11:12.123456789Z';
  file.metadata={transport:'tcp-client'};
  for (const line of file.lines) line.text='temp=12';
  t.mock.method(window.mygo,'call',async()=>file);
  for (const imported of [false,true]) {
    if (imported) file.metadata.imported_at='later';
    await $('openSnapshot').click();
    try {
      await $('offlinePlot').click();
      assert.match($('plotReading').textContent,/时间未知/);
      $('plotCursor').value='0';
      await $('plotCursor').events.input();
      assert.equal($('plotReading').textContent.includes(file.triggeredAt),!imported);
      $('plotTime').value='10:11:12.123';
      await $('plotFind').click();
      assert.match($('plotMatches').textContent,imported ? /未找到/ : /1 \/ 1/);
    } finally { $('plotDialog').close(); $('offlineDialog').close(); }
  }
});

test('filtering a held graph preserves original readings, elapsed positions and jump targets', async () => {
  const {openLivePlot} = await import('../frontend/plot.js');
  const rows = ['15:05:18.544','15:05:19.044','15:05:20.544'].map((time,i)=>({
    id:i+1,time,hasDelta:i>0,text:'temp1='+[20,24,28][i]+'°C',trigger:i===1 ? 2 : 0,
  }));
  let located;
  openLivePlot(()=>rows, async row=>()=>{located=row;});
  try {
    const labels = $('plotLabels').children.map(el=>el.textContent);
    assert.ok(labels.includes('20') && labels.includes('28') && labels.includes('15:05:19.000'));
    assert.equal($('plotAxis').textContent,'主机接收时间');
    const original = $('plotTrace').d;
    $('plotCursor').value='1';
    await $('plotCursor').events.input();
    const x = $('plotPoint').cx;
    assert.ok($('plotFaults').d.startsWith('M'+x+' '));
    $('plotFilter').value='mean';
    await $('plotFilter').events.change();
    assert.equal($('plotRaw').d,original);
    assert.notEqual($('plotTrace').d,original);
    assert.equal($('plotPoint').cx,x);
    assert.match($('plotReading').textContent,/行 2 .*temp1 = 24 °C .*滤波 22 °C .*15:05:19.044/);
    $('plotShowRaw').checked=false;
    await $('plotShowRaw').events.change();
    assert.equal($('plotRaw').d,'');
    assert.equal($('plotCursor').value,'1');
    $('plotWindow').value='1';
    await $('plotWindow').events.input();
    assert.match($('plotStatus').textContent,/滤波窗口/);
    assert.equal($('plotTrace').d,'');
    assert.equal($('plotJump').disabled,true);
    $('plotWindow').value='2';
    await $('plotWindow').events.input();
    $('plotTime').value='15:05:19.044';
    await $('plotFind').click();
    await $('plotJump').click();
    assert.equal(located,rows[1]);
    assert.equal(located.text,'temp1=24°C');
  } finally { $('plotDialog').close(); }
});

test('switching interpolation changes only the main path, with or without a filter', async () => {
  const {openLivePlot} = await import('../frontend/plot.js');
  const rows = ['00.000','00.150','00.260','00.260','00.500','00.650'].map((s,i)=>({
    id:i+1, time:'15:05:'+s, hasDelta:i>0, text:'temp1='+(i<2?'18.0':'17.9')+'°C',
    trigger:i===2?1:0, gap:i===4?10:0,
  }));
  let located;
  openLivePlot(()=>rows, async row=>()=>{located=row;});
  const change = async name => {
    $('plotInterpolation').value=name;
    await $('plotInterpolation').events.change();
  };
  const snapshot = () => [
    $('plotCursor').value, $('plotPoint').cx, $('plotPoint').cy, $('plotReading').textContent,
    $('plotMatches').textContent, $('plotRaw').d, $('plotHere').d, $('plotFaults').d, $('plotLimit').d,
  ];
  try {
    assert.equal($('plotInterpolation').value,'linear');
    $('plotThreshold').value='17.95';
    await $('plotApply').click();
    $('plotTime').value='15:05:00.260';
    await $('plotFind').click();
    assert.match($('plotMatches').textContent,/1 \/ 2/);
    assert.match($('plotAxis').textContent,/同毫秒/);
    const raw = $('plotTrace').d, before = snapshot();
    await change('monotone');
    assert.deepEqual(snapshot(),before);
    assert.equal($('plotTrace').d.replace(/[^MCL]/g,''),'MCCCMC');
    assert.equal($('plotRaw').d,'');
    $('plotFilter').value='cascade';
    await $('plotFilter').events.change();
    assert.equal($('plotAlphaField').hidden,false);
    assert.equal($('plotInterpolation').value,'monotone');
    assert.match($('plotReading').textContent,/行 3 .*17.9 °C .*滤波 17.996 °C/);
    assert.equal($('plotTrace').d.replace(/[^MCL]/g,''),'MCCCMC');
    assert.equal($('plotRaw').d,raw);
    const filtered = snapshot();
    await change('linear');
    assert.equal($('plotTrace').d.replace(/[^MCL]/g,''),'MLLLML');
    assert.deepEqual(snapshot(),filtered);
    await $('plotJump').click();
    assert.equal(located,rows[2]);
  } finally { $('plotDialog').close(); }
});

test('selecting changes keeps cursor, times, raw overlay, fault markers and source rows intact', async () => {
  const {openLivePlot} = await import('../frontend/plot.js');
  const rows = [18,18,18,18,17.9,17.9,17.8].map((value,i)=>({
    id:i+1, time:'15:05:0'+(i+1)+'.000', hasDelta:i>0, text:'temp1='+value+'°C', trigger:i===2?1:0,
  }));
  let located;
  openLivePlot(()=>rows,async row=>()=>{located=row;});
  const connect = async mode=>{
    $('plotConnection').value=mode;
    await $('plotConnection').events.change();
  };
  const snapshot = ()=>[$('plotCursor').value,$('plotCursor').max,$('plotPoint').cx,$('plotPoint').cy,
    $('plotReading').textContent,$('plotMatches').textContent,$('plotRaw').d,$('plotHere').d,$('plotFaults').d];
  try {
    assert.equal($('plotConnection').value,'samples');
    const raw = $('plotTrace').d;
    const samples = raw.match(/[ML][^ML]+/g);
    assert.equal(samples.length,7);
    $('plotTime').value='15:05:03';
    await $('plotFind').click();
    assert.match($('plotReading').textContent,/行 3 .*18 °C/);
    const original = snapshot();
    await connect('changes');
    assert.match($('plotKey').textContent,/变化趋势/);
    assert.equal($('plotTrace').d,samples[0]+samples[4]+samples[6]);
    assert.deepEqual(snapshot(),original);
    $('plotFilter').value='ema';
    await $('plotFilter').events.change();
    assert.equal($('plotRaw').d,raw);
    const filtered = snapshot();
    const trend = $('plotTrace').d;
    await connect('samples');
    const all = $('plotTrace').d.match(/[ML][^ML]+/g);
    assert.equal(trend,all[0]+all[4]+all[6]);
    assert.deepEqual(snapshot(),filtered);
    $('plotInterpolation').value='monotone';
    await $('plotInterpolation').events.change();
    await connect('changes');
    assert.equal($('plotTrace').d.replace(/[^MCL]/g,''),'MCC');
    assert.deepEqual(snapshot(),filtered);
    await $('plotJump').click();
    assert.equal(located,rows[2]);
  } finally { $('plotDialog').close(); }
});

test('a burst within one millisecond separates every reading and retains exact time search', async () => {
  const {openPlot} = await import('../frontend/plot.js');
  const lines = ['temp=18','temp=17.9','other=2','temp=17.8','temp=17.7'].map((text,i)=>({id:10+i,text}));
  const clocks = ['01:00:00','01:00:01.001','01:00:01.001','01:00:01.001','01:00:03'];
  openPlot([{name:'burst',lines,clocks}]);
  try {
    assert.match($('plotAxis').textContent,/同毫秒/);
    const xs = [...$('plotTrace').d.matchAll(/[ML]([0-9.]+)/g)].map(m=>m[1]);
    assert.equal(new Set(xs).size,4);
    $('plotTime').value=clocks[1];
    for (const [i,id] of [[1,11],[2,13]]) {
      await $('plotFind').click();
      assert.equal($('plotPoint').cx,xs[i]);
      assert.match($('plotReading').textContent,new RegExp('行 '+id+' .*01:00:01.001'));
    }
  } finally { $('plotDialog').close(); }
});

test('the scale includes Butterworth overshoot and the displayed Gaussian delay follows sigma', async () => {
  const {openPlot} = await import('../frontend/plot.js');
  const lines=Array.from({length:50},(_,i)=>({id:i+1,text:'temp1='+(i<8?18:17.9)}));
  openPlot([{name:'step',lines}]);
  try {
    $('plotFilter').value='butterworth';
    await $('plotFilter').events.change();
    assert.equal($('plotCutoffField').hidden,false);
    assert.equal($('plotCutoff').value,'5');
    assert.match($('plotKey').textContent,/过冲/);
    const ys = id => $(id).d.split(/[ML]/).slice(1).map(pair=>Number(pair.split(' ')[1]));
    const peak = Math.max(...ys('plotTrace'));
    const bottom = Number($('plotTicks').d.match(/V([\d.]+)H/)[1]);
    assert.ok(peak>Math.max(...ys('plotRaw')) && peak<=bottom);
    $('plotCutoff').value='50';
    await $('plotCutoff').events.input();
    assert.match($('plotStatus').textContent,/截止/);
    assert.equal($('plotTrace').d,'');
    $('plotFilter').value='gaussian';
    await $('plotFilter').events.change();
    assert.equal($('plotCutoffField').hidden,true);
    assert.equal($('plotSigmaField').hidden,false);
    assert.match($('plotKey').textContent,/延迟 9 点/);
    $('plotSigma').value='1.2';
    await $('plotSigma').events.input();
    assert.match($('plotKey').textContent,/延迟 4 点/);
    $('plotSigma').value='';
    await $('plotSigma').events.input();
    assert.equal($('plotRaw').d,'');
    assert.match($('plotStatus').textContent,/σ/);
  } finally { $('plotDialog').close(); }
});

test('a lane change discards pending field edits, and unrelated rows cannot collapse a single packet', async () => {
  const {openPlot} = await import('../frontend/plot.js');
  const lines=['temp1=20','temp1=22','temp1=24','unrelated'].map((text,i)=>({id:i+1,text}));
  const clocks=['15:00:00','15:00:00','15:00:00','15:00:01'];
  openPlot([{name:'A',lines,clocks},{name:'B',lines,clocks}]);
  try {
    assert.match($('plotAxis').textContent,/原始行号/);
    const xs = [...$('plotTrace').d.matchAll(/[ML]([0-9.]+)/g)].map(m=>m[1]);
    assert.equal(new Set(xs).size,3);
    $('plotField').value='pending';
    await $('plotField').events.input();
    $('plotLane').value='1';
    await $('plotLane').events.change();
    $('plotFilter').value='mean';
    await $('plotFilter').events.change();
    assert.match($('plotReading').textContent,/temp1 = 24 .*滤波 22/);
    assert.equal($('plotRawLegend').hidden,false);
  } finally { $('plotDialog').close(); }
});

test('400 consecutive temperature rows retain 399 samples when only the leading row is uncertain', async () => {
  const {openLivePlot} = await import('../frontend/plot.js');
  const rows = Array.from({length:400},(_,i)=>({
    id:6370+i,text:'temp1='+(20.3+Math.floor(77*i/399)/10).toFixed(1),time:'15:11:59.225',hasDelta:i>0,
  }));
  openLivePlot(()=>rows);
  try {
    assert.equal($('plotFilter').value,'none');
    assert.equal($('plotRaw').d,'');
    assert.match($('plotStatus').textContent,/399 个样本 \/ 400 行/);
    assert.match($('plotAxis').textContent,/原始行号/);
    assert.match($('plotReading').textContent,/行 6769 .*temp1 = 28 /);
    assert.equal($('plotTrace').d.match(/L/g).length,398);
  } finally { $('plotDialog').close(); }
});

test('primary field plot follows published rows without polling or mutating main controls', async t => {
  resume();
  const requests = [];
  t.mock.method(window.mygo, 'call', (method, ...args) => { requests.push([method,...args]); });
  t.mock.timers.enable({apis:['setTimeout']});
  const frame = (first, epoch = 1) => ({
    stats: { rx: 72, tx: 0, memory: 72, lines: 3, evicted: 0, droppedBytes: 0 },
    version:first, lastId:first+2, firstId:first, epoch, partial:'temp=99', partialHex:'ff',
    lines:Array.from({length:3},(_,k)=>({id:first+k,text:'temp='+(first+k),time:'01:02:03.123',hasDelta:k>0,deltaMs:2,hex:'ff'})),
  });
  updateFrame(frame(1),pollRequest());
  const before = pollRequest();
  await $('livePlot').click();
  try {
    assert.ok($('plotDialog').open);
    assert.deepEqual(pollRequest(),before);
    assert.match($('plotReading').textContent,/temp = 3\b/);
    for (let i=4; i<=90; i++) updateFrame(frame(i), pollRequest());
    t.mock.timers.tick(1000);
    assert.match($('plotReading').textContent,/temp = 92\b/);
    await $('plotHold').click();
    updateFrame(frame(100,2),pollRequest());
    t.mock.timers.tick(1000);
    assert.match($('plotReading').textContent,/temp = 92\b/);
    await $('plotHold').click();
    t.mock.timers.tick(1000);
    assert.match($('plotReading').textContent,/temp = 102\b/);
    updateFrame(frame(105,2),pollRequest());
  } finally { $('plotDialog').close(); }
  t.mock.timers.tick(2000);
  assert.equal($('plotReading').textContent,'');
  assert.deepEqual(requests,[]);
});

test('live choices follow incoming fields, retaining edits and breaking unknown intervals', async t => {
  resume();
  t.mock.timers.enable({apis:['setTimeout']});
  const emit = (version, suffix) => updateFrame({
    version, epoch:1, lastId:3, partial:'', partialHex:'',
    stats:{rx:20,tx:0,memory:20,lines:3,evicted:0,droppedBytes:0},
    lines:[1,2,3].map(id=>({id,text:'temp='+id+suffix,hex:'ff',time:'09:00:00.000',hasDelta:id===2})),
  },pollRequest());
  emit(1,'');
  await $('livePlot').click();
  try {
    assert.equal($('plotTrace').d.match(/M/g).length,2);
    $('plotThreshold').value='5';
    await $('plotThreshold').events.input();
    emit(2,' rpm=33');
    t.mock.timers.tick(500);
    assert.equal($('plotReading').textContent,'');
    await $('plotApply').click();
    assert.equal($('plotChoices').childElementCount,2);
    emit(3,Array.from({length:100},(_,i)=>' v'+i+'=2').join(''));
    t.mock.timers.tick(500);
    assert.equal($('plotChoices').childElementCount,64);
    assert.equal($('plotThreshold').value,'5');
    assert.equal($('plotField').value,'temp');
    await $('pause').click();
    t.mock.timers.tick(500);
    assert.equal($('plotReading').textContent,'');
  } finally { $('plotDialog').close(); resume(); }
});

test('locate live sample requires the exact bytes, no stale dialog or view replacement', async t => {
  resume();
  const original={id:2,text:'rpm=15',hex:'72706d3d31350a'};
  const frame={version:77,lastId:2,epoch:1,lines:[{id:1,text:'rpm=3',hex:'33'},original],
    stats:{rx:12,tx:0,memory:12,lines:2,evicted:0,droppedBytes:0},partial:'',partialHex:''};
  const late=Promise.withResolvers(), reopened=Promise.withResolvers();
  let count=0;
  const page={lines:[original],offset:0,count:1,scanned:2};
  t.mock.method(window.mygo,'call',async(method, query)=>{
    assert.equal(method,'Terminal.Search');
    assert.deepEqual(query,{around:2});
    count++;
    if (count===1) return {...page,lines:[{...original,hex:'00'}]};
    if (count===2) return late.promise;
    if (count===3) return reopened.promise;
    return page;
  });
  updateFrame(frame,pollRequest());
  await $('livePlot').click();
  try {
    await $('plotJump').click();
    assert.equal($('plotDialog').open,true);
    assert.equal(pollRequest().args[3],false);
    assert.match($('plotStatus').textContent,/移出|变化/);
    const waiting=$('plotJump').click();
    $('plotTime').value='12:13:14';
    await $('plotTime').events.input();
    late.resolve(page);
    await waiting;
    assert.equal($('plotDialog').open,true);
    assert.equal(pollRequest().args[3],false);
    assert.equal($('plotJump').disabled,true);
    await $('plotCursor').events.input();
    const stale=$('plotJump').click();
    $('plotDialog').close();
    await $('livePlot').click();
    reopened.resolve(page);
    await stale;
    assert.equal(pollRequest().args[3],false);
    assert.equal($('plotDialog').open,true);
    await $('plotJump').click();
    assert.equal(count,4);
    assert.equal($('plotDialog').open,false);
    assert.equal(pollRequest().args[3],true);
    assert.equal($('rows').firstChild.dataset.line,2);
  } finally { $('plotDialog').close(); resume(); }
});

test('offline sample location stays on the imported page and never queries the primary', async t => {
  const file=capture(7,3,0), calls=[];
  file.lines.forEach((l,i)=>{l.text='speed='+i;});
  t.mock.method(window.mygo,'call',async method=>{calls.push(method);return file;});
  await $('openSnapshot').click();
  try {
    await $('offlinePlot').click();
    $('plotCursor').value='1';
    await $('plotCursor').events.input();
    await $('plotJump').click();
    assert.equal($('plotDialog').open,false);
    assert.equal($('offlineRows').children[1].getAttribute('aria-current'),'true');
    assert.deepEqual(calls,['Terminal.OpenSnapshot']);
  } finally { $('plotDialog').close(); $('offlineDialog').close(); }
});

test('jump to an untimed frozen sample never selects the same ID in another channel', async t => {
  const tabs=[{id:19,kind:'tcp',address:'localhost:42'}],pane={status:{}};
  const Channels=[1,2].map(v=>({Lines:[{id:1,text:'rpm='+v,hex:'0'+v}],
    Received:[v===1?'2026-12-19T00:00:00Z':'0001-01-01T00:00:00Z']}));
  const calls=[];
  t.mock.method(window.mygo,'call',async method=>{
    calls.push(method);
    if(method==='Terminal.ChannelList') return tabs;
    if(method==='Terminal.PollChannels') return {id:19,primary:pane,secondary:pane};
    if(method==='Terminal.ChannelTimeline') return {tabs,sample:{Channels,Order:[{Channel:0,Row:0}]}};
  });
  await $('openChannels').click();
  try {
    await $('freezeChannels').click();
    if ($('timelineHex').getAttribute('aria-pressed')==='true') await $('timelineHex').click();
    await $('timelinePlot').click();
    $('plotLane').value='1';
    await $('plotLane').events.change();
    await $('plotJump').click();
    assert.match($('timelineRows').children[1].textContent,/#19.*行 1.*未知.*rpm=2/);
    assert.ok(!calls.includes('Terminal.Search'));
  } finally { $('timelineDialog').close(); $('channelDialog').close(); }
});

test('a profile restores interpolation independently and saves only the chosen filter parameters', async t => {
  const ui=await import('../frontend/ui.js');
  const {openLivePlot}=await import('../frontend/plot.js');
  const {selectSendProfile}=await import('../frontend/send.js');
  const original=ui.prefs.profiles;
  ui.prefs.profiles=[{name:'scope',config:{kind:'tcp-client',address:'localhost:3'}}];
  const rows=[{id:1,text:'temp=25'},{id:2,text:'temp=24'}];
  let writes=0;
  t.mock.method(window.mygo,'call',async method=>{
    assert.equal(method,'Terminal.SaveSettings');
    return ++writes;
  });
  try {
    selectSendProfile('scope');
    openLivePlot(()=>rows);
    $('plotInterpolation').value='monotone';
    await $('plotInterpolation').events.change();
    $('plotConnection').value='changes';
    await $('plotConnection').events.change();
    for (const [kind,prop,value] of [
      ['none'],['cascade','alpha',0.35],['butterworth','cutoff',7.5],['gaussian','sigma',3.5],['none'],
    ]) {
      $('plotFilter').value=kind;
      await $('plotFilter').events.change();
      const expected={field:'temp',unit:'',threshold:'',interpolation:'monotone',changesOnly:true};
      if (prop) {
        const id='plot'+prop[0].toUpperCase()+prop.slice(1);
        $(id).value=String(value);
        await $(id).events.input();
        expected.filter={kind,[prop]:value};
      }
      await $('savePlot').click();
      assert.deepEqual(ui.prefs.profiles[0].plot,expected);
      $('plotDialog').close();
      openLivePlot(()=>rows);
      assert.equal($('plotInterpolation').value,'monotone');
      assert.equal($('plotConnection').value,'changes');
      assert.equal($('plotFilter').value,kind);
      if (prop) assert.equal($('plot'+prop[0].toUpperCase()+prop.slice(1)).value,String(value));
    }
    $('plotInterpolation').value='linear';
    await $('plotInterpolation').events.change();
    $('plotConnection').value='samples';
    await $('plotConnection').events.change();
    await $('savePlot').click();
    assert.equal(ui.prefs.profiles[0].plot.changesOnly,undefined);
    assert.equal(ui.prefs.profiles[0].plot.interpolation,undefined);
    assert.equal(writes,6);
  } finally {
    $('plotDialog').close();
    selectSendProfile('');
    ui.prefs.profiles=original;
  }
});

test('profile plots persist only by choice and reject stale profile targets',async t=>{
 const ui=await import('../frontend/ui.js');
 const {selectSendProfile}=await import('../frontend/send.js');
 t.mock.timers.enable({apis:['setTimeout']});
 const a={name:'dev',config:{kind:'tcp-client',address:'localhost:1'},commands:[{data:'ok'}]};
 const b={name:'board',config:{kind:'tcp-client',address:'localhost:2'}};
 const writes=[];
 ui.prefs.profiles=[a,b];
 t.mock.method(window.mygo,'call',async(method,data)=>{assert.equal(method,'Terminal.SaveSettings');writes.push(data);return 3;});
 resume();
 updateFrame({version:15,epoch:1,lines:[{id:1,text:'temp=25 humidity=33',hex:'ff'}],lastId:1,
  partial:'',partialHex:'',stats:{rx:1,tx:0,memory:1,lines:1,evicted:0,droppedBytes:0}},pollRequest());
 try{
  selectSendProfile('dev');
  await $('livePlot').click();
  $('plotField').value='humidity';
  $('plotUnit').value='%';
  $('plotThreshold').value='65';
  await $('plotApply').click();
  assert.equal(writes.length,0);
  await $('savePlot').click();
  assert.equal(writes.length,1);
  assert.deepEqual(ui.prefs.profiles[0].plot,{field:'humidity',unit:'%',threshold:'65'});
  assert.deepEqual(ui.prefs.profiles[0].commands,a.commands);
  assert.equal(ui.prefs.profiles[1].plot,undefined);
  $('plotDialog').close();
  await $('livePlot').click();
  assert.equal($('plotField').value,'humidity');
  assert.equal($('plotUnit').value,'%');
  assert.equal($('plotThreshold').value,'65');
  $('plotFilter').value='ema';
  await $('plotFilter').events.change();
  $('plotAlpha').value='0.4';
  await $('plotAlpha').events.input();
  $('plotShowRaw').checked=false;
  await $('plotShowRaw').events.change();
  $('plotSuffix').checked=true;
  await $('plotSuffix').events.input();
  await $('savePlot').click();
  assert.equal(ui.prefs.profiles[0].plot.suffix,true);
  assert.deepEqual(ui.prefs.profiles[0].plot.filter,{kind:'ema',alpha:0.4,hideRaw:true});
  $('plotDialog').close();
  await $('livePlot').click();
  assert.equal($('plotFilter').value,'ema');
  assert.equal($('plotAlpha').value,'0.4');
  assert.equal($('plotAlphaField').hidden,false);
  assert.equal($('plotShowRaw').checked,false);
  assert.equal($('plotSuffix').checked,true);
  assert.equal($('plotCursor').disabled,true);
  selectSendProfile('board');
  await $('savePlot').click();
  assert.equal(writes.length,2);
  resume();
  updateFrame({version:16,epoch:2,lines:[{id:1,text:'temp=42 humidity=12',hex:'ab'}],lastId:1,
    partial:'',partialHex:'',stats:{rx:2,tx:0,memory:2,lines:1,evicted:0,droppedBytes:0}},pollRequest());
  t.mock.timers.tick(500);
  assert.equal($('plotDialog').open,false);
  assert.equal($('plotReading').textContent,'');
  await $('livePlot').click();
  assert.equal($('plotField').value,'temp');
  assert.equal($('plotUnit').value,'');
  $('plotDialog').close();
  selectSendProfile('dev');
  await $('livePlot').click();
  await $('forgetPlot').click();
  assert.equal(ui.prefs.profiles[0].plot,undefined);
  assert.equal(writes.length,3);
 }finally{$('plotDialog').close(); selectSendProfile('');ui.prefs.profiles=[];}
});

test('selected field plots the paused page without resuming or reaching another source', async t=>{
  const calls=[];
  t.mock.method(window.mygo,'call',async method=>{calls.push(method);});
  resume();
  const lines=[1,2,3].map(id=>({id,text:'rpm=11 temp='+id,hex:'ff'}));
  updateFrame({version:88,epoch:1,lines,lastId:3,partial:'',partialHex:'',
    stats:{rx:12,tx:0,memory:12,lines:3,evicted:0,droppedBytes:0}},pollRequest());
  await $('pause').click();
  const before=pollRequest();
  try {
    await $('livePlot').click();
    assert.equal($('plotDialog').open,true);
    assert.equal($('plotProfile').hidden,true);
    assert.equal($('plotHold').hidden,true);
    assert.equal($('plotField').value,'rpm');
    $('plotCursor').value='0';
    await $('plotCursor').events.input();
    await $('plotJump').click();
    assert.equal($('plotDialog').open,false);
    assert.deepEqual(before,pollRequest());
    await $('livePlot').click();
    resume();
    await $('plotJump').click();
    assert.equal($('plotDialog').open,true);
    assert.match($('plotStatus').textContent,/变化/);
    assert.deepEqual(calls,[]);
  } finally { $('plotDialog').close(); resume(); }
});

test('filtered plot excludes continuations even when the previous fragment is hidden',async t=>{
  const result={lines:[1,3,5].map(id=>({id,text:'temp='+id,hex:'ff'})),fragmentIds:[3],offset:0,scanned:5,count:3};
  t.mock.method(window.mygo,'call',async method=>method === 'Terminal.PermitView' || result);
  await applyView({search:{text:'temp'}}, 1);
  try{
    await $('livePlot').click();
    assert.equal($('plotCursor').max,'1');
    assert.equal($('plotTrace').d.match(/M/g).length,2);
    assert.match($('plotReading').textContent,/temp = 5/);
  }finally{$('plotDialog').close();resume();}
});

test('offline joint evidence has no live export, release or channel actions', async t=>{
 const calls=[], pending=Promise.withResolvers();
 const data={id:7,trigger:{rule:'safe\u202e\nheader',line:{trigger:1,id:1}},tabs:[{id:5,kind:'tcp',address:'localhost:1'}],sample:{Channels:[{},{}],Order:null}};
 t.mock.method(window.mygo,'call',async(method,...args)=>{
  calls.push([method,...args]);
  if(method==='Terminal.ChannelList')return [];
  if(method==='Terminal.PollChannels')return {id:0,primary:{status:{}}};
  if(method==='Terminal.OpenTimeline')return pending.promise;
  throw Error(method);
 });
 await $('openChannels').click();
 try{
  const first=$('openTimeline').click();
  $('openTimeline').click();
  pending.resolve(data);
  await first;
  assert.equal($('timelineDialog').open,true);
  assert.match($('timelineHeading').textContent,/离线/);
  assert.match($('timelineTrigger').textContent,/safe··header/);
  assert.equal($('timelineExport').disabled,true);
  $('timelineDialog').close();
  assert.deepEqual(calls.filter(([m])=>m!=='Terminal.PollChannels'),[['Terminal.ChannelList'],['Terminal.OpenTimeline']]);
 }finally{$('channelDialog').close();}
});

test('time search holds live samples, cycles ties in row order and never substitutes an untimed sample', async t => {
  resume();
  t.mock.timers.enable({apis:['setTimeout']});
  const requests = [];
  t.mock.method(window.mygo,'call', m => requests.push(m));
  const lines=['13:05:01.100','','13:05:01.100','13:05:01.101'].map((time,i)=>({id:i+1,time,text:'v='+i,hex:'ff'}));
  updateFrame({version:941,lastId:4,firstId:1,epoch:941,partial:'',partialHex:'',lines,
    stats:{rx:4,tx:0,memory:80,lines:4,evicted:0,droppedBytes:0}},pollRequest());
  await $('livePlot').click();
  try {
    $('plotTime').value='13:05:01.100';
    for (const [i,row] of [[1,1],[2,3],[1,1]]) {
      await $('plotFind').click();
      assert.match($('plotReading').textContent,new RegExp('行 '+row+' '));
      assert.ok($('plotMatches').textContent.includes(i+' / 2'));
      assert.equal($('plotHold').textContent,'继续跟随');
    }
    for (const [q,err] of [['13:05:01.1',/格式/],['12:34:56',/未找到/]]) {
      $('plotTime').value=q;
      await $('plotFind').click();
      assert.match($('plotMatches').textContent,err);
      assert.equal($('plotJump').disabled,true);
    }
    $('plotTime').value='13:05:01';
    await $('plotTime').events.keydown({key:'Enter',preventDefault(){}});
    assert.match($('plotMatches').textContent,/1 \/ 3/);
    assert.equal($('plotJump').disabled,false);
    await $('plotHold').click();
    assert.equal($('plotMatches').textContent,'');
  } finally { $('plotDialog').close(); }
  assert.equal($('plotTime').value,'');
  assert.deepEqual(requests,[]);
});

test('closing the secondary sender clears drafts and consumes previews before a delayed toggle', async t => {
  const slow = Promise.withResolvers(), sent = [], ack = Promise.withResolvers();
  let delayed = false;
  t.mock.method(window.mygo, 'call', async (method, id) => {
    if (method === 'Terminal.ChannelList') return [{id:27,kind:'tcp',address:'localhost:27'}];
    if (method === 'Terminal.PollChannels') return {id,primary:{status:{}},secondary:{status:{state:'CONNECTED'}, connectionId:4}};
    if (method === 'Terminal.PreviewSend') return delayed ? slow.promise : {bytes:1,hex:'41'};
    if (method === 'Terminal.SendChannel') { sent.push(id); return ack.promise; }
    throw Error(method);
  });
  await $('openChannels').click();
  try {
    await nextTurn();
    const tx = $('extraTX'), input = $('extraInput');
    const draft = async () => {
      tx.open = true;
      input.value = 'A';
      await input.events.input();
      return $('extraPreview').click();
    };
    await draft();
    assert.equal($('extraSend').disabled, false);
    // Ordinary close, including programmatic changes.
    tx.open = false;
    await tx.events.toggle();
    assert.equal(input.value, '');
    assert.equal($('extraBytes').textContent, '');
    await draft();
    // Chromium coalesces toggle events on a quick close/reopen.
    const summary = $('extraTXSummary');
    summary.click();
    tx.open = false;
    summary.click();
    tx.open = true;
    await tx.events.toggle();
    await $('extraSend').click();
    assert.deepEqual(sent, []);
    assert.equal(input.value, '');
    delayed = true;
    const pending = draft();
    await nextTurn();
    tx.open = false;
    await tx.events.toggle();
    tx.open = true;
    slow.resolve({bytes:1,hex:'41'});
    await pending;
    assert.equal(input.value, '');
    assert.equal($('extraBytes').textContent, '');
    assert.equal($('extraSend').disabled, true);
    // Closing can't retract a write, but its acknowledgement must not
    // restore an old command label or re-enable confirmation.
    delayed = false;
    await draft();
    const write = $('extraSend').click();
    summary.click();
    tx.open = false;
    await tx.events.toggle();
    tx.open = true;
    ack.resolve();
    await write;
    assert.deepEqual(sent, [27]);
    assert.equal($('extraBytes').textContent, '');
    assert.equal($('extraSend').disabled, true);
  } finally { $('channelDialog').close(); }
});

test('secondary targets and commands cannot submit a silently clipped prefix', async t => {
  const seen = [];
  t.mock.method(window.mygo, 'call', async (method, ...args) => {
    if (method === 'Terminal.ChannelList') return [{id:38,kind:'tcp',address:'localhost:38'}];
    if (method === 'Terminal.PollChannels') return {id:args[0],primary:{status:{}},secondary:{status:{state:'CONNECTED'},connectionId:9}};
    seen.push([method, method === 'Terminal.AddChannel' ? args[1] : args[0]]);
    if (method === 'Terminal.PreviewSend') return {bytes:1,hex:'41'};
    if (method === 'Terminal.AddChannel') return 39;
    throw Error(method);
  });
  await $('openChannels').click();
  try {
    await nextTurn();
    $('extraTX').open = true;
    $('channelKind').value = 'tcp';
    const input = $('extraInput'), address = $('channelAddress');
    assert.equal(address.maxLength, 262);
    assert.equal(input.maxLength, 1026);
    const set = async (field, value) => {
      field.value = value;
      await field.events.input();
    };
    await set(input, 'A');
    await $('extraPreview').click();
    assert.equal($('extraSend').disabled, false);
    seen.length = 0;
    for (const value of ['X'.repeat(1025), 'A'.repeat(1024)+'😀']) {
      await set(input, value);
      assert.match($('channelActionError').textContent, /1024/);
      assert.equal(input.value, '');
      assert.equal($('extraSend').disabled, true);
      assert.equal($('extraPreview').disabled, true);
      await $('extraPreview').click();
      await $('extraSend').click();
    }
    await set(address, ' '.repeat(246)+'127.0.0.1:12345');
    assert.match($('channelActionError').textContent, /260/);
    assert.equal(address.value, '');
    await $('addChannel').click();
    assert.deepEqual(seen, []);
    for (const field of [address, input]) {
      for (const type of ['paste','beforeinput']) {
        await set(field, 'A');
        let blocked = false;
        const value = 'AT\r\nOK';
        await field.events[type]({preventDefault() { blocked = true; },
          ...(type === 'paste' ? {clipboardData:{getData: () => value}} : {data:value})});
        assert.equal(blocked, true);
        assert.equal(field.value, '');
        assert.match($('channelActionError').textContent, /换行/);
      }
    }
    const exact = 'A'.repeat(1022)+'😀';
    await set(input, exact);
    await $('extraPreview').click();
    await set(address, ' '.repeat(245)+'127.0.0.1:12345');
    await $('addChannel').click();
    assert.deepEqual(seen, [['Terminal.PreviewSend',exact],['Terminal.AddChannel','127.0.0.1:12345']]);
  } finally { $('channelDialog').close(); }
});

async function bookmarkPage(ids) {
  const { resetView } = await import('../frontend/terminal.js');
  resetView();
  updateFrame({
    stats: { rx: 0, tx: 0, memory: 0, lines: ids.length, evicted: 0, droppedBytes: 0 },
    version: 1, lastId: ids.at(-1), epoch: 5, partial: '', partialHex: '',
    lines: ids.map(id => ({ id, text: 'test', time: '', hex: '41' })),
  }, pollRequest());
  await $('bookmarks').click();
  return $('bookmarkLine');
}
const submitBookmark = () => $('bookmarkForm').events.submit({ preventDefault() {} });
for (const [type, raw] of [['paste', '1\n2'], ['drop', '1\r\n2'], ['beforeinput', '1\r2']]) {
  test('bookmark input refuses joined line numbers after ' + type, async () => {
    const field = await bookmarkPage([11, 12, 13]);
    field.value = '11';
    const transfer = { getData: () => raw };
    let blocked = false;
    await field.events[type]?.({ data: raw, dataTransfer: transfer, clipboardData: transfer,
      preventDefault() { blocked = true; } });
    if (!blocked) {
      field.value = raw.replace(/[\r\n]/g, '');
      await field.events.input?.({ inputType: 'insertText', data: field.value });
    }
    await field.events.blur?.();
    await submitBookmark();
    assert.equal($('bookmarkList').childElementCount, 0);
    assert.match($('bookmarkMessage').textContent, /换行/);
    field.value = '0012';
    await field.events.input({ inputType: 'insertText', data: '0012' });
    await submitBookmark();
    assert.equal($('bookmarkList').firstChild.firstChild.textContent, '第 12 行');
  });
}
test('bookmark input checks the original digits before conversion even without native validity', async () => {
  const field = await bookmarkPage([9, 10, 11]);
  for (const raw of ['9.99999999999999999', '10.0000000000000001', '1e1', '0xa', '+10', ' 10', '10 ', '0', '12']) {
    field.value = raw;
    await submitBookmark();
    assert.equal($('bookmarkList').childElementCount, 0, raw);
  }
  field.value = '0000000000000010';
  await submitBookmark();
  assert.equal($('bookmarkList').firstChild.firstChild.textContent, '第 10 行');
});
test('unsafe row numbers cannot be bookmarked by typing or Alt-click', async t => {
  t.mock.method(globalThis, 'setTimeout', () => 0);
  const field = await bookmarkPage([Number.MAX_SAFE_INTEGER, 2 ** 53]);
  field.value = '9007199254740993';
  await submitBookmark();
  assert.equal($('bookmarkList').childElementCount, 0);
  $('bookmarkDialog').close();
  function altClick(row) {
    let stopped = false;
    $('rows').captureEvents.click({
      altKey: true, target: { closest: selector => selector === '[data-line]' ? row : null },
      stopImmediatePropagation() { stopped = true; },
    });
    assert.equal(stopped, true);
  }
  altClick($('rows').children[0]);
  assert.equal($('bookmarkList').firstChild.firstChild.textContent, '第 9007199254740991 行');
  altClick($('rows').children[0]);
  assert.equal($('bookmarkList').childElementCount, 0);
  altClick($('rows').children[1]);
  assert.equal($('bookmarkList').childElementCount, 0);
  assert.match($('toast').textContent, /范围/);
  await $('bookmarks').click();
  field.value = String(Number.MAX_SAFE_INTEGER);
  await submitBookmark();
  assert.equal($('bookmarkList').firstChild.firstChild.textContent, '第 9007199254740991 行');
});

test('clipped bookmark suffix cannot leave a valid 16-digit prefix', async () => {
  const { readFileSync } = await import('node:fs');
  const html = readFileSync(new URL('../frontend/index.html', import.meta.url), 'utf8');
  const input = html.match(/<input[^>]*id="bookmarkLine"[^>]*>/)[0];
  assert.match(input, /inputmode="numeric"/);
  const cap = Number(input.match(/maxlength="(\d+)"/)[1]);
  const field = await bookmarkPage([Number.MAX_SAFE_INTEGER]);
  for (const suffix of ['0', '😀']) {
    field.value = (String(Number.MAX_SAFE_INTEGER) + suffix).slice(0, cap).replace(/[\ud800-\udbff]$/, '');
    await submitBookmark();
    assert.equal($('bookmarkList').childElementCount, 0);
  }
});

test('native drop continuation and stale composition cannot replace a reloaded bookmark anchor', async t => {
  const field = await bookmarkPage([12, 13]);
  await field.events.drop({ dataTransfer: { getData: () => '1\n2' }, cancelable: false, preventDefault() {} });
  await field.events.beforeinput({ inputType: 'insertFromDrop', data: '12', cancelable: false, preventDefault() {} });
  field.value = '12';
  await field.events.input({ inputType: 'insertFromDrop', data: '12' });
  await submitBookmark();
  assert.equal($('bookmarkList').childElementCount, 0);
  await field.events.compositionstart();
  $('bookmarkDialog').close();
  t.mock.method($('rows'), 'querySelector', selector => selector === '.anchor' ? $('rows').children[1] : null);
  await $('bookmarks').click();
  assert.equal(field.value, '13');
  assert.equal(field.validationMessage, '');
  await field.events.compositionend({ data: '12' });
  field.value = '12';
  await field.events.input({ inputType: 'insertFromComposition', data: '12' });
  await submitBookmark();
  assert.equal($('bookmarkList').childElementCount, 0);
  $('bookmarkDialog').close();
  await $('bookmarks').click();
  await submitBookmark();
  assert.equal($('bookmarkList').firstChild.firstChild.textContent, '第 13 行');
});

const deviceCapture = (id, transport = 'file', triggerDeviceId = '0123456789abcdef') =>
  ({ ...capture(id), metadata: { transport }, triggerDeviceId });
async function editExpected(raw, type = 'input') {
  const field = $('expectedDevice');
  const transfer = { getData: () => raw };
  let blocked = false;
  if (type !== 'input') await field.events[type]?.({
    data: raw, clipboardData: transfer, dataTransfer: transfer, preventDefault() { blocked = true; },
  });
  if (!blocked) {
    field.value = raw.replace(/[\r\n]/g, '');
    await field.events.input({ inputType: 'insertText', data: field.value });
  }
  await field.events.blur?.();
  return $('deviceComparison').textContent;
}
for (const [type, raw] of [['paste', '01234567\n89ABCDEF'], ['drop', '01234567\r\n89abcdef'], ['beforeinput', '01234567\r89abcde0']]) {
  test('a split DEVICE_ID cannot produce a comparison after ' + type, async () => {
    const a = deviceCapture(801);
    await publish(a);
    await select(a.id);
    calls.length = 0;
    assert.match(await editExpected(a.triggerDeviceId), /^与触发行一致/);
    assert.match(await editExpected(raw, type), /换行/);
    assert.equal($('expectedDevice').value, '');
    assert.match(await editExpected('0123456789ABCDEF'), /^与触发行一致.*未核验/);
    assert.deepEqual(calls, []);
  });
}

test('an edit while changing snapshots cannot become the next expected DEVICE_ID', async () => {
  const a = deviceCapture(802), b = deviceCapture(803, 'serial');
  await publish(a, b);
  await select(a.id);
  const slow = Promise.withResolvers();
  captures.set(b.id, slow.promise);
  const pending = select(b.id);
  assert.equal(await editExpected(b.triggerDeviceId), '');
  slow.resolve(b);
  await pending;
  assert.equal($('deviceComparison').textContent, '');
  assert.equal($('expectedDevice').value, '');
  assert.match(await editExpected(b.triggerDeviceId), /^与触发行一致/);
});

test('DEVICE_ID checks the confirmed IME replacement and accepts its matching final input', async () => {
  const a = deviceCapture(804);
  await publish(a);
  const field = $('expectedDevice'), result = $('deviceComparison');
  for (const data of ['', 'nothex', '01234567\n89abcdef', a.triggerDeviceId]) {
    await editExpected('');
    field.selectionStart = field.selectionEnd = 0;
    await field.events.compositionstart();
    field.value = a.triggerDeviceId;
    await field.events.input({ isComposing: true, inputType: 'insertCompositionText', data: field.value });
    assert.equal(result.textContent, '');
    await field.events.compositionend({ data });
    const valid = data === a.triggerDeviceId;
    assert.equal(result.textContent.startsWith('与触发行一致'), valid, data);
    field.value = a.triggerDeviceId;
    await field.events.input({ inputType: 'insertFromComposition', data: field.value });
    assert.equal(result.textContent.startsWith('与触发行一致'), valid, data);
  }
  field.selectionStart = 8;
  field.selectionEnd = 10;
  await field.events.compositionstart();
  await field.events.compositionend({ data: 'ff' });
  assert.equal(result.textContent, '');
  field.value = '01234567ffabcdef';
  await field.events.input({ inputType: 'insertFromComposition', data: 'ff' });
  assert.match(result.textContent, /^与触发行不一致/);
});

test('DEVICE_ID drops an old IME commit after a snapshot switch', async () => {
  const a = deviceCapture(805), b = deviceCapture(806);
  await publish(a, b);
  await select(a.id);
  const field = $('expectedDevice');
  await field.events.compositionstart();
  await select(b.id);
  await field.events.compositionend({ data: b.triggerDeviceId });
  field.value = b.triggerDeviceId;
  await field.events.input({ inputType: 'insertFromComposition', data: field.value });
  assert.doesNotMatch($('deviceComparison').textContent, /与触发行/);
  assert.match(await editExpected(b.triggerDeviceId), /^与触发行一致/);
});

test('an untyped trailing input cannot confirm a canceled DEVICE_ID composition', async () => {
  const a = deviceCapture(807);
  await publish(a);
  const field = $('expectedDevice');
  await field.events.compositionstart();
  field.value = a.triggerDeviceId;
  await field.events.compositionend({ data: '' });
  await field.events.input({ data: a.triggerDeviceId });
  assert.doesNotMatch($('deviceComparison').textContent, /与触发行/);
  assert.match(await editExpected(a.triggerDeviceId), /^与触发行一致/);
});

test('a rejected DEVICE_ID drop stays rejected during a same-snapshot refresh', async () => {
  const a = deviceCapture(808);
  await publish(a);
  const field = $('expectedDevice');
  const dataTransfer = { getData: () => '01234567\r\n89abcdef' };
  await field.events.drop({ dataTransfer, cancelable: false, preventDefault() {} });
  await field.events.beforeinput({ inputType: 'insertFromDrop', data: a.triggerDeviceId, cancelable: false, preventDefault() {} });
  field.value = a.triggerDeviceId;
  await field.events.input({ inputType: 'insertFromDrop', data: field.value });
  await publish({ ...a, complete: false });
  assert.match($('deviceComparison').textContent, /换行/);
  field.value = a.triggerDeviceId;
  await field.events.input({ inputType: 'insertFromDrop', dataTransfer, data: field.value });
  assert.match($('deviceComparison').textContent, /换行/);
  assert.match(await editExpected(a.triggerDeviceId), /^与触发行一致/);
  await publish(a);
  assert.match($('deviceComparison').textContent, /^与触发行一致/);
});

test('optional DEVICE_ID comparison keeps its hex boundaries and stays local for each transport', async () => {
  for (const [i, transport] of ['file', 'serial', 'tcp-client', 'tcp-server', 'rtt'].entries()) {
    const id = i % 2 ? 'ff'.repeat(64) : '0000000a';
    await publish(deviceCapture(810 + i, transport, id));
    calls.length = 0;
    assert.equal($('expectedDevice').value, '');
    assert.equal(await editExpected('  '), '');
    assert.match(await editExpected(' ' + id.toUpperCase() + ' '), /^与触发行一致.*未核验/);
    for (const bad of ['00000000', '000000', '123456789', 'ff'.repeat(65), '0x' + id, '0000 000a'])
      assert.match(await editExpected(bad), /完整/);
    assert.equal(await editExpected(''), '');
    assert.deepEqual(calls, []);
  }
});

test('fresh typing after blur recovers from a missing DEVICE_ID compositionend', async () => {
  const a = deviceCapture(815);
  await publish(a);
  const field = $('expectedDevice');
  await field.events.compositionstart();
  field.value = a.triggerDeviceId;
  await field.events.input({ inputType: 'insertCompositionText', isComposing: true, data: field.value });
  await field.events.blur?.();
  assert.doesNotMatch($('deviceComparison').textContent, /与触发行/);
  field.value = a.triggerDeviceId;
  await field.events.input({ inputType: 'insertFromComposition', data: field.value });
  assert.doesNotMatch($('deviceComparison').textContent, /与触发行/);
  assert.match(await editExpected(a.triggerDeviceId), /^与触发行一致/);
});

test('a failed snapshot switch restores an empty editable DEVICE_ID check', async () => {
  const a = deviceCapture(816), b = deviceCapture(817);
  await publish(a, b);
  await select(a.id);
  assert.match(await editExpected(a.triggerDeviceId), /^与触发行一致/);
  const field = $('expectedDevice');
  const slow = Promise.withResolvers();
  captures.set(b.id, slow.promise);
  const pending = select(b.id);
  assert.equal(field.disabled, true);
  field.value = b.triggerDeviceId;
  slow.reject(new Error('expired snapshot'));
  await pending;
  assert.equal(field.disabled, false);
  assert.equal(field.value, '');
  assert.equal($('deviceComparison').textContent, '');
  assert.match(await editExpected(a.triggerDeviceId), /^与触发行一致/);
});

for (const [scenario, finish] of [
  ['deferred commit', field => field.events.compositionend({ data: '0123456789abcdef' })],
  ['missing compositionend', field => field.events.blur()],
  ['rejected multiline commit', field => field.events.compositionend({ data: '01234567\n89abcdef' })],
]) {
  test('an untyped DEVICE_ID edit cannot cross snapshots after ' + scenario, async () => {
    const a = deviceCapture(818), b = deviceCapture(819);
    await publish(a, b);
    await select(a.id);
    const field = $('expectedDevice');
    await field.events.compositionstart();
    await finish(field);
    assert.equal(field.value, '');
    await select(b.id);
    field.value = a.triggerDeviceId;
    await field.events.input({ data: field.value });
    assert.doesNotMatch($('deviceComparison').textContent, /与触发行/);
    assert.equal(field.value, '');
    assert.match(await editExpected(b.triggerDeviceId), /^与触发行一致/);
    await select(a.id);
    field.value = a.triggerDeviceId;
    await field.events.input({ data: field.value });
    assert.match($('deviceComparison').textContent, /^与触发行一致/);
  });
}

const submitRaw = () => $('rawForm').events.submit({ preventDefault() {} });
async function rawDraft(t, mode) {
  const jobs = [];
  t.mock.method(window.mygo, 'callWith', async (method, [, query, encoding]) => {
    assert.equal(method, 'Terminal.SearchRaw');
    jobs.push([query, encoding]);
    return { name: 'test.raw', size: 100, count: 1, offsets: [71] };
  });
  await $('openRaw').click();
  $('rawMode').value = mode;
  t.after(() => $('rawDialog').close());
  return jobs;
}
async function enterRaw(raw, type = 'paste') {
  const { readFileSync } = await import('node:fs');
  const html = readFileSync(new URL('../frontend/index.html', import.meta.url), 'utf8');
  const cap = Number(html.match(/id="rawQuery"[^>]*maxlength="(\d+)"/)[1]);
  const field = $('rawQuery'), transfer = { getData: () => raw };
  let blocked = false;
  await field.events[type]?.({ data: raw, dataTransfer: transfer, clipboardData: transfer,
    preventDefault() { blocked = true; } });
  if (!blocked) {
    field.value = raw.replace(/[\r\n]/g, '').slice(0, cap).replace(/[\ud800-\udbff]$/, '');
    await field.events.input({ inputType: 'insertText', data: field.value });
  }
  await field.events.blur?.();
}
for (const [mode, raw, type] of [
  ['utf8', 'Hard\nFault', 'paste'], ['gbk', 'E\r\nRR', 'drop'], ['gb18030', 'DE\rAD', 'beforeinput'],
]) {
  test('whole-file search refuses a joined ' + mode + ' query after ' + type, async t => {
    const jobs = await rawDraft(t, mode);
    await enterRaw('old');
    await submitRaw();
    assert.match($('rawHits').textContent, /71/);
    await enterRaw(raw, type);
    await submitRaw();
    assert.deepEqual(jobs, [['old', mode]]);
    assert.equal($('rawHits').textContent, '');
    assert.match($('rawStatus').textContent, /换行/);
  });
}
test('a clipped HEX query must not silently search only its valid prefix', async t => {
  const jobs = await rawDraft(t, 'hex');
  for (const raw of ['41 '.repeat(511) + '   42', '41 '.repeat(512) + '42', '41 '.repeat(512) + '😀']) {
    await enterRaw(raw);
    await submitRaw();
    assert.deepEqual(jobs, []);
  }
});
test('a late whole-file result cannot label a replacement query with old hits', async t => {
  const slow = Promise.withResolvers();
  t.mock.method(window.mygo, 'callWith', () => slow.promise);
  await $('openRaw').click();
  t.after(() => $('rawDialog').close());
  $('rawMode').value = 'utf8';
  await enterRaw('old');
  const pending = submitRaw();
  await enterRaw('new');
  slow.resolve({ name: 'old.raw', size: 100, count: 1, offsets: [99] });
  await pending;
  assert.equal($('rawHits').textContent, '');
  assert.equal($('rawStatus').textContent, '');
});

test('whole-file search preserves literal whitespace and encoded query boundaries', async t => {
  const jobs = await rawDraft(t, 'utf8');
  for (const [mode, value] of [
    ['utf8', '  '], ['utf8', '中'.repeat(170) + 'XY'], ['utf8', '😀'.repeat(128)],
    ['gbk', '中'.repeat(256)], ['gb18030', '😀'.repeat(128)],
    ['hex', '41 '.repeat(512)], ['hex', '41\t0A\u3000FF '],
  ]) {
    $('rawMode').value = mode;
    await $('rawMode').events.change();
    await enterRaw(value);
    await submitRaw();
    assert.deepEqual(jobs.pop(), [value, mode]);
  }
  for (const invalid of ['41' + '\u3000'.repeat(512), '41\udc00', '\ud80041', '41\n42']) {
    await enterRaw(invalid);
    await submitRaw();
    assert.deepEqual(jobs, []);
  }
});

test('switching RAW mode cannot recover a rejected transfer or alter the DEVICE_ID draft', async t => {
  const a = deviceCapture(820);
  await publish(a);
  assert.match(await editExpected(a.triggerDeviceId), /^与触发行一致/);
  const jobs = await rawDraft(t, 'utf8');
  const field = $('rawQuery');
  await field.events.drop({ dataTransfer: { getData: () => '4\n1' }, cancelable: false, preventDefault() {} });
  await field.events.beforeinput({ inputType: 'insertFromDrop', data: '41', cancelable: false, preventDefault() {} });
  field.value = '41';
  await field.events.input({ inputType: 'insertFromDrop', data: field.value });
  $('rawMode').value = 'hex';
  await $('rawMode').events.change();
  await submitRaw();
  assert.deepEqual(jobs, []);
  assert.match($('rawStatus').textContent, /换行/);
  assert.match($('deviceComparison').textContent, /^与触发行一致/);
  await editExpected('01\n234567', 'paste');
  await enterRaw('41 0A');
  await submitRaw();
  assert.deepEqual(jobs, [['41 0A', 'hex']]);
  assert.match($('deviceComparison').textContent, /换行/);
});

test('a whole-file query waits for the exact composition and ignores commits after reopen', async t => {
  const jobs = await rawDraft(t, 'utf8');
  const field = $('rawQuery');
  await enterRaw('A!');
  field.selectionStart = 0;
  field.selectionEnd = 1;
  await field.events.compositionstart();
  await submitRaw();
  await field.events.compositionend({ data: '中' });
  await submitRaw();
  assert.deepEqual(jobs, []);
  field.value = '中!';
  await field.events.input({ inputType: 'insertFromComposition', data: '中' });
  await submitRaw();
  assert.deepEqual(jobs.pop(), ['中!', 'utf8']);
  await field.events.compositionstart();
  await field.events.compositionend({ data: '4\n1' });
  $('rawDialog').close();
  await $('openRaw').click();
  field.value = '41';
  await field.events.input({ data: '41' });
  await submitRaw();
  assert.deepEqual(jobs, []);
  await enterRaw('next');
  await submitRaw();
  assert.deepEqual(jobs, [['next', 'utf8']]);
});

test('a whole-file reply must still match the submitted query and encoding without input events', async t => {
  const slow = Promise.withResolvers();
  t.mock.method(window.mygo, 'callWith', () => slow.promise);
  await $('openRaw').click();
  t.after(() => $('rawDialog').close());
  $('rawMode').value = 'utf8';
  await enterRaw('41');
  const pending = submitRaw();
  $('rawMode').value = 'hex';
  slow.resolve({ name: 'stale.raw', size: 100, count: 1, offsets: [51] });
  await pending;
  assert.equal($('rawHits').textContent, '');
  assert.equal($('rawStatus').textContent, '');
});

test('changed RAW queries suppress delayed errors and progress, including cancellation notices', async t => {
  let slow, signal, tick;
  const progress = Promise.withResolvers();
  t.mock.method(globalThis, 'setTimeout', fn => { tick = fn; });
  t.mock.method(window.mygo, 'callWith', (_method, _args, options) => {
    signal = options.signal;
    return slow.promise;
  });
  t.mock.method(window.mygo, 'call', method => {
    assert.equal(method, 'Terminal.RawSearchProgress');
    return progress.promise;
  });
  await $('openRaw').click();
  t.after(() => $('rawDialog').close());
  $('rawMode').value = 'utf8';
  for (const change of ['error', 'progress', 'cancel']) {
    slow = Promise.withResolvers();
    await enterRaw('original');
    const pending = submitRaw();
    const polling = change === 'progress' && tick();
    if (change === 'cancel') await $('rawCancel').click();
    $('rawQuery').value = 'replacement';
    if (polling) {
      progress.resolve({ done: 100, size: 200 });
      await polling;
      assert.equal($('rawProgress').hidden, true);
      assert.equal(signal.aborted, true);
    }
    slow.reject(new Error('stale error'));
    await pending;
    assert.equal($('rawStatus').textContent, '', change);
    assert.equal($('rawHits').textContent, '');
  }
});

test('a matching final IME notification does not cancel an already submitted RAW query', async t => {
  const slow = Promise.withResolvers();
  let signal;
  t.mock.method(window.mygo, 'callWith', (_method, _args, options) => {
    signal = options.signal;
    return slow.promise;
  });
  await $('openRaw').click();
  t.after(() => $('rawDialog').close());
  $('rawMode').value = 'utf8';
  const field = $('rawQuery');
  field.selectionStart = field.selectionEnd = 0;
  await field.events.compositionstart();
  field.value = '中';
  await field.events.input({ isComposing: true, inputType: 'insertCompositionText', data: '中' });
  await field.events.compositionend({ data: '中' });
  const pending = submitRaw();
  await field.events.input({ inputType: 'insertFromComposition', data: '中' });
  slow.resolve({ name: 'ok.raw', size: 100, count: 1, offsets: [42] });
  await pending;
  assert.equal(signal.aborted, false);
  assert.match($('rawHits').textContent, /42/);
});

test('a new composition invalidates the RAW job even when its first value is unchanged', async t => {
  const slow = Promise.withResolvers();
  let signal;
  t.mock.method(window.mygo, 'callWith', (_method, _args, options) => {
    signal = options.signal;
    return slow.promise;
  });
  await $('openRaw').click();
  t.after(() => $('rawDialog').close());
  $('rawMode').value = 'utf8';
  await enterRaw('start');
  const pending = submitRaw();
  await $('rawQuery').events.compositionstart();
  assert.equal(signal.aborted, true);
  await $('rawQuery').events.blur();
  await enterRaw('start');
  slow.resolve({ name: 'old.raw', size: 100, count: 1, offsets: [42] });
  await pending;
  assert.equal($('rawHits').textContent, '');
  assert.equal($('rawStatus').textContent, '');
});

const bufferResult = (id, count = 1) => ({
  lines: [{ id, text: 'row' + id, hex: '41' }], count, offset: 0, scanned: 30, until: 30,
});
async function bufferSearch(t, reply = () => bufferResult(1)) {
  const { resetView, terminalState } = await import('../frontend/terminal.js');
  resetView();
  t.mock.timers.enable({ apis: ['setTimeout'] });
  const jobs = [];
  t.mock.method(window.mygo, 'call', (method, q) => {
    assert.equal(method, 'Terminal.Search');
    jobs.push(q);
    return reply(q);
  });
  for (const name of ['case', 'regex', 'exclude']) $(name).setAttribute('aria-pressed', false);
  t.after(resetView);
  return { jobs, terminalState, async flush() { t.mock.timers.tick(180); await nextTurn(); } };
}
async function enterFilter(value, type = 'paste') {
  const { readFileSync } = await import('node:fs');
  const html = readFileSync(new URL('../frontend/index.html', import.meta.url), 'utf8');
  const limit = Number(html.match(/id="filter"[^>]*maxlength="(\d+)"/)[1]);
  const field = $('filter'), transfer = { getData: () => value };
  let blocked = false;
  await field.events[type]?.({ data: value, dataTransfer: transfer, clipboardData: transfer,
    preventDefault() { blocked = true; } });
  if (!blocked) {
    field.value = value.replace(/[\r\n]/g, '').slice(0, limit).replace(/[\ud800-\udbff]$/, '');
    await field.events.input({ data: field.value, inputType: 'insertText' });
  }
  await field.events.blur?.();
}
for (const [type, raw, exclude, regex] of [
  ['paste', 'Hard\nFault', false, false], ['drop', 'DE\r\nBUG', true, false], ['beforeinput', '^DE\rBUG$', true, true],
]) {
  test('buffer search blocks a joined condition after ' + type, async t => {
    const { jobs, flush } = await bufferSearch(t);
    $('exclude').setAttribute('aria-pressed', exclude);
    $('regex').setAttribute('aria-pressed', regex);
    await enterFilter(raw, type);
    await flush();
    assert.deepEqual(jobs, []);
    assert.equal($('filter').getAttribute('aria-invalid'), 'true');
    assert.match($('reviewText').textContent, /换行/);
    await enterFilter('DEBUG');
    await flush();
    assert.equal(jobs.length, 1);
    assert.deepEqual([jobs[0].text, jobs[0].exclude, jobs[0].regex], ['DEBUG', exclude, regex]);
  });
}
test('buffer exclusion cannot silently lose an end anchor or overflow 512 UTF-8 bytes', async t => {
  const { jobs, flush } = await bufferSearch(t);
  await $('regex').click();
  await $('exclude').click();
  for (const raw of ['^' + 'A'.repeat(511) + '$', '中'.repeat(171), 'A'.repeat(512) + '😀', 'A\udc00Z']) {
    await enterFilter(raw);
    await flush();
    assert.deepEqual(jobs, []);
  }
  await enterFilter('^' + '中'.repeat(170) + '$');
  await flush();
  assert.equal(jobs.length, 1);
  assert.equal(jobs[0].exclude, true);
});
test('a pending local search cannot report the old retained count for the new condition', async t => {
  const { terminalState, flush } = await bufferSearch(t, () => bufferResult(11, 11));
  await $('exclude').click();
  await enterFilter('old');
  await flush();
  assert.equal(terminalState().matches, 11);
  await enterFilter('new');
  assert.equal(terminalState().matches, 0);
  assert.doesNotMatch($('pageStatus').textContent, /保留|匹配/);
});
test('a buffer reply for a silently changed condition cannot replace visible evidence', async t => {
  const slow = Promise.withResolvers();
  const { terminalState, flush } = await bufferSearch(t, q => q.text === 'old' ? slow.promise : bufferResult(8));
  await enterFilter('base');
  await flush();
  await enterFilter('old');
  await flush();
  $('filter').value = 'changed';
  slow.resolve(bufferResult(11, 11));
  await nextTurn();
  assert.equal($('rows').firstChild.dataset.line, 8);
  assert.equal(terminalState().matches, 0);
});

function mockBufferMode(t) {
  const group = { querySelectorAll: () => [$('ascii'), $('hex')], querySelector: () => $('thumb') };
  $('ascii').parentElement = $('hex').parentElement = group;
  $('root').classList.contains = () => true;
  globalThis.cancelAnimationFrame = () => {};
  t.after(async () => {
    resume();
    await $('ascii').click();
    delete globalThis.cancelAnimationFrame;
    delete $('root').classList.contains;
  });
}

test('buffer HEX enforces the source byte limit and a mode change cannot revive a rejected draft', async t => {
  const { jobs, flush } = await bufferSearch(t);
  mockBufferMode(t);
  await enterFilter('4\n1');
  await $('hex').click();
  assert.equal($('exclude').hidden, true);
  await $('filter').events.keydown({ key: 'Enter' });
  await flush();
  await enterFilter('41'.repeat(256) + '42');
  await flush();
  assert.deepEqual(jobs, []);
  const exact = '41'.repeat(256);
  await enterFilter(exact);
  await flush();
  assert.deepEqual(jobs, [{ text: exact, hex: true, regex: false, case: false, exclude: false }]);
  await enterFilter('41 0A 42');
  await flush();
  assert.equal(jobs.at(-1).text, '41 0A 42');
});

test('buffer search rechecks the controls at dispatch and on failure', async t => {
  const slow = Promise.withResolvers();
  const { jobs, flush } = await bufferSearch(t, () => slow.promise);
  await enterFilter('initial');
  $('filter').value = 'replacement';
  await flush();
  assert.deepEqual(jobs, []);
  await enterFilter('active');
  await flush();
  $('case').setAttribute('aria-pressed', true);
  slow.reject(new Error('obsolete regex'));
  await nextTurn();
  assert.notEqual($('filter').getAttribute('aria-invalid'), 'true');
  assert.doesNotMatch($('reviewText').textContent, /失败/);
  assert.notEqual($('noticeText').textContent, 'obsolete regex');
});

test('empty excluded page and previous totals do not describe a pending, invalid or cleared filter', async t => {
  const { flush, terminalState } = await bufferSearch(t, q =>
    q.text === 'all' ? { lines: [], count: 0, scanned: 10, offset: 0 } : bufferResult(7, 5));
  await $('exclude').click();
  await enterFilter('all');
  await flush();
  assert.match($('emptyTitle').textContent, /排除后/);
  await enterFilter('x');
  assert.doesNotMatch($('emptyTitle').textContent, /排除后|无匹配/);
  await flush();
  assert.equal(terminalState().matches, 5);
  await enterFilter('x\ny');
  assert.equal(terminalState().matches, 0);
  assert.equal($('newer').disabled, true);
  assert.equal($('rows').firstChild.dataset.line, 7);
  await enterFilter('x');
  await flush();
  await enterFilter('');
  assert.equal(terminalState().follow, true);
  assert.doesNotMatch($('pageStatus').textContent, /保留|匹配/);
});

test('noncancelable drop, composition and delayed input after reset cannot search partial text', async t => {
  const { flush, jobs } = await bufferSearch(t);
  const field = $('filter');
  await field.events.drop({ dataTransfer: { getData: () => 'A\nB' }, cancelable: false, preventDefault() {} });
  await field.events.beforeinput({ data: 'AB', inputType: 'insertFromDrop', cancelable: false, preventDefault() {} });
  field.value = 'AB';
  await field.events.input({ data: 'AB', inputType: 'insertFromDrop' });
  await flush();
  field.selectionStart = field.selectionEnd = 0;
  await field.events.compositionstart();
  field.value = 'AB';
  await field.events.input({ isComposing: true, inputType: 'insertCompositionText', data: 'AB' });
  await flush();
  await field.events.compositionend({ data: '中文' });
  await flush();
  assert.deepEqual(jobs, []);
  resume();
  field.value = '中文';
  await field.events.input({ data: '中文' });
  await flush();
  assert.deepEqual(jobs, []);
  await enterFilter('  中文  ');
  await flush();
  assert.equal(jobs[0].text, '  中文  ');
});

test('buffer paging cannot combine a new condition with the previous cursor', async t => {
  const { flush, jobs } = await bufferSearch(t, () => bufferResult(10, 99));
  await enterFilter('first');
  await flush();
  assert.equal($('newer').disabled, false);
  $('filter').value = 'second';
  await $('newer').click();
  await flush();
  assert.equal(jobs.length, 1);
  assert.equal($('newer').disabled, true);
  assert.doesNotMatch($('pageStatus').textContent, /99/);
});

test('resuming live updates removes retained totals and both page buttons before the next frame', async t => {
  const { flush } = await bufferSearch(t, () => bufferResult(10, 99));
  await $('exclude').click();
  await enterFilter('first');
  await flush();
  assert.equal($('newer').disabled, false);
  resume();
  assert.equal($('newer').disabled, true);
  assert.equal($('older').disabled, true);
  assert.equal($('pageStatus').textContent, '');
});

test('a format redraw cannot reenable live history paging after a rejected search', async t => {
  await bufferSearch(t);
  mockBufferMode(t);
  updateFrame({
    version: 8, epoch: 1, lastId: 200, partial: '', partialHex: '',
    stats: { rx: 0, tx: 0, memory: 0, lines: 200, evicted: 0, droppedBytes: 0 },
    lines: bufferResult(200).lines,
  }, pollRequest());
  assert.equal($('older').disabled, false);
  await enterFilter('4\n1');
  assert.equal($('older').disabled, true);
  await $('hex').click();
  assert.equal($('older').disabled, true);
  assert.equal($('pageStatus').textContent, '');
});

test('unfiltered history paging survives a format change during the search', async t => {
  const slow = Promise.withResolvers();
  const { flush, jobs } = await bufferSearch(t, () => slow.promise);
  mockBufferMode(t);
  updateFrame({
    version: 8, epoch: 1, lastId: 201, partial: '', partialHex: '',
    stats: { rx: 0, tx: 0, memory: 0, lines: 201, evicted: 0, droppedBytes: 0 },
    lines: bufferResult(201).lines,
  }, pollRequest());
  await $('older').click();
  await flush();
  assert.equal(jobs[0].before, 201);
  await $('case').click();
  await $('hex').click();
  slow.resolve(bufferResult(100));
  await nextTurn();
  assert.equal($('rows').firstChild.dataset.line, 100);
});

test('a queued replacement search wins without a stale cursor, then pages within its own limit', async t => {
  const slow = Promise.withResolvers();
  const { jobs, flush, terminalState } = await bufferSearch(t, q =>
    q.text === 'old' ? slow.promise : bufferResult(q.after ? 13 : 12, 20));
  await enterFilter('old');
  await flush();
  await enterFilter('new');
  await flush();
  assert.equal(jobs.length, 1);
  slow.resolve(bufferResult(11, 11));
  await nextTurn();
  assert.equal($('rows').firstChild.dataset.line, 12);
  assert.equal(terminalState().matches, 20);
  assert.equal(jobs[1].after, undefined);
  await $('newer').click();
  await flush();
  assert.equal($('rows').firstChild.dataset.line, 13);
  assert.deepEqual([jobs[2].text, jobs[2].after, jobs[2].until], ['new', 12, 30]);
});

async function remoteView(t, permit = () => true) {
  const { applyCommand } = await import('../frontend/mcp.js');
  const { terminalState, resetView, inspectCapture } = await import('../frontend/terminal.js');
  resetView();
  mockBufferMode(t);
  t.mock.timers.enable({ apis: ['setTimeout'] });
  for (const name of ['case', 'regex', 'exclude']) $(name).setAttribute('aria-pressed', false);
  $('sendMode').value = 'ascii';
  $('ending').value = 'lf';
  $('toggleLeft').setAttribute('aria-pressed', !$('connections').hidden);
  $('captures').setAttribute('aria-pressed', !$('inspector').hidden);
  let changes = 0;
  $('ending').dispatchEvent = () => changes++;
  t.after(() => { delete $('ending').dispatchEvent; resetView(); });
  const slow = Promise.withResolvers(), replies = [];
  t.mock.method(window.mygo, 'call', (method, ...args) => {
    if (method === 'Terminal.PermitView') return permit(...args);
    if (method === 'Terminal.ViewApplied') return replies.push(args);
    if (method === 'Terminal.Capture') return args[0] === 202 ? slow.promise : captures.get(args[0]);
    assert.equal(method, 'Terminal.Search');
    return args[0].text === 'new' ? bufferResult(22, 2) : slow.promise;
  });
  const state = () => ({ ...terminalState(),
    connections: $('toggleLeft').getAttribute('aria-pressed') === 'true',
    inspector: $('captures').getAttribute('aria-pressed') === 'true' });
  const start = (request = { format: 'ascii', search: { text: 'old', exclude: true } }) =>
    applyCommand({ id: 42, request: { sendMode: 'hex', ending: 'raw', inspector: false, ...request } });
  async function conflict(pending, value = bufferResult(11, 11)) {
    const before = state(), rows = [...$('rows').children], selection = $('captureList').value;
    slow.resolve(value);
    await pending;
    assert.deepEqual(state(), before);
    assert.equal($('captureList').value, selection);
    assert.equal($('rows').children.length, rows.length);
    rows.forEach((row, i) => assert.equal($('rows').children[i], row));
    assert.equal(changes, 0);
    assert.equal(replies.length, 1);
    const [id, view, error] = replies[0];
    assert.equal(id, 42);
    assert.deepEqual(view, before);
    assert.match(error, /变化|切换/);
  }
  return { start, slow, conflict, state, replies, inspectCapture, resetView, changes: () => changes,
    async flush() { t.mock.timers.tick(180); await nextTurn(); } };
}

for (const phase of ['debounced', 'displayed']) {
  test('remote view cannot replace a newer ' + phase + ' search', async t => {
    const { start, conflict, flush, state } = await remoteView(t);
    const pending = start();
    await enterFilter('new');
    if (phase === 'displayed') await flush();
    await conflict(pending);
    await flush();
    assert.equal(state().matches, 2);
    assert.equal($('rows').firstChild.dataset.line, 22);
  });
}

for (const action of ['reset', 'capture', 'pause', 'format', 'option', 'silent edit', 'invalid draft', 'resume']) {
  test('remote view line jump cannot replace local ' + action, async t => {
    const { start, conflict, resetView, inspectCapture } = await remoteView(t);
    const pending = start({ lineId: 11, format: 'ascii' });
    if (action === 'reset') resetView();
    if (action === 'capture') inspectCapture(capture(201));
    if (action === 'pause') await $('pause').click();
    if (action === 'format') await $('hex').click();
    if (action === 'option') await $('case').click();
    if (action === 'silent edit') $('filter').value = 'changed';
    if (action === 'invalid draft') await enterFilter('A\nB');
    if (action === 'resume') resume();
    await conflict(pending);
  });
}

test('remote view loads a capture without selecting it or replacing a newer search', async t => {
  await publish(capture(202), capture(201));
  const { start, conflict, flush } = await remoteView(t);
  const pending = start({ captureId: 202, format: 'hex' });
  await enterFilter('new');
  await flush();
  assert.equal($('captureList').value, '201');
  await conflict(pending, capture(202));
  assert.equal($('export').disabled, false);
});

test('remote view cannot replace a local selection even when returning to the cached capture', async t => {
  await publish(capture(202), capture(201));
  const { start, conflict } = await remoteView(t);
  const pending = start();
  await select(201);
  await conflict(pending);
});

test('remote view cached capture checks for a reset before applying the format and send options', async t => {
  await publish(capture(201));
  const { start, conflict, resetView } = await remoteView(t);
  const pending = start({ captureId: 201, format: 'hex' });
  resetView();
  await conflict(pending);
});

test('remote view cannot overwrite a send bar edit while waiting for a line', async t => {
  const { start, conflict } = await remoteView(t);
  const pending = start({ lineId: 11 });
  $('ending').value = 'crlf';
  await conflict(pending);
});

test('remote view preserves the real state and reports an IPC error once', async t => {
  const { start, slow, state, replies, changes } = await remoteView(t);
  const pending = start();
  await enterFilter('new');
  const before = state();
  slow.reject(Error('search failed'));
  await pending;
  assert.deepEqual(replies, [[42, before, 'search failed']]);
  assert.deepEqual(state(), before);
  assert.equal(changes(), 0);
});

test('remote view accepts a valid search across ordinary live updates and applies options once', async t => {
  const { start, slow, state, replies, changes } = await remoteView(t);
  const pending = start({ inspector: true, format: 'ascii', search: { text: 'old', exclude: true } });
  updateFrame({
    version: 9, epoch: 1, lastId: 201, partial: '', partialHex: '',
    stats: { rx: 0, tx: 0, memory: 0, lines: 201, evicted: 0, droppedBytes: 0 },
    lines: bufferResult(201).lines,
  }, pollRequest());
  slow.resolve(bufferResult(11, 11));
  await pending;
  assert.deepEqual(replies, [[42, state(), '']]);
  assert.equal(state().matches, 11);
  assert.equal(state().exclude, true);
  assert.equal(state().sendMode, 'hex');
  assert.equal(state().ending, 'raw');
  assert.equal(changes(), 1);
});

test('remote view selects and expands the requested capture on success', async t => {
  await publish(capture(202), capture(201));
  const { start, slow, state, replies, changes } = await remoteView(t);
  const pending = start({ captureId: 202, format: 'hex', inspector: true });
  slow.resolve(capture(202));
  await pending;
  assert.deepEqual(replies, [[42, state(), '']]);
  assert.equal(state().captureId, 202);
  assert.equal(state().format, 'hex');
  assert.equal($('captureList').value, '202');
  assert.equal($('export').disabled, false);
  assert.equal(changes(), 1);
});

test('remote view preserves a newer local device comparison without sending its draft', async t => {
  const current = deviceCapture(201);
  await publish(capture(202), current);
  await select(201);
  const { start, conflict, replies } = await remoteView(t);
  const pending = start({ captureId: 202 });
  const comparison = await editExpected(current.triggerDeviceId);
  assert.match(comparison, /^与触发行一致/);
  await conflict(pending, capture(202));
  assert.equal($('expectedDevice').value, current.triggerDeviceId);
  assert.equal($('deviceComparison').textContent, comparison);
  assert.equal(JSON.stringify(replies).includes(current.triggerDeviceId), false);
});

for (const action of ['captureOlder', 'locate', 'register']) {
  test('remote view preserves newer inspector navigation via ' + action, async t => {
    const current = { ...capture(203, 30, 400), registerHints: [{ name: 'PC', value: '0x1234', lineId: 2 }] };
    await publish(capture(202), current);
    await select(203);
    const { start, conflict } = await remoteView(t);
    if (action === 'locate') await $('captureOlder').click();
    const pending = start({ captureId: 202 });
    if (action === 'register') $('registerList').firstChild.onclick();
    else await $(action).click();
    const row = $('snapshot').firstChild;
    await conflict(pending, capture(202));
    assert.equal($('snapshot').firstChild, row);
  });
}

test('remote view reports an empty rejection as an error once per command', async t => {
  const { start, slow, replies, state } = await remoteView(t);
  const pending = start();
  slow.reject(null);
  await pending;
  assert.equal(replies.length, 1);
  assert.deepEqual(replies[0].slice(0, 2), [42, state()]);
  assert.match(replies[0][2], /\S/);
});

for (const control of ['sendMode', 'ending', 'captures']) {
  test('remote view respects a local change and restoration of ' + control, async t => {
    const { start, conflict } = await remoteView(t);
    const pending = start();
    const field = $(control);
    if (control === 'captures') {
      const before = field.getAttribute('aria-pressed') === 'true';
      for (const pressed of [!before, before]) {
        field.setAttribute('aria-pressed', pressed);
        document.events.panels();
      }
    } else {
      for (const value of [control === 'sendMode' ? 'gbk' : 'crlf', field.value]) {
        field.value = value;
        field.captureEvents.change();
      }
    }
    await conflict(pending);
  });
}

test('remote view allows a background refresh of the same device comparison', async t => {
  const current = { ...deviceCapture(204), ...capture(204, 2) };
  await publish(current);
  await select(204);
  const comparison = await editExpected(current.triggerDeviceId);
  const { start, slow, state, replies } = await remoteView(t);
  const pending = start({ lineId: 11, inspector: true });
  await publish({ ...current, ...capture(204, 3) });
  assert.equal($('snapshot').childElementCount, 104);
  slow.resolve(bufferResult(11));
  await pending;
  assert.deepEqual(replies, [[42, state(), '']]);
  assert.equal($('rows').firstChild.dataset.line, 11);
  assert.equal($('expectedDevice').value, current.triggerDeviceId);
  assert.equal($('deviceComparison').textContent, comparison);
});

test('remote view acknowledges the actual centered line and panel visibility', async t => {
  const { start, slow, state, replies } = await remoteView(t);
  const { panel } = await import('../frontend/panels.js');
  $('connections').contains = () => false;
  document.dispatchEvent = event => document.events[event.type]?.(event);
  try {
    const pending = start({ lineId: 11, connections: false, inspector: true });
    slow.resolve(bufferResult(11));
    await pending;
    assert.deepEqual(replies, [[42, state(), '']]);
    assert.equal(state().lineId, 11);
    assert.equal(state().connections, false);
    assert.equal(state().inspector, true);
  } finally {
    panel('left', true);
    delete $('connections').contains;
    delete document.dispatchEvent;
  }
});

for (const [label, request] of [
  ['delayed poll', { follow: false }],
  ['search', { search: { text: 'old' } }],
  ['line', { lineId: 11 }],
  ['capture', { captureId: 202 }],
  ['cached capture', { captureId: 201 }],
]) {
  test('revoked view permit leaves the desktop untouched after ' + label, async t => {
    await publish(capture(202), capture(201));
    await select(201);
    const ids = [];
    const { start, slow, replies, changes, state } = await remoteView(t, id => { ids.push(id); return false; });
    const before = state();
    const pending = start({ ...request, inspector: true });
    if (request.search || request.lineId || request.captureId === 202) assert.deepEqual(ids, []);
    slow.resolve(request.captureId ? capture(202) : bufferResult(11));
    await pending;
    assert.deepEqual(state(), before);
    assert.equal($('captureList').value, '201');
    assert.equal(changes(), 0);
    assert.deepEqual(ids, [42]);
    assert.equal(replies.length, 1);
    assert.deepEqual(replies[0].slice(0, 2), [42, before]);
    assert.match(replies[0][2], /撤回|过期/);
  });
}

test('local edits during the last view permit await win over a synchronous request', async t => {
  const gate = Promise.withResolvers();
  const { start, state, replies, changes } = await remoteView(t, () => gate.promise);
  const pending = start({ follow: true, inspector: true });
  await enterFilter('new');
  const before = state();
  gate.resolve(true);
  await pending;
  assert.equal(changes(), 0);
  assert.deepEqual(state(), before);
  assert.match(replies[0][2], /变化/);
});

test('a capture replaced while awaiting a view permit cannot be opened', async t => {
  await publish(capture(202), capture(201));
  await select(201);
  const gate = Promise.withResolvers();
  const { start, slow, replies, changes } = await remoteView(t, () => gate.promise);
  const pending = start({ captureId: 202, inspector: true });
  slow.resolve(capture(202));
  await nextTurn();
  await publish(capture(201));
  gate.resolve(true);
  await pending;
  assert.equal(changes(), 0);
  assert.match(replies[0][2], /切换|变化/);
});

test('get_view needs no write permit, even if the permit bridge is unavailable', async t => {
  const { applyCommand } = await import('../frontend/mcp.js');
  let count = 0;
  const { state, replies } = await remoteView(t, () => { count++; throw Error('unexpected'); });
  await applyCommand({ id: 43, request: {} });
  assert.equal(count, 0);
  assert.deepEqual(replies, [[43, state(), '']]);
});

test('a failed view permit call reports one error and cannot change send settings', async t => {
  const { applyCommand } = await import('../frontend/mcp.js');
  const { state, replies, changes } = await remoteView(t, async () => { throw Error('bridge unavailable'); });
  const before = state();
  await applyCommand({ id: 44, request: { ending: 'crlf' } });
  assert.deepEqual(state(), before);
  assert.equal(changes(), 0);
  assert.deepEqual(replies, [[44, before, 'bridge unavailable']]);
});

test('a false panel option still requires explicit boolean approval', async t => {
  const { applyCommand } = await import('../frontend/mcp.js');
  const { state, replies } = await remoteView(t, () => 'true');
  const before = state();
  await applyCommand({ id: 45, request: { connections: false } });
  assert.deepEqual(state(), before);
  assert.equal(replies.length, 1);
  assert.match(replies[0][2], /撤回|过期/);
});

async function secondaryDraft(t, preview = () => ({ bytes: 3, hex: '41 42 0A' })) {
  const seen = [];
  let link = 9, refresh;
  t.mock.method(globalThis, 'setTimeout', fn => { refresh = fn; });
  t.mock.method(window.mygo, 'call', async (method, ...args) => {
    if (method === 'Terminal.ChannelList') return [38, 39].map(id => ({ id, kind: 'tcp', address: 'localhost:' + id }));
    if (method === 'Terminal.PollChannels') return { id: args[0], primary: { status: {} },
      secondary: { status: { state: 'CONNECTED' }, connectionId: link } };
    seen.push([method, ...args]);
    if (method === 'Terminal.PreviewSend') return preview();
    if (method === 'Terminal.AddChannel') return 40;
    assert.equal(method, 'Terminal.SendChannel');
  });
  await $('openChannels').click();
  t.after(() => $('channelDialog').close());
  await nextTurn();
  $('channelTabs').children[0].onclick();
  await nextTurn();
  $('extraTX').open = true;
  $('extraMode').value = 'ascii';
  $('extraEnding').value = 'lf';
  $('channelKind').value = 'tcp';
  $('channelEncoding').value = 'utf-8';
  return { seen, async reconnect() { link++; await refresh(); } };
}
async function confirmExtra() {
  await $('extraPreview').click();
  await $('extraSend').click();
}
for (const [id, raw] of [['extraInput', 'A\r\nB'], ['channelAddress', '127.0.0.1:71\n50']]) {
  for (const phase of ['drop', 'beforeinput', 'input']) {
    test('secondary ' + id + ' cannot join multiline text from ' + phase, async t => {
      const { seen } = await secondaryDraft(t);
      const field = $(id), joined = raw.replace(/[\r\n]/g, '');
      const event = { dataTransfer: { getData: () => raw }, inputType: 'insertFromDrop', data: joined,
        cancelable: false, preventDefault() {} };
      if (phase === 'drop') await field.events.drop?.(event);
      if (phase !== 'input') await field.events.beforeinput({ ...event, inputType: 'insertText',
        dataTransfer: phase === 'beforeinput' ? event.dataTransfer : undefined });
      field.value = joined;
      await field.events.input({ ...event, dataTransfer: phase === 'input' ? event.dataTransfer : undefined });
      if (id === 'extraInput') await confirmExtra();
      else await $('addChannel').click();
      assert.deepEqual(seen, []);
      assert.equal(field.value, '');
      assert.match($('channelActionError').textContent, /换行/);
    });
  }
}

test('secondary multiline HEX cannot become just an LF', async t => {
  const { seen } = await secondaryDraft(t, () => ({ bytes: 1, hex: '0A' }));
  $('extraMode').value = 'hex';
  $('extraInput').value = ' ';
  await $('extraInput').events.input({ inputType: 'insertFromDrop', dataTransfer: { getData: () => '\r\n ' } });
  await confirmExtra();
  assert.deepEqual(seen, []);
});

for (const change of ['tab', 'link', 'collapse']) {
  test('secondary delayed transfer cannot cross a change of ' + change, async t => {
    const { seen, reconnect } = await secondaryDraft(t);
    const field = $('extraInput');
    await field.events.drop?.({ dataTransfer: { getData: () => 'AB' }, preventDefault() {} });
    if (change === 'tab') {
      $('channelTabs').children[1].onclick();
      await nextTurn();
    } else if (change === 'link') await reconnect();
    else {
      await $('extraTXSummary').click();
      $('extraTX').open = false;
      $('extraTX').open = true;
    }
    field.value = 'AB';
    await field.events.input({ data: 'AB', inputType: 'insertFromDrop' });
    await confirmExtra();
    assert.deepEqual(seen, []);
    assert.equal(field.value, '');
  });
}

test('secondary stale preview failure cannot replace a newer multiline warning', async t => {
  const slow = Promise.withResolvers();
  const { seen } = await secondaryDraft(t, () => slow.promise);
  const field = $('extraInput');
  field.value = 'AB';
  await field.events.input();
  const pending = $('extraPreview').click();
  await field.events.beforeinput({ data: 'X\nY', preventDefault() {} });
  slow.reject(Error('stale error'));
  await pending;
  await $('extraSend').click();
  assert.match($('channelActionError').textContent, /换行/);
  assert.equal(seen.length, 1);
});

test('secondary transfer followed by delayed beforeinput on another link remains rejected', async t => {
  const { seen, reconnect } = await secondaryDraft(t);
  const field = $('extraInput');
  await field.events.drop({ dataTransfer: { getData: () => 'AB' }, preventDefault() {} });
  await reconnect();
  const event = { inputType: 'insertFromDrop', data: 'AB', cancelable: false, preventDefault() {} };
  await field.events.beforeinput(event);
  field.value = 'AB';
  await field.events.input(event);
  await confirmExtra();
  assert.deepEqual(seen, []);
});

test('secondary transfer while sender is collapsed cannot be used when reopened', async t => {
  const { seen } = await secondaryDraft(t);
  await $('extraTXSummary').click();
  $('extraTX').open = false;
  $('extraInput').value = 'AB';
  await $('extraInput').events.input({ inputType: 'insertFromDrop', data: 'AB' });
  $('extraTX').open = true;
  await confirmExtra();
  assert.deepEqual(seen, []);
});

test('secondary composition must not move across a connection change', async t => {
  const { seen, reconnect } = await secondaryDraft(t);
  const field = $('extraInput');
  await field.events.compositionstart();
  field.value = 'AB';
  await field.events.input({ inputType: 'insertCompositionText', isComposing: true });
  await confirmExtra();
  await reconnect();
  await field.events.compositionend({ data: 'AB' });
  await field.events.beforeinput({ data: 'AB', inputType: 'insertText', cancelable: false, preventDefault() {} });
  field.value = 'AB';
  await field.events.input({ data: 'AB', inputType: 'insertText' });
  await confirmExtra();
  assert.deepEqual(seen, []);
});

test('secondary address transfer interrupted by closing the dialog cannot create a channel later', async t => {
  const { seen } = await secondaryDraft(t);
  const field = $('channelAddress'), value = '127.0.0.1:7100';
  await field.events.paste({ clipboardData: { getData: () => value }, preventDefault() {} });
  $('channelDialog').close();
  await $('openChannels').click();
  await nextTurn();
  field.value = value;
  await field.events.input({ inputType: 'insertFromPaste', data: value });
  await $('addChannel').click();
  assert.deepEqual(seen, []);
});

for (const raw of ['AB', 'A\nB', 'IME']) {
  test('secondary reconnect between beforeinput and input ignores the old ' + JSON.stringify(raw), async t => {
    const { seen, reconnect } = await secondaryDraft(t);
    const field = $('extraInput');
    if (raw === 'IME') {
      await field.events.compositionstart();
      await field.events.compositionend({ data: 'AB' });
    } else {
      await field.events.drop({ dataTransfer: { getData: () => raw }, cancelable: false, preventDefault() {} });
      await field.events.beforeinput({ inputType: 'insertText', data: 'AB', cancelable: false, preventDefault() {} });
    }
    await reconnect();
    field.value = 'AB';
    await field.events.input({ inputType: 'insertText', data: 'AB' });
    await confirmExtra();
    assert.deepEqual(seen, []);
    const fresh = { inputType: 'insertText', data: 'C', cancelable: true };
    await field.events.beforeinput(fresh);
    field.value = 'C';
    await field.events.input(fresh);
    await $('extraSend').click();
    assert.deepEqual(seen, []);
    await confirmExtra();
    assert.deepEqual(seen, [['Terminal.PreviewSend', 'C', 'ascii', 'lf'],
      ['Terminal.SendChannel', 38, 10, 'C', 'ascii', 'lf']]);
  });
}

for (const id of ['channelAddress', 'extraInput']) {
  test('secondary multiline IME cannot be accepted by an unpreventable edit in ' + id, async t => {
    const { seen } = await secondaryDraft(t);
    const field = $(id), raw = id === 'channelAddress' ? '127.0.0.1:71\n50' : 'A\nB';
    await field.events.compositionstart();
    await field.events.compositionend({ data: raw });
    const edit = { inputType: 'insertText', data: raw.replace('\n', ''), cancelable: false, preventDefault() {} };
    await field.events.beforeinput(edit);
    field.value = edit.data;
    await field.events.input(edit);
    if (id === 'channelAddress') await $('addChannel').click();
    else await confirmExtra();
    assert.deepEqual(seen, []);
    assert.equal(field.value, '');
  });
}

test('secondary plain beforeinput cannot finish on another target', async t => {
  const { seen, reconnect } = await secondaryDraft(t);
  const field = $('extraInput'), event = { inputType: 'insertText', data: 'A' };
  await field.events.beforeinput(event);
  await reconnect();
  field.value = 'A';
  await field.events.input(event);
  await confirmExtra();
  assert.deepEqual(seen, []);
});

test('secondary explicit single-line HEX paste remains previewable once after rejection', async t => {
  const { seen } = await secondaryDraft(t);
  const field = $('extraInput');
  $('extraMode').value = 'hex';
  await field.events.paste({ clipboardData: { getData: () => '41 42' },
    dataTransfer: { getData: () => '41\n42' }, preventDefault() {} });
  await confirmExtra();
  assert.deepEqual(seen, []);
  await field.events.paste({ clipboardData: { getData: () => '41 42' } });
  await field.events.beforeinput({ inputType: 'insertFromPaste', data: '41 42' });
  field.value = '41 42';
  await field.events.input({ inputType: 'insertFromPaste', data: '41 42' });
  await confirmExtra();
  await $('extraSend').click();
  assert.deepEqual(seen, [['Terminal.PreviewSend', '41 42', 'hex', 'lf'],
    ['Terminal.SendChannel', 38, 9, '41 42', 'hex', 'lf']]);
});

test('secondary IME selection replacement waits for the complete address', async t => {
  const { seen } = await secondaryDraft(t);
  const field = $('channelAddress');
  field.value = '127.0.0.1:7100';
  await field.events.beforeinput({ inputType: 'insertText', data: field.value });
  await field.events.input({ inputType: 'insertText', data: field.value });
  field.selectionStart = field.value.length - 2;
  field.selectionEnd = field.value.length;
  await field.events.compositionstart();
  await field.events.compositionend({ data: '50' });
  await $('addChannel').click();
  assert.deepEqual(seen, []);
  field.value = '127.0.0.1:7150';
  await field.events.input({ inputType: 'insertFromComposition', data: '50' });
  await $('addChannel').click();
  assert.deepEqual(seen, [['Terminal.AddChannel', 'tcp', '127.0.0.1:7150', 'utf-8']]);
});

test('secondary unfinished edits revoke both the preview and its confirmation', async t => {
  const { seen } = await secondaryDraft(t);
  const field = $('extraInput');
  field.value = 'A';
  await field.events.input({ inputType: 'insertText', data: 'A' });
  await $('extraPreview').click();
  assert.equal($('extraSend').disabled, false);
  await field.events.beforeinput({ inputType: 'insertText', data: 'B' });
  await confirmExtra();
  assert.equal(seen.length, 1);
  assert.equal($('extraSend').disabled, true);
  assert.equal($('extraBytes').textContent, '');
});

test('secondary input without compositionstart cannot preview an IME fragment', async t => {
  const { seen } = await secondaryDraft(t);
  const field = $('extraInput');
  field.value = 'A';
  await field.events.input({ isComposing: true, inputType: 'insertCompositionText', data: 'A' });
  await confirmExtra();
  assert.deepEqual(seen, []);
});

test('secondary partial IME confirmation labeled insertText cannot replace the expected commit', async t => {
  const { seen } = await secondaryDraft(t);
  const field = $('extraInput');
  field.value = 'A';
  await field.events.input({ inputType: 'insertText', data: 'A' });
  field.selectionStart = field.selectionEnd = 1;
  await field.events.compositionstart();
  await field.events.compositionend({ data: 'BC' });
  field.value = 'AB';
  await field.events.input({ inputType: 'insertText', data: 'B' });
  await confirmExtra();
  assert.deepEqual(seen, []);
});

test('secondary rejected drop remains blocked across repeated beforeinput notifications', async t => {
  const { seen } = await secondaryDraft(t);
  const field = $('extraInput');
  const event = { inputType: 'insertFromDrop', data: 'AB', cancelable: false, preventDefault() {} };
  await field.events.drop({ ...event, dataTransfer: { getData: () => 'A\nB' } });
  await field.events.beforeinput(event);
  await field.events.beforeinput(event);
  field.value = 'AB';
  await field.events.input(event);
  await confirmExtra();
  assert.deepEqual(seen, []);
});

test('secondary canceled composition cannot confirm intermediate text before restoration', async t => {
  const { seen } = await secondaryDraft(t);
  const field = $('extraInput');
  field.value = 'A';
  await field.events.input({ inputType: 'insertText', data: 'A' });
  await field.events.compositionstart();
  field.value = 'AB';
  await field.events.input({ inputType: 'insertCompositionText', isComposing: true });
  await field.events.compositionend({ data: '' });
  await field.events.input({ inputType: 'insertText', data: 'B' });
  await confirmExtra();
  assert.deepEqual(seen, []);
});

test('secondary current preview errors are visible, including after fresh input', async t => {
  const { seen } = await secondaryDraft(t, () => { throw Error('invalid HEX'); });
  const field = $('extraInput');
  $('extraMode').value = 'hex';
  await field.events.paste({ clipboardData: { getData: () => 'A\nB' }, preventDefault() {} });
  const event = { inputType: 'insertText', data: 'X' };
  await field.events.beforeinput(event);
  field.value = 'X';
  await field.events.input(event);
  await confirmExtra();
  assert.match($('channelActionError').textContent, /invalid HEX/);
  assert.deepEqual(seen, [['Terminal.PreviewSend', 'X', 'hex', 'lf']]);
});

for (const search of [
  { text: 'Hard\nFault', exclude: true },
  { text: 'Hard\rFault' },
  { text: '^Hard\r\nFault$', regex: true },
  { text: '0D\n0A', hex: true },
]) {
  test('remote search rejects actual line breaks before any operation: ' + JSON.stringify(search), async t => {
    const { start, slow, replies, state, changes, flush } = await remoteView(t);
    const field = $('filter'), original = Object.getOwnPropertyDescriptor(field, 'value');
    let value = field.value;
    // HTML search inputs strip CR and LF even on programmatic assignment.
    Object.defineProperty(field, 'value', { configurable: true, get: () => value,
      set: next => { value = next.replace(/[\r\n]/g, ''); } });
    t.after(() => Object.defineProperty(field, 'value', original));
    await enterFilter('new');
    await flush();
    const before = state(), row = $('rows').firstChild, mark = window.mygo.call.mock.calls.length;
    assert.equal(before.matches, 2);
    slow.resolve(bufferResult(7, 1));
    await start({ search, format: search.hex ? 'hex' : 'ascii', inspector: true });
    assert.deepEqual(window.mygo.call.mock.calls.slice(mark).map(c => c.arguments[0]), ['Terminal.ViewApplied']);
    assert.equal(replies.length, 1);
    assert.deepEqual(replies[0].slice(0, 2), [42, before]);
    assert.match(replies[0][2], /换行/);
    assert.deepEqual(state(), before);
    assert.equal($('rows').firstChild, row);
    assert.equal(changes(), 0);
  });
}

for (const search of [
  { text: 'Hard\\nFault', regex: true, exclude: true },
  { text: '0D 0A', hex: true },
  { text: '中'.repeat(170) + 'ab' },
]) {
  test('remote single-line search preserves ' + (search.hex ? 'HEX' : search.regex ? 'escaped regex' : '512 UTF-8 bytes'), async t => {
    const { start, slow, replies, state, flush } = await remoteView(t);
    slow.resolve(bufferResult(7, 1));
    await start({ search, format: search.hex ? 'hex' : 'ascii', inspector: true });
    assert.deepEqual(replies, [[42, state(), '']]);
    assert.equal(state().filter, search.text);
    assert.equal(state().matches, 1);
    assert.equal(state().exclude, !!search.exclude);
    await $('filter').events.keydown({ key: 'Enter' });
    await flush();
    const searches = window.mygo.call.mock.calls.filter(c => c.arguments[0] === 'Terminal.Search');
    assert.deepEqual(searches.map(c => c.arguments[1].text), [search.text, search.text]);
  });
}

let pollPolicy = 0, pollReset = 0, pollLink = 0;
async function delayedPoll(t, stage, request, options = {}) {
  const { reset, link, throughput, frame, loseReply, backfill } = options;
  const { createPoll } = await import('../frontend/poll.js');
  const view = await remoteView(t);
  const settings = { rules: [], highlights: [] };
  initUI({ settings, revision: 1 });
  document.dispatchEvent = event => document.events[event.type]?.(event);
  t.after(() => { delete document.dispatchEvent; });
  const revision = stage === 'Startup' ? 2 : 1;
  if (stage === 'LinkConfig') pollPolicy++;
  if (reset) pollReset++;
  if (link) pollLink++;
  const gate = Promise.withResolvers();
  const remote = { mcp: { mode: 'control' }, link: pollLink, policy: pollPolicy, reset: pollReset,
    command: { id: 52, request } };
  const methods = [];
  $('status').parentElement = new Element();
  $('kind').value = 'tcp-client';
  window.mygo.call.mock.mockImplementation((method, ...args) => {
    methods.push(method);
    if (method === 'Terminal.Poll') return {
      status: { state: 'DISCONNECTED' }, recording: { active: false, path: '', bytes: 0 },
      revision, remote, frame,
    };
    if (method === 'Terminal.' + stage) return gate.promise;
    if (method === 'Terminal.Search') return backfill?.promise || bufferResult(22, 2);
    if (method === 'Terminal.Capture') return captures.get(args[0]);
    if (method === 'Terminal.ViewApplied') {
      view.replies.push(args);
      if (loseReply) throw Error('lost receipt');
      return;
    }
    if (method === 'Terminal.PermitView') return true;
    assert.fail(method);
  });
  if (backfill) {
    await enterFilter('new');
    await view.flush();
    assert.deepEqual(methods.splice(0), ['Terminal.Search']);
  }
  if (frame) {
    const { panel } = await import('../frontend/panels.js');
    $('inspector').contains = () => false;
    panel('right', false);
    t.after(() => { delete $('inspector').contains; });
  }
  const run = createPoll(throughput || (() => {}));
  const pending = run();
  await nextTurn();
  assert.deepEqual(methods, ['Terminal.Poll', 'Terminal.' + stage]);
  return { ...view, methods, id: remote.command.id, run, remote,
    fail(error) {
      if (stage === 'LinkConfig') pollPolicy--;
      gate.reject(error);
      return pending;
    },
    finish(edit) {
      gate.resolve(stage === 'Startup' ? { settings, revision } : { kind: link ? '' : 'tcp-client' });
      if (edit) queueMicrotask(edit);
      return pending;
    },
  };
}

for (const stage of ['Startup', 'LinkConfig']) {
  test('poll preserves newer local search during ' + stage, async t => {
    const { flush, state, finish, replies, methods, changes, id } =
      await delayedPoll(t, stage, { follow: true, sendMode: 'hex', ending: 'raw' });
    await enterFilter('new');
    await flush();
    const before = state();
    assert.equal(before.matches, 2);
    await finish();
    assert.deepEqual(state(), before);
    assert.equal(changes(), 0);
    assert.deepEqual(methods, ['Terminal.Poll', 'Terminal.' + stage, 'Terminal.Search', 'Terminal.ViewApplied']);
    assert.equal(replies.length, 1);
    assert.deepEqual(replies[0].slice(0, 2), [id, before]);
    assert.match(replies[0][2], /变化/);
  });
}

for (const stage of ['Startup', 'LinkConfig', 'frame']) {
  test('poll acknowledges preprocessing failure once during ' + stage, async t => {
    const failure = Error('private device detail');
    const { fail, finish, state, methods, replies, id } = await delayedPoll(t,
      stage === 'frame' ? 'Startup' : stage, { follow: false }, {
        throughput() { if (stage === 'frame') throw failure; },
      });
    await (stage === 'frame' ? finish() : fail(failure));
    assert.equal($('noticeText').textContent, failure.message);
    assert.equal(replies.length, 1);
    assert.deepEqual(replies[0].slice(0, 2), [id, state()]);
    assert.match(replies[0][2], /失败/);
    assert.ok(!methods.includes('Terminal.PermitView'));
  });
}

for (const stage of ['Startup', 'LinkConfig']) {
  test('poll checks edits queued just after ' + stage + ' returns', async t => {
    const { finish, state, replies, inspectCapture, methods, id } =
      await delayedPoll(t, stage, { follow: true });
    await finish(() => inspectCapture(capture(199)));
    assert.equal(state().captureId, 199);
    assert.deepEqual(replies[0].slice(0, 2), [id, state()]);
    assert.match(replies[0][2], /变化/);
    assert.ok(!methods.includes('Terminal.PermitView'));
  });
}

test('poll does not replay a command after losing its receipt', async t => {
  const { finish, run, changes, methods, replies, remote } =
    await delayedPoll(t, 'Startup', { ending: 'raw' }, { loseReply: true });
  await finish();
  assert.equal($('noticeText').textContent, 'lost receipt');
  await run();
  assert.equal(changes(), 1);
  assert.equal(replies.length, 1);
  assert.equal(methods.filter(m => m === 'Terminal.PermitView').length, 1);
  remote.command.id++;
  await run();
  assert.equal(changes(), 2);
  assert.equal(replies.length, 2);
});

for (const [change, edit] of [['reset', true], ['reset', false], ['link', true], ['link', false]]) {
  test('poll applies backend ' + change + (edit ? ' with a local edit' : ' without edits'), async t => {
    const { finish, state, replies, methods, id } =
      await delayedPoll(t, 'LinkConfig', { follow: false }, { [change]: true });
    if (edit) await enterFilter('new');
    await finish();
    assert.equal(state().filter, '');
    assert.equal(state().follow, edit);
    assert.equal(methods.includes('Terminal.PermitView'), !edit);
    assert.deepEqual(replies[0].slice(0, 2), [id, state()]);
    assert.match(replies[0][2], edit ? /变化/ : /^$/);
  });
}

test('poll get_view reports edits made while loading settings', async t => {
  const { finish, flush, state, replies, methods, id } = await delayedPoll(t, 'Startup', {});
  await enterFilter('new');
  await flush();
  await finish();
  assert.equal(state().matches, 2);
  assert.deepEqual(replies, [[id, state(), '']]);
  assert.ok(!methods.includes('Terminal.PermitView'));
});

test('poll keeps the original IPC error if even the error receipt is lost', async t => {
  const { fail, run, replies, methods } =
    await delayedPoll(t, 'Startup', { follow: false }, { loseReply: true });
  await fail(Error('first failure'));
  assert.equal($('noticeText').textContent, 'first failure');
  await run();
  assert.equal(replies.length, 1);
  assert.ok(!methods.includes('Terminal.PermitView'));
});

test('poll accepts a previously started search filling in its results', async t => {
  const backfill = Promise.withResolvers();
  const { finish, state, id, replies } = await delayedPoll(t, 'Startup', { follow: true }, { backfill });
  backfill.resolve(bufferResult(22, 2));
  await nextTurn();
  assert.equal(state().matches, 2);
  await finish();
  assert.equal(state().follow, true);
  assert.deepEqual(replies, [[id, state(), '']]);
});

test('poll accepts the first capture automatically opening the inspector', async t => {
  updateCaptures([]);
  const item = capture(211);
  captures.set(item.id, item);
  const frame = { version: 3, epoch: 1, lastId: 1, partial: '', partialHex: '',
    stats: { rx: 0, tx: 0, memory: 0, lines: 1, evicted: 0, droppedBytes: 0 },
    lines: [{ id: 1, text: 'latest', hex: '41' }], captures: [{ ...item, at: 0 }] };
  const { finish, state, id, replies } = await delayedPoll(t, 'Startup', { follow: false }, { frame });
  assert.equal(state().inspector, false);
  await finish();
  assert.equal(state().inspector, true);
  assert.equal(state().follow, false);
  assert.deepEqual(replies, [[id, state(), '']]);
});

for (const mode of ['failure', 'success', 'cancel']) {
  test(`joint wait ignores a late poll after cancellation: ${mode}`, async t => {
    const late = Promise.withResolvers(), triggered = [];
    const expected = mode === 'failure' ? 2 : 3;
    let refresh, polls = 0, marks = 0;
    const frame = id => ({id:42, primary:{status:{}}, secondary:{status:{}, frame:{
      version:id, stats:{rx:1}, captures:[{id}], lines:[{id, text:`poll-${id}`, hex:`poll-${id}`}]
    }}});
    t.mock.method(globalThis, 'setTimeout', fn => { refresh = fn; });
    t.mock.method(window.mygo, 'call', async (method, id, capture) => {
      if (method === 'Terminal.ChannelList') return [{id:42, kind:'tcp', address:'127.0.0.1:1'}];
      if (method === 'Terminal.ChannelTriggerMark') return mode === 'failure' ? 1 : ++marks;
      if (method === 'Terminal.PollChannels') return ++polls === 2 ? late.promise : frame(polls);
      if (method === 'Terminal.TriggerTimeline') {
        triggered.push([id, capture]);
        return {id:71, tabs:[{id:42,kind:'tcp',address:'127.0.0.1:1'}], sample:{Channels:[{},{}], Order:null}};
      }
      if (method !== 'Terminal.ReleaseTimeline') throw Error(method);
    });
    await $('openChannels').click();
    try {
      await nextTurn();
      await $('armExtra').click();
      const first = refresh();
      await $('cancelArm').click();
      if (mode !== 'cancel') {
        await $('armExtra').click();
        assert.ok($('armState').textContent.includes('#' + expected));
      }
      if (mode === 'failure') late.reject(Error('old poll failed'));
      else late.resolve(frame(3));
      await first;
      assert.deepEqual(triggered, []);
      assert.match($('extraLog').textContent, /poll-1/);
      assert.equal($('channelActionError').textContent, '');
      if (mode === 'failure') assert.match($('channelError').textContent, /old poll failed/);
      if (mode !== 'cancel') assert.ok($('armState').textContent.includes('#' + expected));
      await refresh();
      assert.deepEqual(triggered, mode === 'cancel' ? [] : [[42,expected]]);
    } finally {
      $('timelineDialog').close();
      $('channelDialog').close();
    }
  });
}

test('late manual freeze releases only its own ID before reopening the channel dialog', async t => {
  const late = Promise.withResolvers(), release = Promise.withResolvers();
  const oldSave = Promise.withResolvers(), newSave = Promise.withResolvers();
  const calls = [], tabs = [{id:13,kind:'tcp',address:'localhost:1'}];
  const snapshot = id => ({
    id, tabs,
    sample: {
      Channels: [{}, {Lines:[{id, text:'ok', hex:'6f6b0a'}], Received:['2026-12-21T01:02:03Z']}],
      Order: [{Channel:1,Row:0}],
    },
  });
  let seq = 40;
  t.mock.method(window.mygo, 'call', async (method, ...args) => {
    if (method === 'Terminal.ChannelList') return tabs;
    if (method === 'Terminal.PollChannels') return {id:args[0],primary:{status:{}},secondary:{status:{}}};
    calls.push([method,...args]);
    if (method === 'Terminal.ChannelTimeline') return ++seq === 42 ? late.promise : snapshot(seq);
    if (method === 'Terminal.ReleaseTimeline') return args[0] === 42 ? release.promise : undefined;
    if (method === 'Terminal.ExportTimeline') return args[0] === 41 ? oldSave.promise : newSave.promise;
    throw Error(method);
  });
  const dialog = $('channelDialog'), timeline = $('timelineDialog');
  await $('openChannels').click();
  try {
    await $('freezeChannels').click();
    const exporting = $('timelineExport').click();
    timeline.close();
    const freezing = $('freezeChannels').click();
    dialog.close();
    // One backend archive slot. Neither a pending freeze nor its release may race a new freeze.
    await $('openChannels').click();
    assert.equal(dialog.open, false);
    late.resolve(snapshot(42));
    await nextTurn();
    assert.deepEqual(calls.at(-1), ['Terminal.ReleaseTimeline',42]);
    assert.ok(!timeline.open);
    await $('openChannels').click();
    assert.equal(dialog.open, false);
    release.resolve();
    await freezing;
    assert.ok(!timeline.open);
    assert.equal($('timelineRows').textContent, '');

    await $('openChannels').click();
    await $('freezeChannels').click();
    const current = $('timelineExport').click();
    oldSave.reject(Error('old export canceled'));
    await exporting;
    assert.ok(timeline.open);
    assert.match($('timelineRows').textContent, /#13.*行 43/);
    assert.equal($('timelineExport').disabled, true);
    assert.equal($('timelineMessage').textContent, '正在选择保存位置…');
    newSave.resolve('/saved');
    await current;
    assert.equal($('timelineExport').disabled, false);
    assert.equal($('timelineMessage').textContent, '联合记录已保存');
  } finally {
    timeline.close();
    dialog.close();
  }
  assert.deepEqual(calls, [
    ['Terminal.ChannelTimeline'], ['Terminal.ExportTimeline',41], ['Terminal.ReleaseTimeline',41],
    ['Terminal.ChannelTimeline'], ['Terminal.ReleaseTimeline',42],
    ['Terminal.ChannelTimeline'], ['Terminal.ExportTimeline',43], ['Terminal.ReleaseTimeline',43],
  ]);
});

test('trigger window separates omitted sides, next gap, pending loss and uncertain clocks', async t => {
  const tabs = [{id:4,kind:'tcp',address:'localhost:1'}];
  const at = '2026-12-21T01:02:03Z';
  const lines = Array.from({length:400}, (_, i) => ({id:i+11,text:'ok',hex:'6f6b0a'}));
  lines[200] = {id:211,text:'HardFault',hex:'486172644661756c740a',trigger:1};
  const source = {
    Lines:lines, Received:lines.map(() => at), Omitted:9, Evicted:1, DroppedBytes:20, PendingGap:8,
    Window:{After:23,GapAfter:12,Uncertain:false,Relation:'equal'},
  };
  const peer = {
    Lines:[{id:1,text:'old',hex:'6f6c640a'}], Received:['0001-01-01T00:00:00Z'],
    Omitted:0, Evicted:0, DroppedBytes:0, PendingGap:0,
    Window:{After:0,GapAfter:0,Uncertain:true,Relation:'unknown'},
  };
  t.mock.method(window.mygo, 'call', async (method, id) => {
    if (method === 'Terminal.ChannelList') return tabs;
    if (method === 'Terminal.PollChannels') return {id,primary:{status:{}},secondary:{status:{}}};
    if (method === 'Terminal.OpenTimeline') return {
      tabs, sample:{Channels:[source,peer], Order:lines.map((_, Row) => ({Channel:0, Row}))},
      trigger:{channel:0,rule:'HardFault',at,line:lines[200],inTail:true},
    };
    throw Error(method);
  });
  await $('openChannels').click();
  try {
    await $('openTimeline').click();
    assert.match($('timelineStats').textContent, /前省略 9.*后省略 23.*窗口后缺口 12 B.*待归属 8 B/);
    assert.match($('timelineStats').textContent, /#4.*时钟.*最近/);
    assert.equal($('timelineExport').disabled, true);
  } finally { $('timelineDialog').close(); $('channelDialog').close(); }
});

for (const stage of ['confirmed preview', 'pending preview', 'pending write', 'failed write']) {
  test('same-address channel replacement invalidates ' + stage, async t => {
    const address = '127.0.0.1:7150', late = Promise.withResolvers(), actions = [];
    const result = {bytes:2, hex:'41 0a'};
    let first = true;
    t.mock.method(window.mygo, 'call', async (method, ...args) => {
      if (method === 'Terminal.ChannelList') return [{id:71, kind:'tcp', address}];
      if (method === 'Terminal.PollChannels') return {id:args[0], primary:{status:{}},
        secondary:{status:{state:'CONNECTED'}, connectionId:1}};
      actions.push([method, ...args]);
      if (method === 'Terminal.AddChannel') return 72;
      if (method === 'Terminal.RemoveChannel') return;
      if (method === 'Terminal.PreviewSend') return first && stage === 'pending preview' ? late.promise : result;
      if (method === 'Terminal.SendChannel') return first ? late.promise : undefined;
      throw Error(method);
    });
    await $('openChannels').click();
    t.after(() => $('channelDialog').close());
    await nextTurn();
    const input = $('extraInput'), send = $('extraSend'), bytes = $('extraBytes');
    $('extraTX').open = true;
    $('extraMode').value = 'ascii';
    $('extraEnding').value = 'lf';
    function type() {
      input.value = 'A';
      input.events.input();
    }
    type();
    let pending = $('extraPreview').click();
    const writing = stage.endsWith('write');
    if (stage !== 'pending preview') {
      await pending;
      assert.match(bytes.textContent, /#71 /);
      assert.equal(send.disabled, false);
      if (writing) pending = send.click();
    }
    if (stage !== 'confirmed preview') {
      // Removal is serialized with IPC. Collapse and reopen before the old reply.
      assert.equal($('removeChannel').disabled, true);
      await $('removeChannel').click();
      $('extraTXSummary').click();
      $('extraTX').open = false;
      $('extraTX').open = true;
      if (stage === 'failed write') late.reject(Error('old write failed'));
      else late.resolve(result);
      await pending;
      if (stage === 'failed write') assert.match($('channelActionError').textContent, /old write failed/);
      assert.equal(bytes.textContent, '');
    }
    first = false;
    await $('removeChannel').click();
    $('channelKind').value = 'tcp';
    $('channelEncoding').value = 'utf-8';
    $('channelAddress').value = address;
    $('channelAddress').events.input();
    await $('addChannel').click();
    await nextTurn();
    assert.equal(input.value, '');
    assert.equal(bytes.textContent, '');
    assert.equal($('channelActionError').textContent, '');
    assert.equal(input.disabled, false);
    type();
    assert.equal(send.disabled, true);
    await send.events.click(); // Even a queued confirmation must recheck its target.
    await $('extraPreview').click();
    assert.match(bytes.textContent, /#72 /);
    await send.click();
    assert.match(bytes.textContent, /已发送 .*#72 /);
    assert.deepEqual(actions, [
      ['Terminal.PreviewSend','A','ascii','lf'],
      ...(writing ? [['Terminal.SendChannel',71,1,'A','ascii','lf']] : []),
      ['Terminal.RemoveChannel',71], ['Terminal.AddChannel','tcp',address,'utf-8'],
      ['Terminal.PreviewSend','A','ascii','lf'], ['Terminal.SendChannel',72,1,'A','ascii','lf'],
    ]);
  });
}

test('secondary RAW recording targets the selected tab and stops after disconnection', async t => {
  const late = Promise.withResolvers(), actions = [];
  let refresh, polls = 0;
  const recording = {id:9, path:'a.raw', active:true, bytes:0, dropped:0};
  const result = (id, r, connected = true) => ({id, primary:{status:{}}, secondary:{
    status:{state:connected ? 'CONNECTED' : 'DISCONNECTED'}, connectionId:connected ? 1 : 0, recording:r,
  }});
  t.mock.method(globalThis, 'setTimeout', fn => { refresh = fn; });
  t.mock.method(window.mygo, 'call', async (method, ...args) => {
    if (method === 'Terminal.ChannelList') return [81,82].map(id => ({id,kind:'tcp',address:'127.0.0.1:71'}));
    if (method === 'Terminal.PollChannels') {
      if (++polls === 2) return late.promise;
      if (args[0] === 82 || polls === 1) return result(args[0]);
      return result(81, {...recording, bytes:1234}, false);
    }
    actions.push([method,...args]);
    if (method === 'Terminal.RecordChannel') return recording;
    if (method === 'Terminal.StopChannelRecording') return {...recording,active:false,finished:true,
      bytes:1277, dropped:3, error:'RAW_CLOSE', index:'a.raw.wpidx'};
    throw Error(method);
  });
  await $('openChannels').click();
  t.after(() => $('channelDialog').close());
  await nextTurn();
  const start = $('startExtraRecord'), stop = $('stopExtraRecord'), status = $('extraRecording');
  assert.equal(start.disabled, false);
  assert.equal(stop.disabled, true);
  const old = refresh();
  await start.click();
  late.resolve(result(81));
  await old;
  assert.match(status.textContent, /录制中.*a\.raw/);
  assert.equal(start.disabled, true);
  assert.equal(stop.disabled, false);
  $('channelTabs').children[1].onclick();
  await nextTurn();
  assert.doesNotMatch(status.textContent, /a\.raw/);
  await stop.events.click();
  $('channelTabs').children[0].onclick();
  await nextTurn();
  assert.match(status.textContent, /1234 B/);
  assert.equal(stop.disabled, false);
  await stop.click();
  assert.match(status.textContent, /1277 B.*丢失 3 B.*a\.raw\.wpidx.*RAW_CLOSE/);
  assert.equal(start.disabled, true);
  assert.equal(stop.disabled, true);
  assert.deepEqual(actions, [['Terminal.RecordChannel',81,1,0],['Terminal.StopChannelRecording',81,9]]);
});

test('secondary RAW recording preserves the last result on cancel and reports removal errors', async t => {
  const seen = [];
  let r = {id:16, path:'old.raw', bytes:41, dropped:0, finished:true};
  t.mock.method(window.mygo, 'call', async (method, ...args) => {
    if (method === 'Terminal.ChannelList') return [{id:19, kind:'rtt', address:'127.0.0.1:72'}];
    if (method === 'Terminal.PollChannels') return {id:19,primary:{status:{}},
      secondary:{connectionId:1,status:{state:'CONNECTED'},recording:r}};
    seen.push([method,...args]);
    if (method === 'Terminal.RecordChannel') {
      if (seen.length === 1) return {id:0};
      return r = {id:17,path:'new.raw',active:true,bytes:0,dropped:0};
    }
    if (method === 'Terminal.RemoveChannel') return {...r,active:false,finished:true,error:'RAW_WRITE',dropped:6};
    throw Error(method);
  });
  await $('openChannels').click();
  t.after(() => $('channelDialog').close());
  await nextTurn();
  await $('startExtraRecord').click();
  assert.match($('extraRecording').textContent, /old\.raw.*41 B/);
  await $('startExtraRecord').click();
  assert.match($('extraRecording').textContent, /new\.raw/);
  await $('removeChannel').click();
  assert.match($('removedRecording').textContent, /#19.*new\.raw.*丢失 6 B.*RAW_WRITE/);
  assert.equal($('stopExtraRecord').disabled, true);
  assert.deepEqual(seen,[['Terminal.RecordChannel',19,1,16],['Terminal.RecordChannel',19,1,16],
    ['Terminal.RemoveChannel',19]]);
});

test('secondary RAW recording aborts pending selection when the dialog closes', async t => {
  const late = Promise.withResolvers();
  let signal;
  t.mock.method(window.mygo, 'call', async (method, id) => {
    if (method === 'Terminal.ChannelList') return [{id:22, kind:'tcp', address:'127.0.0.1:71'}];
    if (method === 'Terminal.PollChannels') return {id,primary:{status:{}},secondary:{connectionId:2,status:{state:'CONNECTED'}}};
    throw Error(method);
  });
  t.mock.method(window.mygo, 'callWith', async (method, args, opts) => {
    assert.equal(method, 'Terminal.RecordChannel');
    assert.deepEqual(args, [22,2,0]);
    signal = opts.signal;
    return late.promise;
  });
  await $('openChannels').click();
  t.after(() => $('channelDialog').close());
  await nextTurn();
  const start = $('startExtraRecord').click();
  assert.equal($('removeChannel').disabled, true);
  $('channelDialog').close();
  assert.equal(signal.aborted, true);
  late.resolve({id:18,active:true,path:'closed.raw'});
  await start;
  await $('openChannels').click();
  await nextTurn();
  assert.doesNotMatch($('extraRecording').textContent, /closed\.raw/);
  assert.equal($('stopExtraRecord').disabled, true);
});

test('secondary RAW recording ignores a late start receipt after a polled disk failure', async t => {
  const late = Promise.withResolvers();
  let refresh, failed = false;
  const r = {id:31, path:'failed.raw', bytes:0, dropped:0, active:true};
  t.mock.method(globalThis, 'setTimeout', fn => { refresh = fn; });
  t.mock.method(window.mygo, 'call', async (method, id) => {
    if (method === 'Terminal.ChannelList') return [{id:88, kind:'tcp', address:'127.0.0.1:73'}];
    if (method === 'Terminal.RecordChannel') return late.promise;
    if (method === 'Terminal.PollChannels') return {id, primary:{status:{}}, secondary:{
      connectionId:1, status:{state:'CONNECTED'},
      recording:failed ? {...r, active:false, finished:true, dropped:7, error:'RAW_CLOSE'} : null,
    }};
    throw Error(method);
  });
  await $('openChannels').click();
  t.after(() => $('channelDialog').close());
  await nextTurn();
  const start = $('startExtraRecord').click();
  failed = true;
  await refresh();
  assert.match($('extraRecording').textContent, /RAW_CLOSE/);
  late.resolve(r);
  await start;
  assert.match($('extraRecording').textContent, /丢失 7 B.*RAW_CLOSE/);
  assert.equal($('stopExtraRecord').disabled, true);
});

test('secondary RAW tabs show background failure and resume polling only on reopen', async t => {
  let polls = 0, refresh;
  t.mock.method(globalThis, 'setTimeout', fn => { refresh = fn; });
  t.mock.method(window.mygo, 'call', async (method, id) => {
    if (method === 'Terminal.ChannelList') return [51,52,53].map(id => ({id,kind:'tcp',address:'127.0.0.1:74'}));
    if (method === 'Terminal.PollChannels') {
      polls++;
      return {id, primary:{status:{}}, secondary:{status:{}},
        recordingStates:{52:'error',53:polls === 1 ? 'active' : 'draining'}};
    }
    throw Error(method);
  });
  await $('openChannels').click();
  t.after(() => $('channelDialog').close());
  await nextTurn();
  const tab = i => $('channelTabs').children[i].textContent;
  assert.match(tab(1), /#52.*录制异常/);
  assert.match(tab(2), /#53.*录制中/);
  assert.equal($('stopExtraRecord').disabled, true);
  $('channelDialog').close();
  await refresh();
  assert.equal(polls, 1);
  await $('openChannels').click();
  await nextTurn();
  assert.match(tab(1), /录制异常/);
  assert.match(tab(2), /收尾中/);
  assert.equal(polls, 2);
  $('channelTabs').children[2].onclick();
  assert.equal($('removeChannel').disabled, true);
  await nextTurn();
});

for (const state of ['file conflict', 'removed recording']) {
  test('secondary RAW keeps paths on their original tab after ' + state, async t => {
    const first = {id:501, kind:'tcp', address:'127.0.0.1:71'};
    const second = {...first, id:502};
    const message = 'raw log: open PRIVATE.raw: file exists';
    t.mock.method(window.mygo, 'call', async (method, id) => {
      if (method === 'Terminal.ChannelList') return [first, second];
      if (method === 'Terminal.PollChannels') return {id,primary:{status:{}},
        secondary:{connectionId:1,status:{state:'CONNECTED'}}};
      if (method === 'Terminal.RecordChannel') throw Error(message);
      if (method === 'Terminal.RemoveChannel') return {id:32,path:'PRIVATE.raw',bytes:12,dropped:3,finished:true,error:message};
      throw Error(method);
    });
    await $('openChannels').click();
    t.after(() => $('channelDialog').close());
    await nextTurn();
    $('channelTabs').children[0].onclick();
    await nextTurn();
    assert.equal($('extraName').textContent, '附加 #501');
    const details = () => ['channelActionError','extraRecording','removedRecording','extraRecordingError']
      .map(id => $(id).textContent).join(' ');
    await $(state === 'file conflict' ? 'startExtraRecord' : 'removeChannel').click();
    assert.match(details(), /PRIVATE\.raw/);
    const tabs = $('channelTabs').children;
    tabs[tabs.length - 1].onclick();
    await nextTurn();
    assert.equal($('extraName').textContent, '附加 #502');
    assert.doesNotMatch(details(), /PRIVATE\.raw/);
    $('channelDialog').close();
    await $('openChannels').click();
    await nextTurn();
    assert.doesNotMatch(details(), /PRIVATE\.raw/);
  });
}

// Hold the first terminal call until the second operation has completed.
// No physical device or timer is involved in these handler-level races.
for (const action of ['stop peer', 'freeze', 'reopen', 'return to tab', 'late error']) {
  test('secondary RAW pending stop permits ' + action, async t => {
    const late = Promise.withResolvers(), calls = [];
    const tabs = [601,602].map(id => ({id,kind:'tcp',address:'127.0.0.1:7500'}));
    const a = {id:71,path:'PRIVATE-A.raw',active:true,bytes:10,dropped:0};
    const b = {id:72,path:'B.raw',active:true,bytes:20,dropped:0};
    const done = {...a, active:false, finished:true, error:'RAW_CLOSE PRIVATE-A.raw',dropped:2};
    const dialog = $('channelDialog'), stop = $('stopExtraRecord'), detail = $('extraRecording');
    let pending = false, peer = b;
    t.mock.method(globalThis, 'setTimeout', () => 0);
    t.mock.method(window.mygo, 'call', async (method, ...args) => {
      const [id] = args;
      if (method === 'Terminal.ChannelList') return tabs;
      if (method === 'Terminal.PollChannels') return {id, primary:{status:{}}, secondary:{
        status:{state:'CONNECTED'},connectionId:1,recording:id === 602 ? peer : pending ? done : a,
      }};
      if (method === 'Terminal.PreviewSend') return {bytes:2,hex:'41 0a'};
      calls.push([method,...args]);
      if (method === 'Terminal.StopChannelRecording') {
        if (id === 601) {
          pending = true;
          return late.promise;
        }
        return peer = {...b, active:false, finished:true, bytes:27};
      }
      if (method === 'Terminal.ChannelTimeline') return {id:33,tabs,sample:{Channels:[{},{},{}],Order:[]}};
      if (method === 'Terminal.ReleaseTimeline') return;
      throw Error(method);
    });
    const selectTab = async i => {
      $('channelTabs').children[i].onclick();
      await nextTurn();
      assert.equal($('extraName').textContent, '附加 #' + tabs[i].id);
    };
    await $('openChannels').click();
    let first;
    try {
      await nextTurn();
      await selectTab(0);
      $('extraTX').open = true;
      $('extraInput').value = 'A';
      $('extraInput').events.input();
      $('extraMode').value = 'ascii';
      $('extraEnding').value = 'lf';
      await $('extraPreview').click();
      assert.equal($('extraSend').disabled, false);
      first = stop.click();
      assert.deepEqual(calls, [['Terminal.StopChannelRecording',601,71]]);
      assert.equal($('extraSend').disabled, true);
      assert.equal(stop.disabled, true);
      assert.equal($('removeChannel').disabled, true);
      if (action === 'freeze') {
        await $('freezeChannels').click();
        assert.ok($('timelineDialog').open);
        $('timelineDialog').close();
        assert.deepEqual(calls.slice(1), [['Terminal.ChannelTimeline'],['Terminal.ReleaseTimeline',33]]);
      } else if (action === 'reopen') {
        dialog.close();
        await $('openChannels').click();
        await nextTurn();
        assert.equal(dialog.open, true);
      } else {
        await selectTab(1);
        assert.match(detail.textContent, /B\.raw/);
        if (action === 'return to tab') await selectTab(0);
        else {
          await stop.click();
          assert.deepEqual(calls.at(-1), ['Terminal.StopChannelRecording',602,72]);
          assert.match(detail.textContent, /B\.raw.*27 B/);
        }
      }
      if (action === 'reopen' || action === 'return to tab') {
        // The writer can be finished before the IPC reply gets back.
        assert.match(detail.textContent, /RAW_CLOSE/);
        assert.equal($('startExtraRecord').disabled, true);
        assert.equal($('removeChannel').disabled, true);
        assert.equal(stop.disabled, true);
      }
      if (action === 'late error') late.reject(Error('PRIVATE-A.raw'));
      else late.resolve(done);
      await first;
      if (action === 'stop peer' || action === 'late error') {
        assert.match(detail.textContent, /B\.raw.*27 B/);
        assert.doesNotMatch(detail.textContent + $('extraRecordingError').textContent, /PRIVATE-A/);
      } else {
        assert.match(detail.textContent, /丢失 2 B.*RAW_CLOSE/);
        assert.equal($('startExtraRecord').disabled, false);
      }
      assert.equal($('removeChannel').disabled, false);
      assert.equal(calls.filter(([method,id]) => method === 'Terminal.StopChannelRecording' && id === 601).length, 1);
    } finally {
      late.resolve(done);
      await first;
      if ($('timelineDialog').open) $('timelineDialog').close();
      dialog.close();
    }
  });
}

test('secondary RAW pending stop respects armed waits and consumes old polls', async t => {
  const late = Promise.withResolvers(), calls = [];
  const active = {id:12, path:'guard.raw', active:true, bytes:0, dropped:0};
  const current = {id:611,primary:{status:{}},secondary:{status:{state:'CONNECTED'},connectionId:1,recording:active}};
  let refresh, polls = 0;
  t.mock.method(globalThis,'setTimeout',fn => { refresh = fn; });
  t.mock.method(window.mygo,'call',async (method,...args) => {
    if (method === 'Terminal.ChannelList') return [{id:611,kind:'tcp',address:'127.0.0.1:7500'}];
    if (method === 'Terminal.PollChannels') return ++polls === 1 ? current : late.promise;
    if (method === 'Terminal.ChannelTriggerMark') return 0;
    calls.push([method,...args]);
    if (method === 'Terminal.StopChannelRecording') return {...active,active:false,finished:true,bytes:9};
    throw Error(method);
  });
  await $('openChannels').click();
  t.after(() => $('channelDialog').close());
  await nextTurn();
  await $('armExtra').click();
  assert.equal($('stopExtraRecord').disabled, true);
  await $('stopExtraRecord').events.click();
  assert.deepEqual(calls, []);
  await $('cancelArm').click();
  const poll = refresh();
  await $('stopExtraRecord').click();
  late.resolve(current);
  await poll;
  assert.equal($('stopExtraRecord').disabled, true);
  assert.match($('extraRecording').textContent, /已停止.*9 B/);
  assert.deepEqual(calls, [['Terminal.StopChannelRecording',611,12]]);
});

test('secondary RAW pending stop blocks removal after IPC failure while draining', async t => {
  let refresh, removed = 0, r = {id:28,path:'wait.raw',active:true,bytes:0,dropped:0};
  t.mock.method(globalThis,'setTimeout',fn => { refresh = fn; });
  t.mock.method(window.mygo,'call',async (method,id) => {
    if (method === 'Terminal.ChannelList') return [{id:612,kind:'tcp',address:'127.0.0.1:7500'}];
    if (method === 'Terminal.PollChannels') return {id,primary:{status:{}},secondary:{status:{state:'CONNECTED'},connectionId:1,recording:r}};
    if (method === 'Terminal.StopChannelRecording') {
      r = {...r,active:false,finished:false};
      await refresh();
      throw Error('timeout');
    }
    if (method === 'Terminal.RemoveChannel') removed++;
  });
  await $('openChannels').click();
  t.after(() => $('channelDialog').close());
  await nextTurn();
  await $('stopExtraRecord').click();
  assert.match($('extraRecording').textContent, /收尾中/);
  assert.equal($('removeChannel').disabled, true);
  await $('removeChannel').events.click();
  assert.equal(removed, 0);
  r = {...r, finished:true};
  await refresh();
  assert.equal($('removeChannel').disabled, false);
});

for (const action of ['return to tab', 'reopen', 'stale active poll', 'disk failure without stop']) {
  test('secondary RAW pending stop waits for a fresh poll on ' + action, async t => {
    const tabs = [613,614].map(id => ({id,kind:'tcp',address:'127.0.0.1:7500'}));
    const active = {id:30,path:'PRIVATE.raw',active:true,bytes:8,dropped:0};
    const draining = {...active,active:false,finished:false};
    const delay = Promise.withResolvers(), calls = [];
    const remove = $('removeChannel'), stop = $('stopExtraRecord'), dialog = $('channelDialog');
    let refresh, held = false, r = active;
    t.mock.method(globalThis,'setTimeout',fn => { refresh = fn; });
    t.mock.method(window.mygo,'call',async (method,...args) => {
      const [id] = args;
      if (method === 'Terminal.ChannelList') return tabs;
      if (method === 'Terminal.PollChannels') {
        const recording = id === 613 ? r : null;
        if (held) await delay.promise;
        return {id,primary:{status:{}},secondary:{status:{state:'CONNECTED'},connectionId:1,recording}};
      }
      calls.push([method,...args]);
      if (method === 'Terminal.StopChannelRecording') {
        r = draining;
        if (!held) await refresh();
        throw Error('timeout PRIVATE.raw');
      }
      throw Error(method);
    });
    await $('openChannels').click();
    t.after(async () => {
      dialog.close();
      delay.resolve();
      await nextTurn();
    });
    await nextTurn();
    held = action === 'stale active poll';
    const old = held && refresh();
    const diskFailure = action === 'disk failure without stop';
    if (diskFailure) {
      r = {...draining,error:'RAW_WRITE PRIVATE.raw'};
      await refresh();
    } else await stop.click();
    if (old) {
      delay.resolve();
      await old;
    } else {
      assert.match($('extraRecording').textContent, /收尾中/);
      if (action === 'return to tab' || diskFailure) {
        $('channelTabs').children[1].onclick();
        await nextTurn();
        assert.equal(remove.disabled, false);
        held = true;
        $('channelTabs').children[0].onclick();
      } else {
        dialog.close();
        held = true;
        await $('openChannels').click();
      }
      assert.equal($('extraRecording').textContent + $('extraRecordingError').textContent, '');
    }
    assert.equal(remove.disabled, true);
    assert.equal(stop.disabled, true);
    await remove.events.click();
    await stop.events.click();
    assert.deepEqual(calls, diskFailure ? [] : [['Terminal.StopChannelRecording',613,30]]);
    delay.resolve();
    if (old) await refresh();
    else await nextTurn();
    assert.match($('extraRecording').textContent, /收尾中/);
    assert.equal(remove.disabled, true);
    r = {...draining,finished:true};
    await refresh();
    assert.equal(remove.disabled, false);
  });
}

for (const action of ['switch', 'reopen', 'late list', 'failure', 'early freeze', 'missing freeze', 'reordered freeze', 'freeze']) {
  test('secondary RAW pending removal permits ' + action, async t => {
    const late = Promise.withResolvers(), list = Promise.withResolvers(), calls = [];
    const ids = action === 'reordered freeze' ? [721,722,723] : [721,722];
    const tabs = ids.map(id => ({id,kind:'tcp',address:'127.0.0.1:7123'}));
    const original = {id:92,path:'PRIVATE.raw',active:true,bytes:10,dropped:0};
    const other = {...original,id:93,path:'peer.raw'};
    const dialog = $('channelDialog'), remove = $('removeChannel');
    t.mock.method(globalThis, 'setTimeout', () => 0);
    t.mock.method(window.mygo, 'call', async (method,...args) => {
      const [id] = args;
      if (method === 'Terminal.ChannelList') return calls.length && action === 'late list' ? list.promise : tabs;
      if (method === 'Terminal.PollChannels') return {id,primary:{status:{}},secondary:{
        status:{state:'CONNECTED'},connectionId:1,recording:id === 721 ? original : other,
      }};
      calls.push([method,...args]);
      if (method === 'Terminal.RemoveChannel') return late.promise;
      if (method === 'Terminal.StopChannelRecording') return {...other,active:false,finished:true};
      if (method === 'Terminal.ChannelTimeline') {
        const members = action === 'early freeze' ? tabs : action === 'missing freeze' ? [] : tabs.slice(1);
        if (action === 'reordered freeze') members.reverse();
        return {id:74,tabs:members,sample:{Channels:[{},...members.map(()=>({}))],Order:[]}};
      }
      if (method === 'Terminal.ReleaseTimeline') return;
      throw Error(method);
    });
    await $('openChannels').click();
    await nextTurn();
    $('channelTabs').children[0].onclick();
    await nextTurn();
    const removing = remove.click();
    t.after(async () => {
      late.resolve(null);
      await removing;
      if ($('timelineDialog').open) $('timelineDialog').close();
      dialog.close();
    });
    if (action === 'reopen' || action === 'late list') {
      dialog.close();
      const opening = $('openChannels').click();
      if (action === 'late list') {
        late.resolve(null);
        await removing;
        list.resolve(tabs);
      }
      await opening;
      assert.ok(dialog.open);
    }
    if (action.includes('freeze')) {
      await $('freezeChannels').click();
      assert.deepEqual(calls[1], ['Terminal.ChannelTimeline']);
      assert.equal(!!$('timelineDialog').open, action === 'freeze');
      if (action !== 'freeze') assert.deepEqual(calls[2], ['Terminal.ReleaseTimeline',74]);
      else $('timelineDialog').close();
    }
    assert.equal($('channelTabs').children.length, ids.length - 1);
    assert.equal($('extraName').textContent, '附加通道');
    assert.equal(remove.disabled, true);
    await remove.events.click();
    $('channelTabs').children[0].onclick();
    await nextTurn();
    assert.equal($('extraName').textContent, '附加 #722');
    await $('stopExtraRecord').click();
    assert.deepEqual(calls.at(-1), ['Terminal.StopChannelRecording',722,93]);
    if (action === 'failure') late.reject(Error('PRIVATE.raw'));
    else late.resolve({...original,active:false,finished:true,error:'PRIVATE.raw',dropped:2});
    await removing;
    assert.equal($('extraName').textContent, '附加 #722');
    assert.match($('extraRecording').textContent, /peer\.raw/);
    assert.doesNotMatch(['removedRecording','extraRecordingError','channelActionError','noticeText']
      .map(id => $(id).textContent).join(' '), /PRIVATE/);
    assert.equal(calls.filter(([m]) => m === 'Terminal.RemoveChannel').length, 1);
  });
}

test('secondary RAW pending removal never reselects an unconfirmed single target', async t => {
  const tab = {id:741,kind:'tcp',address:'127.0.0.1:7555'};
  const calls = [];
  t.mock.method(globalThis,'setTimeout',() => 0);
  t.mock.method(window.mygo,'call',async (method,id) => {
    if (method === 'Terminal.ChannelList') return [tab];
    if (method === 'Terminal.PollChannels') return {id,primary:{status:{}},secondary:{
      status:{state:'CONNECTED'},connectionId:1,recording:{id:17,active:true,path:'PRIVATE.raw',bytes:2,dropped:0},
    }};
    if (method === 'Terminal.ChannelTriggerMark') return 0;
    calls.push([method,id]);
    throw Error('PRIVATE.raw');
  });
  await $('openChannels').click();
  t.after(() => $('channelDialog').close());
  const old = $('channelTabs').children[0];
  old.onclick();
  await nextTurn();
  await $('armExtra').click();
  await $('removeChannel').events.click();
  assert.deepEqual(calls, []);
  await $('cancelArm').click();
  await $('removeChannel').click();
  old.onclick();
  assert.equal($('removeChannel').disabled, true);
  assert.match($('removedRecording').textContent, /#741.*未知/);
  $('channelDialog').close();
  await $('openChannels').click();
  await nextTurn();
  assert.equal($('extraName').textContent, '附加通道');
  assert.equal($('removeChannel').disabled, true);
  assert.equal($('extraRecording').textContent, '');
  $('channelTabs').children[0].onclick();
  await nextTurn();
  assert.equal($('extraName').textContent, '附加 #741');
  assert.deepEqual(calls,[['Terminal.RemoveChannel',741]]);
});

test('secondary RAW pending removal releases only the retried slot on success', async t => {
  const tabs = [751,752,753].map(id => ({id,kind:'tcp',address:'127.0.0.1:7510'}));
  const dialog = $('channelDialog'), remove = $('removeChannel'), add = $('addChannel');
  const calls = [], peer = Promise.withResolvers();
  t.mock.method(globalThis,'setTimeout',() => 0);
  t.mock.method(window.mygo,'call',async (method,id) => {
    if (method === 'Terminal.ChannelList') return tabs;
    if (method === 'Terminal.PollChannels') return {id,primary:{status:{}},secondary:{status:{}}};
    calls.push([method,id]);
    if (method === 'Terminal.RemoveChannel') {
      if (calls.length <= 2) throw Error('request rejected');
      if (id === 752) return peer.promise;
      return null;
    }
    if (method === 'Terminal.AddChannel') return 754;
    throw Error(method);
  });
  await $('openChannels').click();
  t.after(() => { peer.resolve(null); dialog.close(); });
  for (let rejected = 0; rejected < 2; rejected++) {
    $('channelTabs').children[0].onclick();
    await remove.click();
    assert.match($('removedRecording').textContent, /#751.*未知/);
    dialog.close();
    await $('openChannels').click();
    assert.equal(remove.disabled, true);
  }
  $('channelKind').value = 'tcp';
  $('channelAddress').value = tabs[0].address;
  $('channelAddress').events.input();
  assert.equal(add.disabled, true);
  $('channelTabs').children[0].onclick();
  await remove.click();
  assert.equal($('channelTabs').children.length, 2);
  assert.equal(add.disabled, false);
  $('channelTabs').children[0].onclick();
  const pending = remove.click();
  await add.click();
  $('channelAddress').value = tabs[0].address;
  $('channelAddress').events.input();
  assert.equal(add.disabled, true);
  await add.events.click();
  assert.deepEqual(calls, [
    ['Terminal.RemoveChannel',751], ['Terminal.RemoveChannel',751], ['Terminal.RemoveChannel',751],
    ['Terminal.RemoveChannel',752], ['Terminal.AddChannel','tcp'],
  ]);
  peer.resolve(null);
  await pending;
  assert.equal($('extraName').textContent, '附加 #754');
  assert.equal(add.disabled, false);
});

for (const lost of ['add', 'remove and add']) {
  test('secondary RAW pending removal never targets a replacement after timeout of ' + lost, async t => {
    const dialog = $('channelDialog'), calls = [], address = '127.0.0.1:7610';
    let stale = lost === 'add';
    t.mock.method(globalThis,'setTimeout',() => 0);
    t.mock.method(window.mygo,'call',async (method,id) => {
      if (method === 'Terminal.ChannelList') {
        if (calls.length && stale) return [];
        return [{id:calls.length ? 762 : 761,kind:'tcp',address}];
      }
      if (method === 'Terminal.PollChannels') return {id,primary:{status:{}},secondary:{status:{}}};
      calls.push([method,id]);
      if (method === 'Terminal.RemoveChannel' && lost === 'add') return null;
      throw Error('timeout');
    });
    await $('openChannels').click();
    t.after(() => dialog.close());
    $('channelTabs').children[0].onclick();
    await $('removeChannel').click();
    $('channelKind').value = 'tcp';
    $('channelAddress').value = address;
    $('channelAddress').events.input();
    await $('addChannel').click();
    if (stale) {
      dialog.close();
      await $('openChannels').click();
      assert.equal($('channelTabs').children.length, 0);
      stale = false;
    }
    for (let i = 0; i < 2; i++) {
      dialog.close();
      await $('openChannels').click();
      assert.match($('channelTabs').children[0].textContent, /#762/);
      assert.equal($('extraName').textContent, '附加通道');
      await $('removeChannel').events.click();
    }
    assert.deepEqual(calls, [['Terminal.RemoveChannel',761], ['Terminal.AddChannel','tcp']]);
  });
}

async function primaryRecorder(t) {
  const { createPoll } = await import('../frontend/poll.js');
  t.mock.method(globalThis, 'setTimeout', () => 0);
  initUI({ settings: { rules: [], highlights: [] }, revision: 1 });
  $('status').parentElement = new Element();
  $('kind').value = 'tcp-client';
  const active = { active: true, path: 'a.raw', bytes: 5 };
  const frame = {
    status: { state: 'DISCONNECTED' }, recording: active, recordingId: 81, recordingFinished: false,
    revision: 1, remote: { mcp: { mode: 'control' }, link: pollLink, policy: pollPolicy, reset: pollReset },
  };
  const gate = Promise.withResolvers(), actions = [];
  t.mock.method(window.mygo, 'call', (method, ...args) => {
    if (method === 'Terminal.Poll') {
      if (!state.reply) throw Error('poll failed');
      return state.reply;
    }
    actions.push([method, ...args]);
    return gate.promise;
  });
  const state = { poll: createPoll(() => {}), reply: frame, frame, gate, actions };
  return state;
}

test('primary RAW stop uses the displayed writer, discards stale polls and waits for a fresh status', async t => {
  const state = await primaryRecorder(t);
  const { frame, gate, actions, poll } = state;
  const late = Promise.withResolvers();
  await poll();
  const stopping = $('record').click();
  assert.deepEqual(actions, [['Terminal.StopRecording', 81]]);
  await poll();
  assert.equal($('record').disabled, true);
  await $('record').click();
  state.reply = late.promise;
  const waiting = poll();
  gate.resolve();
  await stopping;
  late.resolve(frame);
  await waiting;
  assert.equal($('record').disabled, true);
  assert.equal(actions.length, 1);
  state.reply = { ...frame, recordingId: 82, recording: { ...frame.recording, path: 'b.raw' } };
  await poll();
  assert.match($('recordState').textContent, /b\.raw/);
  await $('record').click();
  assert.deepEqual(actions[1], ['Terminal.StopRecording', 82]);
});

test('primary RAW disables actions on invalid status, poll failure, import and drain', async t => {
  const state = await primaryRecorder(t);
  const { frame, gate, actions, poll } = state;
  gate.resolve();
  const blocked = async () => {
    await poll();
    assert.equal($('record').disabled, true);
    await $('record').events.click();
    assert.deepEqual(actions, []);
  };
  for (const id of [undefined, 0, -1, 1.5, Number.MAX_SAFE_INTEGER + 1]) {
    frame.recordingId = id;
    await blocked();
  }
  frame.recordingId = 91;
  await poll();
  assert.equal($('record').disabled, false);
  state.reply = null;
  await blocked();
  state.reply = frame;
  frame.recording.active = false;
  frame.recordingFinished = false;
  await blocked();
  assert.match($('recordState').textContent, /收尾中/);
  frame.recordingFinished = true;
  frame.status.state = 'IMPORTING';
  await blocked();
  frame.status.state = 'DISCONNECTED';
  await poll();
  assert.match($('recordState').textContent, /已停止/);
  await $('record').click();
  assert.deepEqual(actions, [['Terminal.Record']]);
});

test('primary RAW ignores a late stop error after replacement', async t => {
  const { frame, gate, poll } = await primaryRecorder(t);
  await poll();
  const stopping = $('record').click();
  frame.recordingId++;
  frame.recording.path = 'b.raw';
  await poll();
  $('noticeText').textContent = 'new notice';
  gate.reject(Error('stale stop'));
  await stopping;
  assert.equal($('noticeText').textContent, 'new notice');
  assert.match($('recordState').textContent, /b\.raw/);
});

test('primary RAW ignores a late stop error across a failed poll and same-writer recovery', async t => {
  const state = await primaryRecorder(t);
  const { frame, gate, poll, actions } = state;
  await poll();
  const stopping = $('record').click();
  state.reply = null;
  await poll();
  state.reply = frame;
  await poll();
  assert.equal($('record').disabled, true);
  await $('record').events.click();
  assert.deepEqual(actions, [['Terminal.StopRecording', 81]]);
  $('noticeText').textContent = 'recovered';
  gate.reject(Error('old receipt'));
  await stopping;
  assert.equal($('noticeText').textContent, 'recovered');
  assert.equal($('record').disabled, true);
  await poll();
  assert.equal($('record').disabled, false);
});

test('primary RAW permits a first recording after a valid empty poll', async t => {
  const { frame, gate, poll, actions } = await primaryRecorder(t);
  frame.recording = { active: false, path: '', bytes: 0 };
  frame.recordingId = 0;
  await poll();
  const starting = $('record').click();
  await poll();
  assert.equal($('record').disabled, true);
  await $('record').events.click();
  assert.deepEqual(actions, [['Terminal.Record']]);
  gate.resolve();
  await starting;
  assert.equal($('record').disabled, true);
});

test('desktop clear guards recovered, paused and replaced targets against delayed receipts', async t => {
  const { syncClearTarget } = await import('../frontend/terminal.js');
  resume();
  const target = { sessionId: 31, connectionId: 47, sourceId: 88, status: { at: 'first' } };
  const gate = Promise.withResolvers(), seen = [];
  t.mock.method(window.mygo, 'call', (method, ...args) => {
    seen.push([method, ...args]);
    return gate.promise;
  });
  syncClearTarget(target);
  const old = $('clear').click();
  syncClearTarget();
  assert.equal($('clear').disabled, true);
  syncClearTarget(target);
  await $('clear').events.click();
  assert.deepEqual(seen, [['Terminal.Clear', 31, 47, 88]]);
  await $('pause').click();
  syncClearTarget({ ...target, connectionId: 48 });
  assert.equal($('clear').disabled, true);
  resume();
  syncClearTarget({ ...target, connectionId: 48 });
  assert.equal($('clear').disabled, false);
  $('filter').value = 'new search';
  gate.resolve();
  await old;
  assert.equal($('filter').value, 'new search');
  resume();
  syncClearTarget();
});

test('desktop clear keeps post-clear rows and new bookmarks while retiring untouched old marks', async t => {
  const { syncClearTarget, resetView } = await import('../frontend/terminal.js');
  const target = { sessionId: 1, connectionId: 1, sourceId: 11, status: { at: 'now' } };
  let gate;
  t.mock.method(window.mygo, 'call', () => gate.promise);
  const frame = id => ({
    stats: { rx: 0, tx: 0, memory: 1, lines: 1, evicted: 0, droppedBytes: 0 },
    version: id, lastId: id, epoch: id, partial: '', partialHex: '',
    lines: [{ id, time: '', text: 'new', hex: '41' }],
  });
  async function mark(id) {
    await $('bookmarks').click();
    $('bookmarkLine').value = String(id);
    await $('bookmarkForm').events.submit({ preventDefault() {} });
    $('bookmarkDialog').close();
  }
  for (const newBookmark of [false, true]) {
    resetView();
    syncClearTarget(target);
    gate = Promise.withResolvers();
    updateFrame(frame(1), pollRequest());
    if (!newBookmark) await mark(1);
    const old = $('clear').click();
    syncClearTarget(target);
    updateFrame(frame(2), pollRequest());
    if (newBookmark) await mark(2);
    assert.equal($('bookmarkList').childElementCount, 1);
    gate.resolve();
    await old;
    assert.equal($('bookmarkList').childElementCount, newBookmark ? 1 : 0);
    assert.equal($('rows').childElementCount, 1);
  }
  resetView();
  syncClearTarget();
});

test('desktop clear distinguishes idle imports with identical timestamps', async t => {
  const { syncClearTarget } = await import('../frontend/terminal.js');
  resume();
  const target = { sessionId: 0, connectionId: 0, status: { at: 'same' } };
  const gate = Promise.withResolvers(), seen = [];
  t.mock.method(window.mygo, 'call', (method, ...args) => {
    seen.push([method, ...args]);
    return gate.promise;
  });
  syncClearTarget(target);
  assert.equal($('clear').disabled, true);
  syncClearTarget({ ...target, sourceId: 5 });
  const old = $('clear').click();
  syncClearTarget({ ...target, sourceId: 7 });
  assert.equal($('clear').disabled, false);
  $('filter').value = 'second import';
  gate.resolve();
  await old;
  assert.equal($('filter').value, 'second import');
  await $('clear').click();
  assert.deepEqual(seen, [['Terminal.Clear', 0, 0, 5], ['Terminal.Clear', 0, 0, 7]]);
  syncClearTarget();
});

test('desktop clear retires only pre-clear bookmarks once, in either delivery order', async t => {
  const { resetView, syncClearTarget, inspectCapture, commitView, terminalState } = await import('../frontend/terminal.js');
  const target = { sessionId: 1, connectionId: 1, sourceId: 25 };
  const row = id => ({ id, time: '', text: 'next', hex: '41' });
  const ids = () => $('bookmarkList').children.map(item => Number(item.firstChild.textContent.split(' ')[1]));
  async function mark(id) {
    await $('bookmarks').click();
    $('bookmarkLine').value = String(id);
    await $('bookmarkForm').events.submit({ preventDefault() {} });
    $('bookmarkDialog').close();
  }
  let version = 100;
  function frame(lines, cleared) {
    updateFrame({
      version: ++version, lastId: lines.at(-1) ?? cleared.through, epoch: version, cleared,
      stats: { rx: 0, tx: 0, memory: 1, lines: lines.length, evicted: 0, droppedBytes: 0 },
      lines: lines.map(row), partial: '', partialHex: '',
    }, pollRequest());
  }
  for (const scenario of ['capacity', 'jump', 'pause', 'search', 'snapshot', 'queued', 'dialog', 'format', 'failure']) {
    await t.test(scenario, async sub => {
      resetView();
      syncClearTarget(target);
      sub.after(() => { resetView(); syncClearTarget(); });
      const ack = Promise.withResolvers(), jump = Promise.withResolvers();
      sub.mock.method(window.mygo, 'call', name => name === 'Terminal.Clear' ? ack.promise : jump.promise);
      const old = scenario === 'capacity' ? Array.from({ length: 64 }, (_, i) => i + 1) : [1];
      frame(old);
      for (const id of old) await mark(id);
      const pending = $('clear').click();
      sub.after(async () => { ack.resolve(); jump.resolve({ lines: [] }); await pending; });
      const cleared = { version: version + 1, through: old.at(-1) };
      let late;
      if (scenario === 'jump') {
        await $('bookmarks').click();
        late = $('bookmarkList').firstChild.firstChild.onclick();
      }
      if (scenario === 'pause') await $('pause').click();
      if (['queued', 'dialog', 'format', 'failure'].includes(scenario)) {
        frame([1, 2]); // Highlight epoch changed, but no clear yet.
        if (scenario === 'format') await $('hex').click();
        if (scenario === 'dialog') await $('bookmarks').click();
        else await mark(2);
        assert.deepEqual(ids(), scenario === 'dialog' ? [1] : [1, 2]);
        if (scenario === 'failure') {
          ack.reject(Error('replaced'));
          await pending;
          assert.deepEqual(ids(), [1, 2]);
          return;
        }
        cleared.through = 2;
        cleared.version = ++version;
      } else if (scenario === 'search') {
        commitView({ search: { text: 'next' } }, { lines: [row(2)], count: 1, scanned: 1, offset: 0 });
        await mark(2);
      } else {
        frame(scenario === 'snapshot' ? [] : [65], cleared);
        assert.deepEqual(ids(), []);
        if (scenario === 'capacity') await mark(65);
        if (scenario === 'snapshot') {
          inspectCapture(capture(51, 0, 0));
          await mark(1);
        }
      }
      ack.resolve(cleared);
      await pending;
      if (['queued', 'dialog', 'format'].includes(scenario)) {
        if (scenario === 'format') {
          assert.equal(terminalState().format, 'hex');
          await $('ascii').click();
        }
        if (scenario === 'dialog') {
          assert.equal($('bookmarkDialog').open, true);
          $('bookmarkDialog').close();
        }
        assert.equal($('rows').childElementCount, 0);
        await mark(2);
        frame([3], cleared);
      }
      if (late) {
        jump.resolve({ lines: [row(1)], count: 1, offset: 0, scanned: 1 });
        await late;
        assert.equal(Number($('rows').firstChild.dataset.line), 65);
      }
      if (scenario === 'pause') {
        assert.equal(pollRequest().args[3], true);
        assert.equal($('rows').firstChild.classList.contains('bookmarked'), false);
      }
      if (scenario === 'search') {
        assert.equal($('filter').value, 'next');
        assert.deepEqual(ids(), [2]);
        frame([2], cleared);
      }
      if (scenario === 'snapshot') frame([], cleared);
      assert.deepEqual(ids(), ({ capacity: [65], search: [2], snapshot: [1] })[scenario] ?? []);
    });
  }
});

test('secondary multiline paste still requires a target-specific preview and explicit send', async t => {
  const { seen } = await secondaryDraft(t, () => ({ bytes: 3, hex: '7B 0A 7D' }));
  const field = $('extraInput');
  $('extraEnding').value = 'raw';
  field.selectionStart = field.selectionEnd = 0;
  field.setRangeText = text => { field.value = text; };
  await field.events.paste({ type: 'paste', cancelable: true, clipboardData: { getData: () => '{\r\n}' }, preventDefault() {} });
  assert.equal(field.value, '{\n}');
  await $('extraSend').click();
  assert.deepEqual(seen, []);
  await confirmExtra();
  assert.deepEqual(seen, [['Terminal.PreviewSend', '{\n}', 'ascii', 'raw'], ['Terminal.SendChannel', 38, 9, '{\n}', 'ascii', 'raw']]);
});

test('USB channel selection requires a fresh unique device and a valid independent line format', async t => {
  const root = $('root').dataset, previous = root.os;
  root.os = 'windows';
  $('channelBaud').value = '115200';
  $('channelKind').value = 'tcp';
  initChannels();
  t.after(() => {
    $('channelDialog').close();
    $('channelKind').value = 'tcp';
    root.os = previous;
  });
  const pending = Promise.withResolvers(), adds = [];
  const good = { name:'COM7', serial:'adapter-A', binding:'a'.repeat(64) };
  let scan = pending.promise;
  t.mock.method(window.mygo, 'call', async (method, ...args) => {
    if (method === 'Terminal.ChannelList') return [];
    if (method === 'Terminal.PollChannels') return {
      id:args[0], primary:{ status:{ state:'CONNECTED', endpoint:'COM6' } },
      secondary:{ status:{ state:'CONNECTING' } },
    };
    if (method === 'Terminal.PortDetails') return scan;
    adds.push([method, ...args]);
    if (method === 'Terminal.AddSerialChannel') return 42;
    throw Error(method);
  });
  await $('openChannels').click();
  const kind = $('channelKind'), port = $('channelPort'), add = $('addChannel');
  kind.value = 'serial';
  const old = kind.events.change();
  assert.ok(add.disabled && port.disabled);
  $('channelDialog').close();
  scan = [{name:'COM6', serial:'primary', binding:'b'.repeat(64)}, good,
    {name:'COM8', serial:'duplicate', binding:'c'.repeat(64)},
    {name:'COM9', serial:'duplicate', binding:'c'.repeat(64)},
    {name:'COM10', displayOnly:true, serial:'passive', binding:'d'.repeat(64)}];
  await $('openChannels').click();
  pending.resolve([{ ...good, name:'COM99' }]);
  await old;
  await nextTurn();
  assert.deepEqual(port.children.map(o => o.disabled), [true, true, false, true, true, true]);
  assert.equal(port.value, '');
  assert.ok(add.disabled && $('channelHost').hidden);
  $('channelBaud').value = '9600';
  $('channelEncoding').value = 'gbk';
  $('channelDataBits').value = '7';
  $('channelParity').value = 'even';
  $('channelStopBits').value = '2';
  for (const name of ['COM6','COM8','COM9','COM10','COM99']) {
    port.value = name;
    port.events.change();
    assert.ok(add.disabled);
  }
  port.value = 'COM7';
  port.events.change();
  assert.ok(!add.disabled);
  await $('refreshChannelPorts').click();
  assert.equal(port.value, '');
  assert.ok(add.disabled);
  port.value = 'COM7';
  port.events.change();
  $('channelBaud').value = '12000001';
  $('channelBaud').events.input({});
  assert.ok(add.disabled && !$('channelBaudError').hidden);
  $('channelBaud').value = '9600';
  $('channelBaud').events.input({});
  await add.click();
  await nextTurn();
  assert.deepEqual(adds, [['Terminal.AddSerialChannel', 'COM7', good.binding, 'gbk',
    { baud:9600, dataBits:7, parity:'even', stopBits:'2' }]]);
  assert.match($('channelTabs').firstChild.textContent, /#42 .*COM7 · 9600 · 7E2/);
  assert.equal(port.value, '');
  assert.ok(add.disabled && port.children[2].disabled);
});

test('macOS keeps USB metadata passive in the secondary channel dialog', () => {
  const root = $('root').dataset, previous = root.os;
  root.os = 'darwin';
  initChannels();
  root.os = previous;
  assert.ok($('channelSerialKind').hidden && $('channelSerialKind').disabled);
});
