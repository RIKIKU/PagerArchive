// Where the version at the foot of the menu links (R77, owner 2026-11-15): a
// release's own page on GitHub, or the list of releases for a build that isn't
// one (0.0.0-dev, 1.9.1-dev+abc1234). A fork changes RELEASES, and only it.
export const RELEASES = 'https://github.com/RIKIKU/PagerArchive/releases';

/** A release version is MAJOR.MINOR.PATCH and nothing else (12.1). */
export const releaseHref = (version: string) => (/^\d+\.\d+\.\d+$/.test(version) ? `${RELEASES}/tag/v${version}` : RELEASES);

/** How long .release-landed's highlight lasts (ArchiveUx's base.css). */
export const LIT = 1500;

/**
 * R77b: lights up where the release notes are found (the version's tag, or
 * More on a phone), with ArchiveUx's .release-landed, the notice's own look;
 * again from the start if it's lit already.
 */
export function lightUp(el: HTMLElement) {
	el.classList.remove('release-landed');
	void el.offsetWidth; // so the highlight starts again
	el.classList.add('release-landed');
	setTimeout(() => el.classList.remove('release-landed'), LIT);
}
