import {page} from 'vitest/browser';
import {afterEach,expect,test} from 'vitest';
import {cleanup,render} from 'vitest-browser-svelte';
import CollectiveHosts from '$lib/components/event-types/CollectiveHosts.svelte';
afterEach(()=>cleanup());
test.each(['light','dark'])('collective organizer and controls fit mobile in %s',async mode=>{
 document.documentElement.classList.toggle('dark',mode==='dark');
 const {container}=await render(CollectiveHosts,{props:{hosts:[{user_id:'a',name:'First Organizer',email:'first@example.test',optional:false},{user_id:'b',name:'A long colleague name for mobile layout',email:'colleague@example.test',optional:true}]}});
 container.style.width='320px';
 expect(container.textContent).toContain('Organizer');
 expect(container.querySelectorAll('button')[3].disabled).toBe(true);
 const down=container.querySelector<HTMLButtonElement>('button[aria-label="Move down"]')!;down.click();
 await expect.poll(()=>container.querySelector('[data-testid="collective-hosts"] > div')?.textContent).toContain('A long colleague');
 expect(container.querySelectorAll('button')[3].disabled).toBe(true);
 expect(container.scrollWidth).toBeLessThanOrEqual(320);
 for(const button of container.querySelectorAll('button'))expect(button.getBoundingClientRect().height).toBeGreaterThanOrEqual(44);
 await page.screenshot({element:container});
});
