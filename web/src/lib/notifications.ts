// What the Notifications page says (R93a-R93c), and whom it's there for.
import { error } from '@sveltejs/kit';
import { ApiError } from './api.ts';

/** From here a day, adding one takes a second tap (R93b). */
const BUSY = 20;
export const busy = (perDay: number) => Math.round(perDay) >= BUSY;

/** "about 2 a day", from last week's jobs. */
export function rate(perDay: number): string {
	if (perDay === 0) return 'none';
	return perDay < 1 ? 'less than 1 a day' : `about ${Math.round(perDay)} a day`;
}

export const sentence = (s: string) => s.charAt(0).toUpperCase() + s.slice(1);

/** How late they're sent, in words. */
export const late = (minutes: number) => (minutes === 1 ? 'a minute' : `${minutes} minutes`);

/** What a page here starts with, or the page there is for an address with no
 * page, when the server says there's nothing there: notifications aren't for
 * this person (R93h). Any other failure is the page's to show. */
export async function orNoPage<T>(asked: Promise<T>): Promise<{ given?: T; failed?: string }> {
	try {
		return { given: await asked };
	} catch (e) {
		if (e instanceof ApiError && e.status === 404) error(404, 'Not Found');
		return { failed: (e as Error).message };
	}
}
