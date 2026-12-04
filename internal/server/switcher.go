package server

import (
	"github.com/RIKIKU/PagerArchive/internal/accounts"
	"github.com/RIKIKU/PagerArchive/internal/store/db"
)

// The app switcher (R77e) and who sees it (R77f, ADR 0051): with
// RADIOARCHIVE_URL set, the frame shows a switcher to RadioArchive, and the
// fireground chip links to it, for everyone signed in. RadioArchive is
// generally available (owner, 2026-12-05), so no group or setting limits it.

// showSwitcher is whether the frame shows u the switcher, worked out here
// rather than in the browser: RadioArchive is set, and u is a person. A
// service account never sees the web app, so it never sees the switcher.
func (s *Server) showSwitcher(u db.User) bool {
	return s.RadioArchiveURL != "" && !accounts.IsServiceAccount(u)
}
