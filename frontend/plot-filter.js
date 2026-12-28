// Keep the profile independent of inactive controls and their draft values.
export function normalizeFilter(options = {}) {
  if (!options || typeof options !== 'object' || Array.isArray(options))
    throw new Error('滤波设置应为对象');
  const { kind = 'none' } = options;
  switch (kind) {
    case 'none':
      return { kind };
    case 'mean':
    case 'weighted':
    case 'median':
    case 'trimmed': {
      const { window = 5 } = options;
      const min = kind === 'trimmed' ? 3 : 2;
      if (!Number.isInteger(window) || window < min || window > 101)
        throw new Error('滤波窗口应为 ' + min + ' 至 101 之间的整数');
      return { kind, window };
    }
    case 'cascade':
    case 'ema': {
      const { alpha = 0.2 } = options;
      if (!Number.isFinite(alpha) || alpha <= 0 || alpha > 1)
        throw new Error('平滑系数 α 应大于 0 且不超过 1');
      return { kind, alpha };
    }
    case 'butterworth': {
      const { cutoff = 5 } = options;
      if (!Number.isFinite(cutoff) || cutoff < 0.1 || cutoff > 49.9)
        throw new Error('截止频率应为采样率的 0.1% 至 49.9%');
      return { kind, cutoff };
    }
    case 'gaussian': {
      const { sigma = 3 } = options;
      if (!Number.isFinite(sigma) || sigma < 0.5 || sigma > 16)
        throw new Error('高斯标准差 σ 应为 0.5 至 16 个样本点');
      return { kind, sigma };
    }
    case 'kalman': {
      const { q = 0.01, r = 0.1 } = options;
      for (const [name, value] of [['过程噪声方差 Q', q], ['测量噪声方差 R', r]]) {
        if (!Number.isFinite(value) || value < 1e-12 || value > 1e12)
          throw new Error(name + ' 应在 1e-12 到 1e12 之间');
      }
      return { kind, q, r };
    }
    default:
      throw new Error('请选择支持的滤波方式');
  }
}

// Opposite-sign values can overflow on subtraction.
function blend(a, b, gain) {
  if (gain === 1) return b;
  if ((a < 0) !== (b < 0)) return a * (1 - gain) + b * gain;
  return a + (b - a) * gain;
}

function gaussianKernel(sigma) {
  // A symmetric FIR applied to past samples only delays the peak by radius.
  const radius = Math.ceil(3*sigma);
  const weights = Array.from({length:2*radius+1}, (_,i)=>Math.exp(-0.5*((i-radius)/sigma)**2));
  return { weights, sum:weights.reduce((a,b)=>a+b) };
}

function windowValue(values, kind, kernel) {
  if (kind === 'median' || kind === 'trimmed') {
    // Leave history in arrival order for the next eviction.
    values = values.slice().sort((a, b) => a - b);
    if (kind === 'median') {
      const mid = Math.floor(values.length / 2);
      return values.length % 2 ? values[mid] : blend(values[mid - 1], values[mid], 0.5);
    }
    if (values.length >= 3) values = values.slice(1, -1);
  }

  // A compensated sum keeps small terms when readings cancel. Scale only
  // when accumulating the weighted sum could exceed the finite range.
  const low = Math.min(...values), high = Math.max(...values);
  if (low === high) return low;
  const n = values.length, weighted = kind === 'weighted';
  const divisor = kernel ? kernel.sum : weighted ? n * (n + 1) / 2 : n;
  const peak = Math.max(Math.abs(low), Math.abs(high));
  // Leave headroom for rounding in intermediate sums.
  const scale = peak >= Number.MAX_VALUE / (2 * divisor) ? peak : 1;
  let sum = 0, correction = 0;
  for (let i = 0; i < n; i++) {
    const weight = kernel ? kernel.weights[i] : weighted ? i + 1 : 1;
    const term = values[i] / scale * weight;
    const next = sum + term;
    correction += Math.abs(sum) >= Math.abs(term) ? (sum - next) + term : (term - next) + sum;
    sum = next;
  }
  return Math.max(low, Math.min(high, ((sum + correction) / divisor) * scale));
}

// Bilinear transform of 1/(s² + √2 s + 1), prewarped at cutoff % of fs.
// Compute differences relative to the previous output for exact DC response.
function butterworth(cutoff) {
  const k = Math.tan(Math.PI * cutoff / 100);
  const norm = 1 + Math.SQRT2*k + k*k;
  const b = k*k / norm, a2 = (1 - Math.SQRT2*k + k*k) / norm;
  let x1, x2, y1, y2, scale;
  return (value, reset) => {
    if (reset) {
      scale = 1;
      x1 = x2 = y1 = y2 = value;
      return value;
    }
    // Retain headroom for the taps even when a step exceeds the finite
    // output range. Scale the state too, without clipping actual overshoot.
    if (scale === 1 && Math.max(Math.abs(value), Math.abs(x1)) > Number.MAX_VALUE / 32) {
      scale = 32;
      x1 /= scale;
      x2 /= scale;
      y1 /= scale;
      y2 /= scale;
    }
    const x = value / scale;
    const y = y1 + b * ((x-y1) + 2*(x1-y1) + (x2-y1)) + a2*(y1-y2);
    x2 = x1;
    x1 = x;
    y2 = y1;
    y1 = y;
    return Math.max(-Number.MAX_VALUE, Math.min(Number.MAX_VALUE, y*scale));
  };
}

export function filterValues(points, options) {
  const filter = normalizeFilter(options);
  if (!Array.isArray(points)) throw new Error('滤波样本应为数组');
  const result = [], history = [];
  const lowpass = filter.kind === 'butterworth' ? butterworth(filter.cutoff) : null;
  const kernel = filter.kind === 'gaussian' ? gaussianKernel(filter.sigma) : null;
  const size = kernel ? kernel.weights.length : filter.window;
  let estimate, firstStage, variance;
  for (const point of points) {
    if (!Number.isFinite(point?.value)) throw new Error('第 ' + (result.length + 1) + ' 个样本值应为有限数');
    const { value, join } = point;
    const reset = !join || !result.length;
    if (reset) {
      history.length = 0;
      estimate = firstStage = value;
      variance = filter.r;
    }
    if (size) {
      if (reset && kernel) {
        history.length = size - 1;
        history.fill(value);
      }
      history.push(value);
      if (history.length > size) history.shift();
      estimate = windowValue(history, filter.kind, kernel);
    } else if (lowpass) {
      estimate = lowpass(value, reset);
    } else if (filter.kind === 'none') {
      estimate = value;
    } else if (!reset) {
      if (filter.kind === 'ema') {
        estimate = blend(estimate, value, filter.alpha);
      } else if (filter.kind === 'cascade') {
        firstStage = blend(firstStage, value, filter.alpha);
        estimate = blend(estimate, firstStage, filter.alpha);
      } else {
        // Scalar random walk, initialized from the segment's first reading.
        // K * R is equivalent to (1 - K) * P_pred even when K rounds to 1.
        const predicted = variance + filter.q;
        const gain = predicted / (predicted + filter.r);
        estimate = blend(estimate, value, gain);
        variance = gain * filter.r;
      }
    }
    result.push(estimate);
  }
  return result;
}
