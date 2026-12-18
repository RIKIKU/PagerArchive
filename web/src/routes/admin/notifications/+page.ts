import { redirect } from '@sveltejs/kit';
import { api } from '#lib/api.ts';
import { orNoPage } from '#lib/features.ts';
import { movedTo } from '#lib/nav.ts';

// R95d: this page is now a section of Notifications and events, and its
// address goes there; R93h, R94b: still to nobody the notifications feature
// isn't open to, nor to anybody while it's off: to them it's an address with
// no page, as before.
export async function load() {
	await orNoPage(api.notificationSettings());
	redirect(308, movedTo('/admin/notifications')!);
}
