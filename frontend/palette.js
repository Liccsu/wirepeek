import { $, click, element, on } from './ui.js';

// Only existing presentation actions. Search input never becomes a method or an element ID.
const actions = [
  ['filter', '搜索日志', 'find search', 'Ctrl F'],
  ['openRaw', '搜索整个文件', 'raw file search'],
  ['openChannels', '多通道分栏', 'channel split monitor'],
  ['livePlot', '主通道绘图 · 实时或当前页', 'live plot trend'],
  ['bookmarks', '本次书签', 'bookmark'],
  ['pause', '暂停或恢复显示', 'pause resume', 'Ctrl Space'],
  ['captures', '切换故障快照面板', 'capture fault', 'Ctrl J'],
  ['toggleLeft', '切换连接面板', 'panel', 'Ctrl B'],
  ['ascii', '文本视图', 'text'],
  ['hex', '十六进制视图', 'hex'],
  ['highlight', '日志高亮', 'highlight'],
  ['settings', '设置 · 外观与显示', 'settings 显示设置', 'Ctrl ,'],
  ['updatesTab', '软件更新', 'update 检查更新 自动更新'],
  ['aboutTab', '关于 wirepeek', 'about 仓库 作者 邮箱'],
  ['theme', '切换配色', 'theme'],
  ['shortcuts', '快捷键', 'keyboard shortcuts', 'F1'],
];

export function initPalette(focusSearch) {
  const dialog = $('paletteDialog'), input = $('paletteQuery'), list = $('paletteList');
  let matches = [], selected = -1;
  // Closing a native dialog restores focus, possibly to a live send form.
  // Consume only repeats of the same Enter press before they reach that form.
  let heldEnter = false;
  document.addEventListener('keydown', e => {
    if (e.key !== 'Enter') return;
    if (!e.repeat) {
      heldEnter = !!e.target?.closest?.('dialog[open]');
      return;
    }
    if (!heldEnter) return;
    e.preventDefault();
    e.stopImmediatePropagation();
  }, true);
  document.addEventListener('keyup', e => {
    if (e.key === 'Enter') heldEnter = false;
  }, true);
  function select(index) {
    if (selected >= 0) list.children[selected].setAttribute('aria-selected', 'false');
    selected = index;
    if (index < 0) {
      input.removeAttribute('aria-activedescendant');
      return;
    }
    const item = list.children[index];
    item.setAttribute('aria-selected', 'true');
    input.setAttribute('aria-activedescendant', item.id);
    item.scrollIntoView({ block: 'nearest' });
  }
  function run(index) {
    if (!dialog.open || !matches[index]) return;
    const [id] = matches[index];
    if (id !== 'filter' && $(id).disabled) return render();
    dialog.close();
    if (id === 'filter') focusSearch();
    else $(id).click();
  }
  function render() {
    const terms = input.value.toLowerCase().trim().split(/\s+/);
    matches = actions.filter(([id, label, keywords]) =>
      (id === 'filter' || !$(id).disabled) && terms.every(term => (label + ' ' + keywords).includes(term)));
    selected = -1;
    list.replaceChildren(...matches.map(([id, label, , shortcut], index) => {
      const item = element('div', label, 'between');
      item.id = 'palette-' + id;
      item.setAttribute('role', 'option');
      item.setAttribute('aria-selected', 'false');
      if (shortcut) item.append(element('kbd', document.documentElement.dataset.os === 'darwin' ? shortcut.replace('Ctrl', '⌘') : shortcut));
      item.onmousedown = e => e.preventDefault();
      item.onclick = () => run(index);
      return item;
    }));
    $('paletteEmpty').hidden = !!matches.length;
    select(matches.length ? 0 : -1);
  }
  click('palette', () => {
    input.value = '';
    dialog.showModal();
    render();
    input.focus();
  });
  on('paletteQuery', 'input', render);
  on('paletteQuery', 'keydown', e => {
    e.stopPropagation();
    if (e.isComposing || e.ctrlKey || e.metaKey || e.altKey || e.shiftKey) return;
    if (e.key === 'Escape') {
      e.preventDefault();
      dialog.close();
    } else if (e.key === 'Enter') {
      e.preventDefault();
      if (!e.repeat) run(selected);
    } else if (matches.length && ['ArrowUp', 'ArrowDown'].includes(e.key)) {
      e.preventDefault();
      select((selected + (e.key === 'ArrowUp' ? -1 : 1) + matches.length) % matches.length);
    }
  });
}
