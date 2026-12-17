import { api } from '#lib/api.ts';
import { orNoPage } from '#lib/notifications.ts';

// R93h: to anyone but an admin, not there while notifications are for admins
// only.
export const load = () => orNoPage(api.notificationSettings());
