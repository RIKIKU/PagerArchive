// R77b (owner, 2026-12-10): a release the user was told of but didn't open,
// so the menu shows where its notes are until they do. Set when the notice
// goes without being opened (its close button, Esc or its time), cleared when
// the release's notes are opened from anywhere (the notice, the version's
// tag in the side menu or in More). Kept in this browser only, and only for
// the version running: a later release's notice starts afresh.
const KEY = 'release-unread';

export const releaseUnread = $state({ version: '' });

try {
	releaseUnread.version = localStorage.getItem(KEY) ?? '';
} catch {
	// storage unavailable: nothing kept
}

function keep(version: string) {
	releaseUnread.version = version;
	try {
		if (version) localStorage.setItem(KEY, version);
		else localStorage.removeItem(KEY);
	} catch {
		// storage unavailable: it lasts for this page
	}
}

/** The notice went unopened. */
export const markUnread = (version: string) => keep(version);

/** The release's notes were opened. */
export const markRead = () => keep('');

/** Whether the version running is one the user hasn't opened yet. */
export const unreadFor = (version: string) => version !== '' && releaseUnread.version === version;

/** One kept for another version than the one running is forgotten. */
export function forgetOthers(version: string) {
	if (version && releaseUnread.version && releaseUnread.version !== version) keep('');
}
