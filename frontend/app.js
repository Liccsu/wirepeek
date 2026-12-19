import { initChannels } from './channels.js';
import { $, bytes, call, initUI, report, syncSettings, text } from './ui.js';
import { applyCommand, initMCP, syncRemote } from './mcp.js';
import { initPanels } from './panels.js';
import { connectionStatus, initConnections, toggleConnection } from './connection.js';
import { initTerminal, pollRequest, resume, updateEmpty, updateFrame, updateRecorder } from './terminal.js';
import { initCaptures, updateCaptures } from './captures.js';
import { initSend, sendStatus, stopQueries } from './send.js';
import { initPalette } from './palette.js';

const samples = [];
let active = false;
let sampleTime = performance.now(),
  received = 0,
  sent = 0,
  prevRX = 0,
  prevTX = 0;
function throughput(stats, live) {
  if (live !== active) {
    active = live;
    samples.length = 0;
    $('rxPath').removeAttribute('d');
    $('txPath').removeAttribute('d');
    $('rxArea').removeAttribute('d');
    $('rxNow').setAttribute('cy', '76');
    text('peakRate', '');
  }
  if (stats) {
    received = stats.rx;
    sent = stats.tx;
  }
  const now = performance.now(),
    seconds = (now - sampleTime) / 1000;
  if (seconds < 0.5) return;
  const rx = Math.round((received - prevRX) / seconds),
    tx = Math.round((sent - prevTX) / seconds);
  sampleTime = now;
  prevRX = received;
  prevTX = sent;
  text('rxRate', `${bytes(rx)}/s`);
  text('txRate', `${bytes(tx)}/s`);
  if (!live) return;
  while (samples.length && (samples[0].now < now - 30000 || samples.length >= 60)) samples.shift();
  samples.push({ now, rx, tx });
  const peak = Math.max(...samples.map((p) => Math.max(p.rx, p.tx)));
  const scale = 72 / Math.max(1, peak);
  const x = (p) => (233 - (230 * (now - p.now)) / 30000).toFixed(1);
  const y = (rate) => 76 - Math.round(rate * scale);
  const path = (key) => 'M' + samples.map((p) => `${x(p)} ${y(p[key])}`).join('L');
  const curve = path('rx');
  $('rxPath').setAttribute('d', curve);
  $('txPath').setAttribute('d', path('tx'));
  $('rxNow').setAttribute('cy', y(rx));
  $('rxArea').setAttribute('d', curve + 'V76H' + x(samples[0]) + 'Z');
  text('peakRate', `峰值 ${bytes(peak)}/s`);
}

async function poll() {
  const request = pollRequest();
  let delay = 100;
  try {
    const { status, recording, frame, revision, remote, connectionId } = await call('Poll', ...request.args);
    await syncSettings(revision);
    const changed = await syncRemote(remote);
    connectionStatus(status, recording, changed);
    sendStatus(status.state === 'CONNECTED', connectionId);
    updateRecorder(recording);
    throughput(frame?.stats, status.state === 'CONNECTED');
    if (frame) {
      updateFrame(frame, request);
      updateCaptures(frame.captures);
    } else if (!$('empty').hidden) updateEmpty();
    if (remote.command) await applyCommand(remote.command);
  } catch (err) {
    sendStatus(false, 0);
    text('status', 'IPC ERROR');
    $('status').parentElement.dataset.state = 'DISCONNECTED';
    report(err);
    delay = 1000;
  }
  setTimeout(poll, delay);
}

function focusSearch() {
  if ($('filter').disabled) resume();
  $('filter').focus();
  $('filter').select();
}

function keyboard(e) {
  if (e.isComposing || e.repeat || document.querySelector('dialog[open]')) return;
  if (e.key === 'F1') {
    e.preventDefault();
    $('shortcuts').click();
    return;
  }
  if ((!e.metaKey && !e.ctrlKey) || e.altKey || e.shiftKey) return;
  const actions = {
    Enter: toggleConnection,
    Space: () => $('pause').click(),
    KeyL: () => $('clear').click(),
    KeyF: focusSearch,
    KeyK: () => $('palette').click(),
    KeyR: () => $('record').click(),
    KeyO: () => $('openLog').click(),
    Comma: () => $('viewSettings').click(),
    KeyB: () => $('toggleLeft').click(),
    KeyJ: () => $('captures').click(),
  };
  if (actions[e.code]) {
    e.preventDefault();
    actions[e.code]();
  }
}

async function start() {
  if (!window.mygo) throw new Error('请使用 wirepeek 桌面程序打开终端。');
  const startup = await call('Startup');
  initUI(startup);
  initPanels();
  initTerminal();
  initChannels();
  initPalette(focusSearch);
  initSend();
  initCaptures(startup.defaults);
  initConnections(startup);
  initMCP();
  document.addEventListener('visibilitychange', () => { if (document.hidden) stopQueries(); });
  document.addEventListener('keydown', keyboard);
  if (startup.warning) report(new Error(startup.warning));
  document.body.dataset.ready = 'true';
  await poll();
}
start().catch(report);
