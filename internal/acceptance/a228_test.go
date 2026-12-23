package acceptance

import (
	"fmt"
	"net/http"
	"slices"
	"testing"
	"time"

	"github.com/RIKIKU/PagerArchive/internal/catalog"
	"github.com/RIKIKU/PagerArchive/internal/notify"
	"github.com/RIKIKU/PagerArchive/internal/profile"
)

// Each entry's filter by event category (R93j, A228-A232; ADR 0069's
// addition of 2026-12-22). The example network's categories are Structure
// fire (HSF*), Grass fire (GRS*) and Medical (MED*).

// entryOf is the path of m's entry for name.
func (e *env) entryOf(m *member, name string) (string, notify.Entry) {
	e.t.Helper()
	for _, x := range e.notifications(m).Entries {
		if x.Name == name {
			return fmt.Sprintf("%s/%d", notificationEntries, x.ID), x
		}
	}
	e.t.Fatalf("%s isn't on the list", name)
	return "", notify.Entry{}
}

// untick sets an entry's unticked categories.
func (e *env) untick(m *member, name string, off ...string) {
	e.t.Helper()
	path, _ := e.entryOf(m, name)
	e.done(m, http.MethodPatch, path, map[string][]string{"categories_off": append([]string{}, off...)})
}

// typedPage is an Emergency page of job with event type code.
func typedPage(job, code, callSign string) string {
	return fmt.Sprintf("@@%s %s SOMETHING HAPPENING @ 12 FICTION ST, MADEUPTON #%s", job, code, callSign)
}

// A228. Ticked and unticked, by default, and each entry its own (R93j).
func TestA228NotificationEventFilter(t *testing.T) {
	e := setup(t)
	s := e.pushes()
	phone := e.turnOn(e.user, s)
	e.notifyOfAlias(e.user, "Station 1")
	e.notifyOfAlias(e.user, "Station 2")

	// Given entries as they're added, then every category is ticked: the
	// page offers the profile's, and none is unticked.
	l := e.notifications(e.user)
	if want := []string{"Structure fire", "Grass fire", "Medical"}; !slices.Equal(l.Categories, want) {
		t.Errorf("the ticks offered: %q, want %q", l.Categories, want)
	}
	for _, x := range l.Entries {
		if x.CategoriesOff == nil || len(x.CategoriesOff) != 0 {
			t.Errorf("%s as added: %q unticked, want none", x.Name, x.CategoriesOff)
		}
	}
	e.heard("0100001", typedPage("EX0000201", "MED1", "STN1"))
	e.after(2 * time.Minute)
	e.wantTitles("all ticked: as before", phone, "Station 1")

	// When Medical is unticked on Station 1 only, then Station 1's medical
	// jobs notify nobody and its structure fires do, while Station 2 still
	// sends everything.
	e.untick(e.user, "Station 1", "Medical")
	if _, x := e.entryOf(e.user, "Station 1"); !slices.Equal(x.CategoriesOff, []string{"Medical"}) {
		t.Errorf("Station 1 kept %q unticked, want Medical", x.CategoriesOff)
	}
	if _, x := e.entryOf(e.user, "Station 2"); len(x.CategoriesOff) != 0 {
		t.Errorf("Station 2 has %q unticked, want none", x.CategoriesOff)
	}
	e.heard("0100001", typedPage("EX0000202", "MED1", "STN1"))
	e.after(2 * time.Minute)
	e.wantTitles("an unticked category", phone, "Station 1")
	e.heard("0100001", typedPage("EX0000203", "HSF1", "STN1"))
	e.after(2 * time.Minute)
	e.wantTitles("a ticked category", phone, "Station 1", "Station 1")
	e.heard("0100002", typedPage("EX0000204", "MED2", "STN2"))
	e.after(2 * time.Minute)
	e.wantTitles("another entry's filter is its own", phone, "Station 1", "Station 1", "Station 2")

	// Unticked during the delay: checked again as it's sent.
	e.heard("0100002", typedPage("EX0000205", "GRS1", "STN2"))
	e.untick(e.user, "Station 2", "Grass fire")
	e.after(2 * time.Minute)
	e.wantTitles("unticked during the delay", phone, "Station 1", "Station 1", "Station 2")

	// Refused: a category the profile doesn't have, "Other" among them, and
	// someone else's entry.
	path, _ := e.entryOf(e.user, "Station 1")
	for _, off := range [][]string{{"Other"}, {"Nope"}, {"Medical", "medical"}} {
		if code, _ := e.user.call(http.MethodPatch, path, map[string][]string{"categories_off": off}, nil); code != http.StatusUnprocessableEntity {
			t.Errorf("unticking %q: %d, want 422", off, code)
		}
	}
	if code, _ := e.admin.call(http.MethodPatch, path, map[string][]string{"categories_off": {}}, nil); code != http.StatusNotFound {
		t.Errorf("someone else's filter: %d, want 404", code)
	}
	if code, _ := e.user.call(http.MethodPatch, path, map[string]any{}, nil); code != http.StatusUnprocessableEntity {
		t.Errorf("a change that says nothing: %d, want 422", code)
	}
	// Pausing leaves the filter as it was, and the filter the switch.
	e.done(e.user, http.MethodPatch, path, map[string]bool{"paused": true})
	e.done(e.user, http.MethodPatch, path, map[string]bool{"paused": false})
	if _, x := e.entryOf(e.user, "Station 1"); !slices.Equal(x.CategoriesOff, []string{"Medical"}) || x.Paused {
		t.Errorf("after pausing: %+v", x)
	}

	// Removed and put back with Undo: the filter comes back with it.
	_, x := e.entryOf(e.user, "Station 2")
	e.done(e.user, http.MethodDelete, fmt.Sprintf("%s/%d", notificationEntries, x.ID), nil)
	e.notifyOf(e.user, notify.Add{AliasID: x.AliasID, Paused: x.Paused, CategoriesOff: x.CategoriesOff})
	if _, y := e.entryOf(e.user, "Station 2"); !slices.Equal(y.CategoriesOff, []string{"Grass fire"}) {
		t.Errorf("put back: %q unticked, want Grass fire", y.CategoriesOff)
	}
}

// A229. A job whose type changes notifies once, at its first page that
// passes (R93j).
func TestA229NotificationFirstMatchingPage(t *testing.T) {
	e := setup(t)
	s := e.pushes()
	phone := e.turnOn(e.user, s)
	e.notifyOfAlias(e.user, "Station 1")
	e.untick(e.user, "Station 1", "Grass fire")

	// Given a job paged first as a grass fire (unticked), when it's paged
	// again as a structure fire (ticked), then it notifies, a minute after
	// that later page, and names it.
	e.heard("0100001", typedPage("EX0000301", "GRS1", "STN1"))
	e.after(2 * time.Minute)
	e.wantTitles("its first page doesn't pass", phone)
	at := e.clock().Truncate(time.Second)
	e.heard("0100001", typedPage("EX0000301", "HSF1", "STN1"))
	e.after(55 * time.Second)
	e.wantTitles("before the delay from the later page", phone)
	e.after(6 * time.Second)
	e.wantTitles("at the later page", phone, "Station 1")
	if got := phone.Got(); len(got) == 1 && (got[0].URL != "/jobs/EX0000301" || got[0].Body != "House fire, MADEUPTON. Paged "+at.UTC().Format("15:04")+".") {
		t.Errorf("it says %q, opening %q", got[0].Body, got[0].URL)
	}
	// Then never again for that job, whatever it's paged as.
	e.heard("0100001", typedPage("EX0000301", "HSF1", "STN1"))
	e.heard("0100001", typedPage("EX0000301", "MED1", "STN1"))
	e.after(2 * time.Minute)
	e.wantTitles("a job already told of", phone, "Station 1")

	// Two passing pages waiting out the delay together: one notification.
	e.heard("0100001", typedPage("EX0000302", "HSF1", "STN1"))
	e.after(20 * time.Second)
	e.heard("0100001", typedPage("EX0000302", "MED1", "STN1"))
	e.after(2 * time.Minute)
	e.wantTitles("two passing pages of a job", phone, "Station 1", "Station 1")

	// The later page is held to the same limits: one already 5 minutes old
	// when stored tells nobody.
	e.heard("0100001", typedPage("EX0000303", "GRS2", "STN1"))
	e.after(2 * time.Minute)
	e.mustPost("a", "0100001", typedPage("EX0000303", "HSF1", "STN1"), e.clock().Add(-6*time.Minute).Truncate(time.Second))
	e.after(2 * time.Minute)
	e.wantTitles("a later page already old", phone, "Station 1", "Station 1")
	// And one not sent within 15 minutes of being due isn't sent.
	e.heard("0100001", typedPage("EX0000304", "GRS2", "STN1"))
	e.after(2 * time.Minute)
	e.heard("0100001", typedPage("EX0000304", "HSF1", "STN1"))
	e.advance(17 * time.Minute)
	e.notif.Drain(e.ctx)
	e.wantTitles("a later page sent too late", phone, "Station 1", "Station 1")
}

// A230. Pages with no event type, or a type in no category, always pass
// (R93j).
func TestA230NotificationNoEventType(t *testing.T) {
	e := setup(t)
	s := e.pushes()
	phone := e.turnOn(e.user, s)
	e.notifyOfAlias(e.user, "Station 1")
	// Given every category unticked,
	e.untick(e.user, "Station 1", "Structure fire", "Grass fire", "Medical")
	e.heard("0100001", typedPage("EX0000401", "HSF1", "STN1"))
	e.after(2 * time.Minute)
	e.wantTitles("every category unticked", phone)
	// when a page has no event type, or one in no category, then it notifies.
	e.heard("0100001", "@@GRASS FIRE ONE #STN1")
	e.after(2 * time.Minute)
	e.wantTitles("no event type", phone, "Station 1")
	e.heard("0100001", typedPage("EX0000402", "XYZ1", "STN1"))
	e.after(2 * time.Minute)
	e.wantTitles("a type in no category", phone, "Station 1", "Station 1")
}

// A231. A category the profile adds later is ticked for every entry, and
// large events aren't filtered (R93j).
func TestA231NotificationCategoryAddedLater(t *testing.T) {
	e := setup(t)
	s := e.pushes()
	phone := e.turnOn(e.user, s)
	e.notifyOfAlias(e.user, "Station 1")
	e.notifyOfAlias(e.user, "Station 2")
	e.untick(e.user, "Station 1", "Medical")

	// When the network profile gains Rescue (RES*),
	later := *e.notif.Network
	later.Categories = append(slices.Clone(later.Categories), profile.Category{Name: "Rescue", Codes: []string{"RES*"}})
	before := e.notif.Network
	e.notif.Network = &later
	t.Cleanup(func() { e.notif.Network = before })
	// then it's offered and ticked on both entries, which keep what they had,
	l := e.notifications(e.user)
	if !slices.Contains(l.Categories, "Rescue") {
		t.Errorf("Rescue isn't offered: %q", l.Categories)
	}
	for _, x := range l.Entries {
		if slices.Contains(x.CategoriesOff, "Rescue") || (x.Name == "Station 1") != slices.Equal(x.CategoriesOff, []string{"Medical"}) {
			t.Errorf("%s: %q unticked", x.Name, x.CategoriesOff)
		}
	}
	// and its pages notify;
	e.heard("0100001", typedPage("EX0000501", "RES1", "STN1"))
	e.after(2 * time.Minute)
	e.wantTitles("a category added later", phone, "Station 1")
	// unticked, it's a category like the rest.
	e.untick(e.user, "Station 2", "Rescue")
	e.heard("0100002", typedPage("EX0000502", "RES1", "STN2"))
	e.after(2 * time.Minute)
	e.wantTitles("a category added later, unticked", phone, "Station 1")

	// A category the profile drops counts for nothing: Rescue gone, its pages
	// are in no category and pass, and the entry shows it unticked no more.
	e.notif.Network = before
	if _, x := e.entryOf(e.user, "Station 2"); len(x.CategoriesOff) != 0 {
		t.Errorf("a dropped category still shows unticked: %q", x.CategoriesOff)
	}
	e.heard("0100002", typedPage("EX0000503", "RES1", "STN2"))
	e.after(2 * time.Minute)
	e.wantTitles("a dropped category", phone, "Station 1", "Station 2")

	// Large events: one for each event, whatever the entries' filters.
	e.untick(e.user, "Station 1", "Structure fire", "Grass fire", "Medical")
	e.untick(e.user, "Station 2", "Structure fire", "Grass fire", "Medical")
	e.done(e.user, http.MethodPut, "/api/v1/notifications/large-events", map[string]bool{"on": true})
	e.heard("0100001", dgPage("EX0000504", "DG0801", "STN1"))
	e.after(2 * time.Minute)
	got := phone.Got()
	if len(got) != 3 || got[2].Title == "Station 1" {
		t.Errorf("a large event with every category unticked: %+v", got)
	}
}

// A232. An entry's filter goes with it when aliases change (R93b, R93j).
func TestA232NotificationFilterFollowsEntry(t *testing.T) {
	e := setup(t)
	s := e.pushes()
	phone := e.turnOn(e.user, s)
	by := catalog.By{Source: catalog.SourceAdmin}
	// With a template, so their pages have event types.
	var tpl int64
	if err := e.st.Pool.QueryRow(e.ctx, "SELECT id FROM templates WHERE name = 'Example Fire'").Scan(&tpl); err != nil {
		t.Fatal(err)
	}
	if _, err := e.cat.CreateAlias(e.ctx, catalog.AliasInput{Pattern: "0200%", Name: "Example block", TemplateID: &tpl}, by); err != nil {
		t.Fatal(err)
	}
	e.notifyOf(e.user, notify.Add{Capcode: "0200305", CategoriesOff: []string{"Medical"}})
	if _, x := e.entryOf(e.user, "0200305"); !slices.Equal(x.CategoriesOff, []string{"Medical"}) {
		t.Fatalf("added with Medical unticked: %q", x.CategoriesOff)
	}
	// The capcode gets an alias of its own: the entry, filter and all.
	id, err := e.cat.CreateAlias(e.ctx, catalog.AliasInput{Pattern: "0200305", Name: "Marrowind", TemplateID: &tpl}, by)
	if err != nil {
		t.Fatal(err)
	}
	if _, x := e.entryOf(e.user, "Marrowind"); !slices.Equal(x.CategoriesOff, []string{"Medical"}) {
		t.Errorf("a capcode given an alias: %q unticked", x.CategoriesOff)
	}
	// And back to a capcode when that's made a range.
	if err := e.cat.EditAlias(e.ctx, id, catalog.AliasInput{Pattern: "02003%", Name: "Marrowind", TemplateID: &tpl}, by); err != nil {
		t.Fatal(err)
	}
	if _, x := e.entryOf(e.user, "0200305"); !slices.Equal(x.CategoriesOff, []string{"Medical"}) {
		t.Errorf("an alias made a range: %q unticked", x.CategoriesOff)
	}
	e.heard("0200305", typedPage("EX0000601", "MED1", "STN1"))
	e.heard("0200305", typedPage("EX0000602", "HSF1", "STN1"))
	e.after(2 * time.Minute)
	e.wantTitles("its filter, after the moves", phone, "Marrowind")
}
