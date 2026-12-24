import { pasteBlock } from './text-block.js';
import { $, bindDecimalInput, call, clearNotice, click, element, guardSingleLine, on, prefs, report, save, text } from './ui.js';

const input = $('sendText');
const history = [];
let index = 0,
  draft = null,
  crc = null,
  sending = false,
  previewing = false,
  previewDraft = null,
  connectionId = 0,
  lastConnectionId = 0,
  connectionRevision = 0,
  editedOffline = false,
  previewBytes = 0,
  armed = false,
  connected = false;
let rejectedInput = '', rejectedExpectation = '';
let resetCommandEdit, resetExpectationEdit;
let readTimeout, readCount, readDelay;
const expectLimit = 512;
const expectWarning = '匹配内容超过 512 字节，可能已截断，请重新输入';
const lineBreaks = /[\r\n]/;
const oneLineHex = data => data.replace(/[\r\n]/g, ' ');
const lineWarning = '拒绝换行，请重新输入单行文本';
function command() {
  return { data: input.value, mode: $('sendMode').value, ending: $('ending').value, crc };
}
function same(a, b) {
  return a && a.data === b.data && a.mode === b.mode && a.ending === b.ending &&
    a.crc?.order === b.crc?.order && a.crc?.start === b.crc?.start && (a.crc?.end ?? null) === (b.crc?.end ?? null);
}
function invoke(method, c, ...target) {
  return c.crc ? call(method + 'CRC', ...target, c.data, c.mode, c.ending, c.crc)
    : call(method, ...target, c.data, c.mode, c.ending);
}
function crcLabel(opt) {
  return opt ? `CRC [${opt.start}, ${opt.end ?? '末尾'}) · ${opt.order === 'little' ? '低' : '高'}字节在前` : '';
}
function fill(c) {
  editedOffline = !!c.editedOffline;
  crc = c.crc;
  rejectedInput = c.rejectedInput || (c.mode !== 'hex' && c.data.includes('\r') ? lineWarning : '');
  resetCommandEdit?.(!!rejectedInput);
  input.value = rejectedInput ? '' : c.mode === 'hex' ? oneLineHex(c.data) : c.data;
  $('sendMode').value = c.mode;
  $('ending').value = c.ending;
  updateSize();
  input.focus();
  input.setSelectionRange(input.value.length, input.value.length);
}
const modeLabel = (mode) => mode === 'ascii' ? 'UTF-8' : mode.toUpperCase();
// At most one measurement in flight. On completion, measure only the
// current draft. A delayed answer must never initiate a write.
let measuring = false, measured = null, wasHex = false;
async function measure(c) {
  measuring = true;
  try {
    const length = await call('SendLength', c.data, c.mode, c.ending);
    if (same(c, command())) measured = { command: c, length };
  } catch (err) {
    if (same(c, command())) measured = { command: c, error: String(err?.message || err) };
  } finally {
    measuring = false;
    updateSize();
  }
}
function updateSize() {
  const c = command();
  if (previewDraft && (rejectedInput || !same(c, previewDraft))) {
    previewDraft = null;
    armed = false;
    updateSendControls();
    text('previewHex', '');
    text('previewSummary', '内容或格式已变化，请重新预览。');
  }
  const binary = c.mode === 'hex';
  wasHex = binary;
  const bytes = new TextEncoder().encode(c.data).length;
  // Go unicode.IsSpace includes NEL and excludes the byte order mark.
  const raw = binary ? c.data.replace(/\p{White_Space}/gu, '') : '';
  const legacy = c.mode === 'gbk' || c.mode === 'gb18030';
  if (!same(measured?.command, c)) measured = null;
  const transcode = !rejectedInput && legacy && bytes <= 65536 && /[^\x00-\x7f]/.test(c.data);
  const pending = transcode && !measured;
  const length = transcode ? measured?.length : (binary ? raw.length / 2 : bytes) + { raw: 0, lf: 1, crlf: 2 }[c.ending];
  const end = crc?.end ?? length;
  const error = rejectedInput || (c.data.length > 65536 ? '超过 64 KiB，输入可能已截断，请重新输入'
    : bytes > 65536 ? '超过 64 KiB'
    : measured?.error ? '编码失败'
    : binary && !/^(?:[a-f0-9]{2})*$/i.test(raw) ? 'HEX 格式错误'
      : length === 0 ? '内容为空'
        : !pending && crc && (crc.start >= end || end > length) ? 'CRC 范围越界' : '');
  const multiline = lineBreaks.test(c.data);
  input.rows = multiline ? Math.min(6, Math.max(3, c.data.split('\n', 7).length)) : 1;
  $('sendHint').hidden = !multiline || binary;
  if (multiline && !binary) text('sendHint', 'Enter 换行 · 正文 LF · ' +
    (c.ending === 'raw' ? '末尾不追加' : '末尾追加 ' + c.ending.toUpperCase()));
  input.placeholder = binary ? '00 FF 41' : '发送内容 · Shift+Enter 换行';
  text('sendSize', error || (pending ? '计算中' : `${length + (crc ? 2 : 0)} B`));
  $('crcButton').setAttribute('aria-pressed', String(!!crc));
  $('crcButton').title = crcLabel(crc) || '设置 CRC16-Modbus';
  text('crcHint', pending ? '正在计算编码后的字节数…' : measured?.error || (Number.isInteger(length) ? `当前帧校验前共 ${length} B。点击发送栏的字节数可预览结果。` : '请先核对 HEX 输入。'));
  $('sendSize').disabled = previewing || !!error;
  $('sendSize').title = error || '预览发送字节';
  input.title = error || (multiline ? 'Enter 换行，点击发送整段文本' : 'Enter 发送，Shift+Enter 换行');
  input.setCustomValidity(error || measured?.error || '');
  updateSendButton();
  if (pending && !measuring) void measure(c);
  return !error;
}
async function preview() {
  if (previewing || $('sendSize').disabled) return;
  const c = command(), dialog = $('previewDialog');
  armed = connected && !!connectionId && !sending;
  $('exchange').open = false;
  $('periodic').checked = false;
  periodFields();
  previewBytes = 0;
  $('exchangeRaw').open = false;
  $('exchangeRaw').hidden = true;
  text('exchangeHex', '');
  $('expectFields').disabled = false;
  text('exchangeResult', armed ? '' : '请连接后重新预览。');
  text('previewSummary', '正在编码…');
  text('previewHex', '');
  dialog.showModal();
  previewDraft = c;
  previewing = $('sendSize').disabled = true;
  updateSendControls();
  try {
    const result = await invoke('PreviewSend', c);
    if (!dialog.open || previewDraft !== c) return;
    previewBytes = result.bytes;
    const mode = modeLabel(c.mode);
    const check = c.crc ? ` · ${crcLabel(c.crc)} · 校验值 ${result.hex.slice(-5)}` : '';
    text('previewSummary', `${mode} · ${c.ending.toUpperCase()} · ${result.bytes} B${check} · 仅预览，未发送`);
    text('previewHex', result.hex);
    $('previewHex').scrollTop = 0;
  } catch (err) {
    armed = false;
    if (dialog.open && previewDraft === c) text('previewSummary', String(err?.message || err));
  } finally {
    previewing = false;
    updateSendControls();
    updateSize();
  }
}
let profileName = '', profileTarget, generation = 0, saving = false;
export const activeProfile = () => prefs?.profiles?.find((p) => p.name === profileName);
// Desktop drafts omit zero-value fields that Go adds on settings refresh.
function targetKey(profile) {
  if (!profile) return;
  const c = profile.config;
  const rtt = Object.entries(c.rtt || {}).filter(([, value]) => value).sort();
  return JSON.stringify([c.kind, c.address || '', c.serialBinding || c.port || '', rtt]);
}
export function reconcileSendProfile() {
  if (profileName && targetKey(activeProfile()) !== profileTarget) resetSendOptions();
  else if ($('historyDialog').open) showCommands();
}
export function selectSendProfile(name) {
  profileName = name;
  profileTarget = targetKey(activeProfile());
  $('history').disabled = !history.length && !activeProfile()?.commands?.length;
}
export function resetSendDraft() {
  resetSendOptions(profileName);
}
export function resetSendOptions(name = '') {
  stopQueries();
  clearSteps();
  generation++;
  editedOffline = false;
  for (const id of ['crcDialog', 'historyDialog', 'previewDialog', 'profileDialog']) {
    if ($(id).open) $(id).close();
  }
  armed = false;
  $('expectText').value = '';
  resetExpectationEdit?.();
  updateExpectation('');
  history.length = index = 0;
  input.value = '';
  rejectedInput = '';
  resetCommandEdit?.();
  crc = draft = previewDraft = null;
  selectSendProfile(name);
  updateSize();
}
function showCommands() {
  const profile = activeProfile(), favorites = profile?.commands || [];
  text('favoriteTitle', profile ? `收藏到“${profile.name}” · ${favorites.length}/32` : '载入或保存连接方案后可收藏');
  function row(item, favorite, i) {
    const line = element('div', undefined, 'row');
    const entry = element('button');
    entry.append(
      element('code', item.data || '空行'),
      element('span', `${modeLabel(item.mode)} · ${item.ending.toUpperCase()}${item.crc ? ' · ' + crcLabel(item.crc) : ''}`, 'muted')
    );
    entry.onclick = () => {
      if (index === history.length) draft = { ...command(), rejectedInput, editedOffline };
      index = favorite ? history.length : history.length - i - 1;
      $('historyDialog').close();
      fill(item);
    };
    line.append(entry);
    if (!profile) return line;
    const exists = favorites.some((other) => same(item, other));
    const action = element('button', favorite ? '移除' : exists ? '已收藏' : '收藏');
    action.disabled = !favorite && (exists || favorites.length >= 32);
    action.onclick = async () => {
      if (saving || profile !== activeProfile()) return;
      saving = true;
      clearNotice();
      try {
        const commands = favorite ? favorites.filter((c) => c !== item) : [...favorites, item];
        await save({ profiles: prefs.profiles.map((p) => p === profile ? { ...p, commands } : p) });
        selectSendProfile(profileName);
        if ($('historyDialog').open) showCommands();
      } catch (err) {
        report(err);
      } finally {
        saving = false;
      }
    };
    line.append(action);
    return line;
  }
  $('favoriteList').replaceChildren(...favorites.map((item, i) => row(item, true, i)));
  text('recentTitle', history.length ? '本次发送' : '暂无发送历史');
  $('historyList').replaceChildren(...[...history].reverse().map((item, i) => row(item, false, i)));
}
export function sendStatus(live, id) {
  if (!live || !Number.isSafeInteger(id) || id <= 0) id = 0;
  if (id !== connectionId) connectionRevision++;
  if (id && lastConnectionId && id !== lastConnectionId) {
    // Keep text explicitly edited offline, never the old history or CRC.
    const saved = editedOffline && { value: input.value, error: rejectedInput };
    resetSendDraft();
    if (saved) {
      input.value = saved.value;
      rejectedInput = saved.error;
      resetCommandEdit?.(!!rejectedInput);
      updateSize();
    }
  }
  if (id) {
    lastConnectionId = id;
    if (draft) draft.editedOffline = false;
    editedOffline = false;
  }
  if (!id || id !== connectionId) {
    if (steps.length) clearSteps();
    armed = false;
    stopQueries();
  }
  connectionId = id;
  connected = id !== 0;
  updateSendControls();
}
function updateSendControls() {
  $('exchangeButton').disabled = !armed || checking || sending || previewing || !connected;
  stepControls();
  updateSendButton();
}
function updateSendButton() {
  $('sendButton').disabled = sending || !connected || !!rejectedInput;
  $('sendButton').title = !connected ? '连接设备后发送' : lineBreaks.test(input.value) ? '发送整段文本' : '发送  Enter';
}
function remember(c) {
  const last = history.at(-1);
  if (!same(last, c)) {
    history.push(c);
    if (history.length > 100) history.shift();
  }
  $('history').disabled = false;
  index = history.length;
  draft = null;
}

function failureSummary(f, timeout) {
  const limit = `设定超时 ${timeout} ms`;
  if (f.unavailable) return `${limit} · 接收范围已变化，无法核实本次数据。`;
  return `${limit} · 新增快照 ${f.triggered} · 抑制 ${f.suppressed}`;
}
function showFailure(f, timeout) {
  const lines = [failureSummary(f, timeout)];
  if (!f.unavailable) {
    for (const c of f.captures || []) lines.push(`#${c.id} · ${c.rule} · 第 ${c.triggerId} 行`);
    if (f.triggered > (f.captures?.length || 0)) lines.push('部分快照已不在缓冲区。');
    lines.push('写入前游标至失败采样间的接收数据，可能含异步上报。');
    if (f.truncated) lines.push('已截取最近 4 段。');
    const recent = f.recent || [];
    if (!recent.length) lines.push('没有新字节。');
    for (const l of recent) lines.push(`${l.id}${l.partial ? '（未结束）' : ''} · ${l.text || '（无可见文本）'}`);
    const raw = recent.map((l) => l.id + ' · ' + l.hex.toUpperCase().match(/../g).join(' '));
    text('exchangeHex', raw.join('\n'));
    $('exchangeRaw').hidden = !raw.length;
  }
  return lines.join('\n');
}

let series;
function periodFields() {
  stepControls();
  const enabled = $('periodic').checked;
  $('periodFields').hidden = $('periodFields').disabled = !enabled;
  const count = enabled && readCount();
  text('exchangeButton', !enabled ? '发送一次并等待' : count ? `开始查询 × ${count}` : '开始查询');
}
export function stopQueries() {
  if (!series || series.signal.aborted) return;
  series.abort();
  $('stopQueries').disabled = true;
  text('previewSummary', '已停止后续查询。当前请求仍会等待回复或超时。');
}
function delayAfterMatch(ms, signal) {
  return new Promise((resolve) => {
    function finish() {
      clearTimeout(timer);
      signal.removeEventListener('abort', finish);
      resolve();
    }
    const timer = setTimeout(finish, ms);
    signal.addEventListener('abort', finish, { once: true });
  });
}

let steps = [], checking = false;
function stepControls() {
  const blocked = $('exchangeButton').disabled || checking || $('periodic').checked;
  $('addStep').hidden = $('periodic').checked;
  $('addStep').disabled = blocked || steps.length >= 16;
  $('runSteps').disabled = blocked || !steps.length;
  $('clearSteps').disabled = sending || checking;
}
function renderSteps() {
  $('steps').hidden = !steps.length;
  text('stepList', steps.map(({ req, hex }, index) => {
    const { expect, timeoutMs, completeOnly } = req;
    const mode = expect.hex ? 'HEX' : expect.regex ? '正则' : '文本';
    return `${index + 1}. ${mode} ${JSON.stringify(expect.text)} · ${completeOnly ? '完整行' : '含尾行'} · ${timeoutMs} ms\n${hex}`;
  }).join('\n\n'));
  text('runSteps', `执行列表中的 ${steps.length} 步`);
  stepControls();
}
function clearSteps() {
  steps = [];
  renderSteps();
}
function updateExpectation(message = rejectedExpectation) {
  const field = $('expectText');
  rejectedExpectation = message;
  const error = message || (lineBreaks.test(field.value) ? lineWarning
    : new TextEncoder().encode(field.value).length > expectLimit ? expectWarning : '');
  field.setCustomValidity(error);
  text('expectError', error);
  $('expectError').hidden = !error;
  return !error && !!field.value;
}
function requestFor(c) {
  const mode = $('expectMode').value;
  return {
    connectionId, command: c, timeoutMs: readTimeout(), completeOnly: $('expectComplete').checked,
    expect: { text: $('expectText').value, regex: mode === 'regex', hex: mode === 'hex' },
  };
}
function queryDraft(c) {
  const valid = updateExpectation();
  const req = requestFor(c);
  const periodic = $('periodic').checked;
  const count = periodic ? readCount() : 1;
  const delay = periodic ? readDelay() : 0;
  if (!$('exchangeForm').reportValidity() || !valid || !req.timeoutMs || !count || delay === null) return;
  return { req, count, delay, bytes: previewBytes };
}
async function addStep() {
  const c = previewDraft;
  if ($('addStep').disabled || !$('previewDialog').open || !c || !same(c, command())) return;
  const draft = queryDraft(c);
  if (!draft) return;
  if (steps.reduce((n, s) => n + s.bytes, previewBytes) > 65538) throw new Error('步骤总发送量不能超过 65538 字节。');
  const { req } = draft;
  checking = true;
  updateSendControls();
  try {
    await call('ValidateExchange', req);
    if (!armed || previewDraft !== c || !$('previewDialog').open || connectionId !== req.connectionId) return;
    const now = requestFor(c);
    if ($('periodic').checked || !updateExpectation() || now.timeoutMs !== req.timeoutMs ||
        now.completeOnly !== req.completeOnly || now.expect.text !== req.expect.text ||
        now.expect.hex !== req.expect.hex || now.expect.regex !== req.expect.regex) {
      text('exchangeResult', '匹配条件或查询设置已变化，未加入步骤。');
      return;
    }
    steps.push({ req, bytes: previewBytes, hex: $('previewHex').textContent });
    renderSteps();
    text('exchangeResult', '已加入列表，尚未发送。可关闭预览编辑下一条命令。');
  } finally {
    checking = false;
    updateSendControls();
  }
}

async function exchange(useSteps = false) {
  const c = previewDraft, target = generation;
  if (!$('previewDialog').open || !c || !same(command(), c) || $('exchangeButton').disabled) return;
  if (useSteps && $('runSteps').disabled) return;
  const plan = useSteps ? steps : null;
  const single = plan ? null : queryDraft(c);
  if (!plan && !single) return;
  const count = plan ? plan.length : single.count;
  const delay = single?.delay;
  const current = (req) => $('previewDialog').open && previewDraft === c && target === generation &&
    req.connectionId === connectionId && connected && same(command(), c);
  const signal = count > 1 ? (series = new AbortController()).signal : null;
  const results = [];
  armed = false;
  sending = $('expectFields').disabled = true;
  $('stopQueries').hidden = !signal;
  $('stopQueries').disabled = false;
  updateSendControls();
  text('exchangeResult', '');
  try {
    for (let i = 1; i <= count; i++) {
      const { req, bytes: expectedBytes } = plan ? plan[i - 1] : single;
      if (!current(req) || (signal && (signal.aborted || !$('exchange').open || document.hidden))) break;
      const step = plan ? `第 ${i}/${count} 步 · ` : signal ? `第 ${i}/${count} 次 · ` : '';
      text('previewSummary', step + '已请求发送，正在等待新回复…');
      const r = await call('Exchange', req);
      const header = `${step}写入 ${r.sent.bytes} B · 主机观测 ${r.elapsedMs} ms`;
      const error = r.timeout ? '等待超时' : r.error || (r.sent.bytes !== expectedBytes ? '写入量与预览不符' : '');
      const outcome = error ? `${error}，未重发`
        : `命中第 ${r.match.line.id} 行${r.match.partial ? '（未结束）' : ''}`;
      const summary = `${header} · ${outcome}`;
      if (target === generation && req.connectionId === connectionId && !error && r.match) remember(req.command);
      if (!current(req)) {
        report('上次发送 · ' + summary + (r.failure ? ' · ' + failureSummary(r.failure, req.timeoutMs) : ''));
        return;
      }
      text('previewSummary', header);
      const detail = r.failure ? showFailure(r.failure, req.timeoutMs)
        : !error && r.match ? r.match.matchedHex || '所在行（可能含旧前缀） · ' + r.match.line.text : '';
      if (plan) results.push(summary);
      const log = plan ? results.join('\n') : summary;
      text('exchangeResult', detail ? log + '\n' + detail : log);
      $('exchangeResult').scrollTop = 0;
      if (error || !r.match || i === count || signal?.aborted) break;
      if (plan) continue;
      text('previewSummary', `${step}已命中，${delay} ms 后继续`);
      await delayAfterMatch(delay, signal);
    }
    if (signal?.aborted && current((plan ? plan[0] : single).req)) text('previewSummary', '已停止后续查询。');
  } catch (err) {
    report('无法确认写入结果，未重发。' + String(err?.message || err));
  } finally {
    if (plan) clearSteps();
    series = null;
    $('stopQueries').hidden = true;
    sending = false;
    updateSendControls();
  }
}
function bindDraft(id, mode, limit, tooLong, edit, blocks = false) {
  const textBlock = () => blocks && $(mode).value !== 'hex';
  const input = $(id);
  let pending = '', rejected = false, stale = false, composing = false, committed;
  function sources(e) {
    return [e?.clipboardData?.getData('text/plain'), e?.dataTransfer?.getData('text/plain'), e?.data]
      .filter(value => typeof value === 'string' && value);
  }
  function accept() {
    rejected = stale = false;
    committed = undefined;
    edit('');
  }
  function reject(message = lineWarning) {
    rejected = true;
    composing = false;
    committed = undefined;
    input.value = '';
    edit(message);
  }
  function guardLines(e, type) {
    // WebViews can report both the original transfer and a sanitized version.
    const values = sources(e);
    const data = values.find(value => lineBreaks.test(value));
    // An unpreventable transfer or IME commit can be labeled insertText.
    // A separate cancelable keystroke can start over after compositionend.
    const continuation = !type && (pending === 'transfer' ||
      (pending === 'composition' && (e.cancelable === false || e.isComposing || e.inputType?.includes('Composition'))));
    pending = '';
    if (!continuation && textBlock() && e.inputType === 'insertLineBreak' && !type) return;
    if (!continuation && !data) {
      if (type || (e.inputType === 'insertFromPaste' && values.length))
        rejected = stale = false;
      return;
    }
    e.preventDefault();
    if (continuation || e.cancelable === false) pending = type ? 'transfer' : 'input';
    if (continuation || pending) return reject();
    if (textBlock() && !composing && (type || e.inputType) === 'insertFromPaste') {
      if (values.some(value => value.replace(/\r\n?/g, '\n').length > limit)) return reject(tooLong);
      if (pasteBlock(input, e, values, limit)) return accept();
    }
    if ($(mode).value !== 'hex') return reject(blocks ? '无法确认换行内容，请重新粘贴完整文本' : lineWarning);
    if ((type || e.inputType) === 'insertFromDrop') return reject('多行 HEX 请使用粘贴');
    const start = input.selectionStart, end = input.selectionEnd;
    if (values.some(value => input.value.length - (end - start) + value.length > limit))
      return reject(tooLong);
    const digits = value => value.replace(/\p{White_Space}/gu, '').toLowerCase();
    const expected = digits(data);
    if (values.some(value => digits(value) !== expected)) return reject('换行前后的 HEX 内容不一致，请重新输入');
    // Keep one space per CR/LF so the original input-length limit still applies.
    const replacement = oneLineHex(data);
    input.value = input.value.slice(0, start) + replacement + input.value.slice(end);
    input.setSelectionRange(start + replacement.length, start + replacement.length);
    accept();
  }
  on(id, 'paste', e => guardLines(e, 'insertFromPaste'));
  on(id, 'drop', e => guardLines(e, 'insertFromDrop'));
  on(id, 'beforeinput', e => guardLines(e));
  on(id, 'compositionstart', () => {
    pending = '';
    composing = true;
    stale = false;
    committed = undefined;
  });
  on(id, 'blur', () => {
    if (composing && rejected) {
      pending = 'composition';
      reject();
    }
  });
  on(id, 'compositionend', e => {
    if (lineBreaks.test(e.data ?? '') || (!textBlock() && lineBreaks.test(input.value))) {
      pending = 'composition';
      return reject();
    }
    if (stale) return reject();
    const started = composing;
    composing = false;
    if (!rejected) return;
    if (!started || !e.data || e.data.length > limit) return reject();
    // Rejection emptied the field. Some WebViews deliver the final value later.
    if (input.value === e.data) accept();
    else committed = e.data;
  });
  on(id, 'input', e => {
    const trailing = pending;
    pending = '';
    const insertedLine = textBlock() && e?.inputType === 'insertLineBreak' && input.value.includes('\n');
    if (trailing || (!textBlock() && lineBreaks.test(input.value)) ||
        (!insertedLine && sources(e).some(value => lineBreaks.test(value)))) return reject();
    if (rejected || stale) {
      if (composing) return;
      const late = e?.isComposing || e?.inputType?.includes('Composition') ||
        ['insertFromDrop', 'insertFromPaste'].includes(e?.inputType) || (rejected && !input.value);
      if (late && (committed === undefined || input.value !== committed)) return reject();
    }
    accept();
  });
  // Retain only a marker for unfinished events across a history/target change.
  return (invalid = false) => {
    stale ||= rejected || composing || !!pending;
    rejected = invalid;
    composing = false;
    committed = undefined;
  };
}

function bindCRCOffset(id) {
  const field = $(id), optional = id === 'crcEnd';
  const label = optional ? '终点' : '起点';
  let rejected = '', composing = false, compositionError = '';
  function validate(value) {
    if (lineBreaks.test(value)) return label + '不能含换行，请重新输入。';
    // Native clipping can drop an entire surrogate pair. Reserve two extra UTF-16 units.
    if (value.length > 5) return label + '最多 5 位数字，请重新输入。';
    if (!/^[0-9]*$/.test(value) || (!optional && !value)) return label + '请输入十进制数字。';
    return '';
  }
  function reject(message, clear = true) {
    if (composing) compositionError = message;
    rejected = message;
    if (clear) field.value = '';
    field.setCustomValidity(message);
    report(message);
  }
  function edit(e) {
    if (e?.isComposing) composing = true;
    if (composing) return;
    const error = validate(field.value);
    // Keep invalid digits visible so appending another digit cannot create a valid suffix.
    if (error) return reject(error, false);
    rejected = '';
    field.setCustomValidity('');
    const other = $(optional ? 'crcStart' : 'crcEnd');
    if (other.validationMessage) report(other.validationMessage);
    else document.querySelector('#crcDialog .dialog-error')?.remove();
  }
  const reset = guardSingleLine(id, e => {
    if (e?.isComposing) composing = true;
    reject(label + '不能含换行，请重新输入。');
  }, edit);
  on(id, 'compositionstart', () => {
    reset();
    composing = true;
    compositionError = '';
  });
  on(id, 'compositionend', e => {
    composing = false;
    // A canceled IME session cannot turn a rejected end into the optional empty default.
    const error = compositionError || (e.data ? validate(e.data) : rejected) || validate(field.value);
    compositionError = '';
    if (error) {
      reset('composition');
      reject(error);
    } else if (e.data && !field.value) reject(label + '输入尚未完成，请重新输入。');
    else edit();
  });
  return {
    load(value) {
      reset();
      composing = false;
      compositionError = rejected = '';
      field.setCustomValidity('');
      field.value = String(value);
    },
    read() {
      if (composing) throw new Error('请先完成输入。');
      const error = rejected || validate(field.value);
      if (error) throw new Error(error);
      return field.value === '' ? null : Number(field.value);
    },
  };
}

export function initSend() {
  $('history').disabled = true;
  click('sendSize', preview);
  const crcStart = bindCRCOffset('crcStart'), crcEnd = bindCRCOffset('crcEnd');
  click('crcButton', () => {
    $('crcEnabled').checked = !!crc;
    $('crcFields').disabled = !crc;
    crcStart.load(crc?.start ?? 0);
    crcEnd.load(crc?.end ?? '');
    $('crcOrder').value = crc?.order ?? 'little';
    $('crcDialog').showModal();
  });
  on('crcEnabled', 'change', () => { $('crcFields').disabled = !$('crcEnabled').checked; });
  on('crcForm', 'submit', (e) => {
    e.preventDefault();
    if (!$('crcDialog').open) return;
    if ($('crcEnabled').checked) {
      const start = crcStart.read(), end = crcEnd.read();
      if (start >= 65538 || (end !== null && (start >= end || end > 65538)))
        throw new Error('起点须小于终点，终点最多为 65538。');
      crc = { start, end, order: $('crcOrder').value };
    } else crc = null;
    $('crcDialog').close();
    updateSize();
  });
  on('exchangeForm', 'submit', (e) => e.preventDefault());
  on('periodic', 'change', periodFields);
  readTimeout = bindDecimalInput('expectTimeout', '超时', 1, 120000).read;
  readCount = bindDecimalInput('periodCount', '总次数', 2, 1000, { update: periodFields }).read;
  readDelay = bindDecimalInput('periodDelay', '间隔', 100, 60000).read;
  on('exchange', 'toggle', () => { if (!$('exchange').open) stopQueries(); });
  click('stopQueries', stopQueries);
  click('addStep', addStep);
  click('clearSteps', clearSteps);
  click('runSteps', () => exchange(true));
  click('exchangeButton', () => exchange());
  on('previewDialog', 'close', () => {
    if ($('previewDialog').open) return;
    stopQueries();
    previewDraft = null;
    armed = false;
    updateSendControls();
    text('previewHex', '');
  });
  on('sendMode', 'change', () => {
    const hex = $('sendMode').value === 'hex';
    if (hex !== wasHex) $('ending').value = hex ? 'raw' : 'lf';
    updateSize();
  });
  on('ending', 'change', updateSize);
  resetCommandEdit = bindDraft('sendText', 'sendMode', 65536, '超过 64 KiB，请重新输入', message => {
    // An empty draft with a line ending is itself sendable.
    editedOffline = !connected;
    rejectedInput = message;
    if (index === history.length) draft = null;
    updateSize();
  }, true);
  resetExpectationEdit = bindDraft('expectText', 'expectMode', expectLimit, expectWarning, updateExpectation);
  on('sendForm', 'submit', async (e) => {
    e.preventDefault();
    if (sending || !connected) return;
    if (!updateSize()) return;
    clearNotice();
    const c = command(), target = generation, id = connectionId, revision = connectionRevision;
    const previous = message => {
      if ($('notice').hidden && !document.querySelector('dialog[open]')) report(Error(message));
    };
    sending = true;
    updateSendControls();
    try {
      try {
        await invoke('Send', c, id);
      } catch (err) {
        if (target === generation && revision === connectionRevision) throw err;
        previous('上次发送结果未确认，未重发。');
        return;
      }
      if (target !== generation) return;
      if (revision !== connectionRevision) return previous('上次发送已完成。');
      remember(c);
      if (same(command(), c)) input.value = '';
      updateSize();
      input.focus();
    } finally {
      sending = false;
      updateSendControls();
    }
  });
  on('sendText', 'keydown', (e) => {
    if (e.isComposing || e.keyCode === 229) return;
    const multiline = lineBreaks.test(input.value);
    if (e.key === 'Enter') {
      if (e.ctrlKey || e.metaKey || e.altKey) {
        if (multiline) e.stopPropagation();
        e.preventDefault();
        return;
      }
      if ((e.shiftKey || multiline) && $('sendMode').value !== 'hex') return;
      e.preventDefault();
      if (!e.repeat && !$('sendButton').disabled) $('sendForm').requestSubmit();
      return;
    }
    if (multiline || !history.length || !['ArrowUp', 'ArrowDown'].includes(e.key)) return;
    e.preventDefault();
    if (index === history.length) draft = { ...command(), rejectedInput, editedOffline };
    index = Math.max(0, Math.min(history.length, index + (e.key === 'ArrowUp' ? -1 : 1)));
    fill(history[index] || draft);
  });
  click('history', () => {
    clearNotice();
    showCommands();
    $('historyDialog').showModal();
  });
  updateSize();
}
