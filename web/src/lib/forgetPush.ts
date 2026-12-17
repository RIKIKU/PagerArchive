// This browser's push subscription, dropped as the person signs out (R93f).
// Apart from push.ts, so api.ts can use it.

/** What p gives, or a failure after ms. */
export function within<T>(ms: number, p: Promise<T>): Promise<T> {
	let timer: ReturnType<typeof setTimeout>;
	const late = new Promise<never>((_, no) => {
		timer = setTimeout(() => no(new Error("This browser didn't answer. Reload the page and try again.")), ms);
	});
	return Promise.race([p, late]).finally(() => clearTimeout(timer));
}

/** Drops this browser's subscription and takes down the notifications it's
 * showing. It never fails, or waits long. */
export async function forget(): Promise<void> {
	if (!('serviceWorker' in navigator)) return;
	const all = async () => {
		const reg = await navigator.serviceWorker.getRegistration();
		if (!reg) return;
		for (const n of (await reg.getNotifications?.()) ?? []) n.close();
		await (await reg.pushManager?.getSubscription())?.unsubscribe();
	};
	await within(2_000, all()).catch(() => {});
}
