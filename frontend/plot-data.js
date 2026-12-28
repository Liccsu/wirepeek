// Only accept complete, finite decimal values. Thresholds stay unitless.
export function numeric(raw) {
  if (raw.length > 64 || !/^[+-]?(?:\d+(?:\.\d*)?|\.\d+)(?:[eE][+-]?\d+)?$/.test(raw)) return null;
  const n = Number(raw);
  if (!Number.isFinite(n) || (Number.isInteger(n) && !Number.isSafeInteger(n))) return null;
  if (n === 0 && /[1-9]/.test(raw.split(/[eE]/)[0])) return null;
  return n;
}

// Leave a following assignment for the next match when a value is missing.
const token = /(?:^|[\s,;])([A-Za-z_][A-Za-z0-9_.-]{0,47})[ \t]*[:=](?:(?=[ \t]+[A-Za-z_][A-Za-z0-9_.-]{0,47}[ \t]*[:=])|[ \t]*([^\s,;]*))/g;

// Recognize literal suffixes without guessing a scale or converting units.
export const units = new Set('°C ℃ C °F ℉ F K % µV μV uV mV V kV nA µA μA uA mA A mW W kW Ω kΩ MΩ Hz kHz MHz GHz ns µs μs us ms s rpm mm cm m Pa kPa MPa bar dB dBm'.split(' '));

function measurements(text, required, key, seen = new Set()) {
  const values = new Map();
  if (required && !units.has(required)) return values;
  for (const [, name, raw = ''] of text.matchAll(token)) {
    if (key !== undefined && name !== key) continue;
    // Reject duplicates even when only one assignment has the requested unit.
    if (seen.has(name)) {
      values.delete(name);
      continue;
    }
    seen.add(name);
    if (raw.length > 64 + 16) continue;
    const unit = raw.match(/[a-zA-Z°℃℉%µμΩ]+$/u)?.[0] ?? '';
    if ((required && unit !== required) || (unit && !units.has(unit))) continue;
    const value = numeric(raw.slice(0, raw.length - unit.length));
    if (value !== null) values.set(name, { value, unit });
  }
  return values;
}

export function fields(text, unit = '') {
  const values = new Map();
  for (const [name, point] of measurements(text, unit)) values.set(name, point.value);
  return values;
}

export function selectedMeasurement(text, selection, offset, required = '') {
  if (!selection || selection.length > 128) return null;
  const value = selection.trim();
  for (const match of text.matchAll(token)) {
    const [part, field] = match;
    const start = match.index + part.indexOf(field);
    if (offset !== undefined && offset + selection.length - selection.trimStart().length !== start) continue;
    if (value !== field && value !== part.replace(/^[\s,;]/, '')) continue;
    const point = measurements(text, required, field).get(field);
    return point ? { field, unit: point.unit } : null;
  }
  return null;
}

export function selectedField(text, selection, offset, unit = '') {
  return selectedMeasurement(text, selection, offset, unit)?.field ?? '';
}

export function isFragment(lines, i) {
  const prev = lines[i - 1];
  return lines[i].fragment || lines[i].continued || (prev?.continued && prev.id + 1 === lines[i].id);
}

export function plotSeries(lines, clocks, key, threshold, regression = false, unit = '') {
  const points = [], faults = [];
  const start = Math.max(0, lines.length - 400);
  let min = threshold, max = threshold, connected = false, timed = false;
  const seen = new Set();
  for (let i = start; i < lines.length; i++) {
    const row = lines[i], index = i - start;
    if (row.trigger) faults.push(index);
    // A row without this field is not a lost sample. Check every raw
    // transition, including those hidden between two readings.
    const at = clocks[i] || '';
    const time = at.startsWith('0001-01-01T') ? '' : at;
    if (row.clockBreak || row.gap || row.session || timed !== !!time ||
        (i > start && row.id !== lines[i - 1].id + 1)) connected = false;
    timed = !!time;
    if (isFragment(lines, i)) {
      connected = false;
      continue;
    }
    seen.clear();
    const point = measurements(row.text, unit, key, seen).get(key);
    if (!point) {
      // Reject an invalid, duplicate or explicitly filtered-out reading.
      if (seen.has(key)) connected = false;
      continue;
    }
    const { value } = point;
    const join = !regression && connected && points.at(-1).unit === point.unit;
    connected = true;
    min = min === null ? value : Math.min(min, value);
    max = max === null ? value : Math.max(max, value);
    points.push({ id:row.id, value, unit:point.unit, index, time, join });
  }
  return { points, count:lines.length - start, faults, min, max };
}

// Use the clock shown on the row, keeping the file's timezone and precision.
// A millisecond query selects a bucket, never a rounded or nearest instant.
export function timeMatches(clocks, query) {
  if (!/^(?:[01]\d|2[0-3]):[0-5]\d:[0-5]\d(?:\.\d{3})?$/.test(query)) return null;
  const hits = [];
  clocks.forEach((value, i) => {
    if (!value || value.startsWith('0001-01-01T')) return;
    const m = /^(?:\d{4}-\d\d-\d\dT)?(\d\d:\d\d:\d\d)(?:\.(\d{1,9}))?(?:Z|[+-]\d\d:\d\d)?$/.exec(value);
    if (!m || m[1] !== query.slice(0,8)) return;
    if (query.length === 8 || (m[2] ?? '').padEnd(3,'0').slice(0,3) === query.slice(9)) hits.push(i);
  });
  return hits;
}
