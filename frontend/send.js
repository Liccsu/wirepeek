import { $, call, clearNotice, click, element, on, text } from './ui.js';

const input = $('sendText');
const history = [];
let index = 0,
  draft = null,
  crc = null,
  sending = false,
  previewing = false,
  previewDraft = null,
  connected = false;
function command() {
  return { data: input.value, mode: $('sendMode').value, ending: $('ending').value, crc };
}
function same(a, b) {
  return a && a.data === b.data && a.mode === b.mode && a.ending === b.ending &&
    a.crc?.order === b.crc?.order && a.crc?.start === b.crc?.start && a.crc?.end === b.crc?.end;
}
function invoke(method, c) {
  return c.crc ? call(method + 'CRC', c.data, c.mode, c.ending, c.crc)
    : call(method, c.data, c.mode, c.ending);
}
function crcLabel(opt) {
  return opt ? `CRC [${opt.start}, ${opt.end ?? '末尾'}) · ${opt.order === 'little' ? '低' : '高'}字节在前` : '';
}
function fill(c) {
  crc = c.crc;
  input.value = c.data;
  $('sendMode').value = c.mode;
  $('ending').value = c.ending;
  updateSize();
  input.focus();
  input.setSelectionRange(input.value.length, input.value.length);
}
function updateSize() {
  const c = command();
  if (previewDraft && !same(c, previewDraft)) {
    previewDraft = null;
    text('previewHex', '');
    text('previewSummary', '内容或格式已变化，请重新预览。');
  }
  const binary = c.mode === 'hex';
  const bytes = new TextEncoder().encode(c.data).length;
  // Go unicode.IsSpace includes NEL and excludes the byte order mark.
  const raw = binary ? c.data.replace(/\p{White_Space}/gu, '') : '';
  const length = (binary ? raw.length / 2 : bytes) + { raw: 0, lf: 1, crlf: 2 }[c.ending];
  const end = crc?.end ?? length;
  const error = bytes > 65536 ? '超过 64 KiB'
    : binary && !/^(?:[a-f0-9]{2})*$/i.test(raw) ? 'HEX 格式错误'
      : !length ? '内容为空'
        : crc && (crc.start >= end || end > length) ? 'CRC 范围越界' : '';
  input.placeholder = binary ? '00 FF 41' : '发送内容';
  text('sendSize', error || `${length + (crc ? 2 : 0)} B`);
  $('crcButton').setAttribute('aria-pressed', String(!!crc));
  $('crcButton').title = crcLabel(crc) || '设置 CRC16-Modbus';
  text('crcHint', Number.isInteger(length) ? `当前帧校验前共 ${length} B。点击发送栏的字节数可预览结果。` : '请先核对 HEX 输入。');
  $('sendSize').disabled = previewing || !!error;
  input.setCustomValidity(error);
  return !error;
}
async function preview() {
  if (previewing || $('sendSize').disabled) return;
  const c = command(), dialog = $('previewDialog');
  text('previewSummary', '正在编码…');
  text('previewHex', '');
  dialog.showModal();
  previewDraft = c;
  previewing = $('sendSize').disabled = true;
  try {
    const result = await invoke('PreviewSend', c);
    if (!dialog.open || previewDraft !== c) return;
    const mode = c.mode === 'hex' ? 'HEX' : 'UTF-8';
    const check = c.crc ? ` · ${crcLabel(c.crc)} · 校验值 ${result.hex.slice(-5)}` : '';
    text('previewSummary', `${mode} · ${c.ending.toUpperCase()} · ${result.bytes} B${check} · 仅预览，未发送`);
    text('previewHex', result.hex);
    $('previewHex').scrollTop = 0;
  } catch (err) {
    if (dialog.open && previewDraft === c) text('previewSummary', String(err?.message || err));
  } finally {
    previewing = false;
    updateSize();
  }
}
// CRC belongs to the current draft and history entry, not a connection profile.
export function resetSendOptions() {
  if ($('crcDialog').open) $('crcDialog').close();
  crc = null;
  draft = null;
  index = history.length;
  updateSize();
}
export function sendStatus(live) {
  connected = live;
  $('sendButton').disabled = sending || !connected;
  $('sendButton').title = live ? '发送  Enter' : '连接设备后发送';
}
export function initSend() {
  $('history').disabled = true;
  click('sendSize', preview);
  click('crcButton', () => {
    $('crcEnabled').checked = !!crc;
    $('crcFields').disabled = !crc;
    $('crcStart').value = String(crc?.start ?? 0);
    $('crcEnd').value = String(crc?.end ?? '');
    $('crcOrder').value = crc?.order ?? 'little';
    $('crcDialog').showModal();
  });
  on('crcEnabled', 'change', () => { $('crcFields').disabled = !$('crcEnabled').checked; });
  on('crcForm', 'submit', (e) => {
    e.preventDefault();
    if (!$('crcDialog').open) return;
    const start = Number($('crcStart').value);
    const end = $('crcEnd').value === '' ? null : Number($('crcEnd').value);
    if ($('crcEnabled').checked && (start >= 65538 || (end !== null && (start >= end || end > 65538))))
      throw new Error('起点须小于终点，终点最多为 65538。');
    crc = $('crcEnabled').checked ? { start, end, order: $('crcOrder').value } : null;
    $('crcDialog').close();
    updateSize();
  });
  on('previewDialog', 'close', () => {
    if ($('previewDialog').open) return;
    previewDraft = null;
    text('previewHex', '');
  });
  on('sendMode', 'change', () => {
    $('ending').value = $('sendMode').value === 'hex' ? 'raw' : 'lf';
    updateSize();
  });
  on('ending', 'change', updateSize);
  on('sendText', 'input', () => {
    if (index === history.length) draft = null;
    updateSize();
  });
  on('sendForm', 'submit', async (e) => {
    e.preventDefault();
    if (sending || !connected) return;
    if (!updateSize()) return;
    clearNotice();
    const c = command();
    sending = true;
    sendStatus(connected);
    try {
      await invoke('Send', c);
      const last = history.at(-1);
      if (!same(last, c)) {
        history.push(c);
        if (history.length > 100) history.shift();
      }
      $('history').disabled = false;
      index = history.length;
      draft = null;
      if (same(command(), c)) input.value = '';
      updateSize();
      input.focus();
    } finally {
      sending = false;
      sendStatus(connected);
    }
  });
  on('sendText', 'keydown', (e) => {
    if (e.isComposing || !history.length || !['ArrowUp', 'ArrowDown'].includes(e.key)) return;
    e.preventDefault();
    if (index === history.length) draft = command();
    index = Math.max(0, Math.min(history.length, index + (e.key === 'ArrowUp' ? -1 : 1)));
    fill(history[index] || draft);
  });
  click('history', () => {
    $('historyList').replaceChildren(
      ...[...history].reverse().map((item, i) => {
        const entry = element('button');
        entry.append(
          element('code', item.data || '空行'),
          element('span', `${item.mode === 'hex' ? 'HEX' : '文本'} · ${item.ending.toUpperCase()}${item.crc ? ' · ' + crcLabel(item.crc) : ''}`, 'muted')
        );
        entry.onclick = () => {
          if (index === history.length) draft = command();
          index = history.length - i - 1;
          $('historyDialog').close();
          fill(item);
        };
        return entry;
      })
    );
    $('historyDialog').showModal();
  });
  updateSize();
}
