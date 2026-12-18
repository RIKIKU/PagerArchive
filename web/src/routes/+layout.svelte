<script lang="ts">
	// The frame of every signed-in page (R77-R81, ADR 0015): the side menu,
	// the top bar with the breadcrumbs, the search box and the account menu,
	// and on phones a bottom bar instead of the side menu. The page itself
	// uses the full width (R80). R77d (ADR 0051): the frame is ArchiveUx's
	// (Frame, Menu, BottomBar, AccountMenu), filled with PagerArchive's menu
	// tree, counts and dots (frame.ts); R77e: with RadioArchive set, its app
	// switcher, for whom R77f says.
	// ArchiveUx's tokens and base styles (ADR 0049), then PagerArchive's own
	// (the map's), in that order.
	import 'archiveux/archiveux.css';
	import '../app.css';
	import { beforeNavigate } from '$app/navigation';
	import { page, updated } from '$app/state';
	import { onMount } from 'svelte';
	import { AccountMenu, BottomBar, Frame, Menu } from 'archiveux/components';
	import { applyTheme, isTheme, pickLook, pickTheme } from 'archiveux/look.js';
	import { api, type Look, type Me, type Meta } from '#lib/api.ts';
	import { albums, refreshAlbums } from '#lib/albums.svelte.ts';
	import { guardBackForward } from '#lib/backForward.ts';
	import Crumbs from '#lib/Crumbs.svelte';
	import { bottomCurrent, bottomEntries, menuCurrent, menuGroups, menuTop, moreGroups, NEW_GROUP, NEW_RELEASE, type Marks } from '#lib/frame.ts';
	import { here } from '#lib/here.svelte.ts';
	import { icons } from '#lib/icons.ts';
	import { followLargeEventDot, largeEventDot } from '#lib/largeEventDot.svelte.ts';
	import { list, listHref } from '#lib/listState.svelte.ts';
	import ReceiverAlert from '#lib/ReceiverAlert.svelte';
	import { lightUp, releaseHref } from '#lib/release.ts';
	import ReleaseNotice from '#lib/ReleaseNotice.svelte';
	import { forgetOthers, markRead, unreadFor } from '#lib/releaseUnread.svelte.ts';
	import { menu as menuState, moreOpen, toggleGroup, toggleMore, toggleShrunk } from '#lib/menu.svelte.ts';
	import { crumbs } from '#lib/nav.ts';
	import SearchBox from '#lib/SearchBox.svelte';
	import { criteria } from '#lib/search.ts';
	import { scrubberHere } from '#lib/scrubberHere.svelte.ts';
	import { loadSheet, sheet } from '#lib/sheet.svelte.ts';
	import { followTopBar } from '#lib/statusBar.ts';
	import { refreshWaiting, waiting } from '#lib/waiting.svelte.ts';

	let { children } = $props();
	let meta: Meta | undefined = $state();
	let me: Me | undefined = $state();
	// R92b: the colour theme, from the theme cookie, which the server already
	// put on the root (data-theme) for the first paint; none is the system's.
	// A change is written to the cookie: on the parent domain beside
	// RadioArchive (data-cookie-domain), so its next page has it too, else
	// host-only (ArchiveUx's applyTheme, look.js).
	const sentTheme = document.documentElement.dataset.theme;
	let theme: 'system' | 'light' | 'dark' = $state(isTheme(sentTheme) ? (sentTheme as 'light' | 'dark') : 'system');
	const themeCookie = {
		name: 'theme',
		domain: document.documentElement.dataset.cookieDomain || undefined,
		secure: location.protocol === 'https:'
	};
	// R82d: the user's look, from their account. The server sent the page
	// with it already on the root (data-look), so the first paint is theirs.
	// Until their account loads, the one the server put there.
	const sentLook = document.documentElement.dataset.look;
	let look: Look = $state(sentLook === 'console' ? 'console' : 'harbour');
	// R92b: beside RadioArchive the server sent the look from the look cookie
	// the apps share (data-look-shared), which wins over the account's here
	// too (ArchiveUx's rule, look.js), so the page never switches looks.
	const shared = document.documentElement.dataset.lookShared !== undefined;

	// The sign-in page works without a session, and has no frame.
	const signedOut = $derived(page.url.pathname.startsWith('/signin'));

	onMount(() => {
		if (!signedOut)
			api
				.meta()
				.then((m) => (meta = m))
				.catch(() => {}); // 401 goes to the sign-in page
		// A live list reloads meta when its stream reconnects, e.g. after a role
		// change (ADR 0010 §4).
		const update = (e: Event) => (meta = (e as CustomEvent<Meta>).detail);
		window.addEventListener('pagerarchive:meta', update);
		// R67: the print sheet is kept per user (their ID is in its key).
		let unfollow = () => {};
		if (!signedOut)
			api
				.me()
				.then((m) => {
					me = m;
					look = shared ? pickLook({ cookies: document.cookie, cookie: 'look', own: m.look }) : m.look;
					unfollow = loadSheet(m.id);
					// R77: the Albums group lists their albums.
					refreshAlbums();
				})
				.catch(() => {});
		// R92b: a theme this browser kept in localStorage before the cookie is
		// moved into the cookie once, unless the cookie holds one already
		// (it wins), and forgotten either way, so it can't bring an old choice
		// back after the other app chose Auto.
		try {
			const saved = localStorage.getItem('theme');
			if (saved !== null) {
				if (isTheme(saved) && pickTheme({ cookies: document.cookie, cookie: 'theme' }) === 'system') {
					theme = saved as 'light' | 'dark';
					applyTheme(theme, themeCookie);
				}
				localStorage.removeItem('theme');
			}
		} catch {
			// storage unavailable: nothing kept there to move
		}
		// R90: an installed app's title and status bars follow the look and theme.
		const unfollowTopBar = followTopBar();
		// R77c: the new-large-event dot, live.
		const unfollowDot = signedOut ? () => {} : followLargeEventDot();
		// R40c: a signed-in page brought back by Back shows itself only to the
		// same person, still signed in.
		const unguard = signedOut ? () => {} : guardBackForward(() => me?.id);
		// R77b: a release the user hasn't opened yet. Opening its notes from
		// anywhere (the "What's new" row, or the version's tag, in the side
		// menu or More) clears the dots; until then, opening More lights up the
		// row at the top of its sheet, as the notice lit More.
		const notes = (e: MouseEvent) => {
			const v = version;
			if (!v || !(e.target instanceof Element)) return;
			const href = releaseHref(v);
			if ([...document.querySelectorAll('a')].some((a) => a.getAttribute('href') === href && a.contains(e.target as Node))) markRead();
			else if (unreadFor(v) && e.target.closest('button[data-release-target]'))
				// Once the sheet is open and laid out.
				requestAnimationFrame(() =>
					requestAnimationFrame(() => {
						const row = document.querySelector<HTMLElement>('dialog[open] [data-whats-new]');
						if (row) lightUp(row);
					})
				);
		};
		document.addEventListener('click', notes);
		document.addEventListener('auxclick', notes);
		return () => {
			document.removeEventListener('click', notes);
			document.removeEventListener('auxclick', notes);
			window.removeEventListener('pagerarchive:meta', update);
			unfollow();
			unfollowTopBar();
			unfollowDot();
			unguard();
		};
	});

	// R90 (ADR 0037): a release that came out while the app was open, found
	// when it's brought back to the front (or within the hour), is loaded
	// whole on the next tap, with the new release's service worker, rather
	// than going on with the old one's code. An installed app is often kept
	// open for days.
	beforeNavigate(({ willUnload, to }) => {
		if (updated.current && !willUnload && to?.url) location.href = to.url.href;
	});

	// The theme on the root, as it is now, when it's changed (the cookie is
	// written by the account menu's ontheme, below). The server's first
	// paint is left alone: the root never changes as the page loads.
	$effect(() => {
		if ((document.documentElement.dataset.theme ?? 'system') !== theme) applyTheme(theme);
	});

	// A look chosen in the account menu applies at once, without reloading
	// (R82d). Pages before sign-in are Harbour, or beside RadioArchive the
	// shared cookie's look, as the server sent them (R92b).
	$effect(() => {
		if (signedOut) {
			if (!shared) delete document.documentElement.dataset.look;
		} else if (look && document.documentElement.dataset.look !== look) document.documentElement.dataset.look = look;
	});

	// R39: admins see at a glance when a receiver has gone quiet; R55: and how
	// many alias requests wait for review (the count on Administration).
	let quiet = $state(0);
	$effect(() => {
		if (meta?.role !== 'admin') return;
		const check = () =>
			api
				.clients()
				.then((cs) => (quiet = cs.filter((c) => !c.receiving).length))
				.catch(() => {});
		const checkAll = () => (check(), refreshWaiting());
		checkAll();
		const t = setInterval(checkAll, 60_000);
		return () => clearInterval(t);
	});

	const admin = $derived(meta?.role === 'admin');
	// A page that says it isn't there (R93h) has no place in the tree, as for
	// an address with no page.
	const route = $derived((page.status !== 404 && page.route.id) || '');
	const path = $derived(page.url.pathname);
	const title = $derived(here.path === path ? here.title : '');
	const trail = $derived(crumbs(route, page.params as Record<string, string>, title));

	// R33a: the search box applies to the view it's on, if that view lists
	// messages; elsewhere it searches the message list. On a message's own
	// page, it shows the list's search.
	const searchable = ['/(list)', '/map', '/aliases/[id]', '/capcodes/[capcode]', '/jobs/[job]', '/albums/[id]', '/sheet'];
	const own = $derived(searchable.includes(route));
	const action = $derived(own ? path : '/');
	const query = $derived(own ? criteria(page.url) : route === '/(list)/messages/[id]' ? new URLSearchParams(list.query) : new URLSearchParams());
	const mapHref = $derived(list.query ? `/map?${list.query}` : '/map');

	// R77d: the menu's tree and marks, for ArchiveUx's Menu and BottomBar.
	const marks: Marks = $derived({ admin, features: me?.features ?? [], waiting: waiting.count, sheetCount: sheet.ids.length, newEvent: largeEventDot.on, albums: albums.list });
	const home = $derived(listHref());
	const version = $derived(meta?.version ?? '');
	// R77b: More's dot while a release the user was told of goes unopened.
	const releaseNew = $derived(unreadFor(version));
	$effect(() => forgetOthers(version));
	const moreDot = $derived(largeEventDot.on || releaseNew);
	const moreSays = $derived(`${largeEventDot.on ? NEW_GROUP : ''}${releaseNew ? NEW_RELEASE : ''}`);
	// R77b: "What's new in v1.36.0" in the side menu's foot and first in More,
	// with its dot until the notes are opened; a release only (a build that
	// isn't one has no notes of its own).
	const whatsNew = $derived(/^\d+\.\d+\.\d+$/.test(version) ? { href: releaseHref(version), version, unseen: releaseNew, onopen: markRead } : null);
	// An album's page keeps the Albums group open, listed yet or not.
	const opened = $derived(path.startsWith('/albums/') ? { ...menuState.open, albums: true } : menuState.open);
	// R77e, R77f: the switcher, when RadioArchive is set and the server says
	// this user sees it. Its icon is the Listen link's radio (R92g), ArchiveUx's
	// own `radio` (0.8.2) by name: the icon and the name on a desktop, the icon
	// alone on a phone (ArchiveUx 0.8.0).
	const otherApp = $derived(
		meta?.radioarchive_url && me?.show_switcher ? { name: meta.radioarchive_name ?? 'Radio', href: meta.radioarchive_url, icon: 'radio' } : null
	);
</script>

{#if signedOut}
	<main id="main" class="bare">{@render children()}</main>
{:else}
	<Frame shrunk={menuState.shrunk} {otherApp}>
		{#snippet notices()}
			{#if scrubberHere.focus}
				<!-- R81b: the scrubber, without tabbing through the menu and every row (also Alt+J). -->
				<a
					class="skip"
					href="#main"
					aria-keyshortcuts="Alt+J"
					onclick={(e) => {
						e.preventDefault();
						scrubberHere.focus?.();
					}}>Skip to the date scrubber (Alt+J)</a
				>
			{/if}
			<!-- R77b: told of a new release once; early in the tab order, as it's on screen only briefly. -->
			<ReleaseNotice />
		{/snippet}
		{#snippet menu()}
			<Menu
				brand={{ name: 'PagerArchive', mark: 'PA', href: home }}
				current={menuCurrent(path, home)}
				top={menuTop(home)}
				groups={menuGroups(marks)}
				open={opened}
				ontoggle={toggleGroup}
				shrunk={menuState.shrunk}
				onshrink={toggleShrunk}
				{version}
				versionHref={version ? releaseHref(version) : undefined}
				{whatsNew}
			>
				{#snippet foot({ shrunk }: { shrunk: boolean })}
					{#if admin && quiet > 0}<ReceiverAlert {quiet} {shrunk} />{/if}
				{/snippet}
			</Menu>
		{/snippet}
		{#snippet start()}
			<Crumbs {trail} listHref={home} />
		{/snippet}
		{#snippet tools()}
			{#if meta}<SearchBox {action} {query} {admin} categories={meta.categories} timeZone={meta.time_zone} firstPage={meta.first_page} lastPage={meta.last_page} />{/if}
		{/snippet}
		{#snippet account()}
			<AccountMenu
				account={me ? { name: me.name ?? undefined, email: me.email } : {}}
				bind:theme
				ontheme={(t: 'system' | 'light' | 'dark') => applyTheme(t, themeCookie)}
				bind:look
				onlook={(l: Look) => api.setLook(l)}
				onsignout={() => api.signOut()}
				links={[{ href: '/account/profile', label: 'Profile', svg: icons.profile }]}
			/>
		{/snippet}
		{#snippet bottomBar()}
			<!-- Below the page, beside the menu (the frame's last row, as no page here has a dock). -->
			{#if meta?.attribution}
				<footer class="note">Address data: {meta.attribution}</footer>
			{/if}
			<BottomBar
				entries={bottomEntries(home, mapHref)}
				groups={moreGroups(marks)}
				open={moreOpen}
				ontoggle={toggleMore}
				current={bottomCurrent(path, home, mapHref)}
				{moreDot}
				{moreSays}
				{version}
				versionHref={version ? releaseHref(version) : undefined}
				{whatsNew}
			/>
		{/snippet}
		{@render children()}
	</Frame>
{/if}

<style>
	/* R40c: a page brought back by Back stays hidden until the server says
	   who is signed in (backForward.ts). */
	:global(html[data-veiled] body) {
		visibility: hidden;
	}
	/* The frame is ArchiveUx's (R77d); these are PagerArchive's parts in it. */
	:global(header.top .tools > .search) {
		flex: 1 1 auto;
		max-width: var(--measure-wide);
	}
	main.bare {
		max-width: var(--measure);
		margin: 0 auto;
	}
	/* Below the page, beside the side menu: the frame's last row. */
	.note {
		grid-area: dock;
		padding: 0 var(--page-pad) var(--space-lg);
		font-size: var(--text-xxs);
		color: var(--muted);
	}
	/* Off the screen, above it, until it has focus. */
	.skip {
		position: absolute;
		left: 0;
		top: 0;
		transform: translateY(-200%);
	}
	.skip:focus {
		transform: translate(var(--space-sm), var(--space-sm));
		z-index: var(--layer-overlay);
		background: var(--surface-2);
		padding: var(--space-sm) var(--space-lg);
	}
	/* Phones (R81): the search box, the app switcher (R77e) and the account
	   menu on a row of their own, below the breadcrumbs, and the box's
	   controls on one row under them all (SearchBox.svelte takes these
	   columns): the box's column takes what's left, so the header is as high
	   with the switcher as without it. */
	@media (max-width: 47.99rem) {
		:global(header.top > .tools) {
			flex-basis: 100%;
			display: grid;
			grid-template-columns: minmax(0, 1fr) auto;
			align-items: start;
		}
		:global(header.top > .tools:has(> [data-app-switcher])) {
			grid-template-columns: minmax(0, 1fr) auto auto;
		}
		:global(header.top > .tools > [data-app-switcher]) {
			grid-column: -3;
			grid-row: 1;
		}
		:global(header.top > .tools > :last-child:not(.search)) {
			grid-column: -2;
			grid-row: 1;
		}
		/* At the top level the breadcrumbs hide (Crumbs.svelte): so does their
		   place, or the row's gap stays above the search box. */
		:global(header.top > .start:not(:has(.crumbs.deep))) {
			display: none;
		}
		.note {
			padding: 0 var(--page-pad-phone) var(--space-lg);
		}
	}
	/* A printout has no frame (R68), nor SvelteKit's hidden announcement of
	   the page's title. */
	@media print {
		.skip,
		.note,
		:global(#svelte-announcer) {
			display: none;
		}
	}
</style>
