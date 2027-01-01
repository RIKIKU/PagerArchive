<script lang="ts">
	// A dialog over the page (R93a): in the middle on a desktop; on a phone a
	// sheet from the bottom, or the whole screen with `full`. Escape closes it,
	// and focus goes back to what opened it.
	import { onMount, type Snippet } from 'svelte';
	import Icon from './Icon.svelte';

	let {
		title,
		onclose,
		full = false,
		action,
		children
	}: { title: string; onclose: () => void; full?: boolean; action?: Snippet<[() => void]>; children: Snippet } = $props();

	let dialog: HTMLDialogElement;
	const uid = $props.id();
	const close = () => dialog.close();
	onMount(() => dialog.showModal());
</script>

<dialog bind:this={dialog} class={{ full }} aria-labelledby="{uid}-title" {onclose}>
	<div class="inner">
		<div class="head">
			<h2 id="{uid}-title">{title}</h2>
			{#if action}{@render action(close)}{:else}<button class="ghost" type="button" onclick={close}><Icon name="close" />Close</button>{/if}
		</div>
		{@render children()}
	</div>
</dialog>

<style>
	dialog {
		width: var(--dialog-width);
		max-width: var(--panel-max);
		max-height: var(--sheet-height);
		padding: 0;
		overflow-y: auto;
		background: var(--surface-2);
		color: var(--fg);
		border: var(--border-width) solid var(--control-border);
		border-radius: var(--radius);
	}
	dialog.full {
		width: var(--measure);
		min-height: var(--field-search);
		margin-top: var(--space-3xl);
	}
	dialog::backdrop {
		background: var(--scrim);
	}
	.inner {
		display: flex;
		flex-direction: column;
		gap: var(--space-md);
		padding: var(--space-lg);
	}
	.head {
		display: flex;
		align-items: center;
		justify-content: space-between;
		gap: var(--space-md);
	}
	h2 {
		margin: 0;
		min-width: 0;
		font-size: var(--text-xl);
		overflow-wrap: anywhere;
	}
	@media (max-width: 47.99rem) {
		dialog,
		dialog.full {
			width: 100%;
			max-width: 100%;
			margin: auto 0 0;
			border-radius: var(--radius) var(--radius) 0 0;
		}
		dialog.full {
			height: var(--full-height);
			max-height: var(--full-height);
			margin: 0;
			border: 0;
			border-radius: 0;
		}
	}
</style>
