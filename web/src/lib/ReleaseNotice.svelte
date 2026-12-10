<script lang="ts">
	// R77b: "New release! PagerArchive 1.36.0 is out: tap to see what's new",
	// the first time a user opens the app after a release is installed. The
	// server says whether to show it, and records it as told when it does, so
	// a reload, another tab or another device isn't told again; a build that
	// isn't a release never is. The whole notice is one link to the release's
	// notes (owner, 2026-12-10: a tap anywhere on it opens them), but for its
	// close button, a target of its own. After 12 seconds, counted down by a
	// line along its foot (longer while a pointer or finger or focus is on it;
	// at once when opened, closed or on Esc) it shrinks into what it's about:
	// the "What's new" row in the side menu, or More on a phone, whichever is
	// on screen (ArchiveUx's data-release-target), which then lights up
	// (.release-landed). Gone unopened, the row and More keep a dot until the
	// notes are opened (releaseUnread.svelte.ts). With reduced motion it fades where it
	// is instead. It's announced politely, and never takes focus.
	import { onMount } from 'svelte';
	import { Icon } from 'archiveux/components';
	import { api } from './api.ts';
	import { menu } from './menu.svelte.ts';
	import { lightUp, releaseHref } from './release.ts';
	import { markRead, markUnread } from './releaseUnread.svelte.ts';

	// On screen: 12 seconds (owner, 2026-11-30, from a user's feedback: "the
	// what's new popup doesn't last long enough so we should increase the time
	// by a few seconds"); was 8 (2026-11-19: "option A for sure"), was 3.
	const HOLD = 12000;
	const AFTER_HOLD = 1000; // the least it stays once the pointer or focus leaves it
	const FLY = 350; // the shrink into the tag ("quickly")
	const FADE = 150; // reduced motion: a quick fade

	let version = $state('');
	// What its words ask for: a click with a mouse, else a tap.
	const press = window.matchMedia('(hover: hover) and (pointer: fine)').matches ? 'click' : 'tap';
	let box: HTMLElement | undefined = $state();
	let line: HTMLElement | undefined = $state();
	let countdown: Animation | undefined;
	let left = 1; // the share of HOLD the line still shows
	let leaving = false;
	let timer: ReturnType<typeof setTimeout> | undefined;
	let remaining = HOLD;
	let since = 0;
	let pointer = false;
	let focused = false;

	onMount(() => {
		let gone = false;
		api
			.releaseSeen()
			.then((r) => {
				if (!gone && r.show && r.version) version = r.version;
			})
			.catch(() => {}); // no notice
		return () => {
			gone = true;
			clearTimeout(timer);
		};
	});

	// Its countdown starts when it's shown, and Esc closes it at once. The box
	// is all link and close button, both things that take clicks, so WebKit's
	// touch adjustment (which moves a tap to the nearest such thing) moves no
	// tap on it to a message row behind.
	$effect(() => {
		if (!box || !line) return;
		run();
		const key = (e: KeyboardEvent) => {
			if (e.key === 'Escape') dismiss();
		};
		window.addEventListener('keydown', key);
		return () => window.removeEventListener('keydown', key);
	});

	/** Gone without being opened (its close button, Esc, its time): More keeps a dot until the notes are opened. */
	function dismiss() {
		if (leaving || !version) return;
		markUnread(version);
		leave();
	}

	/** Opened: the link opens the notes in a new tab, and the notice goes. */
	function opened() {
		markRead();
		leave();
	}

	// The line shrinks from what it shows to nothing over the time left, at a
	// steady pace, reduced motion or not: it tells the time left.
	function run() {
		since = Date.now();
		clearTimeout(timer);
		timer = setTimeout(dismiss, remaining);
		countdown?.cancel();
		countdown = line?.animate([{ transform: `scaleX(${left})` }, { transform: 'scaleX(0)' }], { duration: remaining, easing: 'linear', fill: 'forwards' });
	}
	// It waits while a pointer or finger, or keyboard focus, is on it, and so
	// does its line. A finger held on it waits, and lifting it is a tap, which
	// sends it (owner, 2026-11-19: accepted).
	function hold(on: { pointer?: boolean; focused?: boolean }) {
		if (leaving) return;
		const was = pointer || focused;
		pointer = on.pointer ?? pointer;
		focused = on.focused ?? focused;
		if (!was && (pointer || focused)) {
			clearTimeout(timer);
			const spent = Math.min(Date.now() - since, remaining);
			left *= 1 - spent / remaining;
			remaining -= spent;
			countdown?.pause();
		} else if (was && !pointer && !focused) {
			remaining = Math.max(remaining, AFTER_HOLD);
			run();
		}
	}

	/** What it lands on: the first that's on screen (the side menu's tag on a desktop, More on a phone). */
	function target() {
		return [...document.querySelectorAll<HTMLElement>('[data-release-target]')].find((el) => el.getClientRects().length > 0);
	}

	/** A menu scrolled so the tag is out of sight scrolls to show it, so it's seen to land. */
	function reveal(el: HTMLElement) {
		for (let p = el.parentElement; p; p = p.parentElement) {
			const o = getComputedStyle(p).overflowY;
			if ((o !== 'auto' && o !== 'scroll') || p.scrollHeight <= p.clientHeight) continue;
			const [a, b] = [el.getBoundingClientRect(), p.getBoundingClientRect()];
			if (a.bottom > b.bottom) p.scrollTop += a.bottom - b.bottom;
			else if (a.top < b.top) p.scrollTop -= b.top - a.top;
			return;
		}
	}

	async function leave() {
		const el = box;
		if (leaving || !el) return;
		leaving = true;
		clearTimeout(timer);
		countdown?.pause();
		const to = target();
		if (to) reveal(to);
		const hadFocus = el.contains(document.activeElement);
		const reduced = window.matchMedia('(prefers-reduced-motion: reduce)').matches;
		let anim: Animation;
		if (reduced || !to) {
			el.dataset.leaving = 'fade';
			anim = el.animate([{ opacity: 1 }, { opacity: 0 }], { duration: FADE, easing: 'ease-out', fill: 'forwards' });
		} else {
			// Into the middle of the tag, about its size (kept on screen,
			// should the tag still be out of sight).
			const a = el.getBoundingClientRect();
			const b = to.getBoundingClientRect();
			const x = Math.min(Math.max(b.left + b.width / 2, 0), window.innerWidth);
			const y = Math.min(Math.max(b.top + b.height / 2, 0), window.innerHeight);
			const dx = x - (a.left + a.width / 2);
			const dy = y - (a.top + a.height / 2);
			const scale = Math.max(Math.min(b.width / a.width, b.height / a.height), 0.02);
			el.dataset.leaving = 'fly';
			anim = el.animate(
				[
					{ transform: 'none', opacity: 1 },
					{ opacity: 1, offset: 0.6 },
					{ transform: `translate(${dx}px, ${dy}px) scale(${scale})`, opacity: 0 }
				],
				{ duration: FLY, easing: 'cubic-bezier(0.5, 0, 0.75, 0)', fill: 'forwards' }
			);
		}
		try {
			await anim.finished;
		} catch {
			// cancelled: it goes all the same
		}
		version = '';
		if (!to) return;
		if (hadFocus) to.focus({ preventScroll: true });
		lightUp(to);
	}
</script>

<div class="live" aria-live="polite" aria-atomic="true">
	{#if version}
		<!-- svelte-ignore a11y_no_static_element_interactions (the pointer and focus only hold its time; what it does is its link's and its close button's) -->
		<div
			class="notice"
			class:shrunk={menu.shrunk}
			data-testid="release-notice"
			bind:this={box}
			onpointerenter={() => hold({ pointer: true })}
			onpointerdown={() => hold({ pointer: true })}
			onpointerleave={() => hold({ pointer: false })}
			onpointercancel={() => hold({ pointer: false })}
			onfocusin={() => hold({ focused: true })}
			onfocusout={() => hold({ focused: false })}
		>
			<a
				class="open"
				href={releaseHref(version)}
				target="_blank"
				rel="noopener noreferrer"
				onclick={opened}
				onkeydown={(e) => {
					// Space opens it too, as Enter does (a link takes only Enter).
					if (e.key !== ' ') return;
					e.preventDefault();
					e.currentTarget.click();
				}}
				><strong>New release!</strong> PagerArchive {version} is out: <span class="cta">{press} to see what's new</span></a
			>
			<button
				class="ghost close"
				type="button"
				aria-label="Close"
				onclick={(e) => {
					e.stopPropagation(); // closing opens nothing
					dismiss();
				}}><Icon name="close" /></button
			>
			<span class="countdown" data-testid="release-countdown" aria-hidden="true" bind:this={line}></span>
		</div>
	{/if}
</div>

<style>
	/* Out of the frame's grid (R77d): it takes no cell of ArchiveUx's layout. */
	.live {
		position: fixed;
		z-index: var(--layer-overlay);
	}
	/* Beside the side menu, at the bottom: it covers no part of the menu. */
	.notice {
		position: fixed;
		left: calc(var(--menu-width) + var(--space-lg));
		bottom: var(--space-lg);
		z-index: var(--layer-overlay);
		display: flex;
		align-items: stretch;
		max-width: min(var(--notice-width), var(--panel-max));
		border: var(--border-width-strong) solid var(--notice-edge);
		border-radius: var(--radius);
		background: var(--highlight);
		color: var(--fg);
		box-shadow: var(--notice-shadow);
		font-size: var(--text-sm);
		line-height: var(--leading-tight);
	}
	.notice.shrunk {
		left: calc(var(--menu-width-shrunk) + var(--space-lg));
	}
	/* The link is the whole notice but its close button: a tap anywhere on
	   it opens the release's notes. */
	.open {
		flex: 1 1 auto;
		min-width: 0;
		padding: var(--space-sm) var(--space-md);
		color: var(--fg);
		text-decoration: none;
	}
	.cta {
		font-weight: var(--weight-strong);
		text-decoration: underline;
	}
	/* Closing is a target of its own, at least 44 px square in every look,
	   the notice's full height, set off from the link by a rule. */
	.close {
		flex: none;
		align-self: stretch;
		min-width: var(--target-coarse);
		min-height: var(--target-coarse);
		padding: 0;
		border-radius: 0 var(--radius) var(--radius) 0;
		border-left-color: var(--notice-edge);
	}
	/* The time left: a line along its foot, inside its corners, shrinking
	   towards the start. */
	.countdown {
		position: absolute;
		left: var(--space-sm);
		right: var(--space-sm);
		bottom: var(--space-3xs);
		height: var(--notice-countdown-height);
		border-radius: var(--radius-small);
		background: var(--notice-edge);
		transform-origin: left;
		pointer-events: none;
	}
	/* Phones (R81): above the bottom bar, across the width. */
	@media (max-width: 47.99rem) {
		.notice,
		.notice.shrunk {
			left: var(--page-pad-phone);
			right: var(--page-pad-phone);
			bottom: calc(var(--bottom-bar-height) + env(safe-area-inset-bottom) + var(--space-sm));
			max-width: none;
		}
	}
	@media print {
		.live {
			display: none;
		}
	}
</style>
