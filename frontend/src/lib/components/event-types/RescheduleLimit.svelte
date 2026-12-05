<script lang="ts">
  import { Input } from '$lib/components/ui/input';
  import { Label } from '$lib/components/ui/label';
  import * as Tooltip from '$lib/components/ui/tooltip';
  import { t } from '$lib/i18n';
  let { value = $bindable(2) }: { value?: number } = $props();
</script>

<div class="space-y-2">
  <div class="flex items-center gap-1">
    <Label for="max-reschedules">{$t('eventTypeEditor.policies.maxReschedules')}</Label>
    <Tooltip.Provider>
      <Tooltip.Root>
        <Tooltip.Trigger type="button" class="inline-flex size-11 shrink-0 items-center justify-center rounded-md text-muted-foreground" aria-label={$t('eventTypeEditor.policies.maxReschedulesHint')}>
          <span aria-hidden="true">ⓘ</span>
        </Tooltip.Trigger>
        <Tooltip.Content class="max-w-xs">{$t('eventTypeEditor.policies.maxReschedulesHint')}</Tooltip.Content>
      </Tooltip.Root>
    </Tooltip.Provider>
  </div>
  <Input id="max-reschedules" type="number" min="0" max="1000" step="1" bind:value class="min-h-11 max-w-40" aria-invalid={!Number.isInteger(value) || value < 0 || value > 1000} />
</div>
