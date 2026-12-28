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
    case 'ema': {
      const { alpha = 0.2 } = options;
      if (!Number.isFinite(alpha) || alpha <= 0 || alpha > 1)
        throw new Error('平滑系数 α 应大于 0 且不超过 1');
      return { kind, alpha };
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

function windowValue(values, kind) {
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
  const divisor = weighted ? n * (n + 1) / 2 : n;
  const peak = Math.max(Math.abs(low), Math.abs(high));
  // Leave headroom for rounding in intermediate sums.
  const scale = peak >= Number.MAX_VALUE / (2 * divisor) ? peak : 1;
  let sum = 0, correction = 0;
  for (let i = 0; i < n; i++) {
    const term = values[i] / scale * (weighted ? i + 1 : 1);
    const next = sum + term;
    correction += Math.abs(sum) >= Math.abs(term) ? (sum - next) + term : (term - next) + sum;
    sum = next;
  }
  return Math.max(low, Math.min(high, ((sum + correction) / divisor) * scale));
}

export function filterValues(points, options) {
  const filter = normalizeFilter(options);
  if (!Array.isArray(points)) throw new Error('滤波样本应为数组');
  const result = [], history = [];
  let estimate, variance;
  for (const point of points) {
    if (!Number.isFinite(point?.value)) throw new Error('第 ' + (result.length + 1) + ' 个样本值应为有限数');
    const { value, join } = point;
    const reset = !join || !result.length;
    if (reset) {
      history.length = 0;
      estimate = value;
      variance = filter.r;
    }
    if (filter.window) {
      history.push(value);
      if (history.length > filter.window) history.shift();
      estimate = windowValue(history, filter.kind);
    } else if (filter.kind === 'none') {
      estimate = value;
    } else if (!reset) {
      if (filter.kind === 'ema') {
        estimate = blend(estimate, value, filter.alpha);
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
