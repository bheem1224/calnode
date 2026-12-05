import { afterEach, expect, test } from 'vitest';
import { cleanup, render } from 'vitest-browser-svelte';
import { page } from 'vitest/browser';
import RescheduleLimit from '$lib/components/event-types/RescheduleLimit.svelte';

afterEach(async () => { cleanup(); document.documentElement.classList.remove('dark'); await page.viewport(1280,720); });
test.each(['light','dark'])('reschedule limit is labelled and touchable on mobile in %s',async(theme)=>{
  await page.viewport(320,740);document.documentElement.classList.toggle('dark',theme==='dark');
  const {container}=await render(RescheduleLimit,{props:{value:2}});
  const input=page.getByRole('spinbutton',{name:'Attendee reschedule limit',exact:true});
  await expect.element(input).toHaveValue(2);
  await input.fill('0');await expect.element(input).toHaveAttribute('aria-invalid','false');
  await input.fill('-1');await expect.element(input).toHaveAttribute('aria-invalid','true');
  await input.fill('3');await expect.element(input).toHaveAttribute('aria-invalid','false');
  for(const el of container.querySelectorAll<HTMLElement>('button,input')){const r=el.getBoundingClientRect();expect(r.height).toBeGreaterThanOrEqual(44);expect(r.right).toBeLessThanOrEqual(320);}
  expect(document.documentElement.scrollWidth).toBeLessThanOrEqual(320);
  await page.screenshot({path:`./__screenshots__/reschedule-limit-${theme}.png`});
});
