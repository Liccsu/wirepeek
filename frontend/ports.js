// Compare full descriptors, never display labels or serial suffixes.
const signature = (p) => JSON.stringify([p.vid, p.pid, p.serial, p.interface, p.product]);
const identity = (p) => JSON.stringify([p.serial, p.interface]);

export function scanPorts(previous, current, selected) {
  const before = new Map(previous?.map((p) => [p.name, p]));
  const seen = new Set(), duplicates = new Set();
  const names = new Set(), repeatedNames = new Set();
  const serials = new Set(), shared = new Set(), unknown = new Set();
  for (const p of current) {
    if (names.has(p.name)) repeatedNames.add(p.name);
    names.add(p.name);
    if (serials.has(p.serial)) shared.add(p.serial);
    serials.add(p.serial);
    if (!p.interface) unknown.add(p.serial);
    const key = identity(p);
    if (seen.has(key)) duplicates.add(key);
    seen.add(key);
  }
  const ports = current.map((p) => ({
    ...p,
    inserted: previous !== null && !before.has(p.name),
    changed: before.has(p.name) && signature(before.get(p.name)) !== signature(p),
    uncertain: !!p.displayOnly || !p.serial || repeatedNames.has(p.name) || duplicates.has(identity(p)) ||
      (shared.has(p.serial) && unknown.has(p.serial)),
  }));
  ports.sort((a, b) => Number(b.inserted) - Number(a.inserted) ||
    a.name.localeCompare(b.name, undefined, { numeric: true }));
  const match = ports.find((p) => p.name === selected);
  // A saved custom path may never be enumerated. Leave it and manual input alone.
  const reset = match
    ? match.changed || match.inserted || (match.uncertain && before.get(selected)?.uncertain === false)
    : before.has(selected);
  return { ports, selected: reset ? '' : selected };
}

export function portLabel(p) {
  const product = Array.from(p.product || '');
  return [
    p.inserted ? '新插入' : p.changed ? '信息变化' : '',
    p.name,
    product.length > 40 ? product.slice(0, 40).join('') + '…' : p.product,
    p.vid && p.pid && `${p.vid}:${p.pid}`,
    p.serial && '序列号尾号 ' + Array.from(p.serial).slice(-4).join(''),
    p.interface && '接口 ' + p.interface,
    p.uncertain && '身份未确认',
  ].filter(Boolean).join(' · ');
}
