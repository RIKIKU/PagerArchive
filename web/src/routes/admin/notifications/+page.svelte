<script lang="ts">
	// R93c: how long after the page a notification is sent, never 0, so nobody
	// relies on one for turnout (owner, 2026-12-17). Who can see notifications
	// is on the Features page (R93h, R94).
	import { api, type NotificationSettings } from '#lib/api.ts';
	import FieldError from '#lib/FieldError.svelte';
	import { FormCheck } from '#lib/formCheck.svelte.ts';
	import FormSummary from '#lib/FormSummary.svelte';

	let { data } = $props();
	const fc = new FormCheck();
	const MIN = 1;
	const MAX = 60;
	// svelte-ignore state_referenced_locally (as they were when the page opened)
	const { given, failed } = data;
	let current: NotificationSettings | undefined = $state(given);
	let minutes = $state(given?.delay_minutes ?? 0);
	let error = $state(failed ?? '');
	let saved = $state('');
	let busy = $state(false);

	async function save(e: SubmitEvent) {
		e.preventDefault();
		error = saved = '';
		if (!fc.check(e.currentTarget as HTMLFormElement)) return;
		busy = true;
		try {
			const s = await api.setNotificationSettings({ delay_minutes: minutes });
			current = s;
			minutes = s.delay_minutes;
			saved = `Saved: notifications are sent ${minutes} minute${minutes === 1 ? '' : 's'} after the page.`;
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
	<p class="note">How late notifications are sent to phones and browsers. Who can have them is on the <a href="/admin/features">Features</a> page.</p>
	{#if error}<p class="error" role="alert">{error}</p>{/if}
	{#if current}
		<FormSummary check={fc} />
		<form novalidate onsubmit={save} oninput={fc.cleared}>
			<label class="field"
				><span>Delay in minutes <span class="required">required</span></span>
				<input id="notify-delay" type="number" bind:value={minutes} min={MIN} max={MAX} step="1" required disabled={busy} aria-invalid={fc.invalid('notify-delay')} aria-describedby={fc.describedBy('notify-delay', 'notify-delay-hint')} />
			</label>
			<FieldError check={fc} id="notify-delay" />
			<p class="hint" id="notify-delay-hint">
				Between {MIN} and {MAX}, after the page, large events too, so nobody relies on them for turnout. The default is 1. Notifications already waiting keep the delay they had.
			</p>
			<button type="submit" disabled={busy || minutes === current.delay_minutes}>Save</button>
		</form>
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
	.hint {
		margin: var(--space-2xs) 0 var(--space-lg);
	}
	.field {
		display: flex;
		flex-direction: column;
		align-items: flex-start;
		gap: var(--space-3xs);
		font-size: var(--text-sm);
	}
	.field input {
		width: var(--field-narrow);
	}
	.error {
		color: var(--danger-text);
	}
</style>
