package acceptance

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/RIKIKU/PagerArchive/internal/ingest"
	"github.com/RIKIKU/PagerArchive/internal/integrations"
	"github.com/RIKIKU/PagerArchive/internal/server"
)

// A187: a client's copy replaces a message's text only while the server
// has only just stored the message (R19a, ADR 0064). A copy's receive time
// is the client's to choose, so a copy aimed at an older message, however
// near or however much better it parses, is kept as that client's copy,
// with its own text, and changes nothing else.

// age makes message id look as if the server stored it d ago.
func (e *env) age(id int64, d time.Duration) {
	e.t.Helper()
	if _, err := e.st.Pool.Exec(e.ctx, `UPDATE messages SET created_at = now() - make_interval(secs => $2) WHERE id = $1`, id, d.Seconds()); err != nil {
		e.t.Fatal(err)
	}
}

func TestA187LateCopiesDontRewriteMessages(t *testing.T) {
	e := setup(t)
	e.allowLoopback()
	t0 := e.now.Add(-3 * 24 * time.Hour) // an archived page, sent days ago

	// An integration that fires only on the made-up word a forged copy adds.
	stop := e.createIntegration(e.user, integrations.Request{Name: "Stop", Kind: integrations.Webhook, Capcodes: []string{"0200001", "0100002"},
		Filter: integrations.Filter{Text: "CANCELLED"}, Secrets: integrations.Secrets{URL: "http://127.0.0.1:9/hook"}})

	t.Run("a longer copy of an older message (text only: they parse alike) is kept apart from its text", func(t *testing.T) {
		full := a131Page("EX0001871")
		a := e.mustPost("a", "0200001", full, t0)
		e.age(a.MessageID, 10*time.Minute)
		var before server.Message
		e.getJSON(fmt.Sprintf("/api/v1/messages/%d", a.MessageID), &before)
		longer := full + " ALL UNITS CANCELLED RETURN"
		b := e.mustPost("b", "0200001", longer, t0)
		if b.Outcome != ingest.Duplicate || b.MessageID != a.MessageID {
			t.Fatalf("the late copy: %+v, want a copy of message %d", b, a.MessageID)
		}
		var after server.Message
		e.getJSON(fmt.Sprintf("/api/v1/messages/%d", a.MessageID), &after)
		if after.Text != full || s(after.JobNumber) != s(before.JobNumber) || s(after.Description) != s(before.Description) || !after.SentAt.Equal(t0) {
			t.Errorf("the message changed: %q, job %q, description %q, sent %v", after.Text, s(after.JobNumber), s(after.Description), after.SentAt)
		}
		// Nothing heard is lost: B's copy is B's, with its own text.
		v := e.variants(a.MessageID)
		if len(v) != 2 || v[0].Text != nil || v[1].ClientID != "b" || deref(v[1].Text) != longer {
			t.Errorf("receptions %+v", v)
		}
		if n := e.count(`SELECT count(*) FROM deliveries WHERE message_id = $1 AND integration_id = $2`, a.MessageID, stop.ID); n != 0 {
			t.Errorf("the late copy's text set off an integration: %d deliveries", n)
		}
	})

	t.Run("a copy that parses better doesn't replace an older message's text", func(t *testing.T) {
		full := a131Page("EX0001872")
		cut := full[:40] // stored first, and parses worse
		a := e.mustPost("a", "0100002", cut, t0.Add(time.Hour))
		e.age(a.MessageID, 2*time.Minute)
		b := e.mustPost("b", "0100002", full+" CANCELLED", t0.Add(time.Hour))
		if b.MessageID != a.MessageID {
			t.Fatalf("the late copy: %+v", b)
		}
		if text, failed := e.messageText(a.MessageID); text != cut || !failed {
			t.Errorf("message %q (parse failed %v), want the first copy still", text, failed)
		}
		if n := e.count(`SELECT count(*) FROM deliveries WHERE message_id = $1 AND integration_id = $2`, a.MessageID, stop.ID); n != 0 {
			t.Errorf("the late copy's text set off an integration: %d deliveries", n)
		}
	})

	t.Run("within the window, a truncated first copy is still replaced", func(t *testing.T) {
		full := a131Page("EX0001873")
		cut := full[:40]
		a := e.mustPost("a", "0100003", cut, e.now)
		e.age(a.MessageID, 20*time.Second) // a copy that came a retry or two later
		b := e.mustPost("b", "0100003", full, e.now.Add(400*time.Millisecond))
		if b.MessageID != a.MessageID {
			t.Fatalf("second copy: %+v", b)
		}
		if text, _ := e.messageText(a.MessageID); text != full {
			t.Errorf("message %q, want the better copy", text)
		}
	})

	// The log says a late copy was kept apart (codes only, P1).
	logs := e.logs.String()
	if !strings.Contains(logs, `"late":true`) || !strings.Contains(logs, `"late":false`) {
		t.Error("the ingest log line doesn't say whether a near copy was late")
	}
	body, _ := e.scrape()
	for _, want := range []string{`pagerarchive_dedup_near_swapped_total 1`, `pagerarchive_dedup_near_total{kept="first"} 2`} {
		if !strings.Contains(body, want) {
			t.Errorf("metrics lack %s", want)
		}
	}
}
