<script lang="ts">
	// A group's start page (ADR 0015, decision 4): its pages, each with its
	// icon and what it's for, as Administration's start page has had since
	// R44b. A breadcrumb's group level links here. R95a: a page of sections
	// lists them too, each a link to its place on the page with its icon.
	// extra adds marks after a page's or a section's link, given its address.
	import type { Snippet } from 'svelte';
	import Icon from './Icon.svelte';
	import { sectionHref, type Group } from './nav.ts';

	let { group, testid, extra }: { group: Group; testid?: string; extra?: Snippet<[string]> } = $props();
</script>

<svelte:head><title>{group.label} · PagerArchive</title></svelte:head>

<h1>{group.label}</h1>
<ul class="cards" data-testid={testid}>
	{#each group.entries as e (e.href)}
		<li>
			<span class="icon-box"><Icon name={e.icon} /></span>
			<div>
				<a class="page" href={e.href}>{e.label}</a>
				{@render extra?.(e.href)}
				<p>{e.text}</p>
				{#if e.sections?.length}
					<ul class="sections" aria-label="On {e.label}" data-testid="sections-{e.href}">
						{#each e.sections as s (s.id)}
							<li><a href={sectionHref(e, s)}><Icon name={s.icon} />{s.label}</a>{@render extra?.(sectionHref(e, s))}</li>
						{/each}
					</ul>
				{/if}
			</div>
		</li>
	{/each}
</ul>

<style>
	.cards {
		display: grid;
		grid-template-columns: repeat(auto-fill, minmax(min(var(--field-wide), 100%), 1fr));
		gap: var(--space-md);
		margin: 0;
		padding: 0;
		list-style: none;
	}
	.cards > li {
		position: relative;
		display: flex;
		align-items: flex-start;
		gap: var(--space-md);
		padding: var(--space-lg);
		background: var(--surface);
		border: var(--border-width) solid var(--border);
		border-radius: var(--radius);
	}
	.cards > li:hover {
		background: var(--hover);
	}
	.cards > li > div {
		min-width: 0;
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
	.page {
		display: inline-flex;
		align-items: center;
		min-height: var(--target);
		min-width: var(--target);
		font-size: var(--text-lg);
		font-weight: var(--weight-strong);
	}
	/* The whole card is the page's link's target... */
	.page::after {
		content: '';
		position: absolute;
		inset: 0;
	}
	p {
		margin: var(--space-2xs) 0 0;
		color: var(--muted);
		font-size: var(--text-sm);
	}
	/* ...but for its sections' own links, above it. */
	.sections {
		position: relative;
		margin: var(--space-sm) 0 0;
		padding: 0;
		list-style: none;
	}
	.sections li {
		display: flex;
		flex-wrap: wrap;
		align-items: center;
	}
	.sections a {
		display: inline-flex;
		align-items: center;
		gap: var(--space-sm);
		min-height: var(--target);
	}
</style>
