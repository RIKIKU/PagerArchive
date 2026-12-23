package acceptance

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/RIKIKU/PagerArchive/internal/catalog"
	"github.com/RIKIKU/PagerArchive/internal/dontstore"
	"github.com/RIKIKU/PagerArchive/internal/ingest"
	"github.com/RIKIKU/PagerArchive/internal/integrations/standin"
	"github.com/RIKIKU/PagerArchive/internal/longjob"
	"github.com/RIKIKU/PagerArchive/internal/server"
	"github.com/RIKIKU/PagerArchive/internal/store/db"
)

// A template whose pages the operator must not keep (R96, A234-A238; ADR
// 0072). The made-up template "Test service" has an alias for one capcode,
// 0200001 "Test pager", and a range alias, 03000__ "Test range".

const dsTemplate = "Test service"

// dsSetup is setup with "Test service" and its two aliases.
func dsSetup(t *testing.T) *env {
	t.Helper()
	e := setup(t)
	if _, err := e.st.CreateTemplate(e.ctx, db.CreateTemplateParams{Name: dsTemplate, Agency: "Test Service"}); err != nil {
		t.Fatal(err)
	}
	for _, a := range [][2]string{{"0200001", "Test pager"}, {"03000__", "Test range"}} {
		if err := e.catAdd(a[0], a[1], dsTemplate, false); err != nil {
			t.Fatal(err)
		}
	}
	return e
}

// answerJSON is a request's status and its JSON reply, whatever the status.
func (m *member) answerJSON(method, path string, body, out any) int {
	m.e.t.Helper()
	resp, err := m.do(method, m.e.url+path, body)
	if err != nil {
		m.e.t.Fatal(err)
	}
	defer resp.Body.Close()
	if out != nil {
		_ = json.NewDecoder(resp.Body).Decode(out)
	}
	return resp.StatusCode
}

// setDontStore turns "Don't store pages" on or off for template name as m:
// the status, and the count a refusal or a success gives.
func (e *env) setDontStore(m *member, name string, on, confirm bool) (int, int64) {
	e.t.Helper()
	var out struct {
		Pages int64  `json:"pages"`
		Code  string `json:"code"`
	}
	code := m.answerJSON(http.MethodPut, fmt.Sprintf("/api/v1/admin/templates/%d/dont-store", e.templateID(name)),
		server.DontStoreChange{DontStore: on, Confirm: confirm}, &out)
	if code == http.StatusConflict && out.Code != dontstore.CodeConfirm {
		e.t.Fatalf("refused with %q, want %q", out.Code, dontstore.CodeConfirm)
	}
	return code, out.Pages
}

// deleteNow runs the deletion until it finishes or is held.
func (e *env) deleteNow() {
	e.t.Helper()
	if _, err := e.dontStore.RunOnce(e.ctx); err != nil {
		e.t.Fatal(err)
	}
}

// dsStatus is the deletion's status as an admin sees it.
func (e *env) dsStatus() dontstore.Status {
	e.t.Helper()
	var st dontstore.Status
	if code, p := e.admin.call(http.MethodGet, "/api/v1/admin/dont-store", nil, &st); code != http.StatusOK {
		e.t.Fatalf("status: %d %s", code, p.Error)
	}
	return st
}

// onCapcode is how many stored pages capcode has.
func (e *env) onCapcode(capcode string) int {
	return e.count("SELECT count(*) FROM messages WHERE capcode = $1", capcode)
}

// A234. A new page to a capcode a "Don't store pages" template's alias
// covers, its range alias's included, isn't stored, sends no notification
// and no integration's delivery, and is counted as not_stored; a capcode with
// no alias, and one on another template, are stored as ever; turned off, new
// pages are stored again (R96a).
func TestA234PagesNotStored(t *testing.T) {
	e := dsSetup(t)
	s := e.pushes()
	phone := e.turnOn(e.user, s)
	e.notifyOfAlias(e.user, "Test pager")
	e.allowLoopback()
	hook := standin.Webhook()
	defer hook.Close()
	e.createIntegration(e.user, webhookTo("Test hook", hook, "0200001", "0300012"))
	if code, n := e.setDontStore(e.admin, dsTemplate, true, false); code != http.StatusConflict || n != 0 {
		t.Fatalf("turning on with nothing stored: %d, %d pages; want 409 asking to confirm 0", code, n)
	}
	if code, _ := e.setDontStore(e.admin, dsTemplate, true, true); code != http.StatusOK {
		t.Fatalf("confirmed: %d", code)
	}

	for _, c := range []string{"0200001", "0300012"} {
		code, pr := e.post("a", c, firePage("EX0000901"), e.clock().Truncate(time.Second))
		if code != http.StatusOK || pr.Outcome != ingest.NotStored || pr.MessageID != 0 {
			t.Errorf("%s: %d %+v, want 200 not_stored", c, code, pr)
		}
	}
	if n := e.count("SELECT count(*) FROM messages"); n != 0 {
		t.Errorf("%d pages stored, want 0", n)
	}
	if all, _ := e.deliveryRows(); all != 0 {
		t.Errorf("%d deliveries, want 0", all)
	}
	if n := e.count("SELECT count(*) FROM notifications"); n != 0 {
		t.Errorf("%d notifications, want 0", n)
	}
	e.after(2 * time.Minute)
	e.wantTitles("a page not stored", phone)
	if hits := e.rowsContaining("EX0000901"); len(hits) > 0 {
		t.Errorf("the page's text was recorded: %v", hits)
	}
	// The client was still heard (R16).
	var seen *time.Time
	if err := e.st.Pool.QueryRow(e.ctx, "SELECT last_seen_at FROM clients WHERE id = 'a'").Scan(&seen); err != nil || seen == nil {
		t.Errorf("client a not seen: %v", err)
	}
	if body, _ := e.scrape(); !strings.Contains(body, `pagerarchive_pages_received_total{outcome="not_stored"} 2`) {
		t.Errorf("metrics don't count 2 not_stored pages")
	}

	// A capcode with no alias, one the range doesn't cover, and one on
	// another template: stored.
	for _, c := range []string{"0200009", "0300100", "0100001"} {
		if pr := e.mustPost("a", c, firePage("EX0000902"), e.clock().Truncate(time.Second)); pr.Outcome != ingest.Stored {
			t.Errorf("%s: %s, want stored", c, pr.Outcome)
		}
	}

	// Turned off: no confirmation, and new pages are stored again.
	if code, _ := e.setDontStore(e.admin, dsTemplate, false, false); code != http.StatusOK {
		t.Fatalf("turning off: %d", code)
	}
	if pr := e.mustPost("a", "0200001", firePage("EX0000903"), e.clock().Truncate(time.Second)); pr.Outcome != ingest.Stored {
		t.Errorf("after turning off: %s, want stored", pr.Outcome)
	}
	if !strings.Contains(e.logs.String(), `"template dont store changed"`) {
		t.Errorf("no log line for the admin's change")
	}
}

// A235. Turning it on counts the stored pages it covers and asks to
// confirm; nothing changes until then. Confirmed, their notifications and
// waiting deliveries go at once, and the background deletion removes them
// and everything keyed to them; other pages stay. Turning it off restores
// nothing (R96c, R96d).
func TestA235TurnOnDeletes(t *testing.T) {
	e := dsSetup(t)
	s := e.pushes()
	phone := e.turnOn(e.user, s)
	e.notifyOfAlias(e.user, "Test pager")
	e.allowLoopback()
	hook := standin.Webhook()
	defer hook.Close()
	e.createIntegration(e.user, webhookTo("Test hook", hook, "0200001"))

	covered := []int64{e.heard("0200001", firePage("EX0000911")), e.heard("0300012", firePage("EX0000912")), e.heard("0300099", firePage("EX0000913"))}
	kept := []int64{e.heard("0100001", firePage("EX0000914")), e.heard("0200009", firePage("EX0000915"))}
	album := e.user.newAlbum("Test album", nil)
	e.user.addTo(album.ID, covered[0])
	e.user.addTo(album.ID, kept[0])
	if _, pending := e.deliveryRows(); pending != 1 {
		t.Fatalf("%d pending deliveries before, want 1", pending)
	}
	if n := e.count("SELECT count(*) FROM notifications WHERE message_id = $1", covered[0]); n != 1 {
		t.Fatalf("%d notifications waiting before, want 1", n)
	}

	// Not confirmed: the count, and nothing changes.
	code, n := e.setDontStore(e.admin, dsTemplate, true, false)
	if code != http.StatusConflict || n != 3 {
		t.Fatalf("turning on: %d, %d pages; want 409 with 3", code, n)
	}
	if e.adminTemplates()[dsTemplate].DontStore {
		t.Fatal("the setting changed without a confirmation")
	}
	pr := e.mustPost("a", "0200001", firePage("EX0000916"), e.clock().Truncate(time.Second))
	if pr.Outcome != ingest.Stored {
		t.Fatalf("before confirming: %s, want stored", pr.Outcome)
	}
	covered = append(covered, pr.MessageID)

	// Confirmed: four now.
	code, n = e.setDontStore(e.admin, dsTemplate, true, true)
	if code != http.StatusOK || n != 4 {
		t.Fatalf("confirmed: %d, %d pages; want 200 with 4", code, n)
	}
	if !e.adminTemplates()[dsTemplate].DontStore {
		t.Fatal("the setting isn't on")
	}
	if n := e.count("SELECT count(*) FROM notifications WHERE message_id = ANY($1)", covered); n != 0 {
		t.Errorf("%d notifications of covered pages left, want 0", n)
	}
	if n := e.count("SELECT count(*) FROM deliveries WHERE status = 'pending' AND message_id = ANY($1)", covered); n != 0 {
		t.Errorf("%d pending deliveries of covered pages, want 0", n)
	}
	e.after(2 * time.Minute)
	e.wantTitles("a waiting notification of a page to be deleted", phone)
	if st := e.dsStatus(); st.State != longjob.Running || st.Total != 4 || st.Done != 0 {
		t.Errorf("status before the worker: %+v, want running 0 of 4", st)
	}

	e.deleteNow()
	if n := e.count("SELECT count(*) FROM messages WHERE id = ANY($1)", covered); n != 0 {
		t.Errorf("%d covered pages left, want 0", n)
	}
	if n := e.count("SELECT count(*) FROM messages WHERE id = ANY($1)", kept); n != 2 {
		t.Errorf("%d other pages left, want 2", n)
	}
	for _, tbl := range []string{"receptions", "deliveries", "notifications", "album_messages", "large_event_messages", "message_areas", "message_localities"} {
		if n := e.count(fmt.Sprintf("SELECT count(*) FROM %s WHERE message_id = ANY($1)", tbl), covered); n != 0 {
			t.Errorf("%d rows left in %s for deleted pages", n, tbl)
		}
	}
	// The reports' queue names the job to count again (its job number, no
	// text), as after retention.
	for _, h := range e.rowsContaining("EX0000911") {
		if !strings.HasPrefix(h, "report_dirty:") {
			t.Errorf("a deleted page's text is still in %s", h)
		}
	}
	if st := e.dsStatus(); st.State != longjob.Idle || st.Total != 4 || st.Done != 4 || st.Percent != 100 || st.FinishedAt == nil {
		t.Errorf("status after: %+v, want idle 4 of 4", st)
	}
	if body, _ := e.scrape(); !strings.Contains(body, "pagerarchive_dont_store_run_messages_done 4") || !strings.Contains(body, "pagerarchive_dont_store_state 0") {
		t.Errorf("metrics don't say idle at 4 done")
	}
	logs := e.logs.String()
	for _, l := range []string{`"dont store deletion started"`, `"dont store deletion finished"`} {
		if !strings.Contains(logs, l) {
			t.Errorf("no %s log line", l)
		}
	}

	// Turned off: nothing comes back.
	if code, _ := e.setDontStore(e.admin, dsTemplate, false, false); code != http.StatusOK {
		t.Fatalf("turning off: %d", code)
	}
	if n := e.count("SELECT count(*) FROM messages WHERE id = ANY($1)", covered); n != 0 {
		t.Errorf("turning off brought back %d pages", n)
	}
}

// A236. The deletion is a long job (R91): it carries on from its last
// batch after a restart, an admin can pause and resume it (a pause holds
// across a restart), stop it and start it again, and pages arrive and are
// stored meanwhile (R96d).
func TestA236DeletionResumes(t *testing.T) {
	e := dsSetup(t)
	const pages = 1200
	at := e.now.Add(-time.Hour)
	if _, err := e.st.Pool.Exec(e.ctx, `INSERT INTO messages (capcode, text, sent_at, dedup_key)
		SELECT '0200001', 'TEST PAGE ' || g, $1::timestamptz + g * interval '1 second', sha256(('d' || g)::bytea)
		FROM generate_series(1, $2::int) g`, at, pages); err != nil {
		t.Fatal(err)
	}
	if code, n := e.setDontStore(e.admin, dsTemplate, true, true); code != http.StatusOK || n != pages {
		t.Fatalf("confirmed: %d, %d pages", code, n)
	}

	// Ended after its first batch, as by a crash.
	ctx, cancel := context.WithCancel(e.ctx)
	first := &dontstore.Worker{Store: e.st, Log: e.dontStore.Log, AfterBatch: func(int64) { cancel() }}
	if _, err := first.RunOnce(ctx); err == nil {
		t.Fatal("the first worker wasn't cut short")
	}
	if st := e.dsStatus(); st.State != longjob.Running || st.Done != dontstore.BatchSize {
		t.Fatalf("after the crash: %+v, want running at %d", st, dontstore.BatchSize)
	}
	if n := e.onCapcode("0200001"); n != pages-dontstore.BatchSize {
		t.Fatalf("%d pages left, want %d", n, pages-dontstore.BatchSize)
	}

	// Paused by an admin after the next batch, while another page to an
	// uncovered capcode arrives: it holds, across a restart.
	second := &dontstore.Worker{Store: e.st, Log: e.dontStore.Log}
	e.srv.DontStore = second
	second.AfterBatch = func(int64) {
		second.AfterBatch = nil
		e.mustPost("a", "0100001", firePage("EX0000921"), e.clock().Truncate(time.Second))
		e.done(e.admin, http.MethodPost, "/api/v1/admin/dont-store/pause", nil)
	}
	if _, err := second.RunOnce(e.ctx); err != nil {
		t.Fatal(err)
	}
	if st := e.dsStatus(); st.State != longjob.Paused || st.Done != 2*dontstore.BatchSize {
		t.Fatalf("paused: %+v, want paused at %d", st, 2*dontstore.BatchSize)
	}
	if e.onCapcode("0100001") != 1 {
		t.Error("the page that arrived meanwhile wasn't stored")
	}
	if code, p := e.admin.call(http.MethodPost, "/api/v1/admin/dont-store/pause", nil, nil); code != http.StatusConflict || p.Code != dontstore.CodeNotRunning {
		t.Errorf("pausing again: %d %q", code, p.Code)
	}
	third := &dontstore.Worker{Store: e.st, Log: e.dontStore.Log}
	e.srv.DontStore = third
	if _, err := third.RunOnce(e.ctx); err != nil {
		t.Fatal(err)
	}
	if n := e.onCapcode("0200001"); n != pages-2*dontstore.BatchSize {
		t.Fatalf("a paused run went on after a restart: %d left", n)
	}
	e.done(e.admin, http.MethodPost, "/api/v1/admin/dont-store/resume", nil)
	if _, err := third.RunOnce(e.ctx); err != nil {
		t.Fatal(err)
	}
	if st := e.dsStatus(); st.State != longjob.Idle || st.Done != pages || st.Total != pages {
		t.Fatalf("resumed: %+v, want idle %d of %d", st, pages, pages)
	}
	if n := e.onCapcode("0200001"); n != 0 {
		t.Fatalf("%d pages left, want 0", n)
	}
	if !strings.Contains(e.logs.String(), `"dont store deletion carried on"`) {
		t.Error("no carried-on log line")
	}

	// Stopped: resume refused; started again, it finishes.
	if _, err := e.st.Pool.Exec(e.ctx, `INSERT INTO messages (capcode, text, sent_at, dedup_key)
		SELECT '0300012', 'TEST PAGE ' || g, $1::timestamptz + g * interval '1 second', sha256(('s' || g)::bytea)
		FROM generate_series(1, 700) g`, at); err != nil {
		t.Fatal(err)
	}
	e.done(e.admin, http.MethodPost, "/api/v1/admin/dont-store/start", nil)
	third.AfterBatch = func(int64) {
		third.AfterBatch = nil
		e.done(e.admin, http.MethodPost, "/api/v1/admin/dont-store/stop", nil)
	}
	if _, err := third.RunOnce(e.ctx); err != nil {
		t.Fatal(err)
	}
	if st := e.dsStatus(); st.State != longjob.Stopped || st.Done != dontstore.BatchSize {
		t.Fatalf("stopped: %+v", st)
	}
	if code, p := e.admin.call(http.MethodPost, "/api/v1/admin/dont-store/resume", nil, nil); code != http.StatusConflict || p.Code != dontstore.CodeStopped {
		t.Errorf("resuming a stopped run: %d %q", code, p.Code)
	}
	e.done(e.admin, http.MethodPost, "/api/v1/admin/dont-store/start", nil)
	if _, err := third.RunOnce(e.ctx); err != nil {
		t.Fatal(err)
	}
	if n := e.onCapcode("0300012"); n != 0 {
		t.Errorf("started again: %d left", n)
	}
}

// A237. Only admins see or change it; the templates users choose from
// don't say it, and an alias request can't carry it (R96b).
func TestA237AdminsOnly(t *testing.T) {
	e := dsSetup(t)
	e.heard("0200001", firePage("EX0000931"))
	path := fmt.Sprintf("/api/v1/admin/templates/%d/dont-store", e.templateID(dsTemplate))
	for _, r := range []struct{ method, path string }{
		{http.MethodPut, path}, {http.MethodGet, "/api/v1/admin/dont-store"}, {http.MethodPost, "/api/v1/admin/dont-store/start"},
		{http.MethodGet, "/api/v1/admin/templates"},
	} {
		if code, _ := e.user.call(r.method, r.path, server.DontStoreChange{DontStore: true, Confirm: true}, nil); code != http.StatusForbidden {
			t.Errorf("a user's %s %s: %d, want 403", r.method, r.path, code)
		}
	}
	if e.onCapcode("0200001") != 1 {
		t.Error("a user's request deleted pages")
	}
	if _, raw := e.user.raw(http.MethodGet, "/api/v1/templates", nil); strings.Contains(raw, "dont_store") {
		t.Error("the templates users choose from say dont_store")
	}
	tpl := e.templateID(dsTemplate)
	body := map[string]any{"kind": "add", "pattern": "0200002", "name": "Test pager two", "template_id": tpl, "dont_store": true}
	if code, _ := e.user.call(http.MethodPost, "/api/v1/alias-requests", body, nil); code != http.StatusBadRequest {
		t.Errorf("a request carrying dont_store: %d, want 400", code)
	}
	if e.adminTemplates()[dsTemplate].DontStore {
		t.Error("the setting is on")
	}
}

// A238. A capcode with no alias isn't covered until an alias on the
// template covers it: adding one, moving one onto the template, an
// approved request or an import counts its stored pages, asks to confirm
// and then deletes them (R96e).
func TestA238AliasOntoTemplate(t *testing.T) {
	e := dsSetup(t)
	if code, _ := e.setDontStore(e.admin, dsTemplate, true, true); code != http.StatusOK {
		t.Fatal(code)
	}
	for _, c := range []string{"0200005", "0200006", "0200007"} {
		e.heard(c, firePage("EX0000941"))
		e.heard(c, firePage("EX0000942"))
	}
	e.heard("0100002", firePage("EX0000943"))
	if e.onCapcode("0200005") != 2 {
		t.Fatal("a capcode with no alias isn't stored")
	}
	tpl := e.templateID(dsTemplate)

	// Adding an alias.
	add := catalog.AliasInput{Pattern: "0200005", Name: "Test pager five", TemplateID: &tpl}
	var refused server.ConfirmDelete
	if code := e.admin.answerJSON(http.MethodPost, "/api/v1/admin/aliases", add, &refused); code != http.StatusConflict || refused.Pages != 2 || refused.Code != dontstore.CodeConfirm {
		t.Fatalf("adding an alias: %d %+v, want 409 with 2", code, refused)
	}
	if e.count("SELECT count(*) FROM aliases WHERE pattern = '0200005'") != 0 {
		t.Fatal("the alias was added without a confirmation")
	}
	add.ConfirmDelete = true
	if code, p := e.admin.call(http.MethodPost, "/api/v1/admin/aliases", add, nil); code != http.StatusCreated {
		t.Fatalf("confirmed: %d %s", code, p.Error)
	}
	e.deleteNow()
	if n := e.onCapcode("0200005"); n != 0 {
		t.Errorf("0200005 has %d pages, want 0", n)
	}

	// Moving one onto the template.
	id := e.aliasID("Station 2")
	move := catalog.AliasInput{Pattern: "0100002", Name: "Station 2", TemplateID: &tpl}
	if code := e.admin.answerJSON(http.MethodPut, fmt.Sprintf("/api/v1/admin/aliases/%d", id), move, &refused); code != http.StatusConflict || refused.Pages != 1 {
		t.Fatalf("moving an alias: %d %+v, want 409 with 1", code, refused)
	}
	move.ConfirmDelete = true
	e.done(e.admin, http.MethodPut, fmt.Sprintf("/api/v1/admin/aliases/%d", id), move)
	e.deleteNow()
	if n := e.onCapcode("0100002"); n != 0 {
		t.Errorf("0100002 has %d pages, want 0", n)
	}

	// An approved request: the admin confirms, the request can't.
	rid := e.request(e.user, catalog.RequestInput{Kind: catalog.KindAdd, Pattern: "0200006", Name: ptr("Test pager six"), TemplateID: &tpl})
	approve := fmt.Sprintf("/api/v1/admin/alias-requests/%d/approve", rid)
	if code := e.admin.answerJSON(http.MethodPost, approve, nil, &refused); code != http.StatusConflict || refused.Pages != 2 {
		t.Fatalf("approving: %d %+v, want 409 with 2", code, refused)
	}
	e.done(e.admin, http.MethodPost, approve, server.ApproveOptions{ConfirmDelete: true})
	e.deleteNow()
	if n := e.onCapcode("0200006"); n != 0 {
		t.Errorf("0200006 has %d pages, want 0", n)
	}

	// An import: a dry run says how many, a real one needs them confirmed.
	rows := []catalog.ImportRow{{Pattern: "0200007", Name: "Test pager seven", Template: dsTemplate}}
	var rep catalog.ImportReport
	if code, p := e.admin.call(http.MethodPost, "/api/v1/admin/aliases/import", server.ImportRequest{Rows: rows, DryRun: true}, &rep); code != http.StatusOK || rep.PagesToDelete != 2 {
		t.Fatalf("dry run: %d %s %d", code, p.Error, rep.PagesToDelete)
	}
	if code := e.admin.answerJSON(http.MethodPost, "/api/v1/admin/aliases/import", server.ImportRequest{Rows: rows}, &refused); code != http.StatusConflict || refused.Pages != 2 {
		t.Fatalf("import: %d %+v, want 409 with 2", code, refused)
	}
	e.done(e.admin, http.MethodPost, "/api/v1/admin/aliases/import", server.ImportRequest{Rows: rows, ConfirmDelete: true})
	e.deleteNow()
	if n := e.onCapcode("0200007"); n != 0 {
		t.Errorf("0200007 has %d pages, want 0", n)
	}
	if st := e.dsStatus(); st.State != longjob.Idle {
		t.Errorf("status: %+v", st)
	}
}
