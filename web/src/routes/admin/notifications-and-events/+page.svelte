<script lang="ts">
	// R95a: Notification settings (R93c) and Large event settings (R87), each
	// a section that saves on its own, as each page did.
	import AdminSection from '#lib/admin/AdminSection.svelte';
	import LargeEventSettings from '#lib/admin/LargeEventSettings.svelte';
	import NotificationSettings from '#lib/admin/NotificationSettings.svelte';
	import { sectionsOf } from '#lib/nav.ts';

	let { data } = $props();
	const [notifications, largeEvents] = sectionsOf('/admin/notifications-and-events');
</script>

<svelte:head><title>Notifications and events · PagerArchive</title></svelte:head>

<h1>Notifications and events</h1>
{#if data.notifications}
	<AdminSection section={notifications}><NotificationSettings {...data.notifications} /></AdminSection>
{/if}
<AdminSection section={largeEvents}><LargeEventSettings /></AdminSection>
