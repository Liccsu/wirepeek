// Metadata is supplied by the file. Keep it on one line, with a visible
// truncation marker. Never trim the actual log text or the raw bytes.
export function label(value) {
  if (!value) return '';
  const clipped = value.slice(0, 160).replace(/[\p{Cc}\p{Cf}\p{Zl}\p{Zp}]/gu, '·');
  return value.length > 160 ? clipped + '…（已截断）' : clipped;
}

// Legacy file snapshots may store detection time in triggeredAt. Keep
// that value visible without attributing it to a receiver or the device.
export function clockDetails(c) {
  const meta = c.metadata || {};
  const recorded = label(c.triggeredAt);
  const live = ['serial', 'tcp-client', 'tcp-server', 'rtt'].includes(meta.transport) && !meta.imported_at;
  return [
    live && recorded ? `主机接收 ${recorded}` : '主机接收时间未知',
    c.triggerDeviceTime ? `设备自报 ${c.triggerDeviceTime}（未核验）` : '设备时间未知',
    !live && recorded && `原记录时间（来源未核实）${recorded}`,
    meta.imported_at && `原日志导入 ${label(meta.imported_at)}`,
  ].filter(Boolean).join(' · ');
}
