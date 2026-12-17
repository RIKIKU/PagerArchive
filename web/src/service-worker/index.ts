// The installed app's service worker (R90, ADR 0037). It keeps the app shell
// and nothing else: the build's own files (JavaScript and CSS, each named by
// its content), the icons, the manifest and the offline page, in one cache
// per build. Pages, API answers, searches, map tiles and anything about the
// person are never stored by it (P1): a request for anything that isn't a
// shell file isn't touched, and goes to the network as if there were no
// service worker. Navigations always go to the network, and when it can't be
// reached the offline page is shown. It also shows the notifications the
// server sends (R93d, ADR 0069), without keeping them. No background sync.
//
// A new release is a new service worker (its file lists and version change),
// which the browser finds when it checks this file on a navigation (the
// server sends it with no-cache). It takes over at once and deletes the old
// build's cache; the page itself always came from the network, so it's
// already the new release's.
import { version } from '$app/env';
import { assets, immutable } from '$app/manifest';

const sw = self as unknown as ServiceWorkerGlobalScope;

const CACHE = `shell-${version}`;
const OFFLINE = '/offline.html';

// Of web/static, only these are the shell: never the map's glyphs and
// sprites (map/), which the map fetches as it needs them.
const staticShell = /^\/(icons\/[a-z0-9-]+\.png|favicon(-32)?\.(svg|png)|apple-touch-icon\.png|manifest\.webmanifest|offline\.html)$/;
// Paths are relative to the app's root, which is the site's root here.
const rooted = (p: string) => '/' + p.replace(/^\//, '');
const SHELL = [
	...immutable.map((f) => rooted(f.path)).filter((p) => p.startsWith('/_app/immutable/')),
	...assets.map((f) => rooted(f.path)).filter((p) => staticShell.test(p))
];
const shell = new Set(SHELL);

sw.addEventListener('install', (event) => {
	event.waitUntil(precache().then(() => sw.skipWaiting()));
});

async function precache() {
	const cache = await caches.open(CACHE);
	await Promise.all(
		SHELL.map(async (path) => {
			// A file named by its content is the same in every build that has
			// it: an earlier build's copy saves downloading it again.
			const kept = path.startsWith('/_app/immutable/') ? await caches.match(path) : undefined;
			if (kept) return cache.put(path, kept);
			const res = await fetch(path, { cache: 'no-cache' });
			if (!res.ok) throw new Error(`${path}: ${res.status}`);
			return cache.put(path, res);
		})
	);
}

sw.addEventListener('activate', (event) => {
	event.waitUntil(
		(async () => {
			for (const name of await caches.keys()) if (name !== CACHE) await caches.delete(name);
			// No navigation preload: with it, a navigation the worker leaves to the
			// browser (/auth/callback) is requested twice, the preload and then the
			// browser's own, and the second finds the sign-in already used.
			await sw.registration.navigationPreload?.disable();
			await sw.clients.claim();
		})()
	);
});

sw.addEventListener('fetch', (event) => {
	const req = event.request;
	if (req.method !== 'GET') return;
	const url = new URL(req.url);
	if (url.origin !== sw.location.origin) return;
	if (req.mode === 'navigate') {
		// Signing in and out redirect to Authentik and back: the browser
		// follows those itself.
		if (url.pathname.startsWith('/auth/') || url.pathname.startsWith('/api/')) return;
		event.respondWith(navigate(req));
		return;
	}
	if (shell.has(url.pathname) && !url.search) event.respondWith(fromShell(req, url.pathname));
});

/** A page, from the network; the offline page if it can't be reached. Never stored. */
async function navigate(req: Request): Promise<Response> {
	try {
		return await fetch(req);
	} catch {
		return (await caches.match(OFFLINE, { cacheName: CACHE })) ?? Response.error();
	}
}

/** A shell file, from this build's cache; from the network (not stored) if it isn't there. */
async function fromShell(req: Request, path: string): Promise<Response> {
	const cached = await caches.match(path, { cacheName: CACHE });
	return cached ?? fetch(req);
}

// R93d: a notification from the server, encrypted for this browser until
// now: what's in it is only shown. One per job or event, by its tag. A
// browser expects every push to show something, so one that can't be read
// says only that there's something new. R93i: a reminder that notifications
// are about to stop carries a receipt, handed back once it's shown, so the
// server knows it arrived and doesn't send it again the next day. It goes
// with no cookie: it mustn't keep the session going, which is the
// reminder's whole point.
sw.addEventListener('push', (event) => {
	let n: { title?: string; body?: string; url?: string; tag?: string; receipt?: string } = {};
	try {
		n = event.data?.json() ?? {};
	} catch {
		// Not ours, or cut short.
	}
	event.waitUntil(
		sw.registration
			.showNotification(n.title || 'PagerArchive', {
				body: n.body ?? 'Open PagerArchive to see what is new.',
				tag: n.tag,
				icon: '/icons/icon-192.png',
				data: { url: here(n.url) }
			})
			.then(() => received(n.receipt))
	);
});

/** Hands a shown reminder's receipt back (R93i). Nothing is kept of it. */
async function received(receipt: unknown) {
	if (typeof receipt !== 'string' || !receipt) return;
	try {
		await fetch('/api/v1/notifications/received', {
			method: 'POST',
			credentials: 'omit',
			cache: 'no-store',
			headers: { 'Content-Type': 'application/json' },
			body: JSON.stringify({ receipt })
		});
	} catch {
		// Offline: it's sent again the next day.
	}
}

/** A page of this app, whatever was sent: never another site. */
function here(url: unknown): string {
	try {
		const u = new URL(typeof url === 'string' ? url : '/', sw.location.origin);
		if (u.origin === sw.location.origin) return u.pathname + u.search;
	} catch {
		// Not an address.
	}
	return '/';
}

// Tapping one opens its job or event, in a window already open if there is
// one. Signed out, the app asks the person to sign in first, as for any link.
sw.addEventListener('notificationclick', (event) => {
	event.notification.close();
	const url = here(event.notification.data?.url);
	event.waitUntil(
		(async () => {
			for (const c of await sw.clients.matchAll({ type: 'window' })) {
				try {
					if (await c.navigate(url)) return void (await c.focus());
				} catch {
					// Can't be moved (not under this worker yet): try the next.
				}
			}
			await sw.clients.openWindow(url);
		})()
	);
});

// A browser can replace its own subscription. The server learns the new
// address at once, if the person is still signed in and this browser was on;
// if that fails, the Notifications page puts it right when it's next opened.
sw.addEventListener('pushsubscriptionchange', (e) => {
	const event = e as ExtendableEvent & { newSubscription?: PushSubscription | null };
	event.waitUntil(renew(event.newSubscription ?? null).catch(() => {}));
});

async function renew(given: PushSubscription | null) {
	const res = await fetch('/api/v1/notifications', { cache: 'no-store' });
	if (!res.ok) return;
	const n = (await res.json()) as { public_key?: string; device: { on: boolean } };
	if (!n.device.on || !n.public_key) return;
	const sub = given ?? (await sw.registration.pushManager.subscribe({ userVisibleOnly: true, applicationServerKey: n.public_key }));
	const { endpoint, keys } = sub.toJSON();
	await fetch('/api/v1/notifications/device', {
		method: 'PUT',
		headers: { 'Content-Type': 'application/json' },
		body: JSON.stringify({ public_key: n.public_key, subscription: { endpoint, keys } })
	});
}
