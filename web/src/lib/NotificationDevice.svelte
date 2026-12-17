<script lang="ts">
	// R93a: turning on this phone or browser. It says what will come, and that
	// it's late on purpose, before the browser asks its own question. In an
	// iPhone's or iPad's browser it says how to get onto the home screen first;
	// where notifications are blocked, only the person can allow them, so it
	// says where.
	import Callout from './Callout.svelte';
	import Icon from './Icon.svelte';
	import { late, rate, sentence } from './notifications.ts';
	import { android, apple, installed, support, turnOn, type Support } from './push.ts';
	import Sheet from './Sheet.svelte';

	let {
		device,
		publicKey,
		perDay,
		delay,
		onon,
		onclose
	}: { device: 'phone' | 'browser'; publicKey: string; perDay: number; delay: number; onon: () => void; onclose: () => void } = $props();

	const model = /iPhone/.test(navigator.userAgent) ? 'iPhone' : 'iPad';
	let can: Support = $state(support());
	let waiting = $state(false);
	let error = $state('');

	async function start() {
		waiting = true;
		error = '';
		try {
			const answer = await turnOn(publicKey);
			if (answer === 'on') onon();
			else if (answer === 'blocked') can = 'blocked';
			else error = `You didn't choose Allow, so nothing is sent to this ${device} yet.`;
		} catch (err) {
			error = `It couldn't be turned on. ${(err as Error).message}`;
		} finally {
			waiting = false;
		}
	}

	function again() {
		can = support();
		if (can === 'ok') void start();
		else error = "They're still blocked.";
	}
</script>

{#if can === 'home-screen'}
	<Sheet title="Add it to your home screen first" {onclose}>
		<p>An {model} only lets apps on the home screen send notifications. You do this once.</p>
		<ol>
			<li><div>Tap <strong>Share</strong> <Icon name="share" /> in Safari. If you can't see it, tap <Icon name="more" /> first.</div></li>
			<li><div>Tap <strong>Add to Home Screen</strong> <Icon name="homescreen" />, then <strong>Add</strong>.</div></li>
			<li><div>Open PagerArchive from your home screen and sign in.</div></li>
			<li><div>Go to <strong>Notifications</strong> and turn on this {device}.</div></li>
		</ol>
		<p class="muted">Your list is saved to your account, so it will be there.</p>
	</Sheet>
{:else}
	<Sheet title="Turn on this {device}" {onclose}>
		{#if can === 'none'}
			<Callout icon="belloff" warn>
				<strong>This browser can't show notifications.</strong>
				{apple() ? 'It needs iOS or iPadOS 16.4 or later.' : 'Try an up-to-date Chrome, Edge, Firefox or Safari, and not a private window.'}
			</Callout>
			<p class="muted">Your list is saved to your account, so it will be there on another device.</p>
		{:else if can === 'blocked'}
			<Callout icon="belloff" warn
				><strong>Notifications are blocked for PagerArchive.</strong> Only you can allow them, in your {installed() ? "device's" : "browser's"} settings.</Callout
			>
			<ol>
				{#if apple()}
					<li><div>Open your device's <strong>Settings</strong>, then <strong>Notifications</strong>.</div></li>
					<li><div>Find <strong>PagerArchive</strong> and turn on <strong>Allow Notifications</strong>.</div></li>
				{:else if android() && installed()}
					<li><div>Press and hold PagerArchive's icon, then tap <strong>App info</strong>.</div></li>
					<li><div>Tap <strong>Notifications</strong> and turn them on.</div></li>
				{:else if android()}
					<li><div>Tap the icon beside the web address.</div></li>
					<li><div>Tap <strong>Permissions</strong>, then turn on <strong>Notifications</strong>.</div></li>
				{:else}
					<li><div>Select the icon beside the web address.</div></li>
					<li><div>Find <strong>Notifications</strong>, there or in the site's settings, and allow them.</div></li>
				{/if}
				<li><div>Come back here and try again.</div></li>
			</ol>
			{#if error}<p class="error" role="alert">{error}</p>{/if}
			<button type="button" class="wide" disabled={waiting} onclick={again}>Try again</button>
		{:else}
			<ul>
				<li>
					<Icon name="notifications" />
					<div><strong>New jobs for the aliases on your list</strong><br /><span class="muted">Emergency only, and once for each job.</span></div>
				</li>
				<li>
					<Icon name="reports" />
					<div><strong>{sentence(rate(perDay))}</strong><br /><span class="muted">What your list would have sent last week.</span></div>
				</li>
			</ul>
			<Callout icon="late"><strong>Sent {late(delay)} late on purpose.</strong> For turnout, use your pager or your brigade's alerting app.</Callout>
			{#if error}<p class="error" role="alert">{error}</p>{/if}
			<button type="button" class="wide" disabled={waiting} onclick={start}>{waiting ? 'Waiting for your answer…' : 'Turn on notifications'}</button>
			<p class="muted">Your {device} asks next. Choose Allow.</p>
		{/if}
	</Sheet>
{/if}

<style>
	p {
		margin: 0;
	}
	ul,
	ol {
		display: grid;
		gap: var(--space-md);
		margin: 0;
		padding: 0;
		list-style: none;
	}
	li {
		display: flex;
		gap: var(--space-md);
	}
	ul :global(svg) {
		flex: none;
		width: var(--icon-size-large);
		height: var(--icon-size-large);
		color: var(--muted);
	}
	ol {
		counter-reset: step;
	}
	ol li {
		counter-increment: step;
	}
	ol li::before {
		content: counter(step);
		flex: none;
		display: grid;
		place-items: center;
		width: var(--avatar-size);
		height: var(--avatar-size);
		border-radius: var(--radius-round);
		background: var(--accent-soft);
		color: var(--accent-soft-fg);
		font-weight: var(--weight-strong);
	}
	ol div {
		padding-top: var(--space-2xs);
	}
	ol :global(svg) {
		vertical-align: text-bottom;
	}
	strong {
		font-weight: var(--weight-strong);
	}
	.wide {
		width: 100%;
		justify-content: center;
	}
	.muted {
		color: var(--muted);
		font-size: var(--text-sm);
	}
	.error {
		color: var(--danger-text);
	}
</style>
