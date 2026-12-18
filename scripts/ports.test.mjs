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

test('delayed refresh cannot submit a stale port or a display label', async () => {
  const nodes = new Map();
  class Node {
    value = '';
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
  const sent = [];
  let devices = [a];
  globalThis.window = Object.assign(new Node(), { mygo: {
    preferences: {}, on() {},
    call(method, config) {
      if (method === 'Terminal.PortDetails') return devices;
      sent.push([method, config.port]);
    },
  } });
  get('kind').value = 'serial';
  const { initUI } = await import('../frontend/ui.js');
  const { initConnections } = await import('../frontend/connection.js');
  initUI({ settings: { highlights: [], profiles: [] } });
  initConnections({});
  await new Promise(setImmediate);
  const submit = () => get('connectionForm').events.submit({ preventDefault() {} });
  const pending = Promise.withResolvers();
  devices = pending.promise;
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
