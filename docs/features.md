# How to put a feature behind "Who can see this?"

A new feature that should be in production but hidden until it's ready goes behind the one mechanism every such feature uses (SPEC.md R94, ADR 0070). Admins then choose who sees it on **Administration → Features**: Off, Admins, Chosen testers or Everyone. The server enforces it; the web app only follows.

Notifications are the worked example: search the code for `features.Notifications` and `'notifications'`.

## 1. Declare it

Add it to `Declared` in `internal/features/features.go`, with a key constant:

```go
const (
	Notifications = "notifications"
	Rosters       = "rosters" // the new one
)

var Declared = []Feature{
	// ...
	{Key: Rosters, Name: "Rosters", Description: "Who's on call each day, beside the pages.", Start: Admins},
}
```

- **Key:** short, lower case, never changed. It's in the database, the API and the web app.
- **Name and Description:** what the Features page says. One line, in plain words.
- **Start:** who sees it until an admin chooses. Usually `Admins`; `Off` if it shouldn't show even to admins yet.

Add the key to `FeatureKey` in `web/src/lib/features.ts`:

```ts
export type FeatureKey = 'notifications' | 'rosters';
```

## 2. Hide its routes

Wrap each route in `apiRoutes` (`internal/server/server.go`):

```go
"GET /api/v1/rosters":       s.feature(features.Rosters, s.getRosters),
"GET /api/v1/admin/rosters": s.featureAdmin(features.Rosters, s.getRosterSettings),
```

- `s.feature` answers anybody it isn't open to exactly as a route that doesn't exist.
- `s.featureAdmin` is for the feature's own admin settings: admins (and service accounts, which read every admin setting) have them unless it's Off; anyone else it's open to is refused as from any admin page; to the rest they don't exist.
- Classify each new read in `serviceReads` (`internal/server/service_accounts.go`), as for any route.

## 3. Hide its background work

Anything that acts for people without a request (a worker, a job, something queued as a page is stored) asks once per run, then lets SQL decide for each person:

```go
access := s.Features.Access(ctx, features.Rosters) // Off if it can't be read
```

```sql
-- name: RosterReaders :many
SELECT u.id FROM users u
WHERE u.status = 'active' AND feature_open(sqlc.arg(access)::text, 'rosters', u.id, u.role, u.kind);
```

For one person in Go, `s.Features.Open(ctx, features.Rosters, user)`.

`Access` reads on connections of its own, never in your transaction, so it can't make your work fail and is safe to call while you hold one. Don't cache it: read it as each run starts, so a change works at once.

## 4. Hide it in the web app

- **Menu entries:** give the entry in `web/src/lib/nav.ts` a `feature`: `{ href: '/rosters', label: 'Rosters', icon: 'rosters', feature: 'rosters', text: '…' }`. The menu, the group start pages and Administration leave it out for anyone it isn't open to.
- **Its pages:** load them through `orNoPage` with the feature's own API call, so a 404 from the server shows the page for an address with no page:

  ```ts
  // web/src/routes/rosters/+page.ts
  import { api } from '#lib/api.ts';
  import { orNoPage } from '#lib/features.ts';

  export const load = () => orNoPage(api.rosters());
  ```

- **Anything else that mentions it** (a button on another page, a card): show it only when `featureOpen(me, 'rosters')`.

## 5. Check it

Add the feature's own checks beside its others, and cover, at the API, someone it's open to and someone it isn't at each state you rely on: its routes answer as ones that don't exist, `/api/v1/me` doesn't name it, and its background work does nothing for them. A217 and A213 are the pattern; `e.access(...)` in `internal/acceptance` sets notifications' choice, and `PUT /api/v1/admin/features/{key}` sets any.

## 6. When it's open for good

In a later release, once it's at Everyone and staying there:

1. Take its entry out of `Declared` and its key constant, and its key out of `FeatureKey`.
2. Take out its `s.feature`/`s.featureAdmin` wrappers, its `feature_open` calls in SQL, and its `feature` fields in `nav.ts`. `go vet` and `npm run check` point at what's left in Go and TypeScript.
3. Take out the checks that it's hidden.

Its setting and testers are deleted when the API next starts, with a line in the log. Nothing else to do.

## What it isn't for

Lasting settings (a delay, a limit, an on/off an admin will keep using) stay on the feature's own settings page. This is for roll-outs only.
