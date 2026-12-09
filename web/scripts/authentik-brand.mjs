// Writes the look of Authentik's pages (R44e, ADR 0060) from ArchiveUx's
// tokens and icons, at the release package.json pins (ADR 0049), so its
// colours, type, corners and spacing are ArchiveUx's (R82c):
//   - deploy/authentik/brand/logo-light.svg and logo-dark.svg: the mark on
//     the sign-in card (and, light, the browser tab's icon): ArchiveUx's
//     shield icon in --accent-fg on a rounded square of --accent, the light
//     and the dark theme's;
//   - deploy/authentik/blueprints/pagerarchive.yaml, between its "brand"
//     markers: the brand's logo, favicon and custom CSS. The CSS sets the
//     Harbour look's tokens (light-dark(), so it follows the theme
//     Authentik picks from the system, as the apps' pages do), then maps
//     them onto PatternFly's and Authentik's own variables and classes.
//     Authentik adopts it into the page and into every one of its
//     components' shadow roots, so a rule here reaches each component's
//     own markup.
//
// The rules below use tokens only: a hard-coded colour or length in them
// fails here, as A73 fails a component's.
//
// usage: node scripts/authentik-brand.mjs [--check]
// --check: fail if any of them isn't what this would write (CI).
import { createHash } from 'node:crypto';
import { readFileSync, writeFileSync } from 'node:fs';
import { fileURLToPath } from 'node:url';

const web = fileURLToPath(new URL('..', import.meta.url));
const root = fileURLToPath(new URL('../..', import.meta.url));
// ArchiveUx's tokens and icons (ADR 0049), at the release package.json pins.
const css = readFileSync(fileURLToPath(import.meta.resolve('archiveux/tokens.css')), 'utf8');
const { icons } = await import('archiveux/components/icons.js');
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

// ---------------------------------------------------------------- the mark
// ArchiveUx has no logo of its own, and each app's icon names that app (a
// pager, a radio), so the sign-in card, which both apps share, shows a
// neutral mark from ArchiveUx's icons: the shield, for an account. Drawn as
// PagerArchive's favicon is: a 32-unit rounded square, the 24-unit icon in
// its middle, stroked at the look's --icon-stroke.
const mark = icons.shield;
if (!mark) throw new Error('archiveux/components/icons.js has no shield icon');
const fill = colours('--accent');
const ink = colours('--accent-fg');
const stroke = token('--icon-stroke');
const logo = (theme) => `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 32 32" width="32" height="32">
	<!-- Written by web/scripts/authentik-brand.mjs from ArchiveUx ${version}: do not edit by hand (R44e). -->
	<rect width="32" height="32" rx="7" fill="${fill[theme]}"/>
	<g transform="translate(4 4)" fill="none" stroke="${ink[theme]}" stroke-width="${stroke}" stroke-linecap="round" stroke-linejoin="round">${mark}</g>
</svg>
`;
const logos = { light: logo('light'), dark: logo('dark') };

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
	'--font-ui',
	'--font-mono',
	'--text-base',
	'--text-2xl',
	'--weight-normal',
	'--weight-strong',
	'--leading',
	'--leading-tight',
	'--space-xs',
	'--button-pad-x',
	'--border-width',
	'--border-width-strong',
	'--focus-width',
	'--focus-offset',
	'--radius',
	'--radius-button',
	'--radius-small',
	'--target-min',
	'--tile-size-large'
];

// What the tokens become in Authentik: PatternFly 4's global and component
// variables (its pages are PatternFly), Authentik's own (--ak-…), and the
// few properties no variable reaches. Tokens only.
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

/* The card. On a phone Authentik fills the page behind it with the card's
   colour, so the card is the page. */
.pf-c-login {
	--ak-c-login__main--BackgroundColor: var(--surface);
	--ak-c-login__main--Color: var(--fg);
}
.pf-c-login__main {
	--pf-c-login__main--BackgroundColor: var(--surface);
	--ak-c-login__main--BackgroundColor: var(--surface);
	--ak-c-login__main--Color: var(--fg);
	color: var(--fg);
	border-radius: var(--radius);
	font-family: var(--font-ui);
}

/* The mark, the square the apps' own icons are drawn in. */
.branding-logo {
	width: var(--tile-size-large);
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
`;

// A73's rule, for these rules: tokens only. A colour, a length or a font
// written here instead of a var(--…) fails.
for (const [i, line] of rules.split('\n').entries()) {
	const decl = /^\s*[\w-]+\s*:\s*(.+?);?\s*$/.exec(line);
	if (!decl || line.trim().startsWith('/*') || line.includes('{')) continue;
	const value = decl[1].replace(/var\(--[\w-]+\)/g, '');
	if (/#[0-9a-f]{3,8}\b|\d(px|rem|em|%|vh|vw|dvh)\b|\b(rgba?|hsla?|light-dark|color-mix)\(|\b\d*\.?\d+\b|['"]/.test(value)) {
		throw new Error(`scripts/authentik-brand.mjs, rules line ${i + 1}: a hard-coded value, not a token: ${line.trim()}`);
	}
}

// Every token copied is used, and every token used is copied.
const unused = used.filter((t) => !rules.includes(`var(${t})`));
const missing = [...new Set([...rules.matchAll(/var\((--[\w-]+)\)/g)].map((m) => m[1]))].filter((t) => !t.startsWith('--pf-') && !t.startsWith('--ak-') && !used.includes(t));
if (unused.length || missing.length) throw new Error(`scripts/authentik-brand.mjs: tokens copied but not used: ${unused.join(' ') || 'none'}; used but not copied: ${missing.join(' ') || 'none'}`);

// Authentik's dark theme sets PatternFly's variables with rules of one
// class (:where(.pf-theme-dark) .pf-c-form-control), and some of its
// sheets come after this one in a component. Every rule below the variables
// is raised by one: :is(:root, :host) is the page's root in the page, and
// the component in a shadow root.
const raised = rules
	.trimStart()
	.split('\n')
	.map((l) => (/^[^\s/}].*[{,]$/.test(l) && !/^:(root|host)\b/.test(l) ? `:is(:root, :host) ${l}` : l))
	.join('\n');

const brandCss = `/* Written by web/scripts/authentik-brand.mjs from ArchiveUx ${version}'s tokens: do not edit by hand (R44e). */
:root,
:host {
${used.map((t) => `	${t}: ${token(t)};`).join('\n')}
}
${raised}`;

// ------------------------------------------------------- the blueprint block
// The logo's address has a hash of both logos, so a browser that kept an
// old one fetches the new one after an upgrade (Authentik serves its static
// files with no lifetime). The files are mounted into Authentik's own
// static folder (compose.yaml), where its static backend serves them.
const hash = createHash('sha256').update(logos.light).update(logos.dark).digest('hex').slice(0, 12);
const markerStart = '# brand: written by web/scripts/authentik-brand.mjs from ArchiveUx\'s tokens and icons; do not edit by hand (R44e)';
const markerEnd = '# /brand';
const indent = '      ';
const block = [
	markerStart,
	`branding_logo: /static/dist/assets/archive/logo-%(theme)s.svg?v=${hash}`,
	`branding_favicon: /static/dist/assets/archive/logo-light.svg?v=${hash}`,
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
