// Text telemetry only. Do not infer units or parse a numeric prefix out of
// a malformed value. All bounds here are independent of the receive engine.
export function numeric(raw) {
  if (raw.length > 64 || !/^[+-]?(?:\d+(?:\.\d*)?|\.\d+)(?:[eE][+-]?\d+)?$/.test(raw)) return null;
  const n = Number(raw);
  if (!Number.isFinite(n) || (Number.isInteger(n) && !Number.isSafeInteger(n))) return null;
  if (n === 0 && /[1-9]/.test(raw.split(/[eE]/)[0])) return null;
  return n;
}

// Leave a following assignment for the next match when a value is missing.
const token = /(?:^|[\s,;])([A-Za-z_][A-Za-z0-9_.-]{0,47})[ \t]*[:=](?:(?=[ \t]+[A-Za-z_][A-Za-z0-9_.-]{0,47}[ \t]*[:=])|[ \t]*([^\s,;]*))/g;

// A literal suffix is opt-in. A number without it is a different series.
export const units = new Set('°C ℃ °F ℉ K % µV μV uV mV V kV nA µA μA uA mA A mW W kW Ω kΩ MΩ Hz kHz MHz GHz ns µs μs us ms s rpm mm cm m Pa kPa MPa bar dB dBm'.split(' '));

export function selectedField(text, selection, offset, unit = '') {
  if (!selection || selection.length > 128) return '';
  const value = selection.trim();
  const known = fields(text, unit);
  for (const match of text.matchAll(token)) {
    const [part, name] = match;
    const start = match.index + part.indexOf(name);
    if (offset !== undefined && offset + selection.length - selection.trimStart().length !== start) continue;
    if (known.has(name) && (value === name || value === part.replace(/^[\s,;]/, ''))) return name;
  }
  return '';
}

export function selectedMeasurement(text, selection, offset) {
  if (!selection || selection.length > 128) return null;
  const name = selection.trim().match(/^[A-Za-z_][A-Za-z0-9_.-]{0,47}/)?.[0];
  if (!name) return null;
  for (const [, field, raw = ''] of text.matchAll(token)) {
    if (name !== field) continue;
    const unit = raw.match(/[a-zA-Z°℃℉%µμΩ]+$/u)?.[0] ?? '';
    if (unit && !units.has(unit)) return null;
    return selectedField(text, selection, offset, unit) ? { field, unit } : null;
  }
  return null;
}

export function fields(text, unit = '') {
  const values = new Map(), seen = new Set();
  if (unit && !units.has(unit)) return values;
  for (const [, name, raw = ''] of text.matchAll(token)) {
    if (seen.has(name)) {
      values.delete(name);
      continue;
    }
    seen.add(name);
    if (unit && !raw.endsWith(unit)) continue;
    const value = numeric(unit ? raw.slice(0,-unit.length) : raw);
    if (value !== null) values.set(name, value);
  }
  return values;
}

export function isFragment(lines, i) {
  const prev = lines[i - 1];
  return lines[i].continued || (prev?.continued && prev.id + 1 === lines[i].id);
}

export function plotSeries(lines, clocks, key, threshold, regression = false, unit = '') {
  const points = [], faults = [];
  const start = Math.max(0, lines.length - 400);
  let min = threshold, max = threshold;
  for (let i = start; i < lines.length; i++) {
    const row = lines[i], index = i - start;
    if (row.trigger) faults.push(index);
    if (isFragment(lines, i)) continue;
    const value = fields(row.text, unit).get(key);
    if (value === undefined) continue;
    const previous = points.at(-1);
    const at = clocks[i] || '';
    const time = at.startsWith('0001-01-01T') ? '' : at;
    const join = !regression && !row.clockBreak && !row.gap && !row.session && previous?.index === index - 1 &&
      previous.id + 1 === row.id && !!previous.time === !!time;
    min = min === null ? value : Math.min(min, value);
    max = max === null ? value : Math.max(max, value);
    points.push({ id:row.id, value, index, time, join });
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
