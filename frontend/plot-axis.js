// All coordinates are local to this bounded view. Never substitute a device
// clock or the current time when host timestamps are unavailable.
const day = 86400000;
const stamp = /^(?:(\d{4}-\d\d-\d\d)T)?([01]\d|2[0-3]):([0-5]\d):([0-5]\d)(?:\.(\d{1,9}))?(Z|[+-]\d\d:\d\d)?$/;

export function receiveAxis(lines, clocks, regression = false) {
  if (regression) return { regression:true };
  const times = [];
  let offset = 0, calendar, zone, incomplete = false;
  for (const [i,row] of lines.entries()) {
    const raw = clocks[i] || '';
    const m = stamp.exec(raw);
    if (!m || raw.startsWith('0001-01-01T')) {
      incomplete = true;
      continue;
    }
    const [,date,h,min,s,frac = '',tz] = m;
    const sameClock = !!date === calendar && tz === zone;
    if (i && !sameClock) incomplete = true;
    calendar = !!date;
    zone = tz;
    // Keep the source's wall time on the labels. A frozen lane has dates
    // and a fixed offset, while live terminal rows contain only HH:mm:ss.SSS.
    if (date) {
      offset = Date.parse(date + 'T00:00:00Z');
      if (!Number.isFinite(offset)) return {};
    }
    let t = offset + (+h * 3600 + +min * 60 + +s) * 1000 + Number(frac.slice(0,3).padEnd(3,'0'));
    if (sameClock && times[i-1] !== undefined) {
      // Only carry whole days verified by the receiver's measured
      // interval. A wall-clock correction must not look like midnight.
      if (!date && row.hasDelta && row.id === lines[i-1].id+1) {
        const missing = (row.deltaMs ?? 0) - (t - times[i-1]);
        const shift = Math.round(missing/day)*day;
        if (shift > 0 && Math.abs(shift-missing) <= 1) {
          offset += shift;
          t += shift;
        }
      }
      if (t < times[i-1]) {
        // A filtered page may have dropped the row immediately before
        // midnight. Its successor's delta is relative to that missing row.
        if (!date && (row.id !== lines[i-1].id+1 || row.session || row.gap)) incomplete = true;
        else return { regression:true };
      }
    }
    times[i] = t;
  }
  if (incomplete) return {};
  if (times.length < 2 || times[0] === times.at(-1)) return { sameTime:!!times.length };
  return { times, relativeDays:!calendar && times.at(-1)-times[0] >= day };
}

// A single USB read can contain several measurements. Even equal values can
// diverge once filtered. Don't assign fictitious timestamps to separate them.
export function coincidentSamples(points, times) {
  return points.some((p,i)=>p.join && times[p.index] === times[points[i-1].index]);
}

function nice(approx) {
  const power = 10 ** Math.floor(Math.log10(approx));
  return [1,2,2.5,5,10].map(n=>n*power).find(step=>step>=approx) || approx;
}

export function valueAxis(min, max) {
  if (min === max) {
    const pad = Math.abs(min)*0.05 || 1;
    min -= pad;
    max += pad;
  }
  const step = nice((max-min)/6);
  const lower = Math.floor(min/step), upper = Math.ceil(max/step);
  // For readings only a few ULPs apart, decimal ticks may be indistinguishable.
  if (!Number.isSafeInteger(lower) || !Number.isSafeInteger(upper) || upper <= lower)
    return { min, max, ticks:[min,max].map(value=>({value,label:String(value)})) };
  const ticks = [];
  for (let i = lower; i <= upper; i++) {
    const value = i*step;
    const label = String(Number(value.toPrecision(12)));
    ticks.push({value,label});
  }
  if (new Set(ticks.map(t=>t.label)).size !== ticks.length)
    for (const t of ticks) t.label = String(t.value);
  return { min:ticks[0].value, max:ticks.at(-1).value, ticks };
}

const intervals = [
  1,2,5,10,20,50,100,200,250,500,1000,2000,5000,10000,15000,30000,
  60000,120000,300000,600000,900000,1800000,3600000,7200000,10800000,21600000,43200000,day,
];

function timeLabel(t, step, span, relativeDays) {
  const iso = new Date(t).toISOString();
  if (span >= day) {
    const date = relativeDays ? '+' + Math.floor(t/day) + '天' : iso.slice(0,10);
    return date + (step < day ? ' ' + iso.slice(11,16) : '');
  }
  return iso.slice(11,step < 1000 ? 23 : 19);
}

export function horizontalAxis(lines, times, width, relativeDays = false) {
  const count = lines.length;
  if (!times) {
    // Filtered pages need the actual line numbers, not generated row IDs.
    const longest = Math.max(...lines.map(l=>String(l.id).length));
    const n = Math.min(count-1, Math.max(1,Math.floor(width/Math.max(65, longest*8+18))));
    const ticks = Array.from({length:n+1}, (_,i)=>{
      const index = n ? Math.round((count-1)*i/n) : 0;
      return { fraction:count===1 ? .5 : index/(count-1), label:String(lines[index].id) };
    });
    return { ticks, fraction:i=>count===1 ? .5 : i/(count-1) };
  }
  const from = times[0], span = times.at(-1)-from;
  const spacing = span >= day ? 154 : span < 5000 ? 110 : 86;
  // The final label may be shifted left to stay inside the SVG.
  const desired = span / Math.max(2,Math.floor((width-44)/spacing));
  const step = intervals.find(t=>t>=desired) || Math.ceil(desired/day)*day;
  const ticks = [];
  for (let t=Math.ceil(from/step)*step; t<=times.at(-1); t+=step)
    ticks.push({fraction:(t-from)/span,label:timeLabel(t,step,span,relativeDays)});
  if (ticks.length < 2) {
    ticks.length = 0;
    for (const fraction of [0,1])
      ticks.push({fraction,label:timeLabel(from+fraction*span,1,span,relativeDays)});
  }
  return { ticks, fraction:i=>(times[i]-from)/span };
}
