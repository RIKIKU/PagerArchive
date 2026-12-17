// Turning notifications on and off in this browser (R93a, ADR 0069). The
// list is the account's, kept by the server; what's here is only this
// browser's push subscription, which belongs to the session signed in on it.
import { api, type Notifications } from './api.ts';
import { forget, within } from './forgetPush.ts';

/** What this browser can do. 'home-screen': an iPhone's or iPad's browser,
 * where only an app on the home screen can have notifications. */
export type Support = 'ok' | 'blocked' | 'home-screen' | 'none';

export const apple = () => /iPhone|iPad|iPod/.test(navigator.userAgent) || (navigator.platform === 'MacIntel' && navigator.maxTouchPoints > 1);
export const android = () => /Android/.test(navigator.userAgent);
/** Opened from the home screen, as an app. */
export const installed = () =>
	window.matchMedia('(display-mode: standalone)').matches || (navigator as Navigator & { standalone?: boolean }).standalone === true;

export function support(): Support {
	if (apple() && !installed()) return 'home-screen';
	if (!('serviceWorker' in navigator) || !('PushManager' in window) || !('Notification' in window)) return 'none';
	return Notification.permission === 'denied' ? 'blocked' : 'ok';
}

const bytes = (key: string) => Uint8Array.from(atob(key.replace(/-/g, '+').replace(/_/g, '/')), (c) => c.charCodeAt(0));

async function hashOf(endpoint: string): Promise<string> {
	const sum = new Uint8Array(await crypto.subtle.digest('SHA-256', new TextEncoder().encode(endpoint)));
	return btoa(String.fromCharCode(...sum))
		.replace(/\+/g, '-')
		.replace(/\//g, '_')
		.replace(/=+$/, '');
}

/** Asks the person (the browser's own question), then turns this browser on.
 * 'blocked' and 'unanswered' are their answer, not failures. */
export async function turnOn(publicKey: string): Promise<'on' | 'blocked' | 'unanswered'> {
	const answer = await Notification.requestPermission();
	if (answer !== 'granted') return answer === 'denied' ? 'blocked' : 'unanswered';
	const reg = await within(10_000, navigator.serviceWorker.ready);
	// Always a new subscription: an old one may be the last person's here, or
	// made for a key the server no longer has.
	await (await reg.pushManager.getSubscription())?.unsubscribe();
	const sub = await within(30_000, reg.pushManager.subscribe({ userVisibleOnly: true, applicationServerKey: bytes(publicKey) }));
	try {
		await api.turnOnDevice(publicKey, sub.toJSON());
	} catch (err) {
		await sub.unsubscribe().catch(() => false);
		throw err;
	}
	return 'on';
}

/** Turns this browser off: the server first, so nothing more is sent. */
export async function turnOff(): Promise<void> {
	await api.turnOffDevice();
	await forget();
}

/** Whether this browser is really on: what the server has, checked against
 * the browser's own permission and subscription, and put right. */
export async function reallyOn(n: Notifications): Promise<boolean> {
	if (support() !== 'ok') {
		if (n.device.on) await api.turnOffDevice();
		return false;
	}
	const reg = await navigator.serviceWorker.getRegistration();
	const sub = await reg?.pushManager.getSubscription();
	if (!n.device.on) {
		// Left from a session that has ended, perhaps somebody else's.
		await sub?.unsubscribe().catch(() => false);
		return false;
	}
	if (!sub || Notification.permission !== 'granted') {
		await api.turnOffDevice();
		return false;
	}
	// A browser can change its push address by itself.
	if (n.public_key && (await hashOf(sub.endpoint)) !== n.device.endpoint) await api.turnOnDevice(n.public_key, sub.toJSON());
	return true;
}
