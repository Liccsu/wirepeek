import assert from 'node:assert/strict';
import { test } from 'node:test';
import { filterValues } from '../frontend/plot-filter.js';
import { changePoints, tracePath } from '../frontend/plot-curve.js';

function trace(xs, ys, breaks = []) {
  const points = xs.map((_,index)=>({index,join:index > 0 && !breaks.includes(index)}));
  return tracePath(points,ys,i=>xs[i],v=>v,'monotone');
}

function commands(path) {
  return [...path.matchAll(/([MLC])([^MLC]+)/g)].map(([,op,args])=>{
    const numbers = args.split(' ').map(Number);
    assert.equal(numbers.length,op === 'C' ? 6 : 2);
    assert.ok(numbers.every(Number.isFinite),path);
    return [op,...numbers];
  });
}

function close(actual, expected) {
  assert.ok(Math.abs(actual-expected)<1e-10,actual+' != '+expected);
}

test('the default trace keeps original row indices and draws only the given readings', () => {
  const points = [3,5,8,15].map((index,i)=>Object.freeze({index,join:i===1||i===3,value:999}));
  const inputs = [Object.freeze(points),Object.freeze([20,21,23,24]),i=>i*5,v=>100-2*v];
  assert.equal(tracePath(...inputs),'M15 60L25 58M40 54L75 52');
  assert.equal(tracePath(...inputs,'linear'),tracePath(...inputs));
  assert.deepEqual(commands(tracePath(...inputs,'monotone')).map(c=>c.slice(-2)),
    [[15,60],[25,58],[40,54],[75,52]]);
  assert.equal(trace([],[]),'');
  assert.equal(trace([4],[18]),'M4 18');
  assert.equal(trace([4,10],[18,15]),'M4 18C6 17 8 16 10 15');
});

test('equal readings stay on the sampled path; trends span the entire plateau without extrapolation', () => {
  const values = [18,18,18,18,17.9];
  const points = values.map((value,i)=>Object.freeze({value,index:i+1,join:i>0}));
  const x = i=>i, y = v=>v;
  const path = ({points,values})=>tracePath(points,values,x,y);
  assert.equal(path({points,values}),'M1 18L2 18L3 18L4 18L5 17.9');
  assert.equal(path(changePoints(points.slice(0,4),values.slice(0,4))),'M1 18L4 18');
  assert.equal(path(changePoints(points,values)),'M1 18L5 17.9');
  assert.equal(path(changePoints([],[])),'');
});

test('changes preserve the real ends of gaps, singletons, reversals and unit changes', () => {
  const values = [3,3,3,3,3,4,3,3,3,3,3,3];
  const points = values.map((value,i)=>({value,index:i*2,join:![0,3,9,10].includes(i)}));
  const trend = changePoints(points,values);
  for (const mode of ['linear','monotone']) {
    const parts = commands(tracePath(trend.points,trend.values,i=>i,v=>v,mode));
    assert.deepEqual(parts.map(c=>c.slice(-2)),[[0,3],[4,3],[6,3],[10,4],[12,3],[16,3],[18,3],[20,3],[22,3]]);
    assert.deepEqual(parts.filter(c=>c[0]==='M').map(c=>c[1]),[0,6,18,20]);
  }
});

test('399 samples use raw change positions and full-rate filter output for every trend', () => {
  const points = Object.freeze(Array.from({length:399},(_,i)=>Object.freeze({
    value:18-Math.floor(i/65)/10, index:i, join:i>0,
  })));
  const selected = [0,65,130,195,260,325,390,398];
  for (const kind of ['none','mean','trimmed','weighted','median','ema','kalman','cascade','butterworth','gaussian']) {
    const values = Object.freeze(filterValues(points,{kind}));
    const trend = changePoints(points,values);
    assert.deepEqual(trend.points.map(p=>p.index),selected,kind);
    assert.deepEqual(trend.values,selected.map(i=>values[i]),kind);
  }
});

test('PCHIP matches the unequal-interval derivatives at both ends and the shared sample', () => {
  const [start,a,b] = commands(trace([0,1,4],[0,2,5]));
  assert.deepEqual(start,['M',0,0]);
  assert.equal(a[0],'C');
  assert.equal(b[0],'C');
  // Widths 1 and 3, secants 2 and 1. End slopes are 9/4 and 1/4;
  // the common slope at x=1 is 12 / (7/2 + 5/1).
  close(a[1],1/3);
  close(a[3],2/3);
  close(a[2]/a[1],9/4);
  close((2-a[4])/(1-a[3]),24/17);
  close((b[2]-2)/(b[1]-1),24/17);
  close((5-b[4])/(4-b[3]),1/4);
});

test('plateaus and reversals are horizontal at the join and the curve never overshoots a sample', () => {
  const xs = [0,1,1.1,2,7,100,101,109,111,112,117];
  const ys = [18,18,17.98,17.964,17.9512,17.9,17.9,18.3,18.2,18.11,18];
  const parts = commands(trace(xs,ys));
  assert.equal(parts.length,ys.length);
  for (let i=1;i<parts.length;i++) {
    const [op,x1,y1,x2,y2,x,y] = parts[i];
    assert.deepEqual([op,x,y],['C',xs[i],ys[i]]);
    assert.ok(xs[i-1]<x1 && x1<x2 && x2<x);
    if (i>1) close((y1-ys[i-1])/(x1-xs[i-1]),(ys[i-1]-parts[i-1][4])/(xs[i-1]-parts[i-1][3]));
    if (ys[i-1]===y) assert.deepEqual([y1,y2],[y,y]);
    if (i===7) assert.deepEqual([y1,y2],[17.9,18.3]);
    let last = ys[i-1];
    for (let j=1;j<=100;j++) {
      const t = j/100, u = 1-t;
      const v = u**3*ys[i-1]+3*u*u*t*y1+3*u*t*t*y2+t**3*y;
      assert.ok(v>=Math.min(ys[i-1],y)-1e-12 && v<=Math.max(ys[i-1],y)+1e-12);
      assert.ok((v-last)*Math.sign(y-ys[i-1])>=-1e-12);
      last = v;
    }
  }
});

test('gaps, duplicate and backwards times preserve both endpoints and isolate adjacent tangents', () => {
  const a = trace([0,1,2],[2,3,7]);
  for (const [start,op] of [[3,'M'],[2,'L'],[1,'L']]) {
    const xs = [start,4,5], ys = [-100,-98,-93];
    const b = trace(xs,ys);
    assert.equal(trace([0,1,2,...xs],[2,3,7,...ys],op==='M'?[3]:[]),a+op+b.slice(1));
  }
  assert.equal(trace([0,0,0,1],[20,20,21,25],[3]),'M0 20L0 20L0 21M1 25');
});

test('unrepresentable secants fall back locally without NaN, Infinity or dropped samples', () => {
  const limited = commands(trace([0,1,2],[1,1e-100,10]));
  assert.equal(limited[1][2],1e-100);
  const xs = [0,Number.MIN_VALUE,1,1+Number.EPSILON,3,4,5];
  const ys = [1,2,3,2,Number.MAX_VALUE,-Number.MAX_VALUE,0];
  const parts = commands(trace(xs,ys));
  assert.deepEqual(parts.map(c=>c.slice(-2)),xs.map((x,i)=>[x,ys[i]]));
  assert.equal(parts[1][0],'L');
  assert.equal(parts[2][0],'C');
  assert.equal(parts[5][0],'L');
});
