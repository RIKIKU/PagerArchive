<script lang="ts">
	// R35i: discarding pages marked probably noise (R35h), off by default,
	// and the quarantine they go to for 7 days, where an admin sees each
	// one in full (P2) and can restore it. On phones too.
	import { api, type Meta, type NoiseDiscard, type QuarantinedPage } from '#lib/api.ts';
	import { dateTime, isoAttr } from '#lib/format.ts';

	let meta: Meta | undefined = $state();
	let s: NoiseDiscard | undefined = $state();
	let error = $state('');
	let saved = $state('');
	let busy = $state(false);
	let earlier = $state(false);
	const tz = $derived(meta?.time_zone ?? 'UTC');
	api.meta().then((m) => (meta = m));
	function refresh() {
		api
			.noise()
			.then((x) => {
				s = x;
				error = '';
			})
			.catch((e) => (error = e.message));
	}
	refresh();

	async function turn(on: boolean) {
		busy = true;
		error = saved = '';
		try {
			s = await api.setNoise(on, on && earlier);
			earlier = false;
			saved = on ? 'Discarding is on.' : 'Discarding is off. Nothing more is discarded; the quarantine stays as it is.';
		} catch (e) {
			error = (e as Error).message;
		} finally {
			busy = false;
		}
	}

	async function restore(p: QuarantinedPage) {
		busy = true;
		error = saved = '';
		try {
			await api.restoreNoise(p.id);
			saved = `Restored the page sent ${dateTime(p.sent_at, tz)}: it's back in the message list, and won't be discarded again.`;
			refresh();
		} catch (e) {
			error = (e as Error).message;
			refresh();
		} finally {
			busy = false;
		}
	}
	const n = (x: number) => x.toLocaleString('en-AU');
</script>

<svelte:head><title>Discarded noise · PagerArchive</title></svelte:head>

<div class="page">
	<h1>Discarded noise</h1>
	<p class="note">
		Admins only. A page is marked "Probably noise" when one receiver alone heard it while another was listening, it matched no format, and nothing else to its capcode was really
		heard. With discarding on, such a page is taken out of every list, search, report and live view {s ? s.hold_minutes : 10} minutes after it was sent, if at least
		{s ? s.min_listening : 2} other receivers were listening and nothing has used it (an integration, a large event or an album). It's kept here for {s ? s.keep_days : 7} days,
		where you can restore it, then removed for good.
	</p>
	{#if error}<p class="error" role="alert">{error}</p>{/if}
	{#if s}
		<section class="setting" aria-labelledby="setting-h" data-testid="noise-setting">
			<h2 id="setting-h">Discarding</h2>
			{#if s.discard}
				<p data-testid="noise-state">
					<strong class="state on">On</strong> since <time datetime={isoAttr(s.since!)}>{dateTime(s.since!, tz)}</time>{s.earlier
						? ', with the pages badged before then too'
						: ': pages badged before then keep their badge'}.
				</p>
				<button type="button" class="secondary" onclick={() => turn(false)} disabled={busy}>Turn discarding off</button>
			{:else}
				<p data-testid="noise-state">
					<strong class="state">Off</strong>. It's off until an admin turns it on. Pages marked probably noise keep their badge and stay everywhere.
				</p>
				<label class="check"><input type="checkbox" bind:checked={earlier} disabled={busy} /> Also discard pages badged before now</label>
				<button type="button" onclick={() => turn(true)} disabled={busy}>Turn discarding on</button>
			{/if}
			<p role="status" class="saved">{saved}</p>
		</section>

		<section aria-labelledby="quarantine-h" data-testid="noise-quarantine">
			<h2 id="quarantine-h">In quarantine ({n(s.total)})</h2>
			{#if s.pages.length === 0}
				<p class="note">Nothing in quarantine.</p>
			{:else}
				{#if s.total > s.pages.length}<p class="note">The newest {n(s.pages.length)} are shown.</p>{/if}
				<ul class="pages">
					{#each s.pages as p (p.id)}
						<li class="page-row" data-testid="quarantined-{p.id}">
							<div class="head">
								<time datetime={isoAttr(p.sent_at)}>{dateTime(p.sent_at, tz)}</time>
								<span class="who">{p.client_name}</span>
								<span class="capcode">{p.capcode}</span>
							</div>
							<p class="text">{p.text}</p>
							<p class="why">{p.why}.</p>
							<div class="foot">
								<span class="removed">Removed for good <time datetime={isoAttr(p.remove_after)}>{dateTime(p.remove_after, tz)}</time></span>
								<button type="button" class="secondary" onclick={() => restore(p)} disabled={busy} aria-label="Restore the page sent {dateTime(p.sent_at, tz)}"
									>Restore</button
								>
							</div>
						</li>
					{/each}
				</ul>
			{/if}
		</section>
	{/if}
</div>

<style>
	.page {
		padding: 0 0 var(--space-lg);
		max-width: var(--measure-wide);
	}
	h1 {
		font-size: var(--text-xl);
		margin: var(--space-md) 0 var(--space-2xs);
	}
	h2 {
		font-size: var(--text-lg);
		margin: var(--space-lg) 0 var(--space-xs);
	}
	.note {
		color: var(--muted);
	}
	.error {
		color: var(--danger-text);
	}
	.setting p {
		margin: 0 0 var(--space-sm);
	}
	.state {
		padding: 0 var(--space-xs);
		border-radius: var(--radius-small);
		background: var(--surface-2);
	}
	.state.on {
		background: var(--warn-bg);
		color: var(--warn-fg);
	}
	.check {
		display: flex;
		align-items: center;
		min-height: var(--target);
		gap: var(--space-xs);
		margin-bottom: var(--space-sm);
	}
	.saved {
		color: var(--muted);
		font-size: var(--text-sm);
	}
	.pages {
		list-style: none;
		margin: 0;
		padding: 0;
	}
	.page-row {
		padding: var(--space-sm) 0;
		border-bottom: var(--border-width) solid var(--border);
	}
	.head,
	.foot {
		display: flex;
		flex-wrap: wrap;
		align-items: center;
		gap: var(--space-2xs) var(--space-md);
	}
	.foot {
		justify-content: space-between;
	}
	.who {
		font-weight: var(--weight-strong);
	}
	.capcode,
	.why,
	.removed {
		color: var(--muted);
		font-size: var(--text-sm);
	}
	.text {
		margin: var(--space-xs) 0;
		font-family: var(--font-page);
		font-size: var(--text-page);
		line-height: var(--leading);
		overflow-wrap: anywhere;
		white-space: pre-wrap;
	}
	.why {
		margin: 0 0 var(--space-xs);
	}
</style>
