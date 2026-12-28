import {
  $,
  bindDecimalInput,
  bytes,
  call,
  clearNotice,
  click,
  confirmAction,
  element,
  guardSingleLine,
  icon,
  notify,
  on,
  prefs,
  pressed,
  report,
  save,
  text,
} from './ui.js';
import { selectSegment } from './motion.js';
import { portLabel, scanPorts } from './ports.js';
import { reconcileSendProfile, resetSendDraft, resetSendOptions, selectSendProfile } from './send.js';
import { panel } from './panels.js';
import { diagnostic, usbError } from './usb.js';

const names = { serial: '串口', rtt: 'RTT', 'tcp-client': 'TCP 客户端', 'tcp-server': 'TCP 服务端' };
const addresses = new Map();
const fixedListeners = new Set();
let rangeEdited = false;
let devices = [], windowsUSB = false, checkingUSB = false, usbRevision = 0;
let runtime, checkingRuntime = false, forgettingRetry = false;
let addressKey = '',
  customBaud,
  bundled = false,
  busy = false,
  submitting = false;
// A poll may use the form only if no local open overlaps its replies.
// A failed open also ends the previous revision.
export let formRevision = { submitted: false };
let current = { state: 'DISCONNECTED' };
let connectedAt = 0, releasedAt = '';
// Keep the expected key across refreshes and explicit port changes.
let serialBinding = '', releasedBinding = '';
let detected = null,
  scanFailed = false,
  scannedAt = 0;
const kind = () => $('kind').value;
const backend = () => $('rttBackend').value;
const nativeRTT = () => kind() === 'rtt' && backend() === 'native';
const connectBlocked = () => busy || submitting || checkingUSB ||
  (nativeRTT() && (checkingRuntime || forgettingRetry || !runtime?.name));
const group = (id, visible) => {
  $(id).hidden = !visible;
  $(id).disabled = !visible;
};

function baudRate() {
  const preset = $('baudPreset').value;
  if (preset === 'custom') return customBaud.read();
  return /^[0-9]{1,8}$/.test(preset) && +preset >= 1 && +preset <= 12000000 ? +preset : null;
}
function baudFields(focus = false) {
  // Keep the custom draft in its own field, including rejected and empty edits.
  const custom = $('baudPreset').value === 'custom';
  const input = $('baud');
  input.hidden = input.disabled = !custom;
  if (custom && focus) {
    input.focus();
    input.select();
  }
}
function selectedBinding() {
  const match = detected?.find((p) => p.name === $('ports').value);
  return match && !match.uncertain ? match.binding || '' : '';
}
function canResume() {
  return kind() === 'serial' && current.canResume && !!serialBinding && serialBinding === releasedBinding;
}
function connectLabel() {
  text('connectText', kind() === 'tcp-server' ? '开始监听' : canResume() ? '恢复监听' : '连接');
}
function bindingFields() {
  connectLabel();
  const key = selectedBinding();
  $('bindSerial').checked = !!serialBinding;
  $('bindSerial').disabled = !serialBinding && (!key || scanFailed || $('refreshPorts').disabled);
  $('bindingHint').hidden = !serialBinding;
  text('bindingHint', serialBinding && key === serialBinding && !scanFailed
    ? '连接和重连前核对设备与接口。方案只保存身份摘要。'
    : '未匹配绑定身份，请刷新并选择原设备。');
}
function portFields(focus = false) {
  const chosen = $('ports').value;
  const manual = chosen === '@manual';
  $('port').hidden = $('port').disabled = !manual;
  const match = detected?.find((p) => p.name === chosen);
  $('ports').classList.toggle('missing', !!chosen && !manual && !match);
  $('portIdentity').hidden = !chosen;
  text('portIdentity', match ? portLabel(match) : chosen ? '身份未确认，请核对设备后再连接。' : '');
  bindingFields();
  if (manual && focus) $('port').focus();
}
function listPorts(selected) {
  const prompt = new Option('选择串口', '');
  prompt.disabled = true;
  const options = (detected || []).map((p) => new Option(portLabel(p), p.name));
  if (selected && selected !== '@manual' && !detected?.some((p) => p.name === selected)) {
    options.push(new Option(`${selected}（未检测到）`, selected));
  }
  $('ports').replaceChildren(prompt, ...options, new Option('手动输入…', '@manual'));
  $('ports').value = selected;
  portFields();
}
async function refreshPorts() {
  if ($('refreshPorts').disabled) return;
  $('refreshPorts').disabled = true;
  bindingFields();
  text('portCount', '正在扫描');
  try {
    const ports = await call('PortDetails');
    if (busy || kind() !== 'serial') return;
    scanFailed = false;
    const chosen = $('ports').value;
    const result = scanPorts(detected, ports, chosen);
    detected = result.ports;
    listPorts(result.selected);
    if (chosen && !result.selected) {
      resetSendOptions();
      $('portIdentity').hidden = false;
      text('portIdentity', '端口或设备信息已变化，请重新选择。');
    }
    text('portCount', ports.length ? `发现 ${ports.length} 个候选端口` : '未发现端口');
  } catch (err) {
    scanFailed = true;
    text('portCount', '扫描失败');
    throw err;
  } finally {
    scannedAt = performance.now();
    $('refreshPorts').disabled = false;
    bindingFields();
  }
}

const timers = {};
// Reconnect changes only the flag. Keep the timers sent to the engine or
// received from LinkConfig separate from drafts for the next connection.
let linkTimers;
function readTimers(useDefaultInterval = false) {
  return {
    reconnectMs: useDefaultInterval ? 1500 : timers.reconnectMs.read(),
    keepAliveSeconds: kind() === 'serial' || nativeRTT() ? 0 : timers.keepalive.read(),
    idleTimeoutSeconds: timers.idleTimeout.read(),
  };
}
function policyFields(live = current.state === 'CONNECTED') {
  const server = kind() === 'tcp-server',
    noTCP = kind() === 'serial' || nativeRTT();
  $('autoRetry').hidden = server;
  $('intervalLabel').hidden = !server && !$('reconnect').checked;
  $('reconnectMs').disabled = live || $('intervalLabel').hidden;
  $('keepAliveLabel').hidden = noTCP;
  $('keepalive').disabled = live || noTCP;
  $('idleTimeout').disabled = live;
  text(
    'policyHint',
    server
      ? '对端正常退出后立即重新监听，异常断开按重连间隔等待。保活和超时设为 0 可关闭。'
      : noTCP
        ? '空闲超时设为 0 时持续等待读取。'
        : '保活和超时设为 0 可关闭。'
  );
}
function hideUSBReport() {
  usbRevision++;
  $('usbReport').hidden = $('deviceManager').hidden = true;
}

async function checkUSB(open) {
  if (checkingUSB || $('usbCheck').hidden || (open && (busy || submitting))) return;
  const revision = ++usbRevision;
  checkingUSB = $('checkUSB').disabled = true;
  $('connect').disabled = true;
  $('usbReport').hidden = false;
  $('deviceManager').hidden = $('usbEvidence').hidden = true;
  $('usbEvidence').open = false;
  $('usbGuide').hidden = true;
  text('usbAdvice', open ? '正在测试 USB 访问…' : '正在读取 Windows 驱动信息…');
  text('usbDetails', '');
  text('usbBinding', '');
  try {
    const result = await call('CheckJLinkUSB', open);
    if (revision !== usbRevision) return;
    const { advice, details, guide, target } = diagnostic(result, open);
    text('usbAdvice', advice);
    text('usbDetails', details);
    text('usbEvidenceTitle', details.match(/LIBUSB_ERROR_[A-Z_]+/)?.[0] || '接口与驱动详情');
    $('usbEvidence').hidden = !details;
    text('usbBinding', target || '');
    $('usbGuide').hidden = !guide;
    $('deviceManager').hidden = false;
  } catch (err) {
    if (revision === usbRevision) text('usbAdvice', 'USB 检测失败。' + (err.message || err));
  } finally {
    checkingUSB = $('checkUSB').disabled = false;
    $('connect').disabled = connectBlocked();
  }
}

function runtimeFields() {
  const native = nativeRTT();
  group('runtimeFields', native);
  $('connect').disabled = connectBlocked();
  if (!native) return;
  // Keep the picker in advanced options unless a missing library needs attention.
  const slot = $(runtime?.name ? 'rttOptions' : 'runtimeSlot');
  if ($('runtimeFields').parentElement !== slot) slot.append($('runtimeFields'));
  text('runtimeMessage', checkingRuntime ? '正在检测 J-Link 驱动库…'
    : runtime?.name || (runtime?.error || '未检测到 J-Link 驱动库。') + ' 请选择 JLink_x64.dll 或 JLinkARM.dll。');
  $('chooseRuntime').disabled = $('refreshRuntime').disabled = $('forgetJLinkRetry').disabled = checkingRuntime || forgettingRetry;
}

async function forgetJLinkRetry() {
  const button = $('forgetJLinkRetry');
  if (!nativeRTT() || button.hidden || button.disabled || submitting) return;
  forgettingRetry = true;
  runtimeFields();
  try {
    await call('ForgetJLinkRetry');
    // Ignore pre-revocation polls still carrying the old permission.
    if (formRevision) formRevision = { ...formRevision };
    button.hidden = true;
    notify('已撤销 J-Link 重试授权');
  } finally {
    forgettingRetry = false;
    runtimeFields();
  }
}

async function checkRuntime(choose) {
  if (!windowsUSB || !nativeRTT() || checkingRuntime || forgettingRetry || busy || submitting) return;
  // A new library can have the same display name. Start with a protected open again.
  if (formRevision) delete formRevision.jlinkRequest;
  checkingRuntime = true;
  runtimeFields();
  try {
    // The native picker keeps the file path out of profiles and the web view.
    runtime = await call(choose ? 'ChooseJLinkRuntime' : 'JLinkRuntime');
  } finally {
    checkingRuntime = false;
    if (nativeRTT()) {
      runtimeFields();
      document.dispatchEvent(new Event('transport'));
    }
  }
}

function rttFields() {
  const rtt = kind() === 'rtt', socket = backend() === 'socket';
  const managed = rtt && !socket;
  const mode = $('rttDetection').value;
  group('deviceFields', managed && (nativeRTT() || mode === 'auto'));
  group('searchFields', managed && mode !== 'auto');
  group('sizeFields', managed && mode === 'range');
  text('searchLabel', mode === 'address' ? '控制块地址' : '搜索起始地址');
  group('networkFields', kind().startsWith('tcp-') || (rtt && !nativeRTT() && (socket || $('rttFixed').checked)));
  const showUSB = windowsUSB && rtt && backend() === 'jlink' && $('probe').value === 'jlink';
  group('usbCheck', showUSB);
  if (!showUSB) hideUSBReport();
  if (!rtt) return;
  const driver = bundled ? '内置 OpenOCD' : '系统 OpenOCD';
  text('rttHint', socket
    ? '连接已有的 RTT 服务，默认使用本机 19021 端口。'
    : mode === 'address' ? '填写固件中 _SEGGER_RTT 的实际地址。'
    : mode === 'range' ? '从起始地址查找控制块，长度请勿超出芯片的 RAM。'
    : nativeRTT() ? '使用现有 J-Link 驱动自动查找控制块。若 Keil 调试会话已开放 RTT 端口，可选择「已有 RTT TCP 服务」。'
    : backend() === 'jlink' ? `${driver} 会搜索所选芯片的 SRAM。列表中没有你的型号时，可改用「搜索范围」或「指定地址」。`
    : '请确认所选芯片与目标配置一致，在芯片的 SRAM 中自动查找控制块。');
}

function fields() {
  const k = kind(),
    serial = k === 'serial',
    rtt = k === 'rtt',
    tcp = k.startsWith('tcp-');
  const direct = backend() === 'jlink', native = nativeRTT(),
    socket = backend() === 'socket';
  selectSegment(document.querySelector(`[data-kind="${tcp ? 'tcp-client' : k}"]`));
  if (tcp) $('tcpMode').value = k;
  group('serialFields', serial);
  group('tcpFields', tcp);
  group('rttSelector', rtt);
  group('usbFields', rtt && direct);
  $('rttSelector').classList.toggle('pair', direct);
  group('rttFields', rtt);
  group('builtinFields', rtt && (direct || native));
  group('managedFields', rtt && backend() === 'openocd');
  group('probeFields', rtt && !socket);
  $('signals').hidden = !serial;
  if (addressKey) addresses.set(addressKey, $('address').value.trim());
  addressKey = rtt ? `rtt-${backend()}` : k;
  resetConnectionInput.get('address')?.();
  const managed = rtt && !socket;
  $('rttFixedLabel').hidden = $('rttFixed').disabled = native;
  $('rttFixed').checked = !native && fixedListeners.has(backend());
  text('rttOptionsLabel', native ? '探针与驱动库' : '探针与端口选项');
  $('speedKhz').title = native ? '100–50000 kHz' : '100–100000 kHz';
  $('probeSerial').placeholder = native ? '可选，十进制' : '可选';
  $(managed ? 'rttNetworkSlot' : 'networkSlot').append($('networkFields'));
  $('address').value = native ? '' : addresses.get(addressKey) ?? (rtt ? '127.0.0.1:19021' : '');
  $('address').placeholder =
    rtt && !socket ? '127.0.0.1:19021' : k === 'tcp-server' ? 'bind_addr:port' : 'host:port';
  text(
    'addressLabel',
    k === 'tcp-server' ? '监听地址' : rtt ? (socket ? 'RTT 服务地址' : '本机 RTT 监听地址') : '远端地址'
  );
  rttFields();
  runtimeFields();
  connectLabel();
  policyFields();
  if (serial) refreshPorts().catch(report);
  else $('releaseNotice').hidden = true;
  document.dispatchEvent(new Event('transport'));
}

function config(live = current.state === 'CONNECTED') {
  const k = kind(),
    serial = k === 'serial',
    rtt = k === 'rtt',
    server = k === 'tcp-server';
  const c = {
    kind: k,
    receiveEncoding: $('receiveEncoding').value || 'utf-8',
    timedCapture: $('timedCapture').checked,
    reconnect: !server && $('reconnect').checked,
    ...(live ? linkTimers : readTimers(!server && !$('reconnect').checked)),
  };
  if (serial) {
    const port = $('ports').value === '@manual' ? $('port').value.trim() : $('ports').value;
    return {
      ...c,
      port,
      ...(serialBinding ? { serialBinding } : {}),
      baud: baudRate(),
      dataBits: +$('dataBits').value,
      parity: $('parity').value,
      stopBits: $('stopBits').value,
      dtr: $('dtr').checked,
      rts: $('rts').checked,
    };
  }
  c.address = $('networkFields').disabled ? '' : $('address').value.trim();
  if (!rtt) return c;
  c.rtt = { backend: backend() };
  if (backend() === 'socket') return c;
  const mode = $('rttDetection').value;
  if (mode === 'auto' || nativeRTT()) c.rtt.device = $('rttDevice').value;
  if (mode !== 'auto') {
    c.rtt.searchAddress = $('searchAddress').value.trim();
    if (mode === 'address') c.rtt.exactAddress = true;
    else c.rtt.searchSize = rttNumbers.searchSize.read();
  }
  Object.assign(c.rtt, {
    channel: rttNumbers.channel.read(),
    probeSerial: $('probeSerial').value.trim(),
  });
  if (backend() === 'jlink' || nativeRTT()) {
    Object.assign(c.rtt, {
      probe: nativeRTT() ? 'jlink' : $('probe').value,
      transport: $('rttTransport').value,
      speedKhz: rttNumbers.speedKhz.read(),
    });
  } else {
    Object.assign(c.rtt, {
      executable: $('openocd').value.trim(),
      interface: $('interface').value.trim(),
      target: $('target').value.trim(),
    });
  }
  return c;
}

function describe(c) {
  const endpoint = c.kind === 'serial'
    ? `${c.port} · ${c.baud} ${c.dataBits}${c.parity[0].toUpperCase()}${c.stopBits}`
    : c.kind === 'rtt' && c.rtt.backend !== 'socket'
      ? ['RTT', c.rtt.backend === 'native' ? 'J-Link 直连' : c.rtt.probe || 'OpenOCD',
        c.rtt.device, c.rtt.searchAddress, c.address].filter(Boolean).join(' · ')
      : `${names[c.kind]} · ${c.address}`;
  return [endpoint, c.serialBinding && '已绑定身份', c.receiveEncoding && c.receiveEncoding !== 'utf-8' && c.receiveEncoding.toUpperCase(), c.timedCapture && '按时长捕获'].filter(Boolean).join(' · ');
}
function captureHint() {
  const timed = $('timedCapture').checked;
  $('timedHint').hidden = !timed;
  text('captureHint', timed
    ? '实时捕获前 2 秒和后 1 秒，受容量限制。导入文件仍按行捕获。'
    : '命中规则后，保留前 100 行、触发行和后 30 行。');
}
export function applyConfig(c) {
  $('receiveEncoding').value = c.receiveEncoding || 'utf-8';
  $('timedCapture').checked = !!c.timedCapture;
  captureHint();
  $('kind').value = c.kind;
  if (c.kind === 'serial') serialBinding = c.serialBinding || '';
  if (c.kind === 'rtt') {
    const r = c.rtt;
    $('rttBackend').value = r.backend;
    if (r.backend !== 'socket') {
      const native = r.backend === 'native';
      if (c.address && !native) fixedListeners.add(r.backend);
      else fixedListeners.delete(r.backend);
      const range = r.searchAddress || (!native && !r.device);
      $('rttDetection').value = r.exactAddress ? 'address' : range ? 'range' : 'auto';
      if (r.device || native) $('rttDevice').value = r.device || '';
      if ($('rttDetection').value !== 'auto') rangeEdited = true;
      $('rttOptions').open = !!((!native && c.address) || r.probeSerial || r.channel);
    }
  }
  fields();
  if (c.kind === 'serial') {
    for (const id of ['dataBits', 'parity', 'stopBits']) $(id).value = c[id];
    resetConnectionInput.get('port')?.();
    const port = singleEndpoint(c.port);
    $('port').value = port;
    listPorts(port);
    const baud = typeof c.baud === 'number' || typeof c.baud === 'string' ? String(c.baud) : '';
    const matched = [...$('baudPreset').options].some((o) => o.value === baud);
    $('baudPreset').value = matched ? baud : 'custom';
    customBaud.load(baud);
    baudFields();
  } else {
    if (!$('networkFields').disabled) $('address').value = singleEndpoint(c.address ?? '');
    if (!nativeRTT()) timers.keepalive.load(c.keepAliveSeconds);
    if (c.kind === 'rtt' && c.rtt.backend !== 'socket') {
      const r = c.rtt;
      for (const id of rttInputs(r.backend)) {
        resetConnectionInput.get(id)?.();
        const value = r[id === 'openocd' ? 'executable' : id] ?? '';
        if (rttNumbers[id]) rttNumbers[id].load(value);
        else if (lineBreak.test(value)) rejectLine(id);
        else {
          $(id).value = String(value);
          if (id === 'probeSerial') $(id).setCustomValidity('');
        }
      }
      if (r.backend === 'jlink' || r.backend === 'native') {
        if (r.backend === 'jlink') $('probe').value = r.probe;
        $('rttTransport').value = r.transport;
        rttFields();
      }
    }
  }
  timers.reconnectMs.load(c.reconnectMs);
  timers.idleTimeout.load(c.idleTimeoutSeconds);
  linkTimers = readTimers();
  applyPolicy(c);
}
// MCP set_reconnect and set_signals never replace the link or its timers.
export function applyPolicy(c, revision = reconnectRevision) {
  if (c.kind !== kind()) return;
  if (c.kind === 'serial') {
    for (const id of ['dtr', 'rts']) $(id).checked = c[id];
  }
  if (revision !== reconnectRevision) return;
  policyRevision = ++reconnectRevision;
  if (reconnectTarget) reconnectTarget = { id: reconnectTarget.id };
  $('reconnect').checked = c.reconnect;
  policyFields();
}
function restore(profile) {
  let c = profile.config;
  if (c.kind === 'rtt' && c.rtt.backend === 'native' && !windowsUSB) {
    report('此方案使用 J-Link 直连，仅适用于 Windows x64。');
    return;
  }
  const retired = c.kind === 'rtt' && c.rtt.backend === 'segger';
  if (retired) {
    // Only prepare a draft. Never silently rebind saved commands to a new backend.
    const r = c.rtt;
    c = { ...c, rtt: { ...r, backend: 'jlink', device: r.searchAddress ? '' : r.device } };
  }
  applyConfig(c);
  $('sendMode').value = profile.mode;
  $('ending').value = profile.ending;
  resetSendOptions(retired ? undefined : profile.name);
  $('connect').focus();
  if (retired) {
    report('旧方案的连接方式已停用。请核对 OpenOCD 参数和芯片型号后另存方案。');
    return;
  }
  notify(`已载入“${profile.name}”`);
}
function profiles() {
  reconcileSendProfile();
  text('profileCount', prefs.profiles.length);
  const list = $('profileList');
  list.replaceChildren();
  if (!prefs.profiles.length) {
    list.append(element('p', '保存后可一键载入连接参数和发送格式。', 'hint'));
    return;
  }
  for (const p of prefs.profiles) {
    const row = element('div', undefined, 'row');
    const entry = element('button', undefined, 'profile');
    const summary = describe(p.config);
    entry.title = `载入 ${p.name} · ${summary}`;
    icon(entry, p.config.kind === 'serial' ? 'cable' : p.config.kind === 'rtt' ? 'cpu' : 'network');
    const content = element('span');
    content.append(element('span', p.name), element('small', summary));
    entry.append(content);
    entry.disabled = busy || $('linkSettings').disabled;
    entry.onclick = () => restore(p);
    const remove = element('button', undefined, 'icon');
    icon(remove, 'trash-2');
    remove.title = `删除 ${p.name}`;
    remove.setAttribute('aria-label', remove.title);
    remove.onclick = async () => {
      if (!(await confirmAction('删除连接方案', `删除“${p.name}”及其连接参数、绘图设置和全部收藏命令？`, '删除'))) return;
      try {
        await save({ profiles: prefs.profiles.filter((item) => item.name !== p.name) });
        profiles();
      } catch (err) {
        report(err);
      }
    };
    row.append(entry, remove);
    list.append(row);
  }
}

function linkSummary(s) {
  const c = config(true),
    fields = [];
  text('activeKind', names[c.kind]);
  text('activeEndpoint', s.endpoint);
  if (c.kind === 'serial') {
    fields.push(['波特率', c.baud], ['帧格式', `${c.dataBits} / ${c.parity} / ${c.stopBits}`]);
  } else if (c.kind === 'rtt') {
    fields.push(['后端', $('rttBackend').selectedOptions[0].textContent]);
    if (c.rtt.backend !== 'socket') {
      fields.push(['探针', c.rtt.probe || c.rtt.interface], ['通道', c.rtt.channel]);
      if (c.rtt.device) fields.push(['目标芯片', c.rtt.device]);
      fields.push(['控制块', c.rtt.searchAddress || '自动检测']);
    }
  } else {
    if (s.peer && s.peer !== s.endpoint) fields.push(['对端', s.peer]);
    fields.push(['TCP 保活', c.keepAliveSeconds ? `${c.keepAliveSeconds} s` : '关闭']);
  }
  fields.push(['接收编码', (c.receiveEncoding || 'utf-8').toUpperCase()]);
  fields.push(['故障捕获', c.timedCapture ? '前 2 秒 / 后 1 秒' : '前 100 行 / 后 30 行']);
  fields.push(['空闲超时', c.idleTimeoutSeconds ? `${c.idleTimeoutSeconds} s` : '关闭']);
  $('linkDetails').replaceChildren(
    ...fields.flatMap(([key, value]) => [element('dt', key), element('dd', value)])
  );
}
const clock = (ms) => new Date(ms).toLocaleTimeString('zh-CN', {
  hour: '2-digit', minute: '2-digit', second: '2-digit', fractionalSecondDigits: 3, hour12: false,
});
function resumeTiming(s) {
  const { releasedAtMs: start, resumedAtMs: end, firstRxAtMs: first } = s;
  $('resumeTiming').hidden = !end;
  if (!end) return;
  const gap = end >= start ? `未观测 ${((end - start) / 1000).toFixed(3)} 秒` : '主机时钟已回拨';
  const rx = first
    ? `首批可见数据 ${clock(first)}${first >= end ? `（恢复后 ${first - end} ms）` : '（主机时钟已回拨）'}`
    : s.state === 'CONNECTED' ? '等待数据' : '未收到可见数据';
  text('resumeTiming', `主机时间 · 让出 ${clock(start)} 至恢复 ${clock(end)}，${gap}。${rx}`);
}
function lockTarget(locked) {
  $('linkSettings').disabled = locked;
  for (const el of document.querySelectorAll('.profile')) el.disabled = locked;
}
// A missed poll revokes the UI target, but a request for that ID may still be pending.
const pendingSignals = new Set();
let signalTarget;
export function clearSignalTarget() {
  signalTarget = undefined;
  $('applySignals').disabled = true;
}
let reconnectTarget, reconnectRevision = 0, policyRevision = 0;
const pendingReconnect = new Set();
let missedReconnect, lastReconnectId;
export function reconnectPoll() { return reconnectRevision; }
export function clearReconnectTarget() {
  reconnectTarget = undefined;
  $('reconnect').disabled = current.state === 'CONNECTED';
  if (current.state === 'CONNECTED') $('saveProfile').disabled = true;
}
let disconnectTarget;
export function clearDisconnectTarget() {
  disconnectTarget = undefined;
  $('disconnect').disabled = true;
}
export function connectionStatus(s, recording, changed, connectionId, sessionId, liveReconnect, revision = reconnectRevision, localSession = false, retryRemembered = false) {
  const retry = !!s.retryAt,
    active = s.state !== 'DISCONNECTED' || retry;
  const confirmationChanged = current.jlinkRetryConfirmation !== s.jlinkRetryConfirmation ||
    current.jlinkRetryManual !== s.jlinkRetryManual;
  const importing = s.state === 'IMPORTING';
  const live = s.state === 'CONNECTED';
  // Connected sessions hide the whole settings fieldset. Keep revocation
  // available without requiring a disconnect.
  const forget = $('forgetJLinkRetry');
  const slot = $(live && nativeRTT() ? 'activeLink' : 'runtimeFields');
  if (forget.parentElement !== slot) slot.append(forget);
  if (!forgettingRetry && forget.hidden !== !retryRemembered) forget.hidden = !retryRemembered;
  if (current.peer && (s.peer !== current.peer || !live)) {
    if (kind() === 'tcp-server') resetSendOptions();
    else resetSendDraft();
  }
  if (!submitting && $('linkSettings').disabled !== active) lockTarget(active);
  if (changed || current.state !== s.state || current.peer !== s.peer) {
    policyFields(live);
    $('linkSettings').hidden = $('options').hidden = live;
    $('activeLink').hidden = !live;
    $('policy').disabled = active && !live;
    if (live) {
      connectedAt = Date.parse(s.at);
      linkSummary(s);
      // A successful Connect request only starts the worker. Remember the
      // part after the corresponding local session actually connects.
      if (localSession && sessionId && formRevision?.sessionId === sessionId && formRevision.device) {
        const device = formRevision.device;
        delete formRevision.device;
        if (prefs.lastRTTDevice !== device) save({ lastRTTDevice: device }).catch(report);
      }
    }
  }
  if (live) {
    const elapsed = Math.max(0, Math.floor((Date.now() - connectedAt) / 1000));
    text(
      'duration',
      [Math.floor(elapsed / 3600), Math.floor(elapsed / 60) % 60, elapsed % 60]
        .map((n) => String(n).padStart(2, '0'))
        .join(':')
    );
  }
  if (s.resumedAtMs !== current.resumedAtMs || s.firstRxAtMs !== current.firstRxAtMs ||
      s.state !== current.state) resumeTiming(s);
  current = s;
  connectLabel();
  if (busy !== active) {
    busy = active;
    if (!active && !s.source && kind() === 'serial') refreshPorts().catch(report);
    $('policy').disabled = active && !live;
    $('connect').hidden = active;
    $('disconnect').hidden = !active;
  }
  $('applySignals').hidden = !live || kind() !== 'serial';
  if ($('applySignals').hidden || !Number.isSafeInteger(connectionId) || connectionId <= 0) {
    clearSignalTarget();
  } else if (signalTarget?.id !== connectionId) {
    signalTarget = { id: connectionId };
    $('applySignals').disabled = pendingSignals.has(connectionId);
  }
  const retryField = $('reconnect');
  if (!live || !Number.isSafeInteger(connectionId) || connectionId <= 0 || typeof liveReconnect !== 'boolean') {
    clearReconnectTarget();
  } else {
    const pending = pendingReconnect.has(connectionId);
    lastReconnectId = connectionId;
    const replaced = reconnectTarget?.id !== connectionId;
    if (replaced) reconnectTarget = { id: connectionId };
    // A click on the previous connection cannot invalidate this new peer.
    // A fresher LinkConfig, however, takes precedence over the poll snapshot.
    const fresh = revision === reconnectRevision || (replaced && revision >= policyRevision);
    if (missedReconnect?.id === connectionId && revision < missedReconnect.revision) {
      reconnectTarget.awaitFresh = true;
    } else if (fresh) reconnectTarget.awaitFresh = false;
    retryField.disabled = pending || !!reconnectTarget.awaitFresh;
    if (!retryField.disabled && fresh && retryField.checked !== liveReconnect) {
      retryField.checked = liveReconnect;
      policyFields();
    }
  }
  $('dtr').disabled = $('rts').disabled = active && !live;
  $('connect').disabled = connectBlocked();
  if (!active || !Number.isSafeInteger(sessionId) || sessionId <= 0) {
    clearDisconnectTarget();
  } else {
    if (disconnectTarget?.id !== sessionId) disconnectTarget = { id: sessionId };
    $('disconnect').disabled = submitting;
  }
  $('releaseSerial').hidden = !active || importing || kind() !== 'serial';
  $('releaseSerial').disabled = submitting || $('releaseSerial').hidden;
  if (active && !submitting && s.at !== releasedAt) $('releaseNotice').hidden = true;
  $('saveProfile').disabled = (busy && !live) || importing || (live && retryField.disabled);
  $('openLog').disabled = $('emptyOpen').disabled = $('emptyExample').disabled = active || recording.active;
  text(
    'disconnectText',
    retry
      ? '停止重连'
      : importing
        ? '停止读取'
        : s.state === 'LISTENING'
          ? '停止监听'
          : live
            ? '断开连接'
            : '取消连接'
  );
  const brief =
    s.source === 'file'
      ? s.endpoint
      : s.peer && kind() === 'tcp-server'
        ? `${s.endpoint} ← ${s.peer}`
        : s.endpoint;
  text('status', s.state);
  text('endpoint', brief);
  $('endpoint').title = brief;
  $('status').parentElement.dataset.state = s.state;
  text('retry', retry ? `${Math.max(0, (s.retryAt - Date.now()) / 1000).toFixed(1)} s 后重试` : '');
  $('errorBox').hidden = !s.error;
  if ($('transportError').textContent !== s.error || confirmationChanged) {
    $('errorBox').open = false;
    text('transportError', s.error);
    const cause = s.error.split(/\r?\n/).find((line) => /^Error:/i.test(line));
    text('errorBrief', (kind() === 'rtt' && rttError(s)) || cause || s.error);
    $('errorBrief').title = s.error;
    if (!s.error) hideUSBReport();
    else if (!active && !$('usbCheck').hidden && usbError(s.error)) void checkUSB(false);
  }
  $('targetState').hidden = !s.target;
  text('targetState', s.target);
  $('fileState').hidden = s.source !== 'file';
  text('resumeLabel', s.source === 'file' ? '返回日志' : '返回实时');
  if (s.source === 'file') {
    const progress = `${bytes(s.fileRead || 0)} / ${bytes(s.fileSize || 0)}`;
    const boundary = {
      checking: '正在校验分段索引',
      verified: '分段索引已校验',
      invalid: '分段索引无效',
      absent: '无分段索引，按连续字节流读取',
    }[s.indexState];
    text('fileState', [importing ? '读取中' : '日志', (s.receiveEncoding || 'utf-8').toUpperCase(), boundary, s.endpoint, progress].join(' · '));
    $('fileState').title = $('fileState').textContent;
  }
}

function rttError({ error, jlinkRetryConfirmation, jlinkRetryManual }) {
  if (nativeRTT()) {
    if (jlinkRetryManual)
      return '为避免复位目标板，已停止自动重连。请手动点击「连接」，相同配置可使用已记住的授权。';
    if (jlinkRetryConfirmation === true)
      return 'J-Link 通信库无法关闭重试，连接失败时可能复位目标板。再次点击「连接」，可选择仅本次允许或在本次运行内记住。';
    if (/J-Link (DLL 缺少|LoadLibraryEx)/.test(error))
      return 'J-Link 通信库不可用。请在「探针与驱动库」中选择兼容的 DLL。';
    const command = error.match(/JLINKARM_ExecCommand\s+"(\w+)/)?.[1];
    if (command === 'DisableAutoUpdateFW')
      return '无法关闭探针固件自动更新，已停止连接。请在「探针与驱动库」中选择兼容的 DLL。';
    if (command === 'InhibitConnectRetries')
      return '无法关闭 J-Link 连接重试。为避免目标板复位，已停止连接。';
    if (command === 'Device' || /JLINKARM_DEVICE_GetIndex/.test(error))
      return 'J-Link 无法选择目标芯片。请核对芯片型号，确认当前通信库支持该型号。';
    if (command === 'SetRTTAddr' || command === 'SetRTTSearchRanges')
      return 'J-Link 无法设置 RTT 控制块' + (command === 'SetRTTAddr' ? '地址' : '搜索范围') + '。请核对参数或改用「自动检测」。';
    if (command) return 'J-Link 通信库未能执行配置命令。请展开查看详情。';
    if (/JLINKARM_(OpenEx|EMU_GetList|EMU_SelectByUSBSN|SelectUSB)\b/.test(error))
      return '无法打开 J-Link 探针。请检查 USB 连接、探针序列号和其他调试会话的占用情况。';
    if (/JLINKARM_(Connect|TIF_Select)\b/.test(error))
      return 'J-Link 无法连接目标芯片。请检查供电、调试接口和接线，或降低探针速度。';
    if (/JLINK_RTTERMINAL_Control (START|GETNUMBUF|GETDESC)/.test(error))
      return 'RTT 通道不可用。请核对固件初始化、控制块位置和通道号。';
    return;
  }
  if (/no control block found|control block not available/i.test(error))
    return '未找到 RTT 控制块。请确认固件已初始化 RTT，核对芯片型号或改用指定地址。';
  if (/multiple devices found/i.test(error))
    return '检测到多个探针。请在「探针与端口选项」中填写探针序列号。';
  const usb = usbError(error, !$('usbCheck').hidden);
  if (usb) return usb;
  if (/no J-Link device|J-Link.*(not found|failed)|failed to open device|unable to open.*(probe|J-Link)|LIBUSB_ERROR|unable to find.*CMSIS-DAP/i.test(error))
    return '无法打开探针。请检查 USB、驱动和探针序列号，关闭占用探针的调试工具。';
  if (/openocd.*(not found|no such file|cannot find)/i.test(error))
    return '未找到 OpenOCD。请安装并加入 PATH，或选择已有 RTT 服务。';
  if (/EADDRINUSE/.test(error)) return '监听地址已被占用。请在「探针与端口选项」中关闭固定本机监听地址。';
  if (/RTT_STARTUP_TIMEOUT|unable to connect to the target|cannot read IDR/i.test(error))
    return '无法连接目标芯片。请检查供电和调试接口接线，或将速度降至 1000 kHz 后重试。';
}

const allowOnce = '仅本次允许并连接';

async function confirmJLinkRetry({ device, probeSerial }) {
  if ($('confirmDialog').open) return;
  const option = $('jlinkRetryOption'), remember = $('rememberJLinkRetry');
  const scope = probeSerial ? '探针序列号 ' + probeSerial + '。'
    : '未指定序列号。若记住授权，更换探针后也会生效。';
  option.hidden = false;
  remember.checked = false;
  try {
    if (await confirmAction('允许 J-Link 重试连接？',
      '连接 ' + device + ' 失败时，J-Link 通信库可能重试并复位目标板，中断正在运行的程序。授权不适用于自动重连。' + scope,
      allowOnce)) return remember.checked ? 'RememberJLinkRetry' : 'ConfirmJLinkRetry';
  } finally {
    option.hidden = true;
    remember.checked = false;
  }
}

// Only the host can request confirmation or apply a remembered permission.
// Neither operation adds fields to a saved profile or a reconnect policy.
function jlinkRetryAt(request) {
  if (request.rtt?.backend === 'native' && current.state === 'DISCONNECTED' && !current.retryAt &&
      current.jlinkRetryConfirmation === true && typeof current.at === 'string' && current.at &&
      formRevision?.jlinkRequest === JSON.stringify(request) && formRevision.confirmedAt !== current.at) return current.at;
}

const lineBreak = /[\r\n]/;
function singleEndpoint(value) {
  if (!lineBreak.test(value)) return value;
  report('连接地址或串口名含换行，请重新输入单行内容。');
  return '';
}
const rttNumbers = {};
const rttLabels = {
  probeSerial: '探针序列号', searchAddress: '搜索起始地址', searchSize: '搜索长度', channel: 'RTT 通道',
  speedKhz: '探针速度', openocd: 'OpenOCD 程序', interface: '探针配置', target: '芯片配置',
};
function rttInputs(driver) {
  if (driver === 'socket') return [];
  const specific = driver === 'jlink' || driver === 'native' ? ['speedKhz'] : ['openocd', 'interface', 'target'];
  const mode = $('rttDetection').value;
  const search = mode === 'auto' ? [] : mode === 'address' ? ['searchAddress'] : ['searchAddress', 'searchSize'];
  return ['probeSerial', ...search, 'channel', ...specific];
}
function rejectLine(id) {
  const field = $(id);
  field.value = '';
  const message = (rttLabels[id] || '连接地址或串口名') + '含换行，已清空，请重新输入单行内容。';
  // Empty normally means any probe. Keep a rejected value invalid until an edit or profile load.
  if (id === 'probeSerial') field.setCustomValidity(message);
  report(message);
}
const resetConnectionInput = new Map();
function guardConnectionInput(id) {
  const reset = guardSingleLine(id, () => {
    // A canceled paste won't bubble an input event to linkSettings.
    resetSendOptions();
    rejectLine(id);
  }, () => {
    if (id === 'probeSerial') $(id).setCustomValidity('');
  });
  resetConnectionInput.set(id, reset);
}
function validEndpoint() {
  if (current.state === 'CONNECTED' && (!linkTimers || Object.values(linkTimers).includes(null))) {
    report('当前连接的计时设置无效，无法保存方案。');
    return false;
  }
  for (const [id, timer] of Object.entries(timers)) {
    if ($(id).disabled || timer.read() !== null) continue;
    $('options').open = true;
    report($(id).validationMessage);
    return false;
  }
  if (kind() === 'serial' || !$('networkFields').disabled) {
    const field = kind() === 'serial' ? ($('ports').value === '@manual' ? $('port') : $('ports')) : $('address');
    if (field.value && !field.value.trim()) report('连接地址或串口名不能全为空白。');
    if (!field.value.trim() || lineBreak.test(field.value)) return false;
  }
  if (kind() === 'serial' && baudRate() === null) {
    report($('baud').validationMessage || '请核对串口波特率。');
    return false;
  }
  if (kind() !== 'rtt') return true;
  if (backend() !== 'socket' && (nativeRTT() || $('rttDetection').value === 'auto') &&
      !devices.some(d => d.name === $('rttDevice').value)) {
    report(nativeRTT() ? 'J-Link 直连需要选择列表中的芯片型号。' : '请选择列表中的芯片型号，或切换到「指定地址」或「搜索范围」。');
    return false;
  }
  for (const id of rttInputs(backend())) {
    const input = $(id);
    if (rttNumbers[id]) {
      const n = rttNumbers[id].read();
      if (id === 'speedKhz' && nativeRTT() && n > 50000) {
        report('J-Link 直连的探针速度须为 100–50000 kHz。');
        return false;
      }
      if (n !== null) continue;
      report(input.validationMessage);
      return false;
    }
    if (lineBreak.test(input.value)) rejectLine(id);
    if (id === 'probeSerial' && input.validity.customError) {
      report(input.validationMessage);
      return false;
    }
    if (id === 'probeSerial' && !input.value) continue;
    if (id === 'probeSerial' && nativeRTT() &&
        (!/^[0-9]{1,10}$/.test(input.value) || +input.value < 1 || +input.value > 4294967295)) {
      $('rttOptions').open = true;
      report('请填写 1–4294967295 的十进制 J-Link 序列号，或留空。');
      return false;
    }
    if (!input.value.trim()) {
      report(rttLabels[id] + '不能为空白，请重新输入。');
      return false;
    }
  }
  return true;
}

function bindProfileName() {
  const field = $('profileName');
  const dialog = $('profileDialog');
  let composing = false, compositionError = '', matched;
  const multiline = '方案名称不能含换行，请重新输入。';
  function invalid(value = field.value) {
    if (lineBreak.test(value)) return multiline;
    // Native clipping may omit a whole surrogate pair. The field reserves two extra UTF-16 units.
    return value.length > 40 ? '方案名称过长，最多 40 个字符，表情等可能占两位。' : '';
  }
  function reject(message = multiline) {
    if (composing) compositionError = message;
    field.value = '';
    matched = undefined;
    text('confirmProfile', '保存');
    field.setCustomValidity(message);
    report(message);
  }
  function edit(e) {
    if (e?.isComposing) composing = true;
    if (composing) return;
    const error = invalid();
    if (error) return reject(error);
    field.setCustomValidity('');
    dialog.querySelector('.dialog-error')?.remove();
    matched = prefs.profiles.find(p => p.name === field.value.trim());
    text('confirmProfile', matched ? '更新方案' : '保存');
  }
  const reset = guardSingleLine('profileName', e => {
    if (e?.isComposing) composing = true;
    reject();
  }, edit);
  on('profileName', 'compositionstart', () => {
    reset();
    composing = true;
  });
  on('profileName', 'compositionend', e => {
    composing = false;
    const error = compositionError || invalid(e.data ?? '') || invalid();
    compositionError = '';
    if (error) {
      // Some WebViews emit a sanitized input after compositionend.
      reset('composition');
      reject(error);
    } else edit();
  });
  return {
    clear() {
      reset();
      composing = false;
      compositionError = '';
      field.value = '';
      edit();
    },
    read() {
      if (composing) return;
      const error = invalid();
      if (error) return reject(error);
      if (field.validity.customError) return;
      const name = field.value.trim();
      if (!name) throw new Error('请输入方案名称');
      const existing = prefs.profiles.find(p => p.name === name);
      if (matched !== existing) {
        edit();
        throw new Error('方案已变化，请核对名称后重试。');
      }
      return { name, existing };
    },
  };
}

export function initConnections(startup) {
  timers.reconnectMs = bindDecimalInput('reconnectMs', '重连间隔', 100, 60000, { onReject: report });
  timers.keepalive = bindDecimalInput('keepalive', 'TCP 保活', 0, 3600, { onReject: report });
  timers.idleTimeout = bindDecimalInput('idleTimeout', '接收空闲超时', 0, 86400, { onReject: report });
  for (const [id, min, max] of [['speedKhz', 100, 100000], ['searchSize', 16, 67108864], ['channel', 0, 255]]) {
    // A canceled paste does not bubble an input event to linkSettings.
    rttNumbers[id] = bindDecimalInput(id, rttLabels[id], min, max, {
      onReject(message) {
        if (id === 'searchSize') rangeEdited = true;
        resetSendOptions();
        report(message);
      },
    });
  }
  for (const id of ['port', 'address', ...Object.keys(rttLabels)]) {
    if (!rttNumbers[id]) guardConnectionInput(id);
  }
  bundled = startup.bundled;
  windowsUSB = startup.os === 'windows' && startup.arch === 'amd64';
  if (windowsUSB) {
    runtime = startup.jlinkRuntime;
    $('rttBackend').prepend(new Option('J-Link 直连', 'native'));
    $('rttBackend').value = 'native';
  }
  click('chooseRuntime', () => checkRuntime(true));
  click('refreshRuntime', () => checkRuntime(false));
  click('forgetJLinkRetry', forgetJLinkRetry);
  on('rememberJLinkRetry', 'change', () => {
    if (!$('jlinkRetryOption').hidden) text('confirmAction', $('rememberJLinkRetry').checked ? '记住并连接' : allowOnce);
  });
  click('checkUSB', () => checkUSB(true));
  click('deviceManager', async () => {
    const button = $('deviceManager');
    if (button.hidden || button.disabled) return;
    button.disabled = true;
    try {
      await call('OpenDeviceManager');
    } finally {
      button.disabled = false;
    }
  });
  click('useNative', () => {
    if (!windowsUSB || busy || submitting || checkingUSB || $('usbReport').hidden || $('usbGuide').hidden) return;
    resetSendOptions();
    $('rttBackend').value = 'native';
    fields();
  });
  on('timedCapture', 'change', captureHint);
  captureHint();
  document.addEventListener('settingschange', profiles);
  on('linkSettings', 'input', ({ target }) => {
    if (target.id === 'searchSize' || target.id === 'searchAddress') rangeEdited = true;
    if (target.matches('#ports, #port, #bindSerial, #address, #tcpMode, #rttSelector *, #rttFields *'))
      resetSendOptions();
  });
  devices = startup.rttDevices || [];
  for (const { name, kib } of devices)
    $('rttDevice').add(new Option(`${name} · ${kib} KiB`, name));
  if (devices.some(d => d.name === prefs.lastRTTDevice)) $('rttDevice').value = prefs.lastRTTDevice;
  for (const el of document.querySelectorAll('[data-kind]')) {
    el.onclick = () => {
      const next = el.dataset.kind === 'tcp-client' ? $('tcpMode').value : el.dataset.kind;
      if (next !== kind()) resetSendOptions();
      $('kind').value = next;
      fields();
    };
  }
  on('tcpMode', 'change', () => {
    $('kind').value = $('tcpMode').value;
    fields();
  });
  on('kind', 'change', fields);
  on('rttBackend', 'change', fields);
  on('probe', 'change', rttFields);
  on('rttDetection', 'change', () => {
    // Seed a new range from the chosen model, never overwrite an edited or saved draft.
    if (!rangeEdited && $('rttDetection').value === 'range') {
      const device = devices.find(d => d.name === $('rttDevice').value);
      if (device) rttNumbers.searchSize.load(device.kib * 1024);
    }
    rttFields();
    document.dispatchEvent(new Event('transport'));
  });
  on('rttFixed', 'change', () => {
    if ($('rttFixed').checked) fixedListeners.add(backend());
    else fixedListeners.delete(backend());
    rttFields();
  });
  on('ports', 'change', () => portFields(true));
  on('bindSerial', 'change', () => {
    serialBinding = $('bindSerial').checked ? selectedBinding() : '';
    bindingFields();
  });
  window.addEventListener('focus', () => {
    if (!busy && kind() === 'serial' && performance.now() - scannedAt > 2000) refreshPorts().catch(report);
  });
  customBaud = bindDecimalInput('baud', '波特率', 1, 12000000);
  on('baudPreset', 'change', () => baudFields(true));
  on('reconnect', 'change', async () => {
    const field = $('reconnect'), enabled = field.checked;
    policyFields();
    if (current.state !== 'CONNECTED') {
      reconnectRevision++;
      return;
    }
    const target = reconnectTarget;
    if (!target || pendingReconnect.has(target.id)) return;
    pendingReconnect.add(target.id);
    reconnectRevision++;
    field.disabled = $('saveProfile').disabled = true;
    try {
      await call('Reconnect', target.id, enabled);
    } catch (err) {
      if (target !== reconnectTarget || field.checked !== enabled) return;
      field.checked = !enabled;
      policyFields();
      throw err;
    } finally {
      pendingReconnect.delete(target.id);
      if (!reconnectTarget && target.id === lastReconnectId) {
        missedReconnect = { id: target.id, revision: ++reconnectRevision };
      }
      if (reconnectTarget?.id === target.id) {
        reconnectRevision++;
        reconnectTarget.awaitFresh = target !== reconnectTarget;
        field.disabled = $('saveProfile').disabled = reconnectTarget.awaitFresh;
      }
    }
  });
  click('refreshPorts', refreshPorts);
  click('applySignals', async () => {
    const target = signalTarget;
    if (!target || pendingSignals.has(target.id) || kind() !== 'serial') return;
    const dtr = $('dtr').checked, rts = $('rts').checked;
    pendingSignals.add(target.id);
    $('applySignals').disabled = true;
    try {
      await call('Signals', target.id, dtr, rts);
      if (target === signalTarget && dtr === $('dtr').checked && rts === $('rts').checked) {
        notify('已更新 DTR / RTS');
      }
    } catch (err) {
      if (target === signalTarget) throw err;
    } finally {
      pendingSignals.delete(target.id);
      if (target.id === signalTarget?.id) $('applySignals').disabled = false;
    }
  });
  $('connectionForm').addEventListener(
    'invalid',
    (e) => {
      if (e.target.closest('#options')) $('options').open = true;
      if (e.target.closest('#rttOptions')) $('rttOptions').open = true;
    },
    true
  );
  on('connectionForm', 'submit', async (e) => {
    e.preventDefault();
    if (connectBlocked() || !validEndpoint()) return;
    if (kind() === 'serial' && serialBinding && serialBinding !== selectedBinding())
      throw new Error('未匹配绑定身份，请选择原设备后再连接。');
    if (kind() === 'serial' && $('ports').value !== '@manual') {
      if ($('refreshPorts').disabled) throw new Error('正在刷新串口，请稍后核对设备再连接。');
      if (scanFailed) throw new Error('请重新扫描串口，或手动输入并核对设备。');
    }
    const request = config();
    const failedAt = jlinkRetryAt(request);
    let retryMethod;
    if (failedAt) {
      // Keep polling while the dialog is open so a superseded failure cannot be confirmed.
      submitting = $('connect').disabled = true;
      try {
        retryMethod = await confirmJLinkRetry(request.rtt);
        if (!retryMethod) return;
      } finally {
        submitting = false;
        $('connect').disabled = connectBlocked();
      }
      if (connectBlocked() || failedAt !== jlinkRetryAt(config()) || !validEndpoint())
        throw new Error('连接状态或参数已变化，请核对后重新连接。');
    }
    clearNotice();
    hideUSBReport();
    submitting = true;
    $('connect').disabled = true;
    lockTarget(true);
    const revision = { submitted: false };
    formRevision = null;
    try {
      const { reconnectMs, keepAliveSeconds, idleTimeoutSeconds } = request;
      linkTimers = { reconnectMs, keepAliveSeconds, idleTimeoutSeconds };
      if (canResume()) await call('ResumeSerial', request, current.at);
      else if (retryMethod) await call(retryMethod, request, failedAt);
      else await call('Connect', request);
      revision.submitted = true;
      if (request.rtt?.backend === 'native') {
        revision.jlinkRequest = JSON.stringify(request);
        revision.confirmedAt = failedAt;
      }
      if (request.rtt?.device) revision.device = request.rtt.device;
      document.dispatchEvent(new Event('connected-request'));
    } finally {
      formRevision = revision;
      submitting = false;
    }
  });
  click('releaseSerial', async () => {
    if (submitting || !busy || kind() !== 'serial') return;
    const { endpoint, at } = current;
    const binding = serialBinding;
    submitting = true;
    clearNotice();
    $('releaseSerial').disabled = $('disconnect').disabled = true;
    try {
      await call('ReleaseSerial', endpoint, at);
      // A remote operation may already have replaced the released session.
      if ((busy && current.at !== at) || kind() !== 'serial') return;
      releasedBinding = binding;
      listPorts('');
      releasedAt = at;
      $('releaseNotice').hidden = false;
    } finally {
      submitting = false;
    }
  });
  click('disconnect', async () => {
    const target = disconnectTarget;
    if (submitting || !target) return;
    submitting = true;
    $('disconnect').disabled = true;
    try {
      await call('Disconnect', target.id);
    } catch (err) {
      if (disconnectTarget === target) throw err;
    } finally {
      submitting = false;
    }
  });
  click('emptyAction', () => {
    panel('left', true);
    const field = kind() === 'serial' ? ($('port').hidden ? $('ports') : $('port'))
      : nativeRTT() ? $(runtime?.name ? 'rttDevice' : 'chooseRuntime') : $('address');
    field.focus();
    if (field.tagName === 'INPUT') field.select();
  });
  const profileName = bindProfileName();
  let draft, saving = false;
  click('saveProfile', () => {
    if ($('saveProfile').disabled) return;
    if (saving) throw new Error('正在保存方案，请稍后重试。');
    if (!$('connectionForm').reportValidity() || !validEndpoint()) return;
    draft = { config: config(), mode: $('sendMode').value, ending: $('ending').value };
    text('profileSummary', describe(draft.config));
    profileName.clear();
    $('profileDialog').showModal();
    $('profileName').focus();
  });
  on('profileForm', 'submit', async (e) => {
    e.preventDefault();
    if (saving || !$('profileDialog').open) return;
    const selection = profileName.read();
    if (!selection) return;
    const { name, existing } = selection;
    const p = { name, ...draft };
    if (existing?.commands) p.commands = existing.commands;
    if (existing?.plot) p.plot = existing.plot;
    const previous = existing?.config.serialBinding;
    if (previous && previous !== p.config.serialBinding)
      throw new Error('同名方案已绑定其他身份，请另存或先删除原方案。');
    saving = $('profileName').readOnly = $('confirmProfile').disabled = true;
    try {
      await save({ profiles: [p, ...prefs.profiles.filter((item) => item.name !== name)] });
    } finally {
      saving = $('profileName').readOnly = $('confirmProfile').disabled = false;
    }
    if ($('profileDialog').open) {
      selectSendProfile(name);
      $('profileDialog').close();
    }
    profiles();
    notify(`已保存“${name}”`);
  });
  fields();
  profiles();
}

export function toggleConnection() {
  if (busy) {
    $('disconnect').click();
    return;
  }
  panel('left', true);
  $('connectionForm').requestSubmit();
}
export function emptyState() {
  const s = current;
  $('emptyAction').hidden = busy || pressed('toggleLeft');
  $('emptyOpen').hidden = $('emptyExample').hidden = busy;
  if (busy) {
    const labels = {
      CONNECTED: ['已连接', '等待设备输出'],
      LISTENING: ['正在监听', '等待客户端接入'],
      IMPORTING: ['正在读取日志', s.endpoint],
      CONNECTING: ['正在连接', s.endpoint],
    };
    return labels[s.state] || ['等待重连', s.endpoint];
  }
  if (s.source === 'file') return ['日志为空', s.endpoint];
  if (s.error) return ['连接已断开', '检查上方错误信息，确认参数后重连。'];
  return [
    '等待连接',
    {
      serial: '选择串口和波特率，或将日志文件拖到这里。',
      rtt: backend() === 'socket' ? '请先启动 RTT 服务，再点击连接。'
        : nativeRTT() && !runtime?.name ? '请先选择 J-Link 驱动库，再连接探针。'
        : nativeRTT() || (backend() === 'jlink' && $('rttDetection').value === 'auto')
          ? '接好 USB 探针，确认芯片型号后点击连接。'
          : '确认固件已初始化 RTT，核对左侧参数后点击连接。',
      'tcp-client': '输入远端地址，或将日志文件拖到这里。',
      'tcp-server': '输入监听地址，等待客户端接入。',
    }[kind()],
    true,
  ];
}
