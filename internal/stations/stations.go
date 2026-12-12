// Package stations is a network profile's stations (R35j, ADR 0061): named
// points, such as the stations a network's brigades or units are based at,
// read from a CSV file. A page that isn't placed on the map, but whose
// alias names one of them, is shown on the map at that station, marked as
// placed there rather than at an address. Nothing is stored: an alias is
// matched to a station when the API answers, from its name as it is then.
package stations

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/csv"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	// MaxBytes is the largest stations file read. A larger one is refused
	// whole, so a wrong file (an address dataset, say) can't take the API's
	// memory; a network's stations are a few hundred kilobytes at most.
	MaxBytes = 8 << 20
	// MaxStations is the most stations a file may have.
	MaxStations = 50_000
	// MaxName is the longest name a station may have, in characters.
	MaxName = 80
	// MaxWarnings is how many skipped rows are named, by row number; the
	// rest are counted.
	MaxWarnings = 20
)

// Station is one station: its name as the file writes it, and where it is.
type Station struct {
	Name     string
	Lon, Lat float64
}

// File is a stations file, read and checked.
type File struct {
	Path     string
	Stations []Station // in file order, rows skipped and ambiguous names left out
	// Skipped is how many rows were left out, and Warnings says why, by row
	// number (never a name: R70), the first MaxWarnings of them.
	Skipped  int
	Warnings []string
}

// Problem is what's wrong with a stations file as a whole.
type Problem struct {
	File, Msg string
}

func (p *Problem) Error() string { return p.File + ": " + p.Msg }

// ReadFile reads a stations file (R35j): a CSV file with a header row naming
// the columns name, lat and lon (in any order, any case; other columns are
// ignored) and a row for each station, its position in WGS84 decimal
// degrees. A file that can't be read, is larger than MaxBytes, has no such
// header or no station is refused with a *Problem. A row that's wrong (no
// name, a name longer than MaxName, a position that isn't a number or is
// out of range) is skipped with a warning; so are rows whose names are the
// same once normalised (Normalize) but whose positions aren't, which would
// otherwise pin a page to the wrong one of them.
func ReadFile(path string) (*File, error) {
	name := filepath.Base(path)
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	if st, err := f.Stat(); err == nil && st.Size() > MaxBytes {
		return nil, &Problem{File: name, Msg: fmt.Sprintf("is larger than %d MiB", MaxBytes>>20)}
	}
	data, err := io.ReadAll(io.LimitReader(f, MaxBytes+1))
	if err != nil {
		return nil, &Problem{File: name, Msg: "can't be read: " + err.Error()}
	}
	if len(data) > MaxBytes {
		return nil, &Problem{File: name, Msg: fmt.Sprintf("is larger than %d MiB", MaxBytes>>20)}
	}
	return parse(name, path, data)
}

func parse(name, path string, data []byte) (*File, error) {
	data = bytes.TrimPrefix(data, []byte(string(rune(0xFEFF))))
	if !utf8.Valid(data) {
		return nil, &Problem{File: name, Msg: "isn't UTF-8 text"}
	}
	r := csv.NewReader(bytes.NewReader(data))
	r.FieldsPerRecord = -1
	r.ReuseRecord = true
	header, err := r.Read()
	if err != nil {
		return nil, &Problem{File: name, Msg: "has no header row (name,lat,lon)"}
	}
	col := map[string]int{}
	for i, h := range header {
		h = strings.ToLower(strings.TrimSpace(h))
		if _, dup := col[h]; !dup {
			col[h] = i
		}
	}
	var missing []string
	for _, c := range []string{"name", "lat", "lon"} {
		if _, ok := col[c]; !ok {
			missing = append(missing, c)
		}
	}
	if len(missing) > 0 {
		return nil, &Problem{File: name, Msg: "its header row has no " + strings.Join(missing, ", ") + " column (it needs name, lat and lon)"}
	}
	out := &File{Path: path}
	warn := func(row int, msg string) {
		out.Skipped++
		if len(out.Warnings) < MaxWarnings {
			out.Warnings = append(out.Warnings, fmt.Sprintf("row %d: %s", row, msg))
		}
	}
	type seen struct {
		at  int // index in out.Stations, or -1 once ambiguous
		row int
		lon float64
		lat float64
	}
	byKey := map[string]*seen{}
	for row := 2; ; row++ {
		rec, err := r.Read()
		if err == io.EOF {
			break
		}
		if err != nil {
			var pe *csv.ParseError
			if errors.As(err, &pe) && pe.Err != csv.ErrFieldCount {
				return nil, &Problem{File: name, Msg: fmt.Sprintf("isn't valid CSV at row %d: %v", pe.StartLine, pe.Err)}
			}
			return nil, &Problem{File: name, Msg: "isn't valid CSV: " + err.Error()}
		}
		if len(out.Stations) >= MaxStations {
			return nil, &Problem{File: name, Msg: fmt.Sprintf("has more than %d stations", MaxStations)}
		}
		get := func(c string) string {
			if i := col[c]; i < len(rec) {
				return strings.TrimSpace(rec[i])
			}
			return ""
		}
		n := get("name")
		lat, latErr := strconv.ParseFloat(get("lat"), 64)
		lon, lonErr := strconv.ParseFloat(get("lon"), 64)
		key := Normalize(n)
		switch {
		case n == "" && get("lat") == "" && get("lon") == "":
			continue // a blank line
		case key == "":
			warn(row, "has no name")
			continue
		case utf8.RuneCountInString(n) > MaxName:
			warn(row, fmt.Sprintf("has a name longer than %d characters", MaxName))
			continue
		case latErr != nil || lonErr != nil || math.IsNaN(lat) || math.IsNaN(lon):
			warn(row, "has a lat or lon that isn't a number")
			continue
		case lat < -90 || lat > 90 || lon < -180 || lon > 180:
			warn(row, "has a position outside WGS84 latitude and longitude")
			continue
		}
		if s := byKey[key]; s != nil {
			if s.lon == lon && s.lat == lat {
				continue // the same station twice
			}
			if s.at >= 0 {
				out.Stations[s.at] = Station{} // removed below
				s.at = -1
				warn(s.row, "has a name another row also has, at another position")
			}
			warn(row, "has a name another row also has, at another position")
			continue
		}
		byKey[key] = &seen{at: len(out.Stations), row: row, lon: lon, lat: lat}
		out.Stations = append(out.Stations, Station{Name: n, Lon: lon, Lat: lat})
	}
	kept := out.Stations[:0]
	for _, s := range out.Stations {
		if s.Name != "" {
			kept = append(kept, s)
		}
	}
	out.Stations = kept
	if len(out.Stations) == 0 {
		return nil, &Problem{File: name, Msg: "has no stations"}
	}
	return out, nil
}

// Normalize is a name as it's compared (R35j): lower case, "&" read as
// "and", apostrophes dropped, every run of other characters than letters and
// digits one space, trimmed. "Example Hill" matches "EXAMPLE-HILL" and "Vale & Ridge" matches
// "Vale and Ridge".
func Normalize(s string) string {
	s = strings.ReplaceAll(s, "&", " and ")
	var b strings.Builder
	space := false
	for _, c := range s {
		if c == '\x27' || c == 0x2019 {
			continue // an apostrophe: "Example's" is "Examples"
		}
		if !unicode.IsLetter(c) && !unicode.IsDigit(c) {
			space = true
			continue
		}
		if space && b.Len() > 0 {
			b.WriteByte(' ')
		}
		space = false
		b.WriteRune(unicode.ToLower(c))
	}
	return b.String()
}

// Matcher matches alias names to stations (R35j), and holds them as the
// map's Stations layer draws them (R35k).
type Matcher struct {
	suffix *regexp.Regexp
	byKey  map[string]Station
	// Count is how many stations it holds.
	Count int
	// Attribution is the stations' credit, shown in the map's credits.
	Attribution string
	// Map is every station as a GeoJSON FeatureCollection of points, each
	// with its name (R35k), and MapGzip the same gzipped. Version names
	// them in the map's URL, so a browser keeps them until they change.
	Map, MapGzip []byte
	Version      string
}

// NewMatcher matches alias names against the file's stations. With a
// suffix pattern, only an alias name it matches is looked up, and only the
// part of the name before its first match: "(?i)\s+brigade\s+-\s+.*$"
// looks up "Example Hill Brigade - All" as "Example Hill", and never looks
// up "District 5 - Operations". Without one, the whole name is looked up.
func NewMatcher(f *File, suffix *regexp.Regexp, attribution string) *Matcher {
	m := &Matcher{suffix: suffix, byKey: map[string]Station{}, Attribution: attribution}
	for _, s := range f.Stations {
		m.byKey[Normalize(s.Name)] = s
	}
	m.Count = len(m.byKey)
	m.Map, m.MapGzip, m.Version = mapOf(f.Stations)
	return m
}

// mapOf is the stations as the map's GeoJSON (R35k), in file order, gzipped
// too, and its version: the first 16 hex digits of its SHA-256.
func mapOf(list []Station) (plain, gz []byte, version string) {
	type feature struct {
		Type       string `json:"type"`
		Properties struct {
			Name string `json:"name"`
		} `json:"properties"`
		Geometry struct {
			Type        string     `json:"type"`
			Coordinates [2]float64 `json:"coordinates"`
		} `json:"geometry"`
	}
	features := make([]feature, len(list))
	for i, s := range list {
		f := &features[i]
		f.Type, f.Properties.Name = "Feature", s.Name
		f.Geometry.Type, f.Geometry.Coordinates = "Point", [2]float64{s.Lon, s.Lat}
	}
	plain, _ = json.Marshal(struct {
		Type     string    `json:"type"`
		Features []feature `json:"features"`
	}{"FeatureCollection", features})
	var b bytes.Buffer
	w, _ := gzip.NewWriterLevel(&b, gzip.BestCompression)
	_, _ = w.Write(plain)
	_ = w.Close()
	sum := sha256.Sum256(plain)
	return plain, b.Bytes(), hex.EncodeToString(sum[:8])
}

// Match is the station an alias name names, and whether there is one: its
// name, with the suffix pattern's match and everything after it cut off,
// normalised, is a station's name normalised. A nil Matcher matches nothing.
func (m *Matcher) Match(alias string) (Station, bool) {
	if m == nil {
		return Station{}, false
	}
	if m.suffix != nil {
		loc := m.suffix.FindStringIndex(alias)
		if loc == nil {
			return Station{}, false
		}
		alias = alias[:loc[0]]
	}
	key := Normalize(alias)
	if key == "" {
		return Station{}, false
	}
	s, ok := m.byKey[key]
	return s, ok
}
