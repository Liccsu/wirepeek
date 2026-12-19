import { $, click, on, press, text } from './ui.js';

// Keep the server's ordering and timestamp precision. Parsing with Date would
// truncate sub-millisecond differences and give untimed rows a fake position.
export function initTimeline() {
  let snapshot, hex = false;

  function render() {
    if (!snapshot) return;
    const { tabs, sample } = snapshot;
    const labels = ['主通道', ...tabs.map(t => '#' + t.id)];
    const lanes = sample.Channels, rows = [];
    function line(i, j) {
      const c = lanes[i], l = c.Lines[j], at = c.Received[j];
      return [labels[i], '行 ' + l.id, at.startsWith('0001-01-01T') ? '未知' : at,
        l.session, l.gap && '缺失 ' + l.gap + ' B', l.trigger && '触发 #' + l.trigger,
        hex ? l.hex : l.text, l.continued && '↪'].filter(Boolean).join('  ');
    }

    const ordered = lanes.map(() => new Set());
    for (const { Channel:i, Row:j } of sample.Order ?? []) {
      ordered[i].add(j);
      rows.push(line(i, j));
    }
    if (!rows.length) rows.push('暂无可按主机时间排列的记录');
    const stats = lanes.map((c, i) => {
      const t = tabs[i - 1], name = t ? labels[i] + ' ' + t.kind.toUpperCase() + ' ' + t.address : labels[i];
      const lines = c.Lines ?? [];
      if (ordered[i].size < lines.length) {
        rows.push('', '未排序 · ' + (c.ClockRegression ? '主机时钟回拨' : '主机时间未知') + ' · ' + labels[i]);
        lines.forEach((_, j) => { if (!ordered[i].has(j)) rows.push(line(i, j)); });
      }
      return [name, lines.length + ' 行', '省略 ' + c.Omitted, '淘汰 ' + c.Evicted,
        '待归属 ' + c.PendingGap + ' B', '累计丢弃 ' + c.DroppedBytes + ' B'].join(' · ');
    });
    text('timelineStats', stats.join('\n'));
    text('timelineRows', rows.join('\n'));
  }

  click('timelineHex', () => {
    hex = !hex;
    press('timelineHex', hex);
    render();
  });
  on('timelineDialog', 'close', () => {
    snapshot = null;
    text('timelineRows', '');
    text('timelineStats', '');
  });

  return result => {
    snapshot = result;
    render();
    $('timelineDialog').showModal();
    $('timelineRows').scrollTop = $('timelineStats').scrollTop = 0;
  };
}
