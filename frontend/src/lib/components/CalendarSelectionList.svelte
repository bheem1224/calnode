<script lang="ts">
	import type { CalendarPick } from '$lib/api';
	import { t } from '$lib/i18n';
	let { calendars = $bindable<CalendarPick[]>([]), provider, disabled = false }:
		{ calendars?: CalendarPick[]; provider: string; disabled?: boolean } = $props();
	function destination(id: string, checked: boolean) {
		calendars = calendars.map(c => ({ ...c, is_destination: checked && c.id === id }));
	}
	function setting(id: string, key: 'check_conflicts' | 'is_holiday', checked: boolean) {
		calendars = calendars.map(c => c.id === id ? { ...c, [key]: checked } : c);
	}
</script>

<div class="space-y-3">
	{#each calendars as cal (cal.id)}
		<fieldset class="min-w-0 rounded-md border bg-card px-3 pb-2">
			<legend class="max-w-full break-words px-1 text-sm font-medium">
				{cal.name}
				{#if cal.primary}<span class="text-xs font-normal text-muted-foreground">{$t('calendar.picker.primary')}</span>{/if}
				{#if !cal.writable}<span class="text-xs font-normal text-muted-foreground">{$t('calendar.picker.readOnly')}</span>{/if}
			</legend>
			<label class="flex min-h-11 cursor-pointer items-center gap-3 text-sm">
				<input type="checkbox" checked={cal.check_conflicts} {disabled}
					onchange={e => setting(cal.id, 'check_conflicts', e.currentTarget.checked)}
					aria-label={$t('calendar.picker.checkAria', { name: cal.name })} />
				{$t('calendar.picker.checkForConflicts')}
			</label>
			{#if provider === 'google' || provider === 'microsoft'}
				<label class="flex min-h-11 cursor-pointer items-center gap-3 text-sm"
					title={$t('calendar.picker.holidayHint')}>
					<input type="checkbox" checked={cal.is_holiday} disabled={disabled || cal.is_destination}
						onchange={e => setting(cal.id, 'is_holiday', e.currentTarget.checked)}
						aria-label={$t('calendar.picker.holidayAria', { name: cal.name })} />
					{$t('calendar.picker.holiday')}
				</label>
			{/if}
			<label class="flex min-h-11 items-center gap-3 text-sm" class:opacity-50={!cal.writable || cal.is_holiday}>
				<input type="checkbox" checked={cal.is_destination} disabled={disabled || !cal.writable || cal.is_holiday}
					onchange={e => destination(cal.id, e.currentTarget.checked)}
					aria-label={$t('calendar.picker.destinationAria', { name: cal.name })} />
				{$t('calendar.picker.bookingTarget')}
			</label>
		</fieldset>
	{/each}
</div>
