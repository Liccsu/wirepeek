// Scalar, critically damped spring. Retargeting preserves the on-screen
// position and velocity. Use the exact solution, including after a slow frame.
const root = document.documentElement;
const motion = matchMedia('(prefers-reduced-motion: reduce)');
const solid = matchMedia('(prefers-reduced-transparency: reduce)');
const contrast = matchMedia('(prefers-contrast: more), (forced-colors: active)');
const active = new Set();

export function spring(initial, paint, response = 0.28) {
  let value = initial,
    goal = initial,
    velocity = 0,
    previous = 0,
    frame = 0;
  const omega = (2 * Math.PI) / response;
  function finish() {
    cancelAnimationFrame(frame);
    frame = velocity = 0;
    value = goal;
    active.delete(finish);
    paint(value, true);
  }
  function advance(now) {
    const dt = Math.max(0, now - previous) / 1000;
    previous = now;
    const x = value - goal;
    const decay = Math.exp(-omega * dt);
    const offset = (velocity + omega * x) * dt;
    value = goal + (x + offset) * decay;
    velocity = (velocity - omega * offset) * decay;
    if (Math.abs(value - goal) < 0.002 && Math.abs(velocity) < 0.04) return finish();
    paint(value, false);
    frame = requestAnimationFrame(advance);
  }
  return (next, animate = true) => {
    goal = next;
    if (!animate || root.classList.contains('reduce-motion')) return finish();
    if (frame || goal === value) return;
    previous = performance.now();
    active.add(finish);
    paint(value, false);
    frame = requestAnimationFrame(advance);
  };
}

function preferences() {
  const p = window.mygo.preferences;
  const reduced = motion.matches || p.reduceMotion;
  root.classList.toggle('reduce-motion', reduced);
  root.classList.toggle('opaque', solid.matches || p.reduceTransparency);
  root.classList.toggle('contrast', contrast.matches || p.highContrast);
  if (reduced) for (const finish of active) finish();
}

const selections = new WeakMap();
export function selectSegment(button) {
  const group = button.parentElement;
  const buttons = [...group.querySelectorAll('button')];
  for (const option of buttons) {
    option.tabIndex = option === button ? 0 : -1;
    option.setAttribute('aria-pressed', option === button);
  }
  const index = buttons.indexOf(button);
  if (!selections.has(group)) {
    const thumb = group.querySelector('.thumb');
    const move = spring(
      index,
      (value) => {
        thumb.style.transform = `translate3d(${value * 100}%,0,0)`;
      },
      0.22
    );
    move(index, false);
    selections.set(group, move);
  } else {
    selections.get(group)(index);
  }
}

export function initMotion() {
  preferences();
  window.mygo.on('mygo:preferences', preferences);
  for (const query of [motion, solid, contrast]) query.addEventListener('change', preferences);
  for (const group of document.querySelectorAll('.segments')) {
    selectSegment(group.querySelector('[aria-pressed=true]'));
    group.addEventListener('keydown', (e) => {
      if (e.altKey || e.metaKey || e.ctrlKey) return;
      const buttons = [...group.querySelectorAll('button')];
      const i = buttons.indexOf(e.target);
      const next = { ArrowLeft: i - 1, ArrowRight: i + 1, Home: 0, End: buttons.length - 1 }[e.key];
      if (next === undefined) return;
      e.preventDefault();
      const target = buttons.at(next % buttons.length);
      target.focus();
      target.click();
    });
  }
}
