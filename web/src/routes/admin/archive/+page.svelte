<script lang="ts">
	// R95a: Retention (R45, R46), Backups (R86a), Re-parse (R23c) and
	// Retroactive redaction (R45a), each a section that saves and updates on
	// its own, as each page did. Each live section asks only for its own
	// status, so none is asked for twice.
	import AdminSection from '#lib/admin/AdminSection.svelte';
	import Backups from '#lib/admin/Backups.svelte';
	import Redaction from '#lib/admin/Redaction.svelte';
	import Reparse from '#lib/admin/Reparse.svelte';
	import Retention from '#lib/admin/Retention.svelte';
	import { sectionsOf } from '#lib/nav.ts';

	const [retention, backups, reparse, redaction] = sectionsOf('/admin/archive');
</script>

<svelte:head><title>Archive · PagerArchive</title></svelte:head>

<h1>Archive</h1>
<AdminSection section={retention}><Retention /></AdminSection>
<AdminSection section={backups}><Backups /></AdminSection>
<AdminSection section={reparse}><Reparse /></AdminSection>
<AdminSection section={redaction}><Redaction /></AdminSection>
