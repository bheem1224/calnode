<script lang="ts">
 import { t } from '$lib/i18n';
 type Host={user_id:string;name:string;email:string;optional:boolean};
 let {hosts=$bindable<Host[]>([])}=$props();
 function move(i:number,delta:number){const next=[...hosts],j=i+delta;if(j<0||j>=next.length)return;[next[i],next[j]]=[next[j],next[i]];next[0]={...next[0],optional:false};hosts=next;}
 function remove(id:string){const next=hosts.filter(h=>h.user_id!==id);if(next.length)next[0]={...next[0],optional:false};hosts=next;}
 function optional(id:string,value:boolean){hosts=hosts.map((h,i)=>h.user_id===id?{...h,optional:i>0&&value}:h);}
</script>
<div class="space-y-2" data-testid="collective-hosts">
 {#each hosts as host,i (host.user_id)}
 <div class="flex flex-wrap items-center gap-2 rounded-md border bg-card px-3 py-2">
  <div class="min-w-0 flex-1 basis-32">
   <div class="flex flex-wrap items-center gap-2"><span class="truncate text-sm font-medium">{host.name}</span>
    {#if i===0}<span class="rounded-full bg-secondary px-2 py-0.5 text-xs text-secondary-foreground" title={$t('eventTypeEditor.hosts.organizerHint')}>{$t('eventTypeEditor.hosts.organizer')}</span>{/if}
   </div><p class="truncate text-xs text-muted-foreground">{host.email}</p>
  </div>
  <div class="flex flex-wrap items-center gap-1">
   <button type="button" class="min-h-11 min-w-11 rounded border px-2 text-sm disabled:opacity-40" disabled={i===0} aria-label={$t('eventTypeEditor.hosts.moveUp')} onclick={()=>move(i,-1)}>↑</button>
   <button type="button" class="min-h-11 min-w-11 rounded border px-2 text-sm disabled:opacity-40" disabled={i===hosts.length-1} aria-label={$t('eventTypeEditor.hosts.moveDown')} onclick={()=>move(i,1)}>↓</button>
   <button type="button" class="min-h-11 rounded border px-2 text-xs aria-pressed:bg-secondary aria-pressed:font-semibold" aria-pressed={!host.optional} onclick={()=>optional(host.user_id,false)}>{$t('eventTypeEditor.hosts.required')}</button>
   <button type="button" class="min-h-11 rounded border px-2 text-xs aria-pressed:bg-secondary aria-pressed:font-semibold disabled:opacity-40" disabled={i===0} aria-pressed={host.optional} onclick={()=>optional(host.user_id,true)}>{$t('eventTypeEditor.hosts.optional')}</button>
   <button type="button" class="min-h-11 rounded px-2 text-xs" onclick={()=>remove(host.user_id)}>{$t('common.remove')}</button>
  </div>
 </div>
 {/each}
</div>
