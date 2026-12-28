import { closeLivePlot } from './plot.js';
import { $, call, click, on, pressed, text } from './ui.js';
import { resetSendOptions } from './send.js';
import { panel } from './panels.js';
import { applyConfig, applyPolicy, formRevision, reconnectPoll } from './connection.js';
import { commitView, viewGuard, resetView, resume, terminalState } from './terminal.js';
import { prepareCapture } from './captures.js';

const modes = { off: '未共享', 'read-only': '只读', control: '完全控制' };
let current,
  command,
  switching = false;
let session = 0,
  link = 0,
  policy = 0,
  reset = 0;

function permissions() {
  const mode = $('mcpMode').value;
  const sharing = current.mode !== 'off';
  const scope =
    mode === 'control'
      ? '同一系统账户下的应用可读写设备、控制 DTR / RTS、录制日志并修改设置。发送指令可能使设备复位。'
      : '同一系统账户下的应用可读取日志、快照和连接方案。日志可能包含敏感数据。';
  text('mcpScope', current.attached && mode !== current.mode ? scope + ' 切换权限将断开当前客户端。' : scope);
  $('mcpApply').disabled = switching || current.mode === mode;
  $('mcpApply').hidden = current.mode === mode;
  $('mcpDone').classList.toggle('primary', current.mode === mode);
  $('mcpMode').disabled = $('mcpStop').disabled = switching;
  $('mcpStop').hidden = !sharing;
  text('mcpApply', sharing ? '切换权限' : mode === 'control' ? '允许完全控制' : '开启只读共享');
}

function status(s) {
  if (
    current &&
    current.mode === s.mode &&
    current.attached === s.attached &&
    current.calls === s.calls &&
    current.error === s.error
  )
    return;
  current = s;
  const button = $('mcpButton');
  const label = s.mode === 'off' ? modes.off : `${s.attached ? '已连接' : '等待客户端'} · ${modes[s.mode]}`;
  button.dataset.mode = s.mode;
  button.dataset.attached = $('mcpStatus').dataset.attached = s.attached;
  button.dataset.error = !!s.error;
  button.title = `MCP 共享 · ${s.error || label}`;
  button.setAttribute('aria-label', button.title);
  text('mcpStatus', label);
  $('mcpActivity').hidden = !s.calls;
  text('mcpActivity', `最近调用 ${s.lastTool} · 共 ${s.calls} 次`);
  $('mcpError').hidden = !s.error;
  text('mcpError', s.error);
  permissions();
}

async function switchMode(mode) {
  switching = true;
  $('mcpDialog').querySelector('.dialog-error')?.remove();
  permissions();
  try {
    status(await call('SetMCPMode', mode));
  } finally {
    switching = false;
    permissions();
  }
}

export function initMCP() {
  click('mcpButton', async () => {
    const config = await call('MCPConfig');
    command = config.command;
    text('mcpRoot', config.root);
    $('mcpMode').value = config.status.mode === 'off' ? 'read-only' : config.status.mode;
    status(config.status);
    permissions();
    text('mcpCopyLabel', '复制');
    $('mcpDialog').showModal();
  });
  on('mcpMode', 'change', permissions);
  click('mcpApply', () => switchMode($('mcpMode').value));
  click('mcpStop', () => switchMode('off'));
  on('mcpFormat', 'change', () => text('mcpCopyLabel', '复制'));
  click('mcpCopy', async () => {
    const args = ['mcp', '--attach'];
    const config =
      $('mcpFormat').value === 'toml'
        ? `[mcp_servers.wirepeek]\ncommand = ${JSON.stringify(command)}\nargs = ${JSON.stringify(args)}\n`
        : JSON.stringify({ mcpServers: { wirepeek: { command, args } } }, null, 2);
    await call('Copy', config);
    text('mcpCopyLabel', '已复制');
  });
}

// Only touch the connection form after a remote operation. Polling must not
// overwrite a port or address the user is editing while disconnected.
export async function syncRemote(remote, guard, revision = reconnectPoll(), frame, form = formRevision) {
  if (!switching) status(remote.mcp);
  if (!form || form !== formRevision) return null;
  // A remote open can be visible before its link notice, even on the
  // first poll. Only the local form already has the new session's config.
  // Still validate a late notice against Poll, without resetting drafts
  // twice or attributing a previous notice to a new local session.
  const next = frame?.status.source ? 0 : frame?.sessionId || 0;
  const notice = remote.link !== link;
  const changed = next ? session !== next && !(frame.localSession && form.submitted) : notice;
  if (changed || notice || remote.policy !== policy) {
    const config = await call('LinkConfig', frame?.sessionId, frame?.connectionId, frame?.sourceId);
    // A replacement can happen after Poll. Leave both counters untouched so
    // the next poll retries even if the remote revisions have not advanced.
    if (form !== formRevision || config === null || (next && !config.kind)) return null;
    if (changed) closeLivePlot();
    guard?.check();
    if (config.kind) {
      if (changed) applyConfig(config);
      else if (remote.policy !== policy) applyPolicy(config, revision);
    }
    link = remote.link;
    policy = remote.policy;
    if (changed) {
      resetSendOptions();
      resume();
      guard?.rebase();
    }
  }
  if (remote.reset !== reset) {
    guard?.check();
    reset = remote.reset;
    resetView();
    guard?.rebase();
  }
  // Only the first synchronized poll after a successful open can
  // claim its form. A reloaded window has no such submission.
  if (form.submitted && next && frame.localSession) form.sessionId = next;
  form.submitted = false;
  session = next;
  return changed;
}

export async function applyView(request, id) {
  if (!Object.keys(request).length) return; // get_view
  const { captureId, search, lineId } = request;
  if (/[\r\n]/.test(search?.text ?? '')) throw Error('视图搜索条件不能含换行。');
  let open, result;
  const check = viewGuard();
  if (captureId) open = await prepareCapture(captureId);
  else if (search || lineId) result = await call('Search', search || { around: lineId });
  if (await call('PermitView', id) !== true) throw Error('视图请求已撤回或过期。');
  check();
  // No further awaits between accepting the reply and applying all options.
  open?.();
  commitView(request, result);
  if (request.sendMode) $('sendMode').value = request.sendMode;
  if (request.ending) $('ending').value = request.ending;
  if (request.sendMode || request.ending) $('ending').dispatchEvent(new Event('change'));
  if (request.connections !== undefined) panel('left', request.connections);
  if (request.inspector !== undefined) panel('right', request.inspector);
}

export async function applyCommand({ id, request }, conflict) {
  let error = '';
  try {
    if (conflict) throw conflict;
    await applyView(request, id);
  } catch (err) {
    error = String(err?.message ?? err ?? '');
    if (!error.trim()) error = '视图请求失败。';
  }
  await call(
    'ViewApplied',
    id,
    {
      ...terminalState(),
      connections: pressed('toggleLeft'),
      inspector: pressed('captures'),
    },
    error
  );
}
