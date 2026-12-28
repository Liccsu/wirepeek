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
    removeAttribute() {}
    setCustomValidity(message) { this.error = message; }
    get validity() { return { customError: !!this.error }; }
    get validationMessage() { return this.error; }
    replaceChildren(...items) { this.options = items; }
    append(el) { this.firstChild ??= el; this.lastChild = el; }
    focus() {}
    select() {}
    setSelectionRange() {}
    showModal() { this.open = true; }
    close() { this.open = false; }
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
      if (method === 'Terminal.Reconnect') {
        configs.push(at);
        sent.push([method, config]);
        return;
      }
      configs.push(config);
      sent.push([method, config.port]);
    },
  } });
  get('kind').value = 'serial';
  get('rttBackend').value = 'jlink';
  get('reconnectMs').value = '1500';
  get('keepalive').value = '15';
  get('idleTimeout').value = '0';
  get('baudPreset').options = ['9600', '115200', '250000', 'custom'].map(value => ({ value }));
  get('baudPreset').value = get('baud').value = '115200';
  get('baud').hidden = get('baud').disabled = true;
  const { initUI } = await import('../frontend/ui.js');
  const { initConnections, connectionStatus } = await import('../frontend/connection.js');
  initUI({ settings: { highlights: [], profiles: [] } });
  initConnections({os: 'windows', arch: 'amd64', bundled: true, jlinkRuntime: { name: 'JLinkARM.dll · 32 位' }, rttDevices: [
    { name: 'GD32F307ZG', kib: 96 }, { name: 'STM32F103C8', kib: 20 },
  ]});
  await new Promise(setImmediate);
  return { get, sent, configs, connectionStatus, setDevices(value) { devices = value; }, onRelease(fn) { release = fn; } };
}

const mock = await mockConnections();
// The Go config always includes these numeric fields, even when zero.
const defaultTimes = { reconnectMs: 1500, keepAliveSeconds: 15, idleTimeoutSeconds: 0 };
test('Windows x64 defaults to native J-Link without selecting a specific chip', () => {
  assert.equal(mock.get('rttBackend').value, 'native');
  assert.equal(mock.get('rttDevice').value, '');
});

// No open has been submitted by this window yet. A desktop session
// already in progress must load its configuration before enabling writes.
test('desktop profile restores an existing local session on first poll', async () => {
  globalThis.ResizeObserver = class { observe() {} };
  const { syncRemote } = await import('../frontend/mcp.js');
  const { get, connectionStatus } = mock;
  const remote = { mcp: { mode: 'off' }, link: 0, policy: 0, reset: 0 };
  const status = { state: 'CONNECTED', endpoint: 'COM7', error: '', at: new Date().toISOString() };
  const frame = { status, localSession: true, sessionId: 12, connectionId: 13, sourceId: 14 };
  const original = window.mygo.call, calls = [];
  window.mygo.call = (method, ...args) => {
    if (method === 'Terminal.PortDetails') return original(method, ...args);
    if (method === 'Terminal.Connect') throw Error('LINK_BUSY');
    calls.push([method, ...args]);
    return { ...defaultTimes, kind: 'serial', port: 'COM7', baud: 115200, parity: 'none',
      dataBits: 8, stopBits: '1', dtr: true, rts: false, reconnect: false };
  };
  try {
    const changed = await syncRemote(remote, null, undefined, frame);
    connectionStatus(status, {}, changed, 13, 12, false);
    await get('applySignals').events.click();
    assert.deepEqual(calls, [['Terminal.LinkConfig', 12, 13, 14], ['Terminal.Signals', 13, true, false]]);
    await syncRemote(remote);
    await serialDraft(9600);
    await get('connectionForm').events.submit({ preventDefault() {} });
    assert.equal(get('noticeText').textContent, 'LINK_BUSY');
    assert.equal(await syncRemote(remote, null, undefined, frame), true);
    assert.equal(get('baudPreset').value, '115200');
  } finally {
    window.mygo.call = original;
    connectionStatus({ state: 'DISCONNECTED', error: '' }, {}, false);
    await syncRemote(remote);
    await new Promise(setImmediate);
  }
});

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
  assert.equal(get('linkSettings').disabled, true);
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
  applyConfig({ ...defaultTimes, kind: 'serial', receiveEncoding: 'gbk', port: a.name, serialBinding: first.binding, baud: 115200, parity: 'none' });
  await new Promise(setImmediate);
  assert.equal(get('bindSerial').checked, true);
  await submit();
  assert.equal(configs.at(-1).receiveEncoding, 'gbk');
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
  const config = { ...defaultTimes, kind: 'serial', port: a.name, serialBinding: device.binding, baud: 115200, parity: 'none' };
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

test('a remote profile replacement or deletion cannot inherit the current commands', async () => {
  const { get } = mock;
  const { prefs } = await import('../frontend/ui.js');
  const { resetSendOptions } = await import('../frontend/send.js');
  const profile = { name: 'A', config: { kind: 'tcp-client', address: 'localhost:1' } };
  prefs.profiles = [profile];
  resetSendOptions('A');
  get('sendText').value = 'erase';
  prefs.profiles = [{ ...profile, config: { ...profile.config, address: 'localhost:2' } }];
  await document.events.settingschange();
  assert.equal(get('sendText').value, '');
  resetSendOptions('A');
  get('sendText').value = 'status';
  prefs.profiles = [];
  await document.events.settingschange();
  assert.equal(get('sendText').value, '');
});

test('a replacement TCP peer cannot inherit a draft', () => {
  const { get, connectionStatus } = mock;
  get('kind').value = 'tcp-server';
  const live = { state: 'CONNECTED', at: new Date().toISOString(), error: '', endpoint: '127.0.0.1:5000', peer: '127.0.0.1:1111' };
  connectionStatus(live, {}, true);
  get('sendText').value = 'write';
  connectionStatus({ ...live, peer: '127.0.0.1:1112' }, {}, false);
  assert.equal(get('sendText').value, '');
});

test('favorites persist only by choice and restore CRC without a write', async () => {
  const { get, sent } = mock;
  const ui = await import('../frontend/ui.js');
  const { initSend, resetSendOptions, sendStatus } = await import('../frontend/send.js');
  ui.prefs.profiles = [{ name: 'A', config: { kind: 'tcp-client', address: 'localhost:1' } }];
  initSend();
  resetSendOptions('A');
  sendStatus(true, 42);
  get('sendText').value = '01 03';
  get('sendMode').value = 'hex';
  get('ending').value = 'raw';
  await get('crcButton').events.click();
  get('crcEnabled').checked = true;
  get('crcOrder').value = 'little';
  await get('crcForm').events.submit({ preventDefault() {} });
  await get('sendForm').events.submit({ preventDefault() {} });
  assert.equal(ui.prefs.profiles[0].commands, undefined);
  const count = sent.length;
  await get('history').events.click();
  await get('historyList').options[0].lastChild.onclick();
  assert.equal(ui.prefs.profiles[0].commands[0].crc.order, 'little');
  assert.equal(get('historyList').options[0].lastChild.disabled, true);
  resetSendOptions('A');
  assert.equal(get('history').disabled, false);
  await get('history').events.click();
  get('favoriteList').options[0].firstChild.onclick();
  assert.equal(get('sendText').value, '01 03');
  assert.equal(get('sendSize').textContent, '4 B');
  await get('history').events.click();
  await get('favoriteList').options[0].lastChild.onclick();
  assert.deepEqual(ui.prefs.profiles[0].commands, []);
  assert.deepEqual(sent.slice(count).map(([method]) => method), ['Terminal.SaveSettings', 'Terminal.SaveSettings']);
});

test('TCP client disconnect clears draft but keeps favorites for the configured endpoint', async () => {
  const { get, connectionStatus } = mock;
  const ui = await import('../frontend/ui.js');
  const { resetSendOptions } = await import('../frontend/send.js');
  get('kind').value = 'tcp-client';
  ui.prefs.profiles[0].commands = [{ mode: 'ascii', data: 'status', ending: 'raw' }];
  resetSendOptions('A');
  const live = { state: 'CONNECTED', at: new Date().toISOString(), error: '', peer: '127.0.0.1:1' };
  connectionStatus(live, {}, true);
  get('sendText').value = 'write';
  connectionStatus({ state: 'DISCONNECTED', error: '' }, {}, true);
  assert.equal(get('sendText').value, '');
  assert.equal(get('history').disabled, false);
});

test('passive macOS descriptions cannot authorize serial binding even without the other alias', () => {
  const item = { ...a, name: '/dev/cu.bridge', displayOnly: true };
  const first = scanPorts(null, [item], '');
  const label = portLabel(first.ports[0]);
  assert.match(label, /82E4.*接口 00.*身份未确认/);
  assert.doesNotMatch(label, /board-/);
  assert.equal(scanPorts(first.ports, [{ ...item, serial: b.serial }], item.name).selected, '');
  assert.equal(scanPorts(first.ports, [{ name: item.name }], item.name).selected, '');
});

test('multiline endpoints never connect or enter a profile as a joined address or port', async () => {
  const { get, configs, connectionStatus } = mock;
  const { applyConfig } = await import('../frontend/connection.js');
  connectionStatus({ state: 'DISCONNECTED', error: '' }, {}, true);
  get('connectionForm').reportValidity = () => true;
  for (const kind of ['tcp-client', 'tcp-server', 'rtt', 'serial']) {
    const serial = kind === 'serial';
    applyConfig({ ...defaultTimes, kind, address: 'localhost:1', port: 'COM7', baud: 115200, rtt: { backend: 'socket' } });
    await new Promise(setImmediate);
    if (serial) {
      get('ports').value = '@manual';
      await get('ports').events.change();
    }
    const field = get(serial ? 'port' : 'address');
    const data = serial ? 'COM1\n2' : '127.0.0.1:71\r\n50';
    for (const source of ['paste', 'drop', 'beforeinput']) {
      field.value = serial ? 'COM7' : 'localhost:1';
      get('sendText').value = 'old command';
      const mark = configs.length;
      let prevented = false;
      await field.events[source]?.({ data, clipboardData: { getData: () => data },
        dataTransfer: { getData: () => data }, preventDefault() { prevented = true; } });
      if (!prevented) field.value = data.replace(/[\r\n]/g, '');
      await get('connectionForm').events.submit({ preventDefault() {} });
      await get('saveProfile').events.click();
      assert.equal(configs.length, mark, kind + ' ' + source);
      assert.ok(!get('profileDialog').open);
      assert.equal(field.value, '');
      assert.equal(get('sendText').value, '');
      assert.match(get('noticeText').textContent, /换行/);
    }
    field.value = serial ? 'COM12' : '[::1]:7150';
    await field.events.input?.();
    await get('connectionForm').events.submit({ preventDefault() {} });
    assert.equal(configs.at(-1)[serial ? 'port' : 'address'], field.value);
  }
});

test('a noncancelable address insertion cannot leak a sanitized destination through mode switches', async () => {
  const { get, configs } = mock;
  const { applyConfig } = await import('../frontend/connection.js');
  applyConfig({ ...defaultTimes, kind: 'tcp-client', address: 'localhost:1' });
  const field = get('address'), mark = configs.length;
  await field.events.beforeinput?.({ data: 'localhost:1\n2', cancelable: false, preventDefault() {} });
  field.value = 'localhost:12';
  await field.events.input?.({ data: 'localhost:12' });
  for (const mode of ['tcp-server', 'tcp-client']) {
    get('tcpMode').value = mode;
    await get('tcpMode').events.change();
  }
  await get('connectionForm').events.submit({ preventDefault() {} });
  assert.equal(configs.length, mark);
  assert.equal(field.value, '');
});

test('stored multiline endpoints cannot reappear joined in single-line fields', async () => {
  const { get } = mock;
  const { applyConfig } = await import('../frontend/connection.js');
  applyConfig({ ...defaultTimes, kind: 'tcp-client', address: 'localhost:1\n2' });
  assert.equal(get('address').value, '');
  applyConfig({ ...defaultTimes, kind: 'rtt', address: '127.0.0.1:19\r021', rtt: { backend: 'jlink' } });
  assert.equal(get('address').value, '');
  applyConfig({ ...defaultTimes, kind: 'serial', port: 'COM1\n2', baud: 115200 });
  await new Promise(setImmediate);
  assert.equal(get('port').value, '');
  assert.equal(get('ports').value, '');
});

const rttConfig = (backend, overrides = {}) => ({
  ...defaultTimes, kind: 'rtt', address: '127.0.0.1:19021', rtt: {
    backend, probe: 'jlink', transport: 'swd', speedKhz: 4000, channel: 0,
    searchAddress: '0x20000000', searchSize: 65536, probeSerial: '987654',
    executable: 'openocd', interface: 'interface/jlink.cfg', target: 'target/stm32f4x.cfg',
    ...overrides,
  },
});

async function expectBlockedRTT(id) {
  const { get, configs } = mock;
  const mark = configs.length;
  get('connectionForm').reportValidity = () => true;
  await get('connectionForm').events.submit({ preventDefault() {} });
  await get('saveProfile').events.click();
  assert.equal(configs.length, mark, id);
  assert.ok(!get('profileDialog').open, id);
}

for (const data of ['123\n456', '\r\n']) {
  test('multiline probe serial must not select a joined or unspecified probe: ' + JSON.stringify(data), async () => {
    const { get, configs, connectionStatus } = mock;
    const { applyConfig } = await import('../frontend/connection.js');
    connectionStatus({ state: 'DISCONNECTED', error: '' }, {}, true);
    applyConfig(rttConfig('jlink'));
    const field = get('probeSerial');
    let prevented = false;
    await field.events.paste?.({ clipboardData: { getData: () => data }, preventDefault() { prevented = true; } });
    if (!prevented) field.value = data.replace(/[\r\n]/g, '');
    await expectBlockedRTT('invalid serial reached the connection interface');
    const mark = configs.length;
    field.value = '654321';
    await field.events.input?.({ data: '654321' });
    await get('connectionForm').events.submit({ preventDefault() {} });
    assert.equal(configs.length, mark + 1);
    assert.equal(configs.at(-1).rtt.probeSerial, '654321');
  });
}

test('rejected serial survives backend changes but does not affect socket or intentional edits', async () => {
  const { get, configs, connectionStatus } = mock;
  const { applyConfig } = await import('../frontend/connection.js');
  connectionStatus({ state: 'DISCONNECTED', error: '' }, {}, true);
  applyConfig(rttConfig('openocd'));
  const field = get('probeSerial');
  get('sendText').value = 'old command';
  await field.events.drop?.({ dataTransfer: { getData: () => 'A\rB' }, preventDefault() {} });
  await expectBlockedRTT('openocd');
  assert.equal(field.value, '');
  assert.equal(get('sendText').value, '');
  assert.match(get('noticeText').textContent, /序列号.*换行/);
  get('rttBackend').value = 'socket';
  await get('rttBackend').events.change();
  get('address').value = '127.0.0.1:19022';
  await get('connectionForm').events.submit({ preventDefault() {} });
  assert.deepEqual(configs.at(-1).rtt, { backend: 'socket' });
  connectionStatus({ state: 'DISCONNECTED', error: '' }, {}, true);
  get('speedKhz').value = '4000'; // Markup default for the inactive direct backend.
  get('rttBackend').value = 'jlink';
  await get('rttBackend').events.change();
  get('address').value = '127.0.0.1:19021';
  await expectBlockedRTT('jlink');
  field.value = 'AB';
  await field.events.input({ data: 'AB' });
  field.value = '';
  await field.events.input({ inputType: 'deleteContentBackward', data: null });
  await get('saveProfile').events.click();
  assert.ok(get('profileDialog').open);
  get('profileDialog').close();
  await get('connectionForm').events.submit({ preventDefault() {} });
  assert.equal(configs.at(-1).rtt.probeSerial, '');
});

test('noncancelable input, invalid stored serial and clean profile replacement', async () => {
  const { get, configs, connectionStatus } = mock;
  const { applyConfig } = await import('../frontend/connection.js');
  connectionStatus({ state: 'DISCONNECTED', error: '' }, {}, true);
  applyConfig(rttConfig('openocd'));
  const field = get('probeSerial');
  await field.events.beforeinput?.({ data: '12\n3', cancelable: false, preventDefault() {} });
  field.value = '123';
  await field.events.input?.({ data: '123' });
  await expectBlockedRTT('noncancelable');
  assert.equal(field.value, '');
  applyConfig(rttConfig('openocd', { probeSerial: '12\n3' }));
  assert.equal(field.value, '');
  await expectBlockedRTT('stored');
  applyConfig(rttConfig('openocd', { probeSerial: 'SN-34' }));
  await get('connectionForm').events.submit({ preventDefault() {} });
  assert.equal(configs.at(-1).rtt.probeSerial, 'SN-34');
});

test('multiline RTT search, channel, speed and external OpenOCD settings never reach connect or save', async () => {
  const { get, connectionStatus } = mock;
  const { applyConfig } = await import('../frontend/connection.js');
  connectionStatus({ state: 'DISCONNECTED', error: '' }, {}, true);
  for (const id of ['openocd', 'interface', 'target', 'searchAddress', 'searchSize', 'channel', 'speedKhz']) {
    const backend = id === 'speedKhz' ? 'jlink' : 'openocd';
    applyConfig(rttConfig(backend));
    const field = get(id);
    const data = '1\n2';
    await field.events.paste?.({ clipboardData: { getData: () => data }, preventDefault() {} });
    await expectBlockedRTT(id);
    assert.equal(field.value, '', id);
    applyConfig(rttConfig(backend, { [id === 'openocd' ? 'executable' : id]: data }));
    assert.equal(field.value, '', id);
    await expectBlockedRTT(id);
  }
});

test('uncancelable drop cannot be reclassified as a new edit by a sanitized beforeinput', async () => {
  const { get, connectionStatus } = mock;
  const { applyConfig } = await import('../frontend/connection.js');
  connectionStatus({ state: 'DISCONNECTED', error: '' }, {}, true);
  applyConfig(rttConfig('jlink'));
  const field = get('probeSerial');
  await field.events.drop({ dataTransfer: { getData: () => 'A\nB' }, cancelable: false, preventDefault() {} });
  await field.events.beforeinput({ inputType: 'insertFromDrop', data: 'AB', cancelable: false, preventDefault() {} });
  field.value = 'AB';
  await field.events.input({ inputType: 'insertFromDrop', data: 'AB' });
  await expectBlockedRTT('sanitized drop');
  assert.equal(field.value, '');
});

const submitProfile = () => mock.get('profileForm').events.submit({ preventDefault() {} });
async function openProfileName(name) {
  const { get, connectionStatus } = mock;
  const { prefs } = await import('../frontend/ui.js');
  const { applyConfig } = await import('../frontend/connection.js');
  const config = { ...defaultTimes, kind: 'tcp-client', address: '127.0.0.1:7100' };
  prefs.profiles = [{ name, config, mode: 'ascii', ending: 'lf', plot: { field: 'temp', unit: 'C' } }];
  connectionStatus({ state: 'DISCONNECTED', error: '' }, {}, true);
  applyConfig({ ...config, address: '127.0.0.1:7200' });
  get('sendMode').value = 'ascii';
  get('ending').value = 'crlf';
  get('connectionForm').reportValidity = () => true;
  await get('saveProfile').events.click();
  assert.ok(get('profileDialog').open);
  return get('profileName');
}

test('native profile name clipping cannot overwrite a saved prefix or its plot', async () => {
  const { get, configs } = mock;
  const { readFileSync } = await import('node:fs');
  const html = readFileSync(new URL('../frontend/index.html', import.meta.url), 'utf8');
  const limit = Number(html.match(/id="profileName"[^>]*maxlength="(\d+)"/)?.[1]);
  const exact = '板'.repeat(38) + '😀';
  const field = await openProfileName(exact);
  const mark = configs.length;
  for (const value of [exact + '2', exact + '😀', exact + ' ', exact.repeat(20)]) {
    field.value = value.slice(0, limit).replace(/[\ud800-\udbff]$/, '');
    await field.events.input();
    await submitProfile();
    assert.equal(configs.length, mark);
    assert.equal(get('confirmProfile').textContent, '保存');
  }
  field.value = exact;
  await field.events.input();
  assert.equal(get('confirmProfile').textContent, '更新方案');
  await submitProfile();
  assert.equal(configs.length, mark + 1);
  assert.equal(configs.at(-1).profiles.length, 1);
  assert.equal(configs.at(-1).profiles[0].config.address, '127.0.0.1:7200');
  assert.equal(configs.at(-1).profiles[0].plot.field, 'temp');
});

test('a multiline name cannot turn a save into an update via paste, drop or beforeinput', async () => {
  const { configs, get } = mock;
  const field = await openProfileName('dev12');
  const mark = configs.length;
  for (const source of ['paste', 'drop', 'beforeinput']) {
    field.value = 'dev12';
    await field.events.input();
    const data = 'dev1\r\n2';
    let prevented = false;
    await field.events[source]?.({ data, clipboardData: { getData: () => data },
      dataTransfer: { getData: () => data }, preventDefault() { prevented = true; } });
    if (!prevented) {
      field.value = 'dev12';
      await field.events.input({ data: 'dev12' });
    }
    await submitProfile();
    assert.equal(configs.length, mark);
    assert.equal(field.value, '');
    assert.equal(get('confirmProfile').textContent, '保存');
    assert.ok(get('profileDialog').open);
  }
  field.value = 'dev13';
  await field.events.input();
  await submitProfile();
  assert.deepEqual(configs.at(-1).profiles.map(p => p.name), ['dev13', 'dev12']);
});

test('noncancelable profile name replacement and uncommitted IME text cannot overwrite a profile', async () => {
  const { configs } = mock;
  const field = await openProfileName('工位12');
  const mark = configs.length;
  await field.events.drop?.({ dataTransfer: { getData: () => '工位1\n2' }, cancelable: false, preventDefault() {} });
  await field.events.beforeinput?.({ data: '工位12', inputType: 'insertFromDrop', cancelable: false, preventDefault() {} });
  field.value = '工位12';
  await field.events.input({ data: '工位12', inputType: 'insertFromDrop' });
  await submitProfile();
  assert.equal(configs.length, mark);
  await field.events.compositionstart?.();
  field.value = '工位12';
  await field.events.input({ data: '工位12', isComposing: true });
  await submitProfile();
  assert.equal(configs.length, mark);
  field.value = '工位13';
  await field.events.compositionend?.({ data: '工位13' });
  await field.events.input({ data: '工位13', isComposing: false });
  await submitProfile();
  assert.equal(configs.at(-1).profiles[0].name, '工位13');
});

test('a newly arriving profile cannot be overwritten by a button still labelled save', async () => {
  const { configs, get } = mock;
  const { prefs } = await import('../frontend/ui.js');
  const field = await openProfileName('A');
  const mark = configs.length;
  field.value = 'B';
  await field.events.input();
  assert.equal(get('confirmProfile').textContent, '保存');
  prefs.profiles = [{ ...prefs.profiles[0], name: 'B' }];
  await submitProfile();
  assert.equal(configs.length, mark);
  assert.equal(get('confirmProfile').textContent, '更新方案');
  await submitProfile();
  assert.equal(configs.length, mark + 1);
});

test('saved names outside the desktop input limit are preserved, never prefilled as a shorter name', async () => {
  const { configs, get } = mock;
  const { prefs } = await import('../frontend/ui.js');
  const legacy = 'Z'.repeat(41);
  const field = await openProfileName(legacy);
  prefs.profiles.push({ ...prefs.profiles[0], name: 'board\n12' });
  const mark = configs.length;
  for (const invalid of [legacy, 'board\n12', ' '.repeat(40) + 'A']) {
    field.value = invalid;
    await submitProfile();
    assert.equal(configs.length, mark);
  }
  get('profileDialog').close();
  await get('saveProfile').events.click();
  assert.equal(field.value, '');
  assert.equal(field.error, '');
  field.value = 'board12';
  await field.events.input();
  await submitProfile();
  assert.deepEqual(configs.at(-1).profiles.map(p => p.name), ['board12', legacy, 'board\n12']);
});

test('only one profile save is in flight, a failed save allows a corrected name', async () => {
  const { get, configs } = mock;
  const field = await openProfileName('A');
  const call = window.mygo.call;
  const pending = Promise.withResolvers();
  let writes = 0;
  window.mygo.call = (method, ...args) => {
    if (method !== 'Terminal.SaveSettings') return call(method, ...args);
    writes++;
    return pending.promise;
  };
  try {
    field.value = 'B';
    await field.events.input();
    const first = submitProfile();
    const second = submitProfile();
    await new Promise(setImmediate);
    assert.equal(writes, 1);
    assert.equal(field.readOnly, true);
    assert.equal(get('confirmProfile').disabled, true);
    pending.reject(new Error('settings conflict'));
    await Promise.all([first, second]);
    assert.equal(writes, 1);
    assert.ok(get('profileDialog').open);
    assert.equal(field.readOnly, false);
    assert.equal(get('confirmProfile').disabled, false);
  } finally {
    window.mygo.call = call;
  }
  field.value = 'C';
  await field.events.input();
  await submitProfile();
  assert.equal(configs.at(-1).profiles[0].name, 'C');
});

test('a multiline IME commit stays rejected through a trailing sanitized input', async () => {
  const { configs } = mock;
  const field = await openProfileName('dev12');
  const mark = configs.length;
  await field.events.compositionstart();
  field.value = 'dev12';
  await field.events.input({ data: 'dev12', isComposing: true });
  await field.events.compositionend({ data: 'dev1\n2' });
  await submitProfile();
  assert.equal(configs.length, mark);
  field.value = 'dev12';
  await field.events.input({ data: 'dev12', isComposing: false });
  await submitProfile();
  assert.equal(configs.length, mark);
  assert.equal(field.value, '');
  field.value = 'dev13';
  await field.events.input({ data: 'dev13' });
  await submitProfile();
  assert.equal(configs.at(-1).profiles[0].name, 'dev13');
});

test('isComposing without compositionstart still defers a new profile until commit', async () => {
  const { configs } = mock;
  const field = await openProfileName('dev12');
  const mark = configs.length;
  field.value = 'other';
  await field.events.input({ data: 'other', isComposing: true });
  await submitProfile();
  assert.equal(configs.length, mark);
  await field.events.compositionend({ data: 'other' });
  await submitProfile();
  assert.equal(configs.at(-1).profiles[0].name, 'other');
});

test('profile composition checks raw commits and multiline interim input before native normalization', async () => {
  const { configs } = mock;
  const saved = 'A'.repeat(40);
  const field = await openProfileName(saved);
  const mark = configs.length;
  for (const [interim, commit] of [[saved, saved + '😀'], [saved + '\n', saved]]) {
    await field.events.compositionstart();
    field.value = saved;
    await field.events.input({ data: interim, isComposing: true });
    field.value = saved;
    await field.events.compositionend({ data: commit });
    await submitProfile();
    assert.equal(configs.length, mark);
    assert.equal(field.value, '');
    const message = field.error;
    assert.match(message, commit === saved ? /换行/ : /过长/);
    field.value = saved;
    await field.events.input({ data: saved, isComposing: false });
    assert.equal(field.error, message);
    await submitProfile();
    assert.equal(configs.length, mark);
  }
});

test('a missing compositionstart does not lose a rejected interim newline on commit', async () => {
  const { configs } = mock;
  const field = await openProfileName('abcdef');
  const mark = configs.length;
  field.value = 'abcdef';
  await field.events.input({ data: 'abcd\nef', isComposing: true });
  field.value = 'abcdef';
  await field.events.compositionend({ data: 'abcdef' });
  await submitProfile();
  assert.equal(configs.length, mark);
  assert.equal(field.value, '');
  assert.match(field.error, /换行/);
});

test('loading a new configuration discards an unfinished rejected insertion before editing the probe', async () => {
  const { get, connectionStatus, configs } = mock;
  const { applyConfig } = await import('../frontend/connection.js');
  connectionStatus({ state: 'DISCONNECTED', error: '' }, {}, true);
  const field = get('probeSerial');
  for (const driver of ['jlink', 'openocd']) {
    applyConfig(rttConfig(driver));
    await field.events.beforeinput({ data: 'ab\ncd', cancelable: false, preventDefault() {} });
    await expectBlockedRTT(driver);
    applyConfig(rttConfig(driver, { probeSerial: 'SN34' }));
    field.value = 'SN35';
    await field.events.input({ data: 'SN35' });
    const mark = configs.length;
    await get('connectionForm').events.submit({ preventDefault() {} });
    assert.equal(configs.length, mark + 1);
    assert.equal(configs.at(-1).rtt.probeSerial, 'SN35');
    connectionStatus({ state: 'DISCONNECTED', error: '' }, {}, true);
  }
});

test('switching TCP mode discards a pending insertion before the first edit of a different address', async () => {
  const { get, connectionStatus, configs } = mock;
  const { applyConfig } = await import('../frontend/connection.js');
  connectionStatus({ state: 'DISCONNECTED', error: '' }, {}, true);
  applyConfig({ ...defaultTimes, kind: 'tcp-client', address: 'localhost:1' });
  const field = get('address');
  await field.events.beforeinput({ data: 'localhost:1\n2', cancelable: false, preventDefault() {} });
  get('tcpMode').value = 'tcp-server';
  await get('tcpMode').events.change();
  field.value = '127.0.0.1:7200';
  await field.events.input({ data: '127.0.0.1:7200' });
  assert.equal(field.value, '127.0.0.1:7200');
  await get('connectionForm').events.submit({ preventDefault() {} });
  assert.equal(configs.at(-1).kind, 'tcp-server');
  assert.equal(configs.at(-1).address, '127.0.0.1:7200');
});

test('composition-specific continuations stay blocked but an explicit new name edit is accepted', async () => {
  const { configs } = mock;
  const field = await openProfileName('ABC');
  const mark = configs.length;
  for (const inputType of ['insertCompositionText', 'insertFromComposition']) {
    await field.events.compositionstart();
    await field.events.compositionend({ data: 'A\nBC' });
    await field.events.beforeinput({ inputType, data: 'ABC', cancelable: false, preventDefault() {} });
    field.value = 'ABC';
    await field.events.input({ inputType, data: 'ABC' });
    await submitProfile();
    assert.equal(configs.length, mark);
  }
  await field.events.compositionstart();
  await field.events.compositionend({ data: 'A\nBC' });
  for (const data of 'ABC') {
    let prevented = false;
    await field.events.beforeinput({ inputType: 'insertText', data, preventDefault() { prevented = true; } });
    assert.equal(prevented, false);
    field.value += data;
    await field.events.input({ inputType: 'insertText', data });
  }
  await submitProfile();
  assert.equal(configs.length, mark + 1);
  assert.equal(configs.at(-1).profiles[0].name, 'ABC');
});

async function serialDraft(baud = 250001) {
  const { get, connectionStatus, setDevices } = mock;
  const { applyConfig } = await import('../frontend/connection.js');
  const { prefs } = await import('../frontend/ui.js');
  prefs.profiles = [];
  get('profileDialog').close();
  get('connectionForm').reportValidity = () => true;
  connectionStatus({ state: 'DISCONNECTED', error: '' }, {}, true);
  setDevices([a]);
  applyConfig({ ...defaultTimes, kind: 'serial', port: a.name, baud, dataBits: 8, parity: 'none', stopBits: '1' });
  await new Promise(setImmediate);
  get('ports').value = a.name;
  await get('ports').events.change();
  return get('baud');
}

async function selectBaud(value) {
  mock.get('baudPreset').value = value;
  await mock.get('baudPreset').events.change();
}

async function editBaud(value) {
  const field = mock.get('baud');
  const event = { inputType: 'insertText', data: value, preventDefault() {} };
  await field.events.beforeinput?.(event);
  field.value = value;
  await field.events.input?.(event);
}

async function saveAndConnect(key = 'baud') {
  const { get, configs, sent } = mock;
  const n = configs.length;
  await get('saveProfile').events.click();
  if (get('profileDialog').open) {
    get('profileName').value = key + '-test';
    await get('profileName').events.input();
    await submitProfile();
  }
  await get('connectionForm').events.submit({ preventDefault() {} });
  return configs.slice(n).map((c, i) => [sent[n + i][0], (c.profiles?.[0].config ?? c)[key]]);
}
const baudCalls = value => [['Terminal.SaveSettings', value], ['Terminal.Connect', value]];

test('multiline baud edits cannot change serial settings or a connection to joined digits', async () => {
  for (const source of ['paste', 'drop', 'beforeinput']) {
    const field = await serialDraft();
    const raw = '115\r\n200';
    let prevented = false;
    const transfer = { getData: () => raw };
    await field.events[source]?.({ data: raw, clipboardData: transfer, dataTransfer: transfer,
      preventDefault() { prevented = true; } });
    if (!prevented) field.value = raw.replace(/[\r\n]/g, '');
    assert.deepEqual(await saveAndConnect(), [], source);
    assert.equal(field.value, '');
    assert.match(field.error, /换行/);
    await editBaud('115200');
    assert.deepEqual(await saveAndConnect(), baudCalls(115200));
  }
});

test('only bounded decimal digits can reach a custom baud setting, even without native validation', async () => {
  const field = await serialDraft();
  for (const value of ['115200.000000000000001', '1.152e5', '0x2580', ' 9600', '+1', '-1', '９６００',
    '0', '12000001', '000000001', '', '115\n200']) {
    field.value = value;
    assert.deepEqual(await saveAndConnect(), [], value);
  }
  for (const value of ['1', '00009600', '1234567', '12000000']) {
    await editBaud(value);
    assert.deepEqual(await saveAndConnect(), baudCalls(Number(value)));
  }
});

test('switching through a preset preserves even an empty custom draft', async () => {
  const field = await serialDraft();
  await editBaud('');
  await selectBaud('9600');
  assert.deepEqual(await saveAndConnect(), baudCalls(9600));
  await selectBaud('custom');
  assert.equal(field.value, '');
  assert.deepEqual(await saveAndConnect(), []);
  await editBaud('12345');
  await selectBaud('115200');
  assert.deepEqual(await saveAndConnect(), baudCalls(115200));
  await selectBaud('custom');
  assert.equal(field.value, '12345');
  assert.deepEqual(await saveAndConnect(), baudCalls(12345));
});

test('loading serial settings validates the raw baud before native line removal', async () => {
  for (const value of ['115\n200', '1.152e5', '115200.000000000000001', 0, 12000001, null, [115200]]) {
    const field = await serialDraft(value);
    field.value = String(field.value).replace(/[\r\n]/g, '');
    assert.deepEqual(await saveAndConnect(), [], String(value));
  }
  for (const value of [115200, '115200', 12345]) {
    await serialDraft(value);
    assert.equal(mock.get('baudPreset').value, value === 12345 ? 'custom' : '115200');
    assert.deepEqual(await saveAndConnect(), baudCalls(Number(value)));
  }
});

test('the custom baud field reserves enough room to detect a clipped number or surrogate pair', async () => {
  const { readFileSync } = await import('node:fs');
  const html = readFileSync(new URL('../frontend/index.html', import.meta.url), 'utf8');
  const tag = html.match(/<input[^>]+id="baud"[^>]*>/)[0];
  assert.doesNotMatch(tag, /type="number"/);
  const cap = Number(tag.match(/maxlength="(\d+)"/)?.[1]);
  assert.equal(cap, 10);
  await serialDraft();
  for (const raw of ['12000000😀', '12000000000000', '000000001']) {
    await editBaud(raw.slice(0, cap).replace(/[\ud800-\udbff]$/, ''));
    assert.deepEqual(await saveAndConnect(), []);
  }
  await editBaud('12000000');
  assert.deepEqual(await saveAndConnect(), baudCalls(12000000));
});

test('a pending baud transfer cannot leak through a preset or replace the first edit after loading a profile', async () => {
  const field = await serialDraft();
  const event = { dataTransfer: { getData: () => '96\n00' }, cancelable: false, preventDefault() {} };
  await field.events.drop(event);
  await field.events.beforeinput({ data: '9600', inputType: 'insertFromDrop', cancelable: false, preventDefault() {} });
  field.value = '9600';
  await field.events.input({ inputType: 'insertFromDrop', data: '9600' });
  await selectBaud('115200');
  assert.deepEqual(await saveAndConnect(), baudCalls(115200));
  await selectBaud('custom');
  assert.deepEqual(await saveAndConnect(), []);
  await field.events.beforeinput(event);
  await serialDraft(310000);
  assert.equal(field.value, '310000');
  assert.equal(field.error, '');
  field.value = '310001';
  await field.events.input({ inputType: 'insertText', data: '1' });
  assert.deepEqual(await saveAndConnect(), baudCalls(310001));
});

test('IME confirmation checks the whole baud change, including after a preset switch', async () => {
  const field = await serialDraft();
  await field.events.compositionstart();
  await field.events.compositionend({ data: '4800' });
  assert.deepEqual(await saveAndConnect(), []);
  field.value = '480';
  await field.events.input({ inputType: 'insertFromComposition', data: '4800' });
  await selectBaud('9600');
  assert.deepEqual(await saveAndConnect(), baudCalls(9600));
  await selectBaud('custom');
  assert.deepEqual(await saveAndConnect(), []);
  field.value = '4800';
  await field.events.input({ inputType: 'insertFromComposition', data: '4800' });
  assert.deepEqual(await saveAndConnect(), baudCalls(4800));
});

test('an invalid custom baud is isolated from network modes and remains invalid on return', async () => {
  const field = await serialDraft();
  const { get, configs, connectionStatus } = mock;
  await field.events.paste({ clipboardData: { getData: () => '11\n5200' }, preventDefault() {} });
  get('kind').value = 'tcp-client';
  await get('kind').events.change();
  get('address').value = 'localhost:1';
  await get('connectionForm').events.submit({ preventDefault() {} });
  assert.equal(configs.at(-1).kind, 'tcp-client');
  assert.equal(configs.at(-1).baud, undefined);
  connectionStatus({ state: 'DISCONNECTED', error: '' }, {}, true);
  get('kind').value = 'serial';
  await get('kind').events.change();
  await new Promise(setImmediate);
  assert.deepEqual(await saveAndConnect(), []);
  await editBaud('115200');
  assert.deepEqual(await saveAndConnect(), baudCalls(115200));
});

test('a trailing rejected composition cannot overwrite a newly loaded custom baud', async () => {
  const field = await serialDraft();
  await field.events.compositionstart();
  await field.events.compositionend({ data: '96\n00' });
  assert.match(field.error, /换行/);
  await serialDraft(250003);
  assert.equal(field.value, '250003');
  field.value = '9600';
  await field.events.input({ inputType: 'insertFromComposition', data: '9600' });
  assert.deepEqual(await saveAndConnect(), []);
  await editBaud('9600');
  assert.deepEqual(await saveAndConnect(), baudCalls(9600));
  await serialDraft(250003);
  field.value = '32000';
  await field.events.input({ data: '32000' });
  assert.deepEqual(await saveAndConnect(), baudCalls(32000));
});

async function rttDraft(driver, settings = {}) {
  const { get, connectionStatus } = mock;
  const { applyConfig } = await import('../frontend/connection.js');
  const { prefs } = await import('../frontend/ui.js');
  prefs.profiles = [];
  get('profileDialog').close();
  get('connectionForm').reportValidity = () => true;
  connectionStatus({ state: 'DISCONNECTED', error: '' }, {}, true);
  applyConfig(rttConfig(driver, settings));
}

test('native runtime picker stays local, blocks concurrent requests and never initiates a connection', async () => {
  const { get, connectionStatus } = mock;
  const original = window.mygo.call, calls = [];
  await rttDraft('native', { device: 'STM32F103C8', searchAddress: '', probeSerial: '' });
  const pending = Promise.withResolvers();
  try {
    window.mygo.call = (...args) => {
      calls.push(args);
      return args[0] === 'Terminal.JLinkRuntime' ? { name: '', error: '库不可用' } : pending.promise;
    };
    assert.equal(get('runtimeFields').hidden, false);
    assert.equal(get('runtimeMessage').textContent, 'JLinkARM.dll · 32 位');
    assert.equal(get('connect').disabled, false);
    const refreshing = get('refreshRuntime').events.click();
    assert.equal(get('connect').disabled, true);
    await refreshing;
    assert.equal(get('runtimeSlot').lastChild, get('runtimeFields'));
    assert.match(get('runtimeMessage').textContent, /JLink_x64\.dll.*JLinkARM\.dll/);
    assert.equal(get('connect').disabled, true);
    await get('connectionForm').events.submit({ preventDefault() {} });
    assert.match(get('runtimeMessage').textContent, /库不可用/);
    const choosing = get('chooseRuntime').events.click();
    await get('refreshRuntime').events.click();
    await get('chooseRuntime').events.click();
    connectionStatus({ state: 'DISCONNECTED', error: '' }, {}, true);
    assert.equal(get('connect').disabled, true);
    await get('connectionForm').events.submit({ preventDefault() {} });
    get('rttBackend').value = 'socket';
    await get('rttBackend').events.change();
    assert.equal(get('connect').disabled, false);
    pending.resolve({ name: 'JLink_x64.dll · 64 位' });
    await choosing;
    assert.equal(get('rttBackend').value, 'socket');
    assert.equal(get('runtimeFields').hidden, true);
    assert.equal(get('networkFields').disabled, false);
    get('rttBackend').value = 'native';
    await get('rttBackend').events.change();
    assert.equal(get('rttOptions').lastChild, get('runtimeFields'));
    assert.equal(get('runtimeMessage').textContent, 'JLink_x64.dll · 64 位');
    assert.equal(get('connect').disabled, false);
    assert.deepEqual(calls, [['Terminal.JLinkRuntime'], ['Terminal.ChooseJLinkRuntime']]);
    window.mygo.call = () => { throw new Error('库选择失败'); };
    await get('chooseRuntime').events.click();
    assert.equal(get('noticeText').textContent, '库选择失败');
    assert.equal(get('runtimeMessage').textContent, 'JLink_x64.dll · 64 位');
    assert.equal(get('connect').disabled, false);
  } finally { window.mygo.call = original; }
});

test('native J-Link reports the failing stage and preserves DLL details without running USB diagnostics', async () => {
  const { get, connectionStatus } = mock;
  await rttDraft('native', { device: 'STM32F103C8', searchAddress: '' });
  const original = window.mygo.call, calls = [];
  try {
    window.mygo.call = (...args) => calls.push(args);
    for (const [detail, expected] of [
      ['JLINKARM_ExecCommand "SuppressGUI = 1" (1) ERROR: Unknown command', /配置命令/],
      ['JLINKARM_ExecCommand "DisableAutoUpdateFW" (1) ERROR: Unknown command', /固件/],
      ['JLINKARM_ExecCommand "InhibitConnectRetries = 1" (1) ERROR: Unknown command', /停止连接/],
      ['JLINKARM_ExecCommand "Device = STM32F103C8" (-1) device not found', /芯片/],
      ['JLINKARM_DEVICE_GetIndex (-1)', /芯片/],
      ['JLINKARM_ExecCommand "SetRTTAddr 0x20001000" (1)', /控制块地址/],
      ['JLINKARM_ExecCommand "SetRTTSearchRanges 0x20000000 0x1000" (1)', /搜索范围/],
      ['JLINKARM_OpenEx No J-Link device found', /打开 J-Link 探针/],
      ['JLINKARM_EMU_GetList (0)', /探针/],
      ['JLINKARM_Connect (-1)', /供电/],
      ['JLINK_RTTERMINAL_Control GETNUMBUF (0)', /通道/],
      ['J-Link DLL 缺少 JLINKARM_Connect', /通信库不可用/],
    ]) {
      const error = '直连失败 ' + detail + '\nJLinkARM.dll · 32 位';
      connectionStatus({ state: 'DISCONNECTED', error }, {}, true);
      assert.equal(get('transportError').textContent, error);
      assert.match(get('errorBrief').textContent, expected, detail);
      assert.doesNotMatch(get('errorBrief').textContent, /再次点击|OpenOCD|WinUSB|检测 USB/);
      assert.equal(get('usbReport').hidden, true);
    }
    assert.deepEqual(calls, []);
  } finally { window.mygo.call = original; }
});

test('native J-Link retry consent requires a matching failed open and an explicit second submit', async () => {
  const { get, connectionStatus } = mock;
  await rttDraft('native', { device: 'STM32F103C8', searchAddress: '' });
  get('reconnect').checked = true;
  const original = window.mygo.call, calls = [];
  const at = '2026-12-20T01:02:03.1234567Z';
  const error = 'JLINKARM_ExecCommand "InhibitConnectRetries = 1" (1) ERROR: Unknown command';
  const poll = overrides => connectionStatus({
    state: 'DISCONNECTED', error, at, jlinkRetryConfirmation: true, ...overrides,
  }, {}, false);
  const submit = () => get('connectionForm').events.submit({ preventDefault() {} });
  const dialog = get('confirmDialog');
  const answer = value => {
    assert.equal(dialog.open, true);
    dialog.returnValue = value;
    dialog.close();
    dialog.events.close();
  };
  try {
    window.mygo.call = (...args) => calls.push(args);
    await submit();
    assert.equal(calls[0][0], 'Terminal.Connect');
    const request = calls[0][1];
    assert.equal(request.reconnect, true);
    poll({ jlinkRetryConfirmation: false });
    assert.doesNotMatch(get('errorBrief').textContent, /再次点击/);
    poll();
    poll();
    assert.match(get('errorBrief').textContent, /复位目标板.*再次点击「连接」.*仅本次/);
    assert.ok(!dialog.open);
    const cancel = submit();
    assert.match(get('confirmMessage').textContent, /STM32F103C8.*重试.*复位目标板.*987654/);
    const { confirmAction } = await import('../frontend/ui.js');
    assert.equal(await confirmAction('打开本地日志', '确认打开？', '打开'), false);
    assert.match(get('confirmHeading').textContent, /J-Link/);
    const remember = get('rememberJLinkRetry');
    assert.equal(get('jlinkRetryOption').hidden, false);
    assert.equal(remember.checked, false);
    assert.match(get('confirmAction').textContent, /仅本次/);
    remember.checked = true;
    await remember.events.change();
    assert.match(get('confirmAction').textContent, /记住/);
    await submit(); // Duplicate shortcut while the dialog is open.
    answer('cancel');
    await cancel;
    assert.equal(get('jlinkRetryOption').hidden, true);
    assert.equal(remember.checked, false);
    assert.equal(get('connect').disabled, false);
    assert.equal(calls.length, 1);
    const ordinary = confirmAction('删除方案', '确认删除？', '删除');
    assert.equal(get('jlinkRetryOption').hidden, true);
    assert.equal(get('confirmAction').textContent, '删除');
    answer('cancel');
    assert.equal(await ordinary, false);
    const stale = submit();
    assert.equal(remember.checked, false);
    remember.checked = true;
    await remember.events.change();
    poll({ at: '2026-12-20T01:02:04Z' });
    answer('confirm');
    await stale;
    assert.equal(calls.length, 1);
    poll();
    const edited = submit();
    get('rttDevice').value = 'GD32F307ZG';
    answer('confirm');
    await edited;
    assert.equal(calls.length, 1);
    get('rttDevice').value = 'STM32F103C8';
    const accept = submit();
    poll();
    answer('confirm');
    await accept;
    assert.deepEqual(calls, [['Terminal.Connect', request], ['Terminal.ConfirmJLinkRetry', request, at]]);
    assert.equal(get('reconnect').checked, true);
    get('rttBackend').selectedOptions = [{ textContent: 'J-Link 直连' }];
    connectionStatus({ state: 'CONNECTED', error: '', at: '2026-12-20T01:02:05Z' }, {}, true, 12, 7, true);
    const later = '2026-12-20T01:02:06Z';
    poll({ at: later }); // A later protected reconnect requires fresh permission.
    const reconnect = submit();
    answer('confirm');
    await reconnect;
    assert.deepEqual(calls.at(-1), ['Terminal.ConfirmJLinkRetry', request, later]);
    poll({ at: later }); // The same stale status cannot reuse the authorization.
    await submit();
    assert.deepEqual(calls.at(-1), ['Terminal.Connect', request]);
    poll({ at: '2026-12-20T01:02:07Z' });
    get('rttDevice').value = 'GD32F307ZG';
    await submit();
    assert.equal(calls.at(-1)[0], 'Terminal.Connect');
    assert.equal(calls.at(-1)[1].rtt.device, 'GD32F307ZG');
    poll({ jlinkRetryConfirmation: false });
    await submit();
    assert.equal(calls.at(-1)[0], 'Terminal.Connect');
    assert.equal(calls.length, 6);
  } finally { window.mygo.call = original; }
});

test('retry permission is opt-in, scoped by the host, and can be revoked without starting another session', async t => {
  const { get, connectionStatus } = mock;
  await rttDraft('native', { device: 'GD32F307ZG', searchAddress: '', probeSerial: '' });
  t.mock.timers.enable({ apis: ['setTimeout'] });
  const calls = [], dialog = get('confirmDialog'), remember = get('rememberJLinkRetry'), forget = get('forgetJLinkRetry');
  const pending = Promise.withResolvers();
  let revokeFails = true;
  const failure = { state: 'DISCONNECTED', at: '2026-12-20T01:02:08Z', error: 'JLINKARM_ExecCommand "InhibitConnectRetries = 1" (1) ERROR: Unknown command' };
  const poll = (state, remembered) => connectionStatus(state, {}, false, 0, 0, false, undefined, false, remembered);
  const submit = () => get('connectionForm').events.submit({ preventDefault() {} });
  t.mock.method(window.mygo, 'call', (...args) => {
    calls.push(args);
    if (args[0] === 'Terminal.ForgetJLinkRetry') {
      if (revokeFails) throw new Error('撤销失败');
      return pending.promise;
    }
    if (args[0] === 'Terminal.JLinkRuntime') return { name: 'JLink_x64.dll · 64 位' };
  });
  await submit();
  const request = calls[0][1];
  poll({ ...failure, jlinkRetryConfirmation: true }, false);
  assert.equal(forget.hidden, true);
  await forget.events.click();
  const opening = submit();
  assert.equal(dialog.open, true);
  assert.match(get('confirmMessage').textContent, /未指定.*序列号.*更换.*探针/);
  assert.equal(remember.checked, false);
  remember.checked = true;
  await remember.events.change();
  assert.match(get('confirmAction').textContent, /记住.*连接/);
  remember.checked = false;
  await remember.events.change();
  assert.match(get('confirmAction').textContent, /仅本次/);
  remember.checked = true;
  await remember.events.change();
  dialog.returnValue = 'confirm';
  dialog.close();
  dialog.events.close();
  await opening;
  assert.deepEqual(calls, [['Terminal.Connect', request], ['Terminal.RememberJLinkRetry', request, failure.at]]);
  assert.equal(get('jlinkRetryOption').hidden, true);
  assert.equal(remember.checked, false);
  assert.doesNotMatch(JSON.stringify(request), /allowConnectRetries|remember|consent/i);
  poll({ ...failure, at: '2026-12-20T01:02:10Z', jlinkRetryManual: true }, true);
  assert.match(get('errorBrief').textContent, /自动重连.*手动/);
  assert.equal(forget.hidden, false);
  await submit();
  assert.equal(dialog.open, false);
  assert.deepEqual(calls.at(-1), ['Terminal.Connect', request]);
  get('rttBackend').selectedOptions = [{ textContent: 'J-Link 直连' }];
  poll({ state: 'CONNECTED', error: '', at: '2026-12-20T01:02:11Z' }, true);
  assert.equal(get('activeLink').lastChild, forget);
  await forget.events.click();
  assert.equal(get('noticeText').textContent, '撤销失败');
  assert.equal(forget.hidden, false);
  assert.equal(forget.disabled, false);
  assert.equal(get('disconnect').hidden, false);
  revokeFails = false;
  const revoking = forget.events.click();
  poll({ state: 'DISCONNECTED', error: '' }, true);
  assert.equal(get('runtimeFields').lastChild, forget);
  assert.equal(get('connect').disabled, true);
  await submit();
  await forget.events.click();
  await get('chooseRuntime').events.click();
  assert.deepEqual(calls.slice(3), [['Terminal.ForgetJLinkRetry'], ['Terminal.ForgetJLinkRetry']]);
  pending.resolve();
  await revoking;
  assert.equal(get('connect').disabled, false);
  assert.equal(forget.hidden, true);
  assert.match(get('toast').textContent, /已撤销/);
  poll({ ...failure, at: '2026-12-20T01:02:11Z', jlinkRetryConfirmation: true }, false);
  await get('refreshRuntime').events.click();
  await submit();
  assert.equal(dialog.open, false);
  assert.deepEqual(calls.slice(5), [['Terminal.JLinkRuntime'], ['Terminal.Connect', request]]);
});

test('native direct RTT requires an approved device in every detection mode and omits OpenOCD and TCP fields', async () => {
  const { get, configs } = mock;
  const base = {
    backend: 'native', probe: 'jlink', transport: 'swd', speedKhz: 4000,
    channel: 0, probeSerial: '', device: 'STM32F103C8',
  };
  for (const [mode, manual] of [
    ['auto', {}], ['address', { searchAddress: '0x20001000', exactAddress: true }],
    ['range', { searchAddress: '0x20000000', searchSize: 20480 }],
  ]) {
    get('probe').value = 'stlink';
    await rttDraft('native', { ...base, searchAddress: '', ...manual });
    assert.equal(get('rttDetection').value, mode);
    assert.equal(get('deviceFields').disabled, false);
    assert.equal(get('builtinFields').hidden, false);
    for (const id of ['networkFields', 'usbCheck', 'usbFields', 'managedFields', 'rttFixedLabel', 'keepAliveLabel'])
      assert.equal(get(id).hidden, true, id);
    assert.equal(get('rttFixed').checked, false);
    assert.equal(get('rttFixed').disabled, true);
    for (const invalid of ['', 'STM32X']) {
      get('rttDevice').value = invalid;
      await expectBlockedRTT(mode + ' ' + invalid);
    }
    get('rttDevice').value = base.device;
    const expected = { ...base, ...manual };
    assert.deepEqual(await saveAndConnect('rtt'), [['Terminal.SaveSettings', expected], ['Terminal.Connect', expected]]);
    for (const c of [configs.at(-2).profiles[0].config, configs.at(-1)]) {
      assert.equal(c.address, '');
      assert.equal(c.keepAliveSeconds, 0);
      assert.doesNotMatch(JSON.stringify(c), /\.dll|openocd/i);
    }
  }
});

test('native direct RTT validates decimal J-Link serial and speed without narrowing OpenOCD options', async () => {
  const settings = { device: 'STM32F103C8', searchAddress: '' };
  for (const probeSerial of ['0', '-1', '1e2', '123.0', ' 5', 'SN123', '4294967296', '00000000001']) {
    await rttDraft('native', { ...settings, probeSerial });
    await expectBlockedRTT(probeSerial);
  }
  await rttDraft('native', { ...settings, speedKhz: 50001 });
  await expectBlockedRTT('speed');
  await rttDraft('native', { ...settings, speedKhz: 50000, probeSerial: '4294967295' });
  assert.equal((await saveAndConnect('rtt')).length, 2);
  await rttDraft('jlink', { ...settings, speedKhz: 100000, probeSerial: 'SN123' });
  assert.equal(mock.get('rttBackend').value, 'jlink');
  assert.equal(mock.get('rttFixed').checked, true);
  assert.equal((await saveAndConnect('rtt')).length, 2);
});

test('RTT auto-detection omits hidden address drafts on both save and connect', async () => {
  const { get, configs } = mock;
  const { applyConfig } = await import('../frontend/connection.js');
  await rttDraft('jlink');
  const profile = { ...defaultTimes, kind: 'rtt', address: '', rtt: {
    backend: 'jlink', device: 'GD32F307ZG', probe: 'jlink', speedKhz: 4000, transport: 'swd', channel: 0, probeSerial: '',
  } };
  applyConfig(profile);
  assert.equal(get('rttDetection').value, 'auto');
  assert.equal(get('rttOptions').open, false);
  assert.equal(get('deviceFields').hidden, false);
  for (const id of ['networkFields', 'searchFields', 'sizeFields']) assert.equal(get(id).disabled, true);
  get('address').value = 'unusable';
  get('searchAddress').value = '';
  get('searchSize').value = '1e-400';
  const calls = await saveAndConnect('rtt');
  assert.deepEqual(calls, [['Terminal.SaveSettings', profile.rtt], ['Terminal.Connect', profile.rtt]]);
  assert.equal(configs.at(-2).profiles[0].config.address, '');
  assert.equal(configs.at(-1).address, '');
  get('rttDetection').value = 'range';
  await get('rttDetection').events.change();
  assert.equal(get('sizeFields').disabled, false);
  await expectBlockedRTT('invalid range should remain blocked after switching back');
});

test('RTT address mode ignores length, retains manual listeners and restores legacy ranges', async () => {
  const { get, configs } = mock;
  const { applyConfig } = await import('../frontend/connection.js');
  await rttDraft('jlink');
  assert.equal(get('rttDetection').value, 'range');
  assert.equal(get('rttFixed').checked, true);
  assert.equal(get('networkFields').disabled, false);
  get('rttDetection').value = 'address';
  await get('rttDetection').events.change();
  assert.equal(get('deviceFields').disabled, true);
  assert.equal(get('searchFields').disabled, false);
  assert.equal(get('sizeFields').disabled, true);
  get('searchSize').value = '';
  get('searchAddress').value = '0x20015600';
  get('address').value = '127.0.0.1:19023';
  const calls = await saveAndConnect('rtt');
  assert.equal(calls.length, 2);
  for (const [, c] of calls) {
    assert.equal(c.searchAddress, '0x20015600');
    assert.equal(c.exactAddress, true);
    assert.equal(c.searchSize, undefined);
    assert.equal(c.device, undefined);
  }
  assert.equal(configs.at(-1).address, '127.0.0.1:19023');
  applyConfig(configs.at(-1));
  assert.equal(get('rttDetection').value, 'address');
  get('rttFixed').checked = false;
  await get('rttFixed').events.change();
  assert.equal(get('networkFields').disabled, true);
  for (const backend of ['socket', 'jlink']) {
    get('rttBackend').value = backend;
    await get('rttBackend').events.change();
    assert.equal(get('networkFields').disabled, backend === 'jlink');
  }
  get('rttFixed').checked = true;
  await get('rttFixed').events.change();
  assert.equal(get('address').value, '127.0.0.1:19023');
  get('address').value = '';
  await expectBlockedRTT('an explicitly cleared fixed address is not automatic');
});

test('unknown automatic RTT parts cannot be saved or connected, even after DOM injection', async () => {
  for (const driver of ['jlink', 'openocd']) {
    await rttDraft(driver, { device: 'STM32F103C8', searchAddress: '', searchSize: 0 });
    for (const invalid of ['', 'abc123', 'STM32F103C8\n', 'STM32F103C9']) {
      mock.get('rttDevice').value = invalid;
      await expectBlockedRTT('invalid model ' + invalid);
    }
  }
});

test('only a successful local RTT connection remembers the selected model', async () => {
  const { get, configs, connectionStatus } = mock;
  const { prefs } = await import('../frontend/ui.js');
  await rttDraft('jlink', { device: 'STM32F103C8', searchAddress: '', searchSize: 0, probeSerial: '' });
  get('rttBackend').selectedOptions = [{ textContent: 'OpenOCD' }];
  const start = configs.length;
  const connect = () => get('connectionForm').events.submit({ preventDefault() {} });
  const state = (state, local) => connectionStatus({ state, error: '', at: new Date().toISOString() },
    {}, true, 11, 12, false, undefined, local);
  await connect();
  state('CONNECTING', true);
  state('DISCONNECTED', true);
  state('CONNECTED', false);
  state('DISCONNECTED', false);
  await new Promise(setImmediate);
  assert.equal(configs.length, start + 1);
  assert.equal(prefs.lastRTTDevice, undefined);
  const { syncRemote } = await import('../frontend/mcp.js');
  const remote = { mcp: { mode: 'off' }, link: 0, policy: 0, reset: 0 };
  const pollLocal = async phase => {
    const status = { state: phase, error: '', at: new Date().toISOString() };
    const frame = { status, localSession: true, sessionId: 12, connectionId: 11 };
    const changed = await syncRemote(remote, null, undefined, frame);
    connectionStatus(status, {}, changed, 11, 12, false, undefined, true);
  };
  await connect();
  await pollLocal('CONNECTING');
  assert.equal(prefs.lastRTTDevice, undefined);
  await pollLocal('CONNECTED');
  await pollLocal('CONNECTED');
  await new Promise(setImmediate);
  assert.equal(configs.length, start + 3);
  assert.equal(configs.at(-1).lastRTTDevice, 'STM32F103C8');
  state('DISCONNECTED', true);
});

test('RTT startup errors include a useful next step without replacing the raw diagnostic', async () => {
  const { get, connectionStatus } = mock;
  await rttDraft('jlink');
  for (const [error, hint] of [
    ['OpenOCD exited: Info : rtt: No control block found', /固件已初始化/],
    ['Error: No J-Link device found.', /探针序列号/],
    ['Warn : Failed to open device: LIBUSB_ERROR_NOT_FOUND\nError: No J-Link device found', /LIBUSB_ERROR_NOT_FOUND.*检测 USB/],
    ['LIBUSB_ERROR_BUSY\nError: No J-Link device found', /占用/],
    ['LIBUSB_ERROR_ACCESS', /拒绝/],
    ['LIBUSB_ERROR_NO_DEVICE', /已断开/],
    ['LIBUSB_ERROR_NOT_SUPPORTED', /不支持/],
    ['Error: Multiple devices found, specify the desired device', /序列号/],
    ['RTT_STARTUP_TIMEOUT after 10s', /接线/],
  ]) {
    connectionStatus({ state: 'DISCONNECTED', error }, {}, true);
    assert.match(get('errorBrief').textContent, hint);
    assert.equal(get('transportError').textContent, error);
  }
});

test('RTT numbers cannot round to valid integers in a saved profile or connection', async () => {
  for (const [id, raw] of [['speedKhz', '4000.00000000000001'], ['searchSize', '65536.00000000000001'],
    ['channel', '2.0000000000000001'], ['channel', '1e-400']]) {
    for (const driver of id === 'speedKhz' ? ['jlink'] : ['jlink', 'openocd']) {
      await rttDraft(driver);
      mock.get(id).value = raw;
      assert.deepEqual(await saveAndConnect('rtt'), [], id + ' ' + raw);
    }
  }
});

test('only explicit zero digits are valid for channel zero, including on profile load', async () => {
  for (const driver of ['jlink', 'openocd']) {
    for (const channel of ['', null, '0x0', '+0', '-0', '0e0', '0.0', '0 ', '0000', '０', [0]]) {
      await rttDraft(driver, { channel });
      assert.deepEqual(await saveAndConnect('rtt'), [], JSON.stringify(channel));
    }
    for (const channel of [0, '0', '000']) {
      await rttDraft(driver, { channel });
      const calls = await saveAndConnect('rtt');
      assert.deepEqual(calls.map(([method, c]) => [method, c.channel]),
        [['Terminal.SaveSettings', 0], ['Terminal.Connect', 0]]);
    }
  }
});

test('RTT limits are enforced even without native validation and keep the hex RAM address intact', async () => {
  for (const [id, min, max] of [['speedKhz', 100, 100000], ['searchSize', 16, 67108864], ['channel', 0, 255]]) {
    for (const value of [min - 1, max + 1, '1e2', '0x80', ' 128']) {
      await rttDraft('jlink', { [id]: value });
      assert.deepEqual(await saveAndConnect('rtt'), [], id + ' ' + value);
    }
    for (const value of [min, max]) {
      await rttDraft('jlink', { [id]: value });
      const calls = await saveAndConnect('rtt');
      assert.deepEqual(calls.map(([method, c]) => [method, c[id], c.searchAddress]),
        [['Terminal.SaveSettings', value, '0x20000000'], ['Terminal.Connect', value, '0x20000000']]);
    }
  }
});

test('switching RTT backend reads only the visible decimal fields and keeps rejected drafts', async () => {
  const { get } = mock;
  await rttDraft('openocd');
  const change = async driver => {
    get('rttBackend').value = driver;
    await get('rttBackend').events.change();
    get('address').value = '127.0.0.1:19021';
  };
  await change('jlink');
  get('speedKhz').value = '4000.00000000000001';
  assert.deepEqual(await saveAndConnect('rtt'), []);
  await change('openocd');
  const external = await saveAndConnect('rtt');
  assert.deepEqual(external.map(([, c]) => [c.backend, c.executable, c.speedKhz]),
    [['openocd', 'openocd', undefined], ['openocd', 'openocd', undefined]]);
  get('channel').value = '1e-400';
  await change('socket');
  assert.deepEqual(await saveAndConnect('rtt'),
    [['Terminal.SaveSettings', { backend: 'socket' }], ['Terminal.Connect', { backend: 'socket' }]]);
  await change('openocd');
  assert.deepEqual(await saveAndConnect('rtt'), []);
  get('channel').value = '0';
  await change('jlink');
  assert.deepEqual(await saveAndConnect('rtt'), []);
});

test('RTT decimal inputs reject clipped suffixes before they become a valid upper bound', async () => {
  const { readFileSync } = await import('node:fs');
  const html = readFileSync(new URL('../frontend/index.html', import.meta.url), 'utf8');
  for (const [id, max] of [['speedKhz', '100000'], ['searchSize', '67108864'], ['channel', '255']]) {
    const tag = html.match(new RegExp('<input[^>]+id="' + id + '"[^>]+>'))[0];
    assert.doesNotMatch(tag, /type="number"/);
    const cap = Number(tag.match(/maxlength="(\d+)"/)?.[1]);
    assert.equal(cap, max.length + 2);
    await rttDraft('jlink');
    const field = mock.get(id);
    for (const value of [max + '😀', max + '00000']) {
      field.value = value.slice(0, cap).replace(/[\ud800-\udbff]$/, '');
      await field.events.input({ inputType: 'insertFromPaste' });
      assert.deepEqual(await saveAndConnect('rtt'), []);
    }
  }
});

test('a noncancelable numeric RTT drop clears an old command and cannot select channel zero', async () => {
  await rttDraft('openocd', { channel: 5 });
  const field = mock.get('channel');
  mock.get('sendText').value = 'old draft';
  await field.events.drop({ dataTransfer: { getData: () => '0\n0' }, cancelable: false, preventDefault() {} });
  assert.equal(mock.get('sendText').value, '');
  await field.events.beforeinput({ inputType: 'insertFromDrop', data: '00', cancelable: false, preventDefault() {} });
  field.value = '00';
  await field.events.input({ data: '00', inputType: 'insertFromDrop' });
  assert.equal(field.value, '');
  assert.match(field.error, /换行/);
  assert.deepEqual(await saveAndConnect('rtt'), []);
  field.value = '000';
  await field.events.input({ inputType: 'insertText', data: '000' });
  assert.deepEqual((await saveAndConnect('rtt')).map(([, rtt]) => rtt.channel), [0, 0]);
});

test('a stale RTT IME commit cannot replace a channel restored from another profile', async () => {
  await rttDraft('jlink', { channel: 7 });
  const field = mock.get('channel');
  await field.events.compositionstart();
  await field.events.compositionend({ data: '13' });
  assert.deepEqual(await saveAndConnect('rtt'), []);
  await rttDraft('openocd', { channel: 0 });
  assert.equal(field.value, '0');
  field.value = '13';
  await field.events.input({ data: '13', inputType: 'insertFromComposition' });
  assert.deepEqual(await saveAndConnect('rtt'), []);
  await field.events.compositionstart();
  field.value = '13';
  await field.events.compositionend({ data: '13' });
  assert.deepEqual((await saveAndConnect('rtt')).map(([, rtt]) => rtt.channel), [13, 13]);
});

test('canceling a multiline RTT paste reports the field before any submit and clears the send profile', async () => {
  const { get } = mock;
  const { prefs } = await import('../frontend/ui.js');
  const { activeProfile, selectSendProfile } = await import('../frontend/send.js');
  for (const [id, label] of [['speedKhz', '探针速度'], ['channel', 'RTT 通道'], ['searchSize', '搜索长度']]) {
    await rttDraft('jlink');
    const message = label + '不能含换行，请重新输入。';
    prefs.profiles = ['current', message].map(name => ({ name, config: rttConfig('jlink') }));
    selectSendProfile('current');
    get('sendText').value = 'old draft';
    get('notice').hidden = true;
    get('noticeText').textContent = '';
    await get(id).events.paste({ clipboardData: { getData: () => '1\n2' }, preventDefault() {} });
    assert.equal(get('notice').hidden, false);
    assert.equal(get('noticeText').textContent, message);
    assert.equal(get('sendText').value, '');
    assert.equal(activeProfile(), undefined);
  }
});

const timerIds = ['reconnectMs', 'keepalive', 'idleTimeout'];
async function timerDraft(overrides = {}) {
  const { get, connectionStatus } = mock;
  const { applyConfig } = await import('../frontend/connection.js');
  const { prefs } = await import('../frontend/ui.js');
  prefs.profiles = [];
  get('profileDialog').close();
  get('connectionForm').reportValidity = () => true;
  connectionStatus({ state: 'DISCONNECTED', error: '' }, {}, true);
  applyConfig({ kind: 'tcp-client', address: '127.0.0.1:7100', reconnect: true,
    reconnectMs: 1111, keepAliveSeconds: 17, idleTimeoutSeconds: 33, ...overrides });
}
async function timerCalls() {
  const n = mock.configs.length;
  await saveAndConnect('reconnectMs');
  return mock.configs.slice(n).map((c, i) => {
    const config = c.profiles?.[0].config ?? c;
    return [mock.sent[n + i][0], config.reconnectMs, config.keepAliveSeconds, config.idleTimeoutSeconds];
  });
}
const timerPair = (...values) => [['Terminal.SaveSettings', ...values], ['Terminal.Connect', ...values]];
async function enterTime(id, raw, source = 'beforeinput') {
  const field = mock.get(id);
  const transfer = { getData: () => raw };
  let blocked = false;
  await field.events[source]?.({ data: raw, dataTransfer: transfer, clipboardData: transfer,
    preventDefault() { blocked = true; } });
  if (!blocked) {
    field.value = raw.replace(/[\r\n]/g, '');
    await field.events.input?.({ inputType: 'insertText', data: field.value });
  }
  await field.events.blur?.();
}
for (const [source, values] of [
  ['paste', ['1\n500', '1\r\n5', '3\r0']],
  ['drop', ['10\n0', '0\r\n0', '0\n0']],
  ['beforeinput', ['1e3', '1e-400', '1e-400']],
]) {
  test('connection timers reject joined or underflowed values after blur: ' + source, async () => {
    await timerDraft();
    for (const [i, value] of values.entries()) await enterTime(timerIds[i], value, source);
    assert.deepEqual(await timerCalls(), []);
    for (const [i, value] of ['1500', '0', '0'].entries()) await enterTime(timerIds[i], value);
    assert.deepEqual(await timerCalls(), timerPair(1500, 0, 0));
  });
}

test('each active timer validates its own decimal digits and bounds before saving or connecting', async () => {
  for (const [id, min, max] of [['reconnectMs', 100, 60000], ['keepalive', 0, 3600], ['idleTimeout', 0, 86400]]) {
    for (const invalid of ['150.000000000000001', '1e-400', '1e3', '', ' 100', '0xFF', '+100', '000000', min - 1, max + 1]) {
      await timerDraft();
      mock.get(id).value = String(invalid);
      assert.deepEqual(await timerCalls(), [], id + ' ' + invalid);
    }
  }
});

test('old timer settings cannot be normalized into a valid value on load', async () => {
  for (const key of ['reconnectMs', 'keepAliveSeconds', 'idleTimeoutSeconds']) {
    for (const raw of ['1\n00', '1e3', null, [100]]) {
      await timerDraft({ [key]: raw });
      for (const id of timerIds) mock.get(id).value = String(mock.get(id).value).replace(/[\r\n]/g, '');
      assert.deepEqual(await timerCalls(), [], key);
    }
  }
});

test('timer limits, explicit zeros and disabled defaults follow the connection mode', async () => {
  await timerDraft({ reconnect: false, reconnectMs: '1e3', keepAliveSeconds: '0000', idleTimeoutSeconds: '00000' });
  assert.deepEqual(await timerCalls(), timerPair(1500, 0, 0));
  mock.get('reconnect').checked = true;
  await mock.get('reconnect').events.change();
  assert.deepEqual(await timerCalls(), []);
  await enterTime('reconnectMs', '00100');
  assert.deepEqual(await timerCalls(), timerPair(100, 0, 0));
  await timerDraft({ kind: 'tcp-server', reconnect: false, reconnectMs: 60000, keepAliveSeconds: 3600, idleTimeoutSeconds: 86400 });
  assert.deepEqual(await timerCalls(), timerPair(60000, 3600, 86400));
  await enterTime('reconnectMs', '1e3');
  assert.deepEqual(await timerCalls(), []);
  await timerDraft({ kind: 'rtt', rtt: { backend: 'socket' }, keepAliveSeconds: 0, idleTimeoutSeconds: 0 });
  assert.deepEqual(await timerCalls(), timerPair(1111, 0, 0));
  await enterTime('keepalive', '0e0');
  assert.deepEqual(await timerCalls(), []);
  await serialDraft();
  assert.deepEqual(await timerCalls(), timerPair(1500, 0, 0));
  await enterTime('idleTimeout', '1e-400');
  assert.deepEqual(await timerCalls(), []);
});

test('a canceled timer paste reports immediately without discarding a command draft', async () => {
  const { get } = mock;
  await timerDraft();
  get('sendText').value = 'unchanged';
  get('notice').hidden = true;
  get('options').open = false;
  await enterTime('idleTimeout', '0\n0', 'paste');
  assert.equal(get('notice').hidden, false);
  assert.match(get('noticeText').textContent, /空闲超时.*换行/);
  assert.deepEqual(await timerCalls(), []);
  assert.equal(get('options').open, true);
  assert.equal(get('sendText').value, 'unchanged');
});

test('timer fields detect native clipping and reject a stale IME continuation after reloading settings', async () => {
  const { readFileSync } = await import('node:fs');
  const html = readFileSync(new URL('../frontend/index.html', import.meta.url), 'utf8');
  for (const [id, max] of [['reconnectMs', '60000'], ['keepalive', '3600'], ['idleTimeout', '86400']]) {
    const tag = html.match(new RegExp('<input[^>]+id="' + id + '"[^>]+>'))[0];
    assert.doesNotMatch(tag, /type="number"/);
    const cap = Number(tag.match(/maxlength="(\d+)"/)?.[1]);
    assert.equal(cap, max.length + 2);
    await timerDraft();
    await enterTime(id, (max + '😀').slice(0, cap).replace(/[\ud800-\udbff]$/, ''));
    assert.deepEqual(await timerCalls(), []);
    const field = mock.get(id);
    await field.events.compositionstart();
    await field.events.compositionend({ data: '120' });
    await timerDraft();
    field.value = '120';
    await field.events.input({ inputType: 'insertFromComposition', data: '120' });
    assert.deepEqual(await timerCalls(), []);
    await enterTime(id, max);
    assert.equal((await timerCalls()).length, 2);
  }
});

async function setRetry(enabled) {
  mock.get('reconnect').checked = enabled;
  await mock.get('reconnect').events.change();
}
function timerStatus(state) {
  mock.connectionStatus({ state, at: new Date().toISOString(), endpoint: '127.0.0.1:7100', error: '' }, {}, true, 19, 1, !!mock.get('reconnect').checked);
}
async function saveOnline() {
  const { get, configs, sent } = mock;
  await get('saveProfile').events.click();
  assert.ok(get('profileDialog').open, 'online profile should open');
  get('profileName').value = 'online';
  await get('profileName').events.input();
  await submitProfile();
  assert.equal(sent.at(-1)[0], 'Terminal.SaveSettings');
  return configs.at(-1).profiles[0].config;
}
for (const value of ['4321', '4\n321']) {
  test('online retry ignores the ' + (value.includes('\n') ? 'rejected' : 'valid') + ' offline draft', async () => {
    const { get, configs, sent } = mock;
    await timerDraft();
    await enterTime('reconnectMs', value, 'paste');
    await setRetry(false);
    await get('connectionForm').events.submit({ preventDefault() {} });
    assert.equal(sent.at(-1)[0], 'Terminal.Connect');
    assert.equal(configs.at(-1).reconnectMs, 1500);
    timerStatus('CONNECTED');
    await setRetry(true);
    assert.equal(sent.at(-1)[0], 'Terminal.Reconnect');
    assert.equal(configs.at(-1), true);
    const saved = await saveOnline();
    assert.equal(saved.reconnectMs, 1500);
    assert.equal(saved.reconnect, true);
    timerStatus('DISCONNECTED');
    assert.equal(get('reconnectMs').disabled, false);
    assert.deepEqual(await timerCalls(), value === '4321' ? timerPair(4321, 17, 33) : []);
  });
}
test('disabling retry online keeps the active interval through profile save', async () => {
  await timerDraft();
  await mock.get('connectionForm').events.submit({ preventDefault() {} });
  timerStatus('CONNECTED');
  await setRetry(false);
  const saved = await saveOnline();
  assert.equal(saved.reconnect, false);
  assert.equal(saved.reconnectMs, 1111);
});

test('online timer controls stay outside native validation across all connection modes', async () => {
  const { get, configs } = mock;
  for (const kind of ['tcp-client', 'tcp-server', 'rtt', 'serial']) {
    if (kind === 'serial') await serialDraft();
    else await timerDraft({ kind, rtt: { backend: 'socket' } });
    get('rttBackend').selectedOptions = [{ textContent: 'RTT' }];
    await get('connectionForm').events.submit({ preventDefault() {} });
    const sent = configs.at(-1);
    assert.equal(sent.kind, kind);
    timerStatus('CONNECTED');
    get('connectionForm').reportValidity = () => timerIds.every(id => get(id).disabled);
    for (const id of timerIds) await enterTime(id, '1\n00', 'paste');
    const saved = await saveOnline();
    for (const key of ['reconnectMs', 'keepAliveSeconds', 'idleTimeoutSeconds'])
      assert.equal(saved[key], sent[key], kind + ' ' + key);
  }
});

test('remote link settings replace online timers even when retry starts off', async () => {
  const { applyConfig } = await import('../frontend/connection.js');
  await timerDraft();
  timerStatus('CONNECTED');
  const remote = { kind: 'tcp-client', address: '127.0.0.1:8100', reconnect: false,
    reconnectMs: 2700, keepAliveSeconds: 0, idleTimeoutSeconds: 60 };
  applyConfig(remote);
  await setRetry(true);
  const saved = await saveOnline();
  assert.deepEqual([saved.reconnectMs, saved.keepAliveSeconds, saved.idleTimeoutSeconds], [2700, 0, 60]);
  applyConfig({ ...remote, reconnectMs: '2\n700' });
  await mock.get('saveProfile').events.click();
  assert.equal(mock.get('profileDialog').open, false);
});

test('failed connection leaves the offline interval editable and validated', async () => {
  const { get } = mock;
  await timerDraft();
  await setRetry(false);
  const call = window.mygo.call;
  try {
    window.mygo.call = () => { throw new Error('connection failed'); };
    await get('connectionForm').events.submit({ preventDefault() {} });
  } finally {
    window.mygo.call = call;
  }
  timerStatus('DISCONNECTED');
  await setRetry(true);
  assert.deepEqual(await timerCalls(), timerPair(1111, 17, 33));
  await enterTime('reconnectMs', '11\n11');
  assert.deepEqual(await timerCalls(), []);
});

test('MCP policy changes preserve valid and rejected offline drafts until the next link', async () => {
  globalThis.ResizeObserver = class { observe() {} };
  const { syncRemote } = await import('../frontend/mcp.js');
  const { get, configs } = mock;
  const remote = { mcp: { mode: 'control' }, link: 0, policy: 0, reset: 0 };
  async function sync(config) {
    const call = window.mygo.call;
    try {
      window.mygo.call = method => {
        assert.equal(method, 'Terminal.LinkConfig');
        return config;
      };
      return await syncRemote(remote);
    } finally {
      window.mygo.call = call;
    }
  }
  for (const value of ['4321', '4\n321']) {
    await timerDraft();
    await enterTime('reconnectMs', value, 'paste');
    await setRetry(false);
    await get('connectionForm').events.submit({ preventDefault() {} });
    const active = configs.at(-1);
    timerStatus('CONNECTED');
    remote.policy++;
    assert.equal(await sync({ ...active, reconnect: true }), false);
    assert.equal(get('reconnect').checked, true);
    assert.equal((await saveOnline()).reconnectMs, 1500);
    timerStatus('DISCONNECTED');
    assert.deepEqual(await timerCalls(), value === '4321' ? timerPair(4321, 17, 33) : []);
  }
  await serialDraft();
  await setRetry(true);
  await enterTime('reconnectMs', '4\n321', 'paste');
  await setRetry(false);
  await get('connectionForm').events.submit({ preventDefault() {} });
  const serial = configs.at(-1);
  assert.equal(serial.kind, 'serial');
  timerStatus('CONNECTED');
  remote.policy++;
  assert.equal(await sync({ ...serial, dtr: true, rts: false }), false);
  const saved = await saveOnline();
  assert.deepEqual([saved.dtr, saved.rts, saved.reconnectMs], [true, false, 1500]);
  timerStatus('DISCONNECTED');
  await setRetry(true);
  assert.equal(get('reconnectMs').validity.customError, true);

  remote.link++;
  assert.equal(await sync({ ...defaultTimes, kind: 'tcp-client', address: 'localhost:7100',
    reconnect: true, reconnectMs: 2700 }), true);
  timerStatus('CONNECTED');
  assert.equal((await saveOnline()).reconnectMs, 2700);
  timerStatus('DISCONNECTED');
  assert.deepEqual(await timerCalls(), timerPair(2700, 15, 0));
});

test('desktop signal controls ignore stale acknowledgments and require a selected connection', async () => {
  const { get, connectionStatus } = mock;
  const calls = [], pending = Promise.withResolvers();
  const original = window.mygo.call;
  get('kind').value = 'serial';
  const live = { state: 'CONNECTED', endpoint: 'COM7', error: '', at: new Date().toISOString() };
  const apply = () => get('applySignals').events.click();
  window.mygo.call = (...args) => { calls.push(args); return calls.length === 1 ? pending.promise : undefined; };
  try {
    connectionStatus(live, {}, true, 41);
    get('dtr').checked = true;
    get('rts').checked = false;
    get('toast').textContent = 'next';
    const old = apply();
    connectionStatus(live, {}, false, 42);
    pending.resolve();
    await old;
    assert.equal(get('toast').textContent, 'next');
    connectionStatus(live, {}, false, 0);
    await apply();
    assert.equal(calls.length, 1);
    connectionStatus(live, {}, false, 42);
    await apply();
    assert.deepEqual(calls, [['Terminal.Signals',41,true,false], ['Terminal.Signals',42,true,false]]);
    assert.equal(get('toast').textContent, '已更新 DTR / RTS');
  } finally {
    window.mygo.call = original;
  }
});

test('desktop signal controls isolate pending requests across poll errors and checkbox changes', async () => {
  const { clearSignalTarget } = await import('../frontend/connection.js');
  const { get, connectionStatus } = mock;
  const original = window.mygo.call;
  get('kind').value = 'serial';
  const live = { state: 'CONNECTED', endpoint: 'COM7', error: '', at: new Date().toISOString() };
  const poll = id => connectionStatus(live, {}, false, id);
  const apply = () => get('applySignals').events.click();
  const calls = [];
  try {
    for (const action of ['edit', 'miss', 'replace']) {
      const pending = Promise.withResolvers();
      const count = calls.length;
      window.mygo.call = (...args) => { calls.push(args); return pending.promise; };
      get('toast').textContent = get('noticeText').textContent = 'new';
      poll(51);
      get('dtr').checked = true;
      get('rts').checked = false;
      const old = apply();
      poll(51);
      if (action === 'miss') {
        clearSignalTarget();
        await apply();
        poll(51);
      }
      const duplicate = apply();
      if (action === 'replace') poll(52);
      if (action === 'edit') get('rts').checked = true;
      if (action === 'replace') pending.reject(Error('stale error'));
      else pending.resolve();
      await Promise.all([old, duplicate]);
      assert.equal(calls.length, count + 1, action);
      assert.equal(get('applySignals').disabled, false);
      assert.equal(get('toast').textContent, 'new', action);
      assert.equal(get('noticeText').textContent, 'new', action);
    }
  } finally {
    window.mygo.call = original;
  }
});

test('desktop disconnect targets a single session across connection changes and imports', async () => {
  const { get, connectionStatus } = mock;
  const original = window.mygo.call;
  const calls = [];
  window.mygo.call = (...args) => args[0] === 'Terminal.Disconnect' ? calls.push(args) : original(...args);
  const stop = () => get('disconnect').events.click();
  const poll = (state, id, retryAt = 0) => connectionStatus({
    state, retryAt, endpoint: 'COM7', error: '', at: new Date().toISOString(),
  }, {}, true, state === 'CONNECTED' ? 9 : 0, id);
  try {
    for (const invalid of [undefined, 0, -1, 1.1, Number.MAX_SAFE_INTEGER + 1]) {
      poll('CONNECTED', invalid);
      assert.equal(get('disconnect').disabled, true);
      await stop();
    }
    poll('DISCONNECTED', 1);
    await stop();
    assert.deepEqual(calls, []);
    for (const [id, state] of ['CONNECTING','LISTENING','CONNECTED','IMPORTING','DISCONNECTED'].entries()) {
      poll(state, id + 1, state === 'DISCONNECTED' ? Date.now() + 5000 : 0);
      assert.equal(get('disconnect').disabled, false);
      await stop();
      assert.deepEqual(calls.at(-1), ['Terminal.Disconnect', id + 1]);
    }
  } finally {
    window.mygo.call = original;
  }
});

test('desktop disconnect ignores late errors and revokes the target after missed polls', async () => {
  const { get, connectionStatus } = mock;
  const { clearDisconnectTarget } = await import('../frontend/connection.js');
  const original = window.mygo.call;
  const poll = id => connectionStatus({state:'CONNECTED',endpoint:'COM7',error:'',at:new Date().toISOString()}, {}, true, 9, id);
  const stop = () => get('disconnect').events.click();
  try {
    for (const action of ['replace','miss']) {
      const pending = Promise.withResolvers();
      const calls = [];
      window.mygo.call = (...args) => { calls.push(args); return pending.promise; };
      poll(21);
      get('noticeText').textContent = 'new';
      const old = stop();
      if (action === 'miss') {
        clearDisconnectTarget();
        await stop();
        poll(21);
      } else poll(22);
      await stop();
      pending.reject(Error('old error'));
      await old;
      assert.deepEqual(calls, [['Terminal.Disconnect', 21]]);
      assert.equal(get('noticeText').textContent, 'new');
      clearDisconnectTarget();
      assert.equal(get('disconnect').disabled, true);
      await stop();
      assert.equal(calls.length, 1);
      poll(22);
      assert.equal(get('disconnect').disabled, false);
    }
  } finally {
    window.mygo.call = original;
  }
});

test('desktop reconnect ignores a late failure after a new link or remote policy update', async () => {
  const { applyConfig, applyPolicy } = await import('../frontend/connection.js');
  const { get, connectionStatus } = mock;
  const original = window.mygo.call;
  const config = { ...defaultTimes, kind: 'tcp-client', address: '127.0.0.1:7100', reconnect: false };
  const poll = id => connectionStatus({ state: 'CONNECTED', endpoint: config.address, error: '', at: new Date().toISOString() }, {}, true, id, 1, id === 22);
  try {
    for (const action of ['replace', 'policy']) {
      const pending = Promise.withResolvers();
      const calls = [];
      window.mygo.call = (...args) => { calls.push(args); return pending.promise; };
      applyConfig(config);
      poll(21);
      const old = setRetry(true);
      if (action === 'replace') {
        applyConfig({...config,reconnect:true});
        poll(22);
      } else applyPolicy({...config,reconnect:true});
      get('noticeText').textContent = 'new';
      pending.reject(Error('old failure'));
      await old;
      assert.equal(get('reconnect').checked, true);
      assert.equal(get('noticeText').textContent, 'new');
      assert.deepEqual(calls, [['Terminal.Reconnect', 21, true]]);
    }
  } finally {
    window.mygo.call = original;
  }
});

test('desktop reconnect rejects duplicate writes and reconciles a new peer or poll recovery', async () => {
  const { applyConfig, clearReconnectTarget, reconnectPoll } = await import('../frontend/connection.js');
  const { get, connectionStatus } = mock;
  const original = window.mygo.call;
  const field = get('reconnect');
  const config = { ...defaultTimes, kind: 'tcp-client', address: '127.0.0.1:7100', reconnect: false };
  const poll = (id, value, revision) => connectionStatus({
    state: 'CONNECTED', endpoint: config.address, error: '', at: new Date().toISOString(),
  }, {}, false, id, 12, value, revision);
  try {
    applyConfig(config);
    const pending = Promise.withResolvers();
    const calls = [];
    window.mygo.call = (...args) => { calls.push(args); return pending.promise; };
    poll(81, false);
    const before = reconnectPoll();
    const old = setRetry(true);
    assert.equal(field.disabled, true);
    await field.events.change();
    assert.equal(get('saveProfile').disabled, true);
    clearReconnectTarget();
    assert.equal(get('saveProfile').disabled, true);
    await get('saveProfile').events.click();
    assert.equal(!!get('profileDialog').open, false);
    assert.equal(field.disabled, true);
    await field.events.change();
    poll(81, false);
    assert.equal(field.disabled, true);
    await field.events.change();
    poll(82, false, before);
    assert.equal(get('saveProfile').disabled, false);
    assert.equal(field.disabled, false);
    assert.equal(field.checked, false);
    pending.reject(Error('late error'));
    await old;
    assert.deepEqual(calls, [['Terminal.Reconnect', 81, true]]);
    assert.equal(field.checked, false);
    window.mygo.call = (...args) => calls.push(args);
    const stale = reconnectPoll();
    await setRetry(true);
    poll(82, false, stale);
    assert.equal(field.checked, true);
    poll(82, false);
    assert.equal(field.checked, false);
    assert.deepEqual(calls.at(-1), ['Terminal.Reconnect', 82, true]);
    for (const [id, value] of [[0, false], [1.1, false], [81, undefined]]) {
      poll(id, value);
      assert.equal(field.disabled, true);
      await field.events.change();
    }
    assert.equal(calls.length, 2);
  } finally {
    window.mygo.call = original;
  }
});

test('desktop reconnect keeps offline edits and rolls back a current write failure', async () => {
  const { get, connectionStatus } = mock;
  const original = window.mygo.call;
  const field = get('reconnect');
  const poll = (state, id) => connectionStatus({
    state, endpoint: '127.0.0.1:7100', error: '', at: new Date().toISOString(),
  }, {}, false, id, 5, false);
  const pending = Promise.withResolvers();
  const calls = [];
  try {
    window.mygo.call = (...args) => { calls.push(args); return pending.promise; };
    poll('CONNECTED', 91);
    const old = setRetry(true);
    poll('DISCONNECTED', 0);
    assert.equal(field.disabled, false);
    await setRetry(false);
    await setRetry(true);
    pending.reject(Error('old error'));
    await old;
    assert.equal(field.checked, true);
    assert.equal(calls.length, 1);
    poll('CONNECTED', 92);
    await setRetry(true);
    assert.equal(field.checked, false);
    assert.equal(field.disabled, false);
    assert.equal(calls.length, 2);
  } finally {
    window.mygo.call = original;
  }
});

test('desktop reconnect ignores a delayed same-link policy after online and offline edits', async () => {
  globalThis.ResizeObserver = class { observe() {} };
  const { syncRemote } = await import('../frontend/mcp.js');
  const { applyConfig, reconnectPoll } = await import('../frontend/connection.js');
  const { get, connectionStatus } = mock;
  const original = window.mygo.call;
  const config = { ...defaultTimes, kind: 'tcp-client', address: '127.0.0.1:7100', reconnect: true };
  const remote = { mcp: { mode: 'control' }, link: 1, policy: 50, reset: 0 };
  try {
    window.mygo.call = () => config;
    await syncRemote(remote);
    for (const state of ['CONNECTED', 'DISCONNECTED']) {
      applyConfig(config);
      const poll = revision => connectionStatus({
        state, endpoint: config.address, error: '', at: new Date().toISOString(),
      }, {}, false, 93, 7, true, revision);
      poll();
      const revision = reconnectPoll();
      const pending = Promise.withResolvers();
      window.mygo.call = method => method === 'Terminal.LinkConfig' ? pending.promise : undefined;
      remote.policy++;
      const old = syncRemote(remote, undefined, revision);
      await setRetry(false);
      pending.resolve(config);
      await old;
      poll(revision);
      assert.equal(get('reconnect').checked, false);
      assert.equal(get('saveProfile').disabled, false);
    }
  } finally {
    window.mygo.call = original;
  }
});

test('desktop reconnect waits for a fresh poll before saving after same-link recovery', async () => {
  const { clearReconnectTarget, reconnectPoll } = await import('../frontend/connection.js');
  const { get, connectionStatus } = mock;
  const original = window.mygo.call;
  const poll = revision => connectionStatus({
    state: 'CONNECTED', endpoint: '127.0.0.1:7100', error: '', at: new Date().toISOString(),
  }, {}, false, 96, 8, true, revision);
  try {
    const pending = Promise.withResolvers();
    window.mygo.call = () => pending.promise;
    poll();
    const old = setRetry(false);
    clearReconnectTarget();
    const revision = reconnectPoll();
    pending.reject(Error('late'));
    await old;
    poll(revision);
    assert.equal(get('saveProfile').disabled, true);
    assert.equal(get('reconnect').disabled, true);
    poll();
    assert.equal(get('reconnect').checked, true);
    assert.equal(get('saveProfile').disabled, false);
  } finally {
    window.mygo.call = original;
  }
});

test('desktop profile retries both replacements and policy updates when LinkConfig no longer matches Poll', async () => {
  globalThis.ResizeObserver = class { observe() {} };
  const { get } = mock;
  const { createPoll } = await import('../frontend/poll.js');
  const { initSend } = await import('../frontend/send.js');
  initSend();
  await timerDraft();
  const a = { ...defaultTimes, kind: 'tcp-client', address: '127.0.0.1:7100', reconnect: false };
  const b = { ...a, address: '127.0.0.1:8100', reconnect: true, reconnectMs: 4000 };
  const remote = { mcp: { mode: 'control' }, link: 101, policy: 0, reset: 0 };
  const frame = (config, id) => ({
    status: { state: 'CONNECTED', endpoint: config.address, error: '', at: new Date().toISOString() },
    recording: { active: false, path: '' }, revision: 0, remote: { ...remote },
    connectionId: id, sessionId: id + 10, sourceId: id + 20, liveReconnect: config.reconnect,
  });
  const original = window.mygo.call, timeout = globalThis.setTimeout;
  let current = frame(a, 101), config = a, requests = [];
  window.mygo.call = (method, ...args) => {
    if (method === 'Terminal.Startup') return { revision: 0, settings: { profiles: [], highlights: [] } };
    if (method === 'Terminal.Poll') return current;
    if (method === 'Terminal.LinkConfig') {
      requests.push(args);
      return config;
    }
    return original(method, ...args);
  };
  get('empty').hidden = true;
  globalThis.setTimeout = () => {};
  try {
    const poll = createPoll(() => {});
    await poll();
    for (const change of ['policy', 'link']) {
      remote[change]++;
      current = frame(a, 101);
      const stale = Promise.withResolvers();
      config = stale.promise;
      requests = [];
      const pending = poll();
      await new Promise(setImmediate);
      stale.resolve(null);
      await pending;
      assert.equal(get('saveProfile').disabled, true);
      await get('saveProfile').events.click();
      assert.equal(get('profileDialog').open, false);
      assert.deepEqual(requests, [[111, 101, 121]]);
      config = a;
      await poll();
      assert.equal(requests.length, 2);
      assert.equal(get('saveProfile').disabled, false);
      assert.equal(get('reconnect').checked, false);
    }
    // The engine has opened B but the MCP link notification is still pending.
    // A policy notification for A may already be visible, or neither counter
    // may have changed. Neither case can reuse A's form or its timers.
    for (const [configForSession, id] of [[b, 102], [a, 103]]) {
      if (id === 102) remote.policy++;
      current = frame(configForSession, id);
      config = configForSession;
      await poll();
      assert.equal(get('activeEndpoint').textContent, config.address);
      const saved = await saveOnline();
      assert.equal(saved.address, config.address);
      assert.equal(saved.reconnect, config.reconnect);
      assert.equal(saved.reconnectMs, config.reconnectMs);
    }
  } finally {
    globalThis.setTimeout = timeout;
    window.mygo.call = original;
  }
});

test('desktop profile follows new remote sessions before the link notice', async () => {
  globalThis.ResizeObserver = class { observe() {} };
  const { get } = mock;
  const { createPoll } = await import('../frontend/poll.js');
  const { initSend } = await import('../frontend/send.js');
  initSend();
  await timerDraft();
  const tcp = { ...defaultTimes, kind: 'tcp-client', address: '127.0.0.1:8100', reconnect: true, reconnectMs: 4000 };
  const serial = { ...defaultTimes, kind: 'serial', port: 'COM7', baud: 115200, parity: 'none', dataBits: 8,
    stopBits: '1', dtr: true, rts: false, reconnect: false };
  const remote = { mcp: { mode: 'control' }, link: 0, policy: 0, reset: 0 };
  const original = window.mygo.call, timeout = globalThis.setTimeout;
  let current, config, opening, requested;
  const requests = [], signals = [];
  window.mygo.call = (method, ...args) => {
    if (method === 'Terminal.Startup') return { revision: 0, settings: { profiles: [], highlights: [] } };
    if (method === 'Terminal.Poll') return { ...current, remote: { ...remote } };
    if (method === 'Terminal.LinkConfig') {
      requests.push(args);
      if (config instanceof Error) throw config;
      return config;
    }
    if (method === 'Terminal.Connect' && opening) {
      requested = args[0];
      return opening.promise;
    }
    if (method === 'Terminal.Signals') return signals.push(args);
    return original(method, ...args);
  };
  get('empty').hidden = true;
  globalThis.setTimeout = () => {};
  try {
    const poll = createPoll(() => {});
    const show = async (c, id, state = 'CONNECTED', localSession = false, reply = c) => {
      config = reply;
      current = {
        status: { state, endpoint: c.address || c.port, error: '', source: state === 'IMPORTING' ? 'file' : '', at: new Date().toISOString() },
        recording: { active: false, path: '' }, revision: 0, localSession,
        connectionId: state === 'CONNECTED' ? id : 0, sessionId: state === 'DISCONNECTED' ? 0 : id + 10,
        sourceId: id + 20, liveReconnect: c.reconnect,
      };
      await poll();
    };
    await show(tcp, 501);
    assert.deepEqual(requests, [[511, 501, 521]]);
    assert.equal((await saveOnline()).address, tcp.address);
    await show(tcp, 502, 'DISCONNECTED');
    get('sendText').value = 'old device';
    await get('sendText').events.input({ inputType: 'insertText', data: 'old device' });
    await show(serial, 503);
    assert.equal(get('sendText').value, '');
    await show(serial, 504, 'DISCONNECTED');
    const b = { ...serial, port: 'COM8', baud: 9600, dtr: false, rts: true, reconnect: true };
    await show(b, 505, 'CONNECTED', false, null);
    assert.equal(get('saveProfile').disabled, true);
    assert.equal(get('applySignals').disabled, true);
    config = Error('configuration unavailable');
    await poll();
    assert.equal(get('saveProfile').disabled, true);
    assert.equal(get('applySignals').disabled, true);
    config = b;
    await poll();
    assert.deepEqual(requests.slice(-3), Array(3).fill([515, 505, 525]));
    assert.equal(get('activeEndpoint').textContent, 'COM8');
    assert.equal(get('applySignals').disabled, false);
    await get('applySignals').events.click();
    assert.deepEqual(signals, [[505, false, true]]);
    assert.equal((await saveOnline()).baud, 9600);
    await show(b, 506, 'IMPORTING');
    remote.policy++;
    await show(tcp, 507);
    const saved = await saveOnline();
    assert.deepEqual([saved.address, saved.reconnectMs], [tcp.address, 4000]);

    // A late link notice must not clear a command typed for this session.
    get('sendText').value = 'draft';
    remote.link++;
    await poll();
    assert.equal(get('sendText').value, 'draft');
    await show(tcp, 508, 'DISCONNECTED');
    await enterTime('reconnectMs', '4321', 'paste');
    await setRetry(false);
    await get('connectionForm').events.submit({ preventDefault() {} });
    get('sendText').value = 'local';
    await get('sendText').events.input({ inputType: 'insertText', data: 'local' });
    remote.link++;
    await show({ ...tcp, reconnectMs: 1500, reconnect: false }, 509, 'CONNECTED', true);
    assert.equal(get('sendText').value, 'local');
    assert.equal((await saveOnline()).reconnectMs, 1500);
    await show(tcp, 510, 'DISCONNECTED');
    await setRetry(true);
    assert.equal(get('reconnectMs').value, '4321');

    // An earlier LinkConfig can arrive during or after a local open.
    const earlier = { ...serial, port: 'COM8' };
    for (const state of ['CONNECTED', 'DISCONNECTED']) {
      await serialDraft(9600);
      get('reconnect').checked = false;
      get('dtr').checked = false;
      get('rts').checked = true;
      requested = undefined;
      remote.link++;
      const reply = Promise.withResolvers();
      const stale = show(earlier, 511, state, false, reply.promise);
      await new Promise(setImmediate);
      opening = Promise.withResolvers();
      const submit = get('connectionForm').events.submit({ preventDefault() {} });
      assert.equal(requested.port, 'COM7');
      if (state === 'CONNECTED') {
        opening.resolve();
        await submit;
      }
      reply.resolve(earlier);
      await stale;
      if (state === 'DISCONNECTED') {
        await poll(); // The entire poll falls inside the local call.
        opening.resolve();
        await submit;
      }
      await show(requested, 512, 'CONNECTED', true);
      assert.equal(get('activeEndpoint').textContent, 'COM7');
      const actual = await saveOnline();
      assert.deepEqual([actual.port, actual.baud], ['COM7', 9600]);
      signals.length = 0;
      await get('applySignals').events.click();
      assert.deepEqual(signals, [[512, false, true]]);
      await show(requested, 513, 'DISCONNECTED');
    }
    // A consumed submission cannot claim a different desktop session.
    await show(tcp, 514, 'CONNECTED', true);
    assert.equal((await saveOnline()).address, tcp.address);
  } finally {
    globalThis.setTimeout = timeout;
    window.mygo.call = original;
  }
});

test('desktop poll restores revocation and discards pending permission state after it is cleared', async t => {
  globalThis.ResizeObserver = class { observe() {} };
  const { get } = mock;
  const { createPoll } = await import('../frontend/poll.js');
  const { initSend } = await import('../frontend/send.js');
  initSend();
  await rttDraft('native', { device: 'STM32F103C8', searchAddress: '' });
  t.mock.timers.enable({ apis: ['setTimeout'] });
  const saved = {
    status: { state: 'DISCONNECTED', error: '' }, recording: {}, revision: 0,
    remote: { mcp: { mode: 'off' }, link: 0, policy: 0, reset: 0 }, jlinkRetryRemembered: true,
  };
  let reply = saved;
  const forget = get('forgetJLinkRetry');
  get('empty').hidden = true;
  t.mock.method(window.mygo, 'call', method => {
    if (method === 'Terminal.Poll') return reply;
    if (method === 'Terminal.Startup') return { revision: 0, settings: { profiles: [], highlights: [] } };
    if (method === 'Terminal.LinkConfig') return {};
    if (method !== 'Terminal.ForgetJLinkRetry') throw new Error(method);
  });
  const poll = createPoll(() => {});
  await poll();
  assert.equal(forget.hidden, false, get('noticeText').textContent);
  const stale = Promise.withResolvers();
  reply = stale.promise;
  const earlier = poll();
  await forget.events.click();
  stale.resolve(saved);
  await earlier;
  assert.equal(forget.hidden, true);
  reply = { ...saved, jlinkRetryRemembered: false };
  await poll();
  assert.equal(forget.hidden, true);
});

test('USB detection works before selecting a chip and failed opens refresh PnP without touching the probe', async () => {
  const { get, connectionStatus } = mock;
  const saved = window.mygo.call;
  const calls = [];
  try {
    await rttDraft('jlink');
    get('rttDetection').value = 'auto';
    await get('rttDetection').events.change();
    get('rttDevice').value = '';
    assert.equal(get('usbCheck').hidden, false);
    window.mygo.call = async (method, open) => {
      assert.equal(method, 'Terminal.CheckJLinkUSB');
      calls.push(open);
      return { interfaces: [
        { id: 'VID_1366&PID_0105&MI_00', service: 'JLinkCDC' },
        { id: 'VID_1366&PID_0105&MI_02', service: 'jlink', vendorInterface: true },
        { id: 'VID_1366&PID_0105', service: 'usbccgp' },
      ],
        devices: open ? [{ pid: '0105', code: -5 }] : [] };
    };
    await get('checkUSB').events.click();
    assert.match(get('usbDetails').textContent, /LIBUSB_ERROR_NOT_FOUND/);
    assert.equal(get('usbEvidenceTitle').textContent, 'LIBUSB_ERROR_NOT_FOUND');
    assert.equal(get('usbEvidence').open, false);
    assert.match(get('usbAdvice').textContent, /MI_02.*无法打开/);
    assert.match(get('usbBinding').textContent, /MI_02（Interface 2）/);
    assert.equal(get('usbGuide').hidden, false);
    const error = 'Warn : Failed to open device: LIBUSB_ERROR_NOT_FOUND\nError: No J-Link device found';
    connectionStatus({ state: 'DISCONNECTED', error }, {}, true);
    await new Promise(setImmediate);
    assert.deepEqual(calls, [true, false]);
    assert.equal(get('transportError').textContent, error);
    assert.match(get('usbDetails').textContent, /MI_00/);
    assert.doesNotMatch(get('usbDetails').textContent, /LIBUSB/);
    assert.equal(get('usbEvidenceTitle').textContent, '接口与驱动详情');
    const launches = [];
    window.mygo.call = async (...args) => { launches.push(args); };
    await Promise.all([get('deviceManager').events.click(), get('deviceManager').events.click()]);
    assert.deepEqual(launches, [['Terminal.OpenDeviceManager']]);
    assert.equal(get('deviceManager').disabled, false);
    await get('useNative').events.click();
    assert.equal(get('rttBackend').value, 'native');
    assert.equal(get('usbReport').hidden, true);
    assert.equal(get('networkFields').hidden, true);
    assert.equal(get('rttDevice').value, '');
    assert.deepEqual(launches, [['Terminal.OpenDeviceManager']]);
    get('rttBackend').value = 'jlink';
    await get('rttBackend').events.change();
    assert.equal(get('rttFixed').checked, true);
    assert.equal(get('address').value, '127.0.0.1:19021');
    window.mygo.call = async () => ({
      interfaces: [{ id: 'VID_1366&PID_0105&MI_02', service: 'WinUSB', vendorInterface: true }],
      devices: [{ pid: '0105', code: 0 }],
    });
    await get('checkUSB').events.click();
    assert.equal(get('usbGuide').hidden, true);
    assert.equal(get('usbBinding').textContent, '');
    assert.match(get('usbAdvice').textContent, /继续验证/);
    get('probe').value = 'stlink';
    await get('probe').events.change();
    assert.equal(get('usbCheck').hidden, true);
    assert.equal(get('usbReport').hidden, true);
  } finally { window.mygo.call = saved; }
});
