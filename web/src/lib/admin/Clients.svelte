<script lang="ts">
	import { api, type ClientStatus, type Meta } from '#lib/api.ts';
	import { dateTime, isoAttr } from '#lib/format.ts';

	let meta: Meta | undefined = $state();
	let rows: ClientStatus[] = $state([]);
	let error = $state('');

	api.meta().then((m) => (meta = m));
	const load = () =>
		api
			.clients()
			.then((r) => {
				rows = r;
				error = '';
			})
			.catch((e) => (error = e.message));
	// R39 is shown on screen: keep it current without a reload.
	$effect(() => {
		load();
		const t = setInterval(load, 30_000);
		return () => clearInterval(t);
	});

	function status(c: ClientStatus): string {
		if (!c.receiving) return 'Not receiving';
		if (c.clock_ahead) return 'Clock ahead';
		return 'Receiving';
	}
</script>

<p class="status">
	Admins only. A receiver is "not receiving" after 30 minutes with no page of any kind, heartbeats included. This
	page updates itself.
</p>
{#if error}<p class="error" role="alert">{error}</p>{/if}
{#if rows.length}
	<table data-testid="client-table">
		<thead>
			<tr><th scope="col">Client</th><th scope="col">Status</th><th scope="col">Last page</th></tr>
		</thead>
		<tbody>
			{#each rows as c (c.id)}
				<tr>
					<td class="name">{c.name} <span class="id">({c.id})</span></td>
					<td class:warn={!c.receiving || c.clock_ahead}><span class="cell-label">Status:</span>{' '}<span data-testid="status-{c.id}">{status(c)}</span></td>
					<td>
						<span class="cell-label">Last page:</span>{' '}
						{#if c.last_seen}<time datetime={isoAttr(c.last_seen)}>{dateTime(c.last_seen, meta?.time_zone ?? 'UTC')}</time>
						{:else}Never{/if}
					</td>
				</tr>
			{/each}
		</tbody>
	</table>
{/if}

<style>
	table {
		border-collapse: collapse;
		width: 100%;
		margin: 0;
	}
	th,
	td {
		text-align: left;
		padding: var(--space-xs) var(--space-sm) var(--space-xs) 0;
		border-bottom: var(--border-width) solid var(--border);
	}
	.id {
		color: var(--muted);
	}
	.warn {
		color: var(--warn-fg);
		font-weight: var(--weight-strong);
	}
	/* A desktop's columns say what each cell is. */
	.cell-label {
		display: none;
	}
	/* R95f: on a phone, each row is a card, as the message list's are: its
	   name first, a whole target, then what the columns said, each beside
	   its name. Nothing scrolls sideways (R95g). */
	@media (max-width: 47.99rem) {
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
		.name {
			font-weight: var(--weight-strong);
		}
		.cell-label {
			display: inline;
			color: var(--muted);
			margin-right: var(--space-xs);
		}
	}
</style>
