// Select by raw changes: even on a constant input an EMA can keep moving.
// Use the full-rate filter output at those indices. Keep each run's last
// real reading, including the current end of the live buffer.
export function changePoints(points, values) {
  const vertices = [], levels = [];
  for (const [i,p] of points.entries()) {
    if (p.join && points[i+1]?.join && p.value === points[i-1].value) continue;
    vertices.push(p);
    levels.push(values[i]);
  }
  return { points:vertices, values:levels };
}

// PCHIP in plot coordinates. The cubic Bezier handles are one third of
// the interval from each endpoint in x. Their y offsets are fractions of the
// segment's rise, so even a very steep slope stays inside the data range.
function handle(edge, adjacent, opposite) {
  const { width, slope } = edge;
  if (!slope) return 0;
  const other = adjacent || opposite;
  if (!other) return 1/3;
  const w = width / (width + other.width);
  if (adjacent) {
    // Weighted harmonic mean of the secants, zero at flats and extrema.
    if (Math.sign(slope) !== Math.sign(adjacent.slope)) return 0;
    return 1 / (2-w + (1+w)*(slope/adjacent.slope));
  }
  // Shape-limited one-sided derivative at the start or end of a run.
  const fraction = (1+w - w*opposite.slope/slope) / 3;
  return Math.max(0, Math.min(1, fraction));
}

export function tracePath(points, values, x, y, interpolation = 'linear') {
  if (interpolation !== 'monotone')
    return points.map((p,i)=>(p.join?'L':'M')+x(p.index)+' '+y(values[i])).join('');

  const pixels = points.map((p,i)=>({ x:x(p.index), y:y(values[i]) }));
  // Each edge ends at i. A gap moves the pen, whereas a repeated time
  // keeps the vertical line. Both isolate tangents on either side.
  const edges = pixels.map((p,i)=>{
    if (!i || !points[i].join) return null;
    const width = p.x - pixels[i-1].x;
    if (width <= 0 || !Number.isFinite(width)) return null;
    const rise = p.y - pixels[i-1].y;
    const slope = rise / width;
    return Number.isFinite(slope) ? {width, slope} : null;
  });
  return pixels.map((p,i)=>{
    const end = p.x+' '+p.y;
    if (!i || !points[i].join) return 'M'+end;
    const edge = edges[i];
    if (!edge) return 'L'+end;
    const start = pixels[i-1], dx = edge.width / 3;
    const y1 = between(start.y, p.y, handle(edge, edges[i-1], edges[i+1]));
    const y2 = between(p.y, start.y, handle(edge, edges[i+1], edges[i-1]));
    return 'C'+(start.x+dx)+' '+y1+' '+(p.x-dx)+' '+y2+' '+end;
  }).join('');
}

// Work from the nearer endpoint to avoid cancellation at a limited slope.
function between(a, b, fraction) {
  return fraction <= .5 ? a + (b-a)*fraction : b + (a-b)*(1-fraction);
}
