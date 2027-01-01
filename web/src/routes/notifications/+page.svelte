<script lang="ts">
	// R93-R93i (ADR 0069): the one place notifications are chosen. The list is
	// the account's; the switch at the top is this phone's or browser's alone.
	import { api, type NotificationEntry, type Notifications } from '#lib/api.ts';
	import Callout from '#lib/Callout.svelte';
	import Icon from '#lib/Icon.svelte';
	import NotificationAdd from '#lib/NotificationAdd.svelte';
	import NotificationDevice from '#lib/NotificationDevice.svelte';
	import { busy, late, rate, sentence, types } from '#lib/notifications.ts';
	import { reallyOn, turnOff } from '#lib/push.ts';
	import { screen } from '#lib/screen.svelte.ts';
	import Sheet from '#lib/Sheet.svelte';
	import Switch from '#lib/Switch.svelte';

	let { data } = $props();
	let list: Notifications | undefined = $state();
	let on = $state(false);
	let admin = $state(false);
	let error = $state('');
	let status = $state('');
	let removed: NotificationEntry | undefined = $state();
	let sheet: 'add' | 'device' | undefined = $state();
	let openId: number | undefined = $state();
	/** The entry whose filter by event type is open (R93j). */
	let filterId: number | undefined = $state();
	let working = $state(false);
	/** Something was added to a list that had nothing on it. */
	let first = false;

	const device = $derived(screen.phone ? 'phone' : 'browser');
	const open = $derived(list?.entries.find((e) => e.id === openId));
	const filtering = $derived(list?.entries.find((e) => e.id === filterId));

	const load = async () => (list = await api.notifications());

	async function start(n: Notifications | undefined, failed = '') {
		error = failed;
		if (!n) return;
		try {
			admin = (await api.me()).role === 'admin';
			if (n.enabled) on = await reallyOn(n);
			list = n;
		} catch (err) {
			error = (err as Error).message;
		}
	}
	// svelte-ignore state_referenced_locally (the page as it opened; what changes it reads again)
	void start(data.given, data.failed);

	/** Makes a change, then shows the list as it is now. */
	async function act(change: () => Promise<unknown>, done = ''): Promise<boolean> {
		error = status = '';
		removed = undefined;
		working = true;
		try {
			await change();
			await load();
			status = done;
			return true;
		} catch (err) {
			error = (err as Error).message;
			return false;
		} finally {
			working = false;
		}
	}

	const pause = (e: NotificationEntry) => act(() => api.pauseNotification(e.id, !e.paused));

	/** Ticks or unticks one event category on an entry, saved at once as the switches are (R93j). */
	const tick = (e: NotificationEntry, category: string, on: boolean) =>
		act(() => api.filterNotification(e.id, on ? e.categories_off.filter((c) => c !== category) : [...e.categories_off, category]));

	async function remove(e: NotificationEntry) {
		openId = undefined;
		if (await act(() => api.removeNotification(e.id))) removed = e;
	}

	const undo = (e: NotificationEntry) =>
		act(() => api.addNotification({ ...(e.alias_id === null ? { capcode: e.capcode } : { alias_id: e.alias_id }), paused: e.paused, categories_off: e.categories_off }), `${e.name} is back on your list.`);

	async function toggleDevice() {
		if (!on) sheet = 'device';
		else if (await act(turnOff, `Nothing more is sent to this ${device}.`)) on = false;
	}

	function added() {
		if (list?.entries.length === 0) first = true;
		removed = undefined;
		load().catch((err) => (error = (err as Error).message));
	}
</script>

<svelte:head><title>Notifications · PagerArchive</title></svelte:head>

{#snippet addButton()}
	<button type="button" aria-label="Add notifications" onclick={() => ((first = false), (sheet = 'add'))}><Icon name="add" />Add</button>
{/snippet}

{#snippet filter(e: NotificationEntry)}
	{#if list && list.categories.length > 0}
		<button type="button" class={['types', { some: e.categories_off.length > 0 }]} disabled={working} aria-label="{types(e.categories_off, list.categories)}, {e.name}"
			onclick={() => (filterId = e.id)}><Icon name="filter" />{types(e.categories_off, list.categories)}</button
		>
	{/if}
{/snippet}

{#snippet hot(e: NotificationEntry)}
	<span class="hot"><Icon name="warning" />Busy: {rate(e.per_day)}</span>
{/snippet}

<div class="page">
	<div class="title">
		<h1>Notifications</h1>
		{#if list?.enabled && list.entries.length > 0}{@render addButton()}{/if}
	</div>
	{#if error}<p class="error" role="alert">{error}</p>{/if}
	{#if list && !list.enabled}
		<p role="status">Notifications are off on this server until its operator sets INTEGRATION_SECRETS_KEY.</p>
	{:else if list}
		<Callout icon="late"><strong>Sent {late(list.delay_minutes)} late on purpose.</strong> For turnout, use your pager or your brigade's alerting app.</Callout>
		{#if list.removed.length > 0}
			<div class="notice" data-testid="notify-removed">
				<Callout icon="warning" warn
					><strong>Taken off your list: {list.removed.join(', ')}.</strong>
					{list.removed.length === 1 ? 'Its alias was' : 'Their aliases were'} deleted, so nothing is sent for {list.removed.length === 1 ? 'it' : 'them'} now.</Callout
				>
				<button type="button" class="secondary" disabled={working} onclick={() => act(() => api.clearRemovedNotifications())}>OK</button>
			</div>
		{/if}
		<div class={['undo', { 'visually-hidden': !removed }]}>
			<p role="status">{removed ? `Removed ${removed.name}.` : status}</p>
			{#if removed}{const e = $derived(removed)}<button type="button" class="secondary" disabled={working} onclick={() => undo(e)}>Undo</button>{/if}
		</div>

		<div class="box row">
			<div>
				<h2>On this {device}</h2>
				{#if !on}<small>Nothing is sent here until you turn it on.</small>{/if}
			</div>
			<Switch {on} name="On this {device}" disabled={working} onclick={toggleDevice} />
		</div>

		<div class="box">
			<div class="row">
				<div>
					<h2>Large events</h2>
					<small>Once for each event. {list.large_events_last_week || 'None'} last week.</small>
				</div>
				<Switch on={list.large_events} name="Large events" disabled={working} onclick={() => act(() => api.setLargeEventNotifications(!list?.large_events))} />
			</div>
			{#if list.entries.length > 0 && screen.phone}
				<ul data-testid="notify-list">
					{#each list.entries as e (e.id)}
						<li class="row">
							<div>
								<button type="button" class="name" onclick={() => (openId = e.id)}>{e.name}</button>
								{#if busy(e.per_day)}
									<small>{e.range ? `In ${e.range}` : e.capcode}</small>
									{@render hot(e)}
								{:else}
									<small>{e.range ? `In ${e.range}` : e.capcode} · {e.per_day === 0 ? 'none last week' : rate(e.per_day)}</small>
								{/if}
								{@render filter(e)}
							</div>
							<Switch on={!e.paused} off="Paused" name={e.name} disabled={working} onclick={() => pause(e)} />
						</li>
					{/each}
				</ul>
			{:else if list.entries.length > 0}
				<table data-testid="notify-list">
					<thead>
						<tr><th scope="col">Alias</th><th scope="col">Capcode</th><th scope="col">Agency</th><th scope="col">Last week</th><th scope="col">Notifications</th></tr>
					</thead>
					<tbody>
						{#each list.entries as e (e.id)}
							<tr>
								<th scope="row">
									<button type="button" class="name" onclick={() => (openId = e.id)}>{e.name}</button>
									{#if e.range}<small>In {e.range}</small>{/if}
									{@render filter(e)}
								</th>
								<td class="mono">{e.capcode}</td>
								<td>{e.agency ?? ''}</td>
								<td>{#if busy(e.per_day)}{@render hot(e)}{:else}{sentence(rate(e.per_day))}{/if}</td>
								<td><Switch on={!e.paused} off="Paused" name={e.name} disabled={working} onclick={() => pause(e)} /></td>
							</tr>
						{/each}
					</tbody>
				</table>
			{/if}
		</div>
		{#if list.entries.length === 0}
			<div class="box empty">
				<p>You have no aliases here yet. Look one up by its capcode, name or agency.</p>
				{@render addButton()}
			</div>
		{/if}
	{/if}
</div>

{#if sheet === 'add'}
	<NotificationAdd {admin} onadded={added} onclose={() => (sheet = first && !on ? 'device' : undefined)} />
{:else if sheet === 'device' && list}
	<NotificationDevice
		{device}
		publicKey={list.public_key ?? ''}
		perDay={list.per_day}
		delay={list.delay_minutes}
		onon={() => {
			on = true;
			sheet = undefined;
			status = `Notifications are on for this ${device}.`;
		}}
		onclose={() => (sheet = undefined)}
	/>
{:else if filtering && list}
	{const e = $derived(filtering)}
	{const all = $derived(list.categories)}
	<Sheet title="Event types: {e.name}" onclose={() => (filterId = undefined)}>
		{#if error}<p class="error" role="alert">{error}</p>{/if}
		<fieldset class="ticks" data-testid="notify-types">
			<legend><Icon name="filter" />{types(e.categories_off, all)}</legend>
			{#each all as c (c)}
				<label class="tick"><input type="checkbox" checked={!e.categories_off.includes(c)} disabled={working} onchange={(ev) => tick(e, c, ev.currentTarget.checked)} />{c}</label>
			{/each}
		</fieldset>
		<Callout icon="help">Ticked types are sent. A page with no event type, or one not in these, is always sent. Still once for each job: a job sends at its first page of a ticked type.</Callout>
		<div class="foot">
			{#if e.categories_off.length > 0}
				<button type="button" class="secondary" disabled={working} onclick={() => act(() => api.filterNotification(e.id, []))}><Icon name="check" />Tick all</button>
			{/if}
		</div>
	</Sheet>
{:else if open}
	{const e = $derived(open)}
	<Sheet title={e.name} onclose={() => (openId = undefined)}>
		{#if busy(e.per_day)}
			<Callout icon="warning" warn><strong>This one is busy.</strong> For fewer, add only the brigades you need, then remove this one.</Callout>
		{/if}
		{#if error}<p class="error" role="alert">{error}</p>{/if}
		<dl>
			<dt>Capcode</dt>
			<dd class="mono">{e.capcode}</dd>
			{#if e.range}
				<dt>In</dt>
				<dd>{e.range}</dd>
			{/if}
			{#if e.agency}
				<dt>Agency</dt>
				<dd>{e.agency}</dd>
			{/if}
			<dt>Last week</dt>
			<dd>{sentence(rate(e.per_day))}</dd>
		</dl>
		<div class="apart"><strong>Notifications</strong><Switch on={!e.paused} off="Paused" name="Notifications" disabled={working} onclick={() => pause(e)} /></div>
		<small>Emergency only, and once for each job.</small>
		<div class="foot">
			<button type="button" class="secondary" disabled={working} onclick={() => remove(e)}><Icon name="remove" />Remove</button>
			<a href={e.alias_id === null ? `/capcodes/${e.capcode}` : `/aliases/${e.alias_id}`}>See its messages</a>
		</div>
	</Sheet>
{/if}

<style>
	.page {
		display: grid;
		gap: var(--space-md);
		max-width: var(--measure-wide);
		padding: var(--space-md) 0 var(--space-lg);
	}
	.title {
		display: flex;
		align-items: center;
		justify-content: space-between;
		gap: var(--space-md);
		min-height: var(--target);
	}
	h1,
	h2,
	p {
		margin: 0;
	}
	h1 {
		font-size: var(--text-xl);
	}
	h2 {
		font-size: var(--text-base);
		font-weight: var(--weight-strong);
	}
	small {
		display: block;
		color: var(--muted);
		font-size: var(--text-sm);
		font-weight: var(--weight-normal);
	}
	.box {
		background: var(--surface);
		border: var(--border-width) solid var(--border);
		border-radius: var(--radius);
	}
	.row {
		display: grid;
		grid-template-columns: minmax(0, 1fr) auto;
		align-items: center;
		gap: var(--space-sm);
		padding: var(--space-sm) var(--space-md);
		overflow-wrap: anywhere;
	}
	ul {
		margin: 0;
		padding: 0;
		list-style: none;
	}
	li {
		border-top: var(--border-width) solid var(--border);
	}
	.name {
		min-width: 0;
		padding: 0;
		border: 0;
		background: transparent;
		color: var(--accent);
		font-weight: var(--weight-strong);
		text-align: left;
		text-decoration: underline;
		overflow-wrap: anywhere;
		white-space: normal;
	}
	.name:hover,
	.name:active {
		background: transparent;
	}
	table {
		width: 100%;
		border-collapse: collapse;
	}
	th,
	td {
		padding: var(--space-2xs) var(--space-md);
		border-top: var(--border-width) solid var(--border);
		text-align: left;
		overflow-wrap: anywhere;
	}
	thead th {
		padding-block: var(--space-sm);
		color: var(--muted);
		font-size: var(--text-sm);
		font-weight: var(--weight-normal);
	}
	th:last-child,
	td:last-child {
		/* As wide as the switches above, so they line up. */
		width: calc(var(--label-min) + 2 * var(--space-md));
	}
	.hot {
		display: inline-flex;
		align-items: center;
		gap: var(--space-2xs);
		padding: var(--badge-pad-y) var(--badge-pad-x);
		border-radius: var(--radius-badge);
		background: var(--warn-bg);
		color: var(--warn-fg);
		font-size: var(--text-sm);
	}
	/* An entry's filter (R93j): its state at a glance, and a whole target to
	   tap. Accented while something is unticked. */
	.types {
		display: flex;
		width: fit-content;
		justify-content: flex-start;
		gap: var(--space-2xs);
		min-height: var(--target);
		padding: 0 var(--space-sm);
		margin-left: calc(-1 * var(--space-sm));
		border: 0;
		background: transparent;
		color: var(--muted);
		font-size: var(--text-sm);
		font-weight: var(--weight-normal);
		white-space: normal;
		text-align: left;
	}
	.types.some {
		color: var(--accent);
		font-weight: var(--weight-strong);
	}
	.types:hover,
	.types:active {
		background: var(--surface-2);
	}
	.ticks {
		display: grid;
		margin: 0;
		padding: 0;
		border: 0;
	}
	.ticks legend {
		display: flex;
		align-items: center;
		gap: var(--space-2xs);
		padding: 0;
		margin-bottom: var(--space-xs);
		font-weight: var(--weight-strong);
	}
	.tick {
		display: flex;
		align-items: center;
		gap: var(--space-sm);
		min-height: var(--target);
		border-top: var(--border-width) solid var(--border);
		overflow-wrap: anywhere;
	}
	.mono {
		font-family: var(--font-mono);
		font-size: var(--text-sm);
	}
	.empty,
	.notice {
		display: grid;
		justify-items: start;
		gap: var(--space-md);
	}
	.empty {
		padding: var(--space-lg);
	}
	.undo,
	.foot,
	.apart {
		display: flex;
		align-items: center;
		gap: var(--space-sm) var(--space-lg);
	}
	.undo,
	.foot {
		flex-wrap: wrap;
	}
	.apart {
		justify-content: space-between;
	}
	.apart strong {
		font-weight: var(--weight-strong);
	}
	dl {
		display: grid;
		grid-template-columns: max-content 1fr;
		gap: var(--space-xs) var(--space-3xl);
		margin: 0;
	}
	dt {
		color: var(--muted);
	}
	dd {
		margin: 0;
		overflow-wrap: anywhere;
	}
	.error {
		color: var(--danger-text);
	}
</style>
