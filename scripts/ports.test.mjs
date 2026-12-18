import assert from 'node:assert/strict';
import { test } from 'node:test';
import { portLabel, scanPorts } from '../frontend/ports.js';

const a = { name: 'COM7', product: 'CP210x', vid: '10C4', pid: 'EA60', serial: 'board-A82E4', interface: '00' };
const b = { ...a, name: 'COM10', serial: 'board-B82E4' };
test('first scan and newly visible candidates preserve port values and natural order', () => {
  const first = scanPorts(null, [b, a], '');
  assert.deepEqual(first.ports.map(p => p.name), ['COM7', 'COM10']);
  assert.equal(first.selected, '');
  assert.doesNotMatch(portLabel(first.ports[0]), /新插入|board-A/);
  assert.match(portLabel(first.ports[0]), /COM7.*CP210x.*82E4.*00/);
  const next = scanPorts(first.ports, [a, b, { name: 'COM20' }], 'COM7');
  assert.match(portLabel(next.ports[0]), /新插入.*COM20.*身份未确认/);
  assert.equal(next.selected, 'COM7');
});
test('reuse of COM number, PID change, interface change and loss require reselection', () => {
  for (const change of [{ serial: b.serial }, { pid: '0001' }, { interface: '01' }, { serial: '' }]) {
    const next = scanPorts([a], [{ ...a, ...change }], a.name);
    assert.equal(next.selected, '');
    assert.match(portLabel(next.ports[0]), /变化/);
  }
  assert.equal(scanPorts([a,b], [b], a.name).selected, '');
  assert.equal(scanPorts([], [a], a.name).selected, '');
  assert.equal(scanPorts([a], [], '@manual').selected, '@manual');
  assert.equal(scanPorts(null, [], '/custom/path').selected, '/custom/path');
});
test('missing and duplicated identities stay unconfirmed', () => {
  const next = scanPorts(null, [a, { ...a, name: 'COM8' }, { ...b, serial: '' }], '');
  for (const p of next.ports) assert.match(portLabel(p), /身份未确认/);
  const pair = scanPorts(null, [a, { ...a, name: 'COM8', interface: '01' }], '');
  for (const p of pair.ports) assert.doesNotMatch(portLabel(p), /身份未确认/);
});
test('a previously distinct adapter now has a duplicate and needs manual selection', () => {
  const first = scanPorts(null, [a], '');
  const next = scanPorts(first.ports, [a, { ...a, name: 'COM8' }], a.name);
  assert.equal(next.selected, '');
  assert.equal(scanPorts(next.ports, next.ports, a.name).selected, a.name);
});

async function mockConnections() {
  const nodes = new Map();
  class Node {
    value = '';
    parentElement = { dataset: {} };
    options = [{}];
    dataset = {};
    style = { setProperty() {} };
    classList = { add() {}, toggle() {}, contains() { return false; } };
    events = {};
    addEventListener(type, fn) { this.events[type] = fn; }
    querySelector() { return null; }
    querySelectorAll() { return []; }
    setAttribute() {}
    replaceChildren(...items) { this.options = items; }
    append(el) { this.firstChild = el; }
    add() {}
    prepend() {}
  }
  const get = (id) => {
    if (!nodes.has(id)) nodes.set(id, new Node());
    return nodes.get(id);
  };
  const button = get('serial');
  button.parentElement = { querySelectorAll: () => [button], querySelector: () => get('thumb') };
  globalThis.document = Object.assign(new Node(), {
    documentElement: get('root'), getElementById: get, createElement: () => new Node(), createElementNS: () => new Node(),
    querySelector: (s) => s.startsWith('[data-kind') ? button : null, dispatchEvent() {},
  });
  globalThis.Option = class { constructor(text, value) { Object.assign(this, { text, value }); } };
  globalThis.matchMedia = () => new Node();
  globalThis.cancelAnimationFrame = () => {};
  const sent = [], configs = [];
  let release;
  let devices = [a];
  globalThis.window = Object.assign(new Node(), { mygo: {
    preferences: {}, on() {},
    call(method, config, at) {
      if (method === 'Terminal.ReleaseSerial') return release(config, at);
      if (method === 'Terminal.PortDetails') return devices;
      configs.push(config);
      sent.push([method, config.port]);
    },
  } });
  get('kind').value = 'serial';
  const { initUI } = await import('../frontend/ui.js');
  const { initConnections, connectionStatus } = await import('../frontend/connection.js');
  initUI({ settings: { highlights: [], profiles: [] } });
  initConnections({});
  await new Promise(setImmediate);
  return { get, sent, configs, connectionStatus, setDevices(value) { devices = value; }, onRelease(fn) { release = fn; } };
}

const mock = await mockConnections();
test('delayed refresh cannot submit a stale port or a display label', async () => {
  const { get, sent, setDevices } = mock;
  const submit = () => get('connectionForm').events.submit({ preventDefault() {} });
  const pending = Promise.withResolvers();
  setDevices(pending.promise);
  get('ports').value = a.name;
  const refresh = get('refreshPorts').events.click();
  await submit();
  assert.deepEqual(sent, []);
  pending.resolve([{ ...b, name: a.name }]);
  await refresh;
  assert.equal(get('ports').value, '');
  get('ports').value = get('ports').options[1].value;
  await submit();
  assert.deepEqual(sent, [['Terminal.Connect', 'COM7']]);
});

test('release waits for confirmation and clears the port without scheduling a connect', async () => {
  const { get, sent, connectionStatus, onRelease } = mock;
  const status = { state: 'DISCONNECTED', endpoint: 'COM7', at: 'attempt-1', error: 'unplugged', retryAt: Date.now() + 1000 };
  const pending = Promise.withResolvers();
  const calls = [];
  onRelease((...args) => { calls.push(args); return pending.promise; });
  get('ports').value = a.name;
  connectionStatus(status, {}, true);
  assert.equal(get('releaseSerial').hidden, false);
  const count = sent.length;
  const click = get('releaseSerial').events.click();
  assert.deepEqual(calls, [['COM7', 'attempt-1']]);
  assert.equal(get('ports').value, a.name);
  pending.resolve();
  await click;
  connectionStatus(status, {}, false); // last poll can arrive after the command
  connectionStatus({ ...status, retryAt: 0, error: '' }, {}, false);
  assert.equal(get('releaseSerial').hidden, true);
  assert.equal(get('ports').value, '');
  assert.equal(get('releaseNotice').hidden, false);
  assert.equal(sent.length, count);
});

test('release is unavailable for TCP and a failed release cannot claim success', async () => {
  const { get, connectionStatus, onRelease } = mock;
  const status = { state: 'CONNECTING', endpoint: 'COM7', at: 'attempt-2', error: '' };
  get('kind').value = 'tcp-client';
  connectionStatus(status, {}, true);
  assert.equal(get('releaseSerial').hidden, true);
  get('kind').value = 'serial';
  get('ports').value = a.name;
  connectionStatus(status, {}, true);
  onRelease(() => { throw new Error('TX_BUSY'); });
  await get('releaseSerial').events.click();
  assert.equal(get('ports').value, a.name);
  assert.equal(get('releaseNotice').hidden, true);
  assert.equal(get('noticeText').textContent, 'TX_BUSY');
});

test('bound settings survive profile load, COM replacement and explicit port migration', async () => {
  const { get, connectionStatus, configs, setDevices } = mock;
  const { applyConfig } = await import('../frontend/connection.js');
  const first = { ...a, binding: 'a'.repeat(64) };
  const second = { ...b, binding: 'b'.repeat(64), name: a.name };
  const submit = () => get('connectionForm').events.submit({ preventDefault() {} });
  setDevices([first]);
  connectionStatus({ state: 'DISCONNECTED', error: '' }, {}, true);
  await new Promise(setImmediate);
  applyConfig({ kind: 'serial', port: a.name, serialBinding: first.binding, baud: 115200, parity: 'none' });
  await new Promise(setImmediate);
  assert.equal(get('bindSerial').checked, true);
  await submit();
  assert.equal(configs.at(-1).serialBinding, first.binding);
  const count = configs.length;
  setDevices([second, { ...first, name: 'COM12' }]);
  await get('refreshPorts').events.click();
  get('ports').value = a.name;
  await get('ports').events.change();
  await submit();
  assert.equal(configs.length, count);
  assert.equal(get('bindSerial').checked, true);
  get('ports').value = 'COM12';
  await get('ports').events.change();
  await submit();
  assert.equal(configs.at(-1).port, 'COM12');
  assert.equal(configs.at(-1).serialBinding, first.binding);
  get('bindSerial').checked = false;
  await get('bindSerial').events.change();
  await submit();
  assert.equal(configs.at(-1).serialBinding, undefined);
  get('bindSerial').checked = true;
  await get('bindSerial').events.change();
  await submit();
  assert.equal(configs.at(-1).serialBinding, first.binding);
});

test('unknown sibling interface or duplicate port name cannot disambiguate USB identity', () => {
  for (const sibling of [{ ...a, name: 'COM8', interface: '' }, { ...b, name: a.name }]) {
    const scan = scanPorts(null, [a, sibling], '');
    assert.ok(scan.ports.every(p => p.uncertain));
  }
});

test('bound release waits for explicit resume and distinguishes silence from first data', async () => {
  const { get, connectionStatus, onRelease, sent, setDevices } = mock;
  const { applyConfig } = await import('../frontend/connection.js');
  const device = { ...a, binding: 'a'.repeat(64) };
  const config = { kind: 'serial', port: a.name, serialBinding: device.binding, baud: 115200, parity: 'none' };
  setDevices([device]);
  applyConfig(config);
  await new Promise(setImmediate);
  const status = { state: 'CONNECTED', endpoint: a.name, at: new Date().toISOString(), error: '' };
  connectionStatus(status, {}, true);
  onRelease(() => {});
  await get('releaseSerial').events.click();
  const count = sent.length;
  setDevices([{ ...device, name: 'COM12' }]);
  const released = { ...status, state: 'DISCONNECTED', at: 'released', releasedAtMs: 1000, canResume: true };
  connectionStatus(released, {}, true);
  await new Promise(setImmediate);
  assert.equal(get('ports').value, '');
  assert.equal(get('connectText').textContent, '恢复监听');
  assert.equal(sent.length, count);
  get('ports').value = 'COM12';
  await get('ports').events.change();
  await get('connectionForm').events.submit({ preventDefault() {} });
  assert.deepEqual(sent.at(-1), ['Terminal.ResumeSerial', 'COM12']);
  const live = { ...status, endpoint: 'COM12', releasedAtMs: 1000, resumedAtMs: 3250 };
  connectionStatus(live, {}, true);
  assert.match(get('resumeTiming').textContent, /2\.250.*等待/);
  connectionStatus({ ...live, firstRxAtMs: 3300 }, {}, false);
  assert.match(get('resumeTiming').textContent, /首.*50 ms/);
  connectionStatus({ state: 'DISCONNECTED', error: '' }, {}, true);
  assert.equal(get('resumeTiming').hidden, true);
});
