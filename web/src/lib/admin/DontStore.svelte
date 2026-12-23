<script lang="ts">
	// R96: a template's "Don't store pages", on the template's page, admins
	// only. Turning it on first shows how many stored pages it deletes and
	// asks to confirm (R96c); the deletion's progress shows here, with Pause,
	// Resume, Stop and Start again (R96d). Counts only: never a page or a
	// capcode (P1-P3). On phones too.
	import { api, confirmDeleteOf, type AdminTemplate, type DontStoreStatus } from '#lib/api.ts';

	let { template, onChanged }: { template: AdminTemplate; onChanged: () => Promise<void> | void } = $props();

	const POLL_MS = 2000;
	const HELD_MS = 10000;

	let status: DontStoreStatus | undefined = $state();
	let asking: number | undefined = $state();
	let busy = $state(false);
	let error = $state('');
	let notice = $state('');

	function refresh() {
		api
			.dontStore()
			.then((s) => (status = s))
			.catch((e) => (error = e.message));
	}
	refresh();
	$effect(() => {
		if (!status) return;
		const t = setTimeout(refresh, status.state === 'running' ? POLL_MS : HELD_MS);
		return () => clearTimeout(t);
	});

	const n = (x: number) => x.toLocaleString('en-AU');
	const pages = (x: number) => `${n(x)} stored ${x === 1 ? 'page' : 'pages'}`;

	async function turnOn() {
		error = notice = '';
		busy = true;
		try {
			await api.setDontStore(template.id, true, false);
			// Not refused: it was on already.
			await onChanged();
		} catch (e) {
			const c = confirmDeleteOf(e);
			if (c) asking = c.pages;
			else error = (e as Error).message;
		} finally {
			busy = false;
		}
	}

	async function confirmOn() {
		error = '';
		busy = true;
		try {
			const r = await api.setDontStore(template.id, true, true);
			asking = undefined;
			notice = r.pages
				? `On. New pages to this template's aliases aren't stored, and ${pages(r.pages)} are being deleted in the background.`
				: "On. New pages to this template's aliases aren't stored.";
			refresh();
			await onChanged();
		} catch (e) {
			const c = confirmDeleteOf(e);
			if (c) asking = c.pages;
			else error = (e as Error).message;
		} finally {
			busy = false;
		}
	}

	async function turnOff() {
		error = notice = '';
		busy = true;
		try {
			await api.setDontStore(template.id, false, false);
			notice = "Off. New pages to this template's aliases are stored again. Pages deleted before stay deleted.";
			await onChanged();
		} catch (e) {
			error = (e as Error).message;
		} finally {
			busy = false;
		}
	}

	async function act(action: 'pause' | 'resume' | 'stop' | 'start') {
		if (action === 'stop' && !confirm('Stop deleting? The pages it has deleted stay deleted; the rest stay stored until Start again.')) return;
		busy = true;
		error = '';
		try {
			status = await api.dontStoreAction(action);
		} catch (e) {
			error = (e as Error).message;
			refresh();
		} finally {
			busy = false;
		}
	}

	const states: Record<DontStoreStatus['state'], string> = { idle: 'Finished', running: 'Deleting', paused: 'Paused', stopped: 'Stopped' };
	function duration(s: number): string {
		if (s < 60) return 'under a minute';
		const h = Math.floor(s / 3600);
		const m = Math.round((s % 3600) / 60);
		return h > 0 ? `about ${h} h ${m} min` : `about ${m} min`;
	}
	const showProgress = $derived(!!status?.started_at && (status.state !== 'idle' || template.dont_store));
</script>

<p class="note">
	For a template whose pages must not be kept. While it's on, a page to any capcode one of its aliases covers, range aliases included, is dropped as it arrives: it
	isn't stored, shown, sent to integrations or notified. A capcode with no alias isn't covered until it gets an alias on this template. Only admins see this setting.
</p>

<p class="state" data-testid="dont-store-state">
	{#if template.dont_store}
		<strong class="tag on">On</strong> Pages to this template's aliases aren't stored.
	{:else}
		<strong class="tag">Off</strong> Pages to this template's aliases are stored.
	{/if}
</p>

<div aria-live="polite">
	{#if notice}<p class="ok" role="status">{notice}</p>{/if}
</div>
{#if error}<p class="error" role="alert">{error}</p>{/if}

{#if asking !== undefined}
	<div class="confirm" role="alertdialog" aria-labelledby="dont-store-ask" aria-describedby="dont-store-ask-more" data-testid="dont-store-confirm">
		<p id="dont-store-ask"><strong>Turn on “Don't store pages” for {template.name}?</strong></p>
		<div id="dont-store-ask-more">
			{#if asking > 0}
				<p>This deletes <strong data-testid="dont-store-count">{pages(asking)}</strong> to this template's aliases, in the background, with everything kept about them.</p>
			{:else}
				<p>No stored pages are to be deleted: <span data-testid="dont-store-count">{pages(0)}</span> to this template's aliases.</p>
			{/if}
			<p>Deleted pages can't be brought back. Turning it off later only stores new pages again.</p>
			<p>Backups still hold the old pages until they age out of them.</p>
		</div>
		<div class="actions">
			<button type="button" class="danger" onclick={confirmOn} disabled={busy}>{asking > 0 ? `Delete ${n(asking)} and turn on` : 'Turn on'}</button>
			<button type="button" class="secondary" onclick={() => (asking = undefined)} disabled={busy}>Cancel</button>
		</div>
	</div>
{:else}
	<div class="actions">
		{#if template.dont_store}
			<button type="button" class="secondary" onclick={turnOff} disabled={busy}>Turn off</button>
		{:else}
			<button type="button" onclick={turnOn} disabled={busy}>Turn on…</button>
		{/if}
	</div>
	{#if template.dont_store}
		<p class="help">Turning it off stores new pages again. It can't bring back pages already deleted.</p>
	{/if}
{/if}

{#if status && showProgress}
	<h3 id="dont-store-progress-h">Deleting stored pages</h3>
	<dl data-testid="dont-store-progress" aria-labelledby="dont-store-progress-h">
		<dt>State</dt>
		<dd><strong class="run {status.state}" data-testid="dont-store-run-state">{states[status.state]}</strong></dd>
		<dt>{status.state === 'idle' ? 'Deleted' : 'Done'}</dt>
		<dd data-testid="dont-store-done">
			{n(status.done)} of {n(status.total)} pages ({status.percent} %)
			<progress max="100" value={status.percent} aria-label="Deleting stored pages">{status.percent} %</progress>
		</dd>
		{#if status.state === 'running'}
			<dt>Rate</dt>
			<dd>{status.per_minute > 0 ? `${n(status.per_minute)} a minute` : 'Working it out'}</dd>
			<dt>Time left</dt>
			<dd>{status.eta_seconds === null ? 'Working it out' : duration(status.eta_seconds)}</dd>
		{/if}
	</dl>
	<div class="actions" role="group" aria-label="Deletion controls">
		{#if status.state === 'running'}
			<button type="button" class="secondary" onclick={() => act('pause')} disabled={busy}>Pause</button>
		{/if}
		{#if status.state === 'paused'}
			<button type="button" onclick={() => act('resume')} disabled={busy}>Resume</button>
		{/if}
		{#if status.state === 'running' || status.state === 'paused'}
			<button type="button" class="danger" onclick={() => act('stop')} disabled={busy}>Stop</button>
		{/if}
		{#if status.state === 'stopped'}
			<button type="button" class="secondary" onclick={() => act('start')} disabled={busy}>Start again</button>
		{/if}
	</div>
	<p class="help">It deletes a few hundred pages at a time, so new pages keep arriving meanwhile. A restart carries on from where it got to.</p>
{/if}

<style>
	.note,
	.help {
		color: var(--muted);
	}
	.help {
		font-size: var(--text-sm);
	}
	.state {
		margin: var(--space-sm) 0;
	}
	.tag {
		display: inline-block;
		font-size: var(--text-xs);
		border-radius: var(--radius-pill);
		padding: 0 var(--space-sm);
		margin-right: var(--space-2xs);
		background: var(--accent-soft);
		color: var(--accent-soft-fg);
	}
	.tag.on {
		background: var(--warn-bg);
		color: var(--warn-fg);
	}
	.confirm {
		margin: var(--space-sm) 0;
		padding: var(--space-sm) var(--space-md);
		border-radius: var(--radius);
		background: var(--warn-bg);
		color: var(--warn-fg);
	}
	.confirm p {
		margin: 0 0 var(--space-xs);
	}
	.actions {
		display: flex;
		flex-wrap: wrap;
		gap: var(--space-sm);
		margin-top: var(--space-sm);
	}
	h3 {
		font-size: var(--text-md);
		margin: var(--space-lg) 0 var(--space-2xs);
	}
	dl {
		display: grid;
		grid-template-columns: max-content 1fr;
		gap: var(--space-xs) var(--space-md);
		margin: 0;
	}
	dt {
		font-weight: var(--weight-strong);
	}
	dd {
		margin: 0;
		overflow-wrap: anywhere;
	}
	.run.paused,
	.run.stopped {
		padding: 0 var(--space-xs);
		border-radius: var(--radius-small);
		background: var(--warn-bg);
		color: var(--warn-fg);
	}
	progress {
		display: block;
		width: 100%;
		max-width: var(--field-wide);
		margin-top: var(--space-2xs);
		accent-color: var(--accent);
	}
	.ok {
		margin: var(--space-sm) 0;
	}
</style>
