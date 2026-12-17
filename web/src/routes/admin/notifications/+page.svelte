<script lang="ts">
	// R93h: who notifications are for, admins only until one opens them to
	// everyone. R93c: how long after the page one is sent, never 0, so nobody
	// relies on one for turnout (both owner, 2026-12-17).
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
	let audience = $state(given?.audience ?? 'admins');
	let error = $state(failed ?? '');
	let saved = $state('');
	let busy = $state(false);

	async function save(e: SubmitEvent) {
		e.preventDefault();
		error = saved = '';
		if (!fc.check(e.currentTarget as HTMLFormElement)) return;
		busy = true;
		try {
			const s = await api.setNotificationSettings({ delay_minutes: minutes, audience });
			current = s;
			minutes = s.delay_minutes;
			audience = s.audience;
			saved = `Saved: notifications are for ${audience === 'everyone' ? 'everyone' : 'admins only'}, sent ${minutes} minute${minutes === 1 ? '' : 's'} after the page.`;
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
	<p class="note">Who can have notifications on their phone or browser, and how late they're sent.</p>
	{#if error}<p class="error" role="alert">{error}</p>{/if}
	{#if current}
		<FormSummary check={fc} />
		<form novalidate onsubmit={save} oninput={fc.cleared}>
			<fieldset aria-describedby="notify-audience-hint">
				<legend>Who can use them</legend>
				<label class="check"><input type="radio" bind:group={audience} value="admins" disabled={busy} /> Admins only</label>
				<label class="check"><input type="radio" bind:group={audience} value="everyone" disabled={busy} /> Everyone</label>
			</fieldset>
			<p class="hint" id="notify-audience-hint">
				While it's admins only, nobody else sees that the app has notifications, or is sent any. Going back to admins only stops everyone else's at once, and keeps their lists and
				devices for when you open it again.
			</p>
			<label class="field"
				><span>Delay in minutes <span class="required">required</span></span>
				<input id="notify-delay" type="number" bind:value={minutes} min={MIN} max={MAX} step="1" required disabled={busy} aria-invalid={fc.invalid('notify-delay')} aria-describedby={fc.describedBy('notify-delay', 'notify-delay-hint')} />
			</label>
			<FieldError check={fc} id="notify-delay" />
			<p class="hint" id="notify-delay-hint">
				Between {MIN} and {MAX}, after the page, large events too, so nobody relies on them for turnout. The default is 1. Notifications already waiting keep the delay they had.
			</p>
			<button type="submit" disabled={busy || (minutes === current.delay_minutes && audience === current.audience)}>Save</button>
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
	fieldset {
		display: flex;
		flex-direction: column;
		align-items: flex-start;
		gap: var(--space-xs);
		min-width: 0;
		margin: var(--space-md) 0 0;
		padding: 0;
		border: 0;
	}
	legend {
		padding: 0 0 var(--space-xs);
		font-size: var(--text-sm);
	}
	.check {
		display: inline-flex;
		align-items: baseline;
		gap: var(--space-xs);
	}
	.check input {
		flex: none;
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
	/* A phone (R81) or a finger: each choice is a whole target to tap (R82c). */
	@media (max-width: 47.99rem), (pointer: coarse) {
		fieldset {
			gap: 0;
		}
		.check {
			min-height: var(--target);
			align-items: center;
		}
	}
</style>
