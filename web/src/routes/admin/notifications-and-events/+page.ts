import { api, ApiError, type NotificationSettings } from '#lib/api.ts';

// R95c (R93h, R94b): Notification settings is a section here only for those
// the server answers its settings for; to anyone else, and to everybody while
// notifications are Off, it isn't there at all, and the page has Large event
// settings alone. Asked before the page shows, so nothing moves or flickers.
export async function load(): Promise<{ notifications: { given?: NotificationSettings; failed?: string } | null }> {
	try {
		return { notifications: { given: await api.notificationSettings() } };
	} catch (e) {
		if (e instanceof ApiError && e.status === 404) return { notifications: null };
		return { notifications: { failed: (e as Error).message } };
	}
}
