import { coincidentSamples, receiveAxis, valueAxis, horizontalAxis } from './plot-axis.js';
import { changePoints, tracePath } from './plot-curve.js';
import { filterValues, normalizeFilter } from './plot-filter.js';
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
  // interval the engine omits hasDelta. Never infer continuity from labels.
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
      resetPlotOptions(target.plot);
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
    if ($('plotConnection').value === 'changes') next.plot.changesOnly = true;
    if ($('plotInterpolation').value === 'monotone') next.plot.interpolation = 'monotone';
    try {
      const filter = readFilter();
      if (filter.kind !== 'none') {
        if (!$('plotShowRaw').checked) filter.hideRaw = true;
        next.plot.filter = filter;
      }
    } catch (err) { return text('plotMessage', err.message); }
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
const path = (name, d) => $(name).setAttribute('d', d);
const filters = {
  mean:'滑动平均', weighted:'加权滑动平均', median:'中值滤波', trimmed:'去极值平均',
  ema:'指数平滑', kalman:'一维卡尔曼', cascade:'级联指数低通', butterworth:'二阶巴特沃斯低通', gaussian:'高斯滤波',
};

function filterFields() {
  const kind = $('plotFilter').value;
  $('plotWindowField').hidden = !['mean','weighted','median','trimmed'].includes(kind);
  $('plotWindow').min = kind === 'trimmed' ? '3' : '2';
  $('plotAlphaField').hidden = kind !== 'ema' && kind !== 'cascade';
  $('plotCutoffField').hidden = kind !== 'butterworth';
  $('plotSigmaField').hidden = kind !== 'gaussian';
  $('plotQField').hidden = $('plotRField').hidden = kind !== 'kalman';
  $('plotRawField').hidden = kind === 'none';
}

function resetPlotOptions({ filter = {}, interpolation, changesOnly } = {}) {
  $('plotConnection').value = changesOnly ? 'changes' : 'samples';
  $('plotInterpolation').value = interpolation || 'linear';
  $('plotFilter').value = filter.kind ?? 'none';
  $('plotWindow').value = String(filter.window ?? 5);
  $('plotAlpha').value = String(filter.alpha ?? 0.2);
  $('plotQ').value = String(filter.q ?? 0.01);
  $('plotR').value = String(filter.r ?? 0.1);
  $('plotCutoff').value = String(filter.cutoff ?? 5);
  $('plotSigma').value = String(filter.sigma ?? 3);
  $('plotShowRaw').checked = !filter.hideRaw;
  filterFields();
}

function readFilter() {
  return normalizeFilter({
    kind:$('plotFilter').value, window:Number($('plotWindow').value),
    alpha:Number($('plotAlpha').value), q:Number($('plotQ').value), r:Number($('plotR').value),
    cutoff:Number($('plotCutoff').value), sigma:Number($('plotSigma').value),
  });
}

function refilter() {
  filterFields();
  if (editing) return;
  const index = series && Number($('plotCursor').value);
  draw(index);
}

on('plotFilter','change',refilter);
on('plotShowRaw','change',refilter);
for (const id of ['plotWindow','plotAlpha','plotQ','plotR','plotCutoff','plotSigma']) on(id,'input',refilter);

// Keep all samples, search hits and the raw overlay when changing the line.
function drawTrace() {
  const { points, values, x, y, key } = series;
  const trend = $('plotConnection').value === 'changes';
  const trace = trend ? changePoints(points,values) : series;
  path('plotTrace',tracePath(trace.points,trace.values,x,y,$('plotInterpolation').value));
  text('plotKey',trend ? key + ' · 变化趋势（游标逐条读数）' : key);
  // Show the actual readings behind sparse trends, including skipped vertices.
  $('plotDots').setAttribute('opacity',trend ? '0.55' : '1');
}

for (const id of ['plotConnection','plotInterpolation']) on(id,'change',() => {
  if (series) drawTrace();
});

function label(x, y, value, anchor) {
  const el = document.createElementNS('http://www.w3.org/2000/svg','text');
  el.setAttribute('x',x);
  el.setAttribute('y',y);
  el.setAttribute('text-anchor',anchor);
  el.textContent = value;
  return el;
}

function layout() {
  const graph = $('plotGraph');
  const width = graph.clientWidth || 800, height = graph.clientHeight || 250;
  graph.setAttribute('viewBox', '0 0 ' + width + ' ' + height);
  const { points, faults, times, threshold, values, overlay, vertical } = series;
  const longest = Math.max(...vertical.ticks.map(t=>t.label.length));
  const left = Math.max(42, longest*8+22), right = width-18, top = 19, bottom = height-35;
  const horizontal = horizontalAxis(lane().lines, times, right-left, series.relativeDays);
  const x = i => left + (right-left)*horizontal.fraction(i);
  const y = v => bottom - (bottom-top)*((v-vertical.min)/(vertical.max-vertical.min));
  Object.assign(series,{x,y,top,bottom});
  const grid = [], ticks = [], labels = [];
  for (const t of vertical.ticks) {
    const yy = y(t.value);
    grid.push('M'+left+' '+yy+'H'+right);
    labels.push(label(left-10,yy+4,t.label,'end'));
  }
  // Leave enough room for the last label after clamping it to the SVG.
  const marks = horizontal.ticks.map(t=>{
    const xx = left+(right-left)*t.fraction, pad = 4*t.label.length+7;
    return { xx, pad, center:Math.max(pad,Math.min(width-pad,xx)), title:t.label };
  });
  const last = marks.at(-1);
  let edge = 0;
  for (const mark of marks) {
    const { xx, pad, center, title } = mark;
    if (center-pad < edge || (mark !== last && center+pad > last.center-last.pad)) continue;
    edge = center+pad;
    grid.push('M'+xx+' '+top+'V'+bottom);
    ticks.push('M'+xx+' '+bottom+'v5');
    labels.push(label(center,bottom+22,title,'middle'));
  }
  $('plotLabels').replaceChildren(...labels);
  path('plotGrid',grid.join(''));
  path('plotTicks','M'+left+' '+top+'V'+bottom+'H'+right+ticks.join(''));
  drawTrace();
  path('plotRaw',overlay ? tracePath(points,series.original,x,y) : '');
  // Dense traces remain a readable stroke. Always show isolated readings.
  path('plotDots',points.map((p,i)=>points.length*10 < right-left || (!p.join && !points[i+1]?.join)
    ? 'M'+x(p.index)+' '+y(values[i])+'h0' : '').join(''));
  path('plotFaults',faults.map(i=>'M'+x(i)+' '+top+'V'+bottom).join(''));
  path('plotLimit',threshold===null?'':'M'+left+' '+y(threshold)+'H'+right);
}

function marker() {
  const i = Number($('plotCursor').value);
  const { x, y, top, bottom, points, values } = series;
  const xx = x(points[i].index);
  path('plotHere','M'+xx+' '+top+'V'+bottom);
  $('plotPoint').setAttribute('cx',xx);
  $('plotPoint').setAttribute('cy',y(values[i]));
  $('plotPoint').setAttribute('visibility','visible');
}

// Layout can change after showModal(), while held, or on a DPI change.
const graphSize = new ResizeObserver(() => {
  if (series && $('plotDialog').open) {
    layout();
    marker();
  }
});
graphSize.observe($('plotGraph'));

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
  for (const name of ['plotTrace','plotRaw','plotLimit','plotFaults','plotDots','plotHere','plotGrid','plotTicks']) path(name, '');
  $('plotLabels').replaceChildren();
  $('plotPoint').setAttribute('visibility','hidden');
  $('plotRawLegend').hidden = $('plotLimitLegend').hidden = $('plotFaultLegend').hidden = true;
  text('plotKey','');
  text('plotAxis','');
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
  const display = value => value + (unit ? ' ' + unit : '');
  const filtered = series.filter.kind !== 'none';
  const result = series.values[Number($('plotCursor').value)];
  text('plotReading', ['行 ' + p.id, $('plotField').value.trim() + ' = ' + display(p.value),
    filtered && '滤波 ' + display(Number(result.toPrecision(8))),
    at, row.gap && '缺失 ' + row.gap + ' B', row.trigger && '触发 #' + row.trigger].filter(Boolean).join(' · '));
  marker();
}

function draw(index) {
  const name = $('plotField').value.trim();
  const raw = $('plotThreshold').value.trim(), threshold = raw ? numeric(raw) : null;
  if (raw && threshold === null) return clear('请输入有效的十进制阈值或留空');
  const source = lane();
  if (!source) return clear('');
  if ($('plotSuffix').checked && !units.has(suffix())) return clear('请从列表选择可识别的单位');
  let filter;
  try { filter = readFilter(); } catch (err) { return clear(err.message); }
  const clock = receiveAxis(source.lines,source.clocks,source.regression);
  const { regression, relativeDays } = clock;
  series = plotSeries(source.lines, source.clocks, name, threshold, regression, suffix());
  const { points, faults, count } = series;
  if (!points.length) return clear('未找到可绘制的字段。支持 temp=23.5、temp=23.5°C 或 speed: -2，跳过重复字段及分片。');
  // One receive can contain every sample but not every unrelated row.
  const sameTime = clock.sameTime || (clock.times && points.length > 1 &&
    clock.times[points[0].index] === clock.times[points.at(-1).index]);
  const coincident = !sameTime && clock.times && coincidentSamples(points, clock.times);
  const times = sameTime || coincident ? undefined : clock.times;
  const values = filterValues(points,filter);
  const enabled = filter.kind !== 'none', overlay = enabled && $('plotShowRaw').checked;
  const original = points.map(p=>p.value);
  // A Butterworth step response may extend beyond both raw extrema.
  const scale = overlay ? [...values,...original] : [...values];
  if (threshold !== null) scale.push(threshold);
  const vertical = valueAxis(Math.min(...scale),Math.max(...scale));
  Object.assign(series,{ times, relativeDays, filter, original, values, threshold, overlay, vertical });
  const mixed = points.some(p => p.unit !== points[0].unit);
  const unit = mixed ? '' : points[0].unit || $('plotUnit').value.trim();
  const hint = filter.kind === 'gaussian' ? '延迟 ' + Math.ceil(3*filter.sigma) + ' 点' :
    filter.kind === 'butterworth' ? '可能过冲' : '';
  series.key = [name,unit,filters[filter.kind],hint].filter(Boolean).join(' · ');
  text('plotAxis',times ? '主机接收时间' : sameTime ? '接收时间相同 · 原始行号' :
    coincident ? '同毫秒多条样本 · 原始行号' : '原始行号');
  $('plotRawLegend').hidden = !overlay;
  $('plotLimitLegend').hidden = threshold === null;
  $('plotFaultLegend').hidden = !faults.length;
  if (threshold !== null) text('plotLimitLegend','阈值 '+threshold);
  text('plotStatus', ['行 ' + source.lines[0].id + ' – ' + source.lines.at(-1).id, points.length + ' 个样本 / ' + count + ' 行',
    !mixed && '原值 ' + Math.min(...original) + ' 至 ' + Math.max(...original),
    mixed && '单位变化处断线，数值未换算', faults.length && '故障 ' + faults.length, source.partialStart && '已跳过可能不完整的首行',
    regression && '时钟回拨，仅显示散点'].filter(Boolean).join(' · '));
  const cursor = $('plotCursor');
  $('plotFind').disabled = false;
  cursor.disabled = false;
  cursor.max = String(points.length - 1);
  cursor.value = index == null ? cursor.max : String(Math.min(index,points.length-1));
  layout();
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
  editing = false;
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
  const { points, values, x, y } = series;
  let closest = 0;
  for (let i = 1; i < points.length; i++) {
    const dx = Math.abs(x(points[i].index) - point.x);
    const best = Math.abs(x(points[closest].index) - point.x);
    if (dx < best || (dx === best && Math.abs(y(values[i])-point.y) < Math.abs(y(values[closest])-point.y))) closest = i;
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
  resetPlotOptions();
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
