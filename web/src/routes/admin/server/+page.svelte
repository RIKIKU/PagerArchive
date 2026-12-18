<script lang="ts">
	// R95a: Receiving clients (R39), Upgrades (R84h) and Integration
	// addresses (R51), each a section that saves and updates on its own, as
	// each page did.
	import AdminSection from '#lib/admin/AdminSection.svelte';
	import Clients from '#lib/admin/Clients.svelte';
	import IntegrationHosts from '#lib/admin/IntegrationHosts.svelte';
	import Upgrades from '#lib/admin/Upgrades.svelte';
	import { sectionsOf } from '#lib/nav.ts';

	const [clients, upgrades, hosts] = sectionsOf('/admin/server');
</script>

<svelte:head><title>Server · PagerArchive</title></svelte:head>

<h1>Server</h1>
<AdminSection section={clients}><Clients /></AdminSection>
<AdminSection section={upgrades}><Upgrades /></AdminSection>
<AdminSection section={hosts}><IntegrationHosts /></AdminSection>
