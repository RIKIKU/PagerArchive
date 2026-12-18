# ADR 0071: Administration in fewer pages, and on phones

## Status

Accepted (owner, 2026-12-17) for the decisions in the first section. The rest was left to the builder (Claude) and is marked so; it's open to change. SPEC.md R95-R95g (section 7.33), R81 and R77 amended; A221-A226. Needs ArchiveUx 0.10.0 (RIKIKU/ArchiveUx#21) for More's folding groups.

## Context

Administration had grown one page at a time, to fifteen: Users, Aliases, Templates, Alias requests, Receiving clients, Retention, Backups, Upgrades, Re-parse, Retroactive redaction, Discarded noise, Integration addresses, Large event settings, Notification settings and Features. Nine of them were a single setting or a single status, a screen or less each. The menu's Administration group was the longest in the app, and most of it was rarely visited.

Phones were left out (R81, M13): every admin page but three was desktop only, and Administration wasn't in More at all. Admins check on things from their phones, and a page marked desktop only still opened from a link, squeezed: wide tables scrolled sideways and small links were hard to hit.

More's sheet on a phone lists every group's pages in full. With Administration added it would be longer than a screen twice over, Reports alone being nine entries.

## The owner's decisions (2026-12-17)

1. **Three pages replace nine.** Notifications and events (Notification settings, Large event settings), Archive (Retention, Backups, Re-parse, Retroactive redaction) and Server (Receiving clients, Upgrades, Integration addresses). Each old page becomes a section, its content unchanged and its controls not redesigned, in that order. Users, Aliases, Templates, Alias requests, Discarded noise (it lists records, so it stays separate) and Features stay their own pages. The menu goes from fifteen entries to nine. **Why:** a shorter menu, and related settings side by side, without anything moving out of reach.
2. **Each section saves on its own**, as each page did. A change in one never sends or resets another's. **Why:** a combined form would make one setting's mistake block another's save, and save what the admin didn't mean to.
3. **Pictures on headings.** Each section's heading carries the icon its old menu entry had, except Notification settings, which gets the bell rather than the clock. The three new pages get icons of their own from the same set. **Why:** the owner, "humans are better with pictures than words": a page of four sections is scanned by its pictures.
4. **Notification settings follows the Features gate** (R94). Absent, with no trace, to anyone notifications aren't open to and when they're Off; Notifications and events then shows Large event settings alone. **Why:** R94b's "hidden means no trace" holds for a section as it did for a page.
5. **Old addresses keep working**, each going to its section; links inside the app go straight to the new place. **Why:** bookmarks, the alerts' links and the docs shouldn't break.
6. **Every admin page works on phones.** No admin entry is desktop only. Users, Aliases, Templates, Alias requests and Receiving clients get a real phone layout at 375 px, with nothing scrolling sideways and targets at least 44 px, following the message list's. **Why:** admins use phones, and R81's "desktop only" was a stopgap.
7. **On phones, More folds Reports and Administration**: closed to begin with, each heading a button with `aria-expanded` and no count beside it; the group holding the current page opens; what's opened or closed is remembered per device. **The desktop side menu is unchanged.** **Why:** More stays one screen long, and a group is a tap away. A count beside a folded heading would ask the admin to open it for something already shown on the page.

## The builder's decisions

1. **Addresses.** `/admin/notifications-and-events`, `/admin/archive` and `/admin/server`; each section's id is its old page's last word (`#notifications`, `#large-events`, `#retention`, `#backups`, `#reparse`, `#redaction`, `#clients`, `#upgrades`, `#integration-hosts`). The tree in `web/src/lib/nav.ts` holds each page's sections, with their old addresses, so the menu, the start page, the breadcrumbs and the redirects read one list.
2. **The redirects are the web app's**, in each old route's load function (`redirect(308, …)`), not the server's: the app is one page served for every address (ADR 0001), so a bookmark, a typed address and a link inside the app all reach the same code. `/admin/notifications` first asks the server for the settings, as the page did, so to anyone notifications aren't open to it's still an address with no page (R94b), and only then goes to its section.
3. **Landing on a section.** The sections above fill in as their data arrives, and the top bar is sticky, so the browser's own jump to an anchor lands too high and then drifts. `landOn` (`web/src/lib/admin/anchor.ts`) puts the heading just below the top bar and keeps it there while the page settles, until the admin scrolls, taps or types, or 3 seconds pass.
4. **Notification settings is asked for before the page draws** (the page's load function), so the section is there or not from the first paint, and nothing above Large event settings appears later and pushes it down.
5. **Each section is its old page's content, moved into a component** in `web/src/lib/admin/`, with its own state, form check and polling, and its sub-headings one level down. So saving stays separate by construction, and each live section asks only for its own status, on its old timer. Retention's and Re-parse's, Backups' and Upgrades' and the rest never share a request; Receiving clients is also asked for by the menu every minute, as on its old page.
6. **Icons** (Tabler, as R77a): Notifications and events `bell-cog`, Archive `archive`, Server `server-cog` (Integration addresses already has `server`).
7. **Administration's start page** lists each page of sections with its sections under it, each a link with its icon, and puts each section's tag (backup failed, receivers not receiving, upgrade, re-parse, redaction) beside the section rather than the page.
8. **Phone lists.** Aliases, Templates and Receiving clients are tables on a desktop and cards on a phone, by CSS only: each row a block with its name first (a whole 44 px target where it's a link), and each other cell with its column's name before it, a span shown only on a phone, so a screen reader hears the same words. Users, a user's page, Alias requests, an alias's and a template's pages were already cards or forms; on a phone a person's name is now a whole target. Discarded noise's checkbox label also became a whole target, found by the same check.
9. **More's folding** is ArchiveUx's (0.10.0, opt-in): a group with `folds` draws its heading as the button, and the sheet works out what's open each time it opens: the current page's group, else what the person chose (`open`), else closed. PagerArchive passes `folds` and `closed` for Reports and Administration in More only (`moreGroups`), and keeps the choices in `localStorage` under `more-menu`, apart from the side menu's `menu`. Until ArchiveUx tags 0.10.0, `web/package.json` pins its pull request's commit, as for 0.9.0.
10. **Warnings on a phone.** The backups' and upgrades' warnings are on Administration's start page and in their sections, as before. The receivers' warning is in the side menu's foot (R39), which a phone doesn't have; on a phone it's the tag on the start page and the status in Receiving clients. That was already so: More never held it, so folding hides nothing that was shown.

## Consequences

- The menu's Administration group is nine entries; More on a phone gains Administration, folded.
- Anything that linked to an old page still works, through the redirect; the app's own links don't use them.
- A new admin setting goes into one of the three pages as a section (a component in `web/src/lib/admin/`, an entry in `nav.ts`), unless it lists records.
- The PowerShell module's help still calls the sections "Administration, Backups" and so on, which still finds them; it's unchanged, so the module needs no new version.
