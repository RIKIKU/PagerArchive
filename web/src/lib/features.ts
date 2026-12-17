// Features being tried out (R94, ADR 0070). The server decides who can see
// each, on every request; the web app only follows: it leaves out what the
// server says isn't open to this person, and shows an address the server
// answers 404 for as one with no page. docs/features.md says how to put a
// new feature behind it.
import { error } from '@sveltejs/kit';
import { ApiError, type Me } from './api.ts';

/** The keys of the features being tried out (internal/features: Declared). */
export type FeatureKey = 'notifications';

/** Whether a feature is open to this person, as the server says on /api/v1/me. */
export const featureOpen = (me: Pick<Me, 'features'> | undefined, key: FeatureKey): boolean => me?.features?.includes(key) === true;

/** What a feature's page starts with, or the page there is for an address
 * with no page, when the server says there's nothing there: the feature
 * isn't open to this person. Any other failure is the page's to show. Use
 * it in the page's load function, with the feature's own API call. */
export async function orNoPage<T>(asked: Promise<T>): Promise<{ given?: T; failed?: string }> {
	try {
		return { given: await asked };
	} catch (e) {
		if (e instanceof ApiError && e.status === 404) error(404, 'Not Found');
		return { failed: (e as Error).message };
	}
}
