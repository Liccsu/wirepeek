import { $, bindDecimalInput, call, click, on, text } from './ui.js';
import { portLabel, scanPorts } from './ports.js';

export function channelLabel(tab) {
  if (tab.kind !== 'serial') return tab.kind.toUpperCase() + ' · ' + tab.address;
  const { baud, dataBits, parity, stopBits } = tab.serial;
  return tab.address + ' · ' + baud + ' · ' + dataBits + parity[0].toUpperCase() + stopBits;
}

// Serial choices are local to this dialog. Never use the primary connection
// form, automatically pick the first port, or restore a stale scan on reopen.
export function bindChannelSerial(update, occupied) {
  const os = document.documentElement.dataset.os;
  const supported = os === 'windows' || os === 'linux';
  const kind = $('channelKind'), port = $('channelPort');
  const active = () => supported && kind.value === 'serial';
  const option = $('channelSerialKind');
  option.hidden = option.disabled = !supported;
  const baud = bindDecimalInput('channelBaud', '波特率', 1, 12000000, { update });
  let devices = [], scanning = false, revision = 0;
  const available = p => p.binding && !p.uncertain && !occupied(p.name);
  const selected = () => devices.find(p => p.name === port.value && available(p));
  function reset() {
    revision++;
    scanning = false;
    devices = [];
    const prompt = new Option('选择串口', '');
    prompt.disabled = true;
    port.replaceChildren(prompt);
    port.value = '';
    text('channelPortHint', '请刷新并重新选择串口。');
  }
  async function scan() {
    reset();
    if (!active() || !$('channelDialog').open) return update();
    const request = revision;
    scanning = true;
    text('channelPortHint', '正在读取端口列表…');
    update();
    try {
      const result = await call('PortDetails');
      if (request !== revision) return;
      devices = scanPorts(null, result || [], '').ports;
      for (const p of devices) {
        const item = new Option(portLabel(p) + (occupied(p.name) ? ' · 已占用' : ''), p.name);
        item.disabled = !available(p);
        port.append(item);
      }
      text('channelPortHint', devices.some(available)
        ? '请选择有唯一身份的 USB 串口。'
        : '没有可用的附加串口。无序列号或身份重复的设备请使用主通道。');
    } catch {
      if (request === revision) text('channelPortHint', '读取端口失败，请刷新重试。');
    } finally {
      if (request === revision) {
        scanning = false;
        update();
      }
    }
  }
  on('channelKind', 'change', scan);
  click('refreshChannelPorts', scan);
  on('channelPort', 'change', () => {
    const device = selected();
    text('channelPortHint', device ? portLabel({ ...device, product: '' }) : '请重新选择串口。');
    update();
  });
  function controls(locked) {
    if (active() && port.value && !selected()) {
      port.value = '';
      text('channelPortHint', '串口已占用或不可用，请刷新后重新选择。');
    }
    if (active()) {
      baud.read();
      const message = $('channelBaud').validationMessage;
      text('channelBaudError', message);
      $('channelBaudError').hidden = !message;
    }
    $('channelHost').hidden = active();
    $('channelPortField').hidden = $('channelSerialFields').hidden = !active();
    $('channelSerialFields').disabled = locked || !active();
    $('refreshChannelPorts').disabled = port.disabled = locked || !active() || scanning;
  }
  function read() {
    const device = selected();
    if (!active() || scanning || !device) return;
    const speed = baud.read();
    if (speed === null) return;
    const serial = { baud:speed, dataBits:+$('channelDataBits').value,
      parity:$('channelParity').value, stopBits:$('channelStopBits').value };
    return { address:device.name, binding:device.binding, serial };
  }
  return { active, controls, read, reset, scan };
}
