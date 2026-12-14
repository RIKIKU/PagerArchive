package acceptance

import (
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/RIKIKU/PagerArchive/internal/profile"
)

// A189: a page restored from the quarantine after the redaction rules
// changed comes back with nothing parsed from what the rules now remove
// (P1, R35i, R45a; ADR 0064). A probably-noise page matches no format, but
// the network's job pattern and fireground channel pattern still read it.

func TestA189RestoreAfterRedactionReparses(t *testing.T) {
	ne := setupNoise(t)
	base := ne.time()
	ne.setDiscard(true, false)
	t0 := base.Add(time.Hour)
	ne.listening(t0, 1)
	// Made up: a garbled decode that happens to hold a job number and a
	// fireground channel.
	job, channel := "EX0001891", int32(4321)
	text := fmt.Sprintf("QX7#ZK.. %s 4R!P FGND %d", job, channel)
	p := ne.mustPost("a", "0970001", text, t0.Add(time.Minute))
	id := p.MessageID
	if !ne.noisy(id) {
		t.Fatalf("page %d isn't marked probably noise", id)
	}
	var stored *string
	var channels []int32
	if err := ne.st.Pool.QueryRow(ne.ctx, `SELECT job_number, fireground_channels FROM messages WHERE id = $1`, id).Scan(&stored, &channels); err != nil {
		t.Fatal(err)
	}
	if s(stored) != job || !slices.Equal(channels, []int32{channel}) {
		t.Fatalf("parsed before: job %q, channels %v", s(stored), channels)
	}
	if n, _ := ne.run(t0.Add(time.Hour)); n != 1 || ne.listed(id) {
		t.Fatalf("discarded %d, listed %v", n, ne.listed(id))
	}

	// A rule added that removes the job number and the channel.
	changed := *ne.redactor.Network
	changed.Redactions = append(slices.Clone(changed.Redactions),
		profile.Redaction{Name: "a189-made-up", Re: regexp.MustCompile(`\bEX000189[0-9]\b|\bFGND 4321\b`)})
	ne.redactor.Network, ne.d.Network, ne.worker.Network = &changed, &changed, &changed
	if _, err := ne.job.RunOnce(ne.ctx, ne.now); err != nil {
		t.Fatal(err)
	}
	// P1: the quarantine keeps nothing the rules remove, parsed fields included.
	if hits := ne.rowsContaining(job); len(hits) != 0 {
		t.Errorf("stored after retroactive redaction: %v", hits)
	}
	var quarantined string
	if err := ne.st.Pool.QueryRow(ne.ctx, `SELECT jsonb_build_object('job', page->'job_number', 'fg', page->'fireground_channels')::text
		FROM discarded_pages WHERE message_id = $1`, id).Scan(&quarantined); err != nil {
		t.Fatal(err)
	}
	if quarantined != `{"fg": null, "job": null}` {
		t.Errorf("the quarantined row's parsed fields: %s", quarantined)
	}

	// Restored: parsed again from the redacted text.
	if code, pr := ne.admin.call(http.MethodPost, fmt.Sprintf("/api/v1/admin/noise/%d/restore", id), nil, nil); code != http.StatusOK {
		t.Fatalf("restore: %d %s", code, pr.Error)
	}
	var restored string
	if err := ne.st.Pool.QueryRow(ne.ctx, `SELECT text, job_number, fireground_channels FROM messages WHERE id = $1`, id).Scan(&restored, &stored, &channels); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(restored, job) || !strings.Contains(restored, "REDACTED") || stored != nil || len(channels) != 0 {
		t.Errorf("restored: text %q, job %q, channels %v", restored, s(stored), channels)
	}
	if hits := ne.rowsContaining(job); len(hits) != 0 {
		t.Errorf("stored after restore: %v", hits)
	}
	// Otherwise as it was: listed, with its badge, and kept from now on.
	if !ne.listed(id) || !ne.noisy(id) {
		t.Error("not listed again with its badge")
	}
}
