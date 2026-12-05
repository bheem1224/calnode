import { afterEach, expect, test } from 'vitest';
import { render, cleanup } from 'vitest-browser-svelte';
import { page } from 'vitest/browser';
import Combobox from '$lib/components/ui/combobox/combobox.svelte';
import { timezoneOptions, timezoneLabel, timezoneOffset } from '$lib/timezones';
import picker from '../../internal/handler/assets/timezone-picker.js?raw';
import publicCSS from '../../internal/handler/templates/booking.css?raw';

afterEach(async () => { cleanup(); document.querySelector('#public-timezones')?.remove(); document.querySelector('#timezone-css')?.remove(); document.documentElement.classList.remove('dark'); await page.viewport(1280,720); });
test('date-aware global labels and fractional offsets', () => {
  for (const [zone, winter, summer] of [
    ['America/Phoenix','UTC-07:00','UTC-07:00'],['America/Denver','UTC-07:00','UTC-06:00'],
    ['Europe/London','UTC+00:00','UTC+01:00'],['Australia/Sydney','UTC+11:00','UTC+10:00'],
    ['Asia/Kathmandu','UTC+05:45','UTC+05:45'],['Asia/Kolkata','UTC+05:30','UTC+05:30']
  ]) {
    expect(timezoneOffset(zone,new Date('2027-01-15T12:00Z')).label).toBe(winter);
    expect(timezoneOffset(zone,new Date('2027-07-15T12:00Z')).label).toBe(summer);
  }
  expect(timezoneLabel('Europe/London',new Date('2027-07-15T12:00Z'))).toContain('BST');
  expect(timezoneLabel('Europe/London',new Date('2027-01-15T12:00Z'))).toContain('GMT');
});
for (const theme of ['light','dark']) test(`admin timezone picker searches all zones and fits mobile in ${theme}`,async()=>{
  await page.viewport(390,844); document.documentElement.classList.toggle('dark',theme==='dark');
  let selected='';
  await render(Combobox,{props:{items:timezoneOptions('Pacific/Chatham'),value:'Pacific/Chatham',label:'Timezone',onValueChange:v=>{selected=v;}}});
  await page.getByRole('button',{name:'Timezone',exact:true}).click();
  expect(document.querySelectorAll('[data-slot="combobox-option"]').length).toBeLessThan(70);
  await page.getByPlaceholder('Search…').fill('Arizona');
  await page.getByRole('button',{name:/Arizona — Phoenix/}).click();
  expect(selected).toBe('America/Phoenix');
  await page.getByRole('button',{name:'Timezone',exact:true}).click();
  await page.getByPlaceholder('Search…').fill('Chatham');
  expect(document.querySelectorAll('[data-slot="combobox-option"]').length).toBe(1);
  await page.getByPlaceholder('Search…').fill('');
  await page.getByRole('button',{name:'All timezones',exact:true}).click();
  expect(document.querySelectorAll('[data-slot="combobox-option"]').length).toBeGreaterThan(300);
  await page.getByPlaceholder('Search…').fill('London');
  const option=document.querySelector<HTMLElement>('[data-slot="combobox-option"]')!;
  expect(option.getBoundingClientRect().height).toBeGreaterThanOrEqual(44);
  expect(document.documentElement.scrollWidth).toBeLessThanOrEqual(390);
  await page.screenshot({path:`./__screenshots__/timezone-admin-${theme}.png`});
});
for (const theme of ['light','dark']) test(`public booking and manage picker uses shared catalog in ${theme}`,async()=>{
  await page.viewport(390,844); document.documentElement.classList.toggle('dark',theme==='dark');
  const style=document.createElement('style');style.id='timezone-css';style.textContent=publicCSS;document.head.append(style);
  const root=document.createElement('div'); root.id='public-timezones';root.style.cssText='width:280px;margin:380px auto 0';
  root.innerHTML='<div class="tz-label"><span class="tz-wrapper"><select id="tz-select" hidden></select><button id="tz-btn" class="tz-btn" type="button"><span id="tz-btn-label"></span></button></span><div id="tz-popover" class="tz-popover" role="dialog" hidden><input id="tz-search" class="tz-search" type="search" aria-label="Search timezone"><ul id="tz-list" class="tz-list"></ul></div></div>';
  document.body.append(root);
  const globals=globalThis as typeof globalThis & {CalnodeTimezones:unknown;mountTimezonePicker:(args:unknown)=>{refresh:()=>void}};
  globals.CalnodeTimezones={timezoneOptions,timezoneLabel}; (0,eval)(picker);
  let zone='Europe/London';
  const control=globals.mountTimezonePicker({getZone:()=>zone,getDate:()=>new Date('2027-07-15T12:00Z'),onChange:(next:string)=>{zone=next;}});
  expect(document.querySelector('#tz-btn-label')?.textContent).toContain('BST');
  await page.getByRole('button',{name:/United Kingdom/}).click();
  await page.getByRole('searchbox',{name:'Search timezone'}).fill('Arizona');
  await page.getByRole('button',{name:/Arizona/}).click();
  expect(zone).toBe('America/Phoenix');control.refresh();
  expect((document.querySelector('#tz-select') as HTMLSelectElement).value).toBe(zone);
  await page.getByRole('button',{name:/Arizona/}).click();
  const options=[...document.querySelectorAll<HTMLElement>('.tz-opt')];
  expect(options.length).toBeLessThan(70);
  expect(options[0].getBoundingClientRect().height).toBeGreaterThanOrEqual(44);
  expect(document.documentElement.scrollWidth).toBeLessThanOrEqual(390);
  const popover=document.querySelector<HTMLElement>('#tz-popover')!.getBoundingClientRect();
  expect(popover.top).toBeGreaterThanOrEqual(0);expect(popover.bottom).toBeLessThanOrEqual(innerHeight);
  await page.screenshot({path:`./__screenshots__/timezone-public-${theme}.png`});
});
