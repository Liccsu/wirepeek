import { clockDetails } from './clocks.js';
import { initOffline } from './offline.js';
import { capturePage, capturePageIndex } from './capture-page.js';
import { $, call, click, element, guardSingleLine, notify, on, prefs, pressed, report, save, text } from './ui.js';
import { panel } from './panels.js';
import { readingPosition } from './reading.js';
import { inspectCapture, refreshCapture } from './terminal.js';

let detailPage = 0;
let selected = 0,
  lastSeen = 0,
  request = 0,
  signature = '',
  selectedKey = '',
  detail;
let current = [];
const reading = readingPosition($('snapshot'), () => !!detail);
const time = (value) =>
  new Date(value).toLocaleTimeString('zh-CN', {
    hour12: false,
    hour: '2-digit',
    minute: '2-digit',
    second: '2-digit',
  });
const label = (c) => {
  const when = c.at ? `主机接收 ${time(c.at)}` : `文件 · 日志行 #${c.triggerId}`;
  return `#${c.id}  ${c.rule} · ${when}`;
};
const ruleSource = (rules) => rules.map((r) => `${r.name} | ${r.pattern}`).join('\n');

function displayRules() {
  text('ruleCount', prefs.rules.length);
  text('detectionStatus', prefs.rules.length ? '等待触发' : '捕获已关闭');
  $('ruleList').replaceChildren(...prefs.rules.map((r) => element('div', r.name)));
}
function locate() {
  $('snapshot').querySelector('.anchor')?.classList.remove('anchor');
  reading.center($('snapshot').querySelector('.trigger'), 0.42);
}
const explain = (reason) =>
  ({
    'manual disconnect': '手动断开',
    'trigger rules changed': '触发规则已修改',
    'new connection': '已切换连接',
    'short history': '观察时间不足',
    'byte limit': '达到字节上限',
    'line limit': '达到行数上限',
    'pending fragment': '截止时末行未结束',
    'missing clock': '无接收时钟',
    'clock regression': '接收时间回退',
    'Target reset': '目标复位',
  })[reason] || reason;

function coverage(c) {
  let status = '捕获中';
  if (c.timed) {
    if (c.reason) status = '已截断';
    else if (c.complete) status = c.beforeReason ? '前文不足' : '已完成';
    const reason = [
      c.beforeReason && `前文：${explain(c.beforeReason)}`,
      c.reason && `后文：${explain(c.reason)}`,
    ].filter(Boolean).join(' · ');
    return { status, reason, before: `前 2 秒 · ${c.before} 行`, after: `后 1 秒 · ${c.after} 行` };
  }
  if (c.complete && c.before === 100 && c.after === 30) status = '已完成';
  else if (c.reason || c.complete) status = c.after === 30 ? '前文不足' : '已截断';
  return { status, reason: explain(c.reason), before: `前 ${c.before} / 100 行`, after: `后 ${c.after} / 30 行` };
}

const span = (ms) => (ms == null ? '—' : `${ms} ms`);
const readSpan = (c) => `主机接收跨度 · 前 ${span(c.beforeMs)} · 后 ${span(c.afterMs)}`;

let resolving = false;
let resolvedHash = '';
let fileBusy = false;
let sourceButtons = [];

const checkLabel = '选择源码核对版本';
function sourceButton(c, index, digest, checkButton) {
  const label = checkButton ? '选择源码并在 VS Code 定位…' : checkLabel;
  const button = element('button', label, 'subtle');
  sourceButtons.push(button);
  const current = () => detail === c && selected === c.id && resolvedHash === digest && sourceButtons.includes(button);
  button.addEventListener('click', async () => {
    if (!current() || resolving || fileBusy) return;
    fileBusy = true;
    button.textContent = label;
    updateAnnotationActions();
    try {
      if (checkButton) {
        checkButton.textContent = checkLabel;
        const sent = await call('OpenSource', c.id, digest, index);
        if (current() && sent) notify('已向系统发送 VS Code 定位请求');
        return;
      }
      const state = await call('CheckSource', c.id, digest, index);
      if (!current() || !state) return;
      const result = state === 'equal' ? '校验值一致' : state === 'different' ? '校验值不同' : '无法核对版本';
      button.textContent = result + ' · 重新选择源码';
    } catch (err) {
      if (current()) report(err);
    } finally {
      fileBusy = false;
      updateAnnotationActions();
    }
  });
  return button;
}

function updateAnnotationActions() {
  const pending = detail?.id !== selected;
  for (const button of sourceButtons) button.disabled = pending || resolving || fileBusy || !resolvedHash;
  $('resolveFirmware').disabled = pending || resolving || fileBusy;
  $('exportAnnotations').disabled = pending || resolving || fileBusy || !resolvedHash;
}

async function exportAnnotations() {
  if (!resolvedHash || !detail || detail.id !== selected || resolving || fileBusy) return;
  const id = detail.id;
  fileBusy = true;
  updateAnnotationActions();
  try {
    const path = await call('ExportAnnotations', id, resolvedHash);
    if (path) notify(`快照 #${id} 的去敏定位摘要已保存到 ${path}`);
  } finally {
    fileBusy = false;
    updateAnnotationActions();
  }
}

async function resolveFirmware() {
  const c = detail;
  if (!c || c.id !== selected || resolving || fileBusy) return;
  resolving = true;
  const button = $('resolveFirmware');
  showRegisters(c, false);
  text('resolveFirmware', '正在选择或解析…');
  try {
    const result = await call('ResolveFirmware', c.id);
    if (c === detail && selected === c.id && result) showRegisters(c, false, result);
  } catch (e) {
    if (c === detail && selected === c.id) throw e;
  } finally {
    resolving = false;
    updateAnnotationActions();
    text('resolveFirmware', '选择 ELF / AXF 查找函数');
  }
}

function showRegisters(c, isNew, firmware) {
  const hints = c.registerHints || [];
  const code = (name) => name === 'PC' || name === 'LR';
  const button = $('resolveFirmware');
  button.hidden = !(c.complete || c.reason) || !hints.some(h => code(h.name));
  $('firmwareInfo').hidden = !firmware;
  const { buildId, triggerBuildId } = firmware || {};
  const comparable = buildId && triggerBuildId;
  const conflict = comparable && buildId !== triggerBuildId;
  resolvedHash = !conflict && firmware?.matches?.length ? firmware.sha256 : '';
  $('exportAnnotations').hidden = $('annotationHint').hidden = !resolvedHash;
  sourceButtons = [];
  const notes = [];
  if (firmware) {
    if (comparable) notes.push(conflict ? 'Build ID 不一致，已隐藏候选函数' : 'Build ID 一致');
    notes.push('目标固件未核验');
    if (triggerBuildId) notes.push(`第 ${c.triggerId} 行 Build ID ${triggerBuildId}`);
    if (buildId) notes.push(`ELF Build ID ${buildId}`);
    notes.push(`SHA-256 ${firmware.sha256}`);
    if (!conflict) notes.push('LR 按返回地址查找，未反推调用点。');
  }
  text('firmwareInfo', notes.join(' · '));
  let index = 0;
  const panel = $('registerPanel');
  panel.hidden = !hints.length;
  if (isNew) panel.open = false;
  $('registerLimit').hidden = !c.moreRegisters;
  $('registerList').replaceChildren(...hints.flatMap(({ name, value, lineId, cortexM4 }) => {
    const entry = element('button', `${name} ${value} · 第 ${lineId} 行`, 'subtle');
    entry.onclick = () => {
      if (detail !== c || selected !== c.id) return;
      const index = c.lines.findIndex(line => line.id === lineId);
      if (index < 0) return;
      detailPage = capturePageIndex(c, index);
      renderPage(true);
      const row = $('snapshot').querySelector(`[data-line="${lineId}"]`);
      if (row) {
        row.classList.add('anchor');
        reading.center(row);
      }
    };
    if (firmware && !conflict && code(name)) {
      const match = firmware.matches[index++];
      const label = match?.status === 'matched'
        ? `候选函数 ${match.name} + 0x${match.offset.toString(16)}${match.source ? ' · ' + match.source : ''}`
        : match?.status === 'ambiguous' ? '多个候选，无法唯一定位' : '未匹配到 Thumb 函数';
      const nodes = [entry, element('p', label, 'hint')];
      if (resolvedHash && match?.status === 'matched' && match.source) {
        const check = sourceButton(c, index - 1, resolvedHash);
        nodes.push(check, sourceButton(c, index - 1, resolvedHash, check));
      }
      return nodes;
    }
    if (!cortexM4) return [entry];
    const flags = cortexM4.flags.join(' | ') || '已知标志位均为 0';
    const unknown = cortexM4.unknownBits ? ' · 未解释位 ' + cortexM4.unknownBits : '';
    const validity = cortexM4.bfarValidBit ? '请核对 BFAR 是否来自同次故障' : 'BFARVALID 未置位，不能据此使用 BFAR';
    return [entry, element('p', `按 Cortex-M4 解读 · ${flags}${unknown} · ${validity}`, 'hint')];
  }));
  updateAnnotationActions();
}

let deviceCheck;
function bindDeviceInput() {
  const field = $('expectedDevice');
  const multiline = '预期 DEVICE_ID 不能含换行，请重新输入。';
  const stale = '快照或输入已变化，请重新输入预期 DEVICE_ID。';
  const lineBreak = /[\r\n]/;
  let error = '', composition, committed, staleCommit = false;
  function refresh() {
    if (field.disabled || detail?.id !== selected || !detail?.triggerDeviceId || composition)
      return text('deviceComparison', '');
    if (error) return text('deviceComparison', error);
    // A WebView can dispatch compositionend before the replacement reaches the field.
    if (committed !== undefined && committed !== field.value) return text('deviceComparison', '');
    compareDevice(detail.triggerDeviceId);
  }
  function clear() {
    reset();
    // Keep only the fact that the old snapshot has a pending IME edit.
    staleCommit ||= !!composition || (committed !== undefined && committed !== field.value);
    composition = committed = undefined;
    error = field.value = '';
    text('deviceComparison', '');
    $('deviceEvidence').open = false;
  }
  function reject(message) {
    field.value = '';
    error = message;
    refresh();
  }
  const reset = guardSingleLine('expectedDevice', () => reject(multiline), e => {
    if (field.disabled) return clear();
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
    refresh();
  });
  on('expectedDevice', 'compositionstart', () => {
    if (field.disabled) return;
    reset();
    staleCommit = false;
    error = '';
    committed = undefined;
    composition = {
      original: field.value,
      prefix: field.value.slice(0, field.selectionStart ?? 0),
      suffix: field.value.slice(field.selectionEnd ?? field.value.length),
    };
    refresh();
  });
  on('expectedDevice', 'blur', () => {
    // Some WebViews lose compositionend on blur. Only a fresh edit can confirm a value.
    if (!composition) return;
    composition = undefined;
    staleCommit = true;
    reject(error || stale);
  });
  on('expectedDevice', 'compositionend', e => {
    if (field.disabled) return clear();
    const edit = composition;
    composition = undefined;
    if (!edit || error || lineBreak.test(e.data ?? '') || lineBreak.test(field.value)) {
      staleCommit = true;
      reset('composition');
      return reject(error || (edit ? multiline : stale));
    }
    committed = e.data ? edit.prefix + e.data + edit.suffix : edit.original;
    refresh();
  });
  return { clear, refresh };
}

function compareDevice(observed) {
  const expected = $('expectedDevice').value.trim();
  if (!expected) return text('deviceComparison', '');
  if (!/^(?:[0-9a-fA-F]{2}){4,64}$/.test(expected) || /^0+$/.test(expected)) {
    return text('deviceComparison', '请输入完整的非全零十六进制标识，不加 0x');
  }
  text('deviceComparison', expected.toLowerCase() === observed
    ? '与触发行一致，设备身份仍未核验'
    : '与触发行不一致，请核对日志来源和目标板');
}

function show(c) {
  const isNew = detail?.id !== c.id;
  detail = c;
  $('captureDetail').hidden = false;
  $('captureBlank').hidden = true;
  const meta = c.metadata || {};
  const source =
    { serial: '串口', 'tcp-client': 'TCP', 'tcp-server': 'TCP 监听', file: '文件', rtt: 'RTT' }[
      meta.transport
    ] || '';
  $('deviceEvidence').hidden = !c.triggerDeviceId;
  text('deviceContext', c.triggerDeviceId
    ? `${source || '日志'} · 第 ${c.triggerId} 行自报标识，仅在本页比对，不探测设备。` : '');
  deviceCheck.refresh();
  text('captureClocks', clockDetails(c));
  const imported = meta.imported_at ? ` · 导入时间 ${time(meta.imported_at)}` : '';
  text('captureMeta', `${source} · ${meta.endpoint || ''}${imported}`);
  $('captureMeta').title = Object.entries(meta)
    .map(([k, v]) => `${k} = ${v}`)
    .join('\n');
  const { status, reason, before, after } = coverage(c);
  text('completion', status);
  $('completion').classList.toggle('complete', status === '已完成');
  $('windowMeter').hidden = !!c.timed;
  text('beforeCount', before);
  text('afterCount', after);
  $('captureSpan').hidden = c.beforeMs == null && c.afterMs == null;
  text('captureSpan', readSpan(c));
  $('beforeMeter').value = c.before;
  $('afterMeter').value = c.after;
  text('triggerLine', `第 ${c.triggerId} 行`);
  text('reason', reason);
  $('reason').hidden = !reason;
  showRegisters(c, isNew);
  if (isNew) detailPage = 0;
  renderPage(isNew);
  if (isNew) locate();
  else reading.restore();
  refreshCapture(c);
}

function renderPage(reset) {
  const list = $('snapshot');
  const c = detail;
  const { lines, older, newer } = capturePage(c, detailPage);
  $('capturePaging').hidden = !older && !newer;
  $('captureOlder').disabled = !older;
  $('captureNewer').disabled = !newer;
  text('captureRange', `第 ${lines[0].id}–${lines.at(-1).id} 行`);
  if (reset) list.replaceChildren();
  list.style.setProperty('--gutter', Math.max(5, String(c.lines.at(-1).id).length) + 'ch');
  for (const line of lines.slice(list.childElementCount)) {
    const row = element(
      'div',
      undefined,
      line.id === c.triggerId ? 'evidence-line trigger' : 'evidence-line'
    );
    row.dataset.line = line.id;
    row.append(element('span', line.id), document.createTextNode(line.text));
    list.append(row);
  }
}
function movePage(step) {
  detailPage += step;
  renderPage(true);
  const list = $('snapshot');
  list.scrollTop = step > 0 ? 0 : list.scrollHeight;
  reading.remember();
}
function select(id) {
  if (detail?.id !== id || $('expectedDevice').disabled) deviceCheck.clear();
  selected = id;
  updateAnnotationActions();
  $('captureList').value = String(id);
  const pending = detail?.id !== id;
  $('expectedDevice').disabled = pending || !detail?.triggerDeviceId;
  $('captureDetail').setAttribute('aria-busy', pending);
  for (const action of ['locate', 'expandCapture', 'copyCapture', 'export']) $(action).disabled = pending;
}
async function choose(id) {
  const summary = current.find((c) => c.id === id);
  if (!summary) throw new Error(`快照 #${id} 已移出列表`);
  // Returning to cached A must invalidate an outstanding request for B.
  const token = ++request;
  select(id);
  const key = JSON.stringify(summary);
  if (selectedKey === key) return true;
  let c;
  try {
    c = await call('Capture', id);
  } catch (error) {
    if (token !== request) return false;
    if (detail && current.some((item) => item.id === detail.id)) select(detail.id);
    throw error;
  }
  if (token !== request) return false;
  show(c);
  selectedKey = key;
  select(id);
  return true;
}
export async function openCapture(id) {
  if (!(await choose(id)) || selected !== id) throw new Error(`快照 #${id} 已切换`);
  inspectCapture(detail);
  panel('right', true);
}
export function updateCaptures(captures) {
  const next = JSON.stringify(captures);
  if (signature === next) return;
  signature = next;
  current = captures;
  text('captureCount', captures.length);
  $('captures').classList.toggle('has-alert', !!captures.length);
  if (!captures.length) {
    ++request;
    detail = undefined;
    selectedKey = resolvedHash = '';
    lastSeen = 0;
    sourceButtons = [];
    select(0);
    $('captureList').replaceChildren();
    $('registerList').replaceChildren();
    $('snapshot').replaceChildren();
    $('deviceEvidence').hidden = true;
    $('captureDetail').hidden = true;
    $('captureBlank').hidden = false;
    return;
  }
  const latest = captures.at(-1).id;
  if (!lastSeen) panel('right', true);
  const following = selected === lastSeen && pressed('follow') && !document.querySelector('dialog[open]');
  if (following || !captures.some((c) => c.id === selected)) selected = latest;
  lastSeen = latest;
  $('captureList').replaceChildren(...[...captures].reverse().map((c) => new Option(label(c), c.id)));
  choose(selected).catch((err) => {
    signature = '';
    report(err);
  });
}

export function initCaptures(defaults) {
  initOffline();
  displayRules();
  deviceCheck = bindDeviceInput();
  click('resolveFirmware', resolveFirmware);
  click('exportAnnotations', exportAnnotations);
  document.addEventListener('settingschange', displayRules);
  for (const id of ['editRules', 'rulesShortcut', 'blankRules']) {
    click(id, () => {
      $('rulesText').value = ruleSource(prefs.rules);
      $('rulesDialog').showModal();
    });
  }
  click('restoreRules', () => {
    $('rulesText').value = ruleSource(defaults);
  });
  click('saveRules', async () => {
    const rules = [];
    for (const [i, line] of $('rulesText').value.split('\n').entries()) {
      if (!line.trim()) continue;
      const sep = line.indexOf('|');
      if (sep < 1) throw new Error(`第 ${i + 1} 行需要“名称 | 正则表达式”`);
      rules.push({ name: line.slice(0, sep).trim(), pattern: line.slice(sep + 1).trim() });
    }
    await save({ rules });
    $('rulesDialog').close();
    displayRules();
    notify(rules.length ? `已启用 ${rules.length} 条触发规则` : '已关闭捕获');
  });
  on('captureList', 'change', () => choose(+$('captureList').value));
  click('rows', async (e) => {
    const id = e.target.dataset.capture;
    if (!id) return;
    panel('right', true);
    if (await choose(+id)) $('locate').click();
  });
  click('captureOlder', () => movePage(-1));
  click('captureNewer', () => movePage(1));
  click('locate', () => {
    if (detailPage) {
      detailPage = 0;
      renderPage(true);
    }
    locate();
  });
  click('expandCapture', () => inspectCapture(detail));
  click('copyCapture', async () => {
    const rows = detail.lines.map((l) => `${l.id} ${l.time} ${l.text}`);
    if (detail.timed) {
      const { before, after, status, reason } = coverage(detail);
      rows.unshift([`快照 #${detail.id}`, `触发行 ${detail.triggerId}`, before, after, status, reason, readSpan(detail)]
        .filter(Boolean).join(' · '));
    }
    await call('Copy', rows.join('\n'));
    notify('已复制快照');
  });
  click('export', async () => {
    const path = await call('Export', detail.id);
    if (path) notify(`已保存到 ${path}`);
  });
}
