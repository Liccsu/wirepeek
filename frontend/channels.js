import { initTimeline } from './timeline.js';
import { $, bytes, call, click, element, on, press, report, text } from './ui.js';

export function initChannels() {
  const dialog = $('channelDialog');
  let tabs = [], selected = 0, epoch = 0, busy = false, hex = false, timer, polling = false;
  const showTimeline = initTimeline();
  let armed = null;
  const frames = new Map();

  const input = $('extraInput'), mode = $('extraMode'), ending = $('extraEnding');
  let connection = 0, preview, revision = 0;

  function invalidate() {
    revision++;
    preview = null;
    text('extraBytes', '');
    controls();
  }

  function target(link) {
    if (connection === link) return;
    connection = link;
    discardDraft();
  }

  function discardDraft() {
    input.value = '';
    invalidate();
  }

  // Allow one extra Unicode scalar so native maxlength truncation cannot
  // turn an oversized paste into a valid command or a different port.
  const addressField = $('channelAddress');
  const commandLimit = 1024, addressLimit = 260;

  function withinLimit(field, limit, label) {
    const warning = label + '超过 ' + limit + ' 个 UTF-16 代码单元，已清空，请重新输入。';
    if (field.value.length > limit) {
      field.value = '';
      text('channelActionError', warning);
      return false;
    }
    if ($('channelActionError').textContent === warning) text('channelActionError', '');
    return true;
  }

  function guardField(id, limit, label, changed) {
    const field = $(id);
    field.maxLength = limit + 2;
    const warning = label + '含换行，已清空。请使用单行内容。';
    function rejectLines(e, data) {
      if (!/[\r\n]/.test(data ?? '')) return;
      e.preventDefault();
      field.value = '';
      changed();
      text('channelActionError', warning);
    }
    on(id, 'paste', e => rejectLines(e, e.clipboardData?.getData('text/plain')));
    on(id, 'beforeinput', e => rejectLines(e, e.data));
    on(id, 'input', () => {
      if ($('channelActionError').textContent === warning) text('channelActionError', '');
      withinLimit(field, limit, label);
      changed();
    });
  }
  guardField('extraInput', commandLimit, '发送内容', invalidate);
  guardField('channelAddress', addressLimit, '地址', controls);
  on('extraMode', 'change', invalidate);
  on('extraEnding', 'change', invalidate);
  // Toggle events may be delayed or coalesced. Revoke the draft before
  // the summary's default action collapses the sender, including via keyboard.
  const sender = $('extraTX');
  click('extraTXSummary', () => { if (sender.open) discardDraft(); });
  on('extraTX', 'toggle', () => { if (!sender.open) discardDraft(); });

  function current(draft) {
    return dialog.open && sender.open && draft && draft.id === selected && draft.link === connection &&
      draft.revision === revision && draft.value === input.value &&
      draft.mode === mode.value && draft.ending === ending.value;
  }

  click('extraPreview', () => change(async () => {
    invalidate();
    const ch = tabs.find(ch => ch.id === selected);
    if (!dialog.open || !sender.open || !ch || !connection || !input.value) return;
    if (!withinLimit(input, commandLimit, '发送内容')) return;
    const draft = { id:selected, link:connection, revision, value:input.value, mode:mode.value, ending:ending.value };
    const r = await call('PreviewSend', draft.value, draft.mode, draft.ending);
    if (!current(draft) || !r.bytes) return;
    draft.label = '#' + ch.id + ' · ' + ch.kind.toUpperCase() + ' · ' + ch.address + ' · ' + r.bytes + ' B';
    text('extraBytes', draft.label + '\n' + r.hex);
    $('extraBytes').scrollTop = 0;
    preview = draft;
  }));

  click('extraSend', () => change(async () => {
    const draft = preview;
    if (!current(draft)) return invalidate();
    invalidate(); // Consume even on failure. Never replay an uncertain write.
    const sending = revision;
    await call('SendChannel', draft.id, draft.link, draft.value, draft.mode, draft.ending);
    if (dialog.open && sender.open && sending === revision && selected === draft.id && draft.link === connection) {
      input.value = '';
      text('extraBytes', '已发送 · ' + draft.label);
    }
  }));

  function render(prefix) {
    const f = frames.get(prefix), log = $(prefix + 'Log');
    if (!f) {
      log.textContent = '';
      text(prefix + 'Counts', '');
      return;
    }
    const stats = f.stats;
    text(prefix + 'Counts', 'RX ' + bytes(stats.rx) + ' · 丢弃 ' + stats.droppedBytes + ' B · 淘汰 ' + stats.evicted + ' 行');
    const rows = (f.lines ?? []).map(l => {
      const marks = [l.session, l.gap && '缺失 ' + l.gap + ' B', l.trigger && '触发 #' + l.trigger].filter(Boolean);
      const line = [l.id, l.time, ...marks, hex ? l.hex : l.text].filter(Boolean).join('  ');
      return line + (l.continued ? ' ↪' : '');
    });
    if (f.partial || f.partialHex) rows.push('…  ' + (hex ? f.partialHex : f.partial));
    log.textContent = rows.join('\n');
    log.scrollTop = log.scrollHeight;
  }

  function update(prefix, pane) {
    const s = pane.status;
    text(prefix + 'Status', [s.state, s.endpoint, s.error].filter(Boolean).join(' · '));
    if (pane.frame) {
      frames.set(prefix, pane.frame);
      render(prefix);
    }
  }

  function arm(id) {
    if (armed || !tabs.length || !dialog.open) return;
    return change(async () => {
      invalidate();
      const request = epoch;
      const mark = await call('ChannelTriggerMark', id);
      if (dialog.open && request === epoch) armed = { id, next: mark + 1 };
    });
  }

  click('armMain', () => arm(0));
  click('armExtra', () => selected && arm(selected));
  click('cancelArm', () => {
    armed = null;
    controls();
  });

  // A frame is only a wake-up hint. Always ask for the exact next capture,
  // even if it has already aged out. Never silently substitute a later fault.
  async function observe() {
    if (!armed || busy) return;
    const { id, next } = armed;
    const frame = frames.get(id ? 'extra' : 'main');
    if (!frame?.captures?.some(c => c.id >= next)) return;
    armed = null;
    await change(async () => {
      const request = epoch;
      const snapshot = await call('TriggerTimeline', id, next);
      if (dialog.open && request === epoch) showTimeline(snapshot);
      else await call('ReleaseTimeline', snapshot.id);
    });
  }

  async function poll() {
    if (!dialog.open || polling) return;
    polling = true;
    const request = epoch;
    try {
      const r = await call('PollChannels', selected, frames.get('main')?.version ?? 0, frames.get('extra')?.version ?? 0);
      if (request !== epoch || !dialog.open || r.id !== selected) return;
      const peer = r.secondary;
      target(selected && peer?.status.state === 'CONNECTED' ? peer.connectionId || 0 : 0);
      text('channelError', '');
      update('main', r.primary);
      if (selected && r.secondary) update('extra', r.secondary);
      await observe();
    } catch (e) {
      if (request === epoch && dialog.open) {
        if (armed) text('channelActionError', '刷新失败，联合等待已取消，请重新选择触发通道');
        armed = null;
        target(0);
        controls();
        text('channelError', '分栏刷新失败 · ' + e.message);
      }
    } finally {
      polling = false;
      if (dialog.open) {
        if (request !== epoch) poll();
        else timer = setTimeout(poll, 250);
      }
    }
  }

  function controls() {
    const locked = busy || !!armed;
    $('armMain').disabled = locked || !tabs.length;
    $('armExtra').disabled = locked || !selected;
    $('cancelArm').hidden = !armed;
    text('armExtra', selected ? '附加 #' + selected + ' 触发' : '附加通道触发');
    text('armState', armed ? '等待' + (armed.id ? '附加 #' + armed.id : '主通道') + ' 的快照 #' + armed.next + '，收起将取消'
      : '选一路，出现下一次故障快照时冻结各路最新记录');
    input.disabled = mode.disabled = ending.disabled = locked || !connection;
    $('extraPreview').disabled = input.disabled || !input.value;
    $('extraSend').disabled = locked || !current(preview);
    $('openChannels').disabled = locked;
    $('openTimeline').disabled = locked;
    $('freezeChannels').disabled = locked || !tabs.length;
    $('addChannel').disabled = locked || tabs.length >= 3 || !addressField.value?.trim();
    $('removeChannel').disabled = locked || !selected;
    for (const id of ['channelAddress', 'channelKind', 'channelEncoding']) $(id).disabled = locked;
    text('channelCount', tabs.length);
  }

  function select(id) {
    target(0);
    selected = id;
    epoch++;
    clearTimeout(timer);
    frames.delete('extra');
    render('extra');
    text('extraStatus', id ? '正在读取…' : tabs.length ? '选择一个附加通道' : '添加附加通道后在此显示');
    text('extraName', id ? '附加 #' + id : '附加通道');
    $('channelTabs').replaceChildren(...tabs.map(ch => {
      const label = '#' + ch.id + '  ' + ch.kind.toUpperCase() + ' · ' + ch.address;
      const button = element('button', label);
      button.title = label + ' · ' + (ch.encoding || 'utf-8');
      button.setAttribute('aria-pressed', ch.id === selected);
      button.onclick = () => { if (!busy && !armed && selected !== ch.id) select(ch.id); };
      return button;
    }));
    controls();
    poll();
  }

  async function change(fn) {
    if (busy) return;
    busy = true;
    controls();
    text('channelActionError', '');
    try { await fn(); }
    catch (e) {
      if (dialog.open) text('channelActionError', e.message || String(e));
      else report(e);
    }
    finally { busy = false; controls(); }
  }

  click('openChannels', () => change(async () => {
    tabs = await call('ChannelList') ?? [];
    dialog.showModal();
    select(tabs.some(t => t.id === selected) ? selected : tabs[0]?.id ?? 0);
  }));
  click('addChannel', () => change(async () => {
    if (!dialog.open || tabs.length >= 3) return;
    if (!withinLimit(addressField, addressLimit, '地址')) return;
    const address = addressField.value.trim(), kind = $('channelKind').value, encoding = $('channelEncoding').value;
    if (!address) throw Error('请输入主机和端口');
    const id = await call('AddChannel', kind, address, encoding);
    tabs.push({ id, kind, address, encoding });
    $('channelAddress').value = '';
    if (dialog.open) select(id);
  }));
  click('removeChannel', () => change(async () => {
    if (!dialog.open || !selected) return;
    const id = selected;
    await call('RemoveChannel', id);
    tabs = tabs.filter(t => t.id !== id);
    if (dialog.open) select(0); // A repeated click must not remove another channel.
  }));
  click('openTimeline', () => change(async () => {
    if (!dialog.open || armed) return;
    invalidate();
    const request = epoch;
    const file = await call('OpenTimeline');
    if (file && dialog.open && request === epoch) showTimeline(file, true);
  }));
  click('freezeChannels', () => change(async () => {
    if (!dialog.open || !tabs.length) return;
    invalidate();
    const request = epoch;
    const snapshot = await call('ChannelTimeline');
    if (dialog.open && request === epoch) showTimeline(snapshot);
    else if (snapshot.id) await call('ReleaseTimeline', snapshot.id);
  }));
  click('channelHex', () => {
    hex = !hex;
    press('channelHex', hex);
    render('main');
    render('extra');
  });
  on('channelDialog', 'close', () => {
    if (dialog.open) return;
    armed = null;
    epoch++;
    clearTimeout(timer);
    target(0);
    controls();
    $('extraTX').open = false;
    frames.clear();
    for (const prefix of ['main', 'extra']) {
      render(prefix);
      text(prefix + 'Status', '');
    }
    text('channelError', '');
  });
}
