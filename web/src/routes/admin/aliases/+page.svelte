<script lang="ts">
	import { goto } from '$app/navigation';
	import { page } from '$app/state';
	import { api, type AdminAliasRow, type AliasRef, type SharedName } from '#lib/api.ts';
	import AliasForm from '#lib/AliasForm.svelte';

	// R53: every alias, searchable, with Add and Export (R58). ?add=<capcode>
	// opens Add for that capcode (from the capcode view).
	let q = $state('');
	let rows: AdminAliasRow[] | undefined = $state();
	let more = $state(false);
	let error = $state('');
	// What the alias page just did: a deletion, with counts (no names in URLs).
	const done = $derived.by(() => {
		const p = page.url.searchParams;
		if (!p.has('deleted')) return '';
		const n = (k: string) => Number(p.get(k)) || 0;
		const extra = [
			n('requests') ? `${n('requests')} waiting request${n('requests') === 1 ? '' : 's'} closed` : '',
			n('integrations') ? `${n('integrations')} integration${n('integrations') === 1 ? '' : 's'} updated` : ''
		].filter(Boolean);
		return `Alias deleted${extra.length ? `: ${extra.join(', ')}` : ''}.`;
	});
	let adding = $state(page.url.searchParams.has('add'));
	let timer: ReturnType<typeof setTimeout> | undefined;

	function load() {
		api
			.adminAliases(q.trim())
			.then((r) => ((rows = r.aliases), (more = r.more)))
			.catch((e) => (error = e.message));
	}
	load();

	// R27b: names several aliases share, ignoring letter case, from before
	// names had to be unique: each group once, and each alias's others.
	let shared: SharedName[] = $state([]);
	api
		.sharedNames()
		.then((s) => (shared = s))
		.catch(() => {});
	const sharing = $derived.by(() => {
		const others = new Map<number, AliasRef[]>();
		for (const g of shared) for (const a of g.aliases) others.set(a.id, g.aliases.filter((o) => o.id !== a.id));
		return others;
	});

	function typed() {
		clearTimeout(timer);
		timer = setTimeout(load, 250);
	}

	async function add(a: Parameters<typeof api.createAlias>[0]) {
		const r = await api.createAlias(a);
		goto(`/admin/aliases/${r.id}?added=1`);
	}
</script>

<svelte:head><title>Aliases · PagerArchive</title></svelte:head>

<h1>Aliases</h1>
<p class="status">
	Changes here take effect at once. Users ask for changes in <a href="/admin/requests">Alias requests</a>. Templates are in
	<a href="/admin/templates">Templates</a>. Aliases are imported with the PagerArchive PowerShell module.
</p>
{#if done}<p class="ok" role="status">{done}</p>{/if}
<div class="tools">
	{#if !adding}<button type="button" onclick={() => (adding = true)}>Add alias</button>{/if}
	<a class="button secondary" href="/api/v1/admin/aliases/export" download data-testid="export">Export CSV</a>
</div>
{#if adding}
	<AliasForm
		heading="Add an alias"
		submitLabel="Add alias"
		initial={{ pattern: page.url.searchParams.get('add') ?? '', name: '', template_id: null, ignored: false }}
		onSave={add}
		onCancel={() => (adding = false)}
	/>
{/if}

<div class="search">
	<label for="alias-q">Find an alias</label>
	<input id="alias-q" type="search" bind:value={q} oninput={typed} placeholder="Name, capcode or pattern" autocomplete="off" />
</div>
{#if error}<p class="error" role="alert">{error}</p>{/if}
{#if shared.length}
	<div class="notice" data-testid="shared-names">
		<p>
			Alias names must be unique, ignoring letter case. These aliases share names from before that rule:
			{#each shared as g, i}{i ? '; ' : ''}{#each g.aliases as a, j}{j ? ' and ' : ''}<a href="/admin/aliases/{a.id}">'{a.name}' ({a.pattern})</a>{/each}{/each}.
		</p>
		<p>They keep working, but no new name can match them. Rename all but one of each.</p>
	</div>
{/if}
{#if rows}
	<p class="status" aria-live="polite">
		{rows.length === 0 ? 'No aliases match.' : `${rows.length}${more ? '+' : ''} alias${rows.length === 1 ? '' : 'es'}${more ? '; search to narrow them down' : ''}.`}
	</p>
	{#if rows.length}
		<div class="scroll">
			<table data-testid="alias-table">
				<thead>
					<tr><th scope="col">Name</th><th scope="col">Capcode or pattern</th><th scope="col">Template</th><th scope="col">Ignored</th></tr>
				</thead>
				<tbody>
					{#each rows as a (a.id)}
						<tr>
							<td>
								<a href="/admin/aliases/{a.id}">{a.name}</a>
								{#if a.waiting_requests}<span class="tag warn">{a.waiting_requests} waiting</span>{/if}
								{#if sharing.get(a.id)?.length}<span class="tag warn" data-testid="shared-tag">same name as {sharing
											.get(a.id)!
											.map((o) => o.pattern)
											.join(', ')}, ignoring case</span>{/if}
							</td>
							<td><span class="cell-label">Capcode or pattern:</span>{' '}<span class="mono">{a.pattern}</span></td>
							<td><span class="cell-label">Template:</span>{' '}{a.template ?? 'None'}</td>
							<td><span class="cell-label">Ignored:</span>{' '}{a.ignored ? 'Yes' : 'No'}</td>
						</tr>
					{/each}
				</tbody>
			</table>
		</div>
	{/if}
{/if}

<style>
	.notice {
		margin: 0 0 var(--space-sm);
		padding: var(--space-sm) var(--space-md);
		border-radius: var(--radius);
		background: var(--warn-bg);
		color: var(--warn-fg);
	}
	.notice p {
		margin: 0;
	}
	.notice p + p {
		margin-top: var(--space-2xs);
	}
	.notice a {
		color: inherit;
	}
	.ok {
		margin: 0 0 var(--space-sm);
	}
	.tools {
		display: flex;
		flex-wrap: wrap;
		gap: var(--space-sm);
		margin: 0 0 var(--space-sm);
	}
	.search {
		margin: var(--space-md) 0;
		max-width: var(--field-search);
	}
	.search label {
		display: block;
		margin-bottom: var(--space-2xs);
	}
	.scroll {
		margin: 0;
		overflow-x: auto;
	}
	table {
		border-collapse: collapse;
		width: 100%;
		font-size: var(--text-md);
	}
	th,
	td {
		text-align: left;
		padding: var(--space-xs) var(--space-md) var(--space-xs) 0;
		border-bottom: var(--border-width) solid var(--border);
		vertical-align: top;
		overflow-wrap: anywhere;
	}
	th {
		color: var(--muted);
		font-weight: var(--weight-strong);
	}
	.mono {
		font-family: var(--font-mono);
		white-space: nowrap;
	}
	.tag {
		font-size: var(--text-xs);
		border-radius: var(--radius-pill);
		padding: 0 var(--space-sm);
		margin-left: var(--space-2xs);
		white-space: nowrap;
	}
	.tag.warn {
		background: var(--warn-bg);
		color: var(--warn-fg);
	}
	/* A desktop's columns say what each cell is. */
	.cell-label {
		display: none;
	}
	/* R95f: on a phone, each row is a card, as the message list's are: its
	   name first, a whole target, then what the columns said, each beside
	   its name. Nothing scrolls sideways (R95g). */
	@media (max-width: 47.99rem) {
		.scroll {
			overflow-x: visible;
		}
		table,
		tbody,
		tr,
		td {
			display: block;
		}
		thead {
			position: absolute;
			width: var(--hidden-size);
			height: var(--hidden-size);
			overflow: hidden;
			clip-path: inset(50%);
			white-space: nowrap;
		}
		tr {
			padding: var(--space-xs) 0 var(--space-sm);
			border-bottom: var(--border-width) solid var(--border);
		}
		td {
			padding: 0;
			border: 0;
		}
		td:first-child a {
			display: inline-flex;
			align-items: center;
			min-height: var(--target);
			font-weight: var(--weight-strong);
		}
		.cell-label {
			display: inline;
			color: var(--muted);
			margin-right: var(--space-xs);
		}
	}
</style>
