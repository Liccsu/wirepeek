import { activeProfile } from './send.js';
import { $, click, on, prefs, save, text } from './ui.js';
import { fields, isFragment, numeric, plotSeries, timeMatches, units } from './plot-data.js';

$('plotUnits').replaceChildren(...Array.from(units, unit => new Option(unit, unit)));
const suffix = () => $('plotSuffix').checked ? $('plotUnit').value.trim() : '';

let profile, saving = false;
let lanes = [], series, jump, selection = 0;
let live, timer, held = false, editing = false;

function stopTimer() {
  clearTimeout(timer);
  timer = undefined;
}

function hold(value) {
  held = value;
  text('plotHold', held ? '继续跟随' : '定格');
  if (held) stopTimer();
}

function primary(rows) {
  // Never retain the terminal's mutable delta array. Without a reliable
  // interval the engine omits hasDelta. Do not parse the display clock.
  const lines = rows.slice(-400).map(row => row.time && !row.hasDelta ? { ...row, clockBreak:true } : row);
  return { name:'主通道 · 实时', lines, clocks:lines.map(l => l.time), partialStart:lines[0]?.id > 1 };
}

export function closeLivePlot() {
  if (live && $('plotDialog').open) $('plotDialog').close();
}

function refresh() {
  stopTimer();
  if (!live || held || editing || !$('plotDialog').open) return;
  if (profile?.target !== activeProfile()) return closeLivePlot();
  const rows = live();
  if (!rows) return clear('终端正在回看，恢复实时显示后继续绘图');
  lanes = [bounded(primary(rows))];
  const first = candidates();
  if (!$('plotField').value) $('plotField').value = first;
  draw();
}

// Coalesce published frames only while a live graph is visible.
export function requestPlot() {
  if (live && !held && !editing && timer === undefined && $('plotDialog').open)
    timer = setTimeout(refresh, 200);
}

export function openLivePlot(currentRows, locate) {
  openPlot([primary(currentRows())], locate);
  live = currentRows;
  const target = activeProfile();
  if (target) {
    profile = { target };
    $('plotProfile').hidden = false;
    text('plotProfileName', '方案 · ' + target.name);
    $('forgetPlot').disabled = !target.plot;
    $('savePlot').disabled = false;
    if (target.plot) {
      $('plotField').value = target.plot.field;
      $('plotUnit').value = target.plot.unit;
      $('plotThreshold').value = target.plot.threshold;
      $('plotSuffix').checked = !!target.plot.suffix;
      candidates();
      draw();
    }
  }
  $('plotHold').hidden = false;
  hold(false);
}

async function savePreference(remove) {
  const state = profile;
  if (!state || saving || !$('plotDialog').open) return;
  const { target } = state;
  if (target !== activeProfile()) return text('plotMessage','方案已变化，请重新打开绘图');
  const next = { ...target };
  if (remove) delete next.plot;
  else {
    const field = $('plotField').value.trim(), unit = $('plotUnit').value.trim();
    const threshold = $('plotThreshold').value.trim();
    if (!/^[A-Za-z_][A-Za-z0-9_.-]{0,47}$/.test(field) || (threshold && numeric(threshold) === null))
      return text('plotMessage','请检查字段名称和阈值');
    next.plot = { field, unit, threshold };
    if ($('plotSuffix').checked) {
      if (!units.has(unit)) return text('plotMessage','请从列表选择可识别的单位');
      next.plot.suffix = true;
    }
  }
  saving = true;
  $('savePlot').disabled = $('forgetPlot').disabled = true;
  try {
    await save({ profiles: prefs.profiles.map(p => p === target ? next : p) });
    if (profile === state) {
      state.target = next;
      text('plotMessage', remove ? '已移除方案中的绘图设置' : '绘图设置已保存');
    }
  } catch (e) {
    if (profile === state) text('plotMessage', e.message || String(e));
    else throw e;
  } finally {
    saving = false;
    if (profile === state) {
      $('savePlot').disabled = false;
      $('forgetPlot').disabled = !state.target.plot;
    }
  }
}

click('savePlot', () => savePreference(false));
click('forgetPlot', () => savePreference(true));
click('plotHold', () => {
  if (!live) return;
  hold(!held);
  if (!held) refresh();
});
const lane = () => lanes[Number($('plotLane').value)];
const x = index => series.count === 1 ? 400 : 10 + 780 * index / (series.count - 1);
const y = value => series.min === series.max ? 116 : 218 - 204 * ((value - series.min) / (series.max - series.min));
const path = (name, d) => $(name).setAttribute('d', d);

let lastQuery = '';
function resetMatches() {
  lastQuery = '';
  text('plotMatches', '');
}

function sampleClock(p) {
  return p.time || (p.id === lane().triggerId ? lane().triggerClock : '');
}

function findTime() {
  if (!series || !$('plotDialog').open) return;
  if (live) hold(true);
  const query = $('plotTime').value;
  const hits = timeMatches(series.points.map(sampleClock), query);
  if (!hits?.length) {
    selection++; // Cancel any pending reveal, including a search of the live buffer.
    $('plotJump').disabled = true;
    resetMatches();
    text('plotMatches', hits ? '未找到对应样本，游标未移动' : '时间格式应为 HH:mm:ss 或 HH:mm:ss.SSS');
    return;
  }
  const cursor = $('plotCursor');
  const next = lastQuery === query ? (hits.indexOf(Number(cursor.value)) + 1) % hits.length : 0;
  cursor.value = String(hits[next]);
  read();
  lastQuery = query;
  text('plotMatches', (next + 1) + ' / ' + hits.length + (hits.length > 1 ? ' · 再次查找下一条' : ''));
}

click('plotFind', findTime);
on('plotTime', 'input', () => {
  resetMatches();
  if (!series) return;
  if (live) hold(true);
  selection++;
  $('plotJump').disabled = true;
  if (!$('plotTime').value) read();
});
on('plotTime', 'keydown', e => {
  if (e.key !== 'Enter' || e.isComposing) return;
  e.preventDefault();
  findTime();
});

function clear(message) {
  resetMatches();
  $('plotFind').disabled = true;
  selection++;
  $('plotJump').disabled = true;
  series = null;
  for (const name of ['plotTrace','plotLimit','plotFaults','plotDots','plotHere']) path(name, '');
  $('plotCursor').disabled = true;
  text('plotStatus', message);
  text('plotReading', '');
}

function read() {
  resetMatches();
  const p = series?.points[Number($('plotCursor').value)];
  if (!p) return;
  selection++;
  $('plotJump').disabled = !jump;
  const unit = p.unit || $('plotUnit').value.trim();
  const clock = sampleClock(p);
  const at = clock ? '主机接收 ' + clock : '主机时间未知';
  const row = lane().lines[p.index];
  text('plotReading', ['行 ' + p.id, $('plotField').value.trim() + ' = ' + p.value + (unit ? ' ' + unit : ''),
    at, row.gap && '缺失 ' + row.gap + ' B', row.trigger && '触发 #' + row.trigger].filter(Boolean).join(' · '));
  path('plotHere', 'M' + x(p.index) + ' 4V228');
}

function draw() {
  const name = $('plotField').value.trim();
  const raw = $('plotThreshold').value.trim(), threshold = raw ? numeric(raw) : null;
  if (raw && threshold === null) return clear('请输入有效的十进制阈值或留空');
  const source = lane();
  if (!source) return clear('');
  if ($('plotSuffix').checked && !units.has(suffix())) return clear('请从列表选择可识别的单位');
  series = plotSeries(source.lines, source.clocks, name, threshold, source.regression, suffix());
  const { points, faults, min, max, count } = series;
  if (!points.length) return clear('未找到可绘制的字段。支持 temp=23.5、temp=23.5°C 或 speed: -2，跳过重复字段及分片。');
  path('plotTrace', points.map(p => (p.join ? 'L' : 'M') + x(p.index) + ' ' + y(p.value)).join(''));
  path('plotDots', points.map(p => 'M' + x(p.index) + ' ' + y(p.value) + 'h0').join(''));
  path('plotFaults', faults.map(i => 'M' + x(i) + ' 4V228').join(''));
  path('plotLimit', threshold === null ? '' : 'M10 ' + y(threshold) + 'H790');
  const mixed = points.some(p => p.unit !== points[0].unit);
  text('plotStatus', ['行 ' + source.lines[0].id + ' – ' + source.lines.at(-1).id, points.length + ' 个样本 / ' + count + ' 行',
    '纵轴 ' + min + ' 至 ' + max, mixed && '单位变化处断线，数值未换算', '故障 ' + faults.length, source.partialStart && '首行前缀不明，已跳过', source.regression && '时钟回拨，仅显示散点'].filter(Boolean).join(' · '));
  const cursor = $('plotCursor');
  $('plotFind').disabled = false;
  cursor.disabled = false;
  cursor.max = String(points.length - 1);
  cursor.value = cursor.max;
  read();
}

function candidates() {
  const names = new Set();
  const rows = lane().lines, unit = suffix();
  for (const [i,row] of rows.entries()) {
    if (isFragment(rows, i)) continue;
    for (const key of fields(row.text, unit).keys()) {
      names.add(key);
      if (names.size >= 64) break;
    }
    if (names.size >= 64) break;
  }
  $('plotChoices').replaceChildren(...Array.from(names, n => new Option(n,n)));
  return names.values().next().value ?? '';
}

function choose() {
  $('plotSuffix').checked = false;
  $('plotUnit').value = $('plotThreshold').value = '';
  $('plotField').value = candidates();
  draw();
}

// Hit-test in SVG coordinates so zoom and panel width do not change the row.
on('plotGraph', 'click', e => {
  if (!series?.points.length) return;
  const graph = $('plotGraph');
  const matrix = graph.getScreenCTM();
  if (!matrix) return;
  const point = new DOMPoint(e.clientX, e.clientY).matrixTransform(matrix.inverse());
  const points = series.points;
  let closest = 0;
  for (let i = 1; i < points.length; i++) {
    if (Math.abs(x(points[i].index) - point.x) < Math.abs(x(points[closest].index) - point.x)) closest = i;
  }
  if (live) hold(true);
  $('plotCursor').value = String(closest);
  read();
});

click('plotJump', async () => {
  const dialog = $('plotDialog'), button = $('plotJump');
  const sample = series?.points[Number($('plotCursor').value)];
  if (!dialog.open || !sample || !jump || button.disabled) return;
  if (live) hold(true);
  const request = ++selection;
  button.disabled = true;
  const current = () => dialog.open && selection === request;
  try {
    const reveal = await jump(lane().lines[sample.index], Number($('plotLane').value));
    if (!current()) return;
    dialog.close();
    reveal();
  } catch (e) {
    if (current()) text('plotStatus', e.message || String(e));
    else if (request === selection) throw e;
  } finally {
    if (current()) button.disabled = false;
  }
});

on('plotLane', 'change', choose);
on('plotCursor', 'input', () => {
  if (live) hold(true);
  read();
});
for (const id of ['plotThreshold','plotField','plotUnit','plotSuffix']) on(id,'input', () => {
  editing = true;
  if (id === 'plotUnit' || id === 'plotSuffix') candidates();
  clear('点击绘图应用设置');
});
click('plotApply', () => {
  editing = false;
  if (live && !held) refresh();
  else draw();
});
on('plotDialog','close', () => {
  if ($('plotDialog').open) return;
  stopTimer();
  live = null;
  profile = null;
  jump = null;
  lanes = [];
  clear('');
  $('plotChoices').replaceChildren();
  $('plotLane').replaceChildren();
  $('plotTime').value = '';
  $('plotField').value = $('plotUnit').value = $('plotThreshold').value = '';
});

function bounded(s) {
  const lines = s.lines.slice(-400);
  const cut = s.lines.length - lines.length;
  const partial = cut ? s.lines[cut - 1].continued : s.partialStart;
  if (partial && lines.length) lines[0] = { ...lines[0], text:'' };
  return { ...s, lines, clocks:(s.clocks ?? []).slice(cut), partialStart:!!partial };
}

export function openPlot(sources, locate, selected) {
  $('plotTime').value = '';
  profile = null;
  $('plotProfile').hidden = true;
  text('plotProfileName','');
  text('plotMessage','');
  jump = locate;
  stopTimer();
  live = null;
  editing = false;
  $('plotHold').hidden = true;
  lanes = sources.map(bounded);
  $('plotLane').replaceChildren(...lanes.map((s,i) => new Option(s.name,String(i))));
  $('plotLane').value = String(Math.max(0, lanes.findIndex(s => s.lines.length)));
  choose();
  if (selected) {
    $('plotField').value = selected.field;
    $('plotUnit').value = selected.unit;
    $('plotSuffix').checked = !!selected.unit;
    candidates();
    draw();
  }
  $('plotDialog').showModal();
}
