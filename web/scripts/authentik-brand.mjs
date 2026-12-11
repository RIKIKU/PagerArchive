// Writes the look of Authentik's pages (R44e, ADR 0060) from ArchiveUx's
// tokens, at the release package.json pins (ADR 0049), so its colours, type,
// corners and spacing are ArchiveUx's (R82c):
//   - deploy/authentik/brand/logo-light.svg and logo-dark.svg: the family's
//     lockup, the mark beside the word "Archive", in the light and the dark
//     theme's colours, on the sign-in card;
//   - deploy/authentik/brand/mark.svg: the mark alone, the browser tab's icon;
//   - deploy/authentik/blueprints/pagerarchive.yaml, between its "brand"
//     markers: the brand's logo, favicon and custom CSS. The CSS sets the
//     Harbour look's tokens (light-dark(), so it follows the theme
//     Authentik picks from the system, as the apps' pages do), then maps
//     them onto PatternFly's and Authentik's own variables and classes.
//     Authentik adopts it into the page and into every one of its
//     components' shadow roots, so a rule here reaches each component's
//     own markup.
//
// The rules below use tokens only: a hard-coded colour, length, font or
// string in them fails here, as A73 fails a component's.
//
// usage: node scripts/authentik-brand.mjs [--check]
// --check: fail if any of them isn't what this would write (CI).
import { createHash } from 'node:crypto';
import { readFileSync, writeFileSync } from 'node:fs';
import { fileURLToPath } from 'node:url';

const root = fileURLToPath(new URL('../..', import.meta.url));
// ArchiveUx's tokens (ADR 0049), at the release package.json pins.
const css = readFileSync(fileURLToPath(import.meta.resolve('archiveux/tokens.css')), 'utf8');
const version = JSON.parse(readFileSync(fileURLToPath(import.meta.resolve('archiveux/package.json')), 'utf8')).version;

/** A token's value as Harbour, the default look and the first in tokens.css, sets it. */
function token(name) {
	const m = new RegExp(`^\\s*${name}:\\s*([^;]+);`, 'm').exec(css);
	if (!m) throw new Error(`archiveux/tokens.css has no ${name}`);
	return m[1].trim();
}

/** A colour token's light and dark values, from light-dark(light, dark). */
function colours(name) {
	const v = token(name);
	const m = /^light-dark\((#[0-9a-f]{6}),\s*(#[0-9a-f]{6})\)$/i.exec(v);
	if (m) return { light: m[1].toLowerCase(), dark: m[2].toLowerCase() };
	if (/^#[0-9a-f]{6}$/i.test(v)) return { light: v.toLowerCase(), dark: v.toLowerCase() };
	throw new Error(`${name} isn't a colour pair: ${v}`);
}

/** A length token in CSS pixels (a rem is 16 of them, the browser's default). */
function px(name) {
	const m = /^(\d*\.?\d+)(rem|px)$/.exec(token(name));
	if (!m) throw new Error(`${name} isn't a length in rem or px: ${token(name)}`);
	return Number(m[1]) * (m[2] === 'rem' ? 16 : 1);
}

/** A number written short, for SVG. */
const n = (x) => String(+x.toFixed(2));

// ------------------------------------------------------------- the artwork
// ArchiveUx has no logo of its own, and each app's icon names that app (a
// pager, a radio), so Authentik's pages, which both apps share, show the
// family's: the mark, an A drawn as a transmitter mast sending out waves
// (both apps keep what masts send: pages and radio calls), and the word
// "Archive". Both are drawn here, in the style of ArchiveUx's icons: one
// stroke weight, round ends and joins. A 32-unit rounded square holds the
// mark, as each app's icon is a 32-unit rounded square holding its glyph.
const STROKE = 2.4;

/** An arc of a circle around (cx, cy), from angle a0 to a1 in degrees (anticlockwise from 3 o'clock). */
function arc(cx, cy, r, a0, a1) {
	const at = (a) => [cx + r * Math.cos((a * Math.PI) / 180), cy - r * Math.sin((a * Math.PI) / 180)];
	const [x0, y0] = at(a0);
	const [x1, y1] = at(a1);
	return `M${n(x0)} ${n(y0)}A${n(r)} ${n(r)} 0 ${Math.abs(a1 - a0) > 180 ? 1 : 0} ${a1 > a0 ? 0 : 1} ${n(x1)} ${n(y1)}`;
}

// The mast: an A whose apex sends two waves each way. The waves stop short
// of the legs, so the A reads at the tab's 16 pixels.
const APEX = { x: 16, y: 11 };
const mast = (() => {
	const { x, y } = APEX;
	const foot = 25.5;
	const half = 6.6;
	const barY = foot - 0.36 * (foot - y);
	const barHalf = (half * (barY - y)) / (foot - y);
	return [
		`M${n(x - half)} ${n(foot)}L${x} ${y}L${n(x + half)} ${n(foot)}M${n(x - barHalf)} ${n(barY)}H${n(x + barHalf)}`,
		arc(x, y, 5.6, 152, 208) + arc(x, y, 5.6, 28, -28),
		arc(x, y, 9.6, 150, 210) + arc(x, y, 9.6, 30, -30)
	].join('');
})();

// The word: geometric letters on a 24-unit body, the capital 18 high, the
// small letters 12.5, its A the mast's. Returns its path, the dot of its i
// and its width.
const word = (() => {
	const s = STROKE;
	const base = 24 - s / 2;
	const xh = 11.5 + s / 2;
	const cap = 6 + s / 2;
	const r = (base - xh) / 2 + 0.15;
	const mid = (base + xh) / 2;
	const d = [];
	let x = s / 2;
	// A
	const half = 7.1;
	const barY = base - 0.36 * (base - cap);
	const barIn = (half * (base - barY)) / (base - cap);
	d.push(`M${n(x)} ${n(base)}L${n(x + half)} ${n(cap)}L${n(x + 2 * half)} ${n(base)}M${n(x + barIn)} ${n(barY)}H${n(x + 2 * half - barIn)}`);
	x += 2 * half + 4.4;
	// r
	d.push(`M${n(x)} ${n(xh)}V${n(base)}M${n(x)} ${n(xh + 4.8)}C${n(x)} ${n(xh + 1.6)} ${n(x + 2.4)} ${n(xh)} ${n(x + 5.6)} ${n(xh)}`);
	x += 5.6 + 3.8;
	// c
	const open = (42 * Math.PI) / 180;
	const cc = x + r;
	d.push(`M${n(cc + r * Math.cos(open))} ${n(mid - r * Math.sin(open))}A${n(r)} ${n(r)} 0 1 0 ${n(cc + r * Math.cos(open))} ${n(mid + r * Math.sin(open))}`);
	x = cc + r * Math.cos(open) + 4.3;
	// h
	const arch = 5.1;
	d.push(`M${n(x)} ${n(cap)}V${n(base)}M${n(x)} ${n(base)}V${n(xh + arch)}A${arch} ${arch} 0 0 1 ${n(x + 2 * arch)} ${n(xh + arch)}V${n(base)}`);
	x += 2 * arch + 4.9;
	// i
	const dot = { x, y: cap + 0.6, r: s * 0.6 };
	d.push(`M${n(x)} ${n(xh)}V${n(base)}`);
	x += 4.4;
	// v
	d.push(`M${n(x)} ${n(xh)}L${n(x + 5)} ${n(base)}L${n(x + 10)} ${n(xh)}`);
	x += 10 + 3.6;
	// e
	const shut = (40 * Math.PI) / 180;
	d.push(`M${n(x)} ${n(mid)}H${n(x + 2 * r)}A${n(r)} ${n(r)} 0 1 0 ${n(x + r + r * Math.cos(shut))} ${n(mid + r * Math.sin(shut))}`);
	x += 2 * r + s / 2;
	return { d: d.join(''), dot, width: x };
})();

const accent = colours('--accent');
const accentFg = colours('--accent-fg');
const ink = colours('--accent-soft-fg');
const stroke = (colour) => `fill="none" stroke="${colour}" stroke-width="${STROKE}" stroke-linecap="round" stroke-linejoin="round"`;
const written = `<!-- Written by web/scripts/authentik-brand.mjs from ArchiveUx ${version}: do not edit by hand (R44e). -->`;
const tile = (theme) => `<rect width="32" height="32" rx="7" fill="${accent[theme]}"/>
	<path ${stroke(accentFg[theme])} d="${mast}"/>`;

// The tab's icon: the mark alone, in the light theme's colours, which read
// on a light or a dark tab strip.
const markSvg = `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 32 32" width="32" height="32">
	${written}
	${tile('light')}
</svg>
`;

// The lockup: the mark, then the word in --accent-soft-fg with the i's dot in
// --accent, for the panel of --accent-soft it sits on (a pair ArchiveUx
// checks for AA, contrast/pairs.json "current"). The word is 18 high beside
// the 32-unit mark, centred on it.
const GAP = 10;
const LOCKUP_WIDTH = 32 + GAP + word.width;
const lockup = (theme) => `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 ${n(LOCKUP_WIDTH)} 32" width="${n(LOCKUP_WIDTH)}" height="32">
	${written}
	${tile(theme)}
	<g transform="translate(${32 + GAP} 1)">
		<path ${stroke(ink[theme])} d="${word.d}"/>
		<circle cx="${n(word.dot.x)}" cy="${n(word.dot.y)}" r="${n(word.dot.r)}" fill="${accent[theme]}"/>
	</g>
</svg>
`;
const logos = { light: lockup('light'), dark: lockup('dark') };

// The waves: rings around the mast's apex, carried on across the panel the
// lockup sits on, fading out. A mask: the rule colours it --accent.
// Where the apex is, in CSS pixels from the panel's corner: the lockup is
// --tile-size-large high, at the panel's padding.
const logoHeight = px('--tile-size-large');
const unit = logoHeight / 32;
// A ring every 16 pixels, 1.25 wide, none within `clear` of the apex, the
// strongest (30% of the colour) half way out to `fade`, none past it.
function rings({ width, height, cx, cy, clear, fade }) {
	const circles = [];
	for (let r = clear; r <= fade; r += 16) {
		const o = 0.3 * Math.sin((Math.PI * (r - clear)) / (fade - clear)) ** 2;
		if (o >= 0.01) circles.push(`<circle cx='${n(cx)}' cy='${n(cy)}' r='${n(r)}' stroke-opacity='${n(o)}'/>`);
	}
	const svg = `<svg xmlns='http://www.w3.org/2000/svg' width='${width}' height='${height}' fill='none' stroke='black' stroke-width='1.25'>${circles.join('')}</svg>`;
	return `url("data:image/svg+xml,${encodeURIComponent(svg).replace(/%20/g, ' ').replace(/%3D/g, '=').replace(/%3A/g, ':').replace(/%2F/g, '/')}")`;
}
// On a wide screen: the panel, the lockup in its top corner.
const panelPad = px('--space-3xl');
const panelRings = rings({ width: 480, height: 800, cx: panelPad + APEX.x * unit, cy: panelPad + APEX.y * unit, clear: 40, fade: 520 });
// On a narrow screen: the band over the form, the lockup centred in it.
const bandPad = px('--space-3xl');
const bandWidth = 640;
const bandRings = rings({ width: bandWidth, height: 320, cx: bandWidth / 2 - (LOCKUP_WIDTH * unit) / 2 + APEX.x * unit, cy: bandPad + APEX.y * unit, clear: 30, fade: 380 });

// The line on the panel, about the family: Authentik's pages are shared by
// every app that signs in through it.
const tagline = 'One account for every Archive app.';

// ----------------------------------------------------------------- the CSS
// The tokens the rules use, with Harbour's values as they are.
const used = [
	'--bg',
	'--surface',
	'--surface-2',
	'--fg',
	'--muted',
	'--border',
	'--control-border',
	'--hover',
	'--accent',
	'--accent-fg',
	'--accent-hover',
	'--accent-pressed',
	'--accent-soft',
	'--accent-soft-fg',
	'--focus',
	'--warn-bg',
	'--warn-fg',
	'--ok-fg',
	'--danger',
	'--danger-fg',
	'--danger-hover',
	'--danger-text',
	'--danger-soft',
	'--notice-shadow',
	'--font-ui',
	'--font-mono',
	'--text-base',
	'--text-md',
	'--text-xl',
	'--text-2xl',
	'--weight-normal',
	'--weight-strong',
	'--leading',
	'--leading-tight',
	'--space-xs',
	'--space-xl',
	'--space-md',
	'--space-3xl',
	'--button-pad-x',
	'--border-width',
	'--border-width-strong',
	'--focus-width',
	'--focus-offset',
	'--radius',
	'--radius-button',
	'--radius-small',
	'--target-min',
	'--tile-size-large',
	'--menu-width',
	'--dialog-width',
	'--card-min'
];
// What this script draws, as custom properties beside the tokens: the
// waves (masks) and the panel's line.
const own = {
	'--archive-panel-waves': panelRings,
	'--archive-band-waves': bandRings,
	'--archive-tagline': JSON.stringify(tagline)
};

// What the tokens become in Authentik: PatternFly 4's global and component
// variables (its pages are PatternFly), Authentik's own (--ak-…), and the
// properties no variable reaches. Tokens only. Two of Authentik's own widths
// change the card: past 61.25rem its language picker leaves the card's corner
// for the page's, so the panel can stand beside the form; at 36.25rem and
// narrower it shows no background image and the card is the page.
const rules = `
:root,
:host {
	/* Type. */
	--pf-global--FontFamily--sans-serif: var(--font-ui);
	--pf-global--FontFamily--heading--sans-serif: var(--font-ui);
	--pf-global--FontFamily--monospace: var(--font-mono);
	--ak-font-family-sans-serif: var(--font-ui);
	--ak-font-family-heading: var(--font-ui);
	--pf-global--FontWeight--normal: var(--weight-normal);
	--pf-global--FontWeight--bold: var(--weight-strong);
	--pf-global--LineHeight--md: var(--leading);
	--pf-global--LineHeight--sm: var(--leading-tight);

	/* Surfaces, text and lines. */
	--pf-global--BackgroundColor--100: var(--surface);
	--pf-global--BackgroundColor--200: var(--bg);
	--pf-global--Color--100: var(--fg);
	--pf-global--Color--200: var(--muted);
	--pf-global--BorderColor--100: var(--border);
	--pf-global--BorderColor--200: var(--border);
	--pf-global--BorderColor--300: var(--border);
	--pf-global--BorderColor--400: var(--control-border);
	--pf-global--BorderRadius--sm: var(--radius-small);
	--pf-global--BorderRadius--lg: var(--radius);
	--pf-global--BorderWidth--sm: var(--border-width);
	--pf-global--BorderWidth--md: var(--border-width-strong);

	/* The accent: links, primary buttons, focus. */
	--pf-global--primary-color--100: var(--accent);
	--pf-global--primary-color--200: var(--accent-hover);
	--pf-global--primary-color--300: var(--accent);
	--pf-global--active-color--100: var(--accent);
	--pf-global--link--Color: var(--accent);
	--pf-global--link--Color--hover: var(--accent-hover);
	--pf-global--link--Color--light: var(--accent);
	--pf-global--link--Color--light--hover: var(--accent-hover);
	--pf-global--link--Color--dark: var(--accent);
	--pf-global--link--Color--dark--hover: var(--accent-hover);

	/* States. */
	--pf-global--danger-color--100: var(--danger-text);
	--pf-global--danger-color--200: var(--danger-hover);
	--pf-global--success-color--100: var(--ok-fg);
	--pf-global--warning-color--100: var(--warn-fg);
}

/* The page. Where Authentik shows no background image (a phone), it fills
   the page with this, the form's colour, so the form is the page. */
.pf-c-login {
	--ak-c-login__main--BackgroundColor: var(--surface);
	--ak-c-login__main--Color: var(--fg);
}

/* The card: the brand's panel, then the form. The card itself is the
   form's colour, so the form's side has its fill on every page and while
   one page gives way to the next; the panel has its own over it. The card
   rounds both and lifts them off the picture.
   The form is whatever the card holds besides the panel (and the empty
   slot Authentik adds while it loads): the stage's own element, or the
   loading card between stages. Not [part="challenge"]: Authentik marks
   only some stages so ("Stay signed in?" isn't one). */
.pf-c-login__main {
	--pf-c-login__main--BackgroundColor: var(--surface);
	--ak-c-login__main--BoxShadow: var(--notice-shadow);
	color: var(--fg);
	background-color: var(--surface);
	border-radius: var(--radius);
	overflow: hidden;
	font-family: var(--font-ui);
}
.pf-c-login__main > :not([part="branding"], slot) {
	position: relative;
	background-color: var(--surface);
}
.pf-c-login__main-header:not(.pf-c-brand) {
	padding-top: var(--space-3xl);
}

/* The panel: the lockup and the line about the family on --accent-soft,
   the mast's waves carried on behind them. A band over the form on a
   narrow screen. */
.pf-c-login__main-header.pf-c-brand {
	position: relative;
	flex-direction: column;
	align-items: center;
	gap: var(--space-md);
	padding: var(--space-3xl) var(--space-xl);
	background-color: var(--accent-soft);
}
.pf-c-login__main-header.pf-c-brand::after {
	content: var(--archive-tagline);
	position: relative;
	color: var(--accent-soft-fg);
	font-size: var(--text-md);
	font-weight: var(--weight-normal);
	line-height: var(--leading-tight);
	text-align: center;
}
.pf-c-login__main-header.pf-c-brand::before {
	content: "";
	position: absolute;
	inset: 0;
	background-color: var(--accent);
	mask-image: var(--archive-band-waves);
	mask-position: top center;
	mask-repeat: no-repeat;
	pointer-events: none;
}
.pf-c-login__main-header.pf-c-brand .branding-logo {
	position: relative;
	width: auto;
	max-width: 100%;
	height: var(--tile-size-large);
}

/* The heading: the flow's title. */
.pf-c-title {
	font-family: var(--font-ui);
	font-size: var(--text-2xl);
	font-weight: var(--weight-strong);
	line-height: var(--leading-tight);
	color: var(--fg);
}

/* The form: its line under the heading, and fields closer together. */
.pf-c-form {
	--pf-c-form--GridGap: var(--space-xl);
	--pf-c-form__group--m-action--MarginTop: var(--space-xs);
}

/* Fields. */
.pf-c-form__label {
	display: inline-block;
	margin-bottom: var(--space-xs);
	color: var(--fg);
	font-weight: var(--weight-strong);
}
.pf-c-form__label-required {
	color: var(--danger-text);
}
.pf-c-form-control {
	/* Authentik's dark theme draws a field as a line under it, with these
	   four set !important: ArchiveUx's field has its edge all round. */
	--pf-c-form-control--BackgroundColor: var(--surface-2) !important;
	--pf-c-form-control--BorderTopColor: var(--control-border) !important;
	--pf-c-form-control--BorderRightColor: var(--control-border) !important;
	--pf-c-form-control--BorderBottomColor: var(--control-border);
	--pf-c-form-control--BorderLeftColor: var(--control-border) !important;
	--pf-c-form-control--hover--BorderBottomColor: var(--control-border);
	--pf-c-form-control--focus--BorderBottomColor: var(--control-border);
	--pf-c-form-control--focus--BorderBottomWidth: var(--border-width);
	--pf-c-form-control--focus--PaddingBottom: var(--pf-c-form-control--PaddingBottom);
	--pf-c-form-control--BorderTopWidth: var(--border-width);
	--pf-c-form-control--BorderRightWidth: var(--border-width);
	--pf-c-form-control--BorderBottomWidth: var(--border-width);
	--pf-c-form-control--BorderLeftWidth: var(--border-width);
	--pf-c-form-control--Color: var(--fg);
	--pf-c-form-control--FontSize: var(--text-base);
	--pf-c-form-control--placeholder--Color: var(--muted);
	--pf-c-form-control--invalid--BorderBottomColor: var(--danger);
	color: var(--fg);
	background-color: var(--surface-2);
	border-radius: var(--radius);
	min-height: var(--target-min);
	font-family: var(--font-ui);
}
.pf-c-form__helper-text.pf-m-error {
	color: var(--danger-text);
}

/* Buttons: the primary is the accent, at least a target high. */
.pf-c-button {
	--pf-c-button--BorderRadius: var(--radius-button);
	--pf-c-button--FontWeight: var(--weight-strong);
	--pf-c-button--PaddingLeft: var(--button-pad-x);
	--pf-c-button--PaddingRight: var(--button-pad-x);
	--pf-c-button--m-primary--BackgroundColor: var(--accent);
	--pf-c-button--m-primary--Color: var(--accent-fg);
	--pf-c-button--m-primary--hover--BackgroundColor: var(--accent-hover);
	--pf-c-button--m-primary--hover--Color: var(--accent-fg);
	--pf-c-button--m-primary--focus--BackgroundColor: var(--accent-hover);
	--pf-c-button--m-primary--focus--Color: var(--accent-fg);
	--pf-c-button--m-primary--active--BackgroundColor: var(--accent-pressed);
	--pf-c-button--m-primary--active--Color: var(--accent-fg);
	--pf-c-button--m-secondary--BackgroundColor: var(--surface-2);
	--pf-c-button--m-secondary--Color: var(--fg);
	--pf-c-button--m-secondary--hover--BackgroundColor: var(--hover);
	--pf-c-button--m-secondary--hover--Color: var(--fg);
	--pf-c-button--m-secondary--focus--Color: var(--fg);
	--pf-c-button--m-secondary--active--BackgroundColor: var(--accent-soft);
	--pf-c-button--m-secondary--active--Color: var(--accent-soft-fg);
	--pf-c-button--m-secondary__after--BorderColor: var(--control-border);
	--pf-c-button--m-secondary--hover__after--BorderColor: var(--control-border);
	--pf-c-button--m-link--Color: var(--accent);
	--pf-c-button--m-link--hover--Color: var(--accent-hover);
	--pf-c-button--m-link--focus--Color: var(--accent-hover);
	--pf-c-button--m-link--active--Color: var(--accent-pressed);
	--pf-c-button--m-danger--BackgroundColor: var(--danger);
	--pf-c-button--m-danger--Color: var(--danger-fg);
	--pf-c-button--m-danger--hover--BackgroundColor: var(--danger-hover);
	--pf-c-button--m-danger--hover--Color: var(--danger-fg);
	font-family: var(--font-ui);
}
.pf-c-button.pf-m-primary,
.pf-c-button.pf-m-secondary,
.pf-c-button.pf-m-danger {
	display: inline-flex;
	align-items: center;
	justify-content: center;
	min-height: var(--target-min);
}

/* The user settings' cards. */
.pf-c-card {
	--pf-c-card--BackgroundColor: var(--surface);
	border-radius: var(--radius);
}

/* Links. */
a,
.pf-c-button.pf-m-link {
	color: var(--accent);
}
a:hover,
.pf-c-button.pf-m-link:hover {
	color: var(--accent-hover);
}

/* Focus: ArchiveUx's ring on every control. */
:focus-visible {
	outline: var(--focus-width) solid var(--focus);
	outline-offset: var(--focus-offset);
}

/* Messages. */
.pf-c-alert {
	--pf-c-alert--BackgroundColor: var(--surface-2);
	--pf-c-alert__title--Color: var(--fg);
	--pf-c-alert--m-danger__title--Color: var(--danger-text);
	--pf-c-alert--m-warning__title--Color: var(--warn-fg);
	--pf-c-alert--m-success__title--Color: var(--ok-fg);
	--pf-c-alert--m-inline--BackgroundColor: var(--surface-2);
	--pf-c-alert--m-inline--m-danger--BackgroundColor: var(--danger-soft);
	--pf-c-alert--m-inline--m-warning--BackgroundColor: var(--warn-bg);
	border-radius: var(--radius);
}

/* A wide screen: the card in two parts, the panel beside the form, as
   wide as the apps' side menu, with the lockup at its top and the line
   about the family at its foot. Narrower, the language picker sits in the
   card's corner, and the panel is the band over the form. */
@media (width > 61.25rem) {
	.pf-c-login {
		--ak-c-login--MaxWidth: calc(var(--menu-width) + var(--dialog-width));
		--ak-c-login__main-ColumnWidth: minmax(min(100%, var(--ak-c-login--MaxWidth)), var(--ak-c-login--MaxWidth));
	}
	.pf-c-login__main {
		flex-direction: row;
	}
	.pf-c-login__main-header.pf-c-brand {
		flex: 0 0 var(--menu-width);
		flex-direction: column;
		align-items: flex-start;
		justify-content: space-between;
		gap: var(--space-3xl);
		padding: var(--space-3xl);
	}
	.pf-c-login__main-header.pf-c-brand::before {
		mask-image: var(--archive-panel-waves);
		mask-position: top left;
	}
	.pf-c-login__main-header.pf-c-brand::after {
		max-width: var(--card-min);
		font-size: var(--text-xl);
		font-weight: var(--weight-strong);
		text-align: start;
	}
	.pf-c-login__main > :not([part="branding"], slot) {
		flex: 1 1 auto;
		min-width: 0;
	}
}

/* A phone, where the card is the page: the panel is a band across its top,
   and the form's top corners round over it. */
@media (width <= 36.25rem) {
	.pf-c-login {
		grid-template-rows: [header] auto [main] auto [footer] 1fr;
	}
	.pf-c-login__main {
		border-radius: 0;
		--ak-c-login__main--BoxShadow: none;
	}
	.pf-c-login__main-header.pf-c-brand {
		padding-bottom: calc(var(--space-3xl) + var(--radius) * 2);
	}
	.pf-c-login__main > :not([part="branding"], slot) {
		margin-top: calc(var(--radius) * -2);
		border-radius: calc(var(--radius) * 2) calc(var(--radius) * 2) 0 0;
	}
	.pf-c-login__footer {
		color: var(--muted);
	}
}
`;

// A73's rule, for these rules: tokens only. A colour, a length, a font, a
// type size or a string written here instead of a var(--…) fails. Unitless
// numbers, percentages and fr are layout, as A73 has them, and @media
// conditions aren't values (a breakpoint can't be a token).
const named = /(?<![\w-])(black|white|red|green|blue|gray|grey|silver|currentcolor)(?![\w-])/i;
for (const [i, line] of rules.split('\n').entries()) {
	const decl = /^\s*([\w-]+)\s*:\s*(.+?);?\s*$/.exec(line);
	if (!decl || line.trim().startsWith('/*') || line.trim().startsWith('@') || line.includes('{')) continue;
	const [, prop, raw] = decl;
	const value = raw.replace(/!important/, '').replace(/var\(--[\w-]+\)/g, '');
	const hardCoded =
		/#[0-9a-f]{3,8}\b/i.test(value) ||
		/(?<![\w-])(rgba?|hsla?|hwb|lab|lch|oklab|oklch|color|color-mix|light-dark|url)\(/i.test(value) ||
		named.test(value) ||
		/(?<![\w.#-])-?\d*\.?\d+(px|rem|em|ex|ch|vw|vh|vmin|vmax|dvh|dvw|svh|svw|lvh|lvw|pt|lh)(?![\w-])/.test(value.replace(/(?<![\w.])0+(px|rem|em)?\b/g, '')) ||
		(/['"]/.test(value) && !(prop === 'content' && value.trim() === '""')) ||
		(/^(font-family|font-weight|line-height|font-size|z-index)$/.test(prop) && value.trim() !== '');
	if (hardCoded) throw new Error(`scripts/authentik-brand.mjs, rules line ${i + 1}: a hard-coded value, not a token: ${line.trim()}`);
}

// Every token copied is used, and every token used is copied (or drawn here).
const unused = [...used, ...Object.keys(own)].filter((t) => !rules.includes(`var(${t})`));
const missing = [...new Set([...rules.matchAll(/var\((--[\w-]+)\)/g)].map((m) => m[1]))].filter(
	(t) => !t.startsWith('--pf-') && !t.startsWith('--ak-') && !used.includes(t) && !(t in own)
);
if (unused.length || missing.length) throw new Error(`scripts/authentik-brand.mjs: tokens copied but not used: ${unused.join(' ') || 'none'}; used but not copied: ${missing.join(' ') || 'none'}`);

// Authentik's dark theme sets PatternFly's variables with rules of one
// class (:where(.pf-theme-dark) .pf-c-form-control), and some of its
// sheets come after this one in a component. Every rule below the variables
// is raised by one: :is(:root, :host) is the page's root in the page, and
// the component in a shadow root. Rules inside @media are raised too. (Out
// of comments, a selector's line ends in { or ,, a declaration's in ;.)
let comment = false;
const raised = rules
	.trimStart()
	.split('\n')
	.map((l) => {
		const inComment = comment || l.trim().startsWith('/*');
		comment = inComment && !l.includes('*/');
		const m = /^(\s*)([^\s/@}].*[{,])$/.exec(l);
		if (inComment || !m || /^:(root|host)\b/.test(m[2])) return l;
		return `${m[1]}:is(:root, :host) ${m[2]}`;
	})
	.join('\n');

const brandCss = `/* Written by web/scripts/authentik-brand.mjs from ArchiveUx ${version}'s tokens: do not edit by hand (R44e). */
:root,
:host {
${used.map((t) => `	${t}: ${token(t)};`).join('\n')}
${Object.entries(own)
	.map(([k, v]) => `	${k}: ${v};`)
	.join('\n')}
}
${raised}`;

// ------------------------------------------------------- the blueprint block
// The files' addresses have a hash of them, so a browser that kept an old
// one fetches the new one after an upgrade (Authentik serves its static
// files with no lifetime). The files are mounted into Authentik's own
// static folder (compose.yaml), where its static backend serves them.
const hash = createHash('sha256').update(logos.light).update(logos.dark).update(markSvg).digest('hex').slice(0, 12);
const markerStart = '# brand: written by web/scripts/authentik-brand.mjs from ArchiveUx\'s tokens; do not edit by hand (R44e)';
const markerEnd = '# /brand';
const indent = '      ';
const block = [
	markerStart,
	`branding_logo: /static/dist/assets/archive/logo-%(theme)s.svg?v=${hash}`,
	`branding_favicon: /static/dist/assets/archive/mark.svg?v=${hash}`,
	'branding_custom_css: |',
	...brandCss.trimEnd().split('\n').map((l) => (l ? `  ${l}` : '')),
	markerEnd
];
const blueprintPath = 'deploy/authentik/blueprints/pagerarchive.yaml';
const blueprint = readFileSync(`${root}${blueprintPath}`, 'utf8');
const a = blueprint.indexOf(markerStart);
const b = blueprint.indexOf(markerEnd);
if (a < 0 || b < a) throw new Error(`${blueprintPath} has no "${markerStart}" … "${markerEnd}" block`);
const blueprintOut =
	blueprint.slice(0, a) +
	block.map((l, i) => (i === 0 || !l ? l : indent + l)).join('\n') +
	blueprint.slice(b + markerEnd.length);

const outputs = [
	['deploy/authentik/brand/logo-light.svg', logos.light],
	['deploy/authentik/brand/logo-dark.svg', logos.dark],
	['deploy/authentik/brand/mark.svg', markSvg],
	[blueprintPath, blueprintOut]
];

if (process.argv.includes('--check')) {
	let bad = 0;
	for (const [file, text] of outputs) {
		let have = '';
		try {
			have = readFileSync(`${root}${file}`, 'utf8');
		} catch {
			// missing: different
		}
		if (have !== text) {
			console.error(`${file} is not what web/scripts/authentik-brand.mjs writes from ArchiveUx ${version}: run \`node scripts/authentik-brand.mjs\` in web/`);
			bad++;
		}
	}
	if (bad) process.exit(1);
	console.log(`${outputs.map(([f]) => f).join(', ')}: as written from ArchiveUx ${version}`);
} else {
	for (const [file, text] of outputs) writeFileSync(`${root}${file}`, text);
	console.log(`wrote ${outputs.map(([f]) => f).join(', ')} from ArchiveUx ${version}`);
}
