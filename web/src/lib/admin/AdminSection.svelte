<script lang="ts">
	// R95a: one section of an admin page, what was a page of its own: its
	// heading carries the icon its menu entry had (R95b), and its address is
	// the page's with the section's id (R95d), which a link or an old page's
	// address lands on.
	import type { Snippet } from 'svelte';
	import Icon from '#lib/Icon.svelte';
	import type { Section } from '#lib/nav.ts';
	import { landOn } from '#lib/admin/anchor.ts';

	let { section, children }: { section: Section; children: Snippet } = $props();
	let el: HTMLElement | undefined = $state();

	$effect(() => {
		if (el && location.hash === `#${section.id}`) return landOn(el);
	});
</script>

<section id={section.id} class="admin-section" aria-labelledby="{section.id}-h" bind:this={el} data-testid="section-{section.id}">
	<h2 id="{section.id}-h"><span class="icon-box"><Icon name={section.icon} /></span>{section.label}</h2>
	{@render children()}
</section>

<style>
	section {
		max-width: var(--measure-wide);
		padding: 0 0 var(--space-xl);
	}
	:global(.admin-section + .admin-section) {
		padding-top: var(--space-lg);
		border-top: var(--border-width) solid var(--border);
	}
	h2 {
		display: flex;
		align-items: center;
		gap: var(--space-sm);
		font-size: var(--text-lg);
		margin: var(--space-md) 0 var(--space-2xs);
	}
	.icon-box {
		display: inline-grid;
		place-items: center;
		flex: none;
		width: var(--target);
		height: var(--target);
		border-radius: var(--radius-button);
		background: var(--accent-soft);
		color: var(--accent-soft-fg);
	}
</style>
