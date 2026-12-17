import { api } from '#lib/api.ts';
import { orNoPage } from '#lib/notifications.ts';

// R93h: asked of the server each time, not of the account as it was when the
// app was opened.
export const load = () => orNoPage(api.notifications());
