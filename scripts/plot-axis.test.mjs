import { test } from 'node:test';
import assert from 'node:assert/strict';
import { horizontalAxis, receiveAxis, valueAxis } from '../frontend/plot-axis.js';

const rows = [{id:10},{id:12},{id:17}];

test('time ticks and cursor coordinates use elapsed host time and preserve equal timestamps', () => {
  const { times } = receiveAxis(rows, ['15:05:18.544','15:05:19.044','15:05:20.544']);
  const axis = horizontalAxis(rows, times, 830);
  assert.deepEqual(rows.map((_,i)=>axis.fraction(i)), [0,.25,1]);
  assert.ok(axis.ticks.some(t=>t.label==='15:05:19.000'));
  assert.ok(axis.ticks.every(t=>t.fraction>=0 && t.fraction<=1));
  assert.equal(horizontalAxis(rows, [0,0,2000], 330).fraction(1),0);
});

test('frozen clock labels retain the recorded time zone and live midnight needs a measured interval', () => {
  const pair = [{id:1}, {id:2,hasDelta:true,deltaMs:200}];
  const across = ['23:59:59.900','00:00:00.100'];
  const live = receiveAxis(pair, across).times;
  assert.equal(live[1]-live[0],200);
  assert.equal(receiveAxis([{id:1},{id:2}],across).regression,true);
  assert.deepEqual(receiveAxis([{id:1},{id:3,hasDelta:true,deltaMs:25}],across),{});
  assert.equal(receiveAxis(pair,['15:05:19','15:05:18']).regression,true);
  assert.equal(receiveAxis(pair,across,true).regression,true);
  assert.equal(receiveAxis([{id:1},{id:2},{id:3}],['','12:00:00','11:59:59']).regression,true);
  const multi = receiveAxis([{id:1},{id:2,hasDelta:true,deltaMs:86400025}], ['10:00:00','10:00:00.025']);
  assert.equal(multi.times[1]-multi.times[0],86400025);
  const long = horizontalAxis(pair,multi.times,780,multi.relativeDays);
  assert.ok(long.ticks.some(t=>t.label.startsWith('+1天')));
  assert.ok(long.ticks.every(t=>!t.label.includes('1970')));
  const { times } = receiveAxis(pair,['2026-12-23T23:59:59.900+08:00','2026-12-24T00:00:00.100999+08:00']);
  assert.equal(times[1]-times[0],200);
  assert.deepEqual(horizontalAxis(pair,times,600).ticks,horizontalAxis(pair,live,600).ticks);
  assert.ok(horizontalAxis(pair,times,600).ticks.some(t=>t.label==='00:00:00.000'));
});

test('missing, mixed and identical host clocks fall back to real line numbers', () => {
  for (const clocks of [[],['01:02:03','','01:02:04'],['00:00:00','00:00:00','00:00:00'],
    ['0001-01-01T00:00:00Z','2026-12-20T00:00:01Z','2026-12-20T00:00:02Z'],
    ['01:02:03','01:02:04','2026-12-20T01:02:05Z']]) {
    const { times } = receiveAxis(rows,clocks);
    assert.equal(times,undefined);
    assert.deepEqual(horizontalAxis(rows,times,560).ticks.map(t=>t.label),['10','12','17']);
  }
  assert.equal(horizontalAxis(rows.slice(0,1),undefined,512).fraction(0),.5);
});

test('vertical ticks bound the data and stay readable on constants, negative and small values', () => {
  for (const [a,b] of [[20.3,28],[22.6,28.3],[-2,3.22],[-31,-31],[0,0],[1e-7,2.3e-7],[1,1+Number.EPSILON]]) {
    const { min,max,ticks } = valueAxis(a,b);
    assert.ok(min<=a && max>=b && min<max);
    assert.ok(ticks.length>=2 && ticks.length<=9);
    assert.equal(new Set(ticks.map(t=>t.label)).size,ticks.length);
    assert.ok(ticks.every((t,i)=>Number.isFinite(t.value) && (!i || t.value>ticks[i-1].value)));
  }
});
