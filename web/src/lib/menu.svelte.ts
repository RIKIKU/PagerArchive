// The side menu's state: shrunk to group icons or not, and which groups the
// person opened or closed (R77). Kept in this browser, and only once they
// change something; until then each group is open except Administration,
// and the group holding the current page is always open.
const KEY = 'menu';

export const menu = $state({ shrunk: false, open: {} as Record<string, boolean> });

try {
	const saved = JSON.parse(localStorage.getItem(KEY) ?? 'null');
	if (saved && typeof saved === 'object') {
		menu.shrunk = saved.shrunk === true;
		for (const [k, v] of Object.entries(saved.open ?? {})) if (typeof v === 'boolean') menu.open[k] = v;
	}
} catch {
	// storage unavailable or unreadable: the defaults
}

function save() {
	try {
		localStorage.setItem(KEY, JSON.stringify({ shrunk: menu.shrunk, open: menu.open }));
	} catch {
		// storage unavailable: it lasts for this page
	}
}

export function toggleShrunk() {
	menu.shrunk = !menu.shrunk;
	save();
}

export function toggleGroup(id: string, open: boolean) {
	menu.open[id] = !open;
	save();
}

export const isOpen = (id: string, holdsCurrent: boolean) => holdsCurrent || (menu.open[id] ?? id !== 'admin');

// R95e: on a phone, which of More's folding groups (Reports, Administration)
// the person opened or closed, kept apart from the side menu's, in this
// browser only. Until they choose, each starts closed; the group holding the
// current page opens anyway (ArchiveUx's BottomBar works that out).
const MORE_KEY = 'more-menu';

export const moreOpen: Record<string, boolean> = $state({});

try {
	const saved = JSON.parse(localStorage.getItem(MORE_KEY) ?? 'null');
	if (saved && typeof saved === 'object') for (const [k, v] of Object.entries(saved)) if (typeof v === 'boolean') moreOpen[k] = v;
} catch {
	// storage unavailable or unreadable: all closed
}

/** ArchiveUx's ontoggle: the group's id, and whether it was open. */
export function toggleMore(id: string, open: boolean) {
	moreOpen[id] = !open;
	try {
		localStorage.setItem(MORE_KEY, JSON.stringify(moreOpen));
	} catch {
		// storage unavailable: it lasts for this page
	}
}
