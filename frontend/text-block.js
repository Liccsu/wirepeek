// Consume only a complete, cancelable text paste. Never trust a second
// WebView representation that has silently joined or truncated the lines.
export function pasteBlock(field, event, values, limit) {
  if (!event.cancelable || event.isComposing || !values.length) return false;
  const normalize = value => value.replace(/\r\n?/g, '\n');
  const block = normalize(values[0]);
  if (!block.includes('\n') || values.some(value => normalize(value) !== block)) return false;
  const start = field.selectionStart, end = field.selectionEnd;
  if (!Number.isInteger(start) || !Number.isInteger(end) || field.value.length - (end - start) + block.length > limit)
    return false;
  const expected = field.value.slice(0, start) + block + field.value.slice(end);
  field.setRangeText(block, start, end, 'end');
  return field.value === expected;
}
