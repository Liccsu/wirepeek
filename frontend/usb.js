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

// Windows reports interfaces, libusb opens whole devices. Never infer a
// one-to-one mapping from a PID, especially with several identical probes.
export function diagnostic(result, open) {
  const { enumerationError, accessError } = result;
  const all = result.interfaces || [], devices = result.devices || [];
  const interfaces = all.filter(i => !i.unsupported);
  const lines = all.map(i => i.id + ' · ' + (i.service || '未读到驱动服务') +
    (i.unsupported ? '（未支持）' : i.vendorInterface ? '（调试候选）' : ''));
  if (enumerationError) lines.push('Windows · ' + enumerationError);
  if (accessError) lines.push('libusb · ' + accessError);
  for (const d of devices) {
    const error = errors.get(d.code);
    const status = d.code === 0 ? '打开成功' : error ? 'LIBUSB_ERROR_' + error : '错误 ' + d.code;
    lines.push('libusb · PID_' + d.pid + ' · ' + status);
  }
  const accessible = devices.filter(d => d.code === 0).length;
  const candidates = interfaces.filter(i => i.vendorInterface);
  const drivers = candidates.length ? candidates : interfaces;
  const winusb = drivers.some(i => /^(winusb|libusbk|libusb0)$/i.test(i.service));
  const legacy = drivers.some(i => /^(jlink|j-link|segger|usbbulk)/i.test(i.service));
  const binding = '请在设备管理器中按硬件 ID 核对 J-Link 调试接口的 WinUSB 驱动。切勿改动复合父设备、串口或存储接口。更换驱动可能影响其他调试软件。';
  const details = lines.join('\n');
  const guide = message => ({ advice: message + binding, details, guide: true });
  let advice;
  if (enumerationError || accessError) advice = '检测未完成，请查看下方错误后重试。';
  else if (all.length && !interfaces.length && !devices.length)
    advice = '内置 OpenOCD 的 J-Link 列表不含此 PID。请保留当前驱动，核对探针型号。';
  else if (!interfaces.length && !devices.length)
    advice = 'Windows 未枚举到 VID_1366 设备。请检查 USB 数据线、接口和探针供电后重新检测。';
  else if (devices.length > 1)
    advice = '检测到多个 USB 候选设备。请单独接入目标探针再检测，避免混淆接口。';
  else if (accessible && candidates.length && !winusb)
    return guide('USB 设备可打开，但调试候选接口未识别到兼容驱动。');
  else if (accessible)
    advice = '内置 libusb 可以打开设备。请点击「连接」继续验证探针、芯片和 RTT。';
  else if (open && devices[0]?.code === -6) advice = 'USB 接口被占用，请关闭其他调试会话再检测。';
  else if (open && devices[0]?.code === -3) advice = 'USB 访问被拒绝，请检查设备权限和占用情况。';
  else if (open && devices[0]?.code === -4) advice = '检测期间设备已断开，请重新插拔后重试。';
  else if (open && devices.length && ![-5, -12].includes(devices[0].code))
    advice = '内置 libusb 打开设备失败，请核对下方错误。';
  else if (winusb)
    advice = 'Windows 已识别兼容驱动。请核对它是否绑定到调试接口，关闭占用探针的程序后重试。';
  else if (interfaces.length)
    return guide(legacy ? '检测到专用驱动，OpenOCD 可能无法访问。' : '未识别到兼容驱动。');
  else advice = '系统枚举结果发生变化，请重新检测。';
  return { advice, details, guide: false };
}
