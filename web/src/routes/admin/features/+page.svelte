<script lang="ts">
	// R94 (owner, 2026-12-17; ADR 0070): each feature being tried out, and
	// who can see it: Off, Admins, Chosen testers or Everyone. One choice,
	// saved at once, working straight away. The features are declared in the
	// code (internal/features), so nobody makes one up here.
	import { api, type FeatureAccess, type FeatureState, type UserRow } from '#lib/api.ts';
	import Icon from '#lib/Icon.svelte';

	const choices: { access: FeatureAccess; label: string; says: string }[] = [
		{ access: 'off', label: 'Off', says: 'Nobody sees it, admins included.' },
		{ access: 'admins', label: 'Admins', says: 'Only admins see it.' },
		{ access: 'testers', label: 'Chosen testers', says: 'Admins, and the people chosen below.' },
		{ access: 'everyone', label: 'Everyone', says: 'Everyone signed in sees it.' }
	];
	const says = (a: FeatureAccess) => choices.find((c) => c.access === a)?.says ?? '';
	const labelOf = (a: FeatureAccess) => choices.find((c) => c.access === a)?.label ?? a;

	let list: FeatureState[] | undefined = $state();
	let error = $state('');
	/** Each feature's own message: saved, or what went wrong. */
	let status: Record<string, string> = $state({});
	let failed: Record<string, string> = $state({});
	let saving = $state('');
	api
		.features()
		.then((fs) => (list = fs))
		.catch((e) => (error = (e as Error).message));

	// The app's people, to choose testers from: asked for once, when needed.
	let people: UserRow[] | undefined = $state();
	let peopleFailed = $state('');
	let find: Record<string, string> = $state({});
	$effect(() => {
		if (people || peopleFailed || !list?.some((f) => f.access === 'testers')) return;
		api
			.users()
			.then((us) => (people = us))
			.catch((e) => (peopleFailed = (e as Error).message));
	});
	const nameOf = (u: UserRow) => u.name || u.email;
	/** Who can be chosen for f and matches what's typed: active people, not admins (who always count) or those chosen already. */
	function matches(f: FeatureState, text: string): UserRow[] {
		const q = text.trim().toLowerCase();
		if (!q || !people) return [];
		const chosen = new Set((f.testers ?? []).map((t) => t.id));
		return people
			.filter((u) => u.status === 'active' && !u.service_account && u.role !== 'admin' && !chosen.has(u.id))
			.filter((u) => nameOf(u).toLowerCase().includes(q) || u.email.toLowerCase().includes(q))
			.slice(0, 8);
	}

	function replace(f: FeatureState) {
		list = list?.map((x) => (x.key === f.key ? f : x));
	}

	async function choose(f: FeatureState, access: FeatureAccess) {
		if (access === f.access) return;
		saving = f.key;
		status[f.key] = failed[f.key] = '';
		try {
			const got = await api.setFeatureAccess(f.key, access);
			replace(got);
			status[f.key] = `Saved: ${got.name}, ${labelOf(got.access)}.`;
		} catch (e) {
			failed[f.key] = (e as Error).message;
		} finally {
			saving = '';
		}
	}

	async function addTester(f: FeatureState, u: UserRow) {
		saving = f.key;
		status[f.key] = failed[f.key] = '';
		try {
			replace(await api.addFeatureTester(f.key, u.id));
			find[f.key] = '';
			status[f.key] = `${nameOf(u)} can see ${f.name} now.`;
			document.getElementById(`find-${f.key}`)?.focus();
		} catch (e) {
			failed[f.key] = (e as Error).message;
		} finally {
			saving = '';
		}
	}

	async function removeTester(f: FeatureState, t: { id: number; name: string }) {
		saving = f.key;
		status[f.key] = failed[f.key] = '';
		try {
			replace(await api.removeFeatureTester(f.key, t.id));
			status[f.key] = `${t.name} can't see ${f.name} now, unless it's for everyone.`;
			document.getElementById(`find-${f.key}`)?.focus();
		} catch (e) {
			failed[f.key] = (e as Error).message;
		} finally {
			saving = '';
		}
	}
</script>

<svelte:head><title>Features · PagerArchive</title></svelte:head>

<div class="page">
	<h1>Features</h1>
	<p class="note">Features being tried out, and who can see each. A change works at once. Anyone it's hidden from sees no trace of it.</p>
	{#if error}<p class="error" role="alert">{error}</p>{/if}
	{#if list && list.length === 0}
		<div class="none" role="status">
			<p><strong>Nothing is being tried out</strong></p>
			<p class="muted">A new feature shows here while it's being tried out, and goes once it's open to everyone for good.</p>
		</div>
	{/if}
	{#each list ?? [] as f (f.key)}
		<section class="feature" aria-labelledby="name-{f.key}" data-testid="feature-{f.key}">
			<h2 id="name-{f.key}">{f.name}</h2>
			<p class="muted">{f.description}</p>
			<fieldset aria-describedby="says-{f.key}">
				<legend>Who can see it</legend>
				<div class="choices">
					{#each choices as c (c.access)}
						<label class="choice">
							<input type="radio" name="access-{f.key}" value={c.access} checked={f.access === c.access} disabled={saving === f.key} onchange={() => choose(f, c.access)} />
							<span class="mark" aria-hidden="true">{#if f.access === c.access}<Icon name="check" />{/if}</span>
							<span>{c.label}</span>
						</label>
					{/each}
				</div>
				<p class="muted says" id="says-{f.key}">{says(f.access)}</p>
			</fieldset>
			{#if f.access === 'testers'}
				<div class="testers">
					<h3 id="testers-{f.key}">Chosen testers</h3>
					{#if f.testers && f.testers.length > 0}
						<ul aria-labelledby="testers-{f.key}">
							{#each f.testers as t (t.id)}
								<li>
									<span class="who">{t.name}</span>
									<button type="button" class="ghost" aria-label="Remove {t.name}" disabled={saving === f.key} onclick={() => removeTester(f, t)}><Icon name="close" />Remove</button>
								</li>
							{/each}
						</ul>
					{:else}
						<p class="muted">Nobody chosen yet, so only admins see it.</p>
					{/if}
					<label class="find" for="find-{f.key}">Add a tester by name</label>
					<div class="box">
						<Icon name="search" />
						<input id="find-{f.key}" type="text" bind:value={find[f.key]} autocomplete="off" autocapitalize="off" spellcheck="false" maxlength="80" aria-describedby="find-hint-{f.key}" />
					</div>
					<p class="muted" id="find-hint-{f.key}">Admins always count among the testers, so they aren't offered.</p>
					{#if peopleFailed}<p class="error" role="alert">{peopleFailed}</p>{/if}
					{#if find[f.key]?.trim()}
						{const found = $derived(matches(f, find[f.key]))}
						{#if found.length > 0}
							<ul class="found" aria-label="People found">
								{#each found as u (u.id)}
									<li>
										<span class="who">{nameOf(u)}{#if u.name}<small>{u.email}</small>{/if}</span>
										<button type="button" class="secondary" aria-label="Add {nameOf(u)}" disabled={saving === f.key} onclick={() => addTester(f, u)}><Icon name="add" />Add</button>
									</li>
								{/each}
							</ul>
						{:else if people}
							<p class="muted">Nobody else matches “{find[f.key].trim()}”.</p>
						{/if}
					{/if}
				</div>
			{/if}
			{#if failed[f.key]}<p class="error" role="alert">{failed[f.key]}</p>{/if}
			<p class="saved" role="status">{status[f.key] ?? ''}</p>
		</section>
	{/each}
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
		margin: 0 0 var(--space-3xs);
	}
	h3 {
		font-size: var(--text-md);
		margin: 0 0 var(--space-xs);
	}
	.note,
	.muted {
		color: var(--muted);
		font-size: var(--text-sm);
	}
	.muted {
		margin: 0;
	}
	.feature,
	.none {
		margin-top: var(--space-lg);
		padding: var(--space-md) var(--space-lg);
		background: var(--surface);
		border: var(--border-width) solid var(--border);
		border-radius: var(--radius);
	}
	.none p {
		margin: 0;
	}
	fieldset {
		min-width: 0;
		margin: var(--space-md) 0 0;
		padding: 0;
		border: 0;
	}
	legend {
		padding: 0 0 var(--space-xs);
		font-size: var(--text-sm);
		font-weight: var(--weight-strong);
	}
	/* One row of four on a desktop, two by two on a phone. The choice is
	   told by a tick and a heavier edge as well as its colour (R82c). */
	.choices {
		display: grid;
		grid-template-columns: repeat(4, minmax(0, 1fr));
		gap: var(--space-xs);
	}
	.choice {
		position: relative;
		display: flex;
		align-items: center;
		justify-content: center;
		gap: var(--space-2xs);
		min-height: var(--target);
		padding: var(--space-2xs) var(--space-sm);
		border: var(--border-width) solid var(--control-border);
		border-radius: var(--radius-button);
		background: var(--bg);
		text-align: center;
		cursor: pointer;
	}
	.choice:hover {
		background: var(--hover);
	}
	.choice input {
		position: absolute;
		opacity: 0;
		inset: 0;
		margin: 0;
		cursor: pointer;
	}
	.choice:has(input:checked) {
		border: var(--border-width-strong) solid var(--accent);
		background: var(--accent-soft);
		color: var(--accent-soft-fg);
		font-weight: var(--weight-strong);
	}
	.choice:has(input:focus-visible) {
		outline: var(--focus-width) solid var(--focus);
		outline-offset: var(--focus-offset);
	}
	.choice:has(input:disabled) {
		opacity: var(--disabled-opacity);
		cursor: default;
	}
	.mark {
		display: inline-flex;
		flex: none;
	}
	.mark:empty {
		display: none;
	}
	.says {
		margin-top: var(--space-xs);
	}
	.testers {
		margin-top: var(--space-md);
		padding-top: var(--space-md);
		border-top: var(--border-width) solid var(--border);
	}
	ul {
		margin: 0 0 var(--space-md);
		padding: 0;
		list-style: none;
	}
	li {
		display: flex;
		align-items: center;
		justify-content: space-between;
		gap: var(--space-sm);
		min-height: var(--target);
	}
	li + li {
		border-top: var(--border-width) solid var(--border);
	}
	.who {
		min-width: 0;
		overflow-wrap: anywhere;
	}
	.who small {
		display: block;
		color: var(--muted);
		font-size: var(--text-sm);
	}
	li button {
		flex: none;
		min-height: var(--target);
	}
	.found {
		margin-top: var(--space-xs);
	}
	.find {
		display: block;
		margin-bottom: var(--space-2xs);
		font-size: var(--text-sm);
		font-weight: var(--weight-strong);
	}
	.box {
		display: flex;
		align-items: center;
		gap: var(--space-sm);
		max-width: var(--field-wide);
		min-height: var(--target);
		padding-left: var(--space-md);
		background: var(--bg);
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
	.box input {
		flex: 1;
		min-width: 0;
		border: 0;
		background: transparent;
		outline: none;
	}
	.box + .muted {
		margin-top: var(--space-2xs);
	}
	.saved {
		margin: var(--space-sm) 0 0;
		font-size: var(--text-sm);
	}
	.error {
		color: var(--danger-text);
	}
	@media (max-width: 47.99rem) {
		.feature {
			padding: var(--space-md);
		}
		.choices {
			grid-template-columns: repeat(2, minmax(0, 1fr));
		}
		.box {
			max-width: none;
		}
	}
</style>
