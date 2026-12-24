import { element, icon } from './ui.js';

// Leave form submission, labels, validation and programmatic changes on the
// original select. Only the transient menu lives in the WebView's top layer.
export function initPickers() {
  if (!HTMLElement.prototype.showPopover) return;
  const forced = matchMedia('(forced-colors: active)');
  const menu = element('div', undefined, 'picker');
  menu.id = 'picker';
  menu.popover = 'manual';
  menu.setAttribute('role', 'listbox');
  menu.tabIndex = -1;
  let field, active, prefix = '', typedAt = 0;
  const changes = new MutationObserver(() => close());
  function close(restore = false) {
    if (!field) return;
    changes.disconnect();
    const target = field;
    field = null;
    target.removeAttribute('aria-expanded');
    target.removeAttribute('aria-controls');
    menu.hidePopover();
    menu.remove();
    if (restore) target.focus({ preventScroll: true });
  }

  function highlight(row) {
    if (!row || row.hasAttribute('aria-disabled')) return;
    active?.classList.remove('active');
    active = row;
    active.classList.add('active');
    menu.setAttribute('aria-activedescendant', row.id);
    row.scrollIntoView({ block: 'nearest' });
  }

  function choose(row) {
    const target = field;
    if (!target || !row || !menu.contains(row)) return;
    const index = Number(row.dataset.index);
    const option = target.options[index];
    if (!option || option.matches(':disabled') || target.matches(':disabled')) return;
    close(true);
    if (index === target.selectedIndex) return;
    target.selectedIndex = index;
    for (const type of ['input', 'change']) target.dispatchEvent(new Event(type, { bubbles: true }));
  }

  function open(target) {
    if (field) close();
    field = target;
    prefix = '';
    active = null;
    menu.replaceChildren();
    menu.removeAttribute('aria-activedescendant');
    const label = target.labels?.[0]?.cloneNode(true);
    label?.querySelector('select')?.remove();
    menu.setAttribute('aria-label', target.getAttribute('aria-label') || label?.textContent.trim() || target.id);
    for (const option of target.options) {
      if (option.hidden) continue;
      const row = element('div');
      row.id = 'choice-' + option.index;
      row.dataset.index = option.index;
      row.setAttribute('role', 'option');
      row.setAttribute('aria-selected', option.selected);
      if (option.matches(':disabled')) row.setAttribute('aria-disabled', 'true');
      row.append(element('span', option.label));
      if (option.selected) icon(row, 'check');
      menu.append(row);
    }
    target.focus({ preventScroll: true });
    target.setAttribute('aria-controls', menu.id);
    target.setAttribute('aria-expanded', 'true');
    (target.closest('dialog') || document.body).append(menu);
    menu.showPopover();
    const rect = target.getBoundingClientRect();
    const style = getComputedStyle(target);
    menu.style.font = style.font;
    menu.style.minWidth = Math.min(rect.width, innerWidth - 16) + 'px';
    menu.style.maxHeight = '';
    const below = innerHeight - rect.bottom - 14, above = rect.top - 14;
    const flip = below < menu.offsetHeight && above > below;
    menu.style.maxHeight = 'min(20em, ' + (flip ? above : below) + 'px)';
    menu.style.left = Math.max(8, Math.min(rect.left, innerWidth - menu.offsetWidth - 8)) + 'px';
    menu.style.top = (flip ? rect.top - 6 - menu.offsetHeight : rect.bottom + 6) + 'px';
    menu.focus({ preventScroll: true });
    menu.scrollTop = 0;
    highlight(menu.querySelector('[aria-selected=true]:not([aria-disabled])') || menu.querySelector('[role=option]:not([aria-disabled])'));
    // Port discovery and snapshot polling can replace options while open.
    changes.observe(target, { childList: true, attributes: true, subtree: true, characterData: true });
  }

  function handles(target) {
    return target instanceof HTMLSelectElement && !target.multiple && target.size <= 1 &&
      !target.matches(':disabled') && target.options.length && !forced.matches;
  }

  document.addEventListener('pointerdown', e => {
    if (field && !menu.contains(e.target) && e.target !== field) close();
  }, true);
  document.addEventListener('mousedown', e => {
    if (e.button === 0 && handles(e.target)) e.preventDefault();
  }, true);
  document.addEventListener('click', e => {
    if (!handles(e.target)) return;
    e.preventDefault();
    if (e.target === field) close(true);
    else open(e.target);
  }, true);
  document.addEventListener('keydown', e => {
    if (e.isComposing) return;
    if (field) {
      e.stopImmediatePropagation();
      if (e.key === 'Tab') return close(true);
      e.preventDefault();
      if (e.ctrlKey || e.metaKey) return;
      if (e.key === 'Escape' || e.key === 'F4' || e.altKey && e.key === 'ArrowUp') return close(true);
      if (e.key === 'Enter' || e.key === ' ') {
        if (!e.repeat) choose(active);
        return;
      }
      const rows = [...menu.children].filter(row => !row.hasAttribute('aria-disabled'));
      const index = rows.indexOf(active);
      const item = { Home: 0, End: rows.length - 1, ArrowUp: index - 1, ArrowDown: index + 1,
        PageUp: index - 8, PageDown: index + 8 }[e.key];
      if (item !== undefined) return highlight(rows[Math.max(0, Math.min(item, rows.length - 1))]);
      if (e.key.length === 1 && !e.altKey) {
        prefix = (e.timeStamp - typedAt < 700 ? prefix : '') + e.key.toLowerCase();
        typedAt = e.timeStamp;
        highlight(rows.find(row => row.textContent.toLowerCase().startsWith(prefix)));
      }
    } else if (handles(e.target) && !e.ctrlKey && !e.metaKey &&
        (['Enter', ' ', 'F4'].includes(e.key) || e.altKey && e.key === 'ArrowDown')) {
      e.preventDefault();
      e.stopImmediatePropagation();
      if (!e.repeat) open(e.target);
    }
  }, true);
  menu.addEventListener('pointermove', e => {
    if (e.pointerType === 'mouse') highlight(e.target.closest('[role=option]'));
  });
  menu.addEventListener('mousedown', e => e.preventDefault());
  menu.addEventListener('click', e => choose(e.target.closest('[role=option]')));
  menu.addEventListener('blur', () => close());
  document.addEventListener('scroll', e => { if (field && e.target.contains(field)) close(); }, true);
  window.addEventListener('resize', () => close());
  window.addEventListener('blur', () => close());
}
