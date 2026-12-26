import assert from 'node:assert/strict';
import { test } from 'node:test';
import { diagnostic, usbError } from '../frontend/usb.js';

const parent = { id: 'VID_1366&PID_0105', service: 'usbccgp' };
const serial = { id: parent.id + '&MI_00', service: 'JLinkCDC' };
const debug = { id: parent.id + '&MI_02', service: 'jlink', vendorInterface: true };
const interfaces = [serial, debug, parent];
const device = (code) => ({ pid: '0105', code });

test('JLinkCDC, jlink and usbccgp identify only MI_02 as the debug interface', () => {
  const passive = diagnostic({ interfaces }, false);
  assert.match(passive.advice, /MI_02.*jlink.*专用驱动.*可能/);
  assert.match(passive.details, /MI_00 · JLinkCDC（串口，保留）/);
  assert.match(passive.details, /usbccgp（复合父设备，保留）/);
  assert.doesNotMatch(passive.details, /libusb/);
  const failed = diagnostic({ interfaces, devices: [device(-5)] }, true);
  assert.match(failed.details, /LIBUSB_ERROR_NOT_FOUND/);
  assert.equal(failed.guide, true);
  assert.equal(failed.target, 'USB\\VID_1366&PID_0105&MI_02（Interface 2）');
  assert.match(failed.advice, /MI_02.*jlink.*无法打开.*J-Link 直连.*无需更换驱动/);
  assert.doesNotMatch(failed.advice, /WinUSB|Zadig/);
  assert.doesNotMatch(failed.advice, /MI_00|可能/);
  const otherUSB = { ...serial, service: 'WinUSB' };
  const mixed = diagnostic({ interfaces: [parent, debug, otherUSB], devices: [device(0)] }, true);
  assert.match(mixed.advice, /MI_02.*专用驱动/);
  assert.equal(mixed.guide, false);
  assert.match(mixed.details, /MI_02 · jlink（调试候选）/);
});

test('the guide derives interface and driver details from the live device', () => {
  const d = { ...debug, id: parent.id + '&MI_0A', version: '2.1.0', provider: 'Example', inf: 'oem7.inf' };
  const failed = diagnostic({ interfaces: [parent, d], devices: [device(-5)] }, true);
  assert.match(failed.advice, /MI_0A/);
  assert.match(failed.target, /MI_0A（Interface 10）/);
  assert.match(failed.details, /Example · 2.1.0 · oem7.inf/);
  const single = diagnostic({ interfaces: [{ ...d, id: parent.id }] }, false);
  assert.equal(single.target, 'USB\\VID_1366&PID_0105');
});

test('never offer a binding target from a partial, ambiguous, stale or non-debug device list', () => {
  for (const list of [
    [parent, serial], [parent, { ...serial, vendorInterface: true }],
    [parent, { ...serial, service: 'usbstor', vendorInterface: true }],
    [{ ...parent, vendorInterface: true }], [debug, debug], [parent, parent, debug],
    [parent, { ...debug, vendorInterface: false }], [parent, { ...debug, service: '' }],
    [parent, debug, { ...debug, id: 'VID_1366&PID_0101&MI_01' }],
    [{ ...debug, id: 'VID_1366&PID_0101&MI_02' }],
  ]) {
    const r = diagnostic({ interfaces: list, devices: [device(-5)] }, true);
    assert.equal(r.guide, false, JSON.stringify(list));
    assert.equal(r.target, undefined);
  }
  assert.equal(diagnostic({ interfaces, devices: [] }, true).guide, false);
  assert.equal(diagnostic({ interfaces, devices: [device(-5), device(-5)] }, true).guide, false);
});

test('WinUSB does not imply libusb success, libusb success does not imply RTT success', () => {
  const usb = [parent, { ...debug, service: 'WinUSB' }, serial];
  const scan = code => diagnostic({ interfaces: usb, devices: [device(code)] }, true);
  assert.match(scan(-5).advice, /兼容驱动/);
  assert.equal(scan(-5).guide, false);
  assert.doesNotMatch(scan(-5).advice, /更换驱动/);
  for (const [code, hint] of [[-6, /占用/], [-4, /断开/], [-3, /拒绝/], [-1, /打开设备失败/], [0, /继续验证/]]) {
    assert.match(scan(code).advice, hint);
  }
  assert.match(diagnostic({ devices: [device(0), device(-5)] }, true).advice, /多个/);
  assert.match(diagnostic({ interfaces: null, devices: null }, true).advice, /未枚举/);
  const unknown = diagnostic({ interfaces: [{ ...debug, unsupported: true }] }, true);
  assert.equal(unknown.guide, false);
  assert.match(unknown.advice, /不含此 PID/);
  for (const key of ['enumerationError', 'accessError']) {
    const report = diagnostic({ [key]: 'native failure', interfaces, devices: [device(-5)] }, true);
    assert.match(report.advice, /未完成/);
    assert.match(report.details, /native failure/);
    assert.equal(report.guide, false);
  }
});

test('the USB diagnostic never points to an unavailable Windows-only button', () => {
  const error = 'Failed to open device: LIBUSB_ERROR_NOT_FOUND\nError: No J-Link device found';
  assert.match(usbError(error, true), /检测 USB/);
  assert.doesNotMatch(usbError(error), /检测 USB/);
  assert.equal(usbError('No control block found'), undefined);
});
