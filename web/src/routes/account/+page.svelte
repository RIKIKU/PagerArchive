<script lang="ts">
	// The Account group's start page. Before M13 this address was the profile
	// with the invitations on it: a link to them (#invite) goes to their page.
	import { goto } from '$app/navigation';
	import { api } from '#lib/api.ts';
	import GroupPage from '#lib/GroupPage.svelte';
	import { visible } from '#lib/nav.ts';

	const invite = location.hash === '#invite';
	if (invite) goto('/account/invite', { replaceState: true });

	// R93h: Notifications is listed only for those it's for.
	let notifications = $state(false);
	api
		.me()
		.then((m) => (notifications = m.notifications === true))
		.catch(() => {});
	const group = $derived(visible(false, notifications).find((g) => g.id === 'account')!);
</script>

{#if !invite}<GroupPage {group} />{/if}
