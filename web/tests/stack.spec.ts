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
	execFileSync('docker', ['run', '-i', '--rm', '--network', process.env.PA_NETWORK!, '-e', 'SERVER_URL=http://api:8080',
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
	execFileSync('docker', ['compose', '-f', '../compose.yaml', '-f', '../deploy/test/compose.yaml', 'exec', '-T', 'db',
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
