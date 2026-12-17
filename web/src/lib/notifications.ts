// What the Notifications page says (R93a-R93c). Whom it's there for is the
// notifications feature's (R93h, R94: features.ts).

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

