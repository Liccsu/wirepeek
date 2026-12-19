// Keep page zero anchored to the trigger while the postlude grows.
// Negative pages can have a short first page, never overlapping page zero.
const origin = c => c.before <= 300 ? 0 : c.before - 150;
export function capturePageIndex(c, offset) {
  return Math.floor((offset - origin(c)) / 301);
}
export function capturePage(c, index) {
  const start = origin(c) + index * 301;
  const from = Math.max(0, start);
  const to = Math.min(c.lines.length, start + 301);
  return { lines: c.lines.slice(from, to), older: from > 0, newer: to < c.lines.length };
}
