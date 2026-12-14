// After signing out, Back mustn't show the person who signed out's pages
// (R40c; ADR 0064). The app's page and the API's answers are sent
// no-store, so most browsers keep no copy of a signed-in page to go back
// to; this covers a browser that keeps the page whole anyway, in its
// back/forward cache. A page leaving into that cache is veiled first, so
// it's put back blank; when it's put back, it asks the server who's signed
// in, and shows itself again only to the same person: anyone else, nobody,
// or no answer reloads it, and the reload sends them to sign in.

/** The root's attribute that hides the page (+layout.svelte's style). */
export const VEIL = 'veiled';

/**
 * Follows the page into and out of the back/forward cache, for the user
 * whose ID `who` gives (undefined until it's known). It returns the
 * function that stops following.
 */
export function guardBackForward(who: () => number | undefined): () => void {
	const root = document.documentElement;
	const leave = (e: PageTransitionEvent) => {
		if (e.persisted) root.dataset[VEIL] = '';
	};
	const back = async (e: PageTransitionEvent) => {
		if (!e.persisted) return;
		root.dataset[VEIL] = '';
		let id: number | undefined;
		try {
			const res = await fetch('/api/v1/me', { headers: { Accept: 'application/json' }, cache: 'no-store' });
			if (res.ok) id = ((await res.json()) as { id: number }).id;
		} catch {
			// no answer: reload, as for anyone else
		}
		if (id !== undefined && id === who()) delete root.dataset[VEIL];
		else location.reload();
	};
	window.addEventListener('pagehide', leave);
	window.addEventListener('pageshow', back);
	return () => {
		window.removeEventListener('pagehide', leave);
		window.removeEventListener('pageshow', back);
	};
}

/** Veils the page now: signing out, before the browser leaves it. */
export function veil() {
	document.documentElement.dataset[VEIL] = '';
}
