<script lang="ts">
	// R93b: one box finds what can be added by its capcode, name or agency.
	// Add takes one tap, except for a busy one, and the results stay put so
	// several can be added in one visit. A whole range is never offered.
	import { onMount } from 'svelte';
	import { api, type FoundNotification, type NotificationSearch } from './api.ts';
	import Callout from './Callout.svelte';
	import Icon from './Icon.svelte';
	import { busy, rate, sentence } from './notifications.ts';
	import Sheet from './Sheet.svelte';

	let { admin, onadded, onclose }: { admin: boolean; onadded: () => void; onclose: () => void } = $props();

	let text = $state('');
	let found: NotificationSearch | undefined = $state();
	/** What found was found for. */
	let asked = $state('');
	let error = $state('');
	let status = $state('');
	let added: string[] = $state([]);
	let asking = $state('');
	let saving = $state('');
	let input: HTMLInputElement;
	let timer: ReturnType<typeof setTimeout> | undefined;
	let turn = 0;

	const key = (f: FoundNotification) => (f.alias_id === null ? `c${f.capcode}` : `a${f.alias_id}`);
	const focused = (el: HTMLElement) => el.focus();

	// After the dialog's own onMount, which opens it.
	onMount(() => input.focus());

	function typed() {
		clearTimeout(timer);
		timer = setTimeout(find, 250);
	}

	async function find() {
		clearTimeout(timer);
		const q = text.trim();
		const mine = ++turn;
		asking = error = '';
		if (!q) {
			found = undefined;
			status = '';
			return;
		}
		try {
			const r = await api.findNotifications(q);
			if (mine !== turn) return;
			found = r;
			asked = q;
			status = r.results.length === 0 ? '' : `${r.total} found.`;
		} catch (err) {
			if (mine === turn) error = (err as Error).message;
		}
	}

	async function add(f: FoundNotification, anyway = false) {
		error = '';
		if (busy(f.per_day) && !anyway) {
			asking = key(f);
			return;
		}
		saving = key(f);
		try {
			await api.addNotification(f.alias_id === null ? { capcode: f.capcode } : { alias_id: f.alias_id });
			added.push(key(f));
			asking = '';
			status = `Added ${f.name}.`;
			// The button that was pressed is gone.
			input.focus({ preventScroll: true });
			onadded();
		} catch (err) {
			error = (err as Error).message;
		} finally {
			saving = '';
		}
	}
</script>

<Sheet title="Add notifications" full {onclose}>
	{#snippet action(close)}
		<button type="button" class={{ secondary: added.length === 0 }} onclick={close}>Done</button>
	{/snippet}
	<form
		onsubmit={(e) => {
			e.preventDefault();
			void find();
		}}
	>
		<label for="notify-find">Capcode, name or agency</label>
		<div class="box">
			<Icon name="search" />
			<input id="notify-find" type="text" bind:this={input} bind:value={text} oninput={typed} autocomplete="off" autocapitalize="off" spellcheck="false" enterkeyhint="search" maxlength="80" />
			{#if text}
				<button
					class="ghost"
					type="button"
					aria-label="Clear"
					onclick={() => {
						text = '';
						void find();
						input.focus();
					}}><Icon name="close" /></button
				>
			{/if}
		</div>
	</form>
	{#if error}<p class="error" role="alert">{error}</p>{/if}
	<p class="visually-hidden" role="status">{status}</p>
	{#if found && found.results.length > 0}
		<ul data-testid="notify-found">
			{#each found.results as f (key(f))}
				{const k = $derived(key(f))}
				<li>
					<div class="what">
						<strong>{f.name}</strong>
						<small>{f.range ? `Capcode in ${f.range}` : f.agency ? `${f.capcode} · ${f.agency}` : f.capcode}</small>
						{#if busy(f.per_day)}
							<small class="hot"><Icon name="warning" />Busy: {rate(f.per_day)} last week</small>
						{:else}
							<small>{sentence(rate(f.per_day))} last week</small>
						{/if}
					</div>
					{#if added.includes(k)}
						<span class="done"><Icon name="check" />Added</span>
					{:else if f.entry_id !== null}
						<span class="done"><Icon name="check" />On your list</span>
					{:else if asking !== k}
						<button type="button" class="secondary" aria-label="Add {f.name}" disabled={saving === k} onclick={() => add(f)}><Icon name="add" />Add</button>
					{/if}
					{#if asking === k}
						<div class="ask" role="group" aria-label="Add {f.name}?">
							<Callout icon="warning" warn><strong>That's a lot of notifications.</strong> You could add only the brigades you need.</Callout>
							<div class="foot">
								<button type="button" class="secondary" {@attach focused} disabled={saving === k} onclick={() => add(f, true)}>Add anyway</button>
								<button
									type="button"
									class="ghost"
									onclick={() => {
										asking = '';
										input.focus({ preventScroll: true });
									}}>Don't add</button
								>
							</div>
						</div>
					{/if}
				</li>
			{/each}
		</ul>
		{#if found.total > found.results.length}
			<p class="muted">The first {found.results.length} of {found.total}. Keep typing to find the one you want.</p>
		{/if}
	{/if}
	{#if found?.no_alias}
		<div class="none">
			<p role="status"><strong>{found.no_alias} has no alias</strong></p>
			<p class="muted">It can be added here once it has one. {admin ? '' : 'An admin looks at each request.'}</p>
			<a class="button secondary" href={admin ? `/admin/aliases?add=${found.no_alias}` : `/requests?pattern=${found.no_alias}`}>{admin ? 'Add an alias' : 'Request an alias'}</a>
		</div>
	{:else if found && found.results.length === 0}
		<div class="none" role="status">
			<p><strong>Nothing found for “{asked}”</strong></p>
			<p class="muted">Try part of a name, a capcode such as 0100042, or an agency.</p>
		</div>
	{/if}
</Sheet>

<style>
	label {
		display: block;
		margin-bottom: var(--space-2xs);
		font-weight: var(--weight-strong);
	}
	.box {
		display: flex;
		align-items: center;
		gap: var(--space-sm);
		padding-left: var(--space-md);
		background: var(--surface);
		border: var(--border-width) solid var(--control-border);
		border-radius: var(--radius);
	}
	.box:focus-within {
		outline: var(--focus-width) solid var(--focus);
		outline-offset: var(--focus-offset);
	}
	.box > :global(svg) {
		flex: none;
	}
	input {
		flex: 1;
		min-width: 0;
		border: 0;
		background: transparent;
		outline: none;
	}
	ul {
		margin: 0;
		padding: 0;
		list-style: none;
		background: var(--surface);
		border: var(--border-width) solid var(--border);
		border-radius: var(--radius);
	}
	li {
		display: grid;
		grid-template-columns: minmax(0, 1fr) auto;
		align-items: center;
		gap: 0 var(--space-sm);
		padding: var(--space-sm) var(--space-md);
	}
	li + li {
		border-top: var(--border-width) solid var(--border);
	}
	.what {
		overflow-wrap: anywhere;
	}
	.what strong {
		font-weight: var(--weight-strong);
	}
	.what small {
		display: block;
		color: var(--muted);
		font-size: var(--text-sm);
	}
	.what .hot {
		display: flex;
		align-items: center;
		gap: var(--space-2xs);
		width: fit-content;
		padding: var(--badge-pad-y) var(--badge-pad-x);
		border-radius: var(--radius-badge);
		background: var(--warn-bg);
		color: var(--warn-fg);
	}
	.done {
		display: inline-flex;
		align-items: center;
		gap: var(--space-2xs);
		min-height: var(--target);
		color: var(--ok-fg);
		font-weight: var(--weight-strong);
	}
	.ask {
		grid-column: 1 / -1;
		margin-top: var(--space-sm);
	}
	.foot {
		display: flex;
		flex-wrap: wrap;
		gap: var(--space-sm);
		margin-top: var(--space-sm);
	}
	.none {
		display: grid;
		justify-items: start;
		gap: var(--space-2xs);
		padding: var(--space-lg);
		background: var(--surface);
		border: var(--border-width) solid var(--border);
		border-radius: var(--radius);
	}
	.none p {
		margin: 0;
		overflow-wrap: anywhere;
	}
	.none a {
		margin-top: var(--space-sm);
	}
	.muted {
		margin: 0;
		color: var(--muted);
		font-size: var(--text-sm);
	}
	.error {
		margin: 0;
		color: var(--danger-text);
	}
</style>
