// R95d: landing on a section of an admin page (/admin/archive#backups), from
// a link or an old page's address. The sections above it fill in as their
// data arrives, which would push it down out of sight, and the top bar is
// sticky, so its heading is put just below the bar, and kept there while
// the page settles, until the person scrolls, taps or types themselves, or
// a few seconds have passed.
const SETTLE_MS = 3000;

/** Puts el just below the top bar, and keeps it there while the page settles. Returns the stop. */
export function landOn(el: HTMLElement): () => void {
	const put = () => {
		const bar = document.querySelector('header.top')?.getBoundingClientRect().height ?? 0;
		window.scrollTo({ top: Math.max(0, el.getBoundingClientRect().top + window.scrollY - bar), behavior: 'instant' });
	};
	put();
	const watch = new ResizeObserver(put);
	watch.observe(document.body);
	const events = ['wheel', 'touchstart', 'keydown', 'pointerdown'] as const;
	const stop = () => {
		watch.disconnect();
		clearTimeout(timer);
		for (const e of events) window.removeEventListener(e, stop, true);
	};
	const timer = setTimeout(stop, SETTLE_MS);
	for (const e of events) window.addEventListener(e, stop, { capture: true, passive: true });
	return stop;
}
