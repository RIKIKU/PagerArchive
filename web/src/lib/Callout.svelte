<script lang="ts">
	// A short notice with its icon: green to know, amber to think about.
	import type { Snippet } from 'svelte';
	import Icon from './Icon.svelte';
	import type { IconName } from './icons.ts';

	let { icon, warn = false, children }: { icon: IconName; warn?: boolean; children: Snippet } = $props();
</script>

<div class={['callout', { warn }]}>
	<Icon name={icon} />
	<p>{@render children()}</p>
</div>

<style>
	.callout {
		display: flex;
		gap: var(--space-sm);
		padding: var(--space-sm) var(--space-md);
		border-radius: var(--radius);
		background: var(--accent-soft);
		color: var(--accent-soft-fg);
	}
	.warn {
		background: var(--warn-bg);
		color: var(--warn-fg);
	}
	.callout > :global(svg) {
		flex: none;
		margin-top: var(--space-3xs);
	}
	p {
		margin: 0;
		min-width: 0;
		overflow-wrap: anywhere;
	}
	p :global(strong) {
		font-weight: var(--weight-strong);
	}
</style>
