import {page,userEvent} from 'vitest/browser';
import {afterEach,expect,test,vi} from 'vitest';
import {cleanup,render} from 'vitest-browser-svelte';
import CollectiveHosts from '$lib/components/event-types/CollectiveHosts.svelte';

afterEach(async()=>{cleanup();vi.restoreAllMocks();document.documentElement.classList.remove('dark');await page.viewport(1280,720);});
const hosts=()=>[
 {user_id:'a',name:'First Organizer',email:'first@example.test',optional:false},
 {user_id:'b',name:'Optional Colleague',email:'colleague@example.test',optional:true},
 {user_id:'c',name:'A long colleague name for mobile layout',email:'long-colleague@example.test',optional:false},
];
const rows=(container:HTMLElement)=>[...container.querySelectorAll<HTMLElement>('[data-host-id]')];
const button=(row:HTMLElement,label:string)=>[...row.querySelectorAll<HTMLButtonElement>('button')].find(b=>b.textContent?.trim()===label)!;
async function mount(width=480){await page.viewport(width===320?320:1280,844);const result=await render(CollectiveHosts,{props:{hosts:hosts()}});result.container.style.width=width+'px';return result;}

for(const mode of ['light','dark'])for(const width of [320,480]){
 test(`compact draggable host cards fit ${width}px in ${mode}`,async()=>{
  document.documentElement.classList.toggle('dark',mode==='dark');
  const {container}=await mount(width);
  const cards=rows(container);
  expect(container.querySelector('[aria-label="Move up"]')).toBeNull();
  expect(container.querySelector('[aria-label="Move down"]')).toBeNull();
  expect(cards[0].textContent).toContain('Organizer');
  expect(button(cards[0],'Optional').disabled).toBe(true);
  expect(container.scrollWidth).toBeLessThanOrEqual(width);
  expect(document.documentElement.scrollWidth).toBeLessThanOrEqual(document.documentElement.clientWidth);
  if(width===320)for(const b of container.querySelectorAll('button'))expect(b.getBoundingClientRect().height).toBeGreaterThanOrEqual(44);
  if(width===480){for(const card of cards)expect(card.getBoundingClientRect().height).toBeLessThanOrEqual(64);}
  await page.screenshot({element:container});
 });
}

test('dragging an optional host first updates the organizer and keeps it required',async()=>{
 const {container}=await mount();
 const cards=rows(container);
 await userEvent.dragAndDrop(cards[1].querySelector('button')!,cards[0]);
 await expect.poll(()=>rows(container)[0].dataset.hostId).toBe('b');
 expect(rows(container)[0].textContent).toContain('Organizer');
 expect(button(rows(container)[0],'Required').getAttribute('aria-pressed')).toBe('true');
 expect(button(rows(container)[0],'Optional').disabled).toBe(true);
 const badges=[...container.querySelectorAll('span')].filter(s=>s.textContent==='Organizer');
 expect(badges).toHaveLength(1);
 expect(rows(container)[0].contains(badges[0])).toBe(true);
});

test('keyboard reordering and removing the organizer preserve a required first host',async()=>{
 const {container}=await mount();
 rows(container)[1].querySelector('button')!.focus();
 await userEvent.keyboard('{ArrowUp}');
 await expect.poll(()=>rows(container)[0].dataset.hostId).toBe('b');
 await userEvent.keyboard('{End}');
 await expect.poll(()=>rows(container)[2].dataset.hostId).toBe('b');
 button(rows(container)[0],'Remove').click();
 await expect.poll(()=>rows(container).length).toBe(2);
 expect(rows(container)[0].dataset.hostId).toBe('c');
 expect(button(rows(container)[0],'Optional').disabled).toBe(true);
 button(rows(container)[1],'Optional').click();
 await expect.poll(()=>button(rows(container)[1],'Optional').getAttribute('aria-pressed')).toBe('true');
});

test('touch dragging reorders; a cancelled touch gesture leaves the order intact',async()=>{
 const {container}=await mount(320);
 const touch=(name:string,x:number,y:number)=>new PointerEvent(name,{bubbles:true,pointerId:7,isPrimary:true,pointerType:'touch',button:0,buttons:1,clientX:x,clientY:y});
 let cards=rows(container);const handle=cards[1].querySelector('button')!;
 // Synthetic pointers have no browser-owned capture id; native mouse capture
 // is exercised by the real drag above, while these exercise touch and cancel.
 vi.spyOn(handle,'setPointerCapture').mockImplementation(()=>{});
 const start=handle.getBoundingClientRect(),target=cards[0].getBoundingClientRect();
 for(const cancel of [true,false]){
  handle.dispatchEvent(touch('pointerdown',start.x+5,start.y+5));
  handle.dispatchEvent(touch('pointermove',target.x+target.width/2,target.y+target.height/2));
  if(cancel)handle.dispatchEvent(touch('pointercancel',target.x,target.y));
  handle.dispatchEvent(touch('pointerup',target.x,target.y));
  await expect.poll(()=>rows(container)[0].dataset.hostId).toBe(cancel?'a':'b');
 }
 expect(button(rows(container)[0],'Optional').disabled).toBe(true);
});
