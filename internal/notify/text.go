package notify

import (
	"encoding/json"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/RIKIKU/PagerArchive/internal/pipeline"
	"github.com/RIKIKU/PagerArchive/internal/store/db"
)

// content is what a browser shows, and the app's page a tap opens. This is
// everything that's sent.
type content struct {
	Title string `json:"title"`
	Body  string `json:"body"`
	URL   string `json:"url"` // a path in the app
	// Tag is the same for the same notification, so a second copy replaces
	// the first rather than showing beside it.
	Tag string `json:"tag"`
	// Receipt, on a reminder only, is handed back by the phone as it shows it
	// (R93i).
	Receipt string `json:"receipt,omitempty"`
}

func (c content) json() ([]byte, error) { return json.Marshal(c) }

// Kinds of notification.
const (
	kindJob      = "job"
	kindEvent    = "large_event"
	kindReminder = "reminder"
)

func tag(kind string, messageID int64) string { return kind + "-" + strconv.FormatInt(messageID, 10) }

// location is the deployment's time zone.
func (s *Service) location() *time.Location {
	if s.Location == nil {
		return time.UTC
	}
	return s.Location
}

func (s *Service) clock(t time.Time) string { return t.In(s.location()).Format("15:04") }

// reminderText says this device's notifications are about to stop, as its
// session ends then unless the app is opened first (R93i).
func (s *Service) reminderText(ends time.Time) content {
	return content{Title: "Notifications are about to stop",
		Body: "Open PagerArchive to keep getting notifications here. They stop on " + ends.In(s.location()).Format("Monday 2 January") + ".",
		URL:  "/notifications", Tag: kindReminder}
}

// eventType is a page's type of job in words, from the profiles: the
// agency's label for its code (R7), or the network's category (R5). "" when
// neither knows it: the code itself is never sent.
func (s *Service) eventType(m db.NotificationPageRow) string {
	if m.EventType == nil {
		return ""
	}
	if m.AgencyProfile != nil {
		if a := s.Agencies[*m.AgencyProfile]; a != nil {
			if l := a.Labels["event_type"][*m.EventType]; l != "" {
				return l
			}
		}
	}
	if s.Network != nil {
		if c := pipeline.Category(s.Network, *m.EventType); c != "Other" {
			return c
		}
	}
	return ""
}

// jobText says an alias was paged (R93d): its name, the type of job, the
// suburb and the time, leaving out what isn't known.
func (s *Service) jobText(m db.NotificationPageRow) content {
	var about []string
	if t := s.eventType(m); t != "" {
		about = append(about, t)
	}
	if l := strings.TrimSpace(m.Locality); l != "" {
		about = append(about, l)
	}
	body := "Paged " + s.clock(m.SentAt) + "."
	if len(about) > 0 {
		body = strings.Join(about, ", ") + ". " + body
	}
	path := "/messages/" + strconv.FormatInt(m.ID, 10)
	if m.JobNumber != nil && *m.JobNumber != "" {
		path = "/jobs/" + url.PathEscape(*m.JobNumber)
	}
	return content{Title: deref(m.AliasName), Body: body, URL: path, Tag: tag(kindJob, m.ID)}
}

// eventText says a large event began: where, how many jobs so far, and when.
func (s *Service) eventText(e db.NotificationEventRow, areas []string, messageID int64) content {
	title := "Large event"
	switch n := len(areas); {
	case n == 1:
		title += ": " + areas[0]
	case n == 2:
		title += ": " + areas[0] + " and " + areas[1]
	case n > 2:
		title += ": " + areas[0] + " and " + strconv.Itoa(n-1) + " more"
	}
	var body string
	switch e.Jobs {
	case 0:
	case 1:
		body = "1 job so far. "
	default:
		body = strconv.FormatInt(e.Jobs, 10) + " jobs so far. "
	}
	return content{Title: title, Body: body + "Started " + s.clock(e.FirstAt) + ".",
		URL: "/large-events/" + strconv.FormatInt(e.ID, 10), Tag: tag(kindEvent, messageID)}
}
