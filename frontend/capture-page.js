// Keep page zero anchored to the trigger while the postlude grows.
// Negative pages can have a short first page, never overlapping page zero.
export function capturePage(c, index) {
  const start = (c.before <= 300 ? 0 : c.before - 150) + index * 301;
  const from = Math.max(0, start);
  const to = Math.min(c.lines.length, start + 301);
  return { lines: c.lines.slice(from, to), older: from > 0, newer: to < c.lines.length };
}
