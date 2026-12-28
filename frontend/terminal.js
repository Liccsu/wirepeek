import { isFragment, selectedMeasurement } from './plot-data.js';
import { openLivePlot, openPlot, requestPlot } from './plot.js';
import { initRawSearch } from './raw-search.js';
import { capturePage, capturePageIndex } from './capture-page.js';
import {
  $,
  bindDecimalInput,
  bindSingleLineDraft,
  bytes,
  call,
  clearNotice,
  click,
  confirmAction,
  element,
  icon,
  notify,
  on,
  prefs,
  press,
  pressed,
  report,
  save,
  text,
} from './ui.js';
import { emptyState } from './connection.js';
import { selectSegment } from './motion.js';
import { readingPosition } from './reading.js';

const log = $('log');
let version = 0,
  epoch = 0,
  generation = 0;
let lines = [],
  partial = '',
  partialHex = '',
  partialRule = '',
  mode = 'ascii';
let latestLine = 0, pauseStart = 0;
let plotSelection;
let paused = false,
  page = null,
  snapshot = null,
  searching = false,
  pending = null;
let snapshotPage = 0;
let pagingReady = true;
let sequence = 0,
  timer,
  matchIndex = -1;
let stats = { lines: 0 },
  recording = false;
let recorderEpoch = 0, recorderBusy = false, recorderTarget, displayedRecorder;
const lastID = () => lines.at(-1)?.id || 0;
const hex = (str) => str.replace(/(..)(?=.)/g, '$1 ').toUpperCase();
const number = (n) => n.toLocaleString('en-US');
const reading = readingPosition(log, () => paused);
const filterDraft = bindSingleLineDraft('filter', '搜索条件', () => scheduleSearch({}, 160), () => !$('filter').disabled);

export function pollRequest() {
  return { generation, recorderEpoch, args: [version, lastID(), epoch, paused] };
}
function row(line, index) {
  const el = element(
    'div',
    undefined,
    `line ${line.level}${line.highlight ? ' match' : ''}${line.trigger ? ' trigger' : ''}`
  );
  el.dataset.line = line.id;
  if (bookmarks.has(line.id)) el.classList.add('bookmarked');
  if (!line.time) el.classList.add('untimed');
  if (line.session || line.gap) {
    const gap = line.gap ? `接收缺口 · ${number(line.gap)} B 未进入缓冲区` : '';
    el.dataset.boundary = [gap, line.session].filter(Boolean).join('   /   ');
    el.classList.toggle('loss', !!line.gap);
  }
  const result = page?.serial === sequence && page.query.text;
  const num = element(result || line.trigger ? 'button' : 'span', line.id, 'number');
  if (result) {
    num.dataset.context = line.id;
    num.title = '查看这行附近的日志';
    num.tabIndex = index === 0 ? 0 : -1;
    num.setAttribute('aria-label', `查看第 ${line.id} 行上下文`);
  } else if (line.trigger) {
    num.dataset.capture = line.trigger;
    num.title = `查看快照 #${line.trigger}`;
    num.setAttribute('aria-label', `第 ${line.id} 行，${num.title}`);
  }
  const body = element('span', undefined, 'body');
  const binary = mode === 'hex';
  const value = binary ? hex(line.hex) : line.text;
  const spans = page?.serial === sequence && page.query.hex === binary ? page.marks?.[index] : null;
  let pos = 0;
  if (spans) {
    for (const [from, to] of spans) {
      const start = binary ? 3 * from : from,
        end = binary ? 3 * to - 1 : to;
      body.append(value.slice(pos, start), element('mark', value.slice(start, end)));
      pos = end;
    }
  }
  body.append(value.slice(pos) + (line.continued ? ' ↪' : ''));
  const stamp = element('span', line.time, 'time');
  if (line.hasDelta) {
    stamp.title = `距上一原始行的主机接收时间差 ${number(line.deltaMs ?? 0)} ms`;
    stamp.setAttribute('aria-label', `${line.time}，${stamp.title}`);
  }
  el.append(num, stamp, body);
  return el;
}
function draw(incoming, delta = false) {
  const rows = $('rows');
  const gutter = Math.max(5, String(lastID()).length) + 'ch';
  if (log.style.getPropertyValue('--gutter') !== gutter) log.style.setProperty('--gutter', gutter);
  if (!delta) { plotSelection = null; rows.replaceChildren(); }
  if (incoming.length) {
    const fragment = document.createDocumentFragment();
    incoming.forEach((line, index) => fragment.append(row(line, index)));
    rows.append(fragment);
  }
  const tail = mode === 'hex' ? hex(partialHex) : partial;
  const alert = $('partialAlert');
  alert.hidden = !tail || !partialRule;
  if (!alert.hidden) text('partialAlert', `疑似 ${partialRule} · 等待行结束，尚未生成快照`);
  $('partial').hidden = !tail;
  text('partial', tail);
  updateEmpty();
  pagination();
  if (!paused) log.scrollTop = log.scrollHeight;
}
function searchScope(result) {
  const count = '已查缓冲区 ' + number(result.scanned) + ' 行';
  return result.evicted ? count + ' · 已淘汰 ' + number(result.evicted) + ' 行' : count;
}
export function updateEmpty() {
  const empty = !lines.length && !partialHex;
  $('empty').hidden = !empty;
  if (!empty) return;
  if (paused) {
    $('empty').classList.remove('waiting');
    const shown = page?.serial === sequence ? page : null;
    text('emptyTitle', shown?.query.exclude ? '排除后无剩余行' : shown ? '缓冲区内无匹配' : '显示已暂停');
    text('emptyText', shown?.evicted
      ? '已移出的 ' + number(shown.evicted) + ' 行不在搜索范围内。'
      : shown ? '修改搜索条件，或按 Esc 查看最新日志。' : '按 Esc 查看最新日志。');
    $('emptyAction').hidden = $('emptyOpen').hidden = $('emptyExample').hidden = true;
  } else {
    const [title, description, waiting] = emptyState();
    $('empty').classList.toggle('waiting', !!waiting);
    text('emptyTitle', title);
    text('emptyText', description);
  }
}
let clearTarget;
const pendingClears = new Set();
export function syncClearTarget(frame, request) {
  const { sessionId, connectionId, sourceId } = frame || {};
  if (!Number.isSafeInteger(sessionId) || sessionId < 0 ||
      !Number.isSafeInteger(connectionId) || connectionId < 0 ||
      !Number.isSafeInteger(sourceId) || sourceId <= 0) {
    clearTarget = undefined;
  } else {
    const key = sessionId + '/' + connectionId + '/' + sourceId;
    if (key !== clearTarget?.key) {
      // A paused or invalidated request can leave rows from the old target on screen.
      const skipped = request && (request.generation !== generation || request.args[3]);
      clearTarget = paused || skipped ? undefined : { sessionId, connectionId, sourceId, key };
    }
  }
  $('clear').disabled = !clearTarget || pendingClears.has(clearTarget.key);
}
export function updateFrame(f, request) {
  if (request.generation !== generation) return;
  if (f.version < clearVersion) return; // A pre-clear poll may arrive after the receipt.
  retireBookmarks(f.cleared);
  version = f.version;
  latestLine = f.lastId;
  if (paused) updatePausedLines();
  stats = f.stats;
  text('rxSummary', `RX ${bytes(stats.rx)}`);
  text('txSummary', `TX ${bytes(stats.tx)}`);
  const span = stats.spanLines < stats.lines ? `最近 ${number(stats.spanLines || 0)} 行跨` : '跨度';
  const duration = stats.spanMs >= 1000 ? (stats.spanMs / 1000).toFixed(2) + ' s' : stats.spanMs + ' ms';
  const coverage = stats.spanLines >= 2 ? ` · ${span} ${duration}` : '';
  text('bufferStats', `缓冲 ${number(stats.lines)} / 10,000 行${coverage} · ${bytes(stats.memory)}`);
  text(
    'dropStats',
    `淘汰 ${number(stats.evicted)} · 丢弃 ${bytes(stats.droppedBytes)}` +
      (stats.suppressed ? ` · 跳过 ${stats.suppressed} 次触发` : '')
  );
  $('dropStats').classList.toggle('loss', !!(stats.droppedBytes || stats.suppressed));
  $('dropStats').title = $('dropStats').textContent;
  $('bufferStats').title = $('bufferStats').textContent + (coverage ? ' · 按最近连续区间首尾行的主机接收时刻计算' : '') +
    ' · 内存为日志行估算值，不含固定时间戳数组';
  if (paused || request.args[3]) return;
  epoch = f.epoch;
  if (f.delta) {
    const cut = f.firstId - lines[0].id;
    lines.splice(0, cut);
    for (let i = 0; i < cut; i++) $('rows').firstChild.remove();
    lines.push(...f.lines);
  } else {
    lines = f.lines;
  }
  partial = f.partial;
  partialHex = f.partialHex;
  partialRule = f.partialRule || '';
  pagingReady = true;
  draw(f.lines, f.delta);
  requestPlot();
}
export function clearRecorderTarget() {
  recorderEpoch++;
  recorderTarget = displayedRecorder = undefined;
  $('record').disabled = true;
}
export function updateRecorder({ recording: r, recordingId: id, recordingFinished, status }, request) {
  // A poll started before the last operation settled cannot unlock its button.
  if (request.recorderEpoch !== recorderEpoch) return;
  displayedRecorder = id;
  const draining = !r.active && !!r.path && !recordingFinished;
  const invalid = r.active && (!Number.isSafeInteger(id) || id <= 0);
  $('record').disabled = recorderBusy || status.state === 'IMPORTING' || draining || invalid;
  recorderTarget = $('record').disabled ? undefined : r.active ? id : 0;
  if (recording !== r.active) {
    recording = r.active;
    text('recordLabel', recording ? '停止' : '录制');
    $('record').classList.toggle('recording', recording);
    press('record', recording);
    const label = recording ? '停止录制' : '录制原始字节';
    $('record').setAttribute('aria-label', label);
    $('record').title = label + (document.documentElement.dataset.os === 'darwin' ? '  ⌘R' : '  Ctrl+R');
  }
  $('recordState').hidden = !r.path;
  $('recordState').classList.toggle('active', r.active);
  const file = r.path.split(/[/\\]/).at(-1);
  text('recordState', `${r.active ? '录制中' : draining ? '收尾中' : '已停止'} · ${bytes(r.bytes)} · ${file}`);
  const sidecar = r.index ? ' · 同时保留 ' + r.index : '';
  if (sidecar) $('recordState').textContent += sidecar;
  $('recordState').title = r.path + sidecar;
  $('recordAlert').hidden = !r.error && !r.dropped;
  text(
    'recordAlert',
    [r.error, r.dropped ? `未落盘 ${number(r.dropped)} B` : ''].filter(Boolean).join(' · ')
  );
}

function suspendPaging() {
  pagingReady = false;
  $('older').disabled = $('newer').disabled = true;
  text('pageStatus', '');
}
function pagination() {
  if (!pagingReady && !snapshot) return;
  const n = lines.length,
    first = lines[0]?.id || 0,
    last = lastID();
  const count = page?.count ?? stats.lines;
  const offset = page?.offset ?? count - n;
  if (snapshot) {
    const { older, newer } = capturePage(snapshot, snapshotPage);
    $('older').disabled = !older;
    $('newer').disabled = !newer;
  } else {
    $('older').disabled = !n || offset <= 0;
    $('newer').disabled = !page || offset + n >= count;
  }
  let label = n ? `第 ${number(first)}–${number(last)} 行` : '0 行';
  if (page?.query.text)
    label = page.query.exclude
      ? `保留 ${n ? number(offset + 1) + '–' + number(offset + n) + ' / ' : ''}${number(count)} 行`
      : n ? `匹配 ${number(offset + 1)}–${number(offset + n)} / ${number(count)} 行` : '0 条匹配';
  text('pageStatus', label);
}
function updatePausedLines() {
  text('pausedLines', `新增 ${number(latestLine - pauseStart)} 行`);
}
function pause(label = '已暂停显示，接收和捕获继续', start = latestLine) {
  viewChanged();
  const wasLive = !paused;
  paused = true;
  $('livePlot').title = '绘制当前页，支持先选中数值字段';
  requestPlot();
  if (wasLive) {
    pauseStart = start;
    updatePausedLines();
    reading.remember();
  }
  text('pauseLabel', '恢复');
  icon($('pause'), 'play');
  press('pause', true);
  $('pause').setAttribute('aria-label', '恢复显示');
  press('follow', false);
  text('reviewText', label);
  $('reviewBar').hidden = false;
  if (wasLive) updateEmpty();
}
function invalidate() {
  viewChanged();
  generation++;
  sequence++;
  clearTimeout(timer);
  pending = null;
  matchIndex = -1;
  $('filter').removeAttribute('aria-invalid');
}
export function resume() {
  invalidate();
  paused = false;
  plotSelection = null;
  $('livePlot').title = '主通道实时字段绘图';
  requestPlot();
  version = 0;
  suspendPaging();
  if (page) $('empty').hidden = true;
  snapshot = null;
  page = null;
  text('logTitle', '终端');
  filterDraft.clear();
  $('filter').disabled = false;
  press('exclude', false);
  text('pauseLabel', '暂停');
  icon($('pause'), 'pause');
  press('pause', false);
  $('pause').setAttribute('aria-label', '暂停显示');
  press('follow', true);
  $('reviewBar').hidden = true;
}
function resetBookmarks() {
  if ($('bookmarkDialog').open) $('bookmarkDialog').close();
  bookmarks.clear();
  bookmarkRequest++;
  renderBookmarks();
}
export function resetView() {
  resetBookmarks();
  resume();
  resetRows();
}
function resetRows() {
  lines = [];
  partial = partialHex = '';
  draw([]);
}
function togglePause() {
  if (paused) resume();
  else pause();
}
// Independent of the local search serial: e.g. switching format should
// interrupt a remote jump but still allow an unfiltered history page.
let viewRevision = 0;
export function viewChanged() {
  viewRevision++;
}
export function viewGuard() {
  const controls = () => [viewRevision, mode, $('filter').value, pressed('regex'), pressed('case'),
    pressed('exclude'), $('sendMode').value, $('ending').value, pressed('toggleLeft'), pressed('captures')];
  const before = controls();
  return () => {
    if (controls().some((value, i) => value !== before[i])) throw Error('本地视图已变化，请重新请求。');
  };
}
export function commitView({ format: next, follow, search, lineId }, result) {
  if (search || lineId) {
    const q = search || { around: lineId };
    // Reset the view without restarting an existing pause.
    const start = paused ? pauseStart : latestLine;
    resume();
    if (next) format(next);
    if (search) {
      $('filter').value = search.text;
      press('regex', !!search.regex);
      press('case', !!search.case);
      press('exclude', !!search.exclude);
    }
    pause('正在回看历史日志', start);
    showPage(result, q, sequence, 0);
    return;
  }
  if (follow === true) resume();
  else if (follow === false && !paused) pause();
  if (next) format(next);
}
export function terminalState() {
  const result = page?.serial === sequence && page.query.text && matchesFilter(page.query);
  return {
    format: mode,
    follow: !paused,
    captureId: snapshot?.id || 0,
    filter: $('filter').value,
    exclude: !!result && !!page.query.exclude,
    regex: mode !== 'hex' && pressed('regex'),
    case: pressed('case'),
    lineId: Number($('rows').querySelector('.anchor')?.dataset.line || 0),
    matches: result ? page.count : 0,
    sendMode: $('sendMode').value,
    ending: $('ending').value,
  };
}
function locate(lineID) {
  const target = $('rows').querySelector(`[data-line="${lineID}"]`);
  if (target) {
    $('rows').querySelector('.anchor')?.classList.remove('anchor');
    viewChanged();
    target.classList.add('anchor');
    if (page?.query.text) {
      const current = $('rows').querySelector('[data-context][tabindex="0"]');
      if (current) current.tabIndex = -1;
      target.querySelector('.number').tabIndex = 0;
    }
    reading.center(target);
  }
}
const captureLabel = (c) => `快照 #${c.id} · ${c.rule} · 触发行 ${c.triggerId}`;
export function inspectCapture(c) {
  invalidate();
  pause(captureLabel(c));
  text('logTitle', '故障上下文');
  filterDraft.clear();
  $('filter').disabled = true;
  page = null;
  snapshot = c;
  partial = partialHex = '';
  snapshotPage = 0;
  lines = capturePage(c, snapshotPage).lines;
  draw(lines);
  locate(c.triggerId);
}
export function refreshCapture(c) {
  if (!snapshot || snapshot.complete || snapshot.reason) return;
  if (snapshot.id !== c.id) {
    text('reviewText', `${captureLabel(snapshot)} · 已冻结，重新选择此快照可更新`);
    return;
  }
  // Keep existing row nodes and the reader's anchor while the postlude arrives.
  const visible = capturePage(c, snapshotPage).lines;
  const added = visible.slice(lines.length);
  snapshot = c;
  text('reviewText', captureLabel(c));
  if (!added.length) return pagination();
  lines = visible;
  draw(added, true);
  reading.restore();
}

function turnPage(step) {
  if (!snapshot) {
    if (step < 0) scheduleSearch({ before: lines[0].id, until: page?.until || lastID() });
    else if (page) scheduleSearch({ after: lastID(), until: page.until });
    return;
  }
  viewChanged();
  snapshotPage += step;
  lines = capturePage(snapshot, snapshotPage).lines;
  draw(lines);
  log.scrollTop = step > 0 ? 0 : log.scrollHeight;
  reading.remember();
}

function filterOptions() {
  const query = $('filter').value;
  return {
    text: query,
    exclude: !!query && mode !== 'hex' && pressed('exclude'),
    hex: mode === 'hex',
    regex: mode !== 'hex' && pressed('regex'),
    case: pressed('case'),
  };
}
function matchesFilter(q) {
  const next = filterOptions();
  if (filterDraft.check() !== '' || (q?.text ?? '') !== next.text) return false;
  // History and context pages contain the same rows in both display formats.
  return !next.text || (!!q.hex === next.hex && !!q.exclude === next.exclude &&
    !!q.regex === next.regex && !!q.case === next.case);
}
function currentSearch(serial, q) {
  if (serial !== sequence) return false;
  if (matchesFilter(q)) return true;
  text('reviewText', '条件已变化，请重新搜索。当前保留上次视图。');
  return false;
}
function scheduleSearch(cursor = {}, delay = 0, step = 0) {
  if ($('filter').disabled) return;
  if (cursor.before || cursor.after) {
    if (!pagingReady) return;
    if (!matchesFilter(page?.query)) {
      invalidate();
      suspendPaging();
      pause('条件已变化，请重新搜索。当前保留上次视图。');
      return;
    }
  }
  clearTimeout(timer);
  pending = null;
  matchIndex = -1;
  $('filter').removeAttribute('aria-invalid');
  const q = { ...filterOptions(), ...cursor };
  let error = filterDraft.check();
  if (error === '' && (q.text.length > 512 || new TextEncoder().encode(q.text).length > 512))
    error = '搜索条件最多 512 个 UTF-8 字节。';
  if (error === '' && /[\ud800-\udfff]/u.test(q.text)) error = '搜索条件含不完整字符，请重新输入。';
  if (error === '' && !q.text && !Object.keys(cursor).length) return resume();
  const serial = ++sequence;
  // Keep the previous rows and fragment metadata for inspection, never their
  // counts or navigation controls for a newly submitted or rejected condition.
  suspendPaging();
  pause(q.text ? '正在搜索缓冲区…' : '正在回看历史日志');
  if (!lines.length) updateEmpty();
  if (error !== '') {
    if (error) $('filter').setAttribute('aria-invalid', 'true');
    text('reviewText', (error ?? '请先完成输入。') + '保留上次视图。');
    return;
  }
  timer = setTimeout(() => {
    pending = { serial, q, step };
    runSearch().catch(report);
  }, delay);
}
async function runSearch() {
  if (searching) return;
  searching = true;
  try {
    while (pending) {
      const { serial, q, step } = pending;
      pending = null;
      if (!currentSearch(serial, q)) continue;
      let result;
      try {
        result = await call('Search', q);
      } catch (error) {
        if (currentSearch(serial, q)) {
          $('filter').setAttribute('aria-invalid', 'true');
          text('reviewText', '搜索失败，保留上次视图');
          report(error);
        }
        continue;
      }
      if (!currentSearch(serial, q)) continue;
      clearNotice();
      if (!result.lines.length && (q.before || q.after)) {
        text('reviewText', '该页已移出缓冲区，请返回实时视图。');
        $('older').disabled = $('newer').disabled = true;
        continue;
      }
      showPage(result, q, serial, step);
    }
  } finally {
    searching = false;
  }
}

function showPage(result, q, serial, step) {
  pagingReady = true;
  page = result;
  page.query = q;
  page.serial = serial;
  lines = page.lines;
  partial = partialHex = '';
  draw(lines);
  log.scrollTop = q.after || q.text ? 0 : log.scrollHeight;
  if (q.around) locate(q.around);
  if (q.text) {
    const hint = q.exclude
      ? (lines.length ? 'F3 跳转保留行' : '保留 0 行')
      : (lines.length ? 'F3 跳转匹配行' : '0 条匹配');
    text('reviewText', (q.exclude ? '已排除匹配行 · ' : '') + searchScope(page) + ' · ' + hint);
    if (step) moveMatch(step);
  }
}

function moveMatch(step) {
  if (!page?.query.text || !lines.length || page.serial !== sequence || !matchesFilter(page.query)) return;
  const next = matchIndex < 0 ? (step > 0 ? 0 : lines.length - 1) : matchIndex + step;
  if (next >= lines.length || next < 0) {
    const ahead = step > 0;
    if (ahead ? $('newer').disabled : $('older').disabled) {
      notify(ahead ? '已到最后一条匹配' : '已到第一条匹配');
      return;
    }
    const cursor = ahead ? { after: lastID() } : { before: lines[0].id };
    scheduleSearch({ ...cursor, until: page.until }, 0, step);
    return;
  }
  matchIndex = next;
  locate(lines[next].id);
  text(
    'reviewText',
    (page.query.exclude ? '排除后保留 ' : '匹配 ') + number(page.offset + next + 1) + ' / ' + number(page.count) + ' · 按 Enter 查看上下文'
  );
}

function format(next) {
  if (mode === next) return;
  viewChanged();
  mode = next;
  selectSegment($(mode));
  $('exclude').hidden = $('case').hidden = $('regex').hidden = mode === 'hex';
  if (mode === 'hex') press('exclude', false);
  $('filter').placeholder = mode === 'hex' ? '搜索字节，如 0D 0A' : '搜索日志';
  if ($('filter').value) scheduleSearch();
  const anchor = $('rows').querySelector('.anchor')?.dataset.line;
  draw(lines);
  if (anchor) $('rows').querySelector(`[data-line="${anchor}"]`).classList.add('anchor');
  reading.restore();
}

function inspectMatch(e) {
  if (matchIndex < 0 || !matchesFilter(page?.query)) return false;
  e.preventDefault();
  $('rows').querySelector('.anchor [data-context]').click();
  return true;
}

const bookmarks = new Set();
let bookmarkRequest = 0, clearVersion = 0;
// Poll and Clear can arrive in either order. Apply each boundary only once:
// a retained snapshot can be bookmarked again, even at the same line ID.
function retireBookmarks(cleared) {
  if (!cleared || !Number.isSafeInteger(cleared.version) || cleared.version <= clearVersion ||
      !Number.isSafeInteger(cleared.through) || cleared.through < 0) return;
  clearVersion = cleared.version;
  const before = bookmarks.size;
  for (const id of bookmarks) {
    if (id > cleared.through) continue;
    bookmarks.delete(id);
    $('rows').querySelector(`[data-line="${id}"]`)?.classList.remove('bookmarked');
  }
  if (before !== bookmarks.size) renderBookmarks();
}
function markLine(id, remove) {
  if (!Number.isSafeInteger(id) || id < 1) return '行号超出有效范围，无法添加书签。';
  if (remove) bookmarks.delete(id);
  else {
    if (!lines.some(line => line.id === id)) return '请输入当前页中显示的行号。';
    if (bookmarks.has(id)) return '此行已添加。';
    if (bookmarks.size >= 64) return '最多保留 64 个书签，请先移除一个。';
    bookmarks.add(id);
  }
  bookmarkRequest++;
  $('rows').querySelector(`[data-line="${id}"]`)?.classList.toggle('bookmarked', !remove);
  renderBookmarks();
  return `已${remove ? '移除' : '添加'}第 ${id} 行书签`;
}
function renderBookmarks() {
  $('bookmarkCount').hidden = !bookmarks.size;
  text('bookmarkCount', bookmarks.size);
  $('bookmarkList').replaceChildren(...Array.from(bookmarks, id => {
    const row = element('div', undefined, 'row');
    const jump = element('button', `第 ${id} 行`);
    jump.onclick = () => jumpBookmark(id);
    const remove = element('button', '移除');
    remove.setAttribute('aria-label', `移除第 ${id} 行书签`);
    remove.onclick = () => {
      text('bookmarkMessage', markLine(id, true));
      $('bookmarkLine').focus();
    };
    row.append(jump, remove);
    return row;
  }));
}
async function jumpBookmark(id) {
  viewChanged();
  const dialog = $('bookmarkDialog');
  const request = ++bookmarkRequest, serial = sequence;
  const current = () => dialog.open && bookmarks.has(id) && request === bookmarkRequest && serial === sequence;
  const index = snapshot?.lines.findIndex(line => line.id === id) ?? -1;
  if (index >= 0) {
    snapshotPage = capturePageIndex(snapshot, index);
    lines = capturePage(snapshot, snapshotPage).lines;
    draw(lines);
    locate(id);
  } else {
    // Do not discard the current view until the exact line is available.
    const q = { around: id };
    try {
      const result = await call('Search', q);
      if (!current()) return;
      if (!result.lines.some(line => line.id === id)) throw Error('书签行已移出缓冲区。');
      const start = paused ? pauseStart : latestLine;
      resume();
      pause('正在回看书签', start);
      showPage(result, q, sequence, 0);
    } catch (err) {
      if (current()) text('bookmarkMessage', err?.message || String(err));
      return;
    }
  }
  dialog.close();
  log.focus({ preventScroll: true });
}

// Resolve selection before a button or palette takes focus. Keep just a
// field name and row ID, never a Range that pins detached log nodes.
function selectField(s) {
  plotSelection = null;
  if (mode === 'hex' || !s || s.isCollapsed) return;
  const body = s.anchorNode?.parentElement?.closest('.body');
  if (!body || !body.contains(s.focusNode) || !$('rows').contains(body)) return;
  const id = Number(body.closest('.line').dataset.line);
  const i = lines.findIndex(row => row.id === id);
  if (i < 0 || isFragment(lines, i)) return;
  if (page?.fragmentIds?.includes(id) || !s.rangeCount) return;
  const range = s.getRangeAt(0);
  const prefix = document.createRange();
  prefix.selectNodeContents(body);
  prefix.setEnd(range.startContainer, range.startOffset);
  const measurement = selectedMeasurement(lines[i].text, s.toString(), prefix.toString().length);
  if (measurement) plotSelection = { id, measurement };
}

function plotPage() {
  const request = generation;
  const source = lines;
  const selected = plotSelection && source.some(l => l.id === plotSelection.id) ? plotSelection.measurement : null;
  const fragments = new Set(page?.fragmentIds);
  const data = source.map(l => {
    if (fragments.has(l.id)) return { ...l, fragment:true };
    return l.time && !l.hasDelta ? { ...l, clockBreak:true } : l;
  });
  openPlot([{ name:'终端 · 当前页', lines:data, clocks:data.map(l=>l.time),
    partialStart:page ? fragments.has(data[0]?.id) : data[0]?.id > 1 }], sample => {
    if (!paused || generation !== request || source !== lines)
      throw Error('终端页面已变化，请重新打开绘图');
    return () => locate(sample.id);
  },selected);
}

async function findSample(line) {
  viewChanged();
  const request = generation, q = { around: line.id };
  const result = await call('Search', q);
  if (generation !== request || paused) throw Error('终端视图已变化，请重新选择样本');
  if (!result.lines.some(l => l.id === line.id && l.hex === line.hex && l.text === line.text))
    throw Error('样本原行已移出缓冲区或内容已变化');
  return () => {
    if (generation !== request || paused) return;
    invalidate();
    pause('正在回看绘图样本 · 第 ' + line.id + ' 行');
    showPage(result, q, sequence, 0);
  };
}

export function initTerminal() {
  syncClearTarget();
  initRawSearch();
  click('livePlot', () => {
    if (paused) plotPage();
    else openLivePlot(() => paused ? null : version ? lines : [], findSample);
  });
  const bookmarkLine = bindDecimalInput('bookmarkLine', '书签行号', 1, Number.MAX_SAFE_INTEGER, {
    onReject: message => text('bookmarkMessage', message),
  });
  click('bookmarks', () => {
    bookmarkRequest++;
    bookmarkLine.load($('rows').querySelector('.anchor')?.dataset.line || '');
    text('bookmarkMessage', bookmarks.size ? '点击行号定位。' : '还没有书签。');
    $('bookmarkDialog').showModal();
  });
  on('bookmarkForm', 'submit', e => {
    e.preventDefault();
    const id = bookmarkLine.read();
    text('bookmarkMessage', id === null ? $('bookmarkLine').validationMessage : markLine(id, false));
  });
  $('rows').addEventListener('click', e => {
    if (!e.altKey) return;
    const id = Number(e.target.closest('[data-line]')?.dataset.line);
    if (!id) return;
    e.stopImmediatePropagation();
    notify(markLine(id, bookmarks.has(id)));
  }, true);
  click('pause', togglePause);
  click('follow', togglePause);
  click('resume', resume);
  click('clear', async () => {
    const target = clearTarget;
    if (!target || pendingClears.has(target.key)) return;
    viewChanged();
    const revision = viewRevision, displayedEpoch = epoch, marks = bookmarkRequest;
    pendingClears.add(target.key);
    $('clear').disabled = true;
    try {
      const cleared = await call('Clear', target.sessionId, target.connectionId, target.sourceId);
      if (target !== clearTarget) return;
      retireBookmarks(cleared);
      if (cleared) {
        if (cleared.version !== clearVersion || (!paused && version >= clearVersion)) return;
        // Keep newer searches and pauses. Format changes still leave obsolete
        // live rows available to re-bookmark until the next poll.
        if (revision === viewRevision) resume();
        else if (paused) return;
        else suspendPaging();
        resetRows();
        return;
      }
      // Older desktops returned no boundary. Preserve their view guards.
      if (revision !== viewRevision || marks !== bookmarkRequest) return;
      if (displayedEpoch === epoch) resetView();
      else resetBookmarks();
    } catch (err) {
      if (target === clearTarget) throw err;
    } finally {
      pendingClears.delete(target.key);
      if (target.key === clearTarget?.key) $('clear').disabled = false;
    }
  });
  click('ascii', () => format('ascii'));
  click('hex', () => format('hex'));
  click('older', () => turnPage(-1));
  click('newer', () => turnPage(1));
  click('rows', (e) => {
    const around = +e.target.dataset.context;
    if (!around || page?.serial !== sequence || !matchesFilter(page.query)) return;
    filterDraft.clear();
    press('exclude', false);
    scheduleSearch({ around, until: page.until });
    log.focus({ preventScroll: true });
  });
  on('filter', 'keydown', (e) => {
    if (e.key === 'Enter' && !e.isComposing && !inspectMatch(e)) scheduleSearch();
    if (e.key === 'Escape') {
      e.preventDefault();
      clearNotice();
      resume();
    }
  });
  for (const id of ['case', 'regex', 'exclude']) {
    click(id, () => {
      viewChanged();
      press(id, !pressed(id));
      if ($('filter').value) scheduleSearch();
      $('filter').focus();
    });
  }
  log.addEventListener(
    'wheel',
    (e) => {
      if (e.deltaY < 0 && !paused && log.scrollTop > 0) pause();
    },
    { passive: true }
  );
  log.addEventListener('keydown', (e) => {
    if (e.target === log && e.key === 'Enter' && !e.isComposing && inspectMatch(e)) return;
    if (['PageUp', 'ArrowUp', 'Home'].includes(e.key) && !paused && lines.length) pause();
    if (e.key === 'End' && paused) resume();
  });
  log.addEventListener('pointerdown', (e) => {
    if (e.offsetX >= log.clientWidth && !paused && lines.length) pause();
  });
  document.addEventListener('selectionchange', () => {
    const s = getSelection();
    if (s && !s.isCollapsed && log.contains(s.anchorNode)) {
      if (!paused) pause();
      selectField(s);
    } else if (document.activeElement !== $('livePlot') && !document.querySelector('dialog[open]')) {
      plotSelection = null;
    }
  });
  document.addEventListener('transport', updateEmpty);
  document.addEventListener('panels', () => {
    viewChanged();
    updateEmpty();
  });
  for (const id of ['sendMode', 'ending']) $(id).addEventListener('change', viewChanged, true);
  document.addEventListener('viewchange', reading.restore);
  document.addEventListener('connected-request', resume);
  new ResizeObserver(() => {
    if (!paused && lines.length) log.scrollTop = log.scrollHeight;
  }).observe(log);
  clearRecorderTarget();
  click('record', async () => {
    if (recorderTarget === undefined) return;
    const id = recorderTarget, epoch = recorderEpoch;
    clearNotice();
    recorderBusy = true;
    recorderTarget = undefined;
    $('record').disabled = true;
    try {
      if (id) await call('StopRecording', id);
      else await call('Record');
    } catch (err) {
      if (!id || (epoch === recorderEpoch && displayedRecorder === id)) throw err;
    } finally {
      recorderBusy = false;
      clearRecorderTarget();
    }
  });
  click('emptyOpen', () => $('openLog').click());
  click('emptyExample', async () => {
    await call('OpenExample');
    clearNotice();
    resetView();
  });
  window.mygo.on('mygo:file-drop', async ({ paths }) => {
    if (document.querySelector('dialog[open]')) return;
    if (paths.length !== 1) {
      report('一次只能打开一个日志文件。');
      return;
    }
    if ($('openLog').disabled) {
      report('请先停止当前连接、录制或读取任务。');
      return;
    }
    const name = paths[0].split(/[/\\]/).at(-1);
    if (
      (stats.lines || partialHex) &&
      !(await confirmAction('打开本地日志', `使用“${name}”替换当前日志？故障快照将保留。`, '打开'))
    )
      return;
    try {
      await call('OpenDropped', paths[0], $('receiveEncoding').value);
      clearNotice();
      resetView();
    } catch (err) {
      report(err);
    }
  });
  click('openLog', async () => {
    if (
      (stats.lines || partialHex) &&
      !(await confirmAction(
        '打开本地日志',
        '读取文件会替换当前日志缓冲区，已捕获的快照继续保留。',
        '选择文件'
      ))
    )
      return;
    clearNotice();
    if (await call('OpenLog', $('receiveEncoding').value)) resetView();
  });
  click('highlight', () => {
    $('highlightText').value = prefs.highlights.join('\n');
    $('highlightDialog').showModal();
  });
  click('saveHighlight', async () => {
    const highlights = $('highlightText')
      .value.split('\n')
      .map((l) => l.trim())
      .filter(Boolean);
    await save({ highlights });
    $('highlightDialog').close();
    if (paused && !snapshot && lines.length)
      scheduleSearch({ before: lastID() + 1, until: page?.until || lastID() });
  });
  document.addEventListener('keydown', (e) => {
    if (e.key === 'F3' && !document.querySelector('dialog[open]')) {
      e.preventDefault();
      if (!$('filter').disabled) $('filter').focus();
      if ($('filter').value) moveMatch(e.shiftKey ? -1 : 1);
    }
    if (e.key === 'Escape' && paused && !document.querySelector('dialog[open]') && !e.defaultPrevented)
      resume();
  });
  pagination();
}
