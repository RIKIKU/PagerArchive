<script lang="ts">
	// The Account group's start page. Before M13 this address was the profile
	// with the invitations on it: a link to them (#invite) goes to their page.
	import { goto } from '$app/navigation';
	import { api } from '#lib/api.ts';
	import GroupPage from '#lib/GroupPage.svelte';
	import { visible } from '#lib/nav.ts';

	const invite = location.hash === '#invite';
	if (invite) goto('/account/invite', { replaceState: true });

	// R94: a page behind a feature being tried out is listed only for those
	// it's open to.
	let features: string[] = $state([]);
	api
		.me()
		.then((m) => (features = m.features ?? []))
		.catch(() => {});
	const group = $derived(visible(false, features).find((g) => g.id === 'account')!);
</script>

{#if !invite}<GroupPage {group} />{/if}
