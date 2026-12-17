// Package features hides a feature that's being tried out until an admin
// opens it (R94, ADR 0070): one "Who can see this?" setting for each, on the
// Features page in Administration. docs/features.md says how to put a new
// feature behind it.
//
// A feature is declared here, in Declared, and nowhere else: a key, its
// name, a line on what it is, and who sees it at first. The database holds
// only what an admin chose since. When a feature is open for good, its
// declaration and checks come out, and what's left of it in the database is
// deleted when the API next starts (Gate.Prune).
package features

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"

	"github.com/jackc/pgx/v5"

	"github.com/RIKIKU/PagerArchive/internal/accounts"
	"github.com/RIKIKU/PagerArchive/internal/store"
	"github.com/RIKIKU/PagerArchive/internal/store/db"
)

// Access is who can see a feature.
type Access string

const (
	// Off: nobody, admins included.
	Off Access = "off"
	// Admins: admins only.
	Admins Access = "admins"
	// Testers: admins, and the people chosen for this feature.
	Testers Access = "testers"
	// Everyone: everyone signed in, service accounts included.
	Everyone Access = "everyone"
)

// Accesses lists them, in the order the page shows them.
var Accesses = []Access{Off, Admins, Testers, Everyone}

// Valid reports whether a is one of them.
func (a Access) Valid() bool { return slices.Contains(Accesses, a) }

// Feature is a feature being tried out, as declared.
type Feature struct {
	// Key names it in the code, the database and the API; it never changes.
	Key string
	// Name and Description are what the Features page says of it.
	Name        string
	Description string
	// Start is who sees it until an admin chooses.
	Start Access
}

// The keys of the features being tried out.
const (
	Notifications = "notifications"
)

// Declared lists every feature being tried out. A feature is added here, and
// taken out when it's open for good.
var Declared = []Feature{
	{Key: Notifications, Name: "Notifications",
		Description: "New jobs and large events, sent a little late to the phones and browsers people turn on.", Start: Admins},
}

// Gate says who can see each feature. Its zero value, or a nil *Gate, has
// every feature Off.
type Gate struct {
	Store *store.Store
	// Reads, if set, is where who can see a feature is read: a few
	// connections of its own. Background work asks while it holds one of the
	// store's in a transaction, so reading from the store's too could leave
	// every connection waiting on another under load.
	Reads *db.Queries
	Log   *slog.Logger
	// Declared, for tests: the features in place of the package's.
	Declared []Feature
}

func (g *Gate) reads() *db.Queries {
	if g.Reads != nil {
		return g.Reads
	}
	return g.Store.Queries
}

func (g *Gate) declared() []Feature {
	if g.Declared != nil {
		return g.Declared
	}
	return Declared
}

// Find is a declared feature.
func (g *Gate) Find(key string) (Feature, bool) {
	for _, f := range g.declared() {
		if f.Key == key {
			return f, true
		}
	}
	return Feature{}, false
}

func (g *Gate) log() *slog.Logger {
	if g.Log == nil {
		return slog.Default()
	}
	return g.Log
}

// Access is who can see a feature now, read afresh each time, so a change
// works straight away. It never fails: a feature that isn't declared, or
// whose setting can't be read, is Off, and nothing else suffers. It reads
// from the pool, never a caller's transaction, so a failure here can't undo
// the caller's work (a page being stored, say).
//
// Background work passes it to SQL's feature_open, which decides for many
// people at once.
func (g *Gate) Access(ctx context.Context, key string) Access {
	if g == nil || g.Store == nil {
		return Off
	}
	f, ok := g.Find(key)
	if !ok {
		return Off
	}
	v, err := g.reads().FeatureAccess(ctx, key)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return f.Start
	case err != nil:
		if ctx.Err() == nil {
			g.log().Error("a feature's setting can't be read, so it's off", "feature", key, "error", store.SafeError(err))
		}
		return Off
	}
	if a := Access(v); a.Valid() {
		return a
	}
	return Off
}

// Open reports whether a feature is open to an account now. A service
// account is never an admin or a tester here: it has a feature once it's for
// everyone.
func (g *Gate) Open(ctx context.Context, key string, u db.User) bool {
	return g.OpenAt(ctx, key, g.Access(ctx, key), u)
}

// OpenAt is Open for an access already read.
func (g *Gate) OpenAt(ctx context.Context, key string, a Access, u db.User) bool {
	if u.Status != "active" {
		return false
	}
	person := !accounts.IsServiceAccount(u)
	admin := person && u.Role == accounts.RoleAdmin
	switch a {
	case Everyone:
		return true
	case Admins:
		return admin
	case Testers:
		if admin {
			return true
		}
		if !person {
			return false
		}
		ok, err := g.reads().IsFeatureTester(ctx, db.IsFeatureTesterParams{Feature: key, UserID: u.ID})
		if err != nil {
			if ctx.Err() == nil {
				g.log().Error("a feature's testers can't be read, so it's off for them", "feature", key, "error", store.SafeError(err))
			}
			return false
		}
		return ok
	}
	return false
}

// OpenTo lists the features open to an account, for the web app to follow.
func (g *Gate) OpenTo(ctx context.Context, u db.User) []string {
	var out []string
	if g == nil {
		return out
	}
	for _, f := range g.declared() {
		if g.Open(ctx, f.Key, u) {
			out = append(out, f.Key)
		}
	}
	return out
}

// Tester is someone chosen to try a feature.
type Tester struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
}

// State is a feature as the Features page shows it.
type State struct {
	Key         string   `json:"key"`
	Name        string   `json:"name"`
	Description string   `json:"description"`
	Access      Access   `json:"access"`
	Testers     []Tester `json:"testers"`
}

// List is every declared feature, with who can see it and its testers.
// Unlike Access, it fails when the settings can't be read: the page says so
// rather than show a choice that isn't so.
func (g *Gate) List(ctx context.Context) ([]State, error) {
	rows, err := g.Store.FeatureAccesses(ctx)
	if err != nil {
		return nil, store.SafeErr("features", err)
	}
	chosen := map[string]Access{}
	for _, r := range rows {
		chosen[r.Feature] = Access(r.Access)
	}
	testers, err := g.Store.FeatureTesters(ctx)
	if err != nil {
		return nil, store.SafeErr("feature testers", err)
	}
	out := []State{}
	for _, f := range g.declared() {
		s := State{Key: f.Key, Name: f.Name, Description: f.Description, Access: f.Start, Testers: []Tester{}}
		if a, ok := chosen[f.Key]; ok {
			s.Access = a
			if !a.Valid() {
				s.Access = Off
			}
		}
		for _, t := range testers {
			if t.Feature == f.Key {
				s.Testers = append(s.Testers, Tester{ID: t.ID, Name: accounts.Display(t.Name, t.Email, "active")})
			}
		}
		out = append(out, s)
	}
	return out, nil
}

// Errors a change can have.
var (
	ErrNoFeature = errors.New("no such feature")
	ErrAccess    = fmt.Errorf("who can see it is one of %q, %q, %q or %q", Off, Admins, Testers, Everyone)
	ErrNoPerson  = errors.New("only an active person can be chosen")
)

// Set changes who can see a feature, at once. It returns what it was.
func (g *Gate) Set(ctx context.Context, key string, a Access, by int64) (Access, error) {
	f, ok := g.Find(key)
	if !ok {
		return "", ErrNoFeature
	}
	if !a.Valid() {
		return "", ErrAccess
	}
	var from Access
	err := g.Store.InTx(ctx, func(q *db.Queries) error {
		was, err := q.LockFeatureAccess(ctx, db.LockFeatureAccessParams{Feature: key, Start: string(f.Start)})
		if err != nil {
			return err
		}
		from = Access(was)
		return q.SetFeatureAccess(ctx, db.SetFeatureAccessParams{Feature: key, Access: string(a), ChangedBy: by})
	})
	return from, err
}

// AddTester chooses someone to try a feature. It reports whether they
// weren't already.
func (g *Gate) AddTester(ctx context.Context, key string, userID, by int64) (bool, error) {
	if _, ok := g.Find(key); !ok {
		return false, ErrNoFeature
	}
	var added bool
	err := g.Store.InTx(ctx, func(q *db.Queries) error {
		already, err := q.FeatureTesterExists(ctx, db.FeatureTesterExistsParams{Feature: key, UserID: userID})
		if err != nil || already {
			return err
		}
		n, err := q.AddFeatureTester(ctx, db.AddFeatureTesterParams{Feature: key, UserID: userID, AddedBy: by})
		if err != nil {
			return err
		}
		if n == 0 {
			return ErrNoPerson
		}
		added = true
		return nil
	})
	return added, err
}

// RemoveTester takes someone off a feature's testers. It reports whether
// they were on them.
func (g *Gate) RemoveTester(ctx context.Context, key string, userID int64) (bool, error) {
	if _, ok := g.Find(key); !ok {
		return false, ErrNoFeature
	}
	n, err := g.Store.RemoveFeatureTester(ctx, db.RemoveFeatureTesterParams{Feature: key, UserID: userID})
	return n > 0, err
}

// Prune deletes what's left of features no longer declared, without fuss: a
// line in the log. The API does it as it starts.
func (g *Gate) Prune(ctx context.Context) error {
	keys := []string{}
	for _, f := range g.declared() {
		keys = append(keys, f.Key)
	}
	var settings, testers int64
	err := g.Store.InTx(ctx, func(q *db.Queries) error {
		var err error
		if settings, err = q.PruneFeatureAccess(ctx, keys); err != nil {
			return err
		}
		testers, err = q.PruneFeatureTesters(ctx, keys)
		return err
	})
	if err != nil {
		return store.SafeErr("features no longer declared", err)
	}
	if settings+testers > 0 {
		g.log().Info("the settings of features no longer being tried out were removed", "settings", settings, "testers", testers)
	}
	return nil
}
