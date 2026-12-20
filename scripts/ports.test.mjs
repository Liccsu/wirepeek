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
      configs.push(config);
      sent.push([method, config.port]);
    },
  } });
  get('kind').value = 'serial';
  get('baudPreset').options = ['9600', '115200', '250000', 'custom'].map(value => ({ value }));
  get('baudPreset').value = get('baud').value = '115200';
  get('baud').hidden = get('baud').disabled = true;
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
  applyConfig({ kind: 'serial', receiveEncoding: 'gbk', port: a.name, serialBinding: first.binding, baud: 115200, parity: 'none' });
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
  sendStatus(true);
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
    applyConfig({ kind, address: 'localhost:1', port: 'COM7', baud: 115200, rtt: { backend: 'socket' } });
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
  applyConfig({ kind: 'tcp-client', address: 'localhost:1' });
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
  applyConfig({ kind: 'tcp-client', address: 'localhost:1\n2' });
  assert.equal(get('address').value, '');
  applyConfig({ kind: 'rtt', address: '127.0.0.1:19\r021', rtt: { backend: 'jlink' } });
  assert.equal(get('address').value, '');
  applyConfig({ kind: 'serial', port: 'COM1\n2', baud: 115200 });
  await new Promise(setImmediate);
  assert.equal(get('port').value, '');
  assert.equal(get('ports').value, '');
});

const rttConfig = (backend, overrides = {}) => ({
  kind: 'rtt', address: '127.0.0.1:19021', rtt: {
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
  const config = { kind: 'tcp-client', address: '127.0.0.1:7100', reconnectMs: 1500 };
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
  applyConfig({ kind: 'tcp-client', address: 'localhost:1' });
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
  applyConfig({ kind: 'serial', port: a.name, baud, dataBits: 8, parity: 'none', stopBits: '1' });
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
