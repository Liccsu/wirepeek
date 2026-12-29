import assert from 'node:assert/strict';
import { test } from 'node:test';
import { setImmediate as nextTurn } from 'node:timers/promises';

const nodes = new Map();
function get(id) {
  if (!nodes.has(id)) {
    const classes = new Set();
    nodes.set(id, {
      hidden: id === 'installUpdate', textContent: '',
      addEventListener(event, fn) { this[event] = fn; },
      classList: {
        add: name => classes.add(name), remove: name => classes.delete(name),
        toggle: (name, on) => on ? classes.add(name) : classes.delete(name),
        contains: name => classes.has(name),
      },
      setAttribute() {}, querySelector: () => ({ firstChild: { setAttribute() {} } }),
    });
  }
  return nodes.get(id);
}
globalThis.document = {
  documentElement: { dataset: {}, style: { setProperty() {} }, classList: { toggle() {} } },
  getElementById: get, querySelectorAll: () => [], querySelector: () => null,
};
globalThis.matchMedia = () => ({ addEventListener() {} });
globalThis.window = { mygo: { preferences: {}, on() {} } };
const { initUI } = await import('../frontend/ui.js');
const { initUpdates } = await import('../frontend/settings.js');
const release = {
  latest: '1.2.3', available: true, installable: true,
  source: 'gh-proxy.org', checkedBy: 'GitHub',
};

function start(t, updateMode, ...results) {
  nodes.clear();
  const calls = [];
  t.mock.method(globalThis, 'setTimeout', () => 0); // Toast dismissal.
  window.mygo.call = async (...args) => {
    calls.push(args);
    const result = results.shift();
    if (result instanceof Error) throw result;
    return result;
  };
  initUI({ settings: { updateMode, highlights: [], fontSize: 14, theme: 'light' } });
  initUpdates();
  return calls;
}

test('manual checks and downloads show independent source selections and ignore repeated clicks', async t => {
  const check = Promise.withResolvers(), download = Promise.withResolvers();
  const calls = start(t, '', check.promise, download.promise);
  await nextTurn();
  assert.deepEqual(calls, []);
  const checking = get('checkUpdate').click();
  assert.match(get('updateStatus').textContent, /测速.*检查/);
  assert.equal(get('checkUpdate').disabled, true);
  await get('checkUpdate').click();
  check.resolve(release);
  await checking;
  assert.equal(get('updateSources').textContent, '检查 gh-proxy.org · 核对 GitHub');
  assert.equal(get('installUpdate').hidden, false);
  const installing = get('installUpdate').click();
  assert.match(get('updateStatus').textContent, /测速.*下载/);
  assert.equal(get('installUpdate').disabled, true);
  await get('installUpdate').click();
  download.resolve('ghproxy.net');
  await installing;
  assert.deepEqual(calls, [['Terminal.CheckForUpdates'], ['Terminal.InstallUpdate', '1.2.3']]);
  assert.equal(get('updateSources').textContent, '检查 gh-proxy.org · 核对 GitHub · 下载 ghproxy.net');
  assert.match(get('updateStatus').textContent, /已安装 1\.2\.3/);
  assert.ok(get('checkUpdate').hidden && get('installUpdate').hidden);
});

test('startup check waits for the user and accepts an old empty install response', async t => {
  const calls = start(t, 'check', release, undefined);
  await nextTurn();
  assert.deepEqual(calls, [['Terminal.CheckForUpdates']]);
  assert.match(get('toast').textContent, /发现新版本/);
  assert.equal(get('installUpdate').hidden, false);
  await get('installUpdate').click();
  assert.match(get('updateStatus').textContent, /已安装/);
  assert.equal(get('updateSources').textContent, '检查 gh-proxy.org · 核对 GitHub');
});

test('automatic install reports the successful download source and readiness on next launch', async t => {
  const calls = start(t, 'auto', { ...release, source: 'GitHub', checkedBy: '' }, 'gh.dpik.top');
  await nextTurn();
  assert.deepEqual(calls, [['Terminal.CheckForUpdates'], ['Terminal.InstallUpdate', '1.2.3']]);
  assert.equal(get('updateSources').textContent, '检查 GitHub · 下载 gh.dpik.top');
  assert.match(get('toast').textContent, /已安装.*下次启动/);
});

test('matching mirrors alone cannot confirm the latest GitHub version', async t => {
  const calls = start(t, 'auto', { ...release, checkedBy: 'gh.dpik.top', available: false, installable: false });
  await nextTurn();
  assert.deepEqual(calls, [['Terminal.CheckForUpdates']]);
  assert.equal(get('updateStatus').textContent, '两个镜像均未发现新版本。');
  assert.ok(get('installUpdate').hidden && !get('checkUpdate').hidden);
});

for (const available of [true, false]) {
  test('unverified version never claims up to date or starts installation, available=' + available, async t => {
    const notice = '仅一个镜像可用，暂时无法核对版本。';
    const calls = start(t, 'auto', { ...release, available, installable: false, checkedBy: '', notice });
    await nextTurn();
    assert.deepEqual(calls, [['Terminal.CheckForUpdates']]);
    assert.ok(get('updateStatus').textContent.includes(notice));
    assert.doesNotMatch(get('updateStatus').textContent, /最新版本/);
    assert.equal(get('updateSources').textContent, '检查 gh-proxy.org');
    assert.ok(get('installUpdate').hidden && !get('checkUpdate').hidden);
  });
}

test('failed downloads allow retry, clearing stale sources and displaying the latest error', async t => {
  start(t, 'auto', release, new Error('Terminal.InstallUpdate: 下载失败'),
    new Error('Terminal.CheckForUpdates: 所有源均不可用'), { latest: '1.0.0', source: 'GitHub', available: false });
  await nextTurn();
  assert.match(get('toast').textContent, /安装失败/);
  assert.equal(get('updateStatus').textContent, '下载失败');
  assert.equal(get('updateSources').textContent, '检查 gh-proxy.org · 核对 GitHub');
  assert.ok(get('installUpdate').hidden && !get('checkUpdate').hidden && !get('checkUpdate').disabled);
  await get('checkUpdate').click();
  assert.equal(get('updateStatus').textContent, '所有源均不可用');
  assert.equal(get('updateSources').textContent, '');
  assert.ok(get('updateStatus').classList.contains('failed'));
  await get('checkUpdate').click();
  assert.equal(get('updateSources').textContent, '检查 GitHub');
  assert.equal(get('updateStatus').classList.contains('failed'), false);
  assert.equal(get('settings').classList.contains('has-update'), false);
});
