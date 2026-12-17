import { $, click, prefs, press, report, save } from './ui.js';
import { spring } from './motion.js';

const board = $('workspace');
const gap = 10;
const minLog = 480;
const sides = {};
let priority = 'left';
let dragging;
let available;

function create(side, name, toggle, min, max) {
  const pane = $(side === 'left' ? 'connections' : 'inspector');
  const bar = $(name + 'Divider');
  const key = name + 'Width';
  const sign = side === 'left' ? 1 : -1;
  const initial = !pane.hidden;
  const reveal = spring(
    initial ? 1 : 0,
    (amount, settled) => {
      if (settled) {
        pane.hidden = amount === 0;
        pane.style.removeProperty('transform');
        pane.style.removeProperty('opacity');
      } else {
        pane.style.transform = `translate3d(${sign * (amount - 1) * 24}px,0,0)`;
        pane.style.opacity = String(amount);
      }
    },
    0.23
  );
  const p = {
    side,
    pane,
    bar,
    toggle,
    min,
    max,
    sign,
    key,
    reveal,
    requested: initial,
    shown: initial,
    preferred: prefs[key] || 0,
  };
  bar.setAttribute('aria-valuemin', min);
  click(toggle, () => panel(side, !p.shown));
  bindDivider(p);
  return p;
}

function show(p, open, animate) {
  if (p.shown === open) return;
  if (!open && (p.pane.contains(document.activeElement) || document.activeElement === p.bar)) {
    $(p.toggle).focus({ preventScroll: true });
  }
  p.shown = open;
  p.pane.inert = !open;
  p.pane.hidden = false;
  p.bar.hidden = !open;
  press(p.toggle, open);
  p.reveal(open ? 1 : 0, animate);
}

// Resize only on direct input. Opening and closing changes log layout once.
// A temporary constraint (e.g. a smaller screen) never overwrites the saved width.
function size(p, width, limit) {
  p.limit = limit;
  p.width = Math.max(p.min, Math.min(limit, Math.round(width)));
  p.pane.style.width = p.width + 'px';
  board.style.setProperty('--' + p.side, (p.shown ? p.width + gap : 0) + 'px');
  p.bar.setAttribute('aria-valuenow', p.width);
  p.bar.setAttribute('aria-valuemax', limit);
}

function fit(animate = false) {
  const { left, right } = sides;
  const width = board.clientWidth;
  available = width - minLog;
  const compact = available < left.min + right.min + 2 * gap;
  const both = left.requested && right.requested;
  const wasRight = right.shown;
  const wasLeft = left.shown;
  for (const p of [left, right]) {
    const visible = p.requested && (!compact || !both || p.side === priority);
    show(p, visible, animate);
  }
  const scaled = parseFloat(getComputedStyle(document.documentElement).fontSize) / 16;
  const l = left.preferred || Math.min(380, Math.max(282, Math.round(282 * scaled)));
  const r =
    right.preferred || Math.min(460, Math.max(320, Math.round(width * 0.26), Math.round(320 * scaled)));
  const room = available - gap;
  if (left.shown && right.shown) {
    const total = room - gap;
    const first = sides[priority],
      second = first === left ? right : left;
    size(first, first === left ? l : r, Math.min(first.max, total - second.min));
    size(second, second === left ? l : r, Math.min(second.max, total - first.width));
    first.limit = Math.min(first.max, total - second.width);
    first.bar.setAttribute('aria-valuemax', first.limit);
  } else {
    size(left, l, Math.max(left.min, Math.min(left.max, room)));
    size(right, r, Math.max(right.min, Math.min(right.max, room)));
  }
  if (wasLeft !== left.shown || wasRight !== right.shown) {
    document.dispatchEvent(new Event('panels'));
  }
}

export function panel(side, visible) {
  if (dragging) dragging.cancel();
  sides[side].requested = visible;
  if (visible) priority = side;
  fit(true);
}

function bindDivider(p) {
  const { bar } = p;
  let timer;
  function commit() {
    clearTimeout(timer);
    timer = 0;
    save({ [p.key]: p.preferred }).catch(report);
  }
  function reset() {
    p.preferred = 0;
    fit();
    commit();
  }
  function resize(width) {
    size(p, width, p.limit);
    const other = p === sides.left ? sides.right : sides.left;
    if (other.shown) {
      other.limit = Math.min(other.max, available - gap * 2 - p.width);
      other.bar.setAttribute('aria-valuemax', other.limit);
    }
  }
  bar.addEventListener('dblclick', reset);
  bar.addEventListener('keydown', (e) => {
    if (dragging || e.altKey || e.metaKey || e.ctrlKey) return;
    const step = p.sign * (e.shiftKey ? 32 : 8);
    const next = { ArrowLeft: p.width - step, ArrowRight: p.width + step, Home: p.min, End: p.limit }[e.key];
    if (e.key === 'Enter') {
      e.preventDefault();
      reset();
    } else if (next !== undefined) {
      e.preventDefault();
      resize(next);
      p.preferred = p.width;
      clearTimeout(timer);
      timer = setTimeout(commit, 200);
    }
  });
  bar.addEventListener('blur', () => {
    if (timer) commit();
  });
  bar.addEventListener('pointerdown', (e) => {
    if (e.button !== 0 || !e.isPrimary || dragging) return;
    const start = p.width;
    const id = e.pointerId;
    bar.setPointerCapture(id);
    board.classList.add('resizing');
    const move = (event) => {
      if (event.pointerId === id) resize(start + p.sign * (event.clientX - e.clientX));
    };
    const release = (event) => {
      if (event.pointerId !== id) return;
      move(event);
      stop(false);
    };
    const cancel = () => stop(true);
    const escape = (event) => {
      if (event.key === 'Escape') {
        event.preventDefault();
        cancel();
      }
    };
    const stop = (cancelled) => {
      bar.removeEventListener('pointermove', move);
      bar.removeEventListener('pointerup', release);
      bar.removeEventListener('lostpointercapture', cancel);
      bar.removeEventListener('pointercancel', cancel);
      window.removeEventListener('blur', cancel);
      window.removeEventListener('keydown', escape, true);
      if (bar.hasPointerCapture(id)) bar.releasePointerCapture(id);
      board.classList.remove('resizing');
      dragging = null;
      if (cancelled) resize(start);
      else if (p.width !== start) {
        p.preferred = p.width;
        commit();
      }
    };
    dragging = { cancel };
    bar.addEventListener('pointermove', move);
    bar.addEventListener('pointerup', release);
    bar.addEventListener('lostpointercapture', cancel);
    bar.addEventListener('pointercancel', cancel);
    window.addEventListener('blur', cancel);
    window.addEventListener('keydown', escape, true);
  });
}

export function initPanels() {
  sides.left = create('left', 'connection', 'toggleLeft', 256, 420);
  sides.right = create('right', 'inspector', 'captures', 300, 580);
  click('closeInspector', () => panel('right', false));
  const update = () => {
    if (dragging) dragging.cancel();
    fit();
  };
  window.addEventListener('resize', update);
  document.addEventListener('settingschange', () => {
    sides.left.preferred = prefs.connectionWidth;
    sides.right.preferred = prefs.inspectorWidth;
    update();
  });
  window.mygo.on('mygo:preferences', update);
  fit();
}
