package stations

import (
	"log/slog"
	"path/filepath"

	"github.com/RIKIKU/PagerArchive/internal/profile"
)

// Load reads the network profile's stations file (R35j) and matches aliases
// against it, or returns nil when the profile names none. A file that's
// missing, too large or broken doesn't stop the API, as a layer of areas
// doesn't (R88d): it's logged, and no page is shown at a station. Rows
// skipped are logged by row number. No log line names a station (R70).
func Load(p *profile.Stations, log *slog.Logger) *Matcher {
	if p == nil {
		return nil
	}
	file := filepath.Base(p.Path)
	f, err := ReadFile(p.Path)
	if err != nil {
		log.Error("stations didn't load", "file", file, "error", err.Error())
		return nil
	}
	for _, w := range f.Warnings {
		log.Warn("stations row skipped", "file", file, "row", w)
	}
	if more := f.Skipped - len(f.Warnings); more > 0 {
		log.Warn("stations rows skipped, not listed", "file", file, "rows", more)
	}
	m := NewMatcher(f, p.AliasSuffix, p.Attribution)
	log.Info("stations loaded", "file", file, "stations", m.Count, "skipped", f.Skipped)
	return m
}
