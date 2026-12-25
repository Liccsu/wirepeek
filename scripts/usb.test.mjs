import assert from 'node:assert/strict';
import { test } from 'node:test';
import { diagnostic, usbError } from '../frontend/usb.js';

const parent = { id: 'VID_1366&PID_0105', service: 'usbccgp' };
const serial = { id: parent.id + '&MI_02', service: 'usbser' };
const debug = { id: parent.id + '&MI_00', service: 'JLink' };
const interfaces = [parent, debug, serial];
const device = (code) => ({ pid: '0105', code });

test('Windows composite parent and serial do not count as a WinUSB debug driver', () => {
  const passive = diagnostic({ interfaces }, false);
  assert.match(passive.advice, /专用驱动/);
  assert.match(passive.advice, /切勿改动复合/);
  assert.match(passive.details, /MI_00 · JLink/);
  assert.doesNotMatch(passive.details, /libusb/);
  const failed = diagnostic({ interfaces, devices: [device(-5)] }, true);
  assert.match(failed.details, /LIBUSB_ERROR_NOT_FOUND/);
  assert.equal(failed.guide, true);
  assert.match(failed.advice, /WinUSB/);
  assert.match(diagnostic({ interfaces: [parent, serial] }, false).advice, /未识别到兼容/);
  const otherUSB = { ...serial, service: 'WinUSB' };
  const mixed = diagnostic({ interfaces: [parent, { ...debug, vendorInterface: true }, otherUSB], devices: [device(0)] }, true);
  assert.match(mixed.advice, /调试候选接口未识别/);
  assert.match(mixed.details, /MI_00 · JLink（调试候选）/);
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
    const report = diagnostic({ [key]: 'native failure' }, true);
    assert.match(report.advice, /未完成/);
    assert.match(report.details, /native failure/);
  }
});

test('the USB diagnostic never points to an unavailable Windows-only button', () => {
  const error = 'Failed to open device: LIBUSB_ERROR_NOT_FOUND\nError: No J-Link device found';
  assert.match(usbError(error, true), /检测 USB/);
  assert.doesNotMatch(usbError(error), /检测 USB/);
  assert.equal(usbError('No control block found'), undefined);
});
