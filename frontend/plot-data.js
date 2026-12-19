// Text telemetry only. Do not infer units or parse a numeric prefix out of
// a malformed value. All bounds here are independent of the receive engine.
export function numeric(raw) {
  if (raw.length > 64 || !/^[+-]?(?:\d+(?:\.\d*)?|\.\d+)(?:[eE][+-]?\d+)?$/.test(raw)) return null;
  const n = Number(raw);
  if (!Number.isFinite(n) || (Number.isInteger(n) && !Number.isSafeInteger(n))) return null;
  if (n === 0 && /[1-9]/.test(raw.split(/[eE]/)[0])) return null;
  return n;
}

export function fields(text) {
  const values = new Map(), seen = new Set();
  // Leave a following assignment for the next match when a value is missing.
  const token = /(?:^|[\s,;])([A-Za-z_][A-Za-z0-9_.-]{0,47})[ \t]*[:=](?:(?=[ \t]+[A-Za-z_][A-Za-z0-9_.-]{0,47}[ \t]*[:=])|[ \t]*([^\s,;]*))/g;
  for (const [, name, raw = ''] of text.matchAll(token)) {
    if (seen.has(name)) {
      values.delete(name);
      continue;
    }
    seen.add(name);
    const value = numeric(raw);
    if (value !== null) values.set(name, value);
  }
  return values;
}

export function plotSeries(lines, clocks, key, threshold, regression = false) {
  const points = [], faults = [];
  const start = Math.max(0, lines.length - 400);
  let min = threshold, max = threshold;
  for (let i = start; i < lines.length; i++) {
    const row = lines[i], index = i - start;
    if (row.trigger) faults.push(index);
    if (row.continued || lines[i - 1]?.continued) continue;
    const value = fields(row.text).get(key);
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
