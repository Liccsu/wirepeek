import { $, call, clearNotice, click, element, on, text } from './ui.js';

const input = $('sendText');
const history = [];
let index = 0,
  draft = null,
  sending = false,
  previewing = false,
  previewDraft = null,
  connected = false;
function command() {
  return { data: input.value, mode: $('sendMode').value, ending: $('ending').value };
}
function fill(c) {
  input.value = c.data;
  $('sendMode').value = c.mode;
  $('ending').value = c.ending;
  updateSize();
  input.focus();
  input.setSelectionRange(input.value.length, input.value.length);
}
function updateSize() {
  const c = command();
  if (previewDraft && (c.data !== previewDraft.data || c.mode !== previewDraft.mode ||
      c.ending !== previewDraft.ending)) {
    previewDraft = null;
    text('previewHex', '');
    text('previewSummary', '内容或格式已变化，请重新预览。');
  }
  const binary = c.mode === 'hex';
  const bytes = new TextEncoder().encode(c.data).length;
  // Go unicode.IsSpace includes NEL and excludes the byte order mark.
  const raw = binary ? c.data.replace(/\p{White_Space}/gu, '') : '';
  const length = (binary ? raw.length / 2 : bytes) + { raw: 0, lf: 1, crlf: 2 }[c.ending];
  const error = bytes > 65536 ? '超过 64 KiB'
    : binary && !/^(?:[a-f0-9]{2})*$/i.test(raw) ? 'HEX 格式错误'
      : !length ? '内容为空' : '';
  input.placeholder = binary ? '00 FF 41' : '发送内容';
  text('sendSize', error || `${length} B`);
  $('sendSize').disabled = previewing || !!error;
  input.setCustomValidity(error);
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
    const result = await call('PreviewSend', c.data, c.mode, c.ending);
    if (!dialog.open || previewDraft !== c) return;
    const mode = c.mode === 'hex' ? 'HEX' : 'UTF-8';
    text('previewSummary', `${mode} · ${c.ending.toUpperCase()} · ${result.bytes} B · 仅预览，未发送`);
    text('previewHex', result.hex);
    $('previewHex').scrollTop = 0;
  } catch (err) {
    if (dialog.open && previewDraft === c) text('previewSummary', String(err?.message || err));
  } finally {
    previewing = false;
    updateSize();
  }
}
export function sendStatus(live) {
  connected = live;
  $('sendButton').disabled = sending || !connected;
  $('sendButton').title = live ? '发送  Enter' : '连接设备后发送';
}
export function initSend() {
  $('history').disabled = true;
  click('sendSize', preview);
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
    clearNotice();
    const c = command();
    sending = true;
    sendStatus(connected);
    try {
      await call('Send', c.data, c.mode, c.ending);
      const last = history.at(-1);
      if (!last || c.data !== last.data || c.mode !== last.mode || c.ending !== last.ending) {
        history.push(c);
        if (history.length > 100) history.shift();
      }
      $('history').disabled = false;
      index = history.length;
      draft = null;
      if (input.value === c.data) input.value = '';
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
          element('span', `${item.mode === 'hex' ? 'HEX' : '文本'} · ${item.ending.toUpperCase()}`, 'muted')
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
