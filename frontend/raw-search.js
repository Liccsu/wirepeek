import { $, bindSingleLineDraft, bytes, call, click, on, text } from './ui.js';

export function initRawSearch() {
  const dialog = $('rawDialog'), bar = $('rawProgress');
  let active, sequence = 0;
  const field = $('rawQuery');
  const draft = bindSingleLineDraft('rawQuery', '查询内容', edited, () => dialog.open);
  function validation() {
    const error = draft.check();
    if (error === null) return '请先完成输入。';
    if (error) return error;
    const value = field.value;
    if (!value) return '请输入查询内容。';
    // SearchRaw limits the source string in UTF-8 before encoding the needle.
    // The input reserves two extra UTF-16 units to expose native clipping.
    if (value.length > 1536 || new TextEncoder().encode(value).length > 1536)
      return '查询原文最多 1536 个 UTF-8 字节。';
    if (/[\ud800-\udfff]/u.test(value)) return '查询内容含不完整字符，请重新输入。';
    return '';
  }
  function edited() {
    if (active && !active.obsolete) {
      // A matching IME input can follow compositionend after submission.
      if (sameDraft(active)) return;
      active.obsolete = true;
      cancel();
    }
    clear();
    if (field.value || draft.check()) text('rawStatus', validation());
  }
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
  function sameDraft(job) {
    return dialog.open && draft.check() === '' && field.value === job.query && $('rawMode').value === job.mode;
  }
  function matches(job) {
    if (active !== job || job.obsolete || !dialog.open) return false;
    if (sameDraft(job)) return true;
    edited();
    return false;
  }
  function current(job) {
    return matches(job) && !job.controller.signal.aborted;
  }
  function poll(job) {
    job.timer = setTimeout(async () => {
      if (!current(job)) return;
      try {
        const { done, size } = await call('RawSearchProgress', job.token);
        if (!current(job)) return;
        if (size > 0) {
          bar.hidden = false;
          bar.value = done / size;
          text('rawStatus', done === size ? '正在核验文件…' : '已扫描 ' + bytes(done) + ' / ' + bytes(size));
        }
      } catch { /* A missed poll does not invalidate the scan. */ }
      if (current(job)) poll(job);
    }, 150);
  }
  click('openRaw', () => dialog.showModal());
  on('rawMode', 'change', edited);
  click('rawCancel', cancel);
  on('rawDialog', 'close', () => {
    draft.clear();
    edited();
  });
  on('rawForm', 'submit', async e => {
    e.preventDefault();
    if (active || !dialog.open) return;
    const error = validation();
    if (error) {
      clear();
      return text('rawStatus', error);
    }
    const job = active = {
      controller: new AbortController(), token: Date.now() + '-' + ++sequence,
      query: field.value, mode: $('rawMode').value,
    };
    clear();
    busy(true);
    text('rawStatus', '等待选择文件或读取日志…');
    poll(job);
    try {
      const r = await window.mygo.callWith('Terminal.SearchRaw',
        [job.token, job.query, job.mode], { signal: job.controller.signal });
      if (!current(job)) return;
      if (!r) return text('rawStatus', '未选择文件');
      const hits = r.offsets ?? [];
      const info = r.indexed ? '分界索引已核验' : '无索引，按连续字节搜索';
      const shown = hits.length < r.count ? '，仅列出前 ' + hits.length + ' 处' : '';
      const label = r.name.replace(/[\p{Cc}\p{Cf}]/gu, '�');
      text('rawStatus', label + ' · ' + bytes(r.size) + ' · ' + info + ' · 命中 ' + r.count + ' 处' + shown);
      if (hits.length) {
        const hex = value => value.match(/../g)?.join(' ') || '—';
        const rows = hits.map((offset, i) => {
          const c = r.contexts?.[i];
          return c ? offset + '  ·  ' + hex(c.before) + '  [命中]  ' + hex(c.after) : String(offset);
        });
        text('rawHits', '字节偏移（从 0 开始） · 前后各至多 16 字节 HEX\n' + rows.join('\n'));
      }
    } catch (err) {
      if (current(job)) text('rawStatus', err.message || String(err));
    } finally {
      clearTimeout(job.timer);
      if (job.controller.signal.aborted && matches(job)) text('rawStatus', '已取消');
      active = null;
      bar.hidden = true;
      busy(false);
    }
  });
}
