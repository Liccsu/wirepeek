import { channelLabel } from './channel-serial.js';
import { label } from './clocks.js';
import { openPlot } from './plot.js';
import { $, call, click, on, press, text } from './ui.js';

// Keep the server's ordering and timestamp precision. Parsing with Date would
// truncate sub-millisecond differences and give untimed rows a fake position.
export function initTimeline() {
  let snapshot, hex = false;

  function render(anchor) {
    if (!snapshot) return;
    const { tabs, sample } = snapshot;
    const labels = ['主通道', ...tabs.map(t => '#' + t.id)];
    const lanes = sample.Channels, rows = [];
    let selected = -1;
    function line(i, j) {
      if (anchor?.channel === i && lanes[i].Lines[j].id === anchor.id) selected = rows.length;
      const c = lanes[i], l = c.Lines[j], at = c.Received[j];
      return [labels[i], '行 ' + l.id, at.startsWith('0001-01-01T') ? '未知' : at,
        label(l.session), l.gap && '缺失 ' + l.gap + ' B', l.trigger && '触发 #' + l.trigger,
        hex ? l.hex : l.text, l.continued && '↪'].filter(Boolean).join('  ');
    }

    const tr = snapshot.trigger;
    if (tr) {
      const source = tr.channel ? '#' + tr.channel : '主通道';
      text('timelineTrigger', [source, label(tr.rule), '触发 #' + tr.line.trigger, '行 ' + tr.line.id,
        tr.at || '主机时间未知', tr.inTail ? '窗口内' : '窗口外', tr.line.gap && '缺失 ' + tr.line.gap + ' B',
        tr.prefixMissing && '前缀缺失',
        tr.previous && ('前一分片 行 ' + tr.previous.id + ' · ' + (hex ? tr.previous.hex : tr.previous.text) + ' ↪'),
        hex ? tr.line.hex : tr.line.text, tr.line.continued && '↪'].filter(Boolean).join(' · '));
    } else text('timelineTrigger', '');

    const ordered = lanes.map(() => new Set());
    for (const { Channel:i, Row:j } of sample.Order ?? []) {
      ordered[i].add(j);
      rows.push(line(i, j));
    }
    if (!rows.length) rows.push('暂无可按主机时间排列的记录');
    const relations = {
      empty: '无记录，未覆盖触发时刻',
      unknown: '时钟不足或回拨，取最近记录',
      earlier: '仅触发前，取末段，未覆盖触发时刻',
      later: '仅触发后，取首段，未覆盖触发时刻',
      boundary: '触发前后两行间有缺口或会话切换',
      between: '触发前后均有记录',
      equal: '与触发同刻有记录',
    };
    const stats = lanes.map((c, i) => {
      const t = tabs[i - 1], name = t ? labels[i] + ' ' + channelLabel(t) : labels[i];
      const lines = c.Lines ?? [];
      if (ordered[i].size < lines.length) {
        rows.push('', '未排序 · ' + (c.ClockRegression ? '主机时钟回拨' : c.Window?.Uncertain ? '无法按触发时刻关联' : '主机时间未知') + ' · ' + labels[i]);
        lines.forEach((_, j) => { if (!ordered[i].has(j)) rows.push(line(i, j)); });
      }
      const sampleWindow = c.Window;
      const coverage = sampleWindow ? [
        relations[sampleWindow.Relation],
        '前省略 ' + c.Omitted, '后省略 ' + sampleWindow.After,
      ] : ['省略 ' + c.Omitted];
      if (sampleWindow?.GapAfter) coverage.push('窗口后缺口 ' + sampleWindow.GapAfter + ' B');
      return [name, lines.length + ' 行', ...coverage, '淘汰 ' + c.Evicted,
        '待归属 ' + c.PendingGap + ' B', '累计丢弃 ' + c.DroppedBytes + ' B'].join(' · ');
    });
    text('timelineStats', stats.join('\n'));
    const log = $('timelineRows');
    if (selected < 0) {
      log.textContent = rows.join('\n');
    } else {
      const mark = document.createElement('mark');
      mark.textContent = rows[selected];
      log.replaceChildren(rows.slice(0, selected).join('\n') + (selected ? '\n' : ''), mark,
        (selected < rows.length - 1 ? '\n' : '') + rows.slice(selected + 1).join('\n'));
      mark.scrollIntoView?.({block:'center'});
    }
  }

  click('timelinePlot', () => {
    if (!snapshot) return;
    openPlot(snapshot.sample.Channels.map((c,i) => ({
      name: i ? '附加 #' + snapshot.tabs[i-1].id : '主通道',
      partialStart: c.Omitted > 0 || c.Evicted > 0 || c.Lines?.[0]?.id > 1,
      lines: c.Lines ?? [], clocks: c.Received, regression: c.ClockRegression,
    })), (line, channel) => {
      if (!$('timelineDialog').open || !snapshot) throw Error('时间线已关闭');
      return () => render({channel, id:line.id});
    });
  });
  click('timelineHex', () => {
    hex = !hex;
    press('timelineHex', hex);
    render();
  });
  click('timelineExport', async () => {
    const file = snapshot, button = $('timelineExport');
    if (!file?.id || button.disabled || !$('timelineDialog').open) return;
    button.disabled = true;
    text('timelineMessage', '正在选择保存位置…');
    try {
      const path = await call('ExportTimeline', file.id);
      if (file === snapshot) text('timelineMessage', path ? '联合记录已保存' : '已取消导出');
    } catch (e) {
      if (file === snapshot) text('timelineMessage', '导出失败 · ' + e.message);
    } finally {
      if (file === snapshot) button.disabled = false;
    }
  });

  on('timelineDialog', 'close', async () => {
    if ($('timelineDialog').open) return; // Delayed close from a previous snapshot.
    const file = snapshot;
    text('timelineMessage', '');
    snapshot = null;
    text('timelineRows', '');
    text('timelineStats', '');
    text('timelineTrigger', '');
    if (file?.id) await call('ReleaseTimeline', file.id);
  });

  return (result, offline = false) => {
    snapshot = offline ? { ...result, id: 0 } : result;
    text('timelineHeading', offline ? '离线联合记录' : '多通道时间线');
    text('timelineSource', offline ? '只读查看。地址与时间来自文件，未核验来源，不会按文件地址连接。' : '各路依次取样，接收仍在继续。');
    $('timelineExport').hidden = offline;
    $('timelineExport').disabled = !snapshot.id;
    text('timelineMessage', '');
    render();
    $('timelineDialog').showModal();
    $('timelineRows').scrollTop = $('timelineStats').scrollTop = 0;
  };
}
