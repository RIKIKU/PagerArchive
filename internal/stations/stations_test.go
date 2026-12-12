package stations

import (
	"bytes"
	"compress/gzip"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/RIKIKU/PagerArchive/internal/profile"
)

func write(t *testing.T, doc string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "stations.csv")
	if err := os.WriteFile(path, []byte(doc), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestReadExample(t *testing.T) {
	f, err := ReadFile("../../profiles/example/example-stations.csv")
	if err != nil {
		t.Fatal(err)
	}
	if len(f.Stations) < 2 || f.Skipped != 0 {
		t.Errorf("the example's stations: %+v, skipped %d", f.Stations, f.Skipped)
	}
}

// R35j: name, lat and lon in any order and case, other columns ignored, a
// byte order mark and blank lines allowed.
func TestReadFileColumns(t *testing.T) {
	bom := string(rune(0xFEFF))
	f, err := ReadFile(write(t, bom+"Code,LON,Name,Lat\nX1,-140.9,Example Hill,-34.85\n\n,,,\nX2,-140.8,East Ridge,-34.9\n"))
	if err != nil {
		t.Fatal(err)
	}
	want := []Station{{"Example Hill", -140.9, -34.85}, {"East Ridge", -140.8, -34.9}}
	if len(f.Stations) != 2 || f.Stations[0] != want[0] || f.Stations[1] != want[1] {
		t.Errorf("got %+v, want %+v", f.Stations, want)
	}
}

// R35j: a wrong file is refused whole; a wrong row is skipped with a
// warning naming its row, never its name (R70).
func TestReadFileChecks(t *testing.T) {
	for _, c := range []struct{ name, doc, want string }{
		{"empty", "", "has no header row"},
		{"no lat", "name,lon\nA,1\n", "has no lat column"},
		{"no columns", "a,b\n1,2\n", "has no name, lat, lon column"},
		{"header only", "name,lat,lon\n", "has no stations"},
		{"every row wrong", "name,lat,lon\nA,x,1\n", "has no stations"},
		{"bad quoting", "name,lat,lon\n\"A,1,2\n", "isn't valid CSV"},
		{"not UTF-8", "name,lat,lon\n\xff,1,2\n", "isn't UTF-8"},
	} {
		_, err := ReadFile(write(t, c.doc))
		var p *Problem
		if !errors.As(err, &p) || !strings.Contains(err.Error(), c.want) || !strings.HasPrefix(err.Error(), "stations.csv: ") {
			t.Errorf("%s: got %v, want a problem with %q", c.name, err, c.want)
		}
	}
	if _, err := ReadFile(filepath.Join(t.TempDir(), "missing.csv")); err == nil {
		t.Error("a missing file was read")
	}

	long := strings.Repeat("x", MaxName+1)
	f, err := ReadFile(write(t, "name,lat,lon\n"+
		"Good,-34.8,-140.9\n"+ // row 2
		",-34.8,-140.9\n"+ // 3: no name
		"!!!,-34.8,-140.9\n"+ // 4: nothing left of the name
		long+",-34.8,-140.9\n"+ // 5
		"Bad,south,-140.9\n"+ // 6
		"Far,-95,-140.9\n"+ // 7
		"Wide,-34.8,181\n"+ // 8
		"NaN,NaN,1\n"+ // 9
		"Short\n")) // 10: no lat or lon
	if err != nil {
		t.Fatal(err)
	}
	if len(f.Stations) != 1 || f.Stations[0].Name != "Good" || f.Skipped != 8 {
		t.Errorf("got %+v, skipped %d", f.Stations, f.Skipped)
	}
	for i, row := range []string{"row 3:", "row 4:", "row 5:", "row 6:", "row 7:", "row 8:", "row 9:", "row 10:"} {
		if i >= len(f.Warnings) || !strings.HasPrefix(f.Warnings[i], row) {
			t.Errorf("warning %d: %q, want it to start %q", i, f.Warnings, row)
		}
	}
	for _, w := range f.Warnings {
		if strings.Contains(w, "Good") || strings.Contains(w, "Bad") || strings.Contains(w, "Far") {
			t.Errorf("a warning names a station: %q", w)
		}
	}
}

// R35j: two rows with one name (once normalised) at different places pin
// nothing, as either could be wrong; the same row twice is one station.
func TestReadFileDuplicates(t *testing.T) {
	f, err := ReadFile(write(t, "name,lat,lon\n"+
		"Example Hill,-34.8,-140.9\n"+
		"EXAMPLE-HILL,-34.7,-140.9\n"+
		"East Ridge,-34.9,-140.8\n"+
		"East Ridge,-34.9,-140.8\n"))
	if err != nil {
		t.Fatal(err)
	}
	if len(f.Stations) != 1 || f.Stations[0].Name != "East Ridge" || f.Skipped != 2 {
		t.Errorf("got %+v, skipped %d, warnings %q", f.Stations, f.Skipped, f.Warnings)
	}
}

// R35j: a huge file is refused before it's read whole, and so is one with
// too many stations; only the first MaxWarnings rows are named.
func TestReadFileLimits(t *testing.T) {
	path := filepath.Join(t.TempDir(), "huge.csv")
	big, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	big.WriteString("name,lat,lon\n")
	row := strings.Repeat("y", 70) + ",1,1\n"
	for n := 0; n < MaxBytes/len(row)+2; n++ {
		big.WriteString(row)
	}
	big.Close()
	if _, err := ReadFile(path); err == nil || !strings.Contains(err.Error(), "is larger than 8 MiB") {
		t.Errorf("a huge file: %v", err)
	}

	var b strings.Builder
	b.WriteString("name,lat,lon\n")
	for n := 0; n <= MaxStations; n++ {
		b.WriteString("S")
		b.WriteString(strings.Repeat("a", n%7))
		b.WriteString(itoa(n))
		b.WriteString(",1,1\n")
	}
	if _, err := ReadFile(write(t, b.String())); err == nil || !strings.Contains(err.Error(), "more than 50000 stations") {
		t.Errorf("too many stations: %v", err)
	}

	b.Reset()
	b.WriteString("name,lat,lon\nGood,1,1\n")
	for n := 0; n < 100; n++ {
		b.WriteString("Bad,x,1\n")
	}
	f, err := ReadFile(write(t, b.String()))
	if err != nil {
		t.Fatal(err)
	}
	if f.Skipped != 100 || len(f.Warnings) != MaxWarnings {
		t.Errorf("skipped %d, %d warnings", f.Skipped, len(f.Warnings))
	}
}

func itoa(n int) string {
	var d []byte
	for {
		d = append([]byte{byte('0' + n%10)}, d...)
		n /= 10
		if n == 0 {
			return string(d)
		}
	}
}

func TestNormalize(t *testing.T) {
	for in, want := range map[string]string{
		"Example Hill":        "example hill",
		"  EXAMPLE-HILL  ":    "example hill",
		"Vale & Ridge":        "vale and ridge",
		"Vale&Ridge":          "vale and ridge",
		"Vale and Ridge":      "vale and ridge",
		"St. Example's Creek": "st examples creek",
		"North_Vale (Upper)":  "north vale upper",
		"Èxample":             "èxample",
		"":                    "",
		"&":                   "and",
		"District 5 - Ops":    "district 5 ops",
	} {
		if got := Normalize(in); got != want {
			t.Errorf("Normalize(%q) = %q, want %q", in, got, want)
		}
	}
}

// R35j: the matching rule, with the made-up stations and aliases of A184.
func TestMatch(t *testing.T) {
	f := &File{Stations: []Station{
		{"Example Hill", -140.9, -34.85},
		{"Vale & Ridge", -140.8, -34.9},
		{"North Vale", -140.7, -34.8},
	}}
	suffixed := NewMatcher(f, regexp.MustCompile(`(?i)\s+brigade\s+-\s+.*$`), "Example stations")
	if suffixed.Count != 3 || suffixed.Attribution != "Example stations" {
		t.Errorf("count %d, attribution %q", suffixed.Count, suffixed.Attribution)
	}
	for alias, want := range map[string]string{
		"Example Hill Brigade - All":   "Example Hill",
		"EXAMPLE HILL BRIGADE - BMT":   "Example Hill",
		"example-hill brigade - crew":  "Example Hill",
		"Vale and Ridge Brigade - All": "Vale & Ridge",
		"Vale & Ridge Brigade - All":   "Vale & Ridge",
		"North Vale Brigade - All":     "North Vale",
		"Example Hill":                 "", // no suffix: not looked up
		"North Vale Group - GMT":       "",
		"District 5 - Operations":      "",
		"Example Hills Brigade - All":  "",
		"Brigade - All":                "",
		"Example Hill Brigade-All":     "", // the pattern wants spaces round the dash
	} {
		s, ok := suffixed.Match(alias)
		if ok != (want != "") || s.Name != want {
			t.Errorf("Match(%q) = %q, %v; want %q", alias, s.Name, ok, want)
		}
	}

	whole := NewMatcher(f, nil, "")
	if s, ok := whole.Match("example hill"); !ok || s.Name != "Example Hill" {
		t.Errorf("without a suffix pattern: %q, %v", s.Name, ok)
	}
	if _, ok := whole.Match("Example Hill Brigade - All"); ok {
		t.Error("without a suffix pattern, a longer name matched")
	}
	var none *Matcher
	if _, ok := none.Match("Example Hill Brigade - All"); ok {
		t.Error("a nil matcher matched")
	}
}

// R35k: every station, in file order, as the map's GeoJSON points with
// their names, gzipped the same, and a version that changes with them.
func TestMap(t *testing.T) {
	f := &File{Stations: []Station{{"Example Hill", -140.87, -34.834}, {"Vale & Ridge", -140.855, -34.829}}}
	m := NewMatcher(f, nil, "")
	want := `{"type":"FeatureCollection","features":[` +
		`{"type":"Feature","properties":{"name":"Example Hill"},"geometry":{"type":"Point","coordinates":[-140.87,-34.834]}},` +
		`{"type":"Feature","properties":{"name":"Vale ` + "\\u0026" + ` Ridge"},"geometry":{"type":"Point","coordinates":[-140.855,-34.829]}}]}`
	if string(m.Map) != want {
		t.Errorf("map:\n%s\nwant\n%s", m.Map, want)
	}
	zr, err := gzip.NewReader(bytes.NewReader(m.MapGzip))
	if err != nil {
		t.Fatal(err)
	}
	if plain, _ := io.ReadAll(zr); string(plain) != want {
		t.Errorf("gzipped: %s", plain)
	}
	if len(m.Version) != 16 {
		t.Errorf("version %q", m.Version)
	}
	f.Stations[1].Lat = -34.83
	if NewMatcher(f, nil, "").Version == m.Version {
		t.Error("a moved station kept the version")
	}
}

// R35j: Load logs what it did, and never a station's name (R70); a broken
// file is logged and gives no matcher, without stopping anything.
func TestLoad(t *testing.T) {
	var buf strings.Builder
	log := slog.New(slog.NewTextHandler(&buf, nil))
	if Load(nil, log) != nil || buf.Len() != 0 {
		t.Error("no stations: a matcher, or a log line")
	}
	path := write(t, "name,lat,lon\nExample Hill,-34.8,-140.9\nBad Row,x,1\n")
	m := Load(&profile.Stations{Path: path, AliasSuffix: regexp.MustCompile(` - .*$`), Attribution: "Made up"}, log)
	if m == nil || m.Count != 1 {
		t.Fatalf("loaded: %+v", m)
	}
	if _, ok := m.Match("Example Hill - All"); !ok {
		t.Error("the loaded matcher doesn't match")
	}
	out := buf.String()
	if !strings.Contains(out, `msg="stations loaded" file=stations.csv stations=1 skipped=1`) || !strings.Contains(out, `msg="stations row skipped" file=stations.csv row="row 3: has a lat or lon that isn't a number"`) {
		t.Errorf("log:\n%s", out)
	}
	if strings.Contains(out, "Example Hill") || strings.Contains(out, "Bad Row") {
		t.Errorf("the log names a station:\n%s", out)
	}
	buf.Reset()
	if Load(&profile.Stations{Path: write(t, "a,b\n")}, log) != nil || !strings.Contains(buf.String(), `level=ERROR msg="stations didn't load" file=stations.csv`) {
		t.Errorf("a broken file:\n%s", buf.String())
	}
}
