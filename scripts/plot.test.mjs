import assert from 'node:assert/strict';
import test from 'node:test';
import { fields, plotSeries, numeric } from '../frontend/plot-data.js';

test('parse complete finite fields with recognized units, rejecting partial values and duplicate keys', () => {
  const values = fields('t=7 temp: -1.5e2; a.b = +.3, v=9V bad=9Vjunk n=0x7 nan=NaN a=1 a=2 b=bad b=4');
  assert.deepEqual([...values], [['t',7],['temp',-150],['a.b',0.3],['v',9]]);
  for (const s of ['1e999', '1e-999','Infinity','1.1e', '1_000','0xff','','9007199254740993'])
    assert.equal(numeric(s), null, s);
  assert.equal(numeric('-0.0'),-0);
  assert.equal(fields('x=1 '.repeat(1024)).size,0);
});

test('bounded plots never draw across a gap, session, partial fragment, clock jump or missing value', () => {
  const lines = Array.from({length:406},(_,i)=>({id:i+1,text:'v='+i}));
  lines[8].gap=6;
  lines[10].session='new device';
  lines[12].continued=true;
  lines[15].text='v=NaN';
  lines[15].trigger=5;
  lines[18].id=500;
  const stamps = lines.map(()=> '2026-12-19T13:14:00.000000001Z');
  const s = plotSeries(lines,stamps,'v',30);
  assert.equal(s.count,400);
  assert.equal(s.points[0].id,7);
  assert.equal(s.points[0].time,stamps[6]);
  assert.deepEqual(s.points.slice(0,12).map(p=>[p.id,p.join]),
    [[7,false],[8,true],[9,false],[10,true],[11,false],[12,true],[15,false],[17,false],[18,true],[500,false],[20,false],[21,true]]);
  assert.deepEqual(s.faults,[9]);
  assert.equal(s.min,6);
  assert.equal(s.max,405);
  assert.equal(s.points.at(-1).value,405);
  assert.equal(plotSeries(lines,stamps,'v',30,true).points.some(p=>p.join),false);
});

test('constant and unknown-time samples stay local and axes include the threshold',()=>{
  const lines = [{id:1,text:'x=4',time:'legacy'},{id:2,text:'x=4'}];
  const s = plotSeries(lines,[],'x',-5);
  assert.deepEqual([s.min,s.max],[-5,4]);
  assert.equal(s.points[0].time,'');
  assert.equal(s.points[0].value,4);
  assert.equal(plotSeries(lines,['0001-01-01T00:00:00Z'],'x',null).points[0].time,'');
  assert.equal(plotSeries(lines,[],'y',null).points.length,0);
});

test('a missing value cannot hide the next field or a duplicate', () => {
  assert.equal(fields('temp=1 other= temp=99').has('temp'),false);
  assert.equal(fields('other= temp=99').get('temp'),99);
  assert.equal(fields('other=  temp : 99').get('temp'),99);
  assert.equal(fields('temp=  temp:3').has('temp'),false);
});

test('only select one complete, unique numeric field from the original row',async()=>{
  const { selectedField }=await import('../frontend/plot-data.js');
  assert.equal(selectedField('a=7 temp=-2.3 rpm=4',' temp=-2.3 '),'temp');
  assert.equal(selectedField('a=7 temp=-2.3','temp'),'temp');
  for (const [line,s] of [['atemp=1','temp'],['temp=11','temp=1'],['temp=1 temp=2','temp'],['temp=1 a=2','temp=1 a=2'],['temp=1','1'],['temp=1','temp=4'],['t=4','x'.repeat(160)]])
    assert.equal(selectedField(line,s),'');
});

test('a selected substring must be the actual assignment, including UTF-16 offsets',async()=>{
  const {selectedField}=await import('../frontend/plot-data.js');
  assert.equal(selectedField('atemp=1 temp=2','temp',1),'');
  assert.equal(selectedField('📈 temp=3','temp',3),'temp');
  assert.equal(selectedField('📈 temp=3','temp',2),'');
});

test('a visible non-adjacent split does not hide a subsequent complete field',()=>{
  const lines=[{id:1,continued:true,text:'temp=1'},{id:3,text:'temp=3'}];
  assert.deepEqual(plotSeries(lines,[],'temp',null).points.map(p=>p.id),[3]);
});

test('automatic units preserve every reading, while an explicit suffix filters strictly',async()=>{
  const {selectedMeasurement}=await import('../frontend/plot-data.js');
  const lines=['T=28.5°C','T=28.6°C','T=70°F','T=27','T=-1e1°C','T=20°C T=7'].map((text,i)=>({id:i+1,text}));
  const s=plotSeries(lines,[],'T',null,false,'°C');
  assert.deepEqual(s.points.map(p=>[p.value,p.join]),[[28.5,false],[28.6,true],[-10,false]]);
  const auto = plotSeries(lines, [], 'T', null);
  assert.deepEqual(auto.points.map(p => [p.value, p.unit, p.join]), [
    [28.5, '°C', false], [28.6, '°C', true], [70, '°F', false], [27, '', false], [-10, '°C', false],
  ]);
  assert.deepEqual([auto.min, auto.max], [-10, 70]);
  assert.equal(fields('u=300mV','V').has('u'),false);
  assert.equal(fields('u=300mV','mV').get('u'),300);
  assert.equal(fields('u=23','3').has('u'),false);
  assert.deepEqual(selectedMeasurement('T=-1e1°C','T=-1e1°C',0),{field:'T',unit:'°C'});
  assert.deepEqual(selectedMeasurement('u=100mV','u',0),{field:'u',unit:'mV'});
  assert.equal(selectedMeasurement('u=10mV u=3V','u',0),null);
  assert.equal(selectedMeasurement('u=0xFF','u',0),null);
  assert.equal(selectedMeasurement('u=1e','u',0),null);
});

test('host time lookup uses the displayed second or millisecond, without timezone conversion or rounding', async () => {
  const { timeMatches } = await import('../frontend/plot-data.js');
  const clocks = ['', '01:02:03.123', '2026-12-19T01:02:03.123999999+08:00',
    '2026-12-18T01:02:03Z', '2026-12-18T01:02:03.12Z', '01:02:04.123',
    '0001-01-01T00:00:00Z', 'garbage 01:02:03.123', '2026-12-19T01:02:03.999999999Z'];
  assert.deepEqual(timeMatches(clocks,'01:02:03.123'),[1,2]);
  assert.deepEqual(timeMatches(clocks,'01:02:03'),[1,2,3,4,8]);
  assert.deepEqual(timeMatches(clocks,'01:02:03.000'),[3]);
  assert.deepEqual(timeMatches(clocks,'01:02:03.120'),[4]);
  assert.deepEqual(timeMatches(clocks,'00:00:00'),[]);
  for (const invalid of ['','24:00:00','12:60:00','12:00:60','1:02:03','01:02:03.12','01:02:03.1234','01:02:03.123Z','01:02:03Z'])
    assert.equal(timeMatches(clocks,invalid),null);
});


test('time entry preserves excess precision for validation instead of truncating to milliseconds', async () => {
  const { readFile } = await import('node:fs/promises');
  const html = await readFile(new URL('../frontend/index.html', import.meta.url),'utf8');
  const input = html.match(/<input [^>]*id="plotTime"[^>]*>/)?.[0];
  assert.ok(input);
  const max = Number(input.match(/maxlength="(\d+)"/)?.[1] ?? Infinity);
  assert.ok(max > '13:05:01.123'.length);
});

test('temperature candidates accept plain decimals and common suffixes without parsing arbitrary prefixes', () => {
  for (const suffix of ['', 'C', '℃', '°C', 'F', '°F', '℉', 'K']) {
    const text = 'temp=-2.5e+1' + suffix + ', v=3.3V humidity=65%';
    assert.deepEqual([...fields(text)], [['temp', -25], ['v', 3.3], ['humidity', 65]]);
    assert.equal(fields(text, suffix).get('temp'), -25);
  }
  for (const raw of ['1e', '1e°C', '0xFF', '23.5°CC', '2.4.6C', '24garbage', 'NaN℃', '1e999C', '1e-999°C']) {
    assert.equal(fields('temp=' + raw).has('temp'), false, raw);
  }
  assert.equal(fields('temp=12℃ temp=2').has('temp'), false);
  assert.equal(fields('temp=12℃ temp=2', '℃').has('temp'), false);
  assert.equal(fields('temp=12 °C', '°C').has('temp'), false);
  assert.equal(fields('temp=12C', '°C').has('temp'), false);
  assert.equal(numeric('15°C'), null);
});

test('automatic unit handling does not draw a segment between mV and V', () => {
  const lines = ['v=200mV', 'v=.2V', 'v=.3V'].map((text, i) => ({ text, id:i+1 }));
  const { points } = plotSeries(lines, [], 'v', null);
  assert.deepEqual(points.map(p => [p.value,p.unit,p.join]), [[200,'mV',false],[.2,'V',false],[.3,'V',true]]);
});

test('temperature readings separated by blank and unrelated rows retain the original coordinates', () => {
  const rows = Array.from({length:400}, (_,i) => ({
    id:1673+i, text:!i ? '' : i%2 ? (i%4===1 ? 'temp2=33°C' : '') :
      'temp1=' + [22.6,23.9,25.2,26.3,27.2,27.8,28.3][Math.floor((i/2+8)/32)] + '°C',
  }));
  rows[27].trigger = 1;
  const s = plotSeries(rows, [], 'temp1', null);
  assert.equal(s.points.length,199);
  assert.equal(s.points.filter(p=>p.join).length,198);
  assert.deepEqual([s.min,s.max,s.points.at(-1).index,s.points.at(-1).id],[22.6,28.3,398,2071]);
  assert.deepEqual(s.faults,[27]);
});

test('intervening invalid samples and stream boundaries break only the affected segment', () => {
  const sample = {text:'temp1=30°C'};
  for (const bad of [
    {gap:7}, {session:'new link'}, {clockBreak:true}, {id:15}, {continued:true}, {fragment:true},
    {text:'temp1=NaN'}, {text:'temp1= '}, {text:'temp1=25°C temp1=26°C'}, {text:'temp1=33°F'},
  ]) {
    const rows = [sample, bad, {}, sample, sample].map((entry,i)=>({id:i+1,text:'other=0',...entry}));
    const s = plotSeries(rows, [], 'temp1', null, false, '°C');
    assert.deepEqual(s.points.map(p=>p.join),[false,false,true],JSON.stringify(bad));
  }
  const rows = [sample,{text:''},sample,sample].map((e,i)=>({id:i+1,...e}));
  const time = '15:04:01.100';
  assert.deepEqual(plotSeries(rows,[time,'',time,time],'temp1',null).points.map(p=>p.join),[false,false,true]);
  assert.deepEqual(plotSeries(rows,[],'temp1',null,true).points.map(p=>p.join),[false,false,false]);
});
