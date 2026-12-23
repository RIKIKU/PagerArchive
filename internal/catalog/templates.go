package catalog

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"

	"github.com/RIKIKU/PagerArchive/internal/dontstore"
	"github.com/RIKIKU/PagerArchive/internal/store/db"
)

// Templates for admins (R28, R64; ADR 0009 §8, ADR 0011): the PowerShell
// module and the template screens in Administration. Templates have no
// history.

// TemplateInput is a template as an admin creates it.
type TemplateInput struct {
	Name          string  `json:"name"`
	Agency        string  `json:"agency"`
	Colour        *string `json:"colour"`         // null or "": none
	AgencyProfile *string `json:"agency_profile"` // null or "": text only
}

// TemplateChange changes a template's settings; a field left null stays as
// it is, and "" clears the colour or the profile.
type TemplateChange struct {
	Name          *string `json:"name"`
	Agency        *string `json:"agency"`
	Colour        *string `json:"colour"`
	AgencyProfile *string `json:"agency_profile"`
}

// checkText validates a template's name or agency: 1 to 100 characters, no
// control characters, not starting with a character a spreadsheet would take
// as a formula (as for alias names, ADR 0007 §6).
func checkText(what, s string) (string, error) {
	s = strings.TrimSpace(s)
	n := utf8.RuneCountInString(s)
	switch {
	case n == 0:
		return "", refuse(http.StatusUnprocessableEntity, "bad_"+what, "Give the template %s.", map[string]string{"name": "a name", "agency": "an agency"}[what])
	case n > 100:
		return "", refuse(http.StatusUnprocessableEntity, "bad_"+what, "A template's %s is at most 100 characters.", what)
	case strings.IndexFunc(s, unicode.IsControl) >= 0:
		return "", refuse(http.StatusUnprocessableEntity, "bad_"+what, "A template's %s can't contain tabs, line breaks or other control characters.", what)
	case strings.ContainsRune("=+-@", rune(s[0])):
		return "", refuse(http.StatusUnprocessableEntity, "bad_"+what, "A template's %s can't start with =, +, - or @.", what)
	}
	return s, nil
}

// checkColour accepts a CSS colour name or hex value, as imports carry.
func checkColour(c *string) (*string, error) {
	if c == nil {
		return nil, nil
	}
	s := strings.TrimSpace(*c)
	if s == "" {
		return nil, nil
	}
	ok := len(s) <= 32
	for i, r := range s {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '#' && i == 0) {
			ok = false
		}
	}
	if !ok {
		return nil, refuse(http.StatusUnprocessableEntity, "bad_colour", "A colour is a name like red or a hex value like #c00.")
	}
	return &s, nil
}

// checkProfile accepts a loaded agency profile, or none.
func checkProfile(p *string, profiles []string) (*string, error) {
	if p == nil || strings.TrimSpace(*p) == "" {
		return nil, nil
	}
	s := strings.TrimSpace(*p)
	if !slices.Contains(profiles, s) {
		return nil, refuse(http.StatusUnprocessableEntity, "unknown_profile", "No agency profile is called %q.", s)
	}
	return &s, nil
}

// CreateTemplate adds a template (R64). profiles are the agency profiles
// loaded at start-up.
func (c *Catalog) CreateTemplate(ctx context.Context, in TemplateInput, profiles []string) (int64, error) {
	name, err := checkText("name", in.Name)
	if err != nil {
		return 0, err
	}
	agency, err := checkText("agency", in.Agency)
	if err != nil {
		return 0, err
	}
	colour, err := checkColour(in.Colour)
	if err != nil {
		return 0, err
	}
	prof, err := checkProfile(in.AgencyProfile, profiles)
	if err != nil {
		return 0, err
	}
	var id int64
	err = c.Store.InTx(ctx, func(q *db.Queries) error {
		if err := nameTaken(ctx, q, name, 0); err != nil {
			return err
		}
		var err error
		id, err = q.CreateTemplate(ctx, db.CreateTemplateParams{Name: name, Agency: agency, Colour: colour, AgencyProfile: prof})
		if isUniqueViolation(err) {
			// Another admin, at the same moment.
			return refuse(http.StatusConflict, "template_exists", "There's already a template called %q, ignoring letter case.", name)
		}
		if err != nil {
			return dbErr("create template", err)
		}
		return nil
	})
	return id, err
}

// EditTemplate changes a template. Every alias using it changes at once
// (R28); a new agency profile re-parses their messages (R23a).
func (c *Catalog) EditTemplate(ctx context.Context, id int64, in TemplateChange, profiles []string) error {
	return c.Store.InTx(ctx, func(q *db.Queries) error {
		cur, err := q.TemplateByID(ctx, id)
		if errors.Is(err, pgx.ErrNoRows) {
			return refuse(http.StatusNotFound, "no_template", "That template doesn't exist any more.")
		}
		if err != nil {
			return dbErr("template", err)
		}
		next := db.UpdateTemplateParams{ID: id, Name: cur.Name, Agency: cur.Agency, Colour: cur.Colour, AgencyProfile: cur.AgencyProfile}
		if in.Name != nil {
			if next.Name, err = checkText("name", *in.Name); err != nil {
				return err
			}
			// Its own name as it is (a form sends every field) is no rename,
			// even for a name that differs from another only in case, from
			// before the rule (migration 00022).
			if next.Name != cur.Name {
				if err := nameTaken(ctx, q, next.Name, id); err != nil {
					return err
				}
			}
		}
		if in.Agency != nil {
			if next.Agency, err = checkText("agency", *in.Agency); err != nil {
				return err
			}
		}
		if in.Colour != nil {
			if next.Colour, err = checkColour(in.Colour); err != nil {
				return err
			}
		}
		if in.AgencyProfile != nil {
			if next.AgencyProfile, err = checkProfile(in.AgencyProfile, profiles); err != nil {
				return err
			}
		}
		if err := q.UpdateTemplate(ctx, next); isUniqueViolation(err) {
			return refuse(http.StatusConflict, "template_exists", "There's already a template called %q, ignoring letter case.", next.Name)
		} else if err != nil {
			return dbErr("update template", err)
		}
		if next.Name != cur.Name {
			if err := q.SettleCaseDuplicates(ctx); err != nil {
				return dbErr("settle case duplicates", err)
			}
		}
		if deref(next.AgencyProfile) == deref(cur.AgencyProfile) {
			return nil
		}
		patterns, err := q.AliasPatternsForTemplate(ctx, &id)
		if err != nil {
			return dbErr("aliases of template", err)
		}
		for _, p := range patterns {
			if err := reparse(ctx, q, p, "template profile changed"); err != nil {
				return dbErr("request re-parse", err)
			}
		}
		return nil
	})
}

// RemoveTemplate deletes a template that no alias and no waiting request
// uses (R64, ADR 0007 §1). The refusal says how many use it.
func (c *Catalog) RemoveTemplate(ctx context.Context, id int64) error {
	return c.Store.InTx(ctx, func(q *db.Queries) error {
		cur, err := q.TemplateByID(ctx, id)
		if errors.Is(err, pgx.ErrNoRows) {
			return refuse(http.StatusNotFound, "no_template", "That template doesn't exist any more.")
		}
		if err != nil {
			return dbErr("template", err)
		}
		patterns, err := q.AliasPatternsForTemplate(ctx, &id)
		if err != nil {
			return dbErr("aliases of template", err)
		}
		if n := len(patterns); n > 0 {
			return refuse(http.StatusConflict, "template_in_use", "%q can't be deleted: %d %s it. Move them to another template first.", cur.Name, n, plural(n, "alias uses", "aliases use"))
		}
		waiting, err := q.CountWaitingRequestsForTemplate(ctx, &id)
		if err != nil {
			return dbErr("requests for template", err)
		}
		if waiting > 0 {
			return refuse(http.StatusConflict, "template_in_use", "%q can't be deleted: %d waiting alias %s it. Review them first.", cur.Name, waiting, plural(int(waiting), "request names", "requests name"))
		}
		if _, err := q.DeleteTemplate(ctx, id); err != nil {
			return dbErr("delete template", err)
		}
		if err := q.SettleCaseDuplicates(ctx); err != nil {
			return dbErr("settle case duplicates", err)
		}
		return nil
	})
}

// SetTemplateIcon stores a template's icon, a PNG that package icon made
// (R65), or removes it when png is nil. It returns the icon's SHA-256 in hex,
// which names it in its URL, or "" for none.
func (c *Catalog) SetTemplateIcon(ctx context.Context, id int64, png []byte) (string, error) {
	var sum *string
	if png != nil {
		h := sha256.Sum256(png)
		s := hex.EncodeToString(h[:])
		sum = &s
	}
	n, err := c.Store.SetTemplateIcon(ctx, db.SetTemplateIconParams{ID: id, Png: png, Sha256: sum})
	if err != nil {
		return "", dbErr("set template icon", err)
	}
	if n == 0 {
		return "", refuse(http.StatusNotFound, "no_template", "That template doesn't exist any more.")
	}
	return deref(sum), nil
}

func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}

// nameTaken refuses a template name another template has, ignoring letter
// case (R64, owner 2026-11-14): "emv" while "EMV" exists. The refusal names
// the template that has it. id is the template being renamed, or 0.
func nameTaken(ctx context.Context, q *db.Queries, name string, id int64) error {
	same, err := q.TemplatesNamedIgnoringCase(ctx, name)
	if err != nil {
		return dbErr("template", err)
	}
	for _, t := range same {
		if t.ID == id {
			continue
		}
		if t.Name == name {
			return refuse(http.StatusConflict, "template_exists", "There's already a template called %q.", name)
		}
		return refuse(http.StatusConflict, "template_exists", "There's already a template called %q, which differs from %q only in letter case. Template names are unique ignoring case: choose another name, or use %q.", t.Name, name, t.Name)
	}
	return nil
}

// CaseDuplicate is a template whose name differs from another's only in
// letter case, from before names had to differ by more (R64, migration
// 00022): SameNameAs are the others' names.
type CaseDuplicate struct {
	ID         int64
	Name       string
	SameNameAs []string
}

// CaseDuplicates lists them, each group together, oldest first, so they can
// be logged and shown in Administration until an admin renames or deletes
// all but one of each.
func (c *Catalog) CaseDuplicates(ctx context.Context) ([]CaseDuplicate, error) {
	rows, err := c.Store.CaseDuplicateTemplates(ctx)
	if err != nil {
		return nil, dbErr("case duplicate templates", err)
	}
	names := map[string][]string{}
	for _, r := range rows {
		names[r.NameKey] = append(names[r.NameKey], r.Name)
	}
	out := make([]CaseDuplicate, len(rows))
	for i, r := range rows {
		out[i] = CaseDuplicate{ID: r.ID, Name: r.Name}
		for _, n := range names[r.NameKey] {
			if n != r.Name {
				out[i].SameNameAs = append(out[i].SameNameAs, n)
			}
		}
	}
	return out, nil
}

// DontStoreResult is what turning a template's "Don't store pages" on or
// off did (R96): whether it changed, and how many stored pages turning it on
// counted for deletion.
type DontStoreResult struct {
	Changed bool  `json:"changed"`
	Pages   int64 `json:"pages"`
}

// SetTemplateDontStore turns a template's "Don't store pages" on or off for
// an admin (R96, R96c). Turning it on covers every capcode its aliases
// cover, range aliases included: the stored pages to them are counted, and
// without confirm it's refused with how many (dontstore.ConfirmError) and
// nothing changes; confirmed, their deletion starts in the same
// transaction. Turning it off only stops pages being dropped: nothing
// deleted comes back.
func (c *Catalog) SetTemplateDontStore(ctx context.Context, id int64, on, confirm bool, by *int64) (DontStoreResult, error) {
	var res DontStoreResult
	err := c.Store.InTx(ctx, func(q *db.Queries) error {
		cur, err := q.TemplateDontStoreForUpdate(ctx, id)
		if errors.Is(err, pgx.ErrNoRows) {
			return refuse(http.StatusNotFound, "no_template", "That template doesn't exist any more.")
		}
		if err != nil {
			return dbErr("template", err)
		}
		if cur.DontStore == on {
			return nil
		}
		// Turning it on is always confirmed, even with no stored pages to
		// delete: the confirmation also says nothing comes back.
		if on && !confirm {
			ps, err := q.AliasPatternsForTemplate(ctx, &id)
			if err != nil {
				return dbErr("aliases of template", err)
			}
			var n int64
			if len(ps) > 0 {
				if n, err = q.CountMessagesMatching(ctx, ps); err != nil {
					return dbErr("count pages", err)
				}
			}
			res.Pages = n
			return &dontstore.ConfirmError{Pages: n}
		}
		before, err := dontstore.Covered(ctx, q)
		if err != nil {
			return dbErr("covered capcodes", err)
		}
		if err := q.SetTemplateDontStore(ctx, db.SetTemplateDontStoreParams{DontStore: on, ID: id}); err != nil {
			return dbErr("template", err)
		}
		res.Changed = true
		if !on {
			return nil
		}
		res.Pages, err = dontstore.Guard(ctx, q, before, confirm, by)
		return guardErr(err)
	})
	return res, err
}
