<script lang="ts">
	// R93c: how long after the page a notification is sent. Never 0, so nobody
	// relies on one for turnout (owner, 2026-12-17).
	import { api } from '#lib/api.ts';
	import FieldError from '#lib/FieldError.svelte';
	import { FormCheck } from '#lib/formCheck.svelte.ts';
	import FormSummary from '#lib/FormSummary.svelte';

	const fc = new FormCheck();
	const MIN = 1;
	const MAX = 60;
	let current: number | undefined = $state();
	let minutes = $state(0);
	let error = $state('');
	let saved = $state('');
	let busy = $state(false);

	api
		.notificationSettings()
		.then((s) => (current = minutes = s.delay_minutes))
		.catch((e) => (error = e.message));

	async function save(e: SubmitEvent) {
		e.preventDefault();
		error = saved = '';
		if (!fc.check(e.currentTarget as HTMLFormElement)) return;
		busy = true;
		try {
			const s = await api.setNotificationSettings(minutes);
			current = minutes = s.delay_minutes;
			saved = `Saved: notifications are sent ${s.delay_minutes} minute${s.delay_minutes === 1 ? '' : 's'} after the page.`;
		} catch (err) {
			error = (err as Error).message;
		} finally {
			busy = false;
		}
	}
</script>

<svelte:head><title>Notification settings · PagerArchive</title></svelte:head>

<div class="page">
	<h1>Notification settings</h1>
	<p class="note">Admins only. Notifications are sent this long after the page, large events too, so nobody relies on them for turnout.</p>
	{#if error}<p class="error" role="alert">{error}</p>{/if}
	{#if current !== undefined}
		<FormSummary check={fc} />
		<form novalidate onsubmit={save} oninput={fc.cleared}>
			<label
				><span>Delay in minutes <span class="required">required</span></span>
				<input id="notify-delay" type="number" bind:value={minutes} min={MIN} max={MAX} step="1" required disabled={busy} aria-invalid={fc.invalid('notify-delay')} aria-describedby={fc.describedBy('notify-delay', 'notify-delay-hint')} />
			</label>
			<button type="submit" disabled={busy || minutes === current}>Save</button>
		</form>
		<FieldError check={fc} id="notify-delay" />
		<p class="hint" id="notify-delay-hint">Between {MIN} and {MAX}. The default is 1. Notifications already waiting keep the delay they had.</p>
		<p role="status">{saved}</p>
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
	.note,
	.hint {
		color: var(--muted);
		font-size: var(--text-sm);
	}
	form {
		display: flex;
		flex-wrap: wrap;
		align-items: flex-end;
		gap: var(--space-sm) var(--space-md);
	}
	label {
		display: flex;
		flex-direction: column;
		gap: var(--space-3xs);
		font-size: var(--text-sm);
	}
	input {
		width: var(--field-narrow);
	}
	.error {
		color: var(--danger-text);
	}
</style>
