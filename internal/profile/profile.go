// Package profile loads, validates and compiles network and agency profiles
// (SPEC.md section 6, ADR 0001 section 2).
package profile

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/RIKIKU/PagerArchive/schemas"
)

// Priority is derived from a page's priority marker. The empty Priority means
// none (null).
type Priority string

const (
	Emergency    Priority = "Emergency"
	NonEmergency Priority = "Non-emergency"
	Admin        Priority = "Admin"
)

// StandardFields are the fields core features rely on (R8).
var StandardFields = []string{"job_number", "event_type", "description", "address", "locality", "grid_ref", "units", StandardCallSign, StandardCallSigns}

// OldCallSign is the call sign's name before ADR 0040: a profile or golden
// table that still says it is read as call_sign, with a warning to rename it.
const OldCallSign = "group"

// StandardCallSign is the call sign's field (R8): the paged unit's call sign,
// often a short code at the end of a page.
const StandardCallSign = "call_sign"

// StandardCallSigns is the list of the call signs a page dispatches and the
// roles it names, apart from its appliances (R8, ADR 0047): filled by a
// format that captures it or moves a split field's tokens into it (into).
const StandardCallSigns = "call_signs"

// ListFields are standard fields that hold a list.
var ListFields = map[string]bool{"units": true, StandardCallSigns: true}

// Network is a compiled network profile.
type Network struct {
	Name        string
	File        string
	Hash        string
	Markers     map[string]Priority
	Ignored     []CapcodeRange
	Heartbeat   []CapcodeRange
	Redactions  []Redaction
	JobPatterns []*regexp.Regexp
	// DeploymentCodes finds the codes that open large events (R5, R87), such
	// as one naming a pre-formed group of appliances sent together. nil: the
	// network has none, and only jobs with enough Emergency pages open large
	// events. With a group named "code", the group is the code; otherwise the
	// whole match is.
	DeploymentCodes     *regexp.Regexp
	DeploymentCodeGroup int
	// Fireground finds the fireground channels a page names (R5, R92a): with
	// a group named "number", the group is the number; otherwise the whole
	// match is. nil: the network has none, and no page links to the radio.
	Fireground      *regexp.Regexp
	FiregroundGroup int
	Categories      []Category
	DatasetPath     string // absolute or relative to the working directory
	Attribution     string
	StreetTypes     map[string]string
	GridSystem      string // how grid references are read (R25); "" if not given
	// Areas are the layers of named polygons a located page can fall in,
	// drawn on the map (R88, ADR 0035), in the profile's order; none when it
	// names none. A page can be in one area of each layer. They're left out
	// of Hash: they don't change what a page says, so changing them
	// re-parses nothing (R88d).
	Areas []*Areas
	// Stations are where a page with no location, whose alias names one of
	// them, is shown on the map (R35j, ADR 0061); nil when the profile names
	// none. Left out of Hash, as Areas are: they change no page.
	Stations *Stations
}

// Stations is a network profile's stations file (R35j): a CSV file of named
// points, how an alias name is cut down to a station's name, and the data's
// credit.
type Stations struct {
	Path string // absolute or relative to the working directory
	// AliasSuffix, if set, is what's cut off an alias name (its first match
	// and everything after it) to leave the station's name; an alias name it
	// doesn't match names no station. nil: the whole name is compared.
	AliasSuffix *regexp.Regexp
	Attribution string
}

// Areas is one layer of a network profile's areas (R88): a GeoJSON file of
// named polygons, what one is called, whose data they are and how the map
// outlines them.
type Areas struct {
	ID           string // the layer's machine name, unique in the profile, such as "districts"
	Path         string // absolute or relative to the working directory
	Label        string // shown before each name: "District" makes "District 08"
	NameProperty string // the feature property holding each one's name
	Attribution  string
	Outline      string // how the map draws it: "solid", "dashed" or "dotted"
	// Dispatch gives an area of the layer its dispatch channel (R92f), if
	// the profile names how; nil: the layer's areas have none.
	Dispatch *DispatchChannels
}

// DispatchChannels is how a layer's areas map to their dispatch channels
// (R92f): a name listed in Names has its number, and any other name that's
// all digits (ASCII 0-9) goes through the template, if there is one: its
// number (leading zeros dropped) padded with zeros to Width digits, between
// Prefix and Suffix. "5{name:02}" makes "08" 508 and "13" 513.
type DispatchChannels struct {
	Template       bool
	Prefix, Suffix string
	Width          int
	Names          map[string]int32
}

// dispatchTemplate is a dispatch_channel template: digits around exactly
// one {name} or {name:0N}.
var dispatchTemplate = regexp.MustCompile(`^([0-9]*)\{name(?::0([1-9]))?\}([0-9]*)$`)

// Channel is the dispatch channel of the area named name, and whether it
// has one. A number is as R92a counts one: leading zeros dropped, at most 9
// digits.
func (d *DispatchChannels) Channel(name string) (int32, bool) {
	if d == nil {
		return 0, false
	}
	if n, ok := d.Names[name]; ok {
		return n, true
	}
	if !d.Template || name == "" || strings.Trim(name, "0123456789") != "" {
		return 0, false
	}
	digits := strings.TrimLeft(name, "0")
	if digits == "" {
		digits = "0"
	}
	if len(digits) < d.Width {
		digits = strings.Repeat("0", d.Width-len(digits)) + digits
	}
	return ChannelNumber(d.Prefix + digits + d.Suffix)
}

// ChannelNumber reads a channel number as R92a does: all ASCII digits,
// leading zeros dropped, at most 9 digits left.
func ChannelNumber(s string) (int32, bool) {
	if s == "" || strings.Trim(s, "0123456789") != "" {
		return 0, false
	}
	s = strings.TrimLeft(s, "0")
	if len(s) > 9 {
		return 0, false
	}
	var n int32
	for _, c := range s {
		n = n*10 + int32(c-'0')
	}
	return n, true
}

// Outlines are the map's outline styles (R88c), and the default of each
// layer that names none, by its place in the list.
var Outlines = []string{"solid", "dashed", "dotted"}

// CapcodeRange is an inclusive range of capcodes.
type CapcodeRange struct{ From, To int }

func (r CapcodeRange) Contains(c int) bool { return c >= r.From && c <= r.To }

// Redaction is one named redaction rule. If its pattern has a group named
// "redact", only that group is replaced; otherwise the whole match is.
type Redaction struct {
	Name  string
	Re    *regexp.Regexp
	Group int // index of the "redact" group, or 0 for the whole match
}

// Apply replaces each match (or its "redact" group) with replacement.
func (r Redaction) Apply(s, replacement string) string {
	if r.Group == 0 {
		return r.Re.ReplaceAllLiteralString(s, replacement)
	}
	var b strings.Builder
	last := 0
	for _, m := range r.Re.FindAllStringSubmatchIndex(s, -1) {
		start, end := m[2*r.Group], m[2*r.Group+1]
		if start < 0 || end == start {
			continue
		}
		b.WriteString(s[last:start])
		b.WriteString(replacement)
		last = end
	}
	b.WriteString(s[last:])
	return b.String()
}

// Category maps event-type codes to a report category.
type Category struct {
	Name  string
	Codes []string
}

// Agency is a compiled agency profile.
type Agency struct {
	Name string
	// Description is the profile's own name for the agency, such as
	// "Example Fire Service"; "" if it gives none. Display only.
	Description string
	File        string
	// Hash decides whether pages are re-parsed (R23a): the file's, with its
	// display-only members cut out (labels, levels, description and
	// comments), so changing those re-parses nothing (ADR 0045).
	Hash string
	// FileHash is the whole file's, as Hash was before display-only members
	// were cut out of it: an install upgraded from then compares it with the
	// hash it saved, so the upgrade itself re-parses nothing (ADR 0045).
	FileHash string
	Formats  []Format
	Labels   map[string]map[string]string
	// FieldNames are what the app calls some of its extra fields (R9), in
	// place of their machine names: display only.
	FieldNames map[string]string
	// Levels are the agency's ordered level fields (R7, R49a), such as an
	// alarm level, in the profile's order: an integration's filter can keep
	// pages at or above one of a field's levels. Display and filter only:
	// they change nothing a page says. Empty: the agency has none.
	Levels []LevelField
	// LargeEventFields are field values that open a large event (R87): a
	// page whose field holds a listed value opens one, as a page with a code
	// does. Empty: the agency's fields open none.
	LargeEventFields []LargeEventField
	// Warnings are problems that don't stop the profile loading, such as the
	// call sign's old name (ADR 0040), each as "file: at path: message".
	Warnings []string
}

// LargeEventField is one large_event_fields rule: the values of one text
// field that open a large event. Values are compared exactly, as extracted
// (P3): no order, case folding or ranges.
type LargeEventField struct {
	Field  string
	Values map[string]bool
}

// LevelField is one of an agency's level fields (R7, R49a): a text field
// whose values are levels in an order, lowest first, each with the label
// the integration form shows. A value the list doesn't have is no level:
// it's never at or above any.
type LevelField struct {
	Field  string
	Label  string // what the field is called, such as "Alarm level"
	Levels []Level
	rank   map[string]int
}

// Level is one value of a level field and its label.
type Level struct {
	Value string `json:"value"`
	Label string `json:"label"`
}

// Rank is a value's place in the field's order, from 0 for the lowest, or
// -1 for a value the list doesn't have. Values are compared exactly, as
// extracted (P3).
func (l *LevelField) Rank(value string) int {
	if r, ok := l.rank[value]; ok {
		return r
	}
	return -1
}

// LevelField is the agency's level field named field, or nil if it has
// none by that name. A nil agency has none.
func (a *Agency) LevelField(field string) *LevelField {
	if a == nil {
		return nil
	}
	for i := range a.Levels {
		if a.Levels[i].Field == field {
			return &a.Levels[i]
		}
	}
	return nil
}

// OpensLargeEvent reports whether parsed fields hold a value one of the
// agency's large_event_fields rules lists (R87). It says nothing of the
// page's priority or alias: the events package applies those (only
// Emergency pages to aliased capcodes count). A nil agency opens none.
func (a *Agency) OpensLargeEvent(fields map[string]any) bool {
	if a == nil {
		return false
	}
	for _, r := range a.LargeEventFields {
		if v, ok := fields[r.Field].(string); ok && r.Values[v] {
			return true
		}
	}
	return false
}

// Format is one compiled agency format.
type Format struct {
	Name       string
	Priorities map[Priority]bool // nil: every priority, including none
	Re         *regexp.Regexp    // nil: text-only format, matches everything
	Split      map[string]*regexp.Regexp
	// Into moves some of a split field's tokens into another list (R7,
	// ADR 0047), by the split field's name.
	Into      map[string]*Into
	AddrSplit map[string]AddressSplit
}

// Into is a split field's into (R7, ADR 0047): the list a token moves to
// when it's one of the known values or the pattern matches all of it.
// Values are compared exactly, as extracted (P3).
type Into struct {
	Field  string
	Values map[string]bool
	Match  *regexp.Regexp // anchored to the whole token; nil when none is given
}

// Moves reports whether a token moves into the other list.
func (in *Into) Moves(token string) bool {
	return in.Values[token] || (in.Match != nil && in.Match.MatchString(token))
}

// AddressSplit names the fields an address_split writes.
type AddressSplit struct{ Description, Address string }

// Set is every profile found in a directory.
type Set struct {
	Networks map[string]*Network
	Agencies map[string]*Agency
}

// Warnings are every agency profile's warnings, in order: problems that
// don't stop the profiles loading (ADR 0040).
func (s *Set) Warnings() []string {
	var out []string
	for _, a := range s.Agencies {
		out = append(out, a.Warnings...)
	}
	sort.Strings(out)
	return out
}

// Error is a problem in one profile file, at a JSON Pointer path.
type Error struct {
	File, Path, Msg string
}

func (e *Error) Error() string {
	if e.Path == "" {
		return e.File + ": " + e.Msg
	}
	return e.File + ": at " + e.Path + ": " + e.Msg
}

// LoadDir loads every profile under dir. A JSON file is a profile when its
// top-level "kind" is "network" or "agency"; other JSON files (golden tables,
// address datasets) are skipped. All problems are returned, joined.
func LoadDir(dir string) (*Set, error) {
	set := &Set{Networks: map[string]*Network{}, Agencies: map[string]*Agency{}}
	var errs []error
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || !strings.HasSuffix(d.Name(), ".json") {
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		var head struct {
			Kind string `json:"kind"`
		}
		if err := json.Unmarshal(data, &head); err != nil {
			// Report broken profiles rather than skipping them silently.
			if bytes.Contains(data, []byte(`"kind"`)) {
				errs = append(errs, &Error{File: path, Msg: "not valid JSON: " + err.Error()})
			}
			return nil
		}
		switch head.Kind {
		case "network":
			n, e := loadNetwork(path, data)
			errs = append(errs, e...)
			if n != nil {
				if prev, dup := set.Networks[n.Name]; dup {
					errs = append(errs, &Error{File: path, Path: "/name", Msg: fmt.Sprintf("network profile %q is also defined in %s", n.Name, prev.File)})
				}
				set.Networks[n.Name] = n
			}
		case "agency":
			a, e := loadAgency(path, data)
			errs = append(errs, e...)
			if a != nil {
				if prev, dup := set.Agencies[a.Name]; dup {
					errs = append(errs, &Error{File: path, Path: "/name", Msg: fmt.Sprintf("agency profile %q is also defined in %s", a.Name, prev.File)})
				}
				set.Agencies[a.Name] = a
			}
		}
		return nil
	})
	if err != nil {
		errs = append(errs, err)
	}
	if len(errs) > 0 {
		return nil, errors.Join(errs...)
	}
	return set, nil
}

func hashOf(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func schemaErrors(path, schema string, data []byte) []error {
	var errs []error
	for _, p := range schemas.Validate(schema, data) {
		errs = append(errs, &Error{File: path, Path: p.Path, Msg: p.Message})
	}
	return errs
}

type networkJSON struct {
	Name           string            `json:"name"`
	Markers        map[string]string `json:"priority_markers"`
	Ignored        []string          `json:"ignored_capcodes"`
	Heartbeat      []string          `json:"heartbeat_capcodes"`
	Redactions     []redactionJSON   `json:"redaction_rules"`
	JobPatterns    []string          `json:"job_number_patterns"`
	DeploymentCode string            `json:"deployment_code_pattern"`
	Fireground     string            `json:"fireground_channel_pattern"`
	Categories     []categoryJSON    `json:"event_categories"`
	AddressDataset struct {
		Path        string `json:"path"`
		Attribution string `json:"attribution"`
	} `json:"address_dataset"`
	GridReference struct {
		System string `json:"system"`
	} `json:"grid_reference"`
	StreetTypes map[string]string `json:"street_types"`
	Areas       []struct {
		ID           string `json:"id"`
		Path         string `json:"path"`
		Label        string `json:"label"`
		NameProperty string `json:"name_property"`
		Attribution  string `json:"attribution"`
		Outline      string `json:"outline"`
		// R92f: the template, and named areas' own numbers.
		DispatchChannel  string           `json:"dispatch_channel"`
		DispatchChannels map[string]int64 `json:"dispatch_channels"`
	} `json:"areas"`
	Stations *struct {
		Path        string `json:"path"`
		AliasSuffix string `json:"alias_suffix"`
		Attribution string `json:"attribution"`
	} `json:"stations"`
}

// parseHash is a network profile's hash, which decides whether pages are
// re-parsed (R23a): the file's, with its top-level "areas" member cut out,
// so adding, changing or removing areas re-parses nothing (R88d), and its
// "stations" member too, which change no page either (R35j).
func parseHash(data []byte) string {
	return hashOf(withoutMembers(data, func(key string) bool { return key == "areas" || key == "stations" }))
}

// agencyHash is an agency profile's hash, which decides whether pages are
// re-parsed (R23a): the file's, with its display-only top-level members cut
// out, so changing them re-parses nothing (ADR 0045): labels and levels
// (shown, and an integration's level filter, R49a), the description and
// comments. Everything else (formats, large_event_fields, the name) can
// change what a page says or which events it opens, so it counts. So do
// fileValues, the values its formats' into read from files (R23a, ADR
// 0047), each file's in order; a profile that reads none hashes as before.
func agencyHash(data []byte, fileValues []string) string {
	b := withoutMembers(data, displayOnly)
	if len(fileValues) == 0 {
		return hashOf(b)
	}
	b = append(append([]byte{}, b...), "\n\x00into values files\n"...)
	for _, v := range fileValues {
		b = append(append(b, v...), '\n')
	}
	return hashOf(b)
}

// displayOnly names an agency profile's top-level members that change
// nothing a page says (ADR 0045).
func displayOnly(key string) bool {
	return key == "labels" || key == "field_names" || key == "levels" || key == "description" || strings.HasPrefix(key, "_")
}

// withoutMembers is data with every top-level member whose key drop names
// cut out, so it hashes as the file would without them. Each cut takes the
// member with the comma before it, or for a first member the comma after
// it. Anything that isn't a JSON object is returned as it is.
func withoutMembers(data []byte, drop func(key string) bool) []byte {
	for {
		cut, ok := cutMember(data, drop)
		if !ok {
			return data
		}
		data = cut
	}
}

// cutMember cuts the first top-level member drop names out of data, and
// reports whether there was one.
func cutMember(data []byte, drop func(key string) bool) ([]byte, bool) {
	dec := json.NewDecoder(bytes.NewReader(data))
	if t, err := dec.Token(); err != nil || t != json.Delim('{') {
		return data, false
	}
	first := true
	for dec.More() {
		before := int(dec.InputOffset()) // the end of the previous value, or the '{'
		t, err := dec.Token()
		if err != nil {
			return data, false
		}
		var raw json.RawMessage
		if err := dec.Decode(&raw); err != nil {
			return data, false
		}
		end := int(dec.InputOffset())
		if key, _ := t.(string); drop(key) {
			from, to := before, end
			if first {
				// From the key itself to the next member's key.
				for from < len(data) && isSpace(data[from]) {
					from++
				}
				for to < len(data) && (isSpace(data[to]) || data[to] == ',') {
					to++
				}
			}
			return append(append([]byte{}, data[:from]...), data[to:]...), true
		}
		first = false
	}
	return data, false
}

func isSpace(b byte) bool { return b == ' ' || b == '\t' || b == '\n' || b == '\r' }

type redactionJSON struct {
	Name         string   `json:"name"`
	Pattern      string   `json:"pattern"`
	MustNotMatch []string `json:"must_not_match"`
}

type categoryJSON struct {
	Category string   `json:"category"`
	Codes    []string `json:"codes"`
}

func loadNetwork(path string, data []byte) (*Network, []error) {
	if errs := schemaErrors(path, schemas.Network, data); len(errs) > 0 {
		return nil, errs
	}
	var j networkJSON
	if err := json.Unmarshal(data, &j); err != nil {
		return nil, []error{&Error{File: path, Msg: err.Error()}}
	}
	var errs []error
	fail := func(p, msg string) { errs = append(errs, &Error{File: path, Path: p, Msg: msg}) }

	n := &Network{
		Name:        j.Name,
		File:        path,
		Hash:        parseHash(data),
		Markers:     map[string]Priority{},
		Attribution: j.AddressDataset.Attribution,
		StreetTypes: j.StreetTypes,
		GridSystem:  j.GridReference.System,
	}
	for k, v := range j.Markers {
		if utf8.RuneCountInString(k) != 2 {
			fail("/priority_markers/"+k, fmt.Sprintf("marker %q must be exactly 2 characters", k))
		}
		n.Markers[k] = Priority(v)
	}
	n.DatasetPath = j.AddressDataset.Path
	if !filepath.IsAbs(n.DatasetPath) {
		n.DatasetPath = filepath.Join(filepath.Dir(path), n.DatasetPath)
	}
	ids := map[string]bool{}
	for i, a := range j.Areas {
		l := &Areas{ID: a.ID, Path: a.Path, Label: a.Label, NameProperty: a.NameProperty, Attribution: a.Attribution, Outline: a.Outline}
		if !filepath.IsAbs(l.Path) {
			l.Path = filepath.Join(filepath.Dir(path), l.Path)
		}
		if l.Outline == "" {
			l.Outline = Outlines[i%len(Outlines)]
		}
		if ids[l.ID] {
			fail(fmt.Sprintf("/areas/%d/id", i), fmt.Sprintf("duplicate areas id %q", l.ID))
		}
		if a.DispatchChannel != "" || len(a.DispatchChannels) > 0 {
			d := &DispatchChannels{Names: map[string]int32{}}
			if a.DispatchChannel != "" {
				m := dispatchTemplate.FindStringSubmatch(a.DispatchChannel)
				if m == nil {
					fail(fmt.Sprintf("/areas/%d/dispatch_channel", i), fmt.Sprintf("dispatch_channel %q must be digits around one {name} or {name:0N} (N 1-9), such as \"5{name:02}\"", a.DispatchChannel))
				} else {
					d.Template, d.Prefix, d.Suffix = true, m[1], m[3]
					if m[2] != "" {
						d.Width = int(m[2][0] - '0')
					}
				}
			}
			for name, v := range a.DispatchChannels {
				if v < 0 || v > 999999999 {
					fail(fmt.Sprintf("/areas/%d/dispatch_channels/%s", i, name), fmt.Sprintf("dispatch channel %d must be from 0 to 999999999", v))
					continue
				}
				d.Names[name] = int32(v)
			}
			l.Dispatch = d
		}
		ids[l.ID] = true
		n.Areas = append(n.Areas, l)
	}
	for i, s := range j.Ignored {
		r, err := parseRange(s)
		if err != nil {
			fail(fmt.Sprintf("/ignored_capcodes/%d", i), err.Error())
		}
		n.Ignored = append(n.Ignored, r)
	}
	for i, s := range j.Heartbeat {
		r, err := parseRange(s)
		if err != nil {
			fail(fmt.Sprintf("/heartbeat_capcodes/%d", i), err.Error())
		}
		n.Heartbeat = append(n.Heartbeat, r)
	}
	seen := map[string]bool{}
	for i, r := range j.Redactions {
		p := fmt.Sprintf("/redaction_rules/%d", i)
		if seen[r.Name] {
			fail(p+"/name", fmt.Sprintf("duplicate rule name %q", r.Name))
		}
		seen[r.Name] = true
		re, err := regexp.Compile(r.Pattern)
		if err != nil {
			fail(p+"/pattern", err.Error())
			continue
		}
		if re.MatchString("") {
			fail(p+"/pattern", "pattern matches empty text")
			continue
		}
		rule := Redaction{Name: r.Name, Re: re}
		if g := re.SubexpIndex("redact"); g > 0 {
			rule.Group = g
		}
		// Section 14: a rule that alters one of its own must-not-match
		// examples stops the server.
		for k, ex := range r.MustNotMatch {
			if rule.Apply(ex, "REDACTED") != ex {
				fail(fmt.Sprintf("%s/must_not_match/%d", p, k), fmt.Sprintf("rule %q alters its own must-not-match example", r.Name))
			}
		}
		n.Redactions = append(n.Redactions, rule)
	}
	for i, s := range j.JobPatterns {
		re, err := regexp.Compile(s)
		if err != nil {
			fail(fmt.Sprintf("/job_number_patterns/%d", i), err.Error())
			continue
		}
		n.JobPatterns = append(n.JobPatterns, re)
	}
	if j.DeploymentCode != "" {
		re, err := regexp.Compile(j.DeploymentCode)
		switch {
		case err != nil:
			fail("/deployment_code_pattern", err.Error())
		case re.MatchString(""):
			fail("/deployment_code_pattern", "pattern matches empty text")
		default:
			n.DeploymentCodes = re
			if g := re.SubexpIndex("code"); g > 0 {
				n.DeploymentCodeGroup = g
			}
		}
	}
	if j.Fireground != "" {
		re, err := regexp.Compile(j.Fireground)
		switch {
		case err != nil:
			fail("/fireground_channel_pattern", err.Error())
		case re.MatchString(""):
			fail("/fireground_channel_pattern", "pattern matches empty text")
		default:
			n.Fireground = re
			if g := re.SubexpIndex("number"); g > 0 {
				n.FiregroundGroup = g
			}
		}
	}
	if j.Stations != nil {
		st := &Stations{Path: j.Stations.Path, Attribution: j.Stations.Attribution}
		if st.Path == "" {
			fail("/stations/path", "stations need a path")
		} else if !filepath.IsAbs(st.Path) {
			st.Path = filepath.Join(filepath.Dir(path), st.Path)
		}
		if j.Stations.AliasSuffix != "" {
			re, err := regexp.Compile(j.Stations.AliasSuffix)
			switch {
			case err != nil:
				fail("/stations/alias_suffix", err.Error())
			case re.MatchString(""):
				fail("/stations/alias_suffix", "pattern matches empty text")
			default:
				st.AliasSuffix = re
			}
		}
		n.Stations = st
	}
	for _, c := range j.Categories {
		n.Categories = append(n.Categories, Category{Name: c.Category, Codes: c.Codes})
	}
	if len(errs) > 0 {
		return nil, errs
	}
	return n, nil
}

func parseRange(s string) (CapcodeRange, error) {
	from, to, isRange := strings.Cut(s, "-")
	a, _ := strconv.Atoi(from)
	b := a
	if isRange {
		b, _ = strconv.Atoi(to)
	}
	if b < a {
		return CapcodeRange{}, fmt.Errorf("range %q ends before it starts", s)
	}
	return CapcodeRange{From: a, To: b}, nil
}

type agencyJSON struct {
	Name             string                       `json:"name"`
	Description      string                       `json:"description"`
	Formats          []formatJSON                 `json:"formats"`
	Labels           map[string]map[string]string `json:"labels"`
	FieldNames       map[string]string            `json:"field_names"`
	LargeEventFields []largeEventFieldJSON        `json:"large_event_fields"`
	Levels           []levelFieldJSON             `json:"levels"`
}

type levelFieldJSON struct {
	Field  string  `json:"field"`
	Label  string  `json:"label"`
	Values []Level `json:"values"`
}

type largeEventFieldJSON struct {
	Field  string   `json:"field"`
	Values []string `json:"values"`
}

type formatJSON struct {
	Name       string               `json:"name"`
	Priorities []string             `json:"priorities"`
	Match      string               `json:"match"`
	Fields     map[string]fieldJSON `json:"fields"`
}

type fieldJSON struct {
	Split        *string   `json:"split"`
	Into         *intoJSON `json:"into"`
	AddressSplit *struct {
		Description string `json:"description"`
		Address     string `json:"address"`
	} `json:"address_split"`
}

type intoJSON struct {
	Field      string   `json:"field"`
	Values     []string `json:"values"`
	ValuesFile string   `json:"values_file"`
	Match      *string  `json:"match"`
}

var fieldName = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)

func loadAgency(path string, data []byte) (*Agency, []error) {
	if errs := schemaErrors(path, schemas.Agency, data); len(errs) > 0 {
		return nil, errs
	}
	var j agencyJSON
	if err := json.Unmarshal(data, &j); err != nil {
		return nil, []error{&Error{File: path, Msg: err.Error()}}
	}
	var errs []error
	fail := func(p, msg string) { errs = append(errs, &Error{File: path, Path: p, Msg: msg}) }

	var warnings []string
	warn := func(p, msg string) { warnings = append(warnings, (&Error{File: path, Path: p, Msg: msg}).Error()) }
	renameOldCallSign(&j, warn, fail)

	a := &Agency{Name: j.Name, Description: j.Description, File: path, FileHash: hashOf(data), Labels: j.Labels, FieldNames: j.FieldNames, Warnings: warnings}
	// The values its formats' into read from files, which count in the
	// hash (R23a, ADR 0047).
	var fileValues []string
	names := map[string]bool{}
	// What the formats extract, for large_event_fields: text fields, and
	// fields a format splits into a list.
	text, lists := map[string]bool{}, map[string]bool{}
	for i, fj := range j.Formats {
		p := fmt.Sprintf("/formats/%d", i)
		if names[fj.Name] {
			fail(p+"/name", fmt.Sprintf("duplicate format name %q", fj.Name))
		}
		names[fj.Name] = true
		f := Format{Name: fj.Name, Split: map[string]*regexp.Regexp{}, Into: map[string]*Into{}, AddrSplit: map[string]AddressSplit{}}
		if fj.Priorities != nil {
			f.Priorities = map[Priority]bool{}
			for _, pr := range fj.Priorities {
				f.Priorities[Priority(pr)] = true
			}
		}
		groups := map[string]bool{}
		if fj.Match != "" {
			re, err := regexp.Compile(fj.Match)
			if err != nil {
				fail(p+"/match", err.Error())
				continue
			}
			f.Re = re
			for _, g := range re.SubexpNames() {
				if g == "" {
					continue
				}
				if !fieldName.MatchString(strings.TrimPrefix(g, "_")) {
					fail(p+"/match", fmt.Sprintf("group name %q: use lower-case letters, digits and _", g))
				}
				groups[g] = true
			}
		}
		// Every field a format can output.
		outputs := map[string]string{}
		for g := range groups {
			if !strings.HasPrefix(g, "_") {
				outputs[g] = "group"
			}
		}
		keys := make([]string, 0, len(fj.Fields))
		for k := range fj.Fields {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, name := range keys {
			opt := fj.Fields[name]
			fp := p + "/fields/" + name
			if !groups[name] {
				fail(fp, fmt.Sprintf("no group named %q in match", name))
				continue
			}
			switch {
			case opt.Split != nil && opt.AddressSplit != nil:
				fail(fp, "a field takes split or address_split, not both")
			case opt.Split != nil:
				re, err := regexp.Compile(*opt.Split)
				if err != nil {
					fail(fp+"/split", err.Error())
					continue
				}
				f.Split[name] = re
				if opt.Into != nil {
					in, values := compileInto(path, fp+"/into", name, re, opt.Into, fail)
					if in != nil {
						f.Into[name] = in
					}
					fileValues = append(fileValues, values...)
				}
			case opt.Into != nil:
				fail(fp+"/into", "into moves a split field's tokens: add split beside it")
			case opt.AddressSplit != nil:
				as := AddressSplit{Description: opt.AddressSplit.Description, Address: opt.AddressSplit.Address}
				for _, out := range []string{as.Description, as.Address} {
					if strings.HasPrefix(out, "_") || !fieldName.MatchString(out) {
						fail(fp+"/address_split", fmt.Sprintf("%q is not a field name", out))
					}
					if _, dup := outputs[out]; dup {
						fail(fp+"/address_split", fmt.Sprintf("field %q is also written by another group", out))
					}
					outputs[out] = "address_split"
				}
				if ListFields[as.Description] || ListFields[as.Address] {
					fail(fp+"/address_split", "address_split can't write a list field")
				}
				f.AddrSplit[name] = as
			}
		}
		for g := range groups {
			if ListFields[g] && f.Split[g] == nil {
				fail(p+"/fields/"+g, fmt.Sprintf("%s is a list field: add fields.%s.split", g, g))
			}
		}
		for g := range groups {
			_, addr := f.AddrSplit[g]
			switch {
			case strings.HasPrefix(g, "_") || addr:
			case f.Split[g] != nil || ListFields[g]:
				lists[g] = true
			default:
				text[g] = true
			}
		}
		for _, as := range f.AddrSplit {
			text[as.Description], text[as.Address] = true, true
		}
		// Where a split field's tokens move (ADR 0047): a list of their own,
		// not a field the format captures or writes otherwise.
		for _, name := range keys {
			in := f.Into[name]
			if in == nil {
				continue
			}
			if out, written := outputs[in.Field]; written && out != "into" && in.Field != name {
				fail(p+"/fields/"+name+"/into/field", fmt.Sprintf("this format also captures or writes %q: into moves tokens into a list no group fills", in.Field))
				continue
			}
			outputs[in.Field] = "into"
			lists[in.Field] = true
		}
		a.Formats = append(a.Formats, f)
	}
	a.Hash = agencyHash(data, fileValues)
	a.LargeEventFields = largeEventFields(j.LargeEventFields, text, lists, fail)
	a.Levels = levelFields(j.Levels, text, lists, fail)
	if len(errs) > 0 {
		return nil, errs
	}
	return a, nil
}

// oldCapture finds a capture named with the call sign's old name, in either
// of RE2's spellings, not after a backslash.
var oldCapture = regexp.MustCompile(`(^|[^\\])\(\?(P?)<` + OldCallSign + `>`)

// renameOldCallSign reads the call sign's old name, group, as call_sign
// (R8, ADR 0040), so a profile from before the rename keeps working: a
// capture, its fields options, its labels and a large_event_fields rule
// that name it. Each is a warning saying to rename it; a format or a part of
// the profile that names both is an error.
func renameOldCallSign(j *agencyJSON, warn, fail func(p, msg string)) {
	const rename = "the call sign's field is now call_sign (ADR 0040): rename group to call_sign"
	for i := range j.Formats {
		f := &j.Formats[i]
		p := fmt.Sprintf("/formats/%d", i)
		if oldCapture.MatchString(f.Match) {
			re, err := regexp.Compile(f.Match)
			if err == nil && slices.Contains(re.SubexpNames(), StandardCallSign) {
				fail(p+"/match", "captures both group and call_sign: group is call_sign's old name (ADR 0040); remove one")
			} else {
				f.Match = oldCapture.ReplaceAllString(f.Match, "${1}(?${2}<"+StandardCallSign+">")
				warn(p+"/match", rename)
			}
		}
		if opt, ok := f.Fields[OldCallSign]; ok {
			if _, both := f.Fields[StandardCallSign]; both {
				fail(p+"/fields/"+OldCallSign, "fields has both group and call_sign: group is call_sign's old name (ADR 0040); remove one")
			} else {
				delete(f.Fields, OldCallSign)
				f.Fields[StandardCallSign] = opt
				warn(p+"/fields/"+OldCallSign, rename)
			}
		}
		for name, opt := range f.Fields {
			if as := opt.AddressSplit; as != nil && (as.Description == OldCallSign || as.Address == OldCallSign) {
				fail(p+"/fields/"+name+"/address_split", "group is call_sign's old name (ADR 0040): write call_sign")
			}
		}
	}
	if table, ok := j.Labels[OldCallSign]; ok {
		if _, both := j.Labels[StandardCallSign]; both {
			fail("/labels/"+OldCallSign, "labels has both group and call_sign: group is call_sign's old name (ADR 0040); remove one")
		} else {
			delete(j.Labels, OldCallSign)
			j.Labels[StandardCallSign] = table
			warn("/labels/"+OldCallSign, rename)
		}
	}
	for i := range j.LargeEventFields {
		if r := &j.LargeEventFields[i]; r.Field == OldCallSign {
			r.Field = StandardCallSign
			warn(fmt.Sprintf("/large_event_fields/%d/field", i), rename)
		}
	}
}

// compileInto compiles a split field's into (R7, ADR 0047): the list some of
// its tokens move to, by known values (in the profile, in a file beside it,
// or both) and a pattern a whole token matches. The schema has checked its
// shape. profilePath is the profile's file, which a values_file is relative
// to; p is the into's JSON path. It returns nil after a problem, and the
// values read from the file, after a line naming it, for the hash.
func compileInto(profilePath, p, splitField string, split *regexp.Regexp, j *intoJSON, fail func(p, msg string)) (*Into, []string) {
	in := &Into{Field: j.Field, Values: map[string]bool{}}
	ok := true
	bad := func(p, msg string) { fail(p, msg); ok = false }
	switch {
	case j.Field == splitField:
		bad(p+"/field", fmt.Sprintf("%q is the field being split: into moves its tokens into another list", j.Field))
	case j.Field == OldCallSign || (slices.Contains(StandardFields, j.Field) && !ListFields[j.Field]):
		bad(p+"/field", fmt.Sprintf("%q is a single-value field: into moves tokens into a list (%s, units or an extra field)", j.Field, StandardCallSigns))
	case strings.HasPrefix(j.Field, "_") || !fieldName.MatchString(j.Field):
		bad(p+"/field", fmt.Sprintf("%q is not a field name: use lower-case letters, digits and _", j.Field))
	}
	if j.Values == nil && j.ValuesFile == "" && j.Match == nil {
		bad(p, "into needs values, a values_file or a match: which tokens move")
	}
	// add takes one known value, at path at, if it could be a token.
	add := func(at, where, v string) {
		switch {
		case v == "":
			bad(at, where+"a value can't be empty")
		case strings.TrimSpace(v) != v:
			bad(at, where+fmt.Sprintf("value %q starts or ends with a space: split tokens are trimmed, so it would never match", v))
		case in.Values[v]:
			bad(at, where+fmt.Sprintf("value %q is listed twice", v))
		case len(split.Split(v, -1)) != 1:
			bad(at, where+fmt.Sprintf("value %q would be split: it could never be one token", v))
		default:
			in.Values[v] = true
		}
	}
	for k, v := range j.Values {
		add(fmt.Sprintf("%s/values/%d", p, k), "", v)
	}
	var fileValues []string
	if j.ValuesFile != "" {
		file := j.ValuesFile
		if !filepath.IsAbs(file) {
			file = filepath.Join(filepath.Dir(profilePath), file)
		}
		data, err := os.ReadFile(file)
		switch {
		case err != nil:
			bad(p+"/values_file", fmt.Sprintf("values_file %q can't be read: %v", j.ValuesFile, errors.Unwrap(err)))
		case !utf8.Valid(data):
			bad(p+"/values_file", fmt.Sprintf("values_file %q isn't UTF-8 text", j.ValuesFile))
		default:
			fileValues = append(fileValues, "\x00"+j.ValuesFile)
			data = bytes.TrimPrefix(data, []byte{0xEF, 0xBB, 0xBF}) // a byte order mark
			for n, line := range strings.Split(string(data), "\n") {
				v := strings.TrimSpace(line)
				if v == "" || strings.HasPrefix(v, "#") {
					continue
				}
				add(p+"/values_file", fmt.Sprintf("%s line %d: ", j.ValuesFile, n+1), v)
				fileValues = append(fileValues, v)
			}
			if len(fileValues) == 1 {
				bad(p+"/values_file", fmt.Sprintf("values_file %q has no values: one a line", j.ValuesFile))
			}
		}
	}
	if j.Match != nil {
		re, err := regexp.Compile(`^(?:` + *j.Match + `)$`)
		switch {
		case err != nil:
			if _, e := regexp.Compile(*j.Match); e != nil {
				err = e
			}
			bad(p+"/match", err.Error())
		case *j.Match == "":
			bad(p+"/match", "match can't be empty")
		default:
			in.Match = re
		}
	}
	if !ok {
		return nil, fileValues
	}
	return in, fileValues
}

// largeEventFields compiles an agency's large_event_fields (R87). The schema
// has checked their shape; here each field must be a text field one of the
// agency's formats extracts, with one rule, and no value may start or end
// with a space (extracted values are trimmed, so it could never match).
func largeEventFields(rules []largeEventFieldJSON, text, lists map[string]bool, fail func(p, msg string)) []LargeEventField {
	var out []LargeEventField
	seen := map[string]bool{}
	for i, r := range rules {
		p := fmt.Sprintf("/large_event_fields/%d", i)
		switch {
		case seen[r.Field]:
			fail(p+"/field", fmt.Sprintf("field %q has a rule already: list all its values in one", r.Field))
			continue
		case lists[r.Field]:
			fail(p+"/field", fmt.Sprintf("%q is a list field (a format splits it): large_event_fields takes a text field", r.Field))
			continue
		case !text[r.Field]:
			fail(p+"/field", fmt.Sprintf("no format extracts a field named %q", r.Field))
			continue
		}
		seen[r.Field] = true
		rule := LargeEventField{Field: r.Field, Values: map[string]bool{}}
		for k, v := range r.Values {
			if strings.TrimSpace(v) != v {
				fail(fmt.Sprintf("%s/values/%d", p, k), fmt.Sprintf("value %q starts or ends with a space: extracted values are trimmed, so it would never match", v))
			}
			rule.Values[v] = true
		}
		out = append(out, rule)
	}
	return out
}

// levelFields compiles an agency's level fields (R7, R49a). The schema has
// checked their shape; here each field must be a text field one of the
// agency's formats extracts, with one list, and within a list no value or
// label may appear twice, no label may be blank, and no value may start or
// end with a space (extracted values are trimmed, so it could never match).
func levelFields(rules []levelFieldJSON, text, lists map[string]bool, fail func(p, msg string)) []LevelField {
	var out []LevelField
	seen := map[string]bool{}
	for i, r := range rules {
		p := fmt.Sprintf("/levels/%d", i)
		switch {
		case seen[r.Field]:
			fail(p+"/field", fmt.Sprintf("field %q has a level list already: one list a field", r.Field))
			continue
		case lists[r.Field]:
			fail(p+"/field", fmt.Sprintf("%q is a list field (a format splits it): levels takes a text field", r.Field))
			continue
		case !text[r.Field]:
			fail(p+"/field", fmt.Sprintf("no format extracts a field named %q", r.Field))
			continue
		}
		seen[r.Field] = true
		lf := LevelField{Field: r.Field, Label: strings.TrimSpace(r.Label), rank: map[string]int{}}
		if lf.Label == "" {
			fail(p+"/label", "a level field's label can't be blank")
		}
		labels := map[string]bool{}
		for k, l := range r.Values {
			vp := fmt.Sprintf("%s/values/%d", p, k)
			label := strings.TrimSpace(l.Label)
			switch {
			case strings.TrimSpace(l.Value) != l.Value:
				fail(vp+"/value", fmt.Sprintf("value %q starts or ends with a space: extracted values are trimmed, so it would never match", l.Value))
			case lf.Rank(l.Value) >= 0:
				fail(vp+"/value", fmt.Sprintf("value %q is listed twice", l.Value))
			case label == "":
				fail(vp+"/label", "a level's label can't be blank")
			case labels[label]:
				fail(vp+"/label", fmt.Sprintf("label %q is given to two levels", label))
			}
			labels[label] = true
			if lf.Rank(l.Value) < 0 {
				lf.rank[l.Value] = len(lf.Levels)
				lf.Levels = append(lf.Levels, Level{Value: l.Value, Label: label})
			}
		}
		out = append(out, lf)
	}
	return out
}
