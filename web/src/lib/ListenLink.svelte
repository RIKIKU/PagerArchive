<script lang="ts">
	// R92g: one Listen link for all the radio channels a page (or a job) is
	// for, under its text (unchanged: P2), opening the radio beside
	// PagerArchive in a new tab, which listens to them all at once: the
	// dispatch channel of each area it's in first (R92f, from the network
	// profile's layers), then each fireground channel it names (R92a). Only
	// when RADIOARCHIVE_URL is set (meta's radioarchive_url, R92) and the
	// user sees the app switcher (R77f: me's show_switcher, everyone but a
	// service account).
	// One of the row's links (R35d): it sits above the row's stretched link.
	// A job's view passes its channels itself (dispatch, fireground), with
	// no message. Its icon is ArchiveUx's radio (0.8.2), the one the app
	// switcher shows too (R77e).
	// Only the channels the radio has live, when it has said (R92g:
	// liveChannels.svelte.ts); before it has, every channel.
	import { Icon } from 'archiveux/components';
	import { api, type Message } from './api.ts';
	import { listen, listenChannels, listenHref, listenName } from './listen.ts';
	import { live, refreshLiveChannels } from './liveChannels.svelte.ts';

	// spaced: room below, before what follows it (the detail view's Add to album).
	let {
		m,
		dispatch,
		fireground,
		spaced = false,
		testid = 'listen'
	}: { m?: Message; dispatch?: number[]; fireground?: number[]; spaced?: boolean; testid?: string } = $props();

	let radio: string | undefined = $state();
	Promise.all([api.meta(), api.me()])
		.then(async ([x, me]) => {
			const r = (me.show_switcher && x.radioarchive_url) || undefined;
			// R92g: the live channels first, so a link never shows a channel
			// and then drops it (on a failure: every channel).
			if (r) await refreshLiveChannels();
			radio = r;
		})
		.catch(() => {});

	const l = $derived(
		listen(dispatch ?? (m?.areas ?? []).flatMap((a) => (a.dispatch_channel != null ? [a.dispatch_channel] : [])), fireground ?? m?.fireground_channels ?? [], live.set)
	);
</script>

{#if radio && l}
	<p class={['listen', { spaced }]}>
		<a href={listenHref(radio, l)} target="_blank" rel="noopener" aria-label={listenName(l)} title={listenChannels(l)} data-testid={testid}
			><Icon name="radio" /><span class="label">Listen</span>{' '}<span class="which">{listenChannels(l)}</span></a
		>
	</p>
{/if}

<style>
	.listen {
		position: relative;
		z-index: var(--layer-content);
		width: fit-content;
		max-width: 100%;
		margin: var(--space-xs) 0 0;
	}
	.spaced {
		margin-bottom: var(--space-sm);
	}
	a {
		display: inline-flex;
		align-items: center;
		gap: var(--space-xs);
		max-width: 100%;
		padding: var(--space-2xs) var(--space-sm);
		border: var(--border-width) solid var(--area-tag-border);
		border-radius: var(--radius-pill);
		background: var(--area-tag-bg);
		color: var(--fg);
		font-size: var(--text-sm);
		text-decoration: none;
		white-space: nowrap;
	}
	.label {
		font-weight: var(--weight-strong);
	}
	/* Which channels: quieter, and cut short rather than pushing the page sideways. */
	.which {
		min-width: 0;
		overflow: hidden;
		text-overflow: ellipsis;
		color: var(--muted);
		font-size: var(--text-xs);
	}
	a:hover .label {
		text-decoration: underline;
	}
	a:focus-visible {
		outline: var(--focus-width) solid var(--focus);
		outline-offset: var(--focus-width);
	}
	/* Phones and fingers: at least the minimum tap target. */
	@media (max-width: 47.99rem), (pointer: coarse) {
		a {
			min-width: var(--target);
			min-height: var(--target);
			padding: 0 var(--space-md);
		}
	}
	/* Paper can't follow a link. */
	@media print {
		.listen {
			display: none;
		}
	}
</style>
