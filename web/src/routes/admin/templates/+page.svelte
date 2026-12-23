<script lang="ts">
	import { goto } from '$app/navigation';
	import { page } from '$app/state';
	import { api, type AdminTemplate, type TemplateInput } from '#lib/api.ts';
	import AgencyIcon from '#lib/AgencyIcon.svelte';
	import Icon from '#lib/Icon.svelte';
	import TemplateForm from '#lib/TemplateForm.svelte';

	// R64: every template with its icon, colour, agency profile and how many
	// aliases use it, and Add. Each one's page edits or deletes it.
	let rows: AdminTemplate[] | undefined = $state();
	let profiles: string[] = $state([]);
	let error = $state('');
	let adding = $state(false);
	const deleted = $derived(page.url.searchParams.has('deleted'));
	// R64: names that differ only in letter case, from before they had to
	// differ by more: each group once.
	const caseGroups = $derived.by(() => {
		const seen = new Set<string>();
		const out: string[][] = [];
		for (const t of rows ?? []) {
			if (!t.same_name_as?.length || seen.has(t.name)) continue;
			const group = [t.name, ...t.same_name_as];
			group.forEach((n) => seen.add(n));
			out.push(group);
		}
		return out;
	});

	api
		.adminTemplates()
		.then((t) => (rows = t))
		.catch((e) => (error = e.message));
	api
		.agencyProfiles()
		.then((p) => (profiles = p))
		.catch(() => {});

	async function add(t: TemplateInput) {
		const r = await api.createTemplate(t);
		goto(`/admin/templates/${r.id}?added=1`);
	}
</script>

<svelte:head><title>Templates · PagerArchive</title></svelte:head>

<h1>Templates</h1>
<p class="status">
	A template gives its aliases an agency, an icon, a colour and the agency profile that parses their pages. Changes here take
	effect at once for every alias using it. Users choose from these templates when they ask for an alias. A template marked “Pages not stored”
	has its pages dropped as they arrive (its page says more).
</p>
{#if deleted}<p class="ok" role="status">Template deleted.</p>{/if}
<div class="tools">
	{#if !adding}<button type="button" onclick={() => (adding = true)}>Add template</button>{/if}
</div>
{#if adding}
	<TemplateForm
		heading="Add a template"
		submitLabel="Add template"
		initial={{ name: '', agency: '', colour: '', agency_profile: '' }}
		{profiles}
		onSave={add}
		onCancel={() => (adding = false)}
	/>
{/if}

{#if error}<p class="error" role="alert">{error}</p>{/if}
{#if rows}
	{#if caseGroups.length}
		<div class="notice" data-testid="case-duplicates">
			<p>
				Template names must differ by more than letter case. These are from before that rule:
				{#each caseGroups as g, i}{i ? '; ' : ''}{g.map((n) => `'${n}'`).join(' and ')}{/each}.
			</p>
			<p>They keep working, but no new name can match them. Rename all but one of each, or move their aliases to one and delete the others.</p>
		</div>
	{/if}
	<p class="status" aria-live="polite">{rows.length === 0 ? 'No templates yet.' : `${rows.length} template${rows.length === 1 ? '' : 's'}.`}</p>
	{#if rows.length}
		<div class="scroll">
			<table data-testid="template-table">
				<thead>
					<tr>
						<th scope="col">Name</th>
						<th scope="col">Icon</th>
						<th scope="col">Agency</th>
						<th scope="col">Colour</th>
						<th scope="col">Agency profile</th>
						<th scope="col">Aliases</th>
					</tr>
				</thead>
				<tbody>
					{#each rows as t (t.id)}
						<tr data-template={t.name}>
							<td>
								<a href="/admin/templates/{t.id}">{t.name}</a>
								{#if t.dont_store}<span class="tag stop" data-testid="dont-store-tag"><Icon name="dontstore" />Pages not stored</span>{/if}
								{#if t.same_name_as?.length}<span class="tag warn">same name as {t.same_name_as.map((n) => `'${n}'`).join(', ')}, ignoring case</span>{/if}
							</td>
							<td data-label="Icon">{#if t.icon}<AgencyIcon src={t.icon} alt={t.agency} />{:else}<span class="none">None</span>{/if}</td>
							<td data-label="Agency">{t.agency}</td>
							<td data-label="Colour">
								{#if t.colour}<span class="swatch" style:background={t.colour} aria-hidden="true"></span>{t.colour}
								{:else}<span class="none">None</span>{/if}
							</td>
							<td data-label="Agency profile">
								{#if t.agency_profile}
									<span class="mono">{t.agency_profile}</span>
									{#if profiles.length && !profiles.includes(t.agency_profile)}<span class="tag warn">not loaded: text only</span>{/if}
								{:else}<span class="none">None (text only)</span>{/if}
							</td>
							<td class="count" data-label="Aliases">{t.aliases}</td>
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
	.ok {
		margin: 0 0 var(--space-sm);
	}
	.tools {
		display: flex;
		flex-wrap: wrap;
		gap: var(--space-sm);
		margin: 0 0 var(--space-sm);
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
		vertical-align: middle;
		overflow-wrap: anywhere;
	}
	th {
		color: var(--muted);
		font-weight: var(--weight-strong);
	}
	.count {
		font-variant-numeric: tabular-nums;
	}
	.none {
		color: var(--muted);
	}
	.mono {
		font-family: var(--font-mono);
	}
	.swatch {
		display: inline-block;
		width: var(--swatch-size-small);
		height: var(--swatch-size-small);
		margin-right: var(--space-2xs);
		vertical-align: middle;
		border: var(--border-width) solid var(--border);
		border-radius: var(--radius-small);
	}
	.tag {
		font-size: var(--text-xs);
		border-radius: var(--radius-pill);
		padding: 0 var(--space-sm);
		margin-left: var(--space-2xs);
		white-space: nowrap;
	}
	/* R96: a template whose pages aren't stored, marked in the list. */
	.tag.stop {
		display: inline-flex;
		align-items: center;
		gap: var(--space-2xs);
		background: var(--warn-bg);
		color: var(--warn-fg);
	}
	.tag.warn {
		background: var(--warn-bg);
		color: var(--warn-fg);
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
			min-width: var(--target);
			font-weight: var(--weight-strong);
		}
		/* R95g: on a phone, each cell says what it is (not part of its text). */
		td[data-label]::before {
			content: attr(data-label) ':';
			color: var(--muted);
			margin-right: var(--space-xs);
		}
	}
</style>
