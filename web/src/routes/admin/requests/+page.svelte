<script lang="ts">
	import { api, confirmDeleteOf, type AliasRequest, type Meta } from '#lib/api.ts';
	import RequestCard from '#lib/RequestCard.svelte';
	import { refreshWaiting } from '#lib/waiting.svelte.ts';
	import FieldError from '#lib/FieldError.svelte';
	import FormSummary from '#lib/FormSummary.svelte';
	import { FormCheck } from '#lib/formCheck.svelte.ts';

	// R82g: the feedback says it's required, and is checked before it's sent.
	const fc = new FormCheck();

	// R55: requests waiting for review, oldest first, each with the current
	// value beside the proposed one. Approve applies it exactly as submitted;
	// Reject needs feedback. Admins can't edit a request.
	let meta: Meta | undefined = $state();
	let tab: 'waiting' | 'closed' = $state('waiting');
	let requests: AliasRequest[] | undefined = $state();
	let error = $state('');
	let notice = $state('');
	let rejecting: number | undefined = $state();
	let feedback = $state('');
	let feedbackError = $state('');
	let busy = $state(false);
	// R96e: a request whose approval deletes stored pages (it puts an alias
	// on a template whose pages aren't stored), and how many: asked first.
	let asking: { id: number; pages: number } | undefined = $state();
	const tz = $derived(meta?.time_zone ?? 'UTC');

	api.meta().then((m) => (meta = m));
	function load() {
		api
			.adminRequests(tab)
			.then((r) => (requests = r))
			.catch((e) => (error = e.message));
	}
	$effect(() => {
		requests = undefined;
		load();
	});

	function describe(r: AliasRequest) {
		const name = r.current?.name ?? r.alias_name;
		return r.kind === 'add' ? `the new alias for ${r.pattern}` : `the request for “${name}” (${r.pattern})`;
	}

	async function act(what: () => Promise<string>, keepRejecting = false) {
		error = notice = feedbackError = '';
		busy = true;
		try {
			notice = await what();
			rejecting = undefined;
			feedback = '';
			load();
			refreshWaiting();
		} catch (e) {
			if (keepRejecting) feedbackError = (e as Error).message;
			else error = (e as Error).message;
			load();
		} finally {
			busy = false;
		}
	}

	const approve = (r: AliasRequest, confirmDelete = false) =>
		act(async () => {
			try {
				await api.approveRequest(r.id, confirmDelete);
			} catch (e) {
				const c = confirmDeleteOf(e);
				if (!c) throw e;
				asking = { id: r.id, pages: c.pages };
				return '';
			}
			asking = undefined;
			return `Approved ${describe(r)}.`;
		});
	const reject = (r: AliasRequest) =>
		act(async () => {
			await api.rejectRequest(r.id, feedback);
			return `Rejected ${describe(r)}.`;
		}, true);
</script>

<svelte:head><title>Alias requests · PagerArchive</title></svelte:head>

<h1>Alias requests</h1>
<p class="status">
	Approving applies a request exactly as it was made: a change sets only what it asks for. Rejecting needs feedback for
	the person who asked. Requests can't be edited here; only the person who made one can change it.
</p>
<div class="tabs" role="group" aria-label="Show">
	<button type="button" class={{ secondary: tab !== 'waiting' }} aria-pressed={tab === 'waiting'} onclick={() => ((tab = 'waiting'), (notice = ''))}>Waiting</button>
	<button type="button" class={{ secondary: tab !== 'closed' }} aria-pressed={tab === 'closed'} onclick={() => ((tab = 'closed'), (notice = ''))}>Recently closed</button>
</div>
<div aria-live="polite">
	{#if notice}<p class="ok" role="status">{notice}</p>{/if}
</div>
{#if error}<p class="error" role="alert">{error}</p>{/if}

<div class="list" data-testid="review-list">
	{#if requests && requests.length === 0}
		<p class="status">{tab === 'waiting' ? 'Nothing is waiting for review.' : 'No closed requests yet.'}</p>
	{/if}
	{#each requests ?? [] as r (r.id)}
		<div id="request-{r.id}">
			<RequestCard {r} {tz} level={2}>
				{#snippet actions()}
					{#if r.status === 'waiting'}
						{#if asking?.id === r.id}
							<div class="confirm" role="alertdialog" aria-labelledby="ask-{r.id}" data-testid="approve-delete-confirm">
								<p id="ask-{r.id}">
									The template it asks for doesn't store pages. Approving deletes <strong>{asking.pages.toLocaleString('en-AU')} stored
									{asking.pages === 1 ? 'page' : 'pages'}</strong> to {r.pattern}, in the background, and they can't be brought back. Backups still hold them until they age out.
								</p>
								<div class="buttons">
									<button type="button" class="danger" disabled={busy} onclick={() => approve(r, true)}>Delete and approve</button>
									<button type="button" class="secondary" disabled={busy} onclick={() => (asking = undefined)}>Cancel</button>
								</div>
							</div>
						{:else if rejecting === r.id}
							<form
								class="reject"
								novalidate
								oninput={fc.cleared}
								onsubmit={(ev) => {
									ev.preventDefault();
									feedbackError = '';
									if (fc.check(ev.currentTarget)) reject(r);
								}}
							>
								<FormSummary check={fc} level={3} />
								<label for="feedback-{r.id}">Feedback for the person who asked <span class="required">required</span></label>
								<textarea id="feedback-{r.id}" bind:value={feedback} maxlength="500" rows="2" required
									data-problem="Say why it's rejected: they'll see this."
									aria-invalid={feedbackError ? 'true' : fc.invalid(`feedback-${r.id}`)}
									aria-describedby={feedbackError ? `feedback-err-${r.id}` : fc.describedBy(`feedback-${r.id}`)}></textarea>
								<FieldError check={fc} id="feedback-{r.id}" />
								{#if feedbackError}<p class="field-error" id="feedback-err-{r.id}" role="alert">{feedbackError}</p>{/if}
								<div class="buttons">
									<button type="submit" class="danger" disabled={busy}>Reject</button>
									<button type="button" class="secondary" onclick={() => ((rejecting = undefined), (feedbackError = ''), fc.reset())}>Cancel</button>
								</div>
							</form>
						{:else}
							<button type="button" disabled={busy || !!r.now_aliased_as} onclick={() => approve(r)} aria-label="Approve: {describe(r)}">Approve</button>
							<button type="button" class="secondary" disabled={busy} onclick={() => ((rejecting = r.id), (feedback = ''), (feedbackError = ''), fc.reset())} aria-label="Reject: {describe(r)}">Reject…</button>
						{/if}
					{/if}
				{/snippet}
			</RequestCard>
		</div>
	{/each}
</div>

<style>
	.tabs {
		display: flex;
		gap: var(--space-sm);
		margin: 0 0 var(--space-sm);
	}
	.ok {
		margin: 0;
	}
	.list {
		margin: 0;
		max-width: var(--measure-wide);
	}
	.confirm {
		width: 100%;
		max-width: var(--measure-narrow);
		padding: var(--space-sm) var(--space-md);
		border-radius: var(--radius);
		background: var(--warn-bg);
		color: var(--warn-fg);
	}
	.confirm p {
		margin: 0;
	}
	.reject {
		width: 100%;
		max-width: var(--measure-narrow);
	}
	.reject label {
		display: block;
		margin-bottom: var(--space-2xs);
	}
	textarea {
		font: inherit;
		color: inherit;
		background: var(--bg);
		border: var(--border-width) solid var(--muted);
		border-radius: var(--radius-small);
		padding: var(--space-xs) var(--space-sm);
		width: 100%;
	}
	.buttons {
		display: flex;
		flex-wrap: wrap;
		gap: var(--space-sm);
		margin-top: var(--space-xs);
	}
</style>
