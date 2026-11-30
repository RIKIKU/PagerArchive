// R92g: the radio's list of the channels it has live, as the API last had
// it, shared by every Listen link on the page. Read as a view loads, and
// again once it's more than a minute old; anything that goes wrong (no
// list yet, the API not answering, not allowed) is no list, and every
// channel is linked: failing open. Only read when the link shows at all.
import { api } from './api.ts';

/** How long the list is used before it's read again. */
const FRESH_MS = 60_000;

export const live = $state({ set: null as ReadonlySet<number> | null });

let readAt = 0;
let reading: Promise<void> | undefined;

/** Reads the list unless it's fresh, or being read. */
export function refreshLiveChannels(): Promise<void> {
	if (reading) return reading;
	if (readAt && Date.now() - readAt < FRESH_MS) return Promise.resolve();
	reading = api
		.liveChannels()
		.then((l) => {
			live.set = Array.isArray(l.channels) ? new Set(l.channels) : null;
		})
		.catch(() => {
			live.set = null;
		})
		.finally(() => {
			readAt = Date.now();
			reading = undefined;
		});
	return reading;
}
