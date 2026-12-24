import { bindChannelSerial, channelLabel } from './channel-serial.js';
import { pasteBlock } from './text-block.js';
import { initTimeline } from './timeline.js';
import { $, bytes, call, click, element, on, press, report, text } from './ui.js';

export function initChannels() {
  const dialog = $('channelDialog');
  let tabs = [], selected = 0, epoch = 0, busy = false, hex = false, timer, polling = false;
  const showTimeline = initTimeline();
  let armed = null;
  let recording, picker, recordRevision = 0;
  // Keep only a phase per tab, never a path or error across selections.
  // Removal is blocked while listed, so there are at most three entries.
  const stopping = new Map();
  const removing = new Set();
  const uncertain = new Set();
  let firstOpen = true;
  const full = () => new Set([...tabs.map(ch => ch.id), ...removing, ...uncertain]).size >= 3;

  function describeRecording(id, r) {
    const state = r.active ? '录制中' : !r.finished ? '收尾中' : r.error || r.dropped ? '录制异常' : '已停止';
    const safe = value => value.replace(/[\p{Cc}\p{Cf}]/gu, '�');
    return ['#' + id, state, safe(r.path), r.bytes + ' B', '丢失 ' + r.dropped + ' B',
      r.index ? '索引 ' + safe(r.index) : '无索引', r.error && safe(r.error)].filter(Boolean).join(' · ');
  }

  function labelTab(button, ch, state) {
    const mark = {active:'录制中', draining:'收尾中', error:'录制异常'}[state];
    const label = '#' + ch.id + (mark ? ' · ' + mark : '') + '  ' + channelLabel(ch);
    if (button.textContent !== label) {
      button.textContent = label;
      button.title = label + ' · ' + (ch.encoding || 'utf-8');
    }
    button.classList.toggle('record-error', state === 'error');
  }

  function showRecording(r) {
    recording = r?.id ? r : null;
    // A write failure can also initiate drainage without a stop IPC.
    if (recording && stopping.get(selected) !== 'pending') {
      if (recording.active || recording.finished) stopping.delete(selected);
      else stopping.set(selected, 'refresh');
    }
    text('extraRecording', recording ? describeRecording(selected, r) : '');
    $('extraRecording').classList.toggle('record-error', !!(r?.error || r?.dropped));
  }

  click('startExtraRecord', () => change(async () => {
    if (!dialog.open || armed || !selected || !connection || stopping.has(selected) || (recording && !recording.finished)) return;
    const request = epoch;
    invalidate();
    picker = new AbortController();
    try {
      const r = await window.mygo.callWith('Terminal.RecordChannel',
        [selected, connection, recording?.id ?? 0], { signal: picker.signal });
      // Polling can already have observed a write failure for this ID.
      if (request === epoch && dialog.open && r?.id && r.id > (recording?.id ?? 0)) {
        recordRevision++;
        showRecording(r);
      }
    } catch (error) {
      if (!picker.signal.aborted) throw error;
    } finally {
      picker = null;
    }
  }, 'extraRecordingError'));

  click('stopExtraRecord', async () => {
    if (busy || armed || !dialog.open || !selected || stopping.has(selected) || !recording?.active) return;
    const id = selected, generation = recording.id;
    stopping.set(id, 'pending');
    text('extraRecordingError', '');
    invalidate();
    // A different tab may have been selected, or the dialog closed and
    // reopened. Bind the receipt to the writer, never to the active pane.
    const currentWriter = () => dialog.open && id === selected && (!recording || recording.id === generation);
    try {
      const r = await call('StopChannelRecording', id, generation);
      if (r?.id !== generation || !r.finished) throw Error('停止录制结果未知，请重新查看该通道');
      stopping.delete(id);
      if (currentWriter()) {
        recordRevision++;
        showRecording(r);
      }
    } catch (error) {
      // IPC failure doesn't mean the writer stopped. Ignore polls issued
      // before this failure, and wait for fresh status even after reopening.
      stopping.set(id, 'refresh');
      if (currentWriter()) {
        recordRevision++;
        text('extraRecordingError', error?.message || String(error));
      } else report(Error('附加 #' + id + ' 停止录制结果未知，请重新查看该通道'));
    } finally {
      controls();
    }
  });

  const frames = new Map();

  const input = $('extraInput'), mode = $('extraMode'), ending = $('extraEnding'), sender = $('extraTX');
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
    command.clear();
    invalidate();
  }

  // Allow one extra Unicode scalar so native maxlength truncation cannot
  // turn an oversized paste into a valid command or a different port.
  const addressField = $('channelAddress');
  const commandLimit = 1024, addressLimit = 260;

  function guardField(id, limit, label, changed) {
    const field = $(id);
    field.maxLength = limit + 2;
    const textBlock = () => field === input && mode.value !== 'hex';
    const multiline = label + (field === input ? '的换行无法确认，请重新粘贴。' : '含换行，已清空。请使用单行内容。');
    const tooLong = label + '超过 ' + limit + ' 个 UTF-16 代码单元，已清空，请重新输入。';
    const obsolete = label + '已变化，请重新输入。';
    // Track the gap between native events as well as the last complete value.
    let pending = '', warning = '', composition, committed, accepted = '';
    const available = () => dialog.open && !field.disabled && (field !== input || sender.open);
    const unfinished = () => !!pending || !!composition || (committed !== undefined && committed !== accepted);
    function clear() {
      // Do not retain command text across connections or a collapsed sender.
      pending = unfinished() ? 'retired' : '';
      if (pending || committed !== undefined) warning = obsolete;
      composition = committed = undefined;
      accepted = field.value = '';
    }
    function reject(message) {
      warning = message;
      composition = committed = undefined;
      accepted = field.value = '';
      text('channelActionError', message);
      changed();
    }
    function accept() {
      if (field.value.length > limit) return reject(tooLong);
      if (!textBlock() && /[\r\n]/.test(field.value)) return reject(multiline);
      warning = '';
      accepted = field.value;
      if ([multiline, tooLong, obsolete].includes($('channelActionError').textContent)) text('channelActionError', '');
      changed();
    }
    function issue(e) {
      const values = [e?.clipboardData?.getData('text/plain'), e?.dataTransfer?.getData('text/plain'), e?.data];
      if (values.some(value => /[\r\n]/.test(value ?? '')) &&
          !(textBlock() && e?.inputType === 'insertLineBreak')) return multiline;
      if (values.some(value => value?.length > limit)) return tooLong;
      if (!available()) return obsolete;
    }
    function transfer(e, start) {
      const message = issue(e);
      const transferred = ['insertFromDrop', 'insertFromPaste'].includes(e.inputType);
      const previous = pending;
      pending = '';
      // The next native edit may be mislabeled insertText after a drop or IME commit.
      const continuation = !start && (previous === 'rejected' ||
        (previous === 'retired' && (transferred || e.cancelable === false || e.isComposing)));
      if (message || continuation) {
        e.preventDefault();
        if (message === multiline && !continuation && available() && !composition && textBlock() &&
            (e.type === 'paste' || e.inputType === 'insertFromPaste')) {
          const values = [e.clipboardData?.getData('text/plain'), e.dataTransfer?.getData('text/plain'), e.data].filter(Boolean);
          if (pasteBlock(field, e, values, limit)) {
            committed = undefined;
            return accept();
          }
        }
        if (e.cancelable === false || continuation) pending = start ? 'rejected' : 'retired';
        return reject(message || warning || obsolete);
      }
      pending = start || transferred || previous === 'transfer' ? 'transfer' : 'edit';
      changed();
    }
    for (const type of ['paste', 'drop']) on(id, type, e => transfer(e, true));
    on(id, 'beforeinput', e => transfer(e, false));
    on(id, 'input', e => {
      const previous = pending;
      pending = '';
      const message = issue(e);
      if (message || previous === 'retired' || previous === 'rejected')
        return reject(message || warning || obsolete);
      if (composition) return;
      const ime = e?.inputType?.includes('Composition');
      const transferred = ['insertFromDrop', 'insertFromPaste'].includes(e?.inputType);
      if (e?.isComposing || (ime && committed === undefined) ||
          (transferred && warning && previous !== 'transfer')) return reject(obsolete);
      if (committed !== undefined && (ime || committed !== accepted) && field.value !== committed)
        return reject(obsolete);
      if (!ime) committed = undefined;
      accept();
    });
    on(id, 'compositionstart', () => {
      if (!available()) return reject(obsolete);
      pending = '';
      committed = undefined;
      // A canceled composition still has to restore its original value.
      accepted = null;
      composition = { original: field.value, prefix: field.value.slice(0, field.selectionStart ?? 0),
        suffix: field.value.slice(field.selectionEnd ?? field.value.length) };
      changed();
    });
    on(id, 'compositionend', e => {
      const edit = composition;
      composition = undefined;
      pending = '';
      const message = issue(e);
      if (message || !edit) {
        pending = 'retired';
        return reject(message || obsolete);
      }
      committed = e.data ? edit.prefix + e.data + edit.suffix : edit.original;
      if (committed.length > limit) return reject(tooLong);
      warning = '';
      if (field.value === committed) accept();
      else changed();
    });
    on(id, 'blur', () => {
      if (composition) {
        pending = 'retired';
        reject(obsolete);
      }
    });
    const ready = () => !unfinished() && !!accepted && accepted === field.value;
    return { clear, ready, unfinished };
  }
  const command = guardField('extraInput', commandLimit, '发送内容', invalidate);
  const addressDraft = guardField('channelAddress', addressLimit, '地址', controls);
  let primaryPort = '';
  const serial = bindChannelSerial(controls, port => primaryPort === port ||
    tabs.some(ch => ch.kind === 'serial' && ch.address === port));
  on('extraMode', 'change', invalidate);
  on('extraEnding', 'change', invalidate);
  // Toggle events may be delayed or coalesced. Revoke the draft before
  // the summary's default action collapses the sender, including via keyboard.
  click('extraTXSummary', () => { if (sender.open) discardDraft(); });
  on('extraTX', 'toggle', () => { if (!sender.open) discardDraft(); });

  function current(draft) {
    return dialog.open && sender.open && command.ready() && draft && draft.id === selected && draft.link === connection &&
      draft.revision === revision && draft.value === input.value &&
      draft.mode === mode.value && draft.ending === ending.value;
  }

  click('extraPreview', () => change(async () => {
    invalidate();
    const ch = tabs.find(ch => ch.id === selected);
    if (!dialog.open || !sender.open || !ch || !connection || !input.value) return;
    if (!command.ready()) return;
    const draft = { id:selected, link:connection, revision, value:input.value, mode:mode.value, ending:ending.value };
    let r;
    try {
      r = await call('PreviewSend', draft.value, draft.mode, draft.ending);
    } catch (error) {
      if (current(draft) && !$('channelActionError').textContent) throw error;
      return;
    }
    if (!current(draft) || !r.bytes) return;
    draft.label = '#' + ch.id + ' · ' + channelLabel(ch) + ' · ' + r.bytes + ' B';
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
      command.clear();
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

  async function presentLive(snapshot, request) {
    // A freeze can win the race with backend detachment. Never relabel
    // its lanes or display an unexpected member, even after the receipt.
    const current = dialog.open && request === epoch;
    if (current && snapshot.tabs?.length === tabs.length && snapshot.tabs.every((ch, i) => tabs[i].id === ch.id)) {
      showTimeline(snapshot);
      return;
    }
    if (snapshot.id) await call('ReleaseTimeline', snapshot.id);
    if (current && request === epoch && dialog.open) throw Error('通道列表已变化，请收起并重新打开分栏后再冻结');
  }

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
      await presentLive(snapshot, request);
    });
  }

  async function poll() {
    if (!dialog.open || polling) return;
    polling = true;
    // Cancel and re-arm can keep both the same tab and the same next ID.
    // Only the exact wait that issued this poll may consume its result.
    const request = epoch, wait = armed, recordingAtPoll = recordRevision;
    try {
      const r = await call('PollChannels', selected, frames.get('main')?.version ?? 0, frames.get('extra')?.version ?? 0);
      if (request !== epoch || !dialog.open || r.id !== selected || wait !== armed) return;
      const main = r.primary?.status;
      const reserved = main && (main.state !== 'DISCONNECTED' || main.canResume || main.retryAt);
      const port = reserved ? main.endpoint : '';
      if (primaryPort !== port) {
        primaryPort = port;
        if (serial.active()) void serial.scan();
      }
      const peer = r.secondary;
      target(selected && peer?.status.state === 'CONNECTED' ? peer.connectionId || 0 : 0);
      // A poll started before start/stop may finish after its receipt.
      if (selected && recordingAtPoll === recordRevision) {
        showRecording(peer?.recording);
        controls();
      }
      tabs.forEach((ch, i) => {
        if (ch.id === selected) return;
        const state = r.recordingStates?.[ch.id];
        // A background error alone doesn't tell us whether closing finished.
        if ((state === 'draining' || state === 'error') && !stopping.has(ch.id))
          stopping.set(ch.id, 'refresh');
        labelTab($('channelTabs').children[i], ch, state);
      });
      text('channelError', '');
      update('main', r.primary);
      if (selected && r.secondary) update('extra', r.secondary);
      await observe();
    } catch (e) {
      if (request === epoch && dialog.open) {
        if (armed && wait === armed) {
          text('channelActionError', '刷新失败，联合等待已取消，请重新选择触发通道');
          armed = null;
        }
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
    const stopPending = stopping.has(selected);
    $('startExtraRecord').disabled = locked || stopPending || !selected || !connection || !!(recording && !recording.finished);
    $('stopExtraRecord').disabled = locked || stopPending || !selected || !recording?.active;
    $('armMain').disabled = locked || !tabs.length;
    $('armExtra').disabled = locked || !selected;
    $('cancelArm').hidden = !armed;
    text('armExtra', selected ? '附加 #' + selected + ' 触发' : '附加通道触发');
    text('armState', armed ? '等待' + (armed.id ? '附加 #' + armed.id : '主通道') + ' 的快照 #' + armed.next + '，收起将取消'
      : '选一路，出现下一次故障快照时冻结各路触发附近的记录');
    input.disabled = mode.disabled = ending.disabled = locked || !connection;
    $('extraPreview').disabled = input.disabled || !command.ready();
    $('extraSend').disabled = locked || !current(preview);
    $('openChannels').disabled = locked;
    $('openTimeline').disabled = locked;
    $('freezeChannels').disabled = locked || !tabs.length;
    serial.controls(locked);
    $('addChannel').disabled = locked || full() ||
      (serial.active() ? !serial.read() : !addressDraft.ready() || !addressField.value.trim());
    $('removeChannel').disabled = locked || !selected || stopPending;
    for (const id of ['channelAddress', 'channelKind', 'channelEncoding']) $(id).disabled = locked;
    text('channelCount', tabs.length);
  }

  function clearRecordingDetails() {
    showRecording(null);
    text('extraRecordingError', '');
    text('removedRecording', '');
  }

  function select(id) {
    target(0);
    selected = id;
    clearRecordingDetails();
    epoch++;
    clearTimeout(timer);
    frames.delete('extra');
    render('extra');
    text('extraStatus', id ? '正在读取…' : tabs.length ? '选择一个附加通道' : '添加附加通道后在此显示');
    text('extraName', id ? '附加 #' + id : '附加通道');
    $('channelTabs').replaceChildren(...tabs.map(ch => {
      const button = element('button');
      labelTab(button, ch);
      button.setAttribute('aria-pressed', ch.id === selected);
      button.onclick = () => { if (!busy && !armed && selected !== ch.id && tabs.includes(ch)) select(ch.id); };
      return button;
    }));
    controls();
    poll();
  }

  async function change(fn, errorField = 'channelActionError') {
    if (busy) return;
    busy = true;
    controls();
    text(errorField, '');
    try { await fn(); }
    catch (e) {
      if (dialog.open) text(errorField, e.message || String(e));
      else report(e);
    }
    finally { busy = false; controls(); }
  }

  click('openChannels', () => change(async () => {
    // A list taken before detach may arrive after the removal receipt.
    const pending = new Set(removing);
    const list = await call('ChannelList') ?? [];
    for (const id of uncertain) if (!list.some(ch => ch.id === id)) uncertain.delete(id);
    tabs = list.filter(ch => !pending.has(ch.id));
    for (const id of stopping.keys()) if (!tabs.some(ch => ch.id === id)) stopping.delete(id);
    dialog.showModal();
    // Only the initial view may pick a default. Lists can precede a
    // timed-out add or removal, even across multiple empty refreshes.
    if (firstOpen) selected = tabs[0]?.id ?? 0;
    firstOpen = false;
    select(tabs.some(t => t.id === selected) ? selected : 0);
    if (serial.active()) void serial.scan();
  }));
  click('addChannel', () => change(async () => {
    if (!dialog.open || full()) return;
    const kind = $('channelKind').value, encoding = $('channelEncoding').value;
    let id;
    if (serial.active()) {
      const target = serial.read();
      if (!target) return;
      const { address, binding, serial:format } = target;
      try {
        id = await call('AddSerialChannel', address, binding, encoding, format);
      } finally {
        // A failed or late open must never leave the same device armed.
        serial.reset();
      }
      tabs.push({ id, kind, address, encoding, serial:format });
      if (dialog.open && !full()) void serial.scan();
    } else {
      if (!addressDraft.ready()) return;
      const address = addressField.value.trim();
      if (!address) throw Error('请输入主机和端口');
      id = await call('AddChannel', kind, address, encoding);
      tabs.push({ id, kind, address, encoding });
      addressDraft.clear();
    }
    if (dialog.open) select(id);
  }));
  click('removeChannel', async () => {
    if (busy || armed || !dialog.open || !selected || stopping.has(selected) || removing.has(selected)) return;
    const id = selected;
    removing.add(id);
    tabs = tabs.filter(t => t.id !== id);
    text('channelActionError', '');
    select(0); // Revoke the old target and never choose a peer on receipt.
    const request = epoch;
    text('removedRecording', '附加 #' + id + ' 正在移除…');
    $('removedRecording').classList.toggle('record-error', false);
    try {
      const final = await call('RemoveChannel', id);
      uncertain.delete(id); // A successful manual retry releases the original reservation.
      if (dialog.open && request === epoch && serial.active()) void serial.scan();
      const failed = !!(final?.error || final?.dropped);
      if (dialog.open && request === epoch) {
        text('removedRecording', final?.id ? '已移除 · ' + describeRecording(id, final) : '');
        $('removedRecording').classList.toggle('record-error', failed);
      } else if (failed) report(Error('附加 #' + id + ' 已移除，录制异常，丢失 ' + final.dropped + ' B'));
    } catch {
      // A transport error cannot tell us whether the backend detached.
      // Reconcile on a fresh list, never replay an uncertain removal.
      uncertain.add(id);
      const message = '附加 #' + id + ' 移除结果未知，请收起后重新查看通道列表';
      if (dialog.open && request === epoch) text('removedRecording', message);
      else report(Error(message));
    } finally {
      removing.delete(id);
      controls();
    }
  });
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
    await presentLive(snapshot, request);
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
    picker?.abort();
    clearRecordingDetails();
    epoch++;
    clearTimeout(timer);
    target(0);
    if (addressDraft.unfinished()) addressDraft.clear();
    serial.reset();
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
