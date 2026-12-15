/// <reference types="node" />
// SPEC.md section 11, step 2, in a real browser against the full compose
// stack (scripts/stack-e2e.sh): an admin is created, invites a test user,
// and the test user enrols with a code sent to an allowed test domain,
// caught by Mailpit. Authentik's own pages are used, as a person would. Then
// A81 (ADR 0021): link scanners, resending, two browsers finishing at once,
// and the limit on code emails (R44a).
import { test, expect, type Browser, type Page, type APIRequestContext } from '@playwright/test';
import AxeBuilder from '@axe-core/playwright';
import { execFileSync } from 'node:child_process';
import { readFileSync } from 'node:fs';
import { join } from 'node:path';

const MAILPIT = process.env.PA_MAILPIT_URL ?? 'http://localhost:8025';
const DOMAIN = process.env.PA_TEST_DOMAIN ?? 'example.test';
const OWNER = process.env.PA_OWNER_EMAIL ?? `owner@${DOMAIN}`;
// The made-up test icons (ADR 0011).
const testIcon = (name: string) => join(process.cwd(), '..', 'testdata', 'icons', name);

/**
 * The text of the newest email to address after since whose subject has
 * subject. Authentik's worker sends it from its queue, so it can take a
 * while; the stack scripts start the tests only once that queue is empty
 * (stack_wait_worker in scripts/stack-lib.sh), so 30 s is plenty, and a
 * miss says what did reach the catcher for that address.
 */
async function mail(request: APIRequestContext, address: string, subject: string, since: Date): Promise<string> {
	const deadline = Date.now() + 30_000;
	let seen: { ID: string; Created: string; Subject: string }[] = [];
	while (Date.now() < deadline) {
		const res = await request.get(`${MAILPIT}/api/v1/search`, { params: { query: `to:"${address}"` } });
		seen = ((await res.json()) as { messages: typeof seen }).messages;
		const m = seen.find((m) => new Date(m.Created) > since && m.Subject.includes(subject));
		if (m) return ((await (await request.get(`${MAILPIT}/api/v1/message/${m.ID}`)).json()) as { Text: string }).Text;
		await new Promise((r) => setTimeout(r, 300));
	}
	const got = seen.map((m) => `"${m.Subject}" at ${m.Created}`).join(', ') || 'none';
	throw new Error(`no "${subject}" email to ${address} within 30 s of ${since.toISOString()}; the catcher had for that address: ${got}`);
}

/** The password enrol sets for someone of this name. */
const passwordOf = (name: string) => `correct horse ${name.toLowerCase()} staple`;

/** Fills in Authentik's enrolment pages: name and password, then the emailed code. */
async function enrol(page: Page, request: APIRequestContext, email: string, name: string) {
	const since = new Date(Date.now() - 2000);
	const password = passwordOf(name);
	await page.locator('ak-flow-executor input[name="name"]').fill(name);
	await page.locator('ak-flow-executor input[name="password"]').fill(password);
	await page.locator('ak-flow-executor input[name="password_repeat"]').fill(password);
	await page.locator('ak-flow-executor button[type="submit"]').click();
	const code = /\b\d{6}\b/.exec(await mail(request, email, 'code', since))?.[0];
	expect(code, 'code in the email').toBeTruthy();
	await page.locator('ak-flow-executor input[name="code"]').fill(code!);
	await page.locator('ak-flow-executor button[type="submit"]').click();
}

/**
 * Answers one of Authentik's flow pages. The page redraws while its loading
 * overlay is up, which empties a field filled in before that: Authentik
 * 2026.8's <ak-loading-overlay>, 2026.11's .ak-c-flow-overlay, which is always
 * there and only shown while loading.
 *
 * Every field is looked for inside the flow executor. Its sign-in page also
 * keeps a form of its own outside it, for password managers, with a `password`
 * and a `code` field. Once 2026.11 dropped <ak-loading-overlay>, waiting for it
 * waited for nothing, and a page-wide `input[name="password"]` found that
 * form's field while the address was still being sent, before the password
 * page had replaced the sign-in page.
 */
async function answer(page: Page, field: string, value: string) {
	const input = page.locator(`ak-flow-executor input[name="${field}"]`);
	await expect(input).toBeVisible({ timeout: 30_000 });
	await expect(page.locator('ak-loading-overlay, .ak-c-flow-overlay').filter({ visible: true })).toHaveCount(0, { timeout: 30_000 });
	await input.fill(value);
	await page.locator('ak-flow-executor button[type="submit"]').click();
}

test('§11 steps 2 and 3: the first admin invites a test user, who enrols; a client feeds pages they see live, parsed and on the map; A57 icons', async ({ browser, request, baseURL }) => {
	test.setTimeout(180_000);
	const app = new URL(baseURL!).origin;

	// The first admin (INITIAL_ADMIN_EMAIL) sets up their account, starting
	// from the app's address as a person would: on a new install, a signed-out
	// visitor is sent to the sign-in page, which offers the set-up.
	const admin = await (await browser.newContext()).newPage();
	await admin.goto('/');
	await admin.waitForURL((u) => u.origin === app && u.pathname === '/signin');
	// Authentik's page draws its form when the flow executor answers: wait
	// for that answer, not a fixed time (it can be slow after a cold start).
	const flowAnswered = admin.waitForResponse((r) => r.url().includes('/api/v3/flows/executor/') && r.request().method() === 'GET', { timeout: 120_000 });
	await admin.getByRole('button', { name: 'Set up the first admin' }).click();
	await flowAnswered;
	await expect(admin.locator('ak-flow-executor input[name="password"]')).toBeVisible();
	await enrol(admin, request, OWNER, 'Owner Person');
	await admin.waitForURL((u) => u.origin === app && u.pathname === '/');
	await expect(admin.getByRole('navigation', { name: 'Main' }).getByRole('link', { name: 'Admin' })).toBeVisible();
	await admin.screenshot({ path: test.info().outputPath('1-admin-signed-in.png') });

	// Once an admin exists, a signed-out visitor goes straight to Authentik.
	const visitor = await (await browser.newContext()).newPage();
	await visitor.goto('/');
	await visitor.waitForURL((u) => u.origin !== app && u.pathname.startsWith('/if/flow/'));

	// R44c, A78: from that visitor's fresh browser, the first admin signs in
	// with the address and password they enrolled with, and is the admin.
	await answer(visitor, 'uidField', OWNER);
	await answer(visitor, 'password', passwordOf('Owner Person'));
	await visitor.waitForURL((u) => u.origin === app && u.pathname === '/', { timeout: 30_000 });
	await expect(visitor.getByRole('navigation', { name: 'Main' }).getByRole('link', { name: 'Admin' })).toBeVisible();
	await visitor.goto('/account/profile');
	await expect(visitor.locator('dl')).toContainText(OWNER);
	await visitor.context().close();

	// R44c, A78: from another fresh browser, forgot-password reaches the code
	// step for that account, and the code goes to their address.
	const forgetful = await (await browser.newContext()).newPage();
	await forgetful.goto('/');
	await forgetful.waitForURL((u) => u.origin !== app && u.pathname.startsWith('/if/flow/'));
	await forgetful.getByRole('link', { name: /forgot/i }).click();
	const resetAsked = new Date(Date.now() - 2000);
	await answer(forgetful, 'uidField', OWNER);
	await expect(forgetful.locator('ak-flow-executor input[name="code"]')).toBeVisible();
	expect(/\b\d{6}\b/.exec(await mail(request, OWNER, 'code', resetAsked))?.[0], 'code in the reset email').toBeTruthy();
	await forgetful.context().close();
	console.log('R44c: a fresh browser signed in as the first admin; forgot-password reached the code step for that account');

	// The admin invites the test user.
	const tester = `tester@${DOMAIN}`;
	const since = new Date(Date.now() - 2000);
	await admin.goto('/account/invite'); // its own page since M13 (ADR 0015)
	await admin.getByLabel('Their email address').fill(tester);
	await admin.getByRole('button', { name: 'Send invitation' }).click();
	await expect(admin.getByRole('status').filter({ hasText: `Invitation sent to ${tester}` })).toBeVisible();
	const link = /https?:\/\/\S+itoken=[0-9a-f-]+/.exec(await mail(request, tester, 'invited', since))?.[0];
	expect(link, 'invitation link in the email').toBeTruthy();

	// The test user follows the link and enrols with the emailed code.
	const user = await (await browser.newContext()).newPage();
	await user.goto(link!);
	await enrol(user, request, tester, 'Test Person');
	await user.waitForURL((u) => u.origin === app && u.pathname === '/');
	await expect(user.getByRole('status').filter({ hasText: 'Live' })).toBeVisible();
	await user.goto('/account/profile');
	await expect(user.locator('dl')).toContainText(tester);
	await expect(user.locator('dl')).toContainText('User');
	await expect(user.locator('dl')).toContainText(`Owner Person (${OWNER})`);
	await expect(user.getByRole('navigation', { name: 'Main' }).getByRole('link', { name: 'Admin' })).toHaveCount(0);
	await user.screenshot({ path: test.info().outputPath('2-test-user-signed-in.png') });

	// The admin sees them, invited by the admin.
	await admin.goto('/admin/users');
	await expect(admin.locator('li').filter({ hasText: tester })).toContainText(`Invited by Owner Person (${OWNER})`);
	console.log(`§11 step 2: ${OWNER} set up as admin, invited ${tester}, who enrolled with the emailed code and is signed in as a user`);

	// §11 step 3: a client container is fed fixture lines through stdin (no
	// radio). Each page appears in the signed-in browser within 2 seconds,
	// with its parsed fields, grouping and a map point.
	await user.goto('/');
	await expect(user.getByRole('status').filter({ hasText: 'Live' })).toBeVisible();
	const golden = [
		[100001, '@@EX0000001 HSF1 SMOKE FROM ROOF @ 12 FICTION ST, MADEUPTON GRID 123456 UNITS T1 T2 #STN1'],
		[100002, '@@EX0000002 GRS3 GRASS FIRE @ SAMPLE RD, MADEUPTON #STN2'],
		[100001, 'HbRE EX0000001 CREWS RETURNING #STN1'],
		[100001, 'QDTraining Tuesday 7pm at the station']
	] as const;
	const lines = [
		...golden.map(([capcode, text]) => `POCSAG512: Address:  ${capcode}  Function: 0  Alpha:   ${text}`),
		// A1: every call sign's copy, one job.
		...[1, 2, 3, 4].map((n) => `POCSAG512: Address:  10000${n}  Function: 0  Alpha:   @@EX0000004 HSF1 SMOKE FROM SHED @ 3 FICTION ST, MADEUPTON #STN${n}`)
	];
	execFileSync('docker', ['run', '-i', '--rm', '--network', process.env.PA_NETWORK!, '-e', 'SERVER_URL=http://pagerarchive-api:8080',
		'-e', 'CLIENT_ID=section11', '-e', `CLIENT_KEY=${process.env.PA_CLIENT_KEY}`, process.env.PA_CLIENT_IMAGE!], { input: lines.join('\n') + '\n' });
	const posted = Date.now(); // the client has posted every line and exited
	const list = user.getByTestId('message-list');
	await expect(list.locator('article')).toHaveCount(lines.length, { timeout: 2000 });
	console.log(`§11 step 3: all ${lines.length} pages shown ${Date.now() - posted} ms after the client finished posting`);
	await expect(list.locator('article').filter({ hasText: 'SMOKE FROM ROOF' })).not.toContainText('@@');

	// Parsed fields (golden row 1).
	await list.locator('article').filter({ hasText: 'SMOKE FROM ROOF' }).locator('a.open').click();
	const details = user.locator('dl').first();
	for (const v of ['EX0000001', 'HSF1', 'SMOKE FROM ROOF', '12 FICTION ST', 'MADEUPTON', '123456', 'T1, T2', 'STN1']) await expect(details).toContainText(v);
	await expect(user.getByTestId('location')).toContainText('From the address');
	// Grouping: the follow-up joins job EX0000001, and A1's copies are one job.
	await user.goto('/jobs/EX0000001');
	await expect(user.locator('main article')).toHaveCount(2);
	await user.goto('/jobs/EX0000004');
	await expect(user.locator('main article')).toHaveCount(4);
	// Map points for the addresses in the example address dataset.
	await user.goto('/map');
	await expect(user.getByTestId('map')).toHaveAttribute('data-ready', 'true', { timeout: 15_000 });
	const located = user.getByTestId('located-list');
	await expect(located.locator('li')).toHaveCount(6); // rows 1 and 2, and A1's 4 copies
	await expect(located.locator('li').filter({ hasText: 'GRASS FIRE' })).toContainText('Street (approximate)');
	await user.waitForTimeout(1500); // let the map finish drawing for the screenshot
	await user.screenshot({ path: test.info().outputPath('3-map.png') });
	console.log('§11 step 3: parsed fields, job grouping and 6 map points checked');

	// A57 on the full stack (R65, R66): the admin uploads the made-up test
	// icon to "Example Fire" in the browser; an SVG, a 200 KB PNG and a text
	// file renamed .png are refused with the reason. The test user's list
	// shows the icon beside "Station 1" with "Example Fire Service" as its
	// text alternative, in light and dark mode (axe passes), and the page
	// requests nothing from anywhere but PagerArchive.
	await admin.goto('/admin/templates');
	await admin.getByTestId('template-table').getByRole('link', { name: 'Example Fire' }).click();
	await admin.getByLabel('Add an icon').setInputFiles(testIcon('example-icon.png'));
	await admin.getByRole('button', { name: 'Upload icon' }).click();
	const current = admin.getByTestId('current-icon').getByRole('img', { name: 'Example Fire Service' });
	await expect(current).toBeVisible();
	const src = (await current.getAttribute('src'))!;
	for (const [file, reason] of [
		['example.svg', "SVG icons aren't accepted"],
		['large-200kb.png', 'An icon file can be at most 100 KB'],
		['not-an-image.png', 'Icons must be PNG, ICO, GIF, JPEG or WebP images']
	]) {
		await admin.getByLabel('Replace it with').setInputFiles(testIcon(file));
		await admin.getByRole('button', { name: 'Replace icon' }).click();
		await expect(admin.getByTestId('icon-error'), file).toContainText(reason);
		await expect(current, file).toHaveAttribute('src', src);
	}
	const origins = new Set<string>();
	user.on('request', (r) => {
		if (!r.url().startsWith('data:')) origins.add(new URL(r.url()).origin);
	});
	for (const scheme of ['light', 'dark'] as const) {
		await user.emulateMedia({ colorScheme: scheme });
		await user.goto('/');
		await expect(user.getByRole('status').filter({ hasText: 'Live' })).toBeVisible();
		const row = list.locator('article').filter({ hasText: 'SMOKE FROM ROOF' });
		const img = row.getByRole('img', { name: 'Example Fire Service' });
		await expect(img).toHaveAttribute('src', src);
		await expect.poll(() => img.evaluate((i: HTMLImageElement) => i.complete && i.naturalWidth)).toBe(64);
		await expect(img.locator('xpath=../following-sibling::a[1]')).toHaveText('Station 1');
		expect(await img.locator('..').evaluate((t) => getComputedStyle(t).backgroundColor)).toBe('rgb(255, 255, 255)');
		const results = await new AxeBuilder({ page: user }).withTags(['wcag2a', 'wcag2aa', 'wcag21a', 'wcag21aa']).analyze();
		expect(results.violations.map((v) => `${v.id}: ${v.nodes.map((n) => n.target.join(' ')).join('; ')}`), scheme).toEqual([]);
		await user.screenshot({ path: test.info().outputPath(`4-icons-${scheme}.png`) });
	}
	expect([...origins], 'origins the page requested').toEqual([app]);
	console.log(`A57: icon ${src} shown beside Station 1 in light and dark mode; 3 files refused; origins requested: ${[...origins].join(' ')}`);
});

/**
 * The browser is signed in, on the app's message list. It checks the page,
 * not a load event: one after the redirect from Authentik can be missed.
 */
async function inApp(page: Page, app: string) {
	await expect.poll(() => { const u = new URL(page.url()); return u.origin + u.pathname; }, { timeout: 30_000 }).toBe(`${app}/`);
	await expect(page.getByRole('navigation', { name: 'Main' })).toBeVisible({ timeout: 30_000 });
}

/** Signs in on Authentik's pages, from the app's address, in a fresh browser. */
async function signIn(browser: Browser, app: string, email: string, name: string): Promise<Page> {
	const page = await (await browser.newContext()).newPage();
	await page.goto('/');
	await page.waitForURL((u) => u.origin !== app && u.pathname.startsWith('/if/flow/'));
	await answer(page, 'uidField', email);
	await answer(page, 'password', passwordOf(name));
	await inApp(page, app);
	return page;
}

/** The invitation link in an email. */
function linkIn(text: string): string {
	const link = /https?:\/\/\S+itoken=[0-9a-f-]+/.exec(text)?.[0];
	expect(link, 'invitation link in the email').toBeTruthy();
	return link!;
}

/** The link in a resend's email: the newest invitation email whose link isn't
 * the old one. The first email can be inside `since`'s 2 seconds of slack, so
 * waiting for any email could return it before the resend's arrives. */
async function resentLink(request: APIRequestContext, address: string, since: Date, old: string): Promise<string> {
	const deadline = Date.now() + 30_000;
	for (;;) {
		const link = linkIn(await mail(request, address, 'invited', since));
		if (link !== old || Date.now() > deadline) return link;
		await new Promise((r) => setTimeout(r, 300));
	}
}

/** Sends an invitation from the invite page and returns the emailed link. */
async function inviteFrom(page: Page, request: APIRequestContext, address: string): Promise<string> {
	const since = new Date(Date.now() - 2000);
	await page.goto('/account/invite');
	await page.getByLabel('Their email address').fill(address);
	await page.getByRole('button', { name: 'Send invitation' }).click();
	// The API waits on Authentik to make and email the invitation.
	await expect(page.getByRole('status').filter({ hasText: `Invitation sent to ${address}` })).toBeVisible({ timeout: 30_000 });
	return linkIn(await mail(request, address, 'invited', since));
}

/** Fills in the enrolment page's name and password, and waits for the code page. */
async function toCodePage(page: Page, name: string) {
	await expect(page.locator('ak-flow-executor input[name="name"]')).toBeVisible({ timeout: 30_000 });
	await page.locator('ak-flow-executor input[name="name"]').fill(name);
	await page.locator('ak-flow-executor input[name="password"]').fill(passwordOf(name));
	await page.locator('ak-flow-executor input[name="password_repeat"]').fill(passwordOf(name));
	await page.locator('ak-flow-executor button[type="submit"]').click();
	await expect(page.locator('ak-flow-executor input[name="code"]')).toBeVisible({ timeout: 30_000 });
}

/**
 * A mail provider's link scanner: a headless browser with no cookies, from
 * its own address, opens the link and runs the enrolment page as far as it
 * goes without the code. Authentik takes the address from X-Forwarded-For,
 * because the browser reaches it through Docker's bridge, a trusted proxy.
 */
async function scan(browser: Browser, request: APIRequestContext, link: string, address: string, from: string) {
	const ctx = await browser.newContext({ extraHTTPHeaders: { 'X-Forwarded-For': from } });
	const page = await ctx.newPage();
	const since = new Date(Date.now() - 500);
	await page.goto(link);
	await toCodePage(page, 'Link Scanner');
	// Reaching the code page emails the invitee a code. Wait for it, and then
	// past the 2 s that enrol looks back, so the invitee's own code is the one
	// enrol finds.
	await mail(request, address, 'code', since);
	await new Promise((r) => setTimeout(r, 2500));
	await ctx.close();
}

/** A replaced or used link is refused: Authentik doesn't offer enrolment. */
async function refused(browser: Browser, link: string, what: string) {
	const ctx = await browser.newContext();
	const page = await ctx.newPage();
	await page.goto(link);
	await expect(page.getByText(/invalid invite|not found/i).first(), what).toBeVisible({ timeout: 30_000 });
	await expect(page.locator('ak-flow-executor input[name="name"]'), what).toHaveCount(0);
	await ctx.close();
}

/** Runs SQL in the stack's database: the app's (postgres) or Authentik's. */
function sql(database: string, statement: string) {
	execFileSync('docker', ['compose', '-f', '../compose.yaml', '-f', '../deploy/test/compose.yaml', 'exec', '-T',
		'-e', 'PGOPTIONS=-c search_path=pagerarchive,public', 'db',
		'psql', '-q', '-v', 'ON_ERROR_STOP=1', '-U', 'postgres', '-d', database, '-c', statement]);
}

/** The row for address in a list of invitations or users. */
const rowFor = (page: Page, address: string) => page.locator('li').filter({ hasText: address });

type Listed = { id: number; email: string; status: string; expires_at: string };

// Runs after the test above, which made the first admin and the test user.
test('A81: invitations survive link scanners, and resending (R43a, R43d)', async ({ browser, request, baseURL }) => {
	test.setTimeout(420_000);
	const app = new URL(baseURL!).origin;
	const admin = await signIn(browser, app, OWNER, 'Owner Person');

	// User A.
	const a = `a81-a@${DOMAIN}`;
	const aPage = await (await browser.newContext()).newPage();
	await aPage.goto(await inviteFrom(admin, request, a));
	await enrol(aPage, request, a, 'Inviter A');
	await inApp(aPage, app);

	// A invites g. A link scanner runs the page twice, from two addresses.
	const g = `g@${DOMAIN}`;
	const gLink = await inviteFrom(aPage, request, g);
	await scan(browser, request, gLink, g, '192.0.2.10');
	await scan(browser, request, gLink, g, '198.51.100.20');
	await aPage.goto('/account/invite');
	await expect(rowFor(aPage, g), "still waiting in A's list after the scans").toContainText('Waiting');
	// G opens the same link, enters the emailed code and enrols, A as inviter.
	const gPage = await (await browser.newContext()).newPage();
	await gPage.goto(gLink);
	await enrol(gPage, request, g, 'Person G');
	await inApp(gPage, app);
	await gPage.goto('/account/profile');
	await expect(gPage.locator('dl')).toContainText(`Inviter A (${a})`);
	await aPage.goto('/account/invite');
	await expect(rowFor(aPage, g)).toContainText('Joined');
	await refused(browser, gLink, 'a used link');
	console.log('A81: two scans from two addresses left the invitation waiting; G enrolled with the same link, A recorded as inviter; the used link is refused');

	// A's invitation to h expires (in the app and in Authentik); A resends it.
	const h = `h@${DOMAIN}`;
	const hOld = await inviteFrom(aPage, request, h);
	sql('postgres', `UPDATE invitations SET expires_at = now() - interval '1 minute' WHERE email = '${h}'`);
	sql('authentik', `UPDATE authentik_stages_invitation_invitation SET expires = now() - interval '1 minute' WHERE fixed_data->>'email' = '${h}'`);
	await aPage.goto('/account/invite');
	await expect(rowFor(aPage, h)).toContainText('Expired');
	const resent = new Date(Date.now() - 2000);
	await aPage.getByRole('button', { name: `Resend: invitation to ${h}` }).click();
	await expect(aPage.getByRole('status').filter({ hasText: `sent to ${h} again` })).toBeVisible();
	const hNew = await resentLink(request, h, resent, hOld);
	expect(hNew, 'a new link').not.toBe(hOld);
	await expect(rowFor(aPage, h), 'one invitation to h').toHaveCount(1);
	await expect(rowFor(aPage, h)).toContainText('Waiting');
	const mine = (await (await aPage.request.get('/api/v1/invitations')).json()) as Listed[];
	const hRows = mine.filter((i) => i.email === h);
	expect(hRows.map((i) => i.status)).toEqual(['pending']);
	const days = (new Date(hRows[0].expires_at).getTime() - Date.now()) / 86_400_000;
	expect(days, 'a new 7 days').toBeGreaterThan(6.99);
	expect(days).toBeLessThanOrEqual(7);
	await refused(browser, hOld, 'the old link after a resend');
	const hPage = await (await browser.newContext()).newPage();
	await hPage.goto(hNew);
	await enrol(hPage, request, h, 'Person H');
	await inApp(hPage, app);
	await hPage.goto('/account/profile');
	await expect(hPage.locator('dl')).toContainText(`Inviter A (${a})`);
	console.log('A81: the expired invitation to h was resent: a new link for 7 days, the old one refused, one waiting invitation, H enrolled with A as inviter');

	// The admin resends B's waiting invitation from B's page in Administration.
	const b = `tester@${DOMAIN}`;
	const bPage = await signIn(browser, app, b, 'Test Person');
	const j = `j@${DOMAIN}`;
	const jOld = await inviteFrom(bPage, request, j);
	await admin.goto('/admin/users');
	await rowFor(admin, b).first().getByRole('link').first().click();
	await admin.waitForURL((u) => /^\/admin\/users\/\d+$/.test(u.pathname));
	const jResent = new Date(Date.now() - 2000);
	await admin.getByRole('button', { name: `Resend: invitation to ${j}` }).click();
	await expect(admin.getByRole('status').filter({ hasText: `sent to ${j} again` })).toBeVisible();
	const jNew = await resentLink(request, j, jResent, jOld);
	expect(jNew).not.toBe(jOld);
	await bPage.goto('/account/invite');
	await expect(rowFor(bPage, j), "still in B's list").toContainText('Waiting');
	await admin.goto('/admin/users');
	await expect(rowFor(admin, j)).toContainText('From Test Person');
	await refused(browser, jOld, "B's old link after the admin's resend");
	console.log("A81: the admin resent B's invitation: B is still its inviter, B's old link is refused");

	// A can't resend a used invitation.
	await aPage.goto('/account/invite');
	await expect(rowFor(aPage, g)).toContainText('Joined');
	await expect(aPage.getByRole('button', { name: `Resend: invitation to ${g}` })).toHaveCount(0);
	const used = mine.find((i) => i.email === g)!;
	const res = await aPage.request.post(`/api/v1/invitations/${used.id}/resend`);
	expect(res.status(), 'resending a used invitation').toBe(409);
	console.log('A81: resending a used invitation is refused');

	// R43a: finishing enrolment twice, from two browsers at once, makes one account.
	const k = `k@${DOMAIN}`;
	const kLink = await inviteFrom(aPage, request, k);
	const racers: Page[] = [];
	const codes: string[] = [];
	for (const name of ['Racer One', 'Racer Two']) {
		const p = await (await browser.newContext()).newPage();
		const since = new Date(Date.now() - 500);
		await p.goto(kLink);
		await toCodePage(p, name);
		codes.push(/\b\d{6}\b/.exec(await mail(request, k, 'code', since))![0]);
		racers.push(p);
		await new Promise((r) => setTimeout(r, 1100)); // so the next code's email is newer
	}
	expect(codes[0], 'each browser has its own code').not.toBe(codes[1]);
	await Promise.all(racers.map((p, i) => p.locator('ak-flow-executor input[name="code"]').fill(codes[i])));
	await Promise.all(racers.map((p) => p.locator('ak-flow-executor button[type="submit"]').click()));
	const outcomes = await Promise.allSettled(racers.map((p) => inApp(p, app)));
	expect(outcomes.filter((o) => o.status === 'fulfilled'), 'one browser finishes enrolment').toHaveLength(1);
	await admin.goto('/admin/users');
	await expect(rowFor(admin, k), 'one account for k').toHaveCount(1);
	console.log('A81: two browsers finishing one invitation at once made one account; the other was refused');

	// R44a: an invitation's enrolment sends at most 5 code emails an hour,
	// across runs, addresses and a resend; a sixth run is told when to try
	// again and sends nothing.
	const m = `m@${DOMAIN}`;
	let mLink = await inviteFrom(aPage, request, m);
	const run = async (i: number) => {
		const ctx = await browser.newContext({ extraHTTPHeaders: { 'X-Forwarded-For': `203.0.113.${i}` } });
		const page = await ctx.newPage();
		await page.goto(mLink);
		return { ctx, page };
	};
	for (let i = 1; i <= 5; i++) {
		if (i === 4) {
			await aPage.goto('/account/invite');
			const since = new Date(Date.now() - 2000);
			await aPage.getByRole('button', { name: `Resend: invitation to ${m}` }).click();
			await expect(aPage.getByRole('status').filter({ hasText: `sent to ${m} again` })).toBeVisible();
			mLink = await resentLink(request, m, since, mLink);
		}
		// Not looking back: the previous run's email came just before.
		const since = new Date();
		const { ctx, page } = await run(i);
		await toCodePage(page, `Run ${i}`);
		await mail(request, m, 'code', since);
		await ctx.close();
	}
	const sixthSince = new Date();
	const { ctx: sixth, page: sixthPage } = await run(6);
	await expect(sixthPage.locator('ak-flow-executor input[name="name"]')).toBeVisible({ timeout: 30_000 });
	await sixthPage.locator('ak-flow-executor input[name="name"]').fill('Run 6');
	await sixthPage.locator('ak-flow-executor input[name="password"]').fill(passwordOf('Run 6'));
	await sixthPage.locator('ak-flow-executor input[name="password_repeat"]').fill(passwordOf('Run 6'));
	await sixthPage.locator('ak-flow-executor button[type="submit"]').click();
	const wait = sixthPage.getByText(/sent 5 code emails in the last hour.*Try again after \d\d:\d\d UTC, in \d+ minutes?/);
	await expect(wait, 'the sixth run is told when to try again').toBeVisible({ timeout: 30_000 });
	await expect(sixthPage.locator('ak-flow-executor input[name="code"]')).toHaveCount(0);
	const told = await wait.textContent();
	await new Promise((r) => setTimeout(r, 15_000)); // longer than a code email takes
	const sixthMail = (await (await request.get(`${MAILPIT}/api/v1/search`, { params: { query: `to:"${m}"` } })).json()) as { messages: { Created: string; Subject: string }[] };
	expect(sixthMail.messages.filter((x) => new Date(x.Created) > sixthSince && x.Subject.includes('code')), 'no code email for the sixth run').toHaveLength(0);
	await sixth.close();
	console.log(`A81: five runs of one invitation, a resend among them, sent five code emails; the sixth sent none and said: ${told}`);
});

/**
 * A117 (R40b, ADR 0038): signs out from the account menu and checks it ended
 * both sessions: the browser ends on the app's own signed-out page, the
 * app's session is gone, and opening the app sends it to Authentik, which
 * asks for the sign-in again. Leaves the page on Authentik's sign-in.
 */
async function signOutEverywhere(page: Page, request: APIRequestContext, app: string, shot: string) {
	await page.getByRole('button', { name: /Account menu/ }).click();
	await page.getByRole('button', { name: 'Sign out' }).click();
	await page.waitForURL((u) => u.origin === app && u.pathname === '/signin', { timeout: 30_000 });
	expect(new URL(page.url()).search, 'ends on the signed-out page').toBe('?signed_out=1');
	await expect(page.getByRole('status').filter({ hasText: "You've signed out." })).toBeVisible();
	expect((await request.get(`${app}/api/v1/me`)).status(), 'signed out of the app').toBe(401);
	await page.screenshot({ path: test.info().outputPath(shot) });
	console.log(`A117: signing out ended at ${new URL(page.url()).pathname}${new URL(page.url()).search}`);
	// Opening the app: to Authentik, which asks again rather than signing
	// straight back in.
	await page.goto('/');
	await page.waitForURL((u) => u.origin !== app, { timeout: 30_000 });
	await expect(page.locator('ak-flow-executor input[name="uidField"]'), 'Authentik asks for the sign-in again').toBeVisible({ timeout: 30_000 });
	await expect(page.getByRole('navigation', { name: 'Main' })).toHaveCount(0);
	console.log(`A117: opening the app after signing out, Authentik asked for the sign-in again at ${new URL(page.url()).pathname}`);
}

// A117 (R40b): in an ordinary browser tab, signing out ends Authentik's
// session too and comes back to the app's signed-out page; the way back in
// asks for the sign-in again.
test('A117 signing out ends Authentik\'s session too', async ({ browser, baseURL }) => {
	test.setTimeout(120_000);
	const app = new URL(baseURL!).origin;
	const ctx = await browser.newContext();
	const page = await ctx.newPage();
	await page.goto('/');
	await page.waitForURL((u) => u.origin !== app && u.pathname.startsWith('/if/flow/'));
	await answer(page, 'uidField', OWNER);
	await answer(page, 'password', passwordOf('Owner Person'));
	await page.waitForURL((u) => u.origin === app && u.pathname === '/', { timeout: 30_000 });
	await expect(page.getByRole('navigation', { name: 'Main' }).getByRole('link', { name: 'Admin' })).toBeVisible();
	await signOutEverywhere(page, ctx.request, app, 'a117-signed-out.png');
	// And signing in again works.
	await answer(page, 'uidField', OWNER);
	await answer(page, 'password', passwordOf('Owner Person'));
	await page.waitForURL((u) => u.origin === app && u.pathname === '/', { timeout: 30_000 });
	await expect(page.getByRole('navigation', { name: 'Main' }).getByRole('link', { name: 'Admin' })).toBeVisible();
	await ctx.close();
});

// R90, A116 (ADR 0037): an installed app signs in and out through Authentik,
// on its own host, with the app's service worker in control, as it is in an
// app installed on a phone. Sign-in leaves the app's site and comes back to
// it (on a phone, Authentik shows in the app's own browser sheet or custom
// tab); the worker leaves /auth/ to the browser and keeps nothing of it.
test('A116 an installed app signs in and out through Authentik, its service worker in control', async ({ browser, baseURL }) => {
	test.setTimeout(120_000);
	const app = new URL(baseURL!).origin;
	const ctx = await browser.newContext({ serviceWorkers: 'allow' });
	const page = await ctx.newPage();
	const signIn = async () => {
		await page.waitForURL((u) => u.origin !== app && u.pathname.startsWith('/if/flow/'));
		await answer(page, 'uidField', OWNER);
		await answer(page, 'password', passwordOf('Owner Person'));
		await page.waitForURL((u) => u.origin === app && u.pathname === '/', { timeout: 30_000 });
		await expect(page.getByRole('navigation', { name: 'Main' }).getByRole('link', { name: 'Admin' })).toBeVisible();
	};
	const inControl = () => page.evaluate(() => !!navigator.serviceWorker.controller);
	// Each sign-in's return is requested once: a second request would find its
	// state used up ("the sign-in expired"), as navigation preload once made it.
	const callbacks: string[] = [];
	page.on('request', (r) => {
		if (new URL(r.url()).pathname === '/auth/callback') callbacks.push(r.url());
	});

	// Signed out, from the app's start URL: to Authentik and back.
	await page.goto('/');
	await signIn();
	await page.evaluate(async () => {
		await navigator.serviceWorker.ready;
	});
	await page.reload();
	await expect.poll(inControl).toBe(true);
	await expect(page.getByRole('navigation', { name: 'Main' }).getByRole('link', { name: 'Admin' })).toBeVisible();

	// Signing out ends both sessions and comes back to the app (A117).
	await signOutEverywhere(page, ctx.request, app, 'a116-signed-out.png');

	// Back to the app, the worker still in control: signed out of both, so
	// Authentik asks again, and signed in.
	await page.goto('/');
	await signIn();
	console.log('A116: back in the app after signing out, Authentik asked for the sign-in again');
	await expect.poll(inControl).toBe(true);
	const kept = await page.evaluate(async () => {
		const out: string[] = [];
		for (const name of await caches.keys()) for (const r of await (await caches.open(name)).keys()) out.push(new URL(r.url).pathname);
		return out;
	});
	expect(callbacks, 'one return from Authentik per sign-in').toHaveLength(2);
	expect(new Set(callbacks).size).toBe(2);
	expect(kept.length).toBeGreaterThan(0);
	expect(kept.filter((p) => p === '/' || p.startsWith('/auth/') || p.startsWith('/api/') || p.startsWith('/if/'))).toEqual([]);
	console.log(`A116: signed in, out and in again through Authentik with the service worker in control; ${kept.length} shell files kept, none from /auth/ or /api/`);
	await ctx.close();
});

/** Runs SQL in the stack's database and returns what it prints (unaligned, tuples only). */
function sqlOut(database: string, statement: string): string {
	return execFileSync('docker', ['compose', '-f', '../compose.yaml', '-f', '../deploy/test/compose.yaml', 'exec', '-T',
		'-e', 'PGOPTIONS=-c search_path=pagerarchive,public', 'db',
		'psql', '-q', '-At', '-v', 'ON_ERROR_STOP=1', '-U', 'postgres', '-d', database, '-c', statement]).toString().trim();
}

/**
 * A178: a virtual authenticator in this page's browser (Chromium's DevTools
 * protocol), as a phone's or laptop's built-in one: it keeps discoverable
 * passkeys, verifies the user and answers at once, as a fingerprint reader
 * would. The page's own passkeys are read back through it.
 */
async function virtualAuthenticator(page: Page) {
	const cdp = await page.context().newCDPSession(page);
	await cdp.send('WebAuthn.enable', { enableUI: false });
	const { authenticatorId } = await cdp.send('WebAuthn.addVirtualAuthenticator', {
		options: { protocol: 'ctap2', transport: 'internal', hasResidentKey: true, hasUserVerification: true, isUserVerified: true, automaticPresenceSimulation: true }
	});
	return {
		passkeys: async () => (await cdp.send('WebAuthn.getCredentials', { authenticatorId })).credentials,
		lose: () => cdp.send('WebAuthn.clearCredentials', { authenticatorId })
	};
}

/**
 * On Authentik's sign-in page, the person chooses the email field, and their
 * browser offers the passkey it holds for Authentik's host (WebAuthn's
 * conditional mediation, the field's autofill), which they choose. The
 * virtual authenticator chooses for them, often as soon as the page asks,
 * before the field is chosen. No address or password is typed.
 */
async function passkeyAttempt(page: Page) {
	try {
		await page.locator('ak-flow-executor input[name="uidField"]').click({ timeout: 10_000 });
	} catch {
		// answered already
	}
}

/** Signs out from the account menu (A117), ending on the app's signed-out page. */
async function signOutOfApp(page: Page, app: string) {
	await page.goto('/');
	await page.getByRole('banner').getByRole('button', { name: /Account menu/ }).click();
	await page.getByRole('banner').getByRole('button', { name: 'Sign out' }).click();
	await page.waitForURL((u) => u.origin === app && u.pathname === '/signin', { timeout: 30_000 });
	await expect(page.getByRole('status').filter({ hasText: "You've signed out." })).toBeVisible();
}

/** Authentik's record of the newest sign-in for address: how it was proved. */
const lastLoginMethod = (address: string) =>
	sqlOut('authentik', `SELECT context->>'auth_method' FROM authentik_events_event
		WHERE action = 'login' AND "user"->>'email' = '${address}' ORDER BY created DESC LIMIT 1`);

// A178 (R44d, ADR 0059): passkeys, against the real Authentik in Chromium
// with a virtual authenticator. A user adds one from Profile, signs out and
// signs in with it alone; the lock (R44a) and deactivation (R43b) still
// refuse it; a lost one is no lock-out (the emailed-code reset); and for
// someone without one, the sign-in page and password sign-in are as before.
test('A178 passkeys: added from Profile, signing in with one alone; locked and deactivated accounts refused; passwords unchanged', async ({ browser, browserName, request, baseURL }) => {
	test.skip(browserName !== 'chromium', "a virtual authenticator is Chromium's (DevTools protocol)");
	test.setTimeout(300_000);
	const app = new URL(baseURL!).origin;

	// Someone without a passkey (the first admin), in a browser without one:
	// the sign-in page offers nothing new, and the password signs in.
	const plain = await (await browser.newContext()).newPage();
	await plain.goto('/');
	await plain.waitForURL((u) => u.origin !== app && u.pathname.startsWith('/if/flow/'));
	const authentikHost = new URL(plain.url()).hostname;
	await expect(plain.locator('ak-flow-executor input[name="uidField"]')).toBeVisible({ timeout: 30_000 });
	await expect(plain.locator('ak-flow-executor input[name="password"]'), 'no password field on the first page, as before').toHaveCount(0);
	await expect(plain.locator('ak-flow-executor').getByText(/passkey|security key/i), 'no passkey button or text').toHaveCount(0);
	await expect(plain.locator('ak-flow-executor button:visible, ak-flow-executor a.pf-c-button:visible'), 'one button, as before').toHaveCount(1);
	await plain.screenshot({ path: test.info().outputPath('a178-signin-no-passkey.png') });
	await answer(plain, 'uidField', OWNER);
	await answer(plain, 'password', passwordOf('Owner Person'));
	await inApp(plain, app);
	expect(lastLoginMethod(OWNER)).toBe('password');
	console.log('A178: without a passkey, the sign-in page has one field and one button, and the password signs in');

	// A new user, invited by the first admin, enrols in a browser with an
	// authenticator, and adds a passkey from Profile.
	const address = `passkey-${Date.now()}@${DOMAIN}`; // its own on a retry
	const link = await inviteFrom(plain, request, address);
	const ctx = await browser.newContext();
	const page = await ctx.newPage();
	const authenticator = await virtualAuthenticator(page);
	await page.goto(link);
	await enrol(page, request, address, 'Passkey Person');
	await inApp(page, app);
	await page.goto('/account/profile');
	const section = page.getByRole('region', { name: 'Passkeys' });
	await expect(section).toBeVisible();
	await expect(section.getByRole('link', { name: 'See or remove your passkeys' })).toHaveAttribute('href', /\/if\/user\/settings\/credentials$/);
	await page.screenshot({ path: test.info().outputPath('a178-profile.png'), fullPage: true });
	await section.getByRole('link', { name: 'Add a passkey' }).click();
	await page.waitForURL((u) => u.origin === app && u.pathname === '/account/profile', { timeout: 30_000 });
	const passkeys = await authenticator.passkeys();
	expect(passkeys, 'one passkey, for Authentik\'s host').toHaveLength(1);
	expect(passkeys[0].rpId, "Authentik's host name").toBe(authentikHost);
	expect(passkeys[0].isResidentCredential, 'discoverable').toBe(true);
	expect(sqlOut('authentik', `SELECT count(*) FROM authentik_stages_authenticator_webauthn_webauthndevice d JOIN authentik_core_user u ON u.id = d.user_id WHERE u.email = '${address}'`)).toBe('1');
	console.log(`A178: a passkey added from Profile (relying party ${passkeys[0].rpId}), and back on Profile`);

	// Signed out, they sign in with the passkey alone, from the app's address.
	await signOutOfApp(page, app);
	expect((await ctx.request.get(`${app}/api/v1/me`)).status(), 'signed out').toBe(401);
	await page.goto('/');
	await page.waitForURL((u) => u.origin !== app, { timeout: 30_000 });
	await passkeyAttempt(page);
	await inApp(page, app);
	expect(lastLoginMethod(address), 'signed in by passkey').toBe('auth_webauthn_pwl');
	await page.goto('/account/profile');
	await expect(page.locator('dl')).toContainText(address);
	console.log('A178: signed out, then signed in with the passkey alone, no address or password typed');
	// Profile's other link: Authentik's list of the user's devices, where it
	// can be removed.
	await page.getByRole('region', { name: 'Passkeys' }).getByRole('link', { name: 'See or remove your passkeys' }).click();
	await expect(page.getByText('MFA Devices')).toBeVisible({ timeout: 30_000 });
	await expect(page.getByRole('cell', { name: 'WebAuthn Device' }).first(), 'the passkey listed').toBeVisible();
	console.log(`A178: "See or remove your passkeys" lists it at ${new URL(page.url()).pathname}`);

	// Locked (R44a): 5 wrong passwords from another browser lock the account,
	// and their own browser's passkey is refused too, with the lock's message.
	const guesser = await (await browser.newContext()).newPage();
	await guesser.goto('/');
	await guesser.waitForURL((u) => u.origin !== app && u.pathname.startsWith('/if/flow/'));
	await answer(guesser, 'uidField', address);
	for (let i = 0; i < 5; i++) await answer(guesser, 'password', `wrong password ${i}`);
	await expect(guesser.getByText('Request has been denied.'), 'the 5th wrong password ends the run').toBeVisible({ timeout: 30_000 });
	await guesser.context().close();
	await signOutOfApp(page, app);
	await page.goto('/');
	await page.waitForURL((u) => u.origin !== app, { timeout: 30_000 });
	await passkeyAttempt(page);
	await expect(page.getByText('Too many wrong attempts for this account')).toBeVisible({ timeout: 30_000 });
	await expect(page.getByRole('navigation', { name: 'Main' })).toHaveCount(0);
	await page.screenshot({ path: test.info().outputPath('a178-locked.png') });
	console.log('A178: a locked account\'s passkey is refused, with the lock\'s message');
	// The lock's 15 minutes, passed: its failures forgotten.
	sql('authentik', `DELETE FROM authentik_events_event WHERE action = 'login_failed' AND context->>'username' = (SELECT username FROM authentik_core_user WHERE email = '${address}')`);

	// Deactivated (R43b): the admin deactivates them in PagerArchive, which
	// disables them in Authentik, and the passkey signs no one in.
	const users = (await (await plain.context().request.get(`${app}/api/v1/admin/users`)).json()) as { id: number; email: string }[];
	const id = users.find((u) => u.email === address)!.id;
	expect((await plain.context().request.post(`${app}/api/v1/admin/users/${id}/deactivate`, { data: {} })).status()).toBe(200);
	await page.goto('/');
	await page.waitForURL((u) => u.origin !== app && u.pathname.startsWith('/if/flow/'), { timeout: 30_000 });
	await passkeyAttempt(page);
	await page.waitForTimeout(5000);
	await expect(page.getByRole('navigation', { name: 'Main' })).toHaveCount(0);
	expect(new URL(page.url()).origin, 'still on Authentik').not.toBe(app);
	expect(lastLoginMethod(address), 'no new sign-in').toBe('auth_webauthn_pwl');
	expect(sqlOut('authentik', `SELECT count(*) FROM authentik_core_authenticatedsession a JOIN authentik_core_user u ON u.id = a.user_id WHERE u.email = '${address}'`), 'no Authentik session').toBe('0');
	await page.screenshot({ path: test.info().outputPath('a178-deactivated.png') });
	console.log('A178: a deactivated account\'s passkey signs no one in');
	expect((await plain.context().request.post(`${app}/api/v1/admin/users/${id}/reactivate`, { data: {} })).ok(), 'reactivated').toBe(true);

	// Lost (R44d): with the passkey gone from the device, "Forgot password"
	// and the emailed code set a new password, which signs in.
	await authenticator.lose();
	const lost = await (await browser.newContext()).newPage();
	await lost.goto('/');
	await lost.waitForURL((u) => u.origin !== app && u.pathname.startsWith('/if/flow/'));
	await lost.getByRole('link', { name: /forgot/i }).click();
	const asked = new Date(Date.now() - 2000);
	await answer(lost, 'uidField', address);
	const code = /\b\d{6}\b/.exec(await mail(request, address, 'code', asked))?.[0];
	expect(code, 'code in the reset email').toBeTruthy();
	await answer(lost, 'code', code!);
	const fresh = 'a new and different passphrase';
	await expect(lost.locator('ak-flow-executor input[name="password"]')).toBeVisible({ timeout: 30_000 });
	await lost.locator('ak-flow-executor input[name="password"]').fill(fresh);
	await lost.locator('ak-flow-executor input[name="password_repeat"]').fill(fresh);
	await lost.locator('ak-flow-executor button[type="submit"]').click();
	await inApp(lost, app);
	expect(lastLoginMethod(address)).not.toBe('auth_webauthn_pwl');
	console.log('A178: with the passkey lost, the emailed-code reset set a new password and signed in');
	await lost.context().close();
	await ctx.close();
	await plain.context().close();
});

/** Runs Python in Authentik's shell (`ak shell`), as a blueprint's entries would. */
function authentikShell(code: string) {
	execFileSync('docker', ['compose', '-f', '../compose.yaml', '-f', '../deploy/test/compose.yaml', 'exec', '-T', 'authentik-worker',
		'ak', 'shell', '-c', code], { stdio: ['ignore', 'ignore', 'pipe'] });
}

// A179 (R44d, ADR 0059): where adding a passkey comes back to. Only the
// app's own site, or a companion app's (one whose OIDC client signs in with
// PagerArchive's flow, registered with an exact redirect URI); anything
// else, or nothing, comes back to the app's Profile. Never anywhere else.
test('A179 adding a passkey comes back only to the app or a companion app', async ({ browser, browserName, baseURL }) => {
	test.skip(browserName !== 'chromium', "a virtual authenticator is Chromium's (DevTools protocol)");
	test.setTimeout(300_000);
	const app = new URL(baseURL!).origin;
	const companion = 'http://localhost:8099';
	// A companion app's client, as its blueprint in deploy/authentik/blueprints.d would make it.
	authentikShell(`
from authentik.flows.models import Flow
from authentik.providers.oauth2.models import OAuth2Provider, RedirectURI, RedirectURIMatchingMode
flow = Flow.objects.get(slug="pagerarchive-authentication")
p, _ = OAuth2Provider.objects.update_or_create(name="A179 companion", defaults=dict(
    client_id="a179-companion", client_type="public", authentication_flow=flow,
    authorization_flow=Flow.objects.get(slug="default-provider-authorization-implicit-consent"),
    invalidation_flow=Flow.objects.get(slug="default-provider-invalidation-flow")))
p.redirect_uris = [RedirectURI(RedirectURIMatchingMode.STRICT, "${companion}/auth/callback"),
                   RedirectURI(RedirectURIMatchingMode.REGEX, "^https://regex\\.example\\.test/.*$")]
p.save()
`);
	const ctx = await browser.newContext();
	const page = await ctx.newPage();
	await page.route(`${companion}/**`, (r) => r.fulfill({ contentType: 'text/plain', body: 'the companion app' }));
	await page.goto('/');
	await page.waitForURL((u) => u.origin !== app && u.pathname.startsWith('/if/flow/'));
	const authentik = new URL(page.url()).origin;
	await answer(page, 'uidField', OWNER);
	await answer(page, 'password', passwordOf('Owner Person'));
	await inApp(page, app);

	const cdp = await ctx.newCDPSession(page);
	await cdp.send('WebAuthn.enable', { enableUI: false });
	let authenticatorId = '';
	/** Adds a passkey (on a new authenticator each time) with this return, and says where it ended. */
	const addWith = async (ret: string | null) => {
		if (authenticatorId) await cdp.send('WebAuthn.removeVirtualAuthenticator', { authenticatorId });
		({ authenticatorId } = await cdp.send('WebAuthn.addVirtualAuthenticator', {
			options: { protocol: 'ctap2', transport: 'internal', hasResidentKey: true, hasUserVerification: true, isUserVerified: true, automaticPresenceSimulation: true }
		}));
		const setup = `${authentik}/if/flow/pagerarchive-passkey-setup/` + (ret === null ? '' : `?${new URLSearchParams({ return: ret })}`);
		await page.goto(setup);
		await page.waitForURL((u) => u.origin !== authentik, { timeout: 30_000 });
		await expect.poll(async () => (await cdp.send('WebAuthn.getCredentials', { authenticatorId })).credentials.length, 'the passkey made').toBe(1);
		return page.url();
	};
	const profile = `${app}/account/profile`;
	const cases: [string | null, string][] = [
		[null, profile],
		[profile, profile],
		[`${app}/aliases?tab=pages#latest`, `${app}/aliases?tab=pages#latest`],
		[`${companion}/account?from=pagerarchive`, `${companion}/account?from=pagerarchive`],
		['https://evil.example.test/', profile],
		[`${app}@evil.example.test/`, profile],
		[`http://user@${new URL(app).host}/`, profile],
		[`${companion}.evil.example.test/`, profile],
		['//evil.example.test/', profile],
		['javascript:alert(1)', profile],
		[`${app}/${String.fromCharCode(92)}evil.example.test`, profile], // a backslash
		[`${app}/ok\tx`, profile],
		[`${authentik}/if/user/`, profile],
		['https://regex.example.test/x', profile]
	];
	for (const [ret, want] of cases) {
		const got = await addWith(ret);
		expect(got, `return=${ret}`).toBe(want);
		console.log(`A179: return=${JSON.stringify(ret)} came back to ${got}`);
	}
	expect(sqlOut('authentik', `SELECT count(*) FROM authentik_stages_authenticator_webauthn_webauthndevice d JOIN authentik_core_user u ON u.id = d.user_id WHERE u.email = '${OWNER}'`)).toBe(String(cases.length));
	authentikShell('from authentik.providers.oauth2.models import OAuth2Provider\nOAuth2Provider.objects.filter(name="A179 companion").delete()');
	await ctx.close();
});

/** An #rrggbb colour as getComputedStyle writes it. */
const rgb = (hex: string) => `rgb(${[1, 3, 5].map((i) => parseInt(hex.slice(i, i + 2), 16)).join(', ')})`;

// A180 (R44e, ADR 0060): Authentik's pages wear ArchiveUx's look, from the
// release package.json pins: the family's lockup (its mark beside the word
// "Archive") with the line about the family on a panel of --accent-soft,
// beside the form on a wide screen and a band over it on a phone, and the
// tokens' colours in light and dark, read here from ArchiveUx's own
// tokens.css. What Authentik shows of its own stays: the line naming the
// app, and its background image. And axe finds nothing new on the sign-in
// page, wide or on a phone, in either theme.
test('A180 Authentik\'s sign-in page has ArchiveUx\'s look, keeps the app\'s name and the background, and passes axe', async ({ browser, baseURL }) => {
	test.setTimeout(180_000);
	const app = new URL(baseURL!).origin;
	const tokens = readFileSync(join(process.cwd(), 'node_modules', 'archiveux', 'src', 'tokens.css'), 'utf8');
	/** A Harbour colour token's light and dark values (the first in tokens.css is Harbour's). */
	const pair = (name: string) => {
		const m = new RegExp(`^\\s*${name}:\\s*light-dark\\((#[0-9a-f]{6}),\\s*(#[0-9a-f]{6})\\)`, 'im').exec(tokens);
		expect(m, `${name} in archiveux/tokens.css`).toBeTruthy();
		return { light: m![1], dark: m![2] };
	};
	const accent = pair('--accent');
	const accentFg = pair('--accent-fg');
	const accentSoft = pair('--accent-soft');
	const accentSoftFg = pair('--accent-soft-fg');
	const surface = pair('--surface');
	// Nothing new from axe. Authentik's own markup has three findings with or
	// without the look (measured on 2026.11 with the brand's CSS taken off):
	// its required label's aria-required, its language picker's aria-label on
	// a label, and the unlabelled fields of the hidden form it keeps for
	// password managers. Any other finding, a contrast one above all, is the
	// look's. (Without the look, Authentik's own dark button fails contrast
	// too, 4.21:1; with it, it passes.)
	const authentiks = [
		'aria-allowed-attr: #interface-root,ak-stage-identification,.pf-c-form__label',
		'aria-prohibited-attr: #interface-root,ak-locale-select,label[part="label"]',
		'label: input[name="username"]; input[type="password"]; input[name="code"]'
	];
	const axe = async (page: Page, where: string) => {
		const results = await new AxeBuilder({ page }).withTags(['wcag2a', 'wcag2aa', 'wcag21a', 'wcag21aa']).analyze();
		const found = results.violations.map((v) => `${v.id}: ${v.nodes.map((n) => n.target.join(' ')).join('; ')}`);
		expect(found.filter((f) => !authentiks.includes(f)), `${where}: axe findings besides Authentik's own`).toEqual([]);
		return found.length;
	};
	for (const scheme of ['light', 'dark'] as const) {
		const ctx = await browser.newContext({ colorScheme: scheme, viewport: { width: 1280, height: 800 } });
		const page = await ctx.newPage();
		await page.goto('/');
		await page.waitForURL((u) => u.origin !== app && u.pathname.startsWith('/if/flow/'));
		const flow = page.locator('ak-flow-executor');
		await expect(flow.locator('input[name="uidField"]')).toBeVisible({ timeout: 30_000 });
		await expect(page.locator('ak-loading-overlay, .ak-c-flow-overlay').filter({ visible: true })).toHaveCount(0, { timeout: 30_000 });

		// The lockup: this theme's, loaded, the mark (its square --accent) and
		// the word (--accent-soft-fg) side by side, so far wider than high.
		const logo = flow.locator('img.branding-logo');
		await expect(logo).toHaveAttribute('src', new RegExp(`/static/dist/assets/archive/logo-${scheme}\\.svg\\?v=[0-9a-f]+$`));
		await expect.poll(() => logo.evaluate((i: HTMLImageElement) => i.complete && i.naturalWidth > 0), 'the lockup loaded').toBe(true);
		const ratio = await logo.evaluate((i: HTMLImageElement) => i.naturalWidth / i.naturalHeight);
		expect(ratio, 'the mark and the word, not a lone mark').toBeGreaterThan(3);
		const svg = await (await ctx.request.get(new URL((await logo.getAttribute('src'))!, page.url()).href)).text();
		expect(svg, "the mark's square is the theme's --accent").toContain(`fill="${accent[scheme]}"`);
		expect(svg, "the word is the theme's --accent-soft-fg").toContain(`stroke="${accentSoftFg[scheme]}"`);
		// The tab's icon: the mark alone.
		const icon = await page.locator('link[rel="icon"]').getAttribute('href');
		expect(icon, "the tab's icon").toMatch(/^\/static\/dist\/assets\/archive\/mark\.svg\?v=[0-9a-f]+$/);
		expect((await ctx.request.get(new URL(icon!, page.url()).href)).status(), "the tab's icon loads").toBe(200);

		// The panel, wide: --accent-soft, beside the form and as high, with the
		// line about the family.
		const panel = flow.locator('[part="branding"]');
		const form = flow.locator('[part="challenge"]');
		await expect(panel).toHaveCSS('background-color', rgb(accentSoft[scheme]));
		const line = () => panel.evaluate((e) => getComputedStyle(e, '::after').content);
		expect(await line(), 'the line about the family').toBe('"One account for every Archive app."');
		let p = (await panel.boundingBox())!;
		let f = (await form.boundingBox())!;
		expect(p.x + p.width, 'wide: the panel is beside the form').toBeLessThanOrEqual(f.x + 1);
		expect(Math.abs(p.y - f.y), 'wide: the panel and the form start together').toBeLessThan(1);
		expect(Math.abs(p.height - f.height), 'wide: the panel is as high as the form').toBeLessThan(1);

		// The tokens' colours: the primary button, and the form.
		const button = flow.locator('button[type="submit"]');
		await expect(button).toHaveCSS('background-color', rgb(accent[scheme]));
		await expect(button).toHaveCSS('color', rgb(accentFg[scheme]));
		await expect(form).toHaveCSS('background-color', rgb(surface[scheme]));

		// Kept: the app's name, and Authentik's background image.
		await expect(flow.getByText('Log in to continue to PagerArchive.')).toBeVisible();
		const background = await page.evaluate(() => getComputedStyle(document.body, '::before').backgroundImage);
		expect(background, "Authentik's background image").toMatch(/^url\(/);
		const wide = await axe(page, `${scheme}, wide`);
		await page.screenshot({ path: test.info().outputPath(`a180-signin-${scheme}-wide.png`) });

		// A phone (RadioArchive's Android app shows this page in a Custom
		// Tab): no side panel. The panel is a band across the top of the page,
		// the form under it, still with the line about the family.
		await page.setViewportSize({ width: 375, height: 760 });
		await expect.poll(async () => Math.round((await panel.boundingBox())!.width), 'phone: the band spans the page').toBe(375);
		p = (await panel.boundingBox())!;
		f = (await form.boundingBox())!;
		expect(p.y, 'phone: the band is at the top of the page').toBeLessThan(1);
		expect(Math.abs(f.x - p.x), 'phone: the form is under the band, not beside it').toBeLessThan(1);
		expect(Math.abs(f.width - p.width)).toBeLessThan(1);
		expect(f.y, 'phone: the form is under the band').toBeGreaterThan(p.y + p.height / 2);
		expect(await line(), 'phone: the line about the family').toBe('"One account for every Archive app."');
		await expect(flow.getByText('Log in to continue to PagerArchive.')).toBeVisible();
		const phone = await axe(page, `${scheme}, phone`);
		await page.screenshot({ path: test.info().outputPath(`a180-signin-${scheme}-phone.png`) });
		console.log(`A180 (${scheme}): the lockup ${await logo.getAttribute('src')} (${ratio.toFixed(1)}:1), the icon ${icon}, the panel ${accentSoft[scheme]} beside the form wide and a band over it on a phone, the button ${accent[scheme]} on ${accentFg[scheme]}, the form ${surface[scheme]}, the app's name and ${background.slice(0, 60)}…; axe: ${wide} findings wide and ${phone} on a phone, all Authentik's own`);
		await ctx.close();
	}
});

// A181 (R44d, ADR 0059): Profile's Add a passkey reaches Authentik's page
// for it however long ago the person signed in. Authentik's own session
// lasts as long as the browser's, so it can end while the app's goes on;
// Authentik's page then refuses ("Flow does not apply to current user")
// instead of asking for the sign-in. Profile's link goes through the app's
// sign-in first: straight through while Authentik's session is live, the
// sign-in asked for when it isn't, then on to the page and back to Profile.
test('A181 adding a passkey from Profile signs in first when Authentik\'s session has ended', async ({ browser, browserName, request, baseURL }) => {
	test.skip(browserName !== 'chromium', "a virtual authenticator is Chromium's (DevTools protocol)");
	test.setTimeout(300_000);
	const app = new URL(baseURL!).origin;

	// A new user (invited by the first admin) enrols, in a browser with an
	// authenticator, and is signed in to both the app and Authentik.
	const admin = await (await browser.newContext()).newPage();
	await admin.goto('/');
	await admin.waitForURL((u) => u.origin !== app && u.pathname.startsWith('/if/flow/'));
	const authentik = new URL(admin.url()).origin;
	await answer(admin, 'uidField', OWNER);
	await answer(admin, 'password', passwordOf('Owner Person'));
	await inApp(admin, app);
	const address = `passkey-a181-${Date.now()}@${DOMAIN}`; // its own on a retry
	const link = await inviteFrom(admin, request, address);
	const ctx = await browser.newContext();
	const page = await ctx.newPage();
	const authenticator = await virtualAuthenticator(page);
	await page.goto(link);
	await enrol(page, request, address, 'Later Passkey Person');
	await inApp(page, app);
	const devices = () => sqlOut('authentik', `SELECT count(*) FROM authentik_stages_authenticator_webauthn_webauthndevice d JOIN authentik_core_user u ON u.id = d.user_id WHERE u.email = '${address}'`);
	// The pages the browser itself goes to (each hop of a redirect included).
	const visited: string[] = [];
	page.on('request', (r) => {
		if (r.isNavigationRequest() && r.frame() === page.mainFrame()) visited.push(r.url());
	});
	const flowsVisited = () => visited.filter((u) => u.startsWith(`${authentik}/if/flow/`)).map((u) => new URL(u).pathname);
	/** Ends only Authentik's browser session: every cookie but the app's own (both are on localhost). */
	const endAuthentikSession = async () => {
		const all = await ctx.cookies();
		const ours = all.filter((c) => c.name.startsWith('pa_') || c.name === 'look');
		await ctx.clearCookies();
		await ctx.addCookies(ours);
		return all.filter((c) => !ours.includes(c)).map((c) => c.name);
	};

	// Authentik's session ends; the app's goes on.
	const cleared = await endAuthentikSession();
	expect(cleared, "Authentik's session cookie").toContain('authentik_session');
	expect((await ctx.request.get(`${app}/api/v1/me`)).status(), "still signed in to the app").toBe(200);
	console.log(`A181: Authentik's cookies cleared (${cleared.join(', ')}); the app's session goes on`);
	// The bug: Authentik's page, opened straight, refuses.
	const setup = `${authentik}/if/flow/pagerarchive-passkey-setup/?${new URLSearchParams({ return: `${app}/account/profile` })}`;
	await page.goto(setup);
	await expect(page.getByText('Flow does not apply to current user')).toBeVisible({ timeout: 30_000 });
	await endAuthentikSession();
	// Profile's other link, Authentik's user settings, asks for the sign-in itself.
	await page.goto('/account/profile');
	await page.getByRole('region', { name: 'Passkeys' }).getByRole('link', { name: 'See or remove your passkeys' }).click();
	await page.waitForURL((u) => u.origin === authentik && u.pathname.startsWith('/if/flow/'), { timeout: 30_000 });
	await expect(page.locator('ak-flow-executor input[name="uidField"]'), "Authentik's sign-in, not a refusal").toBeVisible({ timeout: 30_000 });
	console.log(`A181: with Authentik's session ended, "See or remove your passkeys" asks for the sign-in (${new URL(page.url()).pathname})`);
	await endAuthentikSession();

	// From Profile: asked to sign in, then the page, then back to Profile.
	await page.goto('/account/profile');
	const add = page.getByRole('region', { name: 'Passkeys' }).getByRole('link', { name: 'Add a passkey' });
	await expect(add).toHaveAttribute('href', '/auth/passkey');
	visited.length = 0;
	await add.click();
	await page.waitForURL((u) => u.origin === authentik && u.pathname === '/if/flow/pagerarchive-authentication/', { timeout: 30_000 });
	await page.screenshot({ path: test.info().outputPath('a181-asked-to-sign-in.png') });
	await answer(page, 'uidField', address);
	await answer(page, 'password', passwordOf('Later Passkey Person'));
	await page.waitForURL((u) => u.origin === app && u.pathname === '/account/profile', { timeout: 30_000 });
	expect(flowsVisited(), 'the sign-in, then the page for adding a passkey').toEqual(expect.arrayContaining(['/if/flow/pagerarchive-authentication/', '/if/flow/pagerarchive-passkey-setup/']));
	expect((await authenticator.passkeys()).length, 'the passkey made').toBe(1);
	expect(devices()).toBe('1');
	await expect(page.locator('dl')).toContainText(address);
	console.log(`A181: with Authentik's session ended, Add a passkey went ${visited.map((u) => new URL(u).pathname).join(' -> ')}, made the passkey and came back to Profile`);

	// The passkey signs them in.
	await signOutOfApp(page, app);
	await page.goto('/');
	await page.waitForURL((u) => u.origin !== app, { timeout: 30_000 });
	await passkeyAttempt(page);
	await inApp(page, app);
	expect(lastLoginMethod(address), 'signed in by passkey').toBe('auth_webauthn_pwl');
	console.log('A181: signed out, then signed in with that passkey alone');

	// With Authentik's session live: straight to the page, no sign-in asked.
	await authenticator.lose(); // so this authenticator can make another for them
	await page.goto('/account/profile');
	visited.length = 0;
	await page.getByRole('region', { name: 'Passkeys' }).getByRole('link', { name: 'Add a passkey' }).click();
	await page.waitForURL((u) => u.origin === app && u.pathname === '/account/profile', { timeout: 30_000 });
	expect(flowsVisited(), 'the page for adding a passkey').toContain('/if/flow/pagerarchive-passkey-setup/');
	expect(flowsVisited(), 'no sign-in asked').not.toContain('/if/flow/pagerarchive-authentication/');
	expect((await authenticator.passkeys()).length, 'the second passkey made').toBe(1);
	expect(devices()).toBe('2');
	console.log(`A181: with Authentik's session live, Add a passkey went ${visited.map((u) => new URL(u).pathname).join(' -> ')}, with no sign-in`);
	await ctx.close();
	await admin.context().close();
});

// A183 (R44e, ADR 0060; owner, 2026-12-11): the form's side of the sign-in
// card has its fill on every one of Authentik's pages, not only on most. The
// owner found "Stay signed in?" (Authentik's user_login stage) with its
// heading, its user and its buttons on the background picture: Authentik
// marks a stage's element part="challenge" only for its "standard" stages,
// and the user_login stage isn't one. So for every stage the blueprint's
// flows show (enrolment, the code, "Stay signed in?" after a password and
// after a passkey, the sign-in and its password with "Not you?", adding a
// passkey, the device code, "Your details", the password reset, and the
// refusals), at 1,280, 800 (the panel a band over the form) and 375 px,
// light and dark, the first coloured thing behind the stage's heading,
// inside the card, is --surface. And on every frame while Authentik swaps
// one stage for the next (its loading card between them too), the form's
// side is never without a fill.
test('A183 every one of Authentik\'s pages has the form\'s fill behind its heading, while it changes too', async ({ browser, browserName, request, baseURL }) => {
	test.setTimeout(420_000);
	const app = new URL(baseURL!).origin;
	const tokens = readFileSync(join(process.cwd(), 'node_modules', 'archiveux', 'src', 'tokens.css'), 'utf8');
	const m = /^\s*--surface:\s*light-dark\((#[0-9a-f]{6}),\s*(#[0-9a-f]{6})\)/im.exec(tokens);
	expect(m, '--surface in archiveux/tokens.css').toBeTruthy();
	const surface = { light: rgb(m![1]), dark: rgb(m![2]) };

	/**
	 * The stage's heading (the card's title, Authentik's first visible
	 * .pf-c-title, through every shadow root) and the first background colour
	 * behind it, walking out through slots and shadow hosts as far as the
	 * card (.pf-c-login__main): "none" if there's none inside the card.
	 */
	const behindHeading = (page: Page) =>
		page.evaluate(() => {
			const main = document.querySelector('ak-flow-executor')?.shadowRoot?.querySelector('.pf-c-login__main');
			if (!main) return { heading: '', fill: 'no card', on: '' };
			const all = (r: ParentNode): Element[] => [...r.querySelectorAll('*')].flatMap((e) => [e, ...(e.shadowRoot ? all(e.shadowRoot) : [])]);
			const heading = all(main).find((e) => /^H[1-3]$/.test(e.tagName) && e.classList.contains('pf-c-title') && e.getClientRects().length > 0);
			for (let e: Element | null = heading ?? null; e; ) {
				const bg = getComputedStyle(e).backgroundColor;
				if (bg !== 'rgba(0, 0, 0, 0)' && bg !== 'transparent') return { heading: heading!.textContent!.trim(), fill: bg, on: e.tagName.toLowerCase() };
				if (e === main) break;
				e = (e as HTMLElement).assignedSlot ?? e.parentElement ?? ((e.getRootNode() as ShadowRoot).host || null);
			}
			return { heading: heading?.textContent?.trim() ?? '', fill: 'none', on: '' };
		});

	// While Authentik swaps stages: every frame, the stage's element (the
	// card's child after the panel) and what's behind it, as far as the card.
	const unfilled = new Set<string>();
	const ctx = await browser.newContext({ viewport: { width: 1280, height: 800 } });
	await ctx.exposeBinding('a183Unfilled', (_, tag: string) => void unfilled.add(tag));
	await ctx.addInitScript(() => {
		const tick = () => {
			const main = document.querySelector('ak-flow-executor')?.shadowRoot?.querySelector('.pf-c-login__main');
			const stage = main && [...main.children].filter((c) => !c.matches('[part="branding"], slot')).pop();
			if (main && stage && stage.getBoundingClientRect().width > 0) {
				let filled = false;
				for (let e: Element | null = stage; e && !filled; e = e === main ? null : e.parentElement) filled = !/^(rgba\(0, 0, 0, 0\)|transparent)$/.test(getComputedStyle(e).backgroundColor);
				// Only once the brand's CSS is in the card: before Authentik has
				// adopted it (a page's first frames), no rule of ours can apply.
				const branded = getComputedStyle(main).getPropertyValue('--surface').trim() !== '';
				if (!filled && branded) (window as unknown as { a183Unfilled: (t: string) => void }).a183Unfilled(`${stage.tagName.toLowerCase()} on ${location.pathname}`);
			}
			requestAnimationFrame(tick);
		};
		requestAnimationFrame(tick);
		// Adding a passkey waits here until the test has looked at the page.
		const create = navigator.credentials?.create?.bind(navigator.credentials);
		if (create) navigator.credentials.create = async (o) => { await new Promise<void>((r) => ((window as unknown as { a183Release: () => void }).a183Release = r)); return create(o); };
	});
	const page = await ctx.newPage();
	const flow = page.locator('ak-flow-executor');
	const checked: string[] = [];
	const settled = async (text: string | RegExp) => {
		await expect(flow.getByText(text).first()).toBeVisible({ timeout: 30_000 });
		await expect(page.locator('ak-loading-overlay, .ak-c-flow-overlay').filter({ visible: true })).toHaveCount(0, { timeout: 30_000 });
	};
	/** The stage now shown, in light and dark at both widths: --surface behind its heading. */
	const check = async (name: string, text: string | RegExp) => {
		await settled(text);
		const seen: string[] = [];
		for (const scheme of ['light', 'dark'] as const) {
			await page.emulateMedia({ colorScheme: scheme });
			for (const width of [1280, 800, 375]) {
				await page.setViewportSize({ width, height: width > 400 ? 800 : 760 });
				// Authentik redraws for the theme and the width: a moment, then judge.
				await expect.poll(async () => (await behindHeading(page)).fill, { timeout: 5_000 }).toBe(surface[scheme]).catch(() => {});
				const got = await behindHeading(page);
				expect.soft(got.fill, `${name}, ${scheme}, ${width} px: --surface behind "${got.heading}"`).toBe(surface[scheme]);
				seen.push(`${scheme} ${width}: ${got.fill} on ${got.on || 'nothing'}`);
				await page.screenshot({ path: test.info().outputPath(`a183-${name}-${scheme}-${width}.png`) });
			}
		}
		await page.emulateMedia({ colorScheme: 'light' });
		await page.setViewportSize({ width: 1280, height: 800 });
		checked.push(name);
		console.log(`A183 (${browserName}) ${name} ("${(await behindHeading(page)).heading}"): ${seen.join('; ')}`);
	};
	const submit = () => flow.locator('button[type="submit"]').first().click();

	// "Stay signed in?" is shown only when the login stage offers to keep the
	// session longer (its remember_me_offset): offered for this test only.
	// Saved, not updated, so Authentik drops the flow plans it has cached.
	const offer = (offset: string) => authentikShell(`from authentik.stages.user_login.models import UserLoginStage as S\ns = S.objects.get(name="pagerarchive-login")\ns.remember_me_offset = "${offset}"\ns.save()`);
	const admin = await signIn(browser, app, OWNER, 'Owner Person');
	const address = `alex.example.${browserName[0]}${Date.now().toString(36)}@${DOMAIN}`; // made up; its own on a retry
	const name = 'Alex Example';
	const link = await inviteFrom(admin, request, address);
	offer('days=30');
	try {
		// Enrolment: name and password, the emailed code, then "Stay signed in?".
		await page.goto(link);
		await check('enrolment', 'Name');
		const since = new Date(Date.now() - 2000);
		await flow.locator('input[name="name"]').fill(name);
		await flow.locator('input[name="password"]').fill(passwordOf(name));
		await flow.locator('input[name="password_repeat"]').fill(passwordOf(name));
		await submit();
		await expect(flow.locator('input[name="code"]')).toBeVisible({ timeout: 30_000 });
		await check('enrolment-code', /code/i);
		await flow.locator('input[name="code"]').fill(/\b\d{6}\b/.exec(await mail(request, address, 'code', since))![0]);
		await submit();
		await check('stay-signed-in-enrolment', 'Stay signed in?');
		await flow.getByRole('button', { name: 'No' }).click();
		await inApp(page, app);

		// The sign-in: the address, the password with "Not you?", back to the
		// address, then "Stay signed in?" after the password.
		await signOutOfApp(page, app);
		await page.goto('/');
		await page.waitForURL((u) => u.origin !== app && u.pathname.startsWith('/if/flow/'));
		const authentik = new URL(page.url()).origin;
		await expect(flow.locator('input[name="uidField"]')).toBeVisible({ timeout: 30_000 });
		await check('sign-in', 'Log in to continue to PagerArchive.');
		await answer(page, 'uidField', address);
		await expect(flow.locator('input[name="password"]')).toBeVisible({ timeout: 30_000 });
		await check('password', 'Not you?');
		await flow.getByText('Not you?').click();
		await expect(flow.locator('input[name="uidField"]')).toBeVisible({ timeout: 30_000 });
		await check('sign-in-not-you', 'Log in to continue to PagerArchive.');
		await answer(page, 'uidField', address);
		await answer(page, 'password', passwordOf(name));
		await check('stay-signed-in', 'Stay signed in?');
		await flow.getByRole('button', { name: 'No' }).click();
		await inApp(page, app);

		// Adding a passkey, from Profile (/auth/passkey): its page, held until
		// looked at. Only Chromium has a virtual authenticator to finish it.
		const authenticator = browserName === 'chromium' ? await virtualAuthenticator(page) : null;
		await page.goto('/account/profile');
		await page.getByRole('region', { name: 'Passkeys' }).getByRole('link', { name: 'Add a passkey' }).click();
		await page.waitForURL((u) => u.origin === authentik && u.pathname === '/if/flow/pagerarchive-passkey-setup/', { timeout: 30_000 });
		await check('add-a-passkey', 'Add a passkey');
		if (authenticator) {
			await page.evaluate(() => (window as unknown as { a183Release: () => void }).a183Release());
			await page.waitForURL((u) => u.origin === app && u.pathname === '/account/profile', { timeout: 30_000 });
			expect((await authenticator.passkeys()).length, 'the passkey made').toBe(1);
			// "Stay signed in?" after the passkey.
			await signOutOfApp(page, app);
			await page.goto('/');
			await page.waitForURL((u) => u.origin !== app, { timeout: 30_000 });
			await passkeyAttempt(page);
			await check('stay-signed-in-passkey', 'Stay signed in?');
			await flow.getByRole('button', { name: 'No' }).click();
			await inApp(page, app);
		}

		// Signed in: the device code page (R60) and "Your details".
		await page.goto(`${authentik}/device`);
		await check('device-code', 'Sign in PowerShell');
		await page.goto(`${authentik}/if/flow/pagerarchive-user-settings/`);
		await check('your-details', 'Your details');

		// The refusals: the passkey page once Authentik's session has ended,
		// and the used invitation.
		const ours = (await ctx.cookies()).filter((c) => c.name.startsWith('pa_') || c.name === 'look');
		await ctx.clearCookies();
		await ctx.addCookies(ours);
		await page.goto(`${authentik}/if/flow/pagerarchive-passkey-setup/`);
		await check('refused-session-ended', 'Flow does not apply to current user');
		await page.goto(link);
		await check('refused-used-invitation', /invalid invite|not found|no longer works/i);

		// The password reset: the address, the emailed code, the new password.
		await ctx.clearCookies();
		await page.goto('/');
		await page.waitForURL((u) => u.origin !== app && u.pathname.startsWith('/if/flow/'));
		await flow.getByRole('link', { name: /forgot/i }).click();
		await expect(flow.locator('input[name="uidField"]')).toBeVisible({ timeout: 30_000 });
		await check('reset', 'Reset your password');
		const asked = new Date(Date.now() - 2000);
		await answer(page, 'uidField', address);
		await expect(flow.locator('input[name="code"]')).toBeVisible({ timeout: 30_000 });
		await check('reset-code', 'Reset your password');
		await answer(page, 'code', /\b\d{6}\b/.exec(await mail(request, address, 'code', asked))![0]);
		await expect(flow.locator('input[name="password_repeat"]')).toBeVisible({ timeout: 30_000 });
		await check('reset-password', 'Reset your password');
	} finally {
		offer('seconds=0');
	}
	expect([...unfilled], "stages whose form side had no fill on some frame while Authentik changed pages").toEqual([]);
	console.log(`A183 (${browserName}): --surface behind the heading of ${checked.length} pages (${checked.join(', ')}), light and dark, 1,280, 800 and 375 px; no frame without the form's fill`);
	await ctx.close();
	await admin.context().close();
});
