// Prefer the libusb cause over the final generic "No J-Link device found".
// Keep OpenOCD's full unmodified log available in the expandable error panel.
export function usbError(error, canCheck = false) {
  const next = canCheck ? '请点「检测 USB」核对驱动。' : '请检查 USB 接口驱动。';
  if (/LIBUSB_ERROR_BUSY/i.test(error)) return 'USB 接口被占用。请关闭其他调试会话后重试。';
  if (/LIBUSB_ERROR_ACCESS/i.test(error)) return 'USB 访问被拒绝。请检查设备权限和驱动。';
  if (/LIBUSB_ERROR_NO_DEVICE/i.test(error)) return 'USB 设备已断开。请重新插拔探针。';
  if (/LIBUSB_ERROR_NOT_SUPPORTED/i.test(error)) return '当前 USB 接口不支持此操作。' + next;
  if (/LIBUSB_ERROR_NOT_FOUND/i.test(error))
    return 'USB 打开失败（LIBUSB_ERROR_NOT_FOUND）。' + next;
  if (/no J-Link device|J-Link device not found/i.test(error))
    return 'OpenOCD 未找到可用的 J-Link。请核对探针序列号。' + next;
}

const errors = new Map([
  [-1, 'IO'], [-2, 'INVALID_PARAM'], [-3, 'ACCESS'], [-4, 'NO_DEVICE'], [-5, 'NOT_FOUND'],
  [-6, 'BUSY'], [-7, 'TIMEOUT'], [-8, 'OVERFLOW'], [-9, 'PIPE'], [-10, 'INTERRUPTED'],
  [-11, 'NO_MEM'], [-12, 'NOT_SUPPORTED'], [-99, 'OTHER'],
]);

const compatible = /^(winusb|libusbk|libusb0)$/i;
const dedicated = /^(?:usb)?j-?link(?:arm|x64|usb)?$|^(?:segger|usbbulk)/i;
const serial = /^(?:jlinkcdc|usbser|usbcdc)/i;
const other = /^(?:usbccgp|usbstor|uaspstor|hidusb)$/i;

function describeInterface(i) {
  const role = i.unsupported ? '未支持' : serial.test(i.service) ? '串口，保留'
    : /^usbccgp$/i.test(i.service) ? '复合父设备，保留' : other.test(i.service) ? '其他接口，保留'
    : i.vendorInterface ? '调试候选' : '';
  const driver = [i.provider, i.version, i.inf].filter(Boolean).join(' · ');
  return i.id + ' · ' + (i.service || '未读到驱动服务') + (role ? '（' + role + '）' : '') +
    (driver ? '\n' + driver : '');
}

// SetupAPI describes interfaces, while libusb_open addresses a whole device.
// A PID alone cannot identify one of several identical probes. Only show
// the switch to native J-Link for a single, unambiguous, vendor-specific interface.
export function diagnostic(result, open) {
  const { enumerationError, accessError } = result;
  const all = result.interfaces || [], devices = result.devices || [];
  const interfaces = all.filter(i => !i.unsupported);
  const lines = all.map(describeInterface);
  if (enumerationError) lines.push('Windows · ' + enumerationError);
  if (accessError) lines.push('libusb · ' + accessError);
  for (const d of devices) {
    const error = errors.get(d.code);
    const status = d.code === 0 ? '打开成功' : error ? 'LIBUSB_ERROR_' + error : '错误 ' + d.code;
    lines.push('libusb · PID_' + d.pid + ' · ' + status);
  }
  const details = lines.join('\n');
  const message = advice => ({ advice, details, guide: false });
  if (enumerationError || accessError) return message('检测未完成，请查看下方错误后重试。');
  if (all.length && !interfaces.length && !devices.length)
    return message('内置 OpenOCD 的 J-Link 列表不含此 PID。请保留当前驱动，核对探针型号。');
  if (!interfaces.length && !devices.length)
    return message('Windows 未枚举到 VID_1366 设备。请检查 USB 数据线、接口和探针供电后重新检测。');

  const candidates = interfaces.filter(i => i.vendorInterface && !serial.test(i.service) && !other.test(i.service));
  const bases = interfaces.map(i => i.id.split('&MI_')[0]);
  const parents = interfaces.filter(i => !i.id.includes('&MI_'));
  if (devices.length > 1 || candidates.length > 1 || parents.length > 1 || new Set(bases).size > 1)
    return message('检测到多个 USB 候选设备或接口。请单独接入目标探针再检测，避免混淆接口。');
  const device = devices[0];
  if (!interfaces.length || (device && bases[0] !== 'VID_1366&PID_' + device.pid))
    return message('系统枚举结果发生变化，请重新检测。');
  if (open && !device)
    return message('Windows 检测到了探针，但内置 libusb 没有枚举到匹配设备。请重新插拔后检测。');
  if (device?.code === -6) return message('USB 接口被占用，请关闭其他调试会话再检测。');
  if (device?.code === -3) return message('USB 访问被拒绝，请检查设备权限和占用情况。');
  if (device?.code === -4) return message('检测期间设备已断开，请重新插拔后重试。');
  if (device && ![0, -5, -12].includes(device.code))
    return message('内置 libusb 打开设备失败，请核对下方错误。');

  const debug = candidates[0];
  if (!debug)
    return message('未能确认 J-Link 调试接口。请保留当前驱动，检查接口列表后重新检测。');
  const mi = debug.id.match(/&MI_([0-9A-F]{2})$/)?.[1];
  const port = mi ? '调试接口 MI_' + mi : 'J-Link 调试接口';
  if (compatible.test(debug.service)) {
    if (device?.code === 0)
      return message('内置 libusb 可以打开设备。请点击「连接」继续验证探针、芯片和 RTT。');
    return message(port + ' 已绑定兼容驱动 ' + debug.service + '。请关闭占用探针的程序后重试。');
  }
  if (!dedicated.test(debug.service))
    return message(port + ' 未识别到兼容驱动。请先核对设备和驱动信息。');
  if (!mi && interfaces.length > 1)
    return message('未能确认独立的调试接口，请保留驱动并检查复合设备。');
  if (device?.code === 0)
    return message('USB 设备可打开，但' + port + ' 使用专用驱动。请点击「连接」验证实际访问。');
  const reason = device ? 'OpenOCD 无法打开。' : 'OpenOCD 可能无法访问。';
  const label = mi ? '（Interface ' + parseInt(mi, 16) + '）' : '';
  return {
    advice: port + ' 使用 ' + debug.service + ' 专用驱动。' + reason + '请切换到「J-Link 直连」，无需更换驱动。',
    details, guide: true, target: 'USB\\' + debug.id + label,
  };
}
