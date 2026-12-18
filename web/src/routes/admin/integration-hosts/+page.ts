import { redirect } from '@sveltejs/kit';
import { movedTo } from '#lib/nav.ts';

// R95d: this page is now a section of another; its address goes there, so a
// bookmark or an old link never breaks.
export const load = () => redirect(308, movedTo('/admin/integration-hosts')!);
