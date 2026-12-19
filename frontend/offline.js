import { $, call, click, element, on, press, text } from './ui.js';
import { capturePage } from './capture-page.js';

// Metadata is supplied by the file. Keep it on one line, with a visible
// truncation marker. Never trim the actual log text or the raw bytes.
function label(value) {
  if (!value) return '';
  const clipped = value.slice(0, 160).replace(/[\p{Cc}\p{Cf}\p{Zl}\p{Zp}]/gu, '·');
  return value.length > 160 ? clipped + '…（已截断）' : clipped;
}

// Keep imported evidence entirely separate from live capture IDs and actions.
export function initOffline() {
  const dialog = $('offlineDialog');
  const list = $('offlineRows');
  let file, page, hex;

  function render(center) {
    if (!file) return;
    const { lines, older, newer } = capturePage(file, page);
    $('offlinePrev').disabled = !older;
    $('offlineNext').disabled = !newer;
    press('offlineHex', hex);
    text('offlineRange', `第 ${lines[0].id}–${lines.at(-1).id} 行`);
    let trigger;
    list.replaceChildren(...lines.map(line => {
      const marks = [label(line.time), label(line.session), line.gap && `缺失 ${line.gap} B`, line.continued && '续段'].filter(Boolean);
      const prefix = [line.id, ...marks].join(' · ');
      const row = element('div', `${prefix}  ${hex ? line.hex : line.text}`);
      row.dataset.line = String(line.id);
      if (line.id === file.triggerId) {
        trigger = row;
        row.classList.add('trigger');
      }
      return row;
    }));
    list.scrollTop = 0;
    if (center) trigger?.scrollIntoView?.({block: 'center'});
  }

  click('openSnapshot', async () => {
    const open = $('openSnapshot');
    if (open.disabled || dialog.open) return;
    open.disabled = true;
    try {
      const c = await call('OpenSnapshot');
      if (!c) return;
      file = c;
      page = 0;
      hex = false;
      const state = c.complete ? '采集已结束' : c.reason ? `截断（${label(c.reason)}）` : '导出时仍在采集';
      const when = c.triggeredAt ? `主机接收 ${label(c.triggeredAt)}` : '主机接收时间未知';
      const context = [`#${c.id} ${label(c.rule)}`, state, label(c.beforeReason), when, c.metadata?.receive_encoding || 'utf-8',
        c.metadata?.imported_at && `原日志导入 ${label(c.metadata.imported_at)}`, `共 ${c.lines.length} 行`];
      text('offlineInfo', context.filter(Boolean).join(' · '));
      const hints = (c.registerHints || []).map(h => {
        const flags = h.cortexM4 ? [...h.cortexM4.flags, h.cortexM4.unknownBits].filter(Boolean).join(' | ') || '已知标志位均为 0' : '';
        return `第 ${h.lineId} 行 ${h.name}=${h.value}${flags ? '（Cortex-M4 ' + flags + '）' : ''}`;
      });
      if (c.moreRegisters) hints.push('更多寄存器未列出');
      text('offlineHints', hints.join('\n'));
      $('offlineHints').hidden = !hints.length;
      text('offlineTrigger', `触发行 ${c.triggerId}`);
      dialog.showModal();
      render(true);
    } finally {
      open.disabled = false;
    }
  });
  click('offlinePrev', () => { page--; render(false); });
  click('offlineNext', () => { page++; render(false); });
  click('offlineTrigger', () => { page = 0; render(true); });
  click('offlineHex', () => { hex = !hex; render(page === 0); });
  on('offlineDialog', 'close', () => {
    file = undefined;
    list.replaceChildren();
    for (const id of ['offlineInfo', 'offlineHints', 'offlineRange', 'offlineTrigger']) text(id, '');
  });
}
