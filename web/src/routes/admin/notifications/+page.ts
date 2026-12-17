import { api } from '#lib/api.ts';
import { orNoPage } from '#lib/features.ts';

// R93h, R94: not there to anyone the notifications feature isn't open to,
// nor to anybody while it's off.
export const load = () => orNoPage(api.notificationSettings());
