// Keep the same line under the reader's eye when wrapping or pane sizes
// change. A manual scroll replaces the anchor. Live following skips this
// bookkeeping altogether and uses the terminal's own tail positioning.
export function readingPosition(view, enabled) {
  let line,
    offset = 0.5,
    bias = 0.5,
    lastTop,
    width,
    height,
    pinned;

  function restore() {
    if (!enabled() || !line || !view.clientHeight) return;
    // Changing ASCII/HEX redraws the same rows with different heights.
    if (!line.isConnected && line.dataset.line) {
      line = view.querySelector(`[data-line="${line.dataset.line}"]`);
      if (!line) return;
    }
    width = view.clientWidth;
    height = view.clientHeight;
    const size = line.offsetHeight;
    // Distribute only the space left after the highlighted line. Centering
    // its midpoint at a fixed percentage can clip multi-line registers.
    const top = pinned ? (size >= height ? 8 : (height - size) * bias) : height / 2 - size * offset;
    view.scrollTop = line.offsetTop - top;
    lastTop = view.scrollTop;
  }
  function center(target, at = 0.5) {
    pinned = true;
    line = target;
    bias = at;
    offset = 0.5;
    restore();
  }
  function remember() {
    if (!enabled() || !view.clientHeight) return;
    const rect = view.getBoundingClientRect();
    const middle = rect.top + rect.height / 2;
    const hit = document
      .elementFromPoint(rect.left + rect.width / 2, middle)
      ?.closest('.line,.evidence-line');
    if (!hit || !view.contains(hit)) return;
    pinned = false;
    line = hit;
    bias = 0.5;
    const bounds = hit.getBoundingClientRect();
    offset = (middle - bounds.top) / bounds.height;
    width = view.clientWidth;
    height = view.clientHeight;
    lastTop = view.scrollTop;
  }
  view.addEventListener(
    'scroll',
    () => {
      if (!enabled() || view.scrollTop === lastTop) return;
      if (!line?.isConnected || (width === view.clientWidth && height === view.clientHeight)) remember();
    },
    { passive: true }
  );
  new ResizeObserver(restore).observe(view);
  return { center, remember, restore };
}
