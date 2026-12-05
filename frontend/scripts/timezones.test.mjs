import { test } from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import vm from 'node:vm';
import { timezoneOptions, timezoneLabel, timezoneOffset } from '../src/lib/timezone-catalog.js';
const date = s => new Date(s + 'T12:00:00Z');
for (const [zone, day, expected] of [
  ['America/Phoenix','2027-01-15','UTC-07:00'], ['America/Phoenix','2027-07-15','UTC-07:00'],
  ['America/Denver','2027-01-15','UTC-07:00'], ['America/Denver','2027-07-15','UTC-06:00'],
  ['America/New_York','2027-03-20','UTC-04:00'], ['Europe/London','2027-03-20','UTC+00:00'],
  ['America/New_York','2027-10-31','UTC-04:00'], ['Europe/London','2027-10-31','UTC+00:00'],
  ['Europe/London','2027-07-15','UTC+01:00'], ['Australia/Sydney','2027-01-15','UTC+11:00'],
  ['Australia/Sydney','2027-07-15','UTC+10:00'], ['Pacific/Auckland','2027-01-15','UTC+13:00'],
  ['Asia/Kolkata','2027-07-15','UTC+05:30'], ['Asia/Kathmandu','2027-07-15','UTC+05:45'],
  ['Australia/Adelaide','2027-01-15','UTC+10:30']
]) test(`${zone} on ${day}`, () => assert.equal(timezoneOffset(zone,date(day)).label,expected));

test('London uses GMT in winter and BST in summer; US labels also change', () => {
  assert.match(timezoneLabel('Europe/London',date('2027-01-15')), /GMT, UTC\+00:00/);
  assert.match(timezoneLabel('Europe/London',date('2027-07-15')), /BST, UTC\+01:00/);
  assert.match(timezoneLabel('America/New_York',date('2027-07-15')), /EDT/);
});
test('common list is compact, global, grouped and numerically ordered by offset', () => {
  const options = timezoneOptions('',date('2027-07-15'));
  const common = options.filter(x=>x.common);
  assert.ok(common.length >= 55 && common.length <= 65);
  assert.equal(new Set(common.map(x=>x.group)).size,6);
  for (let i=1;i<options.length;i++) if(options[i].group===options[i-1].group) assert.ok(options[i].offset >= options[i-1].offset);
  assert.ok(options.some(x=>!x.common));
  assert.match(options.find(x=>x.value==='America/Phoenix').label,/Arizona/);
});
test('canonical names, saved legacy/rare zones and old-browser fallback survive', () => {
  const original = Intl.supportedValuesOf;
  try {
    Intl.supportedValuesOf = undefined;
    assert.ok(timezoneOptions('Pacific/Chatham',date('2027-01-15'),['Pacific/Marquesas']).some(x=>x.value==='Pacific/Marquesas'));
    assert.ok(timezoneOptions('US/Arizona').find(x=>x.value==='US/Arizona').common);
    assert.ok(timezoneOptions('Asia/Calcutta').some(x=>x.value==='Asia/Calcutta'));
  } finally { Intl.supportedValuesOf = original; }
});
test('public classic-script wrapper matches admin ES module with full fallback catalog', () => {
  const source = readFileSync(new URL('../src/lib/timezone-catalog.js',import.meta.url),'utf8');
  const fallback = readFileSync(new URL('../src/lib/timezone-fallback.json',import.meta.url),'utf8');
  const ctx = vm.createContext({ Intl, Date });
  vm.runInContext(source.replaceAll('\nexport function ','\nfunction ') + '\nthis.options=timezoneOptions;', ctx);
  assert.deepEqual(JSON.parse(JSON.stringify(ctx.options('America/Phoenix',date('2027-07-15'),JSON.parse(fallback)))), timezoneOptions('America/Phoenix',date('2027-07-15'),JSON.parse(fallback)));
});
