import assert from 'node:assert/strict';
import { test } from 'node:test';

const nodes = new Map();
function get(id) {
  if (!nodes.has(id)) nodes.set(id, {
    events: {}, value: '', open: false,
    addEventListener(name, handler) { this.events[name] = handler; },
    reportValidity() { return true; },
    setCustomValidity(message) { this.error = message; },
    setAttribute(name, value) { this[name] = value; }, focus() {}, setSelectionRange() {},
    showModal() { this.open = true; },
    close() { this.open = false; },
  });
  return nodes.get(id);
}
globalThis.document = { querySelector() { return null; }, documentElement: {}, getElementById: get };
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

test('CRC range and order follow preview, send, history and edited drafts', async () => {
  const { sendStatus } = await import('../frontend/send.js');
  const submit = (id) => get(id).events.submit({ preventDefault() {} });
  input.value = '01 03 00 00 00 0A';
  get('sendMode').value = 'hex';
  await get('sendMode').events.change();
  await get('crcButton').events.click();
  get('crcEnabled').checked = true;
  get('crcStart').value = '0';
  get('crcEnd').value = '';
  get('crcOrder').value = 'little';
  await submit('crcForm');
  assert.equal(size.textContent, '8 B');
  const option = { start: 0, end: null, order: 'little' };
  result = { bytes: 8, hex: '01 03 00 00 00 0A C5 CD' };
  await size.events.click();
  assert.deepEqual(calls.at(-1), ['Terminal.PreviewSendCRC', input.value, 'hex', 'raw', option]);
  assert.match(get('previewSummary').textContent, /C5 CD/);
  get('previewDialog').close();
  sendStatus(true, 42);
  await submit('sendForm');
  assert.deepEqual(calls.at(-1), ['Terminal.SendCRC', 42, '01 03 00 00 00 0A', 'hex', 'raw', option]);
  await get('crcButton').events.click();
  get('crcEnabled').checked = false;
  await submit('crcForm');
  input.value = '11';
  await input.events.input();
  await input.events.keydown({ key: 'ArrowUp', preventDefault() {} });
  assert.equal(size.textContent, '8 B');
  await input.events.keydown({ key: 'ArrowDown', preventDefault() {} });
  assert.equal(size.textContent, '1 B');
  await get('crcButton').events.click();
  get('crcEnabled').checked = true;
  get('crcStart').value = '0';
  get('crcEnd').value = '1';
  get('crcOrder').value = 'big';
  await submit('crcForm');
  assert.equal(size.textContent, '3 B');
  input.value = '';
  await input.events.input();
  assert.ok(input.error && size.disabled);
  const count = calls.length;
  await submit('sendForm');
  assert.equal(calls.length, count);
});

test('changing profile discards pending CRC edits and sends without the old checksum', async () => {
  const { resetSendOptions, sendStatus } = await import('../frontend/send.js');
  const submit = (id) => get(id).events.submit({ preventDefault() {} });
  get('sendMode').value = 'ascii';
  get('ending').value = 'raw';
  input.value = 'A';
  await get('crcButton').events.click();
  get('crcEnabled').checked = true;
  get('crcStart').value = '0';
  get('crcEnd').value = '';
  await submit('crcForm');
  assert.equal(size.textContent, '3 B');
  await get('crcButton').events.click();
  resetSendOptions();
  assert.equal(get('crcDialog').open, false);
  await submit('crcForm');
  input.value = 'B';
  await input.events.input();
  assert.equal(size.textContent, '1 B');
  result = { bytes: 1, hex: '42' };
  await size.events.click();
  assert.deepEqual(calls.at(-1), ['Terminal.PreviewSend', 'B', 'ascii', 'raw']);
  get('previewDialog').close();
  sendStatus(true, 42);
  await submit('sendForm');
  assert.deepEqual(calls.at(-1), ['Terminal.Send', 42, 'B', 'ascii', 'raw']);
});

test('switching targets drops drafts and history, including late successful writes', async () => {
  const { resetSendOptions, sendStatus } = await import('../frontend/send.js');
  sendStatus(true, 42);
  input.value = 'write A';
  const pending = Promise.withResolvers();
  result = pending.promise;
  const sending = get('sendForm').events.submit({ preventDefault() {} });
  get('historyDialog').showModal();
  get('profileDialog').showModal();
  resetSendOptions('B');
  pending.resolve();
  await sending;
  assert.equal(get('historyDialog').open, false);
  assert.equal(get('profileDialog').open, false);
  assert.equal(get('history').disabled, true);
  assert.equal(input.value, '');
  await input.events.keydown({ key: 'ArrowUp', preventDefault() {} });
  assert.equal(input.value, '');
});

test('explicit exchange uses a live preview once and displays a timeout receipt', async () => {
  const { sendStatus } = await import('../frontend/send.js');
  input.value = 'status';
  get('sendMode').value = 'ascii';
  get('ending').value = 'crlf';
  await input.events.input();
  sendStatus(true, 42);
  result = { bytes: 8, hex: '73 74 61 74 75 73 0D 0A' };
  await size.events.click();
  get('expectText').value = '^READY$';
  get('expectMode').value = 'regex';
  get('expectComplete').checked = true;
  get('expectTimeout').value = '1000';
  const count = calls.length;
  const pending = Promise.withResolvers();
  result = pending.promise;
  const start = () => get('exchangeButton').events.click();
  const run = start();
  await start();
  await get('sendForm').events.submit({ preventDefault() {} });
  assert.equal(calls.length, count + 1);
  assert.equal(calls.at(-1)[0], 'Terminal.Exchange');
  assert.equal(calls.at(-1)[1].connectionId, 42);
  assert.equal(calls.at(-1)[1].expect.regex, true);
  assert.equal(calls.at(-1)[1].completeOnly, true);
  pending.resolve({ sent: {bytes: 8}, elapsedMs: 1001, error: 'deadline', timeout: true,
    failure: { triggered: 2, suppressed: 1, truncated: true,
      captures: [{ id: 7, rule: 'HardFault', triggerId: 51 }],
      recent: [{ id: 52, partial: true, text: '<WAIT>', hex: '3c574149543e' }] } });
  await run;
  assert.match(get('exchangeResult').textContent, /8 B.*1001 ms.*超时.*未重发/);
  assert.match(get('exchangeResult').textContent, /1000 ms.*新增快照 2.*抑制 1/);
  assert.match(get('exchangeResult').textContent, /#7.*HardFault.*51/);
  assert.match(get('exchangeResult').textContent, /52.*未结束.*<WAIT>/);
  assert.match(get('exchangeResult').textContent, /已截取/);
  assert.equal(get('exchangeHex').textContent, '52 · 3C 57 41 49 54 3E');
  await start();
  assert.equal(calls.length, count + 1);
  get('previewDialog').close();
});

test('disconnect invalidates an armed exchange even after reconnect', async () => {
  const { sendStatus } = await import('../frontend/send.js');
  input.value = 'status';
  await input.events.input();
  result = { bytes: 8, hex: '73 74 61 74 75 73 0D 0A' };
  await size.events.click();
  const count = calls.length;
  sendStatus(false);
  sendStatus(true, 42);
  await get('exchangeButton').events.click();
  assert.equal(calls.length, count);
  get('previewDialog').close();
});

test('a new connection invalidates a preview even without a disconnected poll', async () => {
  const { sendStatus } = await import('../frontend/send.js');
  sendStatus(true, 42);
  input.value = 'status';
  await input.events.input();
  result = { bytes: 8, hex: '73 74 61 74 75 73 0D 0A' };
  await size.events.click();
  const count = calls.length;
  sendStatus(true, 43);
  await get('exchangeButton').events.click();
  assert.equal(calls.length, count);
  get('previewDialog').close();
});

async function beginSeries() {
  const { sendStatus } = await import('../frontend/send.js');
  sendStatus(true, 81);
  input.value = 'status';
  get('sendMode').value = 'ascii';
  get('ending').value = 'crlf';
  await input.events.input();
  result = { bytes: 8, hex: '73 74 61 74 75 73 0D 0A' };
  await size.events.click();
  assert.equal(get('periodic').checked, false);
  get('exchange').open = true;
  get('periodic').checked = true;
  await get('periodic').events.change();
  get('expectTimeout').value = '1000';
  get('periodCount').value = '3';
  get('periodDelay').value = '100';
  get('expectText').value = '^READY$';
  return calls.length;
}
const success = { sent: { bytes: 8 }, elapsedMs: 2, match: { line: { id: 5, text: 'READY' } } };
const turn = () => new Promise(setImmediate);

test('periodic queries wait after each match and never overlap or burst', async (t) => {
  t.mock.timers.enable({ apis: ['setTimeout'] });
  const n = await beginSeries();
  const pending = Promise.withResolvers();
  result = pending.promise;
  const run = get('exchangeButton').events.click();
  t.mock.timers.tick(10000);
  await turn();
  assert.equal(calls.length, n + 1);
  result = success;
  pending.resolve(success);
  await turn();
  t.mock.timers.tick(99);
  await turn();
  assert.equal(calls.length, n + 1);
  t.mock.timers.tick(5000);
  await turn();
  assert.equal(calls.length, n + 2);
  t.mock.timers.tick(100);
  await run;
  assert.deepEqual(calls.slice(n), Array(3).fill(calls[n]));
  assert.equal(calls[n][1].connectionId, 81);
  assert.equal(get('exchangeButton').disabled, true);
  get('previewDialog').close();
});

test('partial write, timeout and IPC failure each terminate a series', async () => {
  for (const reply of [{...success, sent: {bytes: 2}}, {sent: {bytes:8}, error:'deadline', timeout:true}, null]) {
    const n = await beginSeries();
    result = reply;
    await get('exchangeButton').events.click();
    assert.equal(calls.length, n + 1);
    assert.equal(get('stopQueries').hidden, true);
    get('previewDialog').close();
  }
});

test('stop during a wait, close, disconnect and peer change prevent any later writes', async () => {
  const { sendStatus } = await import('../frontend/send.js');
  for (const action of ['waiting', 'delay', 'close', 'disconnect', 'replace']) {
    const n = await beginSeries();
    const pending = Promise.withResolvers();
    result = action === 'waiting' ? pending.promise : success;
    const run = get('exchangeButton').events.click();
    await turn();
    if (action === 'close') {
      get('previewDialog').close();
      await get('previewDialog').events.close();
    } else if (action === 'disconnect') {
      sendStatus(false);
      sendStatus(true, 81);
    } else if (action === 'replace') sendStatus(true, 82);
    else await get('stopQueries').events.click();
    pending.resolve(success);
    await run;
    assert.equal(calls.length, n + 1, action);
    get('previewDialog').close();
  }
});

test('period bounds fail closed before writing, even without native form validation', async () => {
  for (const [count, delay] of [[1, 100], [1001, 100], [2.5, 100], [2, 99], [2, 60001], [2, 100.1]]) {
    const n = await beginSeries();
    get('periodCount').value = String(count);
    get('periodDelay').value = String(delay);
    result = success;
    await get('exchangeButton').events.click();
    assert.equal(calls.length, n);
    get('previewDialog').close();
  }
});

test('collapse and hidden document prevent another scheduled query', async (t) => {
  t.mock.timers.enable({ apis: ['setTimeout'] });
  for (const action of ['collapse', 'hidden']) {
    const n = await beginSeries();
    result = success;
    const run = get('exchangeButton').events.click();
    await turn();
    if (action === 'collapse') {
      get('exchange').open = false;
      await get('exchange').events.toggle();
      get('exchange').open = true;
    } else document.hidden = true;
    t.mock.timers.tick(1000);
    await run;
    document.hidden = false;
    assert.equal(calls.length, n + 1);
    get('previewDialog').close();
  }
});

async function addStep(data, pattern) {
  const { sendStatus } = await import('../frontend/send.js');
  sendStatus(true, 91);
  input.value = data;
  get('sendMode').value = 'ascii';
  get('ending').value = 'raw';
  await input.events.input();
  result = { bytes: data.length, hex: Buffer.from(data).toString('hex') };
  await size.events.click();
  get('exchange').open = true;
  get('expectText').value = pattern;
  get('expectMode').value = 'text';
  get('expectTimeout').value = '500';
  result = undefined;
  await get('addStep').events.click();
}

test('staged commands retain separate assertions and run only in explicit order', async () => {
  const n = calls.length;
  await addStep('A','READY');
  await addStep('B','DONE');
  assert.ok(calls.slice(n).every(([m]) => ['Terminal.ValidateExchange', 'Terminal.PreviewSend'].includes(m)));
  assert.match(get('stepList').textContent, /READY[\s\S]+DONE/);
  get('expectText').value = 'changed';
  result = { ...success, sent:{ bytes: 1 } };
  const run = get('runSteps').events.click();
  await get('runSteps').events.click();
  await run;
  const sent = calls.slice(n).filter(([m]) => m === 'Terminal.Exchange');
  assert.deepEqual(sent.map(([,r]) => [r.command.data,r.expect.text,r.connectionId]), [['A','READY',91],['B','DONE',91]]);
  assert.equal(get('runSteps').disabled, true);
  get('previewDialog').close();
});

test('failed step prevents every subsequent write; replacement clears pending steps', async () => {
  await addStep('A','READY');
  await addStep('B','DONE');
  const n = calls.length;
  result = { sent: {bytes:1}, error:'deadline', timeout:true };
  await get('runSteps').events.click();
  assert.equal(calls.length,n+1);
  assert.match(get('exchangeResult').textContent,/1\/2.*超时/);
  get('previewDialog').close();
  await addStep('C','OK');
  const { sendStatus } = await import('../frontend/send.js');
  sendStatus(true,92);
  assert.equal(get('stepList').textContent,'');
  assert.equal(get('runSteps').disabled,true);
  get('previewDialog').close();
});

test('a late successful first step cannot resume a stopped or replaced sequence', async () => {
  const { sendStatus } = await import('../frontend/send.js');
  for (const replace of [false, true]) {
    await addStep('A','READY');
    await addStep('B','DONE');
    const n = calls.length;
    const pending = Promise.withResolvers();
    result = pending.promise;
    const run = get('runSteps').events.click();
    if (replace) sendStatus(true, 93);
    else await get('stopQueries').events.click();
    pending.resolve({ ...success, sent: {bytes: 1} });
    await run;
    assert.equal(calls.length, n + 1);
    assert.equal(get('stepList').textContent,'');
    get('previewDialog').close();
  }
});

test('queue limits apply to both step count and encoded bytes', async () => {
  for (let i = 0; i < 16; i++) await addStep('A',String(i));
  assert.equal(get('addStep').disabled, true);
  const n = calls.length;
  await get('addStep').events.click();
  assert.equal(calls.length, n);
  await get('clearSteps').events.click();
  await addStep('A'.repeat(65536),'FIRST');
  await addStep('AB','SECOND');
  await addStep('C','REJECTED');
  assert.match(get('stepList').textContent,/SECOND/);
  assert.doesNotMatch(get('stepList').textContent,/REJECTED/);
  await get('clearSteps').events.click();
  get('previewDialog').close();
});

test('GBK length and preview use wire bytes and discard stale measurements', async () => {
  const { resetSendOptions } = await import('../frontend/send.js');
  resetSendOptions();
  const stale = Promise.withResolvers();
  result = stale.promise;
  get('sendMode').value = 'gbk';
  get('ending').value = 'raw';
  input.value = '中文';
  await input.events.input();
  assert.deepEqual(calls.at(-1), ['Terminal.SendLength', '中文', 'gbk', 'raw']);
  input.value = '中';
  await input.events.input();
  result = 2;
  stale.resolve(4);
  await new Promise(setImmediate);
  assert.equal(size.textContent, '2 B');
  result = { bytes: 2, hex: 'D6 D0' };
  await size.events.click();
  assert.match(get('previewSummary').textContent, /^GBK · RAW · 2 B/);
  assert.deepEqual(calls.at(-1), ['Terminal.PreviewSend', '中', 'gbk', 'raw']);
  get('previewDialog').close();
  result = Promise.reject(Error('unsupported'));
  input.value = '🧪';
  await input.events.input();
  await new Promise(setImmediate);
  assert.ok(input.error && size.disabled);
  get('sendMode').value = 'gb18030';
  result = 4;
  await get('sendMode').events.change();
  await new Promise(setImmediate);
  assert.equal(get('ending').value, 'raw');
  assert.equal(size.textContent, '4 B');
  assert.equal(input.error, '');
});

test('only crossing the HEX boundary selects a default ending', async () => {
  input.value = '41';
  for (const end of ['crlf', 'raw']) {
    get('ending').value = end;
    for (const mode of ['ascii', 'gbk', 'gb18030']) {
      get('sendMode').value = mode;
      await get('sendMode').events.change();
      assert.equal(get('ending').value, end);
    }
  }
  get('sendMode').value = 'hex';
  await get('sendMode').events.change();
  assert.equal(get('ending').value, 'raw');
  get('sendMode').value = 'gbk';
  await get('sendMode').events.change();
  assert.equal(get('ending').value, 'lf');
});

test('native input clipping cannot turn an oversized main draft into a sendable prefix', async () => {
  const { readFileSync } = await import('node:fs');
  const html = readFileSync(new URL('../frontend/index.html', import.meta.url), 'utf8');
  const cap = Number(html.match(/<textarea[^>]+id="sendText"[^>]+maxlength="(\d+)"/)?.[1]);
  // Native text fields may drop the entire last surrogate pair.
  const { sendStatus } = await import('../frontend/send.js');
  sendStatus(true, 101);
  get('sendMode').value = 'ascii';
  await get('sendMode').events.change();
  get('ending').value = 'raw';
  const mark = calls.length;
  const exact = 'X'.repeat(65536);
  for (const text of [exact + 'Y', exact + '😀', exact.repeat(2)]) {
    input.value = text.slice(0, cap).replace(/[\ud800-\udbff]$/, '');
    await input.events.input();
    await get('sendForm').events.submit({ preventDefault() {} });
    assert.equal(calls.length, mark, 'clipped draft reached IPC');
    assert.ok(size.disabled && input.error);
  }
  input.value = exact;
  await input.events.input();
  assert.equal(size.disabled, false);
  assert.equal(input.error, '');
  assert.equal(size.textContent, '65536 B');
  assert.equal(calls.length, mark);
});

test('multiline text insertion cannot send a concatenated command or an unintended empty line', async () => {
  const { resetSendOptions, sendStatus } = await import('../frontend/send.js');
  resetSendOptions();
  get('sendMode').value = 'ascii';
  await get('sendMode').events.change();
  get('ending').value = 'lf';
  sendStatus(true, 102);
  const submit = () => get('sendForm').events.submit({ preventDefault() {} });
  for (const source of ['paste', 'beforeinput', 'drop']) {
    input.value = 'old';
    await input.events.input();
    let prevented = false;
    const data = 'first\r\nsecond';
    await input.events[source]?.({
      data, clipboardData: { getData: () => data }, dataTransfer: { getData: () => data },
      preventDefault() { prevented = true; }
    });
    assert.equal(prevented, true, source);
    assert.match(input.error, /换行/);
    const mark = calls.length;
    await submit();
    await size.events.click();
    assert.equal(calls.length, mark);
    get('ending').value = 'crlf';
    await get('ending').events.change();
    await submit();
    assert.equal(calls.length, mark, 'format changes must not clear rejected insertion');
  }
  input.value = 'valid';
  await input.events.input();
  const mark = calls.length;
  await submit();
  assert.equal(calls.length, mark + 1);
  assert.deepEqual(calls.at(-1), ['Terminal.Send', 102, 'valid', 'ascii', 'crlf']);
});

test('multiline HEX paste treats CR and LF as whitespace, preserving byte order and the length cap', async () => {
  const { resetSendOptions, sendStatus } = await import('../frontend/send.js');
  resetSendOptions();
  get('sendMode').value = 'hex';
  await get('sendMode').events.change();
  sendStatus(true, 103);
  input.value = '01 FF';
  input.selectionStart = 3;
  input.selectionEnd = 5;
  let prevented = false;
  await input.events.paste?.({
    clipboardData: { getData: () => '02\r\n03' },
    preventDefault() { prevented = true; }
  });
  assert.ok(prevented);
  assert.equal(input.value, '01 02  03');
  assert.equal(size.textContent, '3 B');
  const mark = calls.length;
  await input.events.paste?.({
    clipboardData: { getData: () => '00\n'.repeat(24000) },
    preventDefault() {}
  });
  assert.ok(input.error && size.disabled);
  await get('sendForm').events.submit({ preventDefault() {} });
  assert.equal(calls.length, mark);
});

test('noncancelable sanitized input stays rejected until an actual edit', async () => {
  const { resetSendOptions, sendStatus } = await import('../frontend/send.js');
  resetSendOptions();
  get('sendMode').value = 'gbk';
  await get('sendMode').events.change();
  get('ending').value = 'lf';
  sendStatus(true, 104);
  await input.events.beforeinput({ data: 'A\nB', cancelable: false, preventDefault() {} });
  input.value = 'AB'; // the browser discarded LF despite preventDefault
  await input.events.input({ data: 'AB' });
  assert.equal(input.value, '');
  assert.match(input.error, /换行/);
  assert.equal(get('sendButton').disabled, true);
  assert.equal(size.title, input.error);
  const mark = calls.length;
  sendStatus(true, 104);
  get('sendMode').value = 'ascii';
  await get('sendMode').events.change();
  await get('sendForm').events.submit({ preventDefault() {} });
  assert.equal(calls.length, mark);
  input.value = 'AB';
  await input.events.input({ data: 'B' });
  assert.equal(input.error, '');
  assert.equal(get('sendButton').disabled, false);
  await get('sendForm').events.submit({ preventDefault() {} });
  assert.equal(calls.length, mark + 1);
});

test('history navigation cannot restore a rejected empty draft as a line-ending send', async () => {
  const { resetSendOptions, sendStatus } = await import('../frontend/send.js');
  resetSendOptions();
  get('sendMode').value = 'ascii';
  await get('sendMode').events.change();
  get('ending').value = 'lf';
  sendStatus(true, 105);
  input.value = 'previous';
  await input.events.input();
  await get('sendForm').events.submit({ preventDefault() {} });
  await input.events.paste({
    clipboardData: { getData: () => 'A\nB' }, preventDefault() {}
  });
  await input.events.keydown({ key: 'ArrowUp', preventDefault() {} });
  assert.equal(input.value, 'previous');
  assert.equal(input.error, '');
  await input.events.keydown({ key: 'ArrowDown', preventDefault() {} });
  assert.equal(input.value, '');
  assert.match(input.error, /换行/);
  const mark = calls.length;
  await get('sendForm').events.submit({ preventDefault() {} });
  assert.equal(calls.length, mark);
});

test('multiline rejection invalidates an in-flight preview even when its empty draft is unchanged', async () => {
  const { resetSendOptions, sendStatus } = await import('../frontend/send.js');
  resetSendOptions();
  get('sendMode').value = 'ascii';
  await get('sendMode').events.change();
  get('ending').value = 'lf';
  sendStatus(true, 106);
  assert.equal(input.value, '');
  const pending = Promise.withResolvers();
  result = pending.promise;
  const preview = size.events.click();
  const mark = calls.length;
  await input.events.paste({
    clipboardData: { getData: () => 'A\nB' }, preventDefault() {}
  });
  pending.resolve({ bytes: 1, hex: '0A' });
  await preview;
  assert.equal(get('previewHex').textContent, '');
  assert.equal(get('exchangeButton').disabled, true);
  await get('exchangeButton').events.click();
  await get('sendForm').events.submit({ preventDefault() {} });
  assert.equal(calls.length, mark);
  get('previewDialog').close();
});

test('a new beforeinput is a fresh edit if a rejected event did not produce input', async () => {
  const { resetSendOptions, sendStatus } = await import('../frontend/send.js');
  resetSendOptions();
  get('sendMode').value = 'ascii';
  await get('sendMode').events.change();
  sendStatus(true, 107);
  await input.events.beforeinput({ data: 'A\nB', cancelable: false, preventDefault() {} });
  assert.match(input.error, /换行/);
  await input.events.beforeinput({ data: 'C', preventDefault() {} });
  input.value = 'C';
  await input.events.input({ data: 'C' });
  assert.equal(input.error, '');
  assert.equal(get('sendButton').disabled, false);
});

async function prepareExpectation(mode = 'text') {
  const { resetSendOptions, sendStatus } = await import('../frontend/send.js');
  resetSendOptions();
  sendStatus(true, 109);
  input.value = 'A';
  get('sendMode').value = 'ascii';
  get('ending').value = 'raw';
  await input.events.input();
  result = { bytes: 1, hex: '41' };
  await size.events.click();
  get('exchange').open = true;
  get('expectMode').value = mode;
  get('expectTimeout').value = '500';
  get('expectComplete').checked = true;
  result = { ...success, sent: { bytes: 1 } };
  return get('expectText');
}

test('native clipping must not turn an oversized expectation into a valid 512-byte prefix', async () => {
  const { readFileSync } = await import('node:fs');
  const html = readFileSync(new URL('../frontend/index.html', import.meta.url), 'utf8');
  const cap = Number(html.match(/<input[^>]+id="expectText"[^>]+maxlength="(\d+)"/)?.[1]);
  const field = await prepareExpectation('regex');
  const exact = 'A'.repeat(512);
  const mark = calls.length;
  for (const data of [exact + '$', exact + '😀', exact.repeat(3), '中'.repeat(171)]) {
    field.value = data.slice(0, cap).replace(/[\ud800-\udbff]$/, '');
    await field.events.input?.();
    await get('addStep').events.click();
    await get('exchangeButton').events.click();
    assert.equal(calls.length, mark);
    assert.match(field.error, /512/);
  }
  field.value = exact;
  await field.events.input();
  await get('exchangeButton').events.click();
  assert.equal(field.error, '');
  assert.equal(calls.at(-1)[0], 'Terminal.Exchange');
  assert.equal(calls.at(-1)[1].expect.text, exact);
});

test('text and regex reject multiline expectations before staging or periodic queries', async () => {
  for (const mode of ['text', 'regex']) {
    const field = await prepareExpectation(mode);
    const mark = calls.length;
    for (const source of ['paste', 'drop', 'beforeinput']) {
      field.value = 'READY';
      await field.events.input?.();
      const data = 'RE\r\nADY';
      let prevented = false;
      await field.events[source]?.({ data, clipboardData: { getData: () => data },
        dataTransfer: { getData: () => data }, preventDefault() { prevented = true; } });
      assert.ok(prevented, source);
      assert.match(field.error, /换行/);
      assert.equal(field.value, '');
      await get('addStep').events.click();
      get('periodic').checked = true;
      get('periodCount').value = '2';
      get('periodDelay').value = '100';
      await get('exchangeButton').events.click();
      get('periodic').checked = false;
      assert.equal(calls.length, mark);
    }
  }
});

test('multiline HEX expectations preserve whitespace and enforce the raw byte limit', async () => {
  const field = await prepareExpectation('hex');
  const paste = data => field.events.paste?.({ clipboardData: { getData: () => data }, preventDefault() {} });
  field.value = '01 FF';
  field.selectionStart = 3;
  field.selectionEnd = 5;
  await paste('02\r\n03');
  assert.equal(field.value, '01 02  03');
  await get('addStep').events.click();
  assert.deepEqual(calls.at(-1)[1].expect, { text: '01 02  03', regex: false, hex: true });
  const mark = calls.length;
  field.selectionStart = 0;
  field.selectionEnd = field.value.length;
  await paste('00'.repeat(256) + '\n');
  assert.match(field.error, /512/);
  await get('addStep').events.click();
  await get('exchangeButton').events.click();
  assert.equal(calls.length, mark);
  // The already validated snapshot is independent of an edited draft.
  await get('runSteps').events.click();
  assert.equal(calls.length, mark + 1);
  assert.equal(calls.at(-1)[1].expect.text, '01 02  03');
});

test('late validation cannot stage a stale expectation after editing the form', async () => {
  for (const edit of [
    () => { get('expectText').value = 'DONE'; },
    () => { get('expectMode').value = 'regex'; },
    () => { get('expectComplete').checked = false; },
    () => { get('expectTimeout').value = '100'; },
    () => { get('periodic').checked = true; }
  ]) {
    const field = await prepareExpectation();
    field.value = 'READY';
    const pending = Promise.withResolvers();
    result = pending.promise;
    const add = get('addStep').events.click();
    assert.equal(calls.at(-1)[0], 'Terminal.ValidateExchange');
    edit();
    pending.resolve();
    await add;
    assert.equal(get('stepList').textContent, '');
    assert.equal(get('runSteps').disabled, true);
  }
});

test('noncancelable expectation edits stay isolated from the command and recover on fresh input', async () => {
  const field = await prepareExpectation();
  const mark = calls.length;
  await field.events.beforeinput({ data: 'O\nK', cancelable: false, preventDefault() {} });
  field.value = 'OK';
  await field.events.input({ data: 'OK' });
  await get('addStep').events.click();
  await get('exchangeButton').events.click();
  assert.equal(calls.length, mark);
  assert.equal(field.value, '');
  assert.match(field.error, /换行/);
  assert.equal(input.value, 'A');
  assert.equal(input.error, '');
  await field.events.beforeinput({ data: 'O\nK', cancelable: false, preventDefault() {} });
  // No sanitized input event followed the second rejection.
  await field.events.beforeinput({ data: 'B' });
  field.value = 'B';
  await field.events.input({ data: 'B' });
  assert.equal(field.error, '');
  await get('exchangeButton').events.click();
  assert.equal(calls.length, mark + 1);
  assert.equal(calls.at(-1)[1].command.data, 'A');
  assert.equal(calls.at(-1)[1].expect.text, 'B');
});

const submitCRC = () => get('crcForm').events.submit({ preventDefault() {} });
async function openCRC() {
  const { resetSendOptions } = await import('../frontend/send.js');
  resetSendOptions();
  get('sendMode').value = 'ascii';
  get('ending').value = 'raw';
  input.value = '1234567890123456';
  await input.events.input();
  await get('crcButton').events.click();
  get('crcEnabled').checked = true;
  await get('crcEnabled').events.change();
}

test('native clipping cannot silently shorten either CRC offset', async () => {
  const { readFileSync } = await import('node:fs');
  const html = readFileSync(new URL('../frontend/index.html', import.meta.url), 'utf8');
  await openCRC();
  for (const id of ['crcStart', 'crcEnd']) {
    const field = get(id);
    const cap = Number(html.match(new RegExp('id="' + id + '"[^>]*maxlength="([0-9]+)"'))?.[1]);
    for (const data of ['100000', '000123', '00012😀', '1'.repeat(100)]) {
      field.value = data.slice(0, cap).replace(/[\ud800-\udbff]$/, '');
      await field.events.input?.();
      await submitCRC();
      assert.ok(get('crcDialog').open, id + ' ' + data);
      assert.ok(field.error);
    }
    field.value = id === 'crcStart' ? '00001' : '12';
    await field.events.input?.();
    assert.equal(field.error, '');
  }
  await submitCRC();
  assert.match(get('crcButton').title, /\[1, 12\)/);
});

test('multiline CRC offsets never join digits or select the optional end default', async () => {
  await openCRC();
  const mark = calls.length;
  for (const id of ['crcStart', 'crcEnd']) {
    const field = get(id);
    for (const source of ['paste', 'drop', 'beforeinput']) {
      for (const data of ['1\n2', '\r\n']) {
        let prevented = false;
        await field.events[source]?.({ data, clipboardData: { getData: () => data },
          dataTransfer: { getData: () => data }, preventDefault() { prevented = true; } });
        if (!prevented) field.value = data.replace(/[\r\n]/g, '');
        await submitCRC();
        assert.ok(get('crcDialog').open, source + ' ' + id);
        assert.ok(prevented);
        assert.match(field.error, /换行/);
        assert.equal(input.value, '1234567890123456');
        assert.equal(calls.length, mark);
      }
    }
    field.value = id === 'crcStart' ? '1' : '8';
    await field.events.input?.();
  }
  get('crcEnd').value = '';
  await get('crcEnd').events.input?.({ inputType: 'deleteContentBackward' });
  await submitCRC();
  assert.match(get('crcButton').title, /\[1, 末尾\)/);
});

test('a noncancelable CRC insertion cannot replace a previous range, cancellation restores it', async () => {
  await openCRC();
  get('crcStart').value = '2';
  get('crcEnd').value = '9';
  get('crcOrder').value = 'big';
  await submitCRC();
  const applied = get('crcButton').title;
  await get('crcButton').events.click();
  const field = get('crcEnd');
  await field.events.drop?.({ dataTransfer: { getData: () => '1\n2' }, cancelable: false, preventDefault() {} });
  await field.events.beforeinput?.({ data: '12', inputType: 'insertFromDrop', cancelable: false, preventDefault() {} });
  field.value = '12';
  await field.events.input?.({ data: '12' });
  await submitCRC();
  assert.ok(get('crcDialog').open);
  assert.equal(get('crcButton').title, applied);
  await field.events.beforeinput?.({ data: '1\n3', cancelable: false, preventDefault() {} });
  get('crcDialog').close();
  await get('crcButton').events.click();
  assert.equal(field.error, '');
  assert.equal(field.value, '9');
  field.value = '10';
  await field.events.input?.({ data: '10' });
  await submitCRC();
  result = { bytes: 18, hex: '00 00' };
  await size.events.click();
  assert.deepEqual(calls.at(-1), ['Terminal.PreviewSendCRC', '1234567890123456', 'ascii', 'raw',
    { start: 2, end: 10, order: 'big' }]);
  get('previewDialog').close();
});

test('CRC submission rechecks raw ASCII digits, required start and byte bounds even without native validation', async () => {
  await openCRC();
  for (const [start, end] of [['', '5'], ['0', ' '], ['0', '1e1'], ['-1', '5'], ['0', '10\n'],
    ['0', '000012'], ['1', '1'], ['65538', ''], ['0', '65539']]) {
    get('crcStart').value = start;
    get('crcEnd').value = end;
    await submitCRC();
    assert.ok(get('crcDialog').open, JSON.stringify([start, end]));
  }
  get('crcStart').value = '65537';
  get('crcEnd').value = '65538';
  await submitCRC();
  assert.equal(get('crcDialog').open, false);
  assert.ok(size.disabled, 'range still exceeds this short draft');
});

test('disabling CRC explicitly discards invalid offsets, reenabling without applying keeps the rejection', async () => {
  await openCRC();
  const toggle = async enabled => {
    get('crcEnabled').checked = enabled;
    await get('crcEnabled').events.change();
  };
  const field = get('crcEnd');
  await field.events.paste({ clipboardData: { getData: () => '\n' }, preventDefault() {} });
  await toggle(false);
  await toggle(true);
  await submitCRC();
  assert.ok(get('crcDialog').open);
  await toggle(false);
  await submitCRC();
  assert.equal(get('crcDialog').open, false);
  assert.equal(get('crcButton')['aria-pressed'], 'false');
  assert.equal(input.value, '1234567890123456');
  await get('crcButton').events.click();
  assert.equal(field.error, '');
  assert.equal(field.value, '');
  assert.equal(get('crcStart').value, '0');
  await toggle(true);
  await submitCRC();
  assert.match(get('crcButton').title, /\[0, 末尾\)/);
});

test('typing past five digits cannot turn the suffix into a valid CRC range', async () => {
  await openCRC();
  const field = get('crcEnd');
  for (const data of '1234567') {
    field.value += data;
    await field.events.input({ data });
  }
  await submitCRC();
  assert.ok(get('crcDialog').open);
  assert.match(field.error, /5/);
  field.value = '7';
  await field.events.input({ data: '7' });
  await submitCRC();
  assert.match(get('crcButton').title, /\[0, 7\)/);
});

test('an aborted composition cannot turn a rejected CRC end into the whole frame', async () => {
  await openCRC();
  const field = get('crcEnd');
  await field.events.compositionstart();
  field.value = '12';
  await field.events.input({ data: '12', isComposing: true });
  await submitCRC();
  assert.ok(get('crcDialog').open);
  await field.events.compositionend({ data: '1\n2' });
  field.value = '12';
  await field.events.input({ data: '12', isComposing: false });
  assert.equal(field.value, '');
  await field.events.compositionstart();
  await field.events.compositionend({ data: '' });
  await submitCRC();
  assert.ok(get('crcDialog').open);
  assert.match(field.error, /换行/);
  await field.events.compositionstart();
  field.value = '15';
  await field.events.compositionend({ data: '15' });
  await submitCRC();
  assert.match(get('crcButton').title, /\[0, 15\)/);
});

test('a valid CRC commit without compositionstart clears only the previous rejection', async () => {
  await openCRC();
  const field = get('crcEnd');
  await field.events.paste({ clipboardData: { getData: () => '1\n2' }, preventDefault() {} });
  field.value = '9';
  await field.events.input({ isComposing: true, data: '9' });
  await field.events.compositionend({ data: '9' });
  await submitCRC();
  assert.equal(get('crcDialog').open, false);
  assert.match(get('crcButton').title, /\[0, 9\)/);
});

test('a fresh CRC composition cannot be consumed as a missing trailing event from an earlier rejection', async () => {
  await openCRC();
  const field = get('crcEnd');
  await field.events.compositionstart();
  field.value = '12';
  await field.events.compositionend({ data: '1\n2' });
  field.value = '9';
  await field.events.input({ isComposing: true, data: '9' });
  await field.events.compositionend({ data: '9' });
  await submitCRC();
  assert.equal(get('crcDialog').open, false);
  assert.match(get('crcButton').title, /\[0, 9\)/);
});

test('a CRC commit whose value is still missing never selects the empty end default', async () => {
  await openCRC();
  const field = get('crcEnd');
  await field.events.compositionstart();
  await field.events.compositionend({ data: '9' });
  await submitCRC();
  assert.ok(get('crcDialog').open);
  field.value = '9';
  await field.events.input({ data: '9' });
  await submitCRC();
  assert.match(get('crcButton').title, /\[0, 9\)/);
});

async function editNumber(id, value) {
  const field = get(id);
  await field.events.beforeinput?.({ inputType: 'insertText', data: value, preventDefault() {} });
  field.value = value;
  await field.events.input?.({ inputType: 'insertText', data: value });
}

async function queryPreview(periodic = true) {
  const { resetSendOptions } = await import('../frontend/send.js');
  resetSendOptions();
  const n = await beginSeries();
  await editNumber('periodCount', '2');
  await editNumber('periodDelay', '100');
  await editNumber('expectTimeout', '500');
  get('periodic').checked = periodic;
  await get('periodic').events.change();
  result = success;
  return n;
}

async function insertNumber(id, source, data) {
  const field = get(id);
  let prevented = false;
  const transfer = { getData: () => data };
  await field.events[source]?.({ clipboardData: transfer, dataTransfer: transfer, data,
    preventDefault() { prevented = true; } });
  if (!prevented) {
    field.value = data.replace(/[\r\n]/g, '');
    await field.events.input?.({ data: field.value });
  }
}

test('pasting three multiline numbers must not issue 23 queries at 100 ms with a 120 ms timeout', async t => {
  t.mock.timers.enable({ apis: ['setTimeout'] });
  const n = await queryPreview();
  await insertNumber('periodCount', 'paste', '2\n3');
  await insertNumber('periodDelay', 'paste', '10\r\n0');
  await insertNumber('expectTimeout', 'paste', '1\r20');
  const run = get('exchangeButton').events.click();
  await turn();
  for (let i = 0; i < 22; i++) {
    t.mock.timers.tick(100);
    await turn();
  }
  await run;
  assert.deepEqual(calls.slice(n).map(([, req]) => req.timeoutMs), []);
});

test('each multiline query field blocks writes independently until explicitly edited', async () => {
  for (const [id, data] of [['periodCount', '2\n3'], ['periodDelay', '10\r0'], ['expectTimeout', '1\r\n20']]) {
    for (const source of ['paste', 'drop', 'beforeinput']) {
      const n = await queryPreview();
      await insertNumber(id, source, data);
      result = null;
      await get('exchangeButton').events.click();
      assert.equal(calls.length, n, id + ' ' + source);
      assert.match(get(id).error, /换行/);
      assert.equal(get(id).value, '');
      await editNumber(id, data.replace(/[\r\n]/g, ''));
      await get('exchangeButton').events.click();
      assert.equal(calls.length, n + 1);
    }
  }
});

test('single requests and step validation reject a multiline timeout even across previews', async () => {
  for (const action of ['addStep', 'exchangeButton']) {
    await queryPreview(false);
    await insertNumber('expectTimeout', 'paste', '1\r20');
    get('previewDialog').close();
    result = { bytes: 8, hex: '73 74 61 74 75 73 0D 0A' };
    await size.events.click();
    get('exchange').open = true;
    const n = calls.length;
    result = success;
    await get(action).events.click();
    assert.equal(calls.length, n, action);
    await editNumber('expectTimeout', '120');
    await get(action).events.click();
    assert.equal(calls.length, n + 1);
    assert.equal(calls.at(-1)[1].timeoutMs, 120);
    await get('clearSteps').events.click();
  }
});

test('query numbers require decimal digits in range before numeric conversion or IPC', async () => {
  for (const [id, inputs] of [
    ['periodCount', ['2.0000000000000001', '2e1', '0x10', ' 2', '０２']],
    ['periodDelay', ['100.000000000000001', '1e2', '+100', '100\t']],
    ['expectTimeout', ['1.0000000000000001', '1e2', '0', '120001', '', 'NaN', '-1', '1\n2']]
  ]) {
    for (const value of inputs) {
      const n = await queryPreview(id !== 'expectTimeout');
      get(id).value = value;
      result = null;
      await get('addStep').events.click();
      await get('exchangeButton').events.click();
      assert.equal(calls.length, n, id + ' ' + value);
    }
  }
});

test('a late step check rejects a changed timeout even if Number rounds to the original value', async () => {
  await queryPreview(false);
  const pending = Promise.withResolvers();
  result = pending.promise;
  const add = get('addStep').events.click();
  assert.equal(calls.at(-1)[0], 'Terminal.ValidateExchange');
  get('expectTimeout').value = '500.000000000000001';
  pending.resolve();
  await add;
  assert.equal(get('stepList').textContent, '');
  assert.equal(get('runSteps').disabled, true);
});

test('period settings are ignored for single requests but remain rejected on switching back', async () => {
  const n = await queryPreview();
  await insertNumber('periodCount', 'drop', '2\r3');
  await insertNumber('periodDelay', 'paste', '10\n0');
  const toggle = async enabled => {
    get('periodic').checked = enabled;
    await get('periodic').events.change();
  };
  await toggle(false);
  await get('addStep').events.click();
  assert.equal(calls.at(-1)[0], 'Terminal.ValidateExchange');
  await toggle(true);
  assert.doesNotMatch(get('exchangeButton').textContent, /23/);
  result = null;
  await get('exchangeButton').events.click();
  assert.equal(calls.length, n + 1);
  await toggle(false);
  await insertNumber('expectTimeout', 'paste', '50\n0');
  await get('runSteps').events.click();
  assert.equal(calls.length, n + 2);
  assert.equal(calls.at(-1)[0], 'Terminal.Exchange');
  assert.equal(calls.at(-1)[1].timeoutMs, 500);
});

test('noncancelable numeric transfers block even a sanitized native continuation', async () => {
  const n = await queryPreview(false);
  const field = get('expectTimeout');
  const raw = { dataTransfer: { getData: () => '1\n20' }, cancelable: false, preventDefault() {} };
  await field.events.drop(raw);
  await field.events.beforeinput({ data: '120', inputType: 'insertFromDrop', cancelable: false, preventDefault() {} });
  field.value = '120';
  await field.events.input({ data: '120', inputType: 'insertFromDrop' });
  await get('addStep').events.click();
  await get('exchangeButton').events.click();
  assert.equal(calls.length, n);
  assert.match(field.error, /换行/);
  await field.events.beforeinput(raw);
  // No input followed the rejected edit. A new beforeinput starts a separate attempt.
  await editNumber('expectTimeout', '1');
  await get('exchangeButton').events.click();
  assert.equal(calls.at(-1)[1].timeoutMs, 1);
});

test('a composing or rejected timeout cannot stage an old value or a sanitized IME result', async () => {
  const n = await queryPreview(false);
  const field = get('expectTimeout');
  await field.events.compositionstart();
  await get('addStep').events.click();
  field.value = '120';
  await field.events.compositionend({ data: '1\r20' });
  field.value = '120';
  await field.events.input({ data: '120', inputType: 'insertFromComposition' });
  await field.events.compositionstart();
  await field.events.compositionend({ data: '' });
  await get('exchangeButton').events.click();
  assert.equal(calls.length, n);
  field.value = '300';
  await field.events.input({ data: '300', isComposing: true });
  await get('addStep').events.click();
  assert.equal(calls.length, n);
  await field.events.compositionend({ data: '300' });
  await get('addStep').events.click();
  assert.equal(calls.at(-1)[1].timeoutMs, 300);
});

test('compositionend before the DOM commit cannot send with the old period count', async () => {
  const n = await queryPreview();
  const field = get('periodCount');
  field.selectionStart = 1;
  field.selectionEnd = 1;
  await field.events.compositionstart();
  await field.events.compositionend({ data: '2' });
  result = null;
  await get('exchangeButton').events.click();
  assert.equal(calls.length, n);
  field.value = '22';
  await field.events.input({ data: '2', inputType: 'insertFromComposition' });
  assert.match(get('exchangeButton').textContent, /× 22/);
  await get('exchangeButton').events.click();
  assert.equal(calls.length, n + 1);
  delete field.selectionStart;
  delete field.selectionEnd;
});

test('numeric fields preserve extra space to recognize clipping and reject overlong zero prefixes', async () => {
  const { readFileSync } = await import('node:fs');
  const html = readFileSync(new URL('../frontend/index.html', import.meta.url), 'utf8');
  for (const [id, exact] of [['periodCount', '1000'], ['periodDelay', '60000'], ['expectTimeout', '120000']]) {
    const tag = html.match(new RegExp('<input[^>]+id="' + id + '"[^>]+>'))[0];
    assert.doesNotMatch(tag, /type="number"/);
    const cap = Number(tag.match(/maxlength="(\d+)"/)?.[1]);
    assert.equal(cap, exact.length + 2);
    const n = await queryPreview();
    result = null;
    for (const raw of [exact + '😀', '0' + exact, exact + '0000000000']) {
      await editNumber(id, raw.slice(0, cap).replace(/[\ud800-\udbff]$/, ''));
      await get('exchangeButton').events.click();
      assert.equal(calls.length, n, id);
    }
    await editNumber(id, exact);
    await get('exchangeButton').events.click();
    assert.equal(calls.length, n + 1, id);
  }
});

test('valid zero-padded settings use the displayed count, interval and timeout', async t => {
  t.mock.timers.enable({ apis: ['setTimeout'] });
  const n = await queryPreview();
  await editNumber('periodCount', '0002');
  await editNumber('periodDelay', '60000');
  await editNumber('expectTimeout', '120000');
  assert.match(get('exchangeButton').textContent, /× 2$/);
  const run = get('exchangeButton').events.click();
  await turn();
  t.mock.timers.tick(59999);
  await turn();
  assert.equal(calls.length, n + 1);
  t.mock.timers.tick(1);
  await run;
  assert.deepEqual(calls.slice(n).map(([, req]) => req.timeoutMs), [120000, 120000]);
});

test('trailing IME events cannot confirm a stale or partial timeout', async () => {
  const field = get('expectTimeout');
  for (const stale of ['500', '23']) {
    const n = await queryPreview(false);
    field.selectionStart = 0;
    field.selectionEnd = 3;
    await field.events.compositionstart();
    await field.events.compositionend({ data: '230' });
    const event = { inputType: 'insertFromComposition', data: '230', isComposing: false };
    await field.events.beforeinput(event);
    field.value = stale;
    await field.events.input(event);
    await get('addStep').events.click();
    await get('exchangeButton').events.click();
    assert.equal(calls.length, n);
    if (stale === '500') {
      field.value = '230';
      await field.events.input(event);
    } else await editNumber('expectTimeout', '42');
    await get('exchangeButton').events.click();
    assert.equal(calls.length, n + 1);
    assert.equal(calls.at(-1)[1].timeoutMs, stale === '500' ? 230 : 42);
  }
  delete field.selectionStart;
  delete field.selectionEnd;
});

test('canceled IME input can retain the original timeout but not an intermediate number', async () => {
  for (const restore of [false, true]) {
    const n = await queryPreview(false);
    const field = get('expectTimeout');
    await field.events.compositionstart();
    field.value = '23';
    await field.events.input({ data: '23', isComposing: true });
    if (restore) field.value = '500';
    await field.events.compositionend({ data: '' });
    await get('exchangeButton').events.click();
    assert.equal(calls.length, n + Number(restore));
    if (restore) assert.equal(calls.at(-1)[1].timeoutMs, 500);
  }
});

test('input-only transfers cannot conceal a newline behind visible timeout digits', async () => {
  const n = await queryPreview(false);
  const field = get('expectTimeout');
  field.value = '120';
  await field.events.input({ inputType: 'insertFromDrop', data: '120',
    dataTransfer: { getData: () => '1\n20' } });
  await get('addStep').events.click();
  await get('exchangeButton').events.click();
  assert.equal(calls.length, n);
  assert.match(field.error, /换行/);
});

test('an interrupted composition stays blocked across previews until a separate edit', async () => {
  for (const trailing of [false, true]) {
    await queryPreview(false);
    const field = get('expectTimeout');
    await field.events.compositionstart();
    field.value = '23';
    if (trailing) await field.events.compositionend({ data: '23' });
    await field.events.input({ data: '23', isComposing: true, inputType: 'insertCompositionText' });
    get('previewDialog').close();
    result = { bytes: 8, hex: '73 74 61 74 75 73 0D 0A' };
    await size.events.click();
    get('exchange').open = true;
    const n = calls.length;
    result = success;
    await get('exchangeButton').events.click();
    assert.equal(calls.length, n);
    await editNumber('expectTimeout', '240');
    await get('exchangeButton').events.click();
    assert.equal(calls.length, n + 1);
    assert.equal(calls.at(-1)[1].timeoutMs, 240);
  }
});

test('a late composition input cannot replace a canceled timeout after restoration', async () => {
  const n = await queryPreview(false);
  const field = get('expectTimeout');
  await field.events.compositionstart();
  await field.events.compositionend({ data: '' });
  field.value = '230';
  await field.events.input({ inputType: 'insertFromComposition', data: '230' });
  await get('exchangeButton').events.click();
  assert.equal(calls.length, n);
  await editNumber('expectTimeout', '230');
  await get('exchangeButton').events.click();
  assert.equal(calls.length, n + 1);
  assert.equal(calls.at(-1)[1].timeoutMs, 230);
});

async function transferLines(field, raw, path) {
  const joined = raw.replace(/[\r\n]/g, '');
  const transfer = { getData: () => raw };
  let blocked = false;
  const event = { inputType: 'insertFromDrop', data: joined, dataTransfer: transfer,
    cancelable: true, preventDefault() { if (this.cancelable) blocked = true; } };
  if (path === 'drop' || path === 'paste') {
    event.cancelable = false;
    if (path === 'paste') event.inputType = 'insertFromPaste';
    await field.events[path]({ ...event, clipboardData: transfer });
    delete event.dataTransfer;
  }
  if (path !== 'input only') await field.events.beforeinput(event);
  if (blocked) return;
  field.value = joined;
  if (path === 'beforeinput') delete event.dataTransfer;
  await field.events.input(event);
}

for (const path of ['drop', 'paste', 'beforeinput', 'input only']) {
  test('command refuses sanitized multiline transfer via ' + path, async () => {
    const { resetSendOptions, sendStatus } = await import('../frontend/send.js');
    resetSendOptions();
    sendStatus(true, 132);
    get('sendMode').value = 'ascii';
    get('ending').value = 'lf';
    input.value = 'original';
    await input.events.input();
    const mark = calls.length;
    await transferLines(input, 'A\r\nB', path);
    await get('sendForm').events.submit({ preventDefault() {} });
    await size.events.click();
    assert.deepEqual(calls.slice(mark), []);
    assert.equal(input.value, '');
    assert.match(input.error, /换行/);
    assert.equal(get('sendButton').disabled, true);
    assert.equal(size.disabled, true);
  });

  test('expectation refuses sanitized multiline transfer via ' + path, async () => {
    const field = await prepareExpectation('regex');
    const mark = calls.length;
    await transferLines(field, '^RE\nADY$', path);
    await get('addStep').events.click();
    await get('exchangeButton').events.click();
    assert.deepEqual(calls.slice(mark), []);
    assert.match(field.error, /换行/);
    assert.equal(input.value, 'A');
    assert.equal(input.error, '');
    assert.equal(get('runSteps').disabled, true);
  });
}

async function startTransferDraft() {
  const { resetSendOptions, sendStatus } = await import('../frontend/send.js');
  resetSendOptions();
  sendStatus(true, 144);
  get('sendMode').value = 'ascii';
  get('ending').value = 'lf';
  input.value = 'original';
  await input.events.input({ inputType: 'insertText', data: 'original' });
}
const submitCommand = () => get('sendForm').events.submit({ preventDefault() {} });
const dropLines = field => field.events.drop({
  dataTransfer: { getData: () => 'A\nB' }, cancelable: false, preventDefault() {},
});

for (const replacement of ['target', 'history']) {
  test('a late drop cannot become a command after changing ' + replacement, async () => {
    await startTransferDraft();
    await submitCommand();
    const mark = calls.length;
    await dropLines(input);
    if (replacement === 'target') {
      const { resetSendOptions, sendStatus } = await import('../frontend/send.js');
      resetSendOptions();
      sendStatus(true, 145);
    } else {
      await input.events.keydown({ key: 'ArrowUp', preventDefault() {} });
      assert.equal(input.value, 'original');
      assert.equal(input.error, '');
    }
    await input.events.beforeinput({ inputType: 'insertFromDrop', data: 'AB', cancelable: false, preventDefault() {} });
    input.value = 'AB';
    await input.events.input({ inputType: 'insertFromDrop', data: 'AB' });
    await submitCommand();
    assert.deepEqual(calls.slice(mark), []);
    assert.match(input.error, /换行/);
  });
}

test('a canceled composition cannot turn rejected content into a bare LF', async () => {
  await startTransferDraft();
  const mark = calls.length;
  await transferLines(input, 'A\nB', 'input only');
  await input.events.compositionstart?.();
  input.value = '中';
  await input.events.input({ isComposing: true, inputType: 'insertCompositionText', data: '中' });
  input.value = '';
  await input.events.compositionend?.({ data: '' });
  await input.events.input({ inputType: 'insertFromComposition', data: '' });
  await submitCommand();
  assert.deepEqual(calls.slice(mark), []);
  assert.ok(input.error);
  await input.events.compositionstart?.();
  input.value = '中文';
  await input.events.input({ isComposing: true, inputType: 'insertCompositionText', data: '中文' });
  await input.events.compositionend?.({ data: '中文' });
  await submitCommand();
  assert.deepEqual(calls.slice(mark), [['Terminal.Send', 144, '中文', 'ascii', 'lf']]);
});

test('a conflicting HEX transfer cannot substitute different bytes for a multiline paste', async () => {
  await startTransferDraft();
  get('sendMode').value = 'hex';
  await get('sendMode').events.change();
  input.selectionStart = 0;
  input.selectionEnd = input.value.length;
  const mark = calls.length;
  await input.events.beforeinput({ inputType: 'insertFromPaste', data: 'AA\nBB',
    dataTransfer: { getData: () => '11 22' }, preventDefault() {} });
  await submitCommand();
  assert.deepEqual(calls.slice(mark), []);
  assert.ok(input.error);
});

test('mislabeled drop continuations and late composition inputs never unlock send', async () => {
  await startTransferDraft();
  const mark = calls.length;
  await dropLines(input);
  await input.events.beforeinput({ inputType: 'insertText', data: 'AB', cancelable: false, preventDefault() {} });
  input.value = 'AB';
  await input.events.input({ inputType: 'insertText', data: 'AB' });
  await submitCommand();
  for (const value of ['', 'AB']) {
    input.value = value;
    await input.events.input({ inputType: 'insertFromComposition', data: value });
    await submitCommand();
  }
  assert.deepEqual(calls.slice(mark), []);
  await input.events.beforeinput({ inputType: 'insertText', data: 'C' });
  input.value = 'C';
  await input.events.input({ inputType: 'insertText', data: 'C' });
  await submitCommand();
  assert.deepEqual(calls.slice(mark), [['Terminal.Send', 144, 'C', 'ascii', 'lf']]);
});

test('a sanitized clipboard source cannot hide multiline drop data', async () => {
  await startTransferDraft();
  const mark = calls.length;
  await input.events.drop({ clipboardData: { getData: () => 'AB' },
    dataTransfer: { getData: () => 'A\nB' }, preventDefault() {} });
  await submitCommand();
  assert.deepEqual(calls.slice(mark), []);
  assert.match(input.error, /换行/);
});

test('delayed input directly after resetting the send target still belongs to the old drop', async () => {
  const { resetSendOptions } = await import('../frontend/send.js');
  await startTransferDraft();
  const mark = calls.length;
  await dropLines(input);
  resetSendOptions();
  input.value = 'AB';
  await input.events.input({ data: 'AB', inputType: 'insertFromDrop' });
  await submitCommand();
  assert.deepEqual(calls.slice(mark), []);
});

test('an isolated multiline compositionend cannot create a joined command or expectation', async () => {
  await startTransferDraft();
  const mark = calls.length;
  input.value = 'AB';
  await input.events.compositionend({ data: 'A\nB' });
  await submitCommand();
  assert.deepEqual(calls.slice(mark), []);
  await input.events.beforeinput({ inputType: 'insertText', data: 'A' });
  const field = await prepareExpectation();
  const afterPreview = calls.length;
  field.value = 'AB';
  await field.events.compositionend({ data: 'A\nB' });
  await get('addStep').events.click();
  await get('exchangeButton').events.click();
  assert.deepEqual(calls.slice(afterPreview), []);
  await field.events.compositionstart();
  await field.events.compositionend({ data: '就绪' });
  field.value = '就绪';
  await field.events.input({ inputType: 'insertFromComposition', data: '就绪' });
  await get('exchangeButton').events.click();
  assert.equal(calls.at(-1)[1].expect.text, '就绪');
});

test('HEX expectations reject conflicting sources but preserve equivalent multiline input', async () => {
  const field = await prepareExpectation('hex');
  const mark = calls.length;
  for (const data of ['1122', 'AABB']) {
    field.selectionStart = field.selectionEnd = 0;
    await field.events.beforeinput({ inputType: 'insertFromPaste', data,
      dataTransfer: { getData: () => 'AA\r\nBB' }, preventDefault() {} });
    await get('exchangeButton').events.click();
    if (data === '1122') assert.deepEqual(calls.slice(mark), []);
  }
  assert.equal(calls.at(-1)[0], 'Terminal.Exchange');
  assert.equal(calls.at(-1)[1].expect.text, 'AA  BB');
});

test('recalling a valid history entry allows a new IME edit and intentional deletion', async () => {
  await startTransferDraft();
  await submitCommand();
  for (const action of ['compose', 'delete']) {
    await transferLines(input, 'A\nB', 'input only');
    await input.events.keydown({ key: 'ArrowUp', preventDefault() {} });
    assert.equal(input.value, 'original');
    if (action === 'compose') {
      input.selectionStart = input.selectionEnd = input.value.length;
      await input.events.compositionstart();
      input.value = 'original中';
      await input.events.input({ inputType: 'insertCompositionText', data: '中', isComposing: true });
      await input.events.compositionend({ data: '中' });
      await input.events.input({ inputType: 'insertFromComposition', data: '中' });
      assert.equal(input.value, 'original中');
    } else {
      input.value = '';
      await input.events.input({ inputType: 'deleteContentBackward' });
      assert.equal(size.textContent, '1 B');
    }
    assert.equal(input.error, '');
    await input.events.keydown({ key: 'ArrowDown', preventDefault() {} });
  }
});

test('an independent beforeinput paste can recover without a paste event', async () => {
  await startTransferDraft();
  await transferLines(input, 'A\nB', 'input only');
  await input.events.beforeinput({ inputType: 'insertFromPaste', data: 'fresh' });
  input.value = 'fresh';
  await input.events.input({ inputType: 'insertFromPaste', data: 'fresh' });
  assert.equal(input.error, '');
  assert.equal(input.value, 'fresh');
});

test('multiline compositionend followed by ordinary-looking input cannot send', async () => {
  await startTransferDraft();
  const mark = calls.length;
  await input.events.compositionend({ data: 'A\nB' });
  input.value = 'AB';
  await input.events.input({ inputType: 'insertText', data: 'AB' });
  await submitCommand();
  assert.deepEqual(calls.slice(mark), []);
});

test('a noncancelable beforeinput after multiline compositionend cannot revive either field', async () => {
  for (const command of [true, false]) {
    if (command) await startTransferDraft();
    const field = command ? input : await prepareExpectation();
    const mark = calls.length;
    await field.events.compositionend({ data: 'A\nB' });
    await field.events.beforeinput({ inputType: 'insertText', data: 'AB', cancelable: false, preventDefault() {} });
    field.value = 'AB';
    await field.events.input({ inputType: 'insertText', data: 'AB' });
    if (command) await submitCommand();
    else await get('exchangeButton').events.click();
    assert.deepEqual(calls.slice(mark), []);
    assert.match(field.error, /换行/);
    await field.events.beforeinput({ inputType: 'insertText', data: 'C', cancelable: true });
    field.value = 'C';
    await field.events.input({ inputType: 'insertText', data: 'C' });
    assert.equal(field.error, '');
    if (command) await submitCommand();
    else await get('exchangeButton').events.click();
    assert.equal(calls.length, mark + 1);
    assert.equal(command ? calls.at(-1)[2] : calls.at(-1)[1].expect.text, 'C');
  }
});

test('direct send requires a current connection number even after editing', async () => {
  const { sendStatus } = await import('../frontend/send.js');
  await startTransferDraft();
  const mark = calls.length;
  for (const id of [undefined, 0, -1, 1.2, Number.MAX_SAFE_INTEGER + 1]) {
    sendStatus(true, 144);
    sendStatus(true, id);
    await input.events.input();
    await submitCommand();
    assert.equal(get('sendButton').disabled, true);
    assert.deepEqual(calls.slice(mark), []);
  }
});

test('late direct send success cannot clear the same draft or add history on a replacement connection', async () => {
  const { sendStatus } = await import('../frontend/send.js');
  await startTransferDraft();
  const pending = Promise.withResolvers();
  result = pending.promise;
  const mark = calls.length;
  const sending = submitCommand();
  sendStatus(true, 145);
  assert.equal(input.value, '');
  input.value = 'original';
  await input.events.input();
  await submitCommand();
  pending.resolve();
  await sending;
  assert.equal(input.value, 'original');
  assert.equal(get('history').disabled, true);
  assert.deepEqual(calls.slice(mark), [['Terminal.Send', 144, 'original', 'ascii', 'lf']]);
  await submitCommand();
  assert.deepEqual(calls.at(-1), ['Terminal.Send', 145, 'original', 'ascii', 'lf']);
  assert.equal(input.value, '');
  assert.equal(get('history').disabled, false);
});

test('direct send retains a draft on the same connection but drops it across an interrupted poll and replacement', async () => {
  const { sendStatus } = await import('../frontend/send.js');
  await startTransferDraft();
  sendStatus(false, 0);
  sendStatus(true, 144);
  assert.equal(input.value, 'original');
  sendStatus(false, 0);
  sendStatus(true, 145);
  assert.equal(input.value, '');
});

test('late direct send errors do not expose the previous draft or trigger a retry', async () => {
  const { sendStatus } = await import('../frontend/send.js');
  await startTransferDraft();
  const pending = Promise.withResolvers();
  result = pending.promise;
  const mark = calls.length;
  const sending = submitCommand();
  sendStatus(true, 145);
  input.value = 'new';
  await input.events.input();
  pending.reject(Error('old draft'));
  await sending;
  assert.equal(get('noticeText').textContent, '上次发送结果未确认，未重发。');
  assert.equal(input.value, 'new');
  assert.equal(get('history').disabled, true);
  assert.equal(calls.length, mark + 1);
  result = undefined;
});

test('direct send preserves an explicitly edited offline draft when the next poll connects', async () => {
  const { sendStatus } = await import('../frontend/send.js');
  await startTransferDraft();
  sendStatus(false, 0);
  input.value = 'new';
  await input.events.input({ inputType: 'insertText', data: 'new' });
  sendStatus(true, 145);
  assert.equal(input.value, 'new');
});

test('direct send during a missed poll acknowledges success without clearing a retyped draft', async () => {
  const { sendStatus } = await import('../frontend/send.js');
  await startTransferDraft();
  const pending = Promise.withResolvers();
  result = pending.promise;
  const sending = submitCommand();
  sendStatus(false, 0);
  input.value = 'original';
  await input.events.input({ inputType: 'insertText', data: 'original' });
  pending.resolve();
  await sending;
  sendStatus(true, 144);
  assert.equal(get('noticeText').textContent, '上次发送已完成。');
  assert.equal(input.value, 'original');
  assert.equal(get('history').disabled, true);
  result = undefined;
});

test('offline edits survive replacement without previous direct send history or CRC', async () => {
  const { sendStatus } = await import('../frontend/send.js');
  await startTransferDraft();
  await get('crcButton').events.click();
  get('crcEnabled').checked = true;
  get('crcStart').value = '0';
  get('crcEnd').value = '';
  get('crcOrder').value = 'little';
  await get('crcForm').events.submit({ preventDefault() {} });
  await submitCommand();
  assert.equal(get('history').disabled, false);
  sendStatus(false, 0);
  input.value = 'new';
  await input.events.input({ inputType: 'insertText', data: 'new' });
  sendStatus(true, 145);
  assert.equal(get('history').disabled, true);
  assert.equal(get('crcButton')['aria-pressed'], 'false');
  await input.events.keydown({ key: 'ArrowUp', preventDefault() {} });
  assert.equal(input.value, 'new');
});

test('direct send reply after a recovered poll cannot erase a retyped draft', async () => {
  const { sendStatus } = await import('../frontend/send.js');
  await startTransferDraft();
  const pending = Promise.withResolvers();
  result = pending.promise;
  const sending = submitCommand();
  sendStatus(false, 0);
  input.value = 'original';
  await input.events.input({ inputType: 'insertText', data: 'original' });
  sendStatus(true, 144);
  pending.resolve();
  await sending;
  assert.equal(input.value, 'original');
  assert.equal(get('history').disabled, true);
  result = undefined;
});

test('offline history recall is not a newly typed draft for the next connection', async () => {
  const { sendStatus } = await import('../frontend/send.js');
  for (const restore of [false, true]) {
    await startTransferDraft();
    await submitCommand();
    sendStatus(false, 0);
    input.value = 'new';
    await input.events.input({ inputType: 'insertText', data: 'new' });
    await input.events.keydown({ key: 'ArrowUp', preventDefault() {} });
    assert.equal(input.value, 'original');
    if (restore) await input.events.keydown({ key: 'ArrowDown', preventDefault() {} });
    sendStatus(true, 145);
    assert.equal(input.value, restore ? 'new' : '');
  }
});

test('a hidden offline draft belongs to the connection that recovered', async () => {
  const { sendStatus } = await import('../frontend/send.js');
  await startTransferDraft();
  await submitCommand();
  sendStatus(false, 0);
  input.value = 'new';
  await input.events.input({ inputType: 'insertText', data: 'new' });
  await input.events.keydown({ key: 'ArrowUp', preventDefault() {} });
  sendStatus(true, 144);
  await input.events.keydown({ key: 'ArrowDown', preventDefault() {} });
  assert.equal(input.value, 'new');
  sendStatus(true, 145);
  assert.equal(input.value, '');
});

test('pasted JSON retains indentation and line boundaries through preview, send and history', async () => {
  const { resetSendOptions, sendStatus } = await import('../frontend/send.js');
  resetSendOptions();
  sendStatus(true, 321);
  get('sendMode').value = 'ascii';
  get('ending').value = 'raw';
  const data = '{\r\n  "id": 1,\r\n  "name": "测试"\r\n}';
  const normalized = data.replaceAll('\r\n', '\n');
  const bytes = Buffer.from(normalized);
  const hex = bytes.toString('hex').match(/../g).join(' ').toUpperCase();
  input.value = 'old';
  input.selectionStart = 0;
  input.selectionEnd = 3;
  input.setRangeText = (value, start, end) => { input.value = input.value.slice(0, start) + value + input.value.slice(end); };
  const mark = calls.length;
  let prevented = false;
  await input.events.paste({ cancelable: true, clipboardData: { getData: () => data }, preventDefault() { prevented = true; } });
  assert.ok(prevented);
  assert.equal(input.value, normalized);
  assert.equal(input.rows, 4);
  assert.equal(size.textContent, bytes.length + ' B');
  for (const key of ['ArrowUp', 'ArrowDown', 'Enter']) {
    await input.events.keydown({ key, preventDefault() { assert.fail('editor key consumed'); } });
  }
  assert.equal(calls.length, mark);
  result = { bytes: bytes.length, hex };
  await size.events.click();
  assert.deepEqual(calls.at(-1), ['Terminal.PreviewSend', normalized, 'ascii', 'raw']);
  assert.equal(get('previewHex').textContent, hex);
  get('previewDialog').close();
  await get('previewDialog').events.close();
  await submitCommand();
  assert.deepEqual(calls.slice(mark + 1), [['Terminal.Send', 321, normalized, 'ascii', 'raw']]);
  assert.equal(input.rows, 1);
  await input.events.keydown({ key: 'ArrowUp', preventDefault() {} });
  assert.equal(input.value, normalized);
  assert.equal(input.rows, 4);
});

test('manual line breaks do not submit and changing the suffix only adds bytes once', async () => {
  const { resetSendOptions } = await import('../frontend/send.js');
  resetSendOptions();
  get('sendMode').value = 'ascii';
  get('ending').value = 'crlf';
  input.value = 'A';
  await input.events.keydown({ key: 'Enter', shiftKey: true, preventDefault() { assert.fail('blocked newline'); } });
  input.value = 'A\nB';
  await input.events.input({ inputType: 'insertLineBreak', data: '\n' });
  assert.equal(size.textContent, '5 B');
  get('ending').value = 'raw';
  await get('ending').events.change();
  assert.equal(size.textContent, '3 B');
  assert.equal(input.value, 'A\nB');
});
