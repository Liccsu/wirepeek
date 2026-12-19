import { $, bytes, call, click, on, text } from './ui.js';

export function initRawSearch() {
  const dialog = $('rawDialog'), bar = $('rawProgress');
  let active, sequence = 0;
  function clear() {
    text('rawStatus', '');
    text('rawHits', '');
    bar.hidden = true;
  }
  function busy(value) {
    for (const id of ['rawQuery', 'rawMode', 'rawStart', 'openRaw']) $(id).disabled = value;
    $('rawCancel').hidden = !value;
    $('rawCancel').disabled = false;
  }
  // MyGo associates the signal with this exact IPC call, including
  // cancellation that arrives before the Go handler starts.
  function cancel() {
    active?.controller.abort();
  }
  function poll(job) {
    job.timer = setTimeout(async () => {
      if (active !== job || job.controller.signal.aborted) return;
      try {
        const { done, size } = await call('RawSearchProgress', job.token);
        if (active !== job || job.controller.signal.aborted || !dialog.open) return;
        if (size > 0) {
          bar.hidden = false;
          bar.value = done / size;
          text('rawStatus', done === size ? '正在核验文件…' : '已扫描 ' + bytes(done) + ' / ' + bytes(size));
        }
      } catch { /* A missed poll does not invalidate the scan. */ }
      if (active === job && !job.controller.signal.aborted) poll(job);
    }, 150);
  }
  click('openRaw', () => dialog.showModal());
  on('rawQuery', 'input', clear);
  on('rawMode', 'change', clear);
  click('rawCancel', cancel);
  on('rawDialog', 'close', () => {
    clear();
    $('rawQuery').value = '';
    return cancel();
  });
  on('rawForm', 'submit', async e => {
    e.preventDefault();
    if (active || !dialog.open) return;
    const job = active = { controller: new AbortController(), token: Date.now() + '-' + ++sequence };
    clear();
    busy(true);
    text('rawStatus', '等待选择文件或读取日志…');
    poll(job);
    try {
      const r = await window.mygo.callWith('Terminal.SearchRaw',
        [job.token, $('rawQuery').value, $('rawMode').value], { signal: job.controller.signal });
      if (!dialog.open || job.controller.signal.aborted) return;
      if (!r) return text('rawStatus', '未选择文件');
      const hits = r.offsets ?? [];
      const info = r.indexed ? '分界索引已核验' : '无索引，按连续字节搜索';
      const shown = hits.length < r.count ? '，仅列出前 ' + hits.length + ' 处' : '';
      const label = r.name.replace(/[\p{Cc}\p{Cf}]/gu, '�');
      text('rawStatus', label + ' · ' + bytes(r.size) + ' · ' + info + ' · 命中 ' + r.count + ' 处' + shown);
      if (hits.length) text('rawHits', '字节偏移（从 0 开始）\n' + hits.join('  ·  '));
    } catch (err) {
      if (dialog.open) text('rawStatus', err.message || String(err));
    } finally {
      clearTimeout(job.timer);
      active = null;
      bar.hidden = true;
      busy(false);
      if (job.controller.signal.aborted && dialog.open) text('rawStatus', '已取消');
    }
  });
}
