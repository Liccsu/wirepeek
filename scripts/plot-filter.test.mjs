import assert from 'node:assert/strict';
import test from 'node:test';
import { filterValues, normalizeFilter } from '../frontend/plot-filter.js';

const kinds = ['none', 'mean', 'weighted', 'median', 'trimmed', 'ema', 'kalman', 'cascade', 'butterworth', 'gaussian'];
const series = values => values.map((value, i) => ({ value, join:i > 0 }));
const run = (values, options) => filterValues(series(values), options);

test('filter settings use only the active numeric parameters', () => {
  assert.deepEqual(normalizeFilter(), { kind:'none' });
  assert.deepEqual(normalizeFilter({}), { kind:'none' });
  for (const kind of ['mean', 'weighted', 'median', 'trimmed']) {
    assert.deepEqual(normalizeFilter({ kind, alpha:NaN }), { kind, window:5 });
    assert.deepEqual(normalizeFilter({ kind, window:101 }), { kind, window:101 });
  }
  assert.deepEqual(normalizeFilter({ kind:'ema', window:0 }), { kind:'ema', alpha:0.2 });
  assert.deepEqual(normalizeFilter({ kind:'cascade', sigma:0 }), { kind:'cascade', alpha:0.2 });
  assert.deepEqual(normalizeFilter({ kind:'butterworth', alpha:0 }), { kind:'butterworth', cutoff:5 });
  assert.deepEqual(normalizeFilter({ kind:'gaussian', cutoff:0 }), { kind:'gaussian', sigma:3 });
  assert.deepEqual(normalizeFilter({ kind:'kalman', alpha:-1 }), { kind:'kalman', q:0.01, r:0.1 });
  assert.deepEqual(normalizeFilter({ kind:'kalman', q:1e-12, r:1e12 }), { kind:'kalman', q:1e-12, r:1e12 });
  const inactive = { get window() { throw Error('inactive'); }, get alpha() { throw Error('inactive'); } };
  assert.deepEqual(normalizeFilter(inactive), { kind:'none' });
  assert.deepEqual(run([1, 3, 8]), [1, 3, 8]);
  for (const kind of kinds) assert.deepEqual(filterValues([], {kind}), []);
});

test('reject malformed options and nonfinite observations instead of poisoning later samples', () => {
  for (const invalid of [null, [], false, 'mean', {kind:'bad'}, {kind:null}])
    assert.throws(() => normalizeFilter(invalid), /滤波/);
  for (const bad of ['5', NaN, Infinity, null, 0, -1, false]) {
    assert.throws(() => normalizeFilter({ kind:'mean', window:bad }), /窗口/);
    assert.throws(() => normalizeFilter({ kind:'ema', alpha:bad }), /平滑/);
    assert.throws(() => normalizeFilter({ kind:'cascade', alpha:bad }), /平滑/);
    assert.throws(() => normalizeFilter({ kind:'butterworth', cutoff:bad }), /截止/);
    assert.throws(() => normalizeFilter({ kind:'gaussian', sigma:bad }), /σ/);
    assert.throws(() => normalizeFilter({ kind:'kalman', q:bad }), /Q/);
    assert.throws(() => normalizeFilter({ kind:'kalman', r:bad }), /R/);
  }
  for (const window of [1, 2.1, 102]) assert.throws(() => normalizeFilter({kind:'median', window}), /窗口/);
  assert.throws(() => normalizeFilter({ kind:'trimmed', window:2 }), /窗口/);
  assert.throws(() => normalizeFilter({ kind:'ema', alpha:1.1 }), /平滑/);
  assert.throws(() => normalizeFilter({ kind:'cascade', alpha:1.1 }), /平滑/);
  for (const cutoff of [0.099, 49.901, 50])
    assert.throws(() => normalizeFilter({ kind:'butterworth', cutoff }), /截止/);
  for (const sigma of [0.49, 16.01])
    assert.throws(() => normalizeFilter({ kind:'gaussian', sigma }), /σ/);
  assert.throws(() => normalizeFilter({ kind:'kalman', q:1e-13 }), /Q/);
  assert.throws(() => normalizeFilter({ kind:'kalman', r:1e13 }), /R/);
  assert.throws(() => filterValues(null), /样本/);
  for (const value of [NaN, Infinity, -Infinity, '1', null])
    assert.throws(() => run([0, value], { kind:'mean' }), /样本/);
});

test('window filters warm up from available values and expire the oldest observation', () => {
  const values = [0, 0, 12, 12, 12];
  assert.deepEqual(run(values, { kind:'mean', window:3 }), [0, 0, 4, 8, 12]);
  assert.deepEqual(run(values, { kind:'weighted', window:3 }), [0, 0, 6, 10, 12]);
  assert.deepEqual(run([3, 6, 9], { kind:'weighted', window:2 }), [3, 5, 8]);
  assert.deepEqual(run(values, { kind:'median', window:3 }), [0, 0, 0, 12, 12]);
  assert.deepEqual(run([2, 8, 3, 6, 4], { kind:'median', window:4 }), [2, 5, 3, 4.5, 5]);
  // Trim exactly one copy of each extreme, even when the extremes repeat.
  assert.deepEqual(run([1, 9, 1, 4, 9, 8], { kind:'trimmed', window:5 }), [1, 5, 1, 2.5, 14/3, 7]);
});

test('EMA and scalar Kalman respond to steps without seeding from zero', () => {
  assert.deepEqual(run([8, 8, 0, 0], { kind:'ema', alpha:0.25 }), [8, 8, 6, 4.5]);
  assert.deepEqual(run([1e100, 1, -3], { kind:'ema', alpha:1 }), [1e100, 1, -3]);
  const kalman = run([1, 7, 7], { kind:'kalman', q:1, r:1 });
  assert.equal(kalman[0], 1);
  assert.equal(kalman[1], 5);
  assert.ok(Math.abs(kalman[2] - 6.25) < 1e-12);
});

test('two EMA stages reduce the initial temperature step and then accelerate', () => {
  const input = [...Array(38).fill(18), ...Array(70).fill(17.9)];
  const output = run(input, { kind:'cascade' });
  assert.deepEqual(output, run(run(input, {kind:'ema'}), {kind:'ema'}));
  assert.deepEqual(output.slice(37,42).map(n=>+n.toFixed(5)), [18,17.996,17.9896,17.98192,17.97373]);
  assert.ok(output.every((v,i)=>v>=17.9 && (!i || v<=output[i-1])));
  assert.deepEqual(run(input, { kind:'cascade', alpha:1 }), input);
});

test('second-order Butterworth has unity DC gain and a half-power cutoff relative to the sample rate', () => {
  for (const cutoff of [0.1,5,25,49.9]) {
    const options = {kind:'butterworth', cutoff};
    const flat = Array(400).fill(17.9);
    assert.deepEqual(run(flat, options), flat);
    // The tail spans full periods at all tested frequencies and excludes startup.
    const tone = Array.from({length:10000}, (_,i)=>Math.sin(2*Math.PI*cutoff*i/100));
    const tail = run(tone, options).slice(-2000);
    const power = tail.reduce((sum,y)=>sum+y*y,0)/tail.length;
    assert.ok(Math.abs(power-0.25)<1e-9, cutoff+'%: '+power);
  }
  const step = run([0, ...Array(200).fill(1)], {kind:'butterworth'});
  assert.ok(Math.abs(step[1]-0.02008336556421124)<1e-14);
  assert.ok(Math.max(...step)>1.043 && Math.max(...step)<1.046);
  assert.ok(Math.abs(step.at(-1)-1)<1e-12);
});

test('Gaussian FIR pads with the first reading and delays each symmetric impulse by ceil(3σ) samples', () => {
  for (const sigma of [0.5,1.1,3,16]) {
    const options = {kind:'gaussian', sigma};
    const radius = Math.ceil(3*sigma);
    const flat = Array(110).fill(-7);
    assert.deepEqual(run(flat, options), flat);
    const response = run([0,1,...Array(2*radius+1).fill(0)], options).slice(1);
    assert.equal(response.pop(),0);
    assert.deepEqual(response, response.slice().reverse());
    assert.equal(response.indexOf(Math.max(...response)),radius);
    assert.ok(Math.abs(response.reduce((a,b)=>a+b)-1)<1e-14);
    assert.ok(Math.abs(response[0]/response[radius]-Math.exp(-radius*radius/(2*sigma*sigma)))<1e-14);
    const step = run([18,...Array(2*radius+1).fill(17.9)], options);
    assert.ok(Math.abs(step[1]-(18-0.1*response[0]))<1e-13);
    assert.equal(step.at(-1),17.9);
  }
});

test('each segment is causal and independent, including after singletons and consecutive gaps', () => {
  const left = series([10, -2, 142, 0, 18]), right = series([6, 2, 5]);
  const points = Object.freeze([...left, ...series([111]), ...right].map(p => Object.freeze(p)));
  for (const kind of kinds) {
    const options = Object.freeze({ kind });
    const expected = [...filterValues(left, options), 111, ...filterValues(right, options)];
    assert.deepEqual(filterValues(points, options), expected, kind);
    for (let end = 1; end < points.length; end++)
      assert.deepEqual(filterValues(points.slice(0, end), options), expected.slice(0, end), kind);
  }
});

test('finite extremes never create infinite or NaN plot coordinates', () => {
  const max = Number.MAX_VALUE;
  for (const kind of kinds) {
    const values = [...Array(101).fill(max), -max, max, -max];
    const out = run(values, { kind, window:101, q:1e12, r:1e-12 });
    assert.ok(out.every(Number.isFinite), kind);
    assert.deepEqual(out.slice(0,101), values.slice(0,101), kind);
  }
  for (const kind of ['mean', 'weighted']) {
    const n = 100, total = kind === 'weighted' ? n * (n + 1) / 2 : n;
    const near = max / total * (1 - Number.EPSILON);
    const values = Array(n).fill(near);
    values[1] *= 1 - Number.EPSILON;
    assert.ok(run(values, { kind, window:n }).every(Number.isFinite), kind);
  }
  assert.deepEqual(run([-max, max], { kind:'ema', alpha:0.5 }), [-max, 0]);
  assert.deepEqual(run([-max, max], { kind:'median', window:2 }), [-max, 0]);
  assert.equal(run([1e16, 1, -1e16], { kind:'mean' }).at(-1), 1/3);
});
