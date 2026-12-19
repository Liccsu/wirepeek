import { openPlot } from './plot.js';
import { $, call, click, element, on, press, text } from './ui.js';
import { clockDetails, label } from './clocks.js';
import { capturePage } from './capture-page.js';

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
      const context = [`#${c.id} ${label(c.rule)}`, state, label(c.beforeReason), clockDetails(c),
        c.metadata?.receive_encoding || 'utf-8', `共 ${c.lines.length} 行`];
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
  click('offlinePlot', () => {
    if (!file) return;
    const pageRows = capturePage(file,page).lines;
    const index = file.lines.indexOf(pageRows[0]);
    const partialStart = index > 0 ? file.lines[index - 1].continued :
      file.metadata?.trigger_prefix_missing === 'true' || pageRows[0]?.id > 1;
    const lines = pageRows.map(l => l.id === file.triggerId ? { ...l, trigger:file.id } : l);
    const live = ['serial','tcp-client','tcp-server','rtt'].includes(file.metadata?.transport) && !file.metadata?.imported_at;
    const triggerClock = live ? label(file.triggeredAt) : '';
    openPlot([{ name:'离线快照 #' + file.id, lines, partialStart, triggerClock, triggerId:file.triggerId }], line => {
      const row = list.querySelector(`[data-line="${line.id}"]`);
      if (!dialog.open || !row) throw Error('离线页面已变化');
      return () => {
        list.querySelector('[aria-current]')?.removeAttribute('aria-current');
        row.setAttribute('aria-current', 'true');
        row.scrollIntoView?.({block:'center'});
      };
    });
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
