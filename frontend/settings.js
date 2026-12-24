import { $, call, click, notify, on, prefs, pressed, save, text } from './ui.js';

export function initSettings(startup) {
  const dialog = $('viewDialog'), form = $('viewForm');
  const tabs = dialog.querySelectorAll('nav button');
  const version = startup.version || '未知版本';
  const os = { darwin: 'macOS', windows: 'Windows', linux: 'Linux' }[startup.os] || startup.os;
  text('buildInfo', [version, os, startup.arch].filter(Boolean).join(' · '));
  text('currentVersion', '当前版本 ' + version);
  for (let size = 12; size <= 20; size++) $('fontSize').add(new Option(size + ' px', size));

  function toolStatus() {
    text('highlightCount', prefs.highlights.length + ' 条');
    text('ruleCount', prefs.rules.length + ' 条');
    text('sharingState', { control: '完全控制', 'read-only': '只读' }[$('mcpButton').dataset.mode] || '未共享');
  }
  function show(selected) {
    for (const tab of tabs) {
      tab.setAttribute('aria-pressed', tab === selected);
      $(tab.getAttribute('aria-controls')).hidden = tab !== selected;
    }
    toolStatus();
    form.scrollTop = 0;
    if (dialog.open) return;
    form.elements.theme.value = prefs.theme;
    $('timestamps').checked = prefs.timestamps;
    $('wrap').checked = prefs.wrap;
    $('fontSize').value = prefs.fontSize;
    $('autoCheck').checked = !!prefs.updateMode;
    $('autoInstall').checked = prefs.updateMode === 'auto';
    dialog.showModal();
    selected.focus({ preventScroll: true });
  }
  click('viewSettings', () => show($('displayTab')));
  click('settings', () => show($('settings').classList.contains('has-update') ? $('updatesTab') : $('displayTab')));
  for (const tab of tabs) click(tab.id, () => show(tab));
  for (const button of dialog.querySelectorAll('[data-tool]')) {
    button.addEventListener('click', () => $(button.dataset.tool).click());
  }
  document.addEventListener('close', () => { if (dialog.open) toolStatus(); }, true);
  for (const link of ['email', 'repository', 'releases']) click(link, () => call('OpenProjectLink', link));

  on('autoInstall', 'change', () => {
    if ($('autoInstall').checked) $('autoCheck').checked = true;
  });
  on('autoCheck', 'change', () => {
    if (!$('autoCheck').checked) $('autoInstall').checked = false;
  });
  on('viewForm', 'submit', async e => {
    e.preventDefault();
    await save({
      theme: form.elements.theme.value,
      timestamps: $('timestamps').checked,
      wrap: $('wrap').checked,
      fontSize: +$('fontSize').value,
      updateMode: $('autoInstall').checked ? 'auto' : $('autoCheck').checked ? 'check' : '',
    });
    dialog.close();
    if (pressed('follow')) $('log').scrollTop = $('log').scrollHeight;
    document.dispatchEvent(new Event('viewchange'));
  });
  initUpdates();
}

export function initUpdates() {
  const check = $('checkUpdate'), install = $('installUpdate');
  let latest = '', busy = false, ready = false;
  function status(message, failed = false) {
    $('updateStatus').classList.toggle('failed', failed);
    text('updateStatus', message);
  }
  async function run(manualInstall, background = false) {
    if (busy || ready) return;
    busy = true;
    check.disabled = install.disabled = true;
    try {
      if (!manualInstall) {
        status('正在检查更新…');
        check.classList.add('checking');
        const result = await call('CheckForUpdates');
        latest = result.latest;
        $('settings').classList.toggle('has-update', result.available);
        $('updatesTab').classList.toggle('has-update', result.available);
        if (!result.available) {
          status(latest ? '已是最新版本。' : '仓库暂无正式版本。');
          return;
        }
        if (background) notify('发现新版本 ' + latest + '，请查看设置中的软件更新。');
        if (!result.installable) {
          status('发现 ' + latest + '，请前往发布记录下载适用的安装包。');
          return;
        }
        if (!background || prefs.updateMode !== 'auto') {
          status('发现新版本 ' + latest + '，安装后下次启动生效。');
          check.hidden = true;
          install.hidden = false;
          return;
        }
      }
      status('正在下载并校验 ' + latest + '…');
      await call('InstallUpdate', latest);
      ready = true;
      status('已安装 ' + latest + '，下次启动生效。');
      if (!document.querySelector('#viewDialog[open] #updatesPage:not([hidden])'))
        notify('已安装 ' + latest + '，下次启动生效。');
    } catch (err) {
      status(String(err.message || err).replace(/^Terminal\.\w+: /, ''), true);
      if (manualInstall || latest) {
        install.hidden = true;
        check.hidden = false;
      }
    } finally {
      busy = false;
      check.classList.remove('checking');
      check.disabled = install.disabled = false;
      if (ready) check.hidden = install.hidden = true;
    }
  }
  click('checkUpdate', () => run(false));
  click('installUpdate', () => run(true));
  if (prefs.updateMode) void run(false, true);
}
