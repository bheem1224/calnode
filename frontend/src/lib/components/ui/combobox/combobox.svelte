<script lang="ts">
	import * as Popover from '$lib/components/ui/popover';
	import { Button } from '$lib/components/ui/button';
	import { Input } from '$lib/components/ui/input';
	import { cn } from '$lib/utils.js';
	import CheckIcon from '@lucide/svelte/icons/check';
	import ChevronsUpDownIcon from '@lucide/svelte/icons/chevrons-up-down';
	import { t } from '$lib/i18n';

	type Item = { value: string; label: string; keywords?: string; description?: string; common?: boolean; group?: string };

	let {
		items,
		value = $bindable(''),
		placeholder,
		searchPlaceholder,
		class: className,
		onValueChange,
		id,
		disabled = false,
		label,
	}: {
		items: Item[];
		value?: string;
		placeholder?: string;
		searchPlaceholder?: string;
		class?: string;
		onValueChange?: (value: string) => void;
		id?: string;
		disabled?: boolean;
		label?: string;
	} = $props();

	const resolvedPlaceholder = $derived(placeholder ?? $t('common.select'));
	const resolvedSearchPlaceholder = $derived(searchPlaceholder ?? $t('common.combobox.searchPlaceholder'));

	let open = $state(false);
	let filter = $state('');
	let showAll = $state(false);

	const selectedLabel = $derived(items.find((i) => i.value === value)?.label ?? '');
	const filtered = $derived(
		filter.trim()
			? items.filter((i) => `${i.label} ${i.description ?? ''} ${i.value} ${i.keywords ?? ''}`.toLowerCase().includes(filter.trim().toLowerCase()))
			: items.filter(i => showAll || i.common !== false || i.value === value)
	);

	function select(v: string) {
		value = v;
		onValueChange?.(v);
		open = false;
		filter = ''; showAll = false;
	}

	function onInputKeydown(e: KeyboardEvent) {
		if (e.key === 'Enter') {
			e.preventDefault();
			if (filtered.length > 0) select(filtered[0].value);
		}
	}
</script>

<Popover.Root bind:open onOpenChange={(o) => { if (!o) { filter = ''; showAll = false; } }}>
	<Popover.Trigger
		data-slot="combobox-trigger"
		{id}
		{disabled}
		aria-label={label}
		class={cn(
			'border-input focus-visible:border-ring focus-visible:ring-ring/50 inline-flex h-8 w-full items-center justify-between gap-2 rounded-lg border bg-transparent px-2.5 py-1 text-sm transition-colors outline-none focus-visible:ring-3 disabled:cursor-not-allowed disabled:opacity-50',
			className
		)}
	>
		<span class={cn('truncate', !selectedLabel && 'text-muted-foreground')}>
			{selectedLabel || resolvedPlaceholder}
		</span>
		<ChevronsUpDownIcon class="text-muted-foreground size-4 shrink-0 opacity-50" />
	</Popover.Trigger>
	<Popover.Content class="w-[var(--bits-floating-anchor-width)] max-w-[calc(100vw-2rem)] p-0" align="start">
		<div class="p-2">
			<Input bind:value={filter} placeholder={resolvedSearchPlaceholder} onkeydown={onInputKeydown} autofocus />
		</div>
		<div class="max-h-72 overflow-y-auto p-1">
			{#if filtered.length === 0}
				<p class="px-2 py-3 text-center text-sm text-muted-foreground">{$t('common.noResults')}</p>
			{:else}
				{#each filtered as item, index (item.value)}
					{#if item.group && (index === 0 || filtered[index - 1].group !== item.group)}
						<p class="px-2 pt-3 pb-1 text-xs font-medium text-muted-foreground">{item.group}</p>
					{/if}
					<button
						data-slot="combobox-option"
						type="button"
						onclick={() => select(item.value)}
						class={cn('flex w-full items-center gap-2 rounded-md px-2 py-1.5 text-left text-sm hover:bg-accent hover:text-accent-foreground', item.group && 'min-h-11')}
					>
						<CheckIcon class={cn('size-4 shrink-0', value === item.value ? 'opacity-100' : 'opacity-0')} />
						<span class="min-w-0 break-words">
							<span class="block">{item.label}</span>
							{#if item.description}<span class="block break-all text-xs text-muted-foreground">{item.description}</span>{/if}
						</span>
					</button>
				{/each}
			{/if}
		</div>
		{#if !filter.trim() && !showAll && items.some(i => i.common === false)}
			<Button type="button" variant="ghost" class="min-h-11 w-full" onclick={() => showAll = true}>{$t('common.combobox.showAll')}</Button>
		{/if}
	</Popover.Content>
</Popover.Root>
