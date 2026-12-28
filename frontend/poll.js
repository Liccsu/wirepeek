import { $, call, report, syncSettings, text } from './ui.js';
import { applyCommand, syncRemote } from './mcp.js';
import { clearDisconnectTarget, clearReconnectTarget, clearSignalTarget, connectionStatus, formRevision, reconnectPoll } from './connection.js';
import { clearRecorderTarget, syncClearTarget, pollRequest, updateEmpty, updateFrame, updateRecorder, viewGuard } from './terminal.js';
import { updateCaptures } from './captures.js';
import { sendStatus } from './send.js';

// Only rebase around synchronous automatic updates. An edit can also arrive
// between an inner promise resolving and its caller resuming.
function watchView() {
  let check = viewGuard(), conflict;
  return {
    check() {
      try {
        check();
      } catch (err) {
        conflict = err;
      }
      return conflict;
    },
    rebase() { check = viewGuard(); },
  };
}

export function createPoll(throughput) {
  // IDs belong to this desktop instance. A lost IPC receipt can leave the
  // same command in subsequent polls until the backend times it out.
  let handled;
  return async function poll() {
    const request = pollRequest(), policyRevision = reconnectPoll(), form = formRevision;
    let delay = 100, command, stale;
    try {
      const result = await call('Poll', ...request.args);
      const { status, recording, frame, revision, remote, connectionId, sessionId } = result;
      if (remote.command?.id !== handled) command = remote.command;
      handled = remote.command?.id;
      const guard = command && Object.keys(command.request).length ? watchView() : null;
      await syncSettings(revision, guard);
      const changed = await syncRemote(remote, guard, policyRevision, result, form);
      if (changed === null || !form || form !== formRevision) {
        stale = true;
        throw Error('连接已变化，正在重新同步。');
      }
      const conflict = guard?.check();
      connectionStatus(status, recording, changed, connectionId, sessionId, result.liveReconnect, policyRevision, result.localSession, result.jlinkRetryRemembered);
      sendStatus(status.state === 'CONNECTED', connectionId);
      syncClearTarget(result, request);
      updateRecorder(result, request);
      throughput(frame?.stats, status.state === 'CONNECTED');
      if (frame) {
        updateFrame(frame, request);
        updateCaptures(frame.captures);
      } else if (!$('empty').hidden) updateEmpty();
      if (command) {
        const pending = command;
        command = undefined;
        await applyCommand(pending, conflict);
      }
    } catch (err) {
      clearSignalTarget();
      clearDisconnectTarget();
      clearReconnectTarget();
      clearRecorderTarget();
      syncClearTarget();
      if (command) {
        // Keep local IPC details out of the remote error.
        await applyCommand(command, Error('桌面同步失败。')).catch(() => {});
      }
      sendStatus(false, 0);
      $('saveProfile').disabled = true;
      if (stale) {
        text('status', '正在同步');
      } else {
        text('status', 'IPC ERROR');
        $('status').parentElement.dataset.state = 'DISCONNECTED';
        report(err);
        delay = 1000;
      }
    }
    setTimeout(poll, delay);
  };
}
