import {
  $,
  bytes,
  call,
  clearNotice,
  click,
  confirmAction,
  element,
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

const names = { serial: '串口', rtt: 'RTT', 'tcp-client': 'TCP 客户端', 'tcp-server': 'TCP 服务端' };
const addresses = new Map();
let addressKey = '',
  customBaud = '',
  bundled = false,
  busy = false,
  submitting = false;
let current = { state: 'DISCONNECTED' };
let connectedAt = 0, releasedAt = '';
// Keep the expected key across refreshes and explicit port changes.
let serialBinding = '', releasedBinding = '';
let detected = null,
  scanFailed = false,
  scannedAt = 0;
const kind = () => $('kind').value;
const backend = () => $('rttBackend').value;
const group = (id, visible) => {
  $(id).hidden = !visible;
  $(id).disabled = !visible;
};

function baudFields(focus = false) {
  const preset = $('baudPreset').value;
  const custom = preset === 'custom';
  const input = $('baud');
  if (!input.hidden) customBaud = input.value;
  input.hidden = !custom;
  input.disabled = !custom;
  input.value = custom ? customBaud || input.value : preset;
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

function policyFields() {
  const server = kind() === 'tcp-server',
    serial = kind() === 'serial';
  $('autoRetry').hidden = server;
  $('intervalLabel').hidden = !server && !$('reconnect').checked;
  $('reconnectMs').disabled = $('intervalLabel').hidden;
  $('keepAliveLabel').hidden = serial;
  $('keepalive').disabled = serial;
  text(
    'policyHint',
    server
      ? '对端正常退出后立即重新监听，异常断开按重连间隔等待。保活和超时设为 0 可关闭。'
      : serial
        ? '空闲超时设为 0 时持续等待读取。'
        : '保活和超时设为 0 可关闭。'
  );
}
function fields() {
  const k = kind(),
    serial = k === 'serial',
    rtt = k === 'rtt',
    tcp = k.startsWith('tcp-');
  const direct = backend() === 'jlink',
    socket = backend() === 'socket';
  selectSegment(document.querySelector(`[data-kind="${tcp ? 'tcp-client' : k}"]`));
  if (tcp) $('tcpMode').value = k;
  group('serialFields', serial);
  group('tcpFields', tcp);
  group('networkFields', !serial);
  group('rttSelector', rtt);
  group('rttFields', rtt);
  group('builtinFields', rtt && direct);
  group('managedFields', rtt && !direct && !socket);
  group('probeFields', rtt && !socket);
  $('signals').hidden = !serial;
  if (addressKey) addresses.set(addressKey, $('address').value.trim());
  addressKey = rtt ? `rtt-${backend()}` : k;
  pendingInputs.delete('address');
  $('address').value = addresses.get(addressKey) || '';
  $('address').placeholder =
    rtt && !socket ? '127.0.0.1:19021' : k === 'tcp-server' ? 'bind_addr:port' : 'host:port';
  text(
    'addressLabel',
    k === 'tcp-server' ? '监听地址' : rtt ? (socket ? 'RTT 服务地址' : '本机 RTT 监听地址') : '远端地址'
  );
  const driver = bundled ? '内置 OpenOCD' : '系统 OpenOCD';
  text(
    'rttHint',
    socket
      ? '探针、芯片和通道由外部 RTT 服务配置。'
      : `${direct ? driver : '外部 OpenOCD'} 使用本机回环地址。搜索范围须覆盖固件中的 SEGGER RTT 控制块。`
  );
  connectLabel();
  policyFields();
  if (serial) refreshPorts().catch(report);
  else $('releaseNotice').hidden = true;
  document.dispatchEvent(new Event('transport'));
}

function config() {
  const k = kind(),
    serial = k === 'serial',
    rtt = k === 'rtt',
    server = k === 'tcp-server';
  const c = {
    kind: k,
    receiveEncoding: $('receiveEncoding').value || 'utf-8',
    timedCapture: $('timedCapture').checked,
    reconnect: !server && $('reconnect').checked,
    reconnectMs: $('reconnectMs').disabled ? 1500 : +$('reconnectMs').value,
    keepAliveSeconds: serial ? 0 : +$('keepalive').value,
    idleTimeoutSeconds: +$('idleTimeout').value,
  };
  if (serial) {
    const port = $('ports').value === '@manual' ? $('port').value.trim() : $('ports').value;
    return {
      ...c,
      port,
      ...(serialBinding ? { serialBinding } : {}),
      baud: +$('baud').value,
      dataBits: +$('dataBits').value,
      parity: $('parity').value,
      stopBits: $('stopBits').value,
      dtr: $('dtr').checked,
      rts: $('rts').checked,
    };
  }
  c.address = $('address').value.trim();
  if (!rtt) return c;
  c.rtt = { backend: backend() };
  if (backend() === 'socket') return c;
  Object.assign(c.rtt, {
    searchAddress: $('searchAddress').value.trim(),
    searchSize: +$('searchSize').value,
    channel: +$('channel').value,
    probeSerial: $('probeSerial').value.trim(),
  });
  if (backend() === 'jlink') {
    Object.assign(c.rtt, {
      probe: $('probe').value,
      transport: $('rttTransport').value,
      speedKhz: +$('speedKhz').value,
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
  if (c.kind === 'rtt') $('rttBackend').value = c.rtt.backend;
  fields();
  if (c.kind === 'serial') {
    for (const id of ['dataBits', 'parity', 'stopBits']) $(id).value = c[id];
    pendingInputs.delete('port');
    const port = singleEndpoint(c.port);
    $('port').value = port;
    listPorts(port);
    for (const id of ['dtr', 'rts']) $(id).checked = c[id];
    const matched = [...$('baudPreset').options].some((o) => o.value === String(c.baud));
    $('baudPreset').value = matched ? c.baud : 'custom';
    $('baud').value = c.baud;
    customBaud = String(c.baud);
    baudFields();
  } else {
    $('address').value = singleEndpoint(c.address);
    $('keepalive').value = c.keepAliveSeconds;
    if (c.kind === 'rtt' && c.rtt.backend !== 'socket') {
      const r = c.rtt;
      for (const id of rttInputs(r.backend)) {
        pendingInputs.delete(id);
        const value = r[id === 'openocd' ? 'executable' : id] ?? '';
        if (lineBreak.test(value)) rejectLine(id);
        else {
          $(id).value = String(value);
          if (id === 'probeSerial') $(id).setCustomValidity('');
        }
      }
      if (r.backend === 'jlink') {
        $('probe').value = r.probe;
        $('rttTransport').value = r.transport;
      }
    }
  }
  $('reconnect').checked = c.reconnect;
  $('reconnectMs').value = c.reconnectMs;
  $('idleTimeout').value = c.idleTimeoutSeconds;
  policyFields();
}
function restore(profile) {
  applyConfig(profile.config);
  $('sendMode').value = profile.mode;
  $('ending').value = profile.ending;
  resetSendOptions(profile.name);
  $('connect').focus();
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
  const c = config(),
    fields = [];
  text('activeKind', names[c.kind]);
  text('activeEndpoint', s.endpoint);
  if (c.kind === 'serial') {
    fields.push(['波特率', c.baud], ['帧格式', `${c.dataBits} / ${c.parity} / ${c.stopBits}`]);
  } else if (c.kind === 'rtt') {
    fields.push(['后端', $('rttBackend').selectedOptions[0].textContent]);
    if (c.rtt.backend !== 'socket')
      fields.push(['探针', c.rtt.probe || c.rtt.interface], ['通道', c.rtt.channel]);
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
export function connectionStatus(s, recording, changed) {
  const retry = !!s.retryAt,
    active = s.state !== 'DISCONNECTED' || retry;
  const importing = s.state === 'IMPORTING';
  const live = s.state === 'CONNECTED';
  if (current.peer && (s.peer !== current.peer || !live)) {
    if (kind() === 'tcp-server') resetSendOptions();
    else resetSendDraft();
  }
  if (!submitting && $('linkSettings').disabled !== active) lockTarget(active);
  if (changed || current.state !== s.state || current.peer !== s.peer) {
    $('linkSettings').hidden = $('options').hidden = live;
    $('activeLink').hidden = !live;
    $('policy').disabled = active && !live;
    if (live) {
      connectedAt = Date.parse(s.at);
      linkSummary(s);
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
  $('dtr').disabled = $('rts').disabled = active && !live;
  $('connect').disabled = submitting || active;
  $('disconnect').disabled = submitting || !active;
  $('releaseSerial').hidden = !active || importing || kind() !== 'serial';
  $('releaseSerial').disabled = submitting || $('releaseSerial').hidden;
  if (active && !submitting && s.at !== releasedAt) $('releaseNotice').hidden = true;
  $('saveProfile').disabled = (busy && !live) || importing;
  $('openLog').disabled = $('emptyOpen').disabled = $('emptyExample').disabled = active || recording.active;
  $('record').disabled = importing;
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
  if ($('transportError').textContent !== s.error) {
    $('errorBox').open = false;
    text('transportError', s.error);
    const cause = s.error.split(/\r?\n/).find((line) => /^Error:/i.test(line));
    text('errorBrief', cause || s.error);
    $('errorBrief').title = s.error;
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

const lineBreak = /[\r\n]/;
function singleEndpoint(value) {
  if (!lineBreak.test(value)) return value;
  report('连接地址或串口名含换行，请重新输入单行内容。');
  return '';
}
const rttLabels = {
  probeSerial: '探针序列号', searchAddress: '搜索起始地址', searchSize: '搜索长度', channel: 'RTT 通道',
  speedKhz: '探针速度', openocd: 'OpenOCD 程序', interface: '探针配置', target: '芯片配置',
};
function rttInputs(driver) {
  if (driver === 'socket') return [];
  const specific = driver === 'jlink' ? ['speedKhz'] : ['openocd', 'interface', 'target'];
  return ['probeSerial', 'searchAddress', 'searchSize', 'channel', ...specific];
}
function rejectLine(id) {
  const field = $(id);
  field.value = '';
  const message = (rttLabels[id] || '连接地址或串口名') + '含换行，已清空，请重新输入单行内容。';
  // Empty normally means any probe. Keep a rejected value invalid until an edit or profile load.
  if (id === 'probeSerial') field.setCustomValidity(message);
  report(message);
}
// A native insertion belongs to the current draft only. Drop it on programmatic replacement.
const pendingInputs = new Map();
function guardSingleLine(id, reject, edit) {
  const field = $(id);
  function check(e, data, next) {
    const pending = pendingInputs.get(id);
    pendingInputs.delete(id);
    // A noncancelable transfer may be followed by an already sanitized beforeinput.
    const continuation = pending && (pending === e.inputType ||
      pending === 'composition' && ['insertFromComposition', 'insertCompositionText'].includes(e.inputType));
    if (!continuation && !lineBreak.test(data ?? '') && !lineBreak.test(e.data ?? '')) return;
    e.preventDefault();
    if (e.cancelable === false) pendingInputs.set(id, next);
    if (continuation) field.value = '';
    else reject(e);
  }
  on(id, 'paste', e => check(e, e.clipboardData?.getData('text/plain'), 'insertFromPaste'));
  on(id, 'drop', e => check(e, e.dataTransfer?.getData('text/plain'), 'insertFromDrop'));
  on(id, 'beforeinput', e => check(e, e.dataTransfer?.getData('text/plain') || e.data, 'input'));
  on(id, 'input', e => {
    // Preserve the original rejection and its reason through the trailing native edit.
    if (pendingInputs.delete(id)) field.value = '';
    else if (lineBreak.test(e?.data ?? '') || lineBreak.test(field.value)) reject(e);
    else edit(e);
  });
}
function guardConnectionInput(id) {
  guardSingleLine(id, () => {
    // A canceled paste won't bubble an input event to linkSettings.
    resetSendOptions();
    rejectLine(id);
  }, () => {
    if (id === 'probeSerial') $(id).setCustomValidity('');
  });
}
function validEndpoint() {
  const field = kind() === 'serial' ? ($('ports').value === '@manual' ? $('port') : $('ports')) : $('address');
  if (field.value && !field.value.trim()) report('连接地址或串口名不能全为空白。');
  if (!field.value.trim() || lineBreak.test(field.value)) return false;
  if (kind() !== 'rtt') return true;
  for (const id of rttInputs(backend())) {
    const input = $(id);
    if (lineBreak.test(input.value)) rejectLine(id);
    if (id === 'probeSerial' && input.validity.customError) {
      report(input.validationMessage);
      return false;
    }
    if (id === 'probeSerial' && !input.value) continue;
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
  guardSingleLine('profileName', e => {
    if (e?.isComposing) composing = true;
    reject();
  }, edit);
  on('profileName', 'compositionstart', () => {
    pendingInputs.delete('profileName');
    composing = true;
  });
  on('profileName', 'compositionend', e => {
    composing = false;
    const error = compositionError || invalid(e.data ?? '') || invalid();
    compositionError = '';
    if (error) {
      // Some WebViews emit a sanitized input after compositionend.
      pendingInputs.set('profileName', 'composition');
      reject(error);
    } else edit();
  });
  return {
    clear() {
      pendingInputs.delete('profileName');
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
  for (const id of ['port', 'address', ...Object.keys(rttLabels)]) guardConnectionInput(id);
  bundled = startup.bundled;
  on('timedCapture', 'change', captureHint);
  captureHint();
  document.addEventListener('settingschange', profiles);
  on('linkSettings', 'input', ({ target }) => {
    if (target.matches('#ports, #port, #bindSerial, #address, #tcpMode, #rttBackend, #rttFields *'))
      resetSendOptions();
  });
  $('rttBackend').options[0].textContent = bundled ? '内置探针 · Cortex-M' : '系统 OpenOCD · Cortex-M';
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
  on('ports', 'change', () => portFields(true));
  on('bindSerial', 'change', () => {
    serialBinding = $('bindSerial').checked ? selectedBinding() : '';
    bindingFields();
  });
  window.addEventListener('focus', () => {
    if (!busy && kind() === 'serial' && performance.now() - scannedAt > 2000) refreshPorts().catch(report);
  });
  on('baudPreset', 'change', () => baudFields(true));
  on('reconnect', 'change', async () => {
    const enabled = $('reconnect').checked;
    policyFields();
    if (current.state !== 'CONNECTED') return;
    try {
      await call('Reconnect', enabled);
    } catch (err) {
      $('reconnect').checked = !enabled;
      policyFields();
      throw err;
    }
  });
  click('refreshPorts', refreshPorts);
  click('applySignals', async () => {
    await call('Signals', $('dtr').checked, $('rts').checked);
    notify('已更新 DTR / RTS');
  });
  $('connectionForm').addEventListener(
    'invalid',
    (e) => {
      if (e.target.closest('#options')) $('options').open = true;
    },
    true
  );
  on('connectionForm', 'submit', async (e) => {
    e.preventDefault();
    if (busy || submitting || !validEndpoint()) return;
    if (kind() === 'serial' && serialBinding && serialBinding !== selectedBinding())
      throw new Error('未匹配绑定身份，请选择原设备后再连接。');
    if (kind() === 'serial' && $('ports').value !== '@manual') {
      if ($('refreshPorts').disabled) throw new Error('正在刷新串口，请稍后核对设备再连接。');
      if (scanFailed) throw new Error('请重新扫描串口，或手动输入并核对设备。');
    }
    clearNotice();
    submitting = true;
    $('connect').disabled = true;
    lockTarget(true);
    try {
      if (canResume()) await call('ResumeSerial', config(), current.at);
      else await call('Connect', config());
      document.dispatchEvent(new Event('connected-request'));
    } finally {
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
    if (submitting) return;
    submitting = true;
    $('disconnect').disabled = true;
    try {
      await call('Disconnect');
    } finally {
      submitting = false;
    }
  });
  click('emptyAction', () => {
    panel('left', true);
    const field = kind() === 'serial' ? ($('port').hidden ? $('ports') : $('port')) : $('address');
    field.focus();
    if (field.tagName === 'INPUT') field.select();
  });
  const profileName = bindProfileName();
  let draft, saving = false;
  click('saveProfile', () => {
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
      rtt: '配置 RTT 后端，或将日志文件拖到这里。',
      'tcp-client': '输入远端地址，或将日志文件拖到这里。',
      'tcp-server': '输入监听地址，等待客户端接入。',
    }[kind()],
  ];
}
