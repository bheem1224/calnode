<script lang="ts">
 import { t } from '$lib/i18n';
 import { Button } from '$lib/components/ui/button';
 type Host = {user_id:string;name:string;email:string;optional:boolean};
 let {hosts=$bindable<Host[]>([])}=$props();
 const hintId=$props.id();
 let list:HTMLDivElement;
 let dragged=$state<string|null>(null),over=$state<string|null>(null),moving=$state(false);
 let origin={x:0,y:0};

 function moveTo(id:string,index:number){
  const from=hosts.findIndex(h=>h.user_id===id);
  if(from<0||index<0||index>=hosts.length||from===index)return;
  const next=[...hosts], [host]=next.splice(from,1);
  next.splice(index,0,host);
  next[0]={...next[0],optional:false};
  hosts=next;
 }
 function remove(id:string){
  const next=hosts.filter(h=>h.user_id!==id);
  if(next.length)next[0]={...next[0],optional:false};
  hosts=next;
 }
 function optional(id:string,value:boolean){
  hosts=hosts.map((h,i)=>h.user_id===id?{...h,optional:i>0&&value}:h);
 }
 function reset(){dragged=null;over=null;moving=false;}
 function start(event:PointerEvent,id:string){
  if(!event.isPrimary||event.button!==0)return;
  event.currentTarget instanceof HTMLElement && event.currentTarget.setPointerCapture(event.pointerId);
  dragged=id;origin={x:event.clientX,y:event.clientY};over=null;moving=false;
  event.preventDefault();
 }
 function drag(event:PointerEvent){
  if(dragged===null)return;
  if(Math.hypot(event.clientX-origin.x,event.clientY-origin.y)<5&&!moving)return;
  moving=true;
  const row=document.elementFromPoint(event.clientX,event.clientY)?.closest<HTMLElement>('[data-host-id]');
  over=row&&list.contains(row)?row.dataset.hostId??null:null;
 }
 function finish(event:PointerEvent){
  if(moving&&dragged!==null&&over!==null)moveTo(dragged,hosts.findIndex(h=>h.user_id===over));
  reset();
  const handle=event.currentTarget as HTMLElement;
  if(handle.hasPointerCapture(event.pointerId))handle.releasePointerCapture(event.pointerId);
 }
 function key(event:KeyboardEvent,id:string){
  const index=hosts.findIndex(h=>h.user_id===id);
  const target=event.key==='ArrowUp'?index-1:event.key==='ArrowDown'?index+1:event.key==='Home'?0:event.key==='End'?hosts.length-1:null;
  if(target!==null){event.preventDefault();moveTo(id,target);}
 }
</script>
<div bind:this={list} class="space-y-2" role="list" data-testid="collective-hosts">
 <p id={hintId} class="sr-only">{$t('eventTypeEditor.hosts.reorderHint')}</p>
 {#each hosts as host,i (host.user_id)}
  <div role="listitem" data-host-id={host.user_id} class="flex flex-wrap items-center justify-between gap-x-2 gap-y-1 rounded-md border px-3 py-2 {moving&&dragged===host.user_id?'opacity-50':''} {moving&&over===host.user_id&&over!==dragged?'ring-1 ring-inset ring-primary/40':''}">
   <div class="flex min-w-0 flex-1 basis-32 items-center gap-2">
    <button type="button" class="drag-handle shrink-0 touch-none cursor-grab rounded text-muted-foreground hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring active:cursor-grabbing" aria-label={$t('eventTypeEditor.hosts.reorder',{name:host.name})} aria-describedby={hintId} onpointerdown={event=>start(event,host.user_id)} onpointermove={drag} onpointerup={finish} onpointercancel={reset} onlostpointercapture={reset} onkeydown={event=>key(event,host.user_id)}>
     <svg aria-hidden="true" width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round"><circle cx="9" cy="5" r="1"/><circle cx="9" cy="12" r="1"/><circle cx="9" cy="19" r="1"/><circle cx="15" cy="5" r="1"/><circle cx="15" cy="12" r="1"/><circle cx="15" cy="19" r="1"/></svg>
    </button>
    <div class="min-w-0 flex-1">
     <div class="flex items-center gap-1.5"><span class="truncate text-sm font-medium" title={host.name}>{host.name}</span>
      {#if i===0}<span class="shrink-0 rounded-full bg-secondary px-1.5 py-0.5 text-[10px] leading-none text-secondary-foreground" title={$t('eventTypeEditor.hosts.organizerHint')}>{$t('eventTypeEditor.hosts.organizer')}</span>{/if}
     </div><p class="truncate text-xs text-muted-foreground" title={host.email}>{host.email}</p>
    </div>
   </div>
   <div class="flex shrink-0 items-center gap-2">
    <div class="inline-flex rounded-md border p-0.5">
     <button type="button" class="role-control rounded px-2 py-0.5 text-xs font-medium transition-colors {!host.optional?'bg-secondary text-secondary-foreground':'text-muted-foreground hover:text-foreground'}" aria-pressed={!host.optional} onclick={()=>optional(host.user_id,false)}>{$t('eventTypeEditor.hosts.required')}</button>
     <button type="button" class="role-control rounded px-2 py-0.5 text-xs font-medium transition-colors disabled:opacity-40 {host.optional?'bg-secondary text-secondary-foreground':'text-muted-foreground hover:text-foreground'}" disabled={i===0} aria-pressed={host.optional} onclick={()=>optional(host.user_id,true)}>{$t('eventTypeEditor.hosts.optional')}</button>
    </div>
    <Button type="button" class="remove-control" size="sm" variant="ghost" onclick={()=>remove(host.user_id)}>{$t('common.remove')}</Button>
   </div>
  </div>
 {/each}
</div>
<style>
 .drag-handle{display:inline-flex;align-items:center;justify-content:center;min-width:20px;min-height:28px;}
 @media(max-width:639px),(pointer:coarse){.drag-handle,.role-control,:global(.remove-control){min-width:44px;min-height:44px;}}
</style>
