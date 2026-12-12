package acceptance

import (
	"encoding/json"
	"net/http"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/RIKIKU/PagerArchive/internal/server"
	"github.com/RIKIKU/PagerArchive/internal/stations"
)

// A184 (R35j, ADR 0061), the API's half, with made-up stations and aliases:
// a page with no location whose alias names a station is on the map, at the
// station, marked as such; a placed page is as it was; an alias that names
// no station, or is renamed away from one, puts nothing on the map; and
// with no stations the map is exactly as before. The browser's half is in
// web/tests/e2e.spec.ts.
func TestA184StationPins(t *testing.T) {
	e := setup(t)
	e.srv.Now = func() time.Time { return e.now }
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := e.st.Pool.Exec(e.ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO aliases (pattern, name, template_id) SELECT '0184001', 'Example Hill Brigade - All', id FROM templates WHERE name = 'Example Fire'`)
	exec(`INSERT INTO aliases (pattern, name, template_id) SELECT '0184002', 'North Vale Group - GMT', id FROM templates WHERE name = 'Example Fire'`)
	pinned := e.mustPost("a", "0184001", "@@EX0184001 GRS3 GRASS FIRE NEAR THE HILL #STN1", e.now.Add(-time.Hour)).MessageID
	group := e.mustPost("a", "0184002", "@@EX0184002 GRS3 GRASS FIRE NEAR THE VALE #STN1", e.now.Add(-time.Hour)).MessageID
	placed := e.mustPost("a", "0184001", "@@EX0184003 HSF1 SMOKE FROM ROOF @ 12 FICTION ST, MADEUPTON #STN1", e.now.Add(-2*time.Hour)).MessageID

	mapOf := func() (server.MapPage, string) {
		t.Helper()
		var page server.MapPage
		if code := e.getJSON("/api/v1/map", &page); code != http.StatusOK {
			t.Fatalf("GET map: %d", code)
		}
		b, _ := json.Marshal(page.Messages)
		return page, string(b)
	}
	// No stations: only the placed page, as ever, and nothing about stations.
	before, beforeJSON := mapOf()
	if len(before.Messages) != 1 || before.Messages[0].ID != placed || strings.Contains(beforeJSON, `"station"`) {
		t.Fatalf("no stations: %s", beforeJSON)
	}
	var meta server.Meta
	e.getJSON("/api/v1/meta", &meta)
	if meta.Stations != nil {
		t.Errorf("no stations: meta %+v", meta.Stations)
	}

	f := &stations.File{Stations: []stations.Station{{Name: "Example Hill", Lon: -140.87, Lat: -34.834}, {Name: "North Vale", Lon: -140.86, Lat: -34.836}}}
	e.srv.Stations = stations.NewMatcher(f, regexp.MustCompile(`(?i)\s+brigade\s+-\s+.*$`), "Example stations, made up")
	after, _ := mapOf()
	if len(after.Messages) != 2 || after.Messages[0].ID != pinned || after.Messages[1].ID != placed {
		t.Fatalf("with stations: %+v", after.Messages)
	}
	st := after.Messages[0].Station
	if after.Messages[0].Location != nil || st == nil || st.Name != "Example Hill" || st.Lon != -140.87 || st.Lat != -34.834 {
		t.Errorf("the pinned page: location %+v, station %+v", after.Messages[0].Location, st)
	}
	// The placed page is exactly as it was, though its alias names a station.
	a, _ := json.Marshal(after.Messages[1])
	b, _ := json.Marshal(before.Messages[0])
	if string(a) != string(b) {
		t.Errorf("the placed page changed:\n%s\n%s", a, b)
	}
	for _, m := range after.Messages {
		if m.ID == group {
			t.Error("a group's alias, which names no station, was pinned")
		}
	}
	e.getJSON("/api/v1/meta", &meta)
	if meta.Stations == nil || meta.Stations.Count != 2 || meta.Stations.Attribution != "Example stations, made up" {
		t.Errorf("meta: %+v", meta.Stations)
	}
	// The map follows the filters: the alias filter keeps both pages.
	var filtered server.MapPage
	if e.getJSON("/api/v1/map?alias=Example+Hill", &filtered); len(filtered.Messages) != 2 {
		t.Errorf("filtered: %d messages, want 2", len(filtered.Messages))
	}

	// Matched as the API answers: renamed away from the station, the alias
	// pins nothing, and back again it does, with nothing worked out between.
	exec(`UPDATE aliases SET name = 'Example Hill Rescue' WHERE pattern = '0184001'`)
	if renamed, _ := mapOf(); len(renamed.Messages) != 1 || renamed.Messages[0].ID != placed {
		t.Errorf("renamed: %+v", renamed.Messages)
	}
	exec(`UPDATE aliases SET name = 'EXAMPLE-HILL brigade - BMT' WHERE pattern = '0184001'`)
	if back, _ := mapOf(); len(back.Messages) != 2 || back.Messages[0].Station == nil {
		t.Errorf("renamed back: %+v", back.Messages)
	}
	// R70: the log names no station.
	if strings.Contains(e.logs.String(), "Example Hill") {
		t.Error("the log names a station")
	}
}
