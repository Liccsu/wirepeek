import assert from 'node:assert/strict';
import { test } from 'node:test';

const nodes = new Map();
function get(id) {
  if (!nodes.has(id)) nodes.set(id, {
    events: {}, value: '', open: false,
    addEventListener(name, handler) { this.events[name] = handler; },
    setCustomValidity(message) { this.error = message; },
    showModal() { this.open = true; },
    close() { this.open = false; },
  });
  return nodes.get(id);
}
globalThis.document = { documentElement: {}, getElementById: get };
globalThis.matchMedia = () => ({});
const calls = [];
let result;
globalThis.window = { mygo: { call(...args) { calls.push(args); return result; } } };
const { initSend } = await import('../frontend/send.js');
const input = get('sendText'), size = get('sendSize');
get('sendMode').value = 'ascii';
get('ending').value = 'lf';
initSend();

test('preview is available offline and never transmits or modifies the draft', async () => {
  input.value = 'status';
  get('ending').value = 'crlf';
  await input.events.input();
  assert.equal(size.textContent, '8 B');
  result = { bytes: 8, hex: '73 74 61 74 75 73 0D 0A' };
  await size.events.click();
  assert.deepEqual(calls, [['Terminal.PreviewSend', 'status', 'ascii', 'crlf']]);
  assert.equal(input.value, 'status');
  assert.equal(get('previewHex').textContent, result.hex);
  assert.equal(get('history').disabled, true);
  get('previewDialog').close();
});

test('local size and validity follow Go input limit, Unicode whitespace and line endings', async () => {
  input.value = '';
  await input.events.input();
  assert.equal(size.textContent, '2 B');
  input.value = '中'.repeat(21846);
  await input.events.input();
  assert.ok(input.error && size.disabled);
  get('sendMode').value = 'hex';
  input.value = '00\u0085FF';
  await get('sendMode').events.change();
  assert.equal(size.textContent, '2 B');
  assert.equal(size.disabled, false);
  for (const data of ['\ufeffFF', 'A', 'GG', '   ']) {
    input.value = data;
    await input.events.input();
    assert.ok(input.error && size.disabled);
  }
});

test('a format change invalidates pending and displayed bytes', async () => {
  input.value = 'status';
  get('sendMode').value = 'ascii';
  await get('sendMode').events.change();
  const pending = Promise.withResolvers();
  result = pending.promise;
  const preview = size.events.click();
  get('ending').value = 'raw';
  await get('ending').events.change();
  pending.resolve({ bytes: 7, hex: '73 74 61 74 75 73 0A' });
  await preview;
  assert.equal(get('previewHex').textContent, '');
  assert.match(get('previewSummary').textContent, /重新预览/);
  get('previewDialog').close();
  result = { bytes: 6, hex: '73 74 61 74 75 73' };
  await size.events.click();
  assert.equal(get('previewHex').textContent, result.hex);
  input.value = '';
  await input.events.input();
  assert.equal(get('previewHex').textContent, '');
  get('previewDialog').close();
});
